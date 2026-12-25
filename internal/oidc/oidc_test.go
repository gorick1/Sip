package oidc

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/oidc/oidctest"
)

const redirect = "https://sipdeck.test/api/sso/callback"

func fake(t *testing.T) (*oidctest.Fake, *Provider, Client) {
	t.Helper()
	f := &oidctest.Fake{ClientID: "sipdeck", Secret: url.QueryEscape("s/e+c:ret"), Sub: "sub-1", User: "sam"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.Issuer = srv.URL
	p, err := Discover(context.Background(), srv.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	return f, p, Client{ID: "sipdeck", Secret: "s/e+c:ret"}
}

// signIn walks the browser's part and returns the code.
func signIn(t *testing.T, p *Provider, c Client, r Request, fresh bool) string {
	t.Helper()
	resp, err := httpClient.Get(p.StartURL(c, r, fresh))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || u.Query().Get("state") != r.State {
		t.Fatalf("no way back: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	return u.Query().Get("code")
}

func TestSignIn(t *testing.T) {
	for _, alg := range []string{"RS256", "ES256"} {
		f, p, c := fake(t)
		f.ClientID, f.Alg = c.ID, alg
		r := NewRequest(redirect)
		code := signIn(t, p, c, r, true)
		got, err := p.Finish(context.Background(), c, r, code)
		if err != nil {
			t.Fatalf("%s: %v", alg, err)
		}
		if got.Subject != "sub-1" || got.Name != "sam" || got.Issuer != f.Issuer || time.Since(got.AuthTime) > time.Minute {
			t.Fatalf("%s: %+v", alg, got)
		}
		if _, err := p.Finish(context.Background(), c, r, code); err == nil {
			t.Fatal("a code worked twice")
		}
		// Someone else's verifier can't use the code.
		code = signIn(t, p, c, r, false)
		stolen := r
		stolen.Verifier = NewRequest(redirect).Verifier
		if _, err := p.Finish(context.Background(), c, stolen, code); err == nil {
			t.Fatal("PKCE wasn't enforced")
		}
	}
}

func TestBadTokensAreRefused(t *testing.T) {
	set := func(k string, v any) func(map[string]any) { return func(m map[string]any) { m[k] = v } }
	now := time.Now()
	for name, mangle := range map[string]func(map[string]any){
		"issuer": set("iss", "https://evil.example"), "audience": set("aud", "another-app"), "no nonce": set("nonce", ""),
		"nonce": set("nonce", "other"), "expired": set("exp", now.Add(-time.Hour).Unix()), "no expiry": func(m map[string]any) { delete(m, "exp") },
		"future": set("iat", now.Add(time.Hour).Unix()), "no user": set("sub", ""), "long user": set("sub", strings.Repeat("x", 256)),
		"azp": set("azp", "another-app"), "many audiences": set("aud", []string{"sipdeck", "another-app"}),
		"signature": nil,
	} {
		t.Run(name, func(t *testing.T) {
			f, p, c := fake(t)
			f.ClientID, f.Mangle, f.WrongKey = c.ID, mangle, mangle == nil
			r := NewRequest(redirect)
			if got, err := p.Finish(context.Background(), c, r, signIn(t, p, c, r, false)); err == nil {
				t.Fatalf("accepted %+v", got)
			}
		})
	}
	// Unsigned and HMAC tokens, whatever the keys.
	for _, alg := range []string{"none", "HS256", ""} {
		tok := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"`+alg+`"}`)) + "." + base64.RawURLEncoding.EncodeToString([]byte(`{}`)) + "."
		if _, err := verify(tok, []jwk{{Kty: "RSA"}}, "i", "c", "n", now); err == nil {
			t.Fatalf("accepted alg %q", alg)
		}
	}
}

func TestCheckClient(t *testing.T) {
	f, p, c := fake(t)
	f.ClientID = c.ID
	if sure, err := p.CheckClient(context.Background(), c, redirect); !sure || err != nil {
		t.Fatalf("right secret: %v %v", sure, err)
	}
	c.Secret = "wrong"
	if _, err := p.CheckClient(context.Background(), c, redirect); !errors.Is(err, ErrClient) {
		t.Fatalf("wrong secret: %v", err)
	}
}

func TestDiscover(t *testing.T) {
	for _, bad := range []string{"", "id.example.com", "http://id.example.com", "ftp://x", "https://u:p@id.example.com", "https://"} {
		if CheckURL(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	// A system that calls itself something else, or redirects, is refused.
	other := httptest.NewServer(&oidctest.Fake{Issuer: "https://real.example"})
	defer other.Close()
	if _, err := Discover(context.Background(), other.URL); err == nil || !strings.Contains(err.Error(), "https://real.example") {
		t.Errorf("wrong issuer: %v", err)
	}
	moved := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer moved.Close()
	if _, err := Discover(context.Background(), moved.URL); err == nil {
		t.Error("followed a redirect")
	}
}
