// Package oidctest is a stand-in login system for tests. It approves
// everyone who opens its sign-in page, as Sub.
package oidctest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Fake is the login system. Set the fields before use.
type Fake struct {
	Issuer           string // its own address
	ClientID, Secret string
	Sub, User        string
	Alg              string // RS256 (default) or ES256
	// Mangle, if set, changes the ID token's claims before signing.
	Mangle func(claims map[string]any)
	// WrongKey signs with a key that isn't published.
	WrongKey bool
	// OldSignIn reports a sign-in from an hour ago even when asked for a fresh one.
	OldSignIn bool

	mu    sync.Mutex
	n     int
	codes map[string]url.Values
	once  sync.Once
	rsa   *rsa.PrivateKey
	other *rsa.PrivateKey
	ec    *ecdsa.PrivateKey
}

func (f *Fake) init() {
	f.rsa, _ = rsa.GenerateKey(rand.Reader, 2048)
	f.other, _ = rsa.GenerateKey(rand.Reader, 2048)
	f.ec, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	f.codes = map[string]url.Values{}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.once.Do(f.init)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		reply(w, 200, map[string]any{"issuer": f.Issuer, "authorization_endpoint": f.Issuer + "/authorize",
			"token_endpoint": f.Issuer + "/token", "jwks_uri": f.Issuer + "/jwks", "code_challenge_methods_supported": []string{"S256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic"}})
	case "/jwks":
		pt, _ := f.ec.PublicKey.Bytes()
		reply(w, 200, map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "kid": "r", "use": "sig", "alg": "RS256", "n": b64(f.rsa.N.Bytes()), "e": "AQAB"},
			{"kty": "EC", "kid": "e", "use": "sig", "alg": "ES256", "crv": "P-256", "x": b64(pt[1:33]), "y": b64(pt[33:])},
		}})
	case "/authorize":
		q := r.URL.Query()
		if q.Get("client_id") != f.ClientID || q.Get("code_challenge_method") != "S256" {
			http.Error(w, "bad request", 400)
			return
		}
		f.n++
		code := fmt.Sprintf("code-%d", f.n)
		f.codes[code] = q
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {f.Issuer}}.Encode(), http.StatusFound)
	case "/token":
		r.ParseForm()
		id, secret, _ := r.BasicAuth()
		if id != f.ClientID || secret != f.Secret {
			reply(w, 401, map[string]string{"error": "invalid_client"})
			return
		}
		q, ok := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code"))
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || q.Get("redirect_uri") != r.Form.Get("redirect_uri") || q.Get("code_challenge") != b64(sum[:]) {
			reply(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		now := time.Now()
		c := map[string]any{"iss": f.Issuer, "sub": f.Sub, "aud": f.ClientID, "exp": now.Add(time.Hour).Unix(), "iat": now.Unix(),
			"auth_time": now.Unix(), "nonce": q.Get("nonce"), "preferred_username": f.User}
		if q.Get("prompt") != "login" || f.OldSignIn {
			c["auth_time"] = now.Add(-time.Hour).Unix()
		}
		if f.Mangle != nil {
			f.Mangle(c)
		}
		reply(w, 200, map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": f.sign(c)})
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) sign(claims map[string]any) string {
	alg, kid := "RS256", "r"
	if f.Alg == "ES256" {
		alg, kid = "ES256", "e"
	}
	h, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	p, _ := json.Marshal(claims)
	in := strings.Join([]string{b64(h), b64(p)}, ".")
	sum := sha256.Sum256([]byte(in))
	var sig []byte
	if alg == "ES256" {
		r, s, _ := ecdsa.Sign(rand.Reader, f.ec, sum[:])
		sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	} else {
		key := f.rsa
		if f.WrongKey {
			key = f.other
		}
		sig, _ = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	}
	return in + "." + b64(sig)
}
