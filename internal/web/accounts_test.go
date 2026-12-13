package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Telnyx is never reachable from tests: this address can't resolve.
	s := &Server{Cfg: &config.Config{TelnyxURL: "http://telnyx.example.invalid"}, Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Static: fstest.MapFS{}}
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

	// Removing people needs a recent sign-in too.
	ageSessions(s)
	if rec, _ := b.do("DELETE", "/api/users/"+samID, nil); rec.Code != 403 {
		t.Fatalf("delete without reauth: %d", rec.Code)
	}
}

// Secrets that let someone act as a phone need a fresh sign-in.
func TestSecretsNeedRecentSignIn(t *testing.T) {
	s, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")
	ageSessions(s)
	if rec, out := b.do("GET", "/api/provisioning", nil); rec.Code != 200 || out["password"] != nil || !strings.Contains(out["url"].(string), Mask) {
		t.Fatalf("provisioning info shows the password: %d %v", rec.Code, out)
	}
	for _, path := range []string{"/api/extensions/nope/reveal", "/api/provisioning/rotate", "/api/provisioning/reveal"} {
		rec, out := b.do("POST", path, nil)
		if rec.Code != 403 || out["reauth"] != true {
			t.Fatalf("%s without a fresh sign-in: %d %v", path, rec.Code, out)
		}
	}
	if rec, _ := b.do("POST", "/api/reauth", map[string]string{"password": "correct horse battery"}); rec.Code != 200 {
		t.Fatalf("reauth: %d", rec.Code)
	}
	if rec, _ := b.do("POST", "/api/extensions/nope/reveal", nil); rec.Code != 404 {
		t.Fatalf("reveal after reauth: %d", rec.Code)
	}
	if rec, _ := b.do("POST", "/api/provisioning/rotate", nil); rec.Code != 200 {
		t.Fatalf("rotate after reauth: %d", rec.Code)
	}
	var pw string
	s.Store.Read(func(st *store.State) { pw = st.Provisioning.Password })
	if rec, out := b.do("POST", "/api/provisioning/reveal", nil); rec.Code != 200 || out["password"] != pw || !strings.Contains(out["url"].(string), ":"+pw+"@") {
		t.Fatalf("reveal after reauth: %d %v", rec.Code, out)
	}
}
