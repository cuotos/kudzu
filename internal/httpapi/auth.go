package httpapi

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cuotos/kudzu/internal/googleauth"
)

// authenticator accepts the shared bearer tokens and, when configured, Google
// ID tokens.
type authenticator struct {
	tokens [][]byte
	google *googleauth.Verifier // nil = Google sign-in off
	log    *slog.Logger
}

func newAuthenticator(tokens []string, google *googleauth.Verifier, log *slog.Logger) authenticator {
	a := authenticator{google: google, log: log}
	for _, tok := range tokens {
		if tok != "" {
			a.tokens = append(a.tokens, []byte(tok))
		}
	}
	return a
}

type emailKey struct{}

// signedInEmail is the email of the Google user who authenticated the request,
// or "" when the request used a shared token (or none).
func signedInEmail(ctx context.Context) string {
	e, _ := ctx.Value(emailKey{}).(string)
	return e
}

func bearer(r *http.Request) string {
	return strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer"))
}

// sharedTokenValid reports whether got matches a configured shared token. With
// no configured tokens it is always false (fail closed).
func (a authenticator) sharedTokenValid(got string) bool {
	if got == "" {
		return false
	}
	gb := []byte(got)
	for _, want := range a.tokens {
		if subtle.ConstantTimeCompare(gb, want) == 1 {
			return true
		}
	}
	return false
}

// require wraps a handler so it only runs for authenticated requests: a shared
// token, or a Google ID token when Google sign-in is on.
func (a authenticator) require(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := bearer(r)
		if a.sharedTokenValid(got) {
			next(w, r)
			return
		}
		if r2, ok := a.googleRequest(r, got); ok {
			// Unlike the board routes, /v1 has no X-Kudzu-UI header, so refuse
			// browser requests that are not same-origin. Shared tokens are for
			// CI tools, which do not send Sec-Fetch-Site, and are left alone.
			if crossSite(r) {
				writeError(w, http.StatusForbidden, "cross-site request refused")
				return
			}
			next(w, r2)
			return
		}
		writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
	}
}

// crossSite reports whether the browser says the request did not come from the
// page's own origin (or directly from the user).
func crossSite(r *http.Request) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site != "" && site != "same-origin" && site != "none"
}

// googleRequest verifies got as a Google ID token and, on success, returns the
// request with the signed-in email in its context.
func (a authenticator) googleRequest(r *http.Request, got string) (*http.Request, bool) {
	// A JWT has three dot-separated parts; skip verification for anything else.
	if a.google == nil || strings.Count(got, ".") != 2 {
		return nil, false
	}
	email, err := a.google.Verify(r.Context(), got)
	if err != nil {
		// The error names the reason only; it never carries the token.
		a.log.Info("google token rejected", "reason", err.Error())
		return nil, false
	}
	return r.WithContext(context.WithValue(r.Context(), emailKey{}, email)), true
}

// requireGoogle is like require but accepts Google ID tokens only: the board
// needs to know who is acting, which a shared token cannot say.
func (a authenticator) requireGoogle(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r2, ok := a.googleRequest(r, bearer(r)); ok {
			next(w, r2)
			return
		}
		writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
	}
}
