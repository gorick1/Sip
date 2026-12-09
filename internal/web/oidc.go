package web

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Sign in with Google / Apple (OpenID Connect, authorization-code flow).
//
// Security model:
//   - A Google/Apple account only signs in if it was first LINKED, by a
//     signed-in user who recently confirmed it's them. There is no
//     self-sign-up, and accounts are matched by the provider's permanent
//     subject ID — never by e-mail address.
//   - state (single use, 10 min) is bound to the browser by a short-lived
//     cookie, so a callback can't be replayed or forced into another
//     browser. A nonce binds the ID token to the request; Google also uses
//     PKCE. ID tokens are verified (signature, issuer, audience, expiry).

// oidcIssuers can be replaced in tests.
var oidcIssuers = map[string]string{
	"google": "https://accounts.google.com",
	"apple":  "https://appleid.apple.com",
}

const oauthCookie = "__Host-sipdeck-oauth"

type oidcProvider struct {
	p *oidc.Provider
}

func (s *Server) oidcProviderFor(ctx context.Context, name string) (*oidc.Provider, error) {
	iss := oidcIssuers[name]
	s.oidcMu.Lock()
	if c, ok := s.oidcCache[name]; ok {
		s.oidcMu.Unlock()
		return c.p, nil
	}
	s.oidcMu.Unlock()
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, s.HTTPClient), iss)
	if err != nil {
		return nil, err
	}
	s.oidcMu.Lock()
	s.oidcCache[name] = &oidcProvider{p: p}
	s.oidcMu.Unlock()
	return p, nil
}

type oauthState struct {
	provider, mode, sessKey, verifier, nonce, bind string
	exp                                            time.Time
}

type oauthStates struct {
	mu sync.Mutex
	m  map[string]*oauthState
}

func (o *oauthStates) put(x *oauthState) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	for k, v := range o.m {
		if now.After(v.exp) {
			delete(o.m, k)
		}
	}
	if len(o.m) >= maxCeremonies {
		return "", errors.New("busy")
	}
	x.exp = now.Add(10 * time.Minute)
	id := auth.RandomToken()
	o.m[id] = x
	return id, nil
}

func (o *oauthStates) take(id string) *oauthState {
	o.mu.Lock()
	defer o.mu.Unlock()
	x, ok := o.m[id]
	if !ok {
		return nil
	}
	delete(o.m, id)
	if time.Now().After(x.exp) {
		return nil
	}
	return x
}

func (s *Server) oauthConfig(name string, a store.AuthSettings, p *oidc.Provider) (*oauth2.Config, error) {
	_, origin := publicOrigin(a)
	ep := p.Endpoint()
	ep.AuthStyle = oauth2.AuthStyleInParams
	cfg := &oauth2.Config{Endpoint: ep, RedirectURL: origin + "/api/oauth/" + name + "/callback"}
	switch name {
	case "google":
		cfg.ClientID, cfg.ClientSecret = a.GoogleClientID, a.GoogleClientSecret
		cfg.Scopes = []string{oidc.ScopeOpenID, "email"}
	case "apple":
		sec, err := appleClientSecret(a, time.Now())
		if err != nil {
			return nil, err
		}
		// No scopes: Apple then allows response_mode=query (a plain GET
		// callback). We only need the stable subject ID.
		cfg.ClientID, cfg.ClientSecret = a.AppleServicesID, sec
	}
	return cfg, nil
}

func oauthDest(mode, code string) string {
	base := "/#/login"
	if mode == "link" || mode == "reauth" {
		base = "/#/accounts"
	}
	return base + "?e=" + code
}

func (s *Server) setOAuthCookie(w http.ResponseWriter, v string, maxAge int) {
	// Lax (not Strict): the callback is a top-level navigation coming back
	// from accounts.google.com / appleid.apple.com.
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: v, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
}

