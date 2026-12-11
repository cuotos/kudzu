// Package googleauthtest provides a fake Google identity provider for tests:
// a JWKS endpoint and a minter of RS256-signed ID tokens.
package googleauthtest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const defaultIssuer = "https://accounts.google.com"

// Issuer holds an RSA key and serves its public half as a JWKS.
type Issuer struct {
	key    *rsa.PrivateKey
	kid    string
	server *httptest.Server
}

// Claims are the ID token claims the tests care about.
type Claims struct {
	Issuer        string // "" means "https://accounts.google.com"
	Audience      string
	Email         string
	EmailVerified bool
	HD            string // omitted from the token when ""
	Expiry        time.Time
}

// New creates an Issuer; its server is closed when the test ends.
func New(t testing.TB) *Issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	i := &Issuer{key: key, kid: "test-key-" + time.Now().Format("150405.000000000")}
	jwks := jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: &key.PublicKey, KeyID: i.kid, Algorithm: string(jose.RS256), Use: "sig",
	}}}
	i.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(i.server.Close)
	return i
}

// JWKSURL is where the public key is served.
func (i *Issuer) JWKSURL() string { return i.server.URL }

// Token mints an RS256 ID token signed with the Issuer's key.
func (i *Issuer) Token(t testing.TB, c Claims) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: i.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", i.kid),
	)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	iss := c.Issuer
	if iss == "" {
		iss = defaultIssuer
	}
	payload := map[string]any{
		"iss":            iss,
		"aud":            c.Audience,
		"email":          c.Email,
		"email_verified": c.EmailVerified,
		"exp":            jwt.NewNumericDate(c.Expiry),
		"iat":            jwt.NewNumericDate(time.Now().Add(-time.Minute)),
	}
	if c.HD != "" {
		payload["hd"] = c.HD
	}
	raw, err := jwt.Signed(signer).Claims(payload).Serialize()
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return raw
}

// Good returns verified claims that expire in an hour.
func Good(clientID, email, hd string) Claims {
	return Claims{
		Audience:      clientID,
		Email:         email,
		EmailVerified: true,
		HD:            hd,
		Expiry:        time.Now().Add(time.Hour),
	}
}
