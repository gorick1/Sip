package web

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/config"
	"github.com/gorick1/Sip/internal/store"
)

const testHost = "sipdeck.test"

// ---- a tiny browser: cookie jar + same-origin headers ----

type browser struct {
	t       *testing.T
	h       http.Handler
	cookies map[string]string
	csrf    string
}

func (b *browser) do(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	b.t.Helper()
	var rd io.Reader
	if body != nil {
		j, _ := json.Marshal(body)
		rd = strings.NewReader(string(j))
	}
	req := httptest.NewRequest(method, "https://"+testHost+path, rd)
	req.Host = testHost
	req.RemoteAddr = "192.168.1.20:5555"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", "https://"+testHost)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if b.csrf != "" {
		req.Header.Set("X-CSRF-Token", b.csrf)
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if c, ok := out["csrf"].(string); ok && c != "" {
		b.csrf = c
	}
	return rec, out
}

// nav simulates a top-level navigation (no Origin, Sec-Fetch-Site given).
func (b *browser) nav(rawURL, site string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", rawURL, nil)
	req.Host = testHost
	req.RemoteAddr = "192.168.1.20:5555"
	req.Header.Set("Sec-Fetch-Site", site)
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return rec
}

func newTestServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("correct horse battery")
	err = st.Update(false, func(s *store.State) error {
		s.Users = append(s.Users, store.User{ID: store.NewID(), Username: "admin", PasswordHash: hash, CreatedAt: time.Now()})
		s.Auth.PublicURL = "https://" + testHost
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Cfg: &config.Config{}, Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Static: fstest.MapFS{}}
	return s, s.Handler()
}

func login(t *testing.T, h http.Handler, user, pw string) *browser {
	b := &browser{t: t, h: h, cookies: map[string]string{}}
	rec, _ := b.do("POST", "/api/login", map[string]string{"username": user, "password": pw})
	if rec.Code != 200 {
		t.Fatalf("login %s: %d %s", user, rec.Code, rec.Body.String())
	}
	return b
}

func ageSessions(s *Server) { s.sessions.ForgetAuth("") }

