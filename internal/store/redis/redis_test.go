package redis

import (
	"context"
	"net"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"

	"github.com/cuotos/kudzu/internal/gate"
)

// recorder is a go-redis hook that captures pipelined commands and answers
// them itself, so no Redis server is needed.
type recorder struct{ cmds [][]any }

func (r *recorder) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (r *recorder) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return next
}
func (r *recorder) ProcessPipelineHook(goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cmds []goredis.Cmder) error {
		for _, c := range cmds {
			r.cmds = append(r.cmds, c.Args())
		}
		return nil
	}
}

// TestDeleteGateIsClusterSafe guards against CROSSSLOT on cluster-mode Redis or
// Valkey (e.g. ElastiCache Serverless): the gate's keys hash to different
// slots, so DeleteGate must send only single-key commands, outside MULTI.
func TestDeleteGateIsClusterSafe(t *testing.T) {
	rdb := goredis.NewClient(&goredis.Options{
		Addr: "unused:6379",
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			t.Fatal("DeleteGate reached the network; the hook should answer it")
			return nil, nil
		},
	})
	rec := &recorder{}
	rdb.AddHook(rec)

	if err := New(rdb).DeleteGate(context.Background(), gate.Key{Service: "svc", Env: "prod"}); err != nil {
		t.Fatalf("DeleteGate: %v", err)
	}

	deleted := map[string]bool{}
	var removedFromSet bool
	for _, args := range rec.cmds {
		name := strings.ToLower(args[0].(string))
		switch name {
		case "multi", "exec":
			t.Errorf("DeleteGate uses a transaction (%s); its keys span slots", name)
		case "del":
			if len(args) != 2 {
				t.Errorf("DEL with %d keys %v; one key per DEL, or CROSSSLOT", len(args)-1, args[1:])
			}
			for _, k := range args[1:] {
				deleted[k.(string)] = true
			}
		case "srem":
			removedFromSet = args[1] == keysSet && args[2] == "svc"+keySep+"prod"
		default:
			t.Errorf("unexpected command %v", args)
		}
	}

	k := gate.Key{Service: "svc", Env: "prod"}
	for _, want := range []string{freezeKey(k), breakerKey(k), schedKey(k), auditKey(k)} {
		if !deleted[want] {
			t.Errorf("%s not deleted", want)
		}
	}
	if !removedFromSet {
		t.Error("gate not removed from the keys set")
	}
}
