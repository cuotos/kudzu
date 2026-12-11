package googleauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cuotos/kudzu/internal/googleauth/googleauthtest"
)

func TestVerifyDoesNotHangOnStalledKeyEndpoint(t *testing.T) {
	old := jwksTimeout
	jwksTimeout = 200 * time.Millisecond
	t.Cleanup(func() { jwksTimeout = old })

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // runs first, so Close does not wait on the handler

	v, err := New(context.Background(), Config{ClientIDs: []string{"client-a"}, Domains: []string{"example.com"}, JWKSURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	raw := googleauthtest.New(t).Token(t, googleauthtest.Good("client-a", "dan@example.com", "example.com"))

	done := make(chan error, 1)
	go func() {
		_, err := v.Verify(context.Background(), raw)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected an error from a stalled key endpoint")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Verify hung on a stalled key endpoint")
	}
}