func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	mode := r.URL.Query().Get("mode")
	if mode != "link" && mode != "reauth" {
		mode = "login"
	}
	fail := func(code string) { http.Redirect(w, r, oauthDest(mode, code), http.StatusSeeOther) }
	if _, ok := oidcIssuers[name]; !ok {
		fail("provider")
		return
	}
	// Only start from SipDeck's own pages (or a typed URL).
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
		fail("blocked")
		return
	}
	a := s.authSettings()
	if (name == "google" && !googleReady(a)) || (name == "apple" && !appleReady(a)) {
		fail("not_configured")
		return
	}
	if !hostOK(r, a) {
		fail("host")
		return
	}
	if ok, _ := s.limiter.Allowed("ip:" + s.clientIP(r)); !ok {
		fail("locked")
		return
	}
	st := &oauthState{provider: name, mode: mode, verifier: oauth2.GenerateVerifier(), nonce: auth.RandomToken(), bind: auth.RandomToken()}
	if mode != "login" {
		c, err := r.Cookie(auth.CookieName)
		if err != nil || s.sessions.Get(c.Value) == nil {
			fail("session")
			return
		}
		st.sessKey = auth.TokenKey(c.Value)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	p, err := s.oidcProviderFor(ctx, name)
	if err != nil {
		s.Log.Warn("sign-in provider unreachable", "provider", name, "err", err)
		fail("provider_unreachable")
		return
	}
	cfg, err := s.oauthConfig(name, a, p)
	if err != nil {
		s.Log.Warn("sign-in provider misconfigured", "provider", name, "err", err)
		fail("not_configured")
		return
	}
	id, err := s.oauth.put(st)
	if err != nil {
		fail("busy")
		return
	}
	opts := []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("nonce", st.nonce)}
	if name == "google" {
		opts = append(opts, oauth2.S256ChallengeOption(st.verifier), oauth2.SetAuthURLParam("prompt", "select_account"))
	} else {
		opts = append(opts, oauth2.SetAuthURLParam("response_mode", "query"))
	}
	s.setOAuthCookie(w, st.bind, 600)
	http.Redirect(w, r, cfg.AuthCodeURL(id, opts...), http.StatusFound)
}