func TestAccountsInviteReauthAndGuards(t *testing.T) {
	s, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")

	// Sensitive actions need a recent sign-in.
	ageSessions(s)
	rec, out := b.do("POST", "/api/users", map[string]string{"username": "sam", "name": "Sam"})
	if rec.Code != 403 || out["reauth"] != true {
		t.Fatalf("expected reauth 403, got %d %v", rec.Code, out)
	}
	if rec, _ := b.do("POST", "/api/reauth", map[string]string{"password": "wrong password!!"}); rec.Code != 401 {
		t.Fatalf("bad reauth: %d", rec.Code)
	}
	if rec, _ := b.do("POST", "/api/reauth", map[string]string{"password": "correct horse battery"}); rec.Code != 200 {
		t.Fatalf("reauth: %d", rec.Code)
	}
	rec, out = b.do("POST", "/api/users", map[string]string{"username": "sam", "name": "Sam"})
	if rec.Code != 201 {
		t.Fatalf("create user: %d %s", rec.Code, rec.Body.String())
	}
	link := out["invite_url"].(string)
	if !strings.HasPrefix(link, "https://"+testHost+"/#/invite/") {
		t.Fatalf("invite url %q", link)
	}
	tok := strings.TrimPrefix(link, "https://"+testHost+"/#/invite/")

	// The token is never stored, only its hash.
	s.Store.Read(func(st *store.State) {
		raw, _ := json.Marshal(st)
		if strings.Contains(string(raw), tok) {
			t.Fatal("invite token stored in clear")
		}
	})

	// Sam can't sign in with a password yet (none set).
	nb := &browser{t: t, h: h, cookies: map[string]string{}}
	if rec, _ := nb.do("POST", "/api/login", map[string]string{"username": "sam", "password": ""}); rec.Code != 401 {
		t.Fatalf("passwordless login should fail: %d", rec.Code)
	}
	if rec, out := nb.do("POST", "/api/invite/check", map[string]string{"token": tok}); rec.Code != 200 || out["username"] != "sam" {
		t.Fatalf("invite check: %d %v", rec.Code, out)
	}
	if rec, _ := nb.do("POST", "/api/invite/password", map[string]string{"token": tok, "password": "short"}); rec.Code != 422 {
		t.Fatalf("weak password accepted: %d", rec.Code)
	}
	if rec, _ := nb.do("POST", "/api/invite/password", map[string]string{"token": tok, "password": "sams long passphrase 1"}); rec.Code != 200 {
		t.Fatalf("invite password: %d", rec.Code)
	}
	// Single use.
	if rec, _ := nb.do("POST", "/api/invite/check", map[string]string{"token": tok}); rec.Code != 404 {
		t.Fatalf("invite reused: %d", rec.Code)
	}
	login(t, h, "sam", "sams long passphrase 1")

	// Users list shows both; you can't delete yourself.
	_, _ = b.do("GET", "/api/users", nil)
	var samID, adminID string
	s.Store.Read(func(st *store.State) {
		for _, u := range st.Users {
			if u.Username == "sam" {
				samID = u.ID
			} else {
				adminID = u.ID
			}
		}
	})
	if rec, _ := b.do("DELETE", "/api/users/"+adminID, nil); rec.Code != 422 {
		t.Fatalf("deleted self: %d", rec.Code)
	}
	// Removing the only sign-in method is refused.
	if rec, _ := b.do("DELETE", "/api/account/password", nil); rec.Code != 422 {
		t.Fatalf("removed last sign-in method: %d %s", rec.Code, rec.Body.String())
	}
	// Removing Sam signs Sam out everywhere.
	sb := login(t, h, "sam", "sams long passphrase 1")
	if rec, _ := b.do("DELETE", "/api/users/"+samID, nil); rec.Code != 200 {
		t.Fatalf("delete sam: %d", rec.Code)
	}
	if rec, _ := sb.do("GET", "/api/account", nil); rec.Code != 401 {
		t.Fatalf("removed user still signed in: %d", rec.Code)
	}

	// Sessions list + revoke others.
	b2 := login(t, h, "admin", "correct horse battery")
	_, _ = b2.do("GET", "/api/account/sessions", nil)
	rec, _ = b.do("POST", "/api/account/sessions/revoke-others", map[string]string{})
	if rec.Code != 200 {
		t.Fatalf("revoke others: %d", rec.Code)
	}
	if rec, _ := b2.do("GET", "/api/account", nil); rec.Code != 401 {
		t.Fatalf("other session survived: %d", rec.Code)
	}
	if rec, _ := b.do("GET", "/api/account", nil); rec.Code != 200 {
		t.Fatalf("current session revoked: %d", rec.Code)
	}

	// Secrets in sign-in settings are write-only.
	ageSessions(s)
	if rec, _ := b.do("PUT", "/api/auth/settings", map[string]string{"public_url": "https://" + testHost}); rec.Code != 403 {
		t.Fatalf("settings without reauth: %d", rec.Code)
	}
	_, _ = b.do("POST", "/api/reauth", map[string]string{"password": "correct horse battery"})
	rec, out = b.do("PUT", "/api/auth/settings", map[string]string{"public_url": "https://" + testHost,
		"google_client_id": "123.apps.googleusercontent.com", "google_client_secret": "GOCSPX-secretvalue"})
	if rec.Code != 200 || out["google_client_secret"] != Mask {
		t.Fatalf("settings: %d %v", rec.Code, out)
	}
	rec, _ = b.do("PUT", "/api/auth/settings", map[string]string{"public_url": "https://192.168.1.5:8443"})
	if rec.Code != 422 {
		t.Fatalf("IP public URL accepted: %d", rec.Code)
	}
}

func TestValidPublicURL(t *testing.T) {
	for u, want := range map[string]bool{
		"https://sipdeck.example.com": true, "https://sipdeck.example.com:8443": true, "https://pbx.tail1234.ts.net": true,
		"http://sipdeck.example.com": false, "https://192.168.1.5": false, "https://[::1]:8443": false,
		"https://localhost": false, "https://a.example.com/path": false, "https://u:p@a.example.com": false,
	} {
		if got := store.ValidPublicURL(u); got != want {
			t.Errorf("%s: got %v", u, got)
		}
	}
}

// ---- mock OpenID provider ----

type mockIdP struct {
	srv      *httptest.Server
	key      *rsa.PrivateKey
	mu       sync.Mutex
	codes    map[string]map[string]any // code -> claims
	verifier map[string]string         // code -> PKCE challenge
	clientID string
	checkSec func(string) bool
}

func newMockIdP(t *testing.T, clientID string, checkSecret func(string) bool) *mockIdP {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	m := &mockIdP{key: k, codes: map[string]map[string]any{}, verifier: map[string]string{}, clientID: clientID, checkSec: checkSecret}
	mux := http.NewServeMux()
	m.srv = httptest.NewTLSServer(mux)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"issuer": m.srv.URL, "authorization_endpoint": m.srv.URL + "/auth",
			"token_endpoint": m.srv.URL + "/token", "jwks_uri": m.srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		e := big.NewInt(int64(k.E)).Bytes()
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(e)}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		m.mu.Lock()
		claims, ok := m.codes[r.Form.Get("code")]
		chal := m.verifier[r.Form.Get("code")]
		delete(m.codes, r.Form.Get("code"))
		m.mu.Unlock()
		if !ok || r.Form.Get("client_id") != m.clientID || !m.checkSec(r.Form.Get("client_secret")) {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		if chal != "" {
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != chal {
				http.Error(w, `{"error":"invalid_grant","error_description":"pkce"}`, 400)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "token_type": "Bearer", "id_token": m.sign(claims)})
	})
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockIdP) sign(claims map[string]any) string {
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	body, _ := json.Marshal(claims)
	in := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(body)
	sum := sha256.Sum256([]byte(in))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, m.key, crypto.SHA256, sum[:])
	return in + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// authorize plays the provider's consent page: it reads the authorization
