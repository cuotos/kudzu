package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cuotos/kudzu/internal/gate"
	"github.com/cuotos/kudzu/internal/googleauth"
	"github.com/cuotos/kudzu/internal/googleauth/googleauthtest"
	"github.com/cuotos/kudzu/internal/store/memory"
)

const (
	testClientID = "client-a"
	testDomain   = "example.com"
	testEmail    = "dan@example.com"
)

// auditStore records audit entries, which the memory store does not expose.
type auditStore struct {
	*memory.Store
	mu      sync.Mutex
	entries []gate.AuditEntry
}

func (s *auditStore) AppendAudit(ctx context.Context, k gate.Key, e gate.AuditEntry) error {
	s.mu.Lock()
	s.entries = append(s.entries, e)
	s.mu.Unlock()
	return s.Store.AppendAudit(ctx, k, e)
}

func (s *auditStore) last() gate.AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entries[len(s.entries)-1]
}

func newGoogleRouterWith(t *testing.T, readAuth bool) (http.Handler, *googleauthtest.Issuer, *auditStore) {
	return newGoogleRouterLogged(t, readAuth, nil, nil)
}

func newGoogleRouterLogged(t *testing.T, readAuth bool, log *slog.Logger, m observer) (http.Handler, *googleauthtest.Issuer, *auditStore) {
	t.Helper()
	iss := googleauthtest.New(t)
	v, err := googleauth.New(context.Background(), googleauth.Config{
		ClientIDs: []string{testClientID},
		Domains:   []string{testDomain},
		JWKSURL:   iss.JWKSURL(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st := &auditStore{Store: memory.New()}
	svc := gate.NewService(st, gate.NoopEvicter{}, gate.Config{FailureThreshold: 1}, nil)
	h := NewRouter(Options{
		Service:         svc,
		WriteTokens:     []string{testToken},
		UIWrites:        true,
		RequireReadAuth: readAuth,
		Google:          v,
		Log:             log,
		Metrics:         m,
	})
	return h, iss, st
}

func newGoogleRouter(t *testing.T) (http.Handler, *googleauthtest.Issuer) {
	h, iss, _ := newGoogleRouterWith(t, false)
	return h, iss
}

func TestGoogleTokenCanFreezeAndIsTheActor(t *testing.T) {
	h, iss, st := newGoogleRouterWith(t, false)
	tok := iss.Token(t, googleauthtest.Good(testClientID, testEmail, testDomain))

	rec, out := do(t, h, "POST", "/v1/gate/freeze", tok, map[string]any{
		"service": "orders", "env": "production", "reason": "incident", "actor": "someone-else",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("freeze: code=%d body=%s", rec.Code, rec.Body)
	}
	if out["actor"] != testEmail {
		t.Fatalf("freeze actor=%v, want %s", out["actor"], testEmail)
	}

	rec, _ = do(t, h, "POST", "/v1/gate/unfreeze", tok, map[string]any{
		"service": "orders", "env": "production", "actor": "someone-else",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("unfreeze: code=%d body=%s", rec.Code, rec.Body)
	}
	if e := st.last(); e.Event != "unfreeze" || e.Actor != testEmail {
		t.Fatalf("unfreeze audit=%+v, want actor %s", e, testEmail)
	}
}

func TestSharedTokenStillSetsActorFromBody(t *testing.T) {
	h, _ := newGoogleRouter(t)
	rec, out := do(t, h, "POST", "/v1/gate/freeze", testToken, map[string]any{
		"service": "orders", "env": "production", "reason": "incident", "actor": "dan",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	if out["actor"] != "dan" {
		t.Fatalf("actor=%v, want dan", out["actor"])
	}
}

func TestBadGoogleTokenIsRejected(t *testing.T) {
	h, iss := newGoogleRouter(t)
	tok := iss.Token(t, googleauthtest.Good("other-client", testEmail, testDomain))
	rec, _ := do(t, h, "POST", "/v1/gate/freeze", tok, map[string]any{
		"service": "orders", "env": "production", "reason": "incident",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code=%d, want 401", rec.Code)
	}
}

func TestGoogleTokenRejectedWhenGoogleOff(t *testing.T) {
	iss := googleauthtest.New(t)
	tok := iss.Token(t, googleauthtest.Good(testClientID, testEmail, testDomain))
	rec, _ := do(t, newTestRouter(), "POST", "/v1/gate/freeze", tok, map[string]any{
		"service": "orders", "env": "production", "reason": "incident",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code=%d, want 401", rec.Code)
	}
}

func TestGoogleTokenSatisfiesReadAuth(t *testing.T) {
	h, iss, _ := newGoogleRouterWith(t, true)
	tok := iss.Token(t, googleauthtest.Good(testClientID, testEmail, testDomain))

	if rec, _ := do(t, h, "GET", "/v1/gates", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: code=%d, want 401", rec.Code)
	}
	if rec, _ := do(t, h, "GET", "/v1/gates", tok, nil); rec.Code != http.StatusOK {
		t.Fatalf("google token: code=%d, want 200", rec.Code)
	}
}

func TestRootRedirectsToUI(t *testing.T) {
	h, _, _ := newGoogleRouterWith(t, true)
	for name, router := range map[string]http.Handler{"default": newTestRouter(), "read auth": h} {
		rec, _ := getHTML(t, router, "/", "")
		if rec.Code != http.StatusFound {
			t.Fatalf("%s: code=%d, want 302", name, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/ui" {
			t.Fatalf("%s: Location=%q, want /ui", name, loc)
		}
	}
}

func TestRejectedGoogleTokenIsLoggedWithoutTheToken(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	h, iss, _ := newGoogleRouterLogged(t, false, log, nil)
	tok := iss.Token(t, googleauthtest.Good("other-client", testEmail, testDomain))

	rec, _ := do(t, h, "POST", "/v1/gate/freeze", tok, map[string]any{
		"service": "orders", "env": "production", "reason": "incident",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code=%d, want 401", rec.Code)
	}
	out := buf.String()
	if !strings.Contains(out, "google token rejected") {
		t.Fatalf("log missing rejection message: %s", out)
	}
	if !strings.Contains(out, "audience not accepted") {
		t.Fatalf("log missing reason: %s", out)
	}
	for _, part := range strings.Split(tok, ".") {
		if strings.Contains(out, part) {
			t.Fatalf("log contains part of the token: %s", out)
		}
	}
}

func TestGoogleTokenRefusedCrossSiteOnV1(t *testing.T) {
	h, iss, _ := newGoogleRouterWith(t, false)
	google := iss.Token(t, googleauthtest.Good(testClientID, testEmail, testDomain))
	body := map[string]any{"service": "orders", "env": "production", "reason": "incident"}

	post := func(token, site string) int {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/v1/gate/freeze", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	tests := []struct {
		name, token, site string
		want              int
	}{
		{"google, same-site", google, "same-site", http.StatusForbidden},
		{"google, cross-site", google, "cross-site", http.StatusForbidden},
		{"google, same-origin", google, "same-origin", http.StatusOK},
		{"google, none", google, "none", http.StatusOK},
		{"google, no header", google, "", http.StatusOK},
		{"shared token, same-site", testToken, "same-site", http.StatusOK},
	}
	for _, tt := range tests {
		if got := post(tt.token, tt.site); got != tt.want {
			t.Errorf("%s: code=%d, want %d", tt.name, got, tt.want)
		}
	}
}
