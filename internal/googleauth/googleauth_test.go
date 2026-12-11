package googleauth_test

import (
	"context"
	"testing"
	"time"

	"github.com/cuotos/kudzu/internal/googleauth"
	"github.com/cuotos/kudzu/internal/googleauth/googleauthtest"
)

func newVerifier(t *testing.T, jwksURL string) *googleauth.Verifier {
	t.Helper()
	v, err := googleauth.New(context.Background(), googleauth.Config{
		ClientIDs: []string{"client-a", "client-b"},
		Domains:   []string{"example.com", " Example.ORG "},
		JWKSURL:   jwksURL,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return v
}

func TestVerify(t *testing.T) {
	iss := googleauthtest.New(t)
	other := googleauthtest.New(t)
	v := newVerifier(t, iss.JWKSURL())

	tests := []struct {
		name      string
		mutate    func(c *googleauthtest.Claims)
		useOther  bool
		raw       string
		wantEmail string
		wantErr   bool
	}{
		{name: "good", wantEmail: "dan@example.com"},
		{name: "second client ID", mutate: func(c *googleauthtest.Claims) { c.Audience = "client-b" }, wantEmail: "dan@example.com"},
		{name: "wrong audience", mutate: func(c *googleauthtest.Claims) { c.Audience = "client-x" }, wantErr: true},
		{name: "other allowed domain", mutate: func(c *googleauthtest.Claims) { c.HD = "example.org"; c.Email = "x@example.org" }, wantEmail: "x@example.org"},
		{name: "hd differs only in case", mutate: func(c *googleauthtest.Claims) { c.HD = "Example.COM" }, wantEmail: "dan@example.com"},
		{name: "wrong domain", mutate: func(c *googleauthtest.Claims) { c.HD = "example.net" }, wantErr: true},
		{name: "no hd", mutate: func(c *googleauthtest.Claims) { c.HD = "" }, wantErr: true},
		{name: "email not verified", mutate: func(c *googleauthtest.Claims) { c.EmailVerified = false }, wantErr: true},
		{name: "expired beyond leeway", mutate: func(c *googleauthtest.Claims) { c.Expiry = time.Now().Add(-2 * time.Minute) }, wantErr: true},
		{name: "expired within leeway", mutate: func(c *googleauthtest.Claims) { c.Expiry = time.Now().Add(-30 * time.Second) }, wantEmail: "dan@example.com"},
		{name: "issuer without scheme", mutate: func(c *googleauthtest.Claims) { c.Issuer = "accounts.google.com" }, wantEmail: "dan@example.com"},
		{name: "wrong issuer", mutate: func(c *googleauthtest.Claims) { c.Issuer = "https://evil.example" }, wantErr: true},
		{name: "signed by another key", useOther: true, wantErr: true},
		{name: "not a JWT", raw: "not-a-token", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw := tt.raw
			if raw == "" {
				c := googleauthtest.Good("client-a", "dan@example.com", "example.com")
				if tt.mutate != nil {
					tt.mutate(&c)
				}
				signer := iss
				if tt.useOther {
					signer = other
				}
				raw = signer.Token(t, c)
			}
			email, err := v.Verify(context.Background(), raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got email %q", email)
				}
				return
			}
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if email != tt.wantEmail {
				t.Fatalf("email = %q, want %q", email, tt.wantEmail)
			}
		})
	}
}

func TestNewRequiresClientIDsAndDomains(t *testing.T) {
	if _, err := googleauth.New(context.Background(), googleauth.Config{Domains: []string{"example.com"}}); err == nil {
		t.Error("expected error with no client IDs")
	}
	if _, err := googleauth.New(context.Background(), googleauth.Config{ClientIDs: []string{"client-a"}}); err == nil {
		t.Error("expected error with no domains")
	}
	if _, err := googleauth.New(context.Background(), googleauth.Config{ClientIDs: []string{"client-a"}, Domains: []string{"  "}}); err == nil {
		t.Error("expected error with blank domains")
	}
}

func TestNewDoesNotFetchKeys(t *testing.T) {
	if _, err := googleauth.New(context.Background(), googleauth.Config{
		ClientIDs: []string{"client-a"},
		Domains:   []string{"example.com"},
		JWKSURL:   "http://127.0.0.1:1/keys",
	}); err != nil {
		t.Fatalf("New: %v", err)
	}
}

func TestVerifyFailsClosedWhenKeysUnreachable(t *testing.T) {
	iss := googleauthtest.New(t)
	raw := iss.Token(t, googleauthtest.Good("client-a", "dan@example.com", "example.com"))
	v := newVerifier(t, "http://127.0.0.1:1/keys")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := v.Verify(ctx, raw); err == nil {
		t.Fatal("expected error when keys are unreachable")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("Verify took %v, want within the timeout", time.Since(start))
	}
}