// URL SipDeck redirected to and returns the callback URL with a fresh code.
func (m *mockIdP) authorize(t *testing.T, authURL, sub string) string {
	u, err := url.Parse(authURL)
	if err != nil || !strings.HasPrefix(authURL, m.srv.URL+"/auth") {
		t.Fatalf("unexpected authorize URL %q", authURL)
	}
	q := u.Query()
	code := auth.RandomToken()
	m.mu.Lock()
	m.codes[code] = map[string]any{"iss": m.srv.URL, "aud": m.clientID, "sub": sub, "nonce": q.Get("nonce"),
		"iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(), "email": sub + "@example.com", "email_verified": true}
	m.verifier[code] = q.Get("code_challenge")
	m.mu.Unlock()
	return q.Get("redirect_uri") + "?code=" + code + "&state=" + url.QueryEscape(q.Get("state"))
}

func oauthRound(t *testing.T, b *browser, idp *mockIdP, provider, mode, sub string) string {
	t.Helper()
	rec := b.nav("https://"+testHost+"/api/oauth/"+provider+"/start?mode="+mode, "same-origin")
	if rec.Code != http.StatusFound {
		t.Fatalf("start %s: %d %s", mode, rec.Code, rec.Header().Get("Location"))
	}
	cb := idp.authorize(t, rec.Header().Get("Location"), sub)
	if !strings.HasPrefix(cb, "https://"+testHost+"/api/oauth/"+provider+"/callback") {
		t.Fatalf("redirect_uri %q", cb)
	}
	return b.nav(cb, "cross-site").Header().Get("Location")
}

func TestGoogleLinkAndLogin(t *testing.T) {
	s, h := newTestServer(t)
	idp := newMockIdP(t, "123.apps.googleusercontent.com", func(sec string) bool { return sec == "GOCSPX-secretvalue" })
	old := oidcIssuers["google"]
	oidcIssuers["google"] = idp.srv.URL
	t.Cleanup(func() { oidcIssuers["google"] = old })
	s.HTTPClient = idp.srv.Client()
	_ = s.Store.Update(false, func(st *store.State) error {
		st.Auth.GoogleClientID, st.Auth.GoogleClientSecret = "123.apps.googleusercontent.com", "GOCSPX-secretvalue"
		return nil
	})

	// Not linked yet: login is refused.
	anon := &browser{t: t, h: h, cookies: map[string]string{}}
	if loc := oauthRound(t, anon, idp, "google", "login", "g-111"); loc != "/#/login?e=not_linked" {
		t.Fatalf("unlinked login -> %q", loc)
	}
	// A cross-site page can't start a flow.
	if loc := anon.nav("https://"+testHost+"/api/oauth/google/start", "cross-site").Header().Get("Location"); loc != "/#/login?e=blocked" {
		t.Fatalf("cross-site start -> %q", loc)
	}

	b := login(t, h, "admin", "correct horse battery")
	// Linking needs a recent sign-in.
	ageSessions(s)
	if loc := oauthRound(t, b, idp, "google", "link", "g-111"); loc != "/#/accounts?e=reauth" {
		t.Fatalf("stale link -> %q", loc)
	}
	_, _ = b.do("POST", "/api/reauth", map[string]string{"password": "correct horse battery"})
	if loc := oauthRound(t, b, idp, "google", "link", "g-111"); loc != "/#/accounts?ok=linked" {
		t.Fatalf("link -> %q", loc)
	}
	_, acct := b.do("GET", "/api/account", nil)
	ids := acct["identities"].([]any)
	if len(ids) != 1 || ids[0].(map[string]any)["email"] != "g-111@example.com" {
		t.Fatalf("identities %v", ids)
	}

	// Now Google signs in as admin.
	anon = &browser{t: t, h: h, cookies: map[string]string{}}
	if loc := oauthRound(t, anon, idp, "google", "login", "g-111"); loc != "/#/" {
		t.Fatalf("google login -> %q", loc)
	}
	if rec, out := anon.do("GET", "/api/session", nil); rec.Code != 200 || out["authenticated"] != true || out["username"] != "admin" {
		t.Fatalf("not signed in after google: %v", out)
	}

	// Replaying a callback, or arriving without the binding cookie, fails.
	other := &browser{t: t, h: h, cookies: map[string]string{}}
	rec := other.nav("https://"+testHost+"/api/oauth/google/start", "same-origin")
	cb := idp.authorize(t, rec.Header().Get("Location"), "g-111")
	thief := &browser{t: t, h: h, cookies: map[string]string{}}
	if loc := thief.nav(cb, "cross-site").Header().Get("Location"); loc != "/#/login?e=expired" {
		t.Fatalf("callback without cookie -> %q", loc)
	}
	if loc := other.nav(cb, "cross-site").Header().Get("Location"); loc != "/#/login?e=expired" {
		t.Fatalf("replayed state -> %q", loc)
	}

	// A Google account linked to admin can't be linked to someone else.
	hash, _ := auth.HashPassword("second admin passphrase")
	_ = s.Store.Update(false, func(st *store.State) error {
		st.Users = append(st.Users, store.User{ID: store.NewID(), Username: "pat", PasswordHash: hash, CreatedAt: time.Now()})
		return nil
	})
	pb := login(t, h, "pat", "second admin passphrase")
	if loc := oauthRound(t, pb, idp, "google", "link", "g-111"); loc != "/#/accounts?e=in_use" {
		t.Fatalf("double link -> %q", loc)
	}
	// Reauth with someone else's Google account fails.
	if loc := oauthRound(t, pb, idp, "google", "reauth", "g-111"); loc != "/#/accounts?e=mismatch" {
		t.Fatalf("reauth mismatch -> %q", loc)
	}
}

func TestAppleClientSecretAndLogin(t *testing.T) {
	s, h := newTestServer(t)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(ec)
	p8 := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	idp := newMockIdP(t, "com.example.sipdeck", func(sec string) bool {
		// Verify the ES256 client secret like Apple does.
		parts := strings.Split(sec, ".")
		if len(parts) != 3 {
			return false
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		var claims map[string]any
		cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
		json.Unmarshal(cb, &claims)
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		r, sg := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
		return len(sig) == 64 && ecdsa.Verify(&ec.PublicKey, sum[:], r, sg) && claims["iss"] == "ABCDE12345" && claims["sub"] == "com.example.sipdeck"
	})
	old := oidcIssuers["apple"]
	oidcIssuers["apple"] = idp.srv.URL
	t.Cleanup(func() { oidcIssuers["apple"] = old })
	s.HTTPClient = idp.srv.Client()

	b := login(t, h, "admin", "correct horse battery")
	rec, _ := b.do("PUT", "/api/auth/settings", map[string]string{"public_url": "https://" + testHost, "apple_services_id": "com.example.sipdeck",
		"apple_team_id": "ABCDE12345", "apple_key_id": "KEY1234567", "apple_private_key": "-----BEGIN PRIVATE KEY-----\nnot a key\n-----END PRIVATE KEY-----"})
	if rec.Code != 422 {
		t.Fatalf("bad apple key accepted: %d", rec.Code)
	}
	rec, _ = b.do("PUT", "/api/auth/settings", map[string]string{"public_url": "https://" + testHost, "apple_services_id": "com.example.sipdeck",
		"apple_team_id": "ABCDE12345", "apple_key_id": "KEY1234567", "apple_private_key": p8})
	if rec.Code != 200 {
		t.Fatalf("apple settings: %d %s", rec.Code, rec.Body.String())
	}
	start := b.nav("https://"+testHost+"/api/oauth/apple/start?mode=link", "same-origin").Header().Get("Location")
	if !strings.Contains(start, "response_mode=query") || strings.Contains(start, "code_challenge") {
		t.Fatalf("apple authorize URL %q", start)
	}
	cb := idp.authorize(t, start, "apple-001")
	if loc := b.nav(cb, "cross-site").Header().Get("Location"); loc != "/#/accounts?ok=linked" {
		t.Fatalf("apple link -> %q", loc)
	}
	anon := &browser{t: t, h: h, cookies: map[string]string{}}
	if loc := oauthRound(t, anon, idp, "apple", "login", "apple-001"); loc != "/#/" {
		t.Fatalf("apple login -> %q", loc)
	}
}

func TestOAuthNeedsPublicHost(t *testing.T) {
	_, h := newTestServer(t)
	b := &browser{t: t, h: h, cookies: map[string]string{}}
	req := httptest.NewRequest("GET", "https://192.168.1.5:8443/api/oauth/google/start", nil)
	req.RemoteAddr = "192.168.1.20:1"
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	if loc := rec.Header().Get("Location"); loc != "/#/login?e=not_configured" && loc != "/#/login?e=host" {
		t.Fatalf("got %q", loc)
	}
}
