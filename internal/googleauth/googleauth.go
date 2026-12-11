// Package googleauth verifies Google ID tokens and checks that they belong to
// an allowed client and Google Workspace domain.
package googleauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

const (
	// GoogleJWKSURL is where Google publishes its ID token signing keys.
	GoogleJWKSURL = "https://www.googleapis.com/oauth2/v3/certs"
	// Issuer is Google's token issuer. go-oidc also accepts the scheme-less
	// form "accounts.google.com" for it.
	Issuer = "https://accounts.google.com"

	// expiryLeeway is how far past its expiry a token is still accepted.
	expiryLeeway = time.Minute
)

// jwksTimeout bounds each fetch of the signing keys. go-oidc fetches them with
// its context's HTTP client, and http.DefaultClient has no timeout. It is a
// variable so tests can shorten it.
var jwksTimeout = 10 * time.Second

// Config configures a Verifier.
type Config struct {
	ClientIDs []string         // accepted audiences; required
	Domains   []string         // accepted hd values; required
	JWKSURL   string           // "" means GoogleJWKSURL
	Now       func() time.Time // nil means time.Now
}

// Verifier verifies Google ID tokens.
type Verifier struct {
	verifier  *oidc.IDTokenVerifier
	clientIDs []string
	domains   []string
}

// New builds a Verifier. It does not fetch keys: they are fetched on first
// use, and ctx is kept for those later fetches.
func New(ctx context.Context, cfg Config) (*Verifier, error) {
	var clientIDs, domains []string
	for _, id := range cfg.ClientIDs {
		if id = strings.TrimSpace(id); id != "" {
			clientIDs = append(clientIDs, id)
		}
	}
	for _, d := range cfg.Domains {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
			domains = append(domains, d)
		}
	}
	if len(clientIDs) == 0 {
		return nil, errors.New("googleauth: at least one client ID is required")
	}
	if len(domains) == 0 {
		return nil, errors.New("googleauth: at least one domain is required")
	}

	jwksURL := cfg.JWKSURL
	if jwksURL == "" {
		jwksURL = GoogleJWKSURL
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	keyCtx := oidc.ClientContext(ctx, &http.Client{Timeout: jwksTimeout})
	keySet := oidc.NewRemoteKeySet(keyCtx, jwksURL)
	verifier := oidc.NewVerifier(Issuer, keySet, &oidc.Config{
		SkipClientIDCheck: true, // checked in Verify, against several client IDs
		// go-oidc has no leeway setting, so wind the clock back instead.
		Now: func() time.Time { return now().Add(-expiryLeeway) },
	})
	return &Verifier{verifier: verifier, clientIDs: clientIDs, domains: domains}, nil
}

// Verify checks the signature, issuer, expiry, audience, email verification
// and Workspace domain of a raw ID token, and returns the user's email.
func (v *Verifier) Verify(ctx context.Context, raw string) (string, error) {
	token, err := v.verifier.Verify(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("googleauth: verify token: %w", err)
	}
	if !slices.ContainsFunc(token.Audience, func(a string) bool { return slices.Contains(v.clientIDs, a) }) {
		return "", errors.New("googleauth: token audience not accepted")
	}

	var claims struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		HD            string `json:"hd"`
	}
	if err := token.Claims(&claims); err != nil {
		return "", fmt.Errorf("googleauth: decode claims: %w", err)
	}
	if claims.Email == "" || !claims.EmailVerified {
		return "", errors.New("googleauth: email missing or not verified")
	}
	if !slices.Contains(v.domains, strings.ToLower(claims.HD)) {
		return "", errors.New("googleauth: hosted domain not accepted")
	}
	return claims.Email, nil
}