func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	q := r.URL.Query()
	st := s.oauth.take(q.Get("state"))
	mode := "login"
	if st != nil {
		mode = st.mode
	}
	fail := func(code string) { http.Redirect(w, r, oauthDest(mode, code), http.StatusSeeOther) }
	c, err := r.Cookie(oauthCookie)
	s.setOAuthCookie(w, "", -1)
	if st == nil || err != nil || !auth.ConstantEqual(c.Value, st.bind) || st.provider != name {
		fail("expired")
		return
	}
	if q.Get("error") != "" {
		fail("cancelled")
		return
	}
	keys := []string{"ip:" + s.clientIP(r)}
	a := s.authSettings()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	ctx = oidc.ClientContext(ctx, s.HTTPClient)
	p, err := s.oidcProviderFor(ctx, name)
	if err != nil {
		fail("provider_unreachable")
		return
	}
	cfg, err := s.oauthConfig(name, a, p)
	if err != nil {
		fail("not_configured")
		return
	}
	var xopts []oauth2.AuthCodeOption
	if name == "google" {
		xopts = append(xopts, oauth2.VerifierOption(st.verifier))
	}
	tok, err := cfg.Exchange(ctx, q.Get("code"), xopts...)
	if err != nil {
		s.Log.Warn("sign-in code exchange failed", "provider", name, "err", err)
		fail("exchange")
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.Verifier(&oidc.Config{ClientID: cfg.ClientID}).Verify(ctx, raw)
	if err != nil || !auth.ConstantEqual(idt.Nonce, st.nonce) || idt.Subject == "" {
		s.Log.Warn("sign-in ID token rejected", "provider", name, "err", err)
		s.limiter.Fail(keys...)
		fail("token")
		return
	}
	var claims struct {
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"` // bool (Google) or "true" (Apple)
	}
	_ = idt.Claims(&claims)
	email := ""
	if v := claims.EmailVerified; v == true || v == "true" {
		email = claims.Email
	}

	switch mode {
	case "login":
		var user store.User
		var ok bool
		s.Store.Read(func(st *store.State) {
			for _, u := range st.Users {
				for _, id := range u.Identities {
					if id.Provider == name && id.Subject == idt.Subject {
						user, ok = u, true
					}
				}
			}
		})
		if !ok {
			s.limiter.Fail(keys...)
			s.Log.Warn("sign-in with unlinked account", "provider", name, "ip", s.clientIP(r))
			fail("not_linked")
			return
		}
		s.limiter.Success(keys...)
		s.issueSession(w, r, user, name)
		http.Redirect(w, r, "/#/", http.StatusSeeOther)

	case "link":
		sess := s.sessions.GetKey(st.sessKey, false)
		if sess == nil {
			fail("session")
			return
		}
		if !sess.Recent() {
			fail("reauth")
			return
		}
		inUse := false
		err := s.Store.Update(false, func(state *store.State) error {
			for _, u := range state.Users {
				for _, id := range u.Identities {
					if id.Provider == name && id.Subject == idt.Subject && u.ID != sess.UserID {
						inUse = true
						return errors.New("in use")
					}
				}
			}
			for i := range state.Users {
				u := &state.Users[i]
				if u.ID != sess.UserID {
					continue
				}
				keep := u.Identities[:0]
				for _, id := range u.Identities {
					if id.Provider != name {
						keep = append(keep, id)
					}
				}
				u.Identities = append(keep, store.Identity{Provider: name, Subject: idt.Subject, Email: email, LinkedAt: time.Now()})
				return nil
			}
			return errNotFound
		})
		if inUse {
			fail("in_use")
			return
		}
		if err != nil {
			s.Log.Warn("linking sign-in account failed", "err", err)
			fail("link_failed")
			return
		}
		s.Log.Info("sign-in account linked", "user", sess.Username, "provider", name)
		http.Redirect(w, r, "/#/accounts?ok=linked", http.StatusSeeOther)

	case "reauth":
		sess := s.sessions.GetKey(st.sessKey, false)
		if sess == nil {
			fail("session")
			return
		}
		u, _ := s.userByID(sess.UserID)
		match := false
		for _, id := range u.Identities {
			if id.Provider == name && id.Subject == idt.Subject {
				match = true
			}
		}
		if !match {
			s.limiter.Fail(keys...)
			fail("mismatch")
			return
		}
		s.sessions.MarkAuth(st.sessKey)
		http.Redirect(w, r, "/#/accounts?ok=confirmed", http.StatusSeeOther)
	}
}

// ---- Apple client secret: an ES256 JWT signed with the .p8 key ----

func parseAppleKey(p string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(p))
	if block == nil {
		return nil, errors.New("Apple key is not a PEM (.p8) file")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("Apple key could not be read (expected the .p8 file from Apple)")
	}
	ec, ok := k.(*ecdsa.PrivateKey)
	if !ok || ec.Curve != elliptic.P256() {
		return nil, errors.New("Apple key must be a P-256 (ES256) key")
	}
	return ec, nil
}

func appleClientSecret(a store.AuthSettings, now time.Time) (string, error) {
	key, err := parseAppleKey(a.ApplePrivateKey)
	if err != nil {
		return "", err
	}
	hdr, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": a.AppleKeyID})
	claims, _ := json.Marshal(map[string]any{"iss": a.AppleTeamID, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"aud": oidcIssuers["apple"], "sub": a.AppleServicesID})
	signing := b64.EncodeToString(hdr) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	r, sg, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	pad := func(n *big.Int, out []byte) { b := n.Bytes(); copy(out[len(out)-len(b):], b) }
	pad(r, sig[:32])
	pad(sg, sig[32:])
	return signing + "." + b64.EncodeToString(sig), nil
}
