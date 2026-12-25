package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/oidc/oidctest"
	"github.com/gorick1/Sip/internal/store"
)

func ssoServer(t *testing.T) (*Server, http.Handler, *oidctest.Fake, *browser) {
	t.Helper()
	s, h := newTestServer(t)
	f := &oidctest.Fake{ClientID: "sipdeck", Secret: "shh-secret", Sub: "sub-admin", User: "garrett"}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.Issuer = srv.URL
	b := login(t, h, "admin", "correct horse battery")
	if rec, out := b.do("PUT", "/api/sso", ssoForm(f)); rec.Code != 200 || out["note"] != "" {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	return s, h, f, b
}

func ssoForm(f *oidctest.Fake) map[string]string {
	return map[string]string{"name": "Pocket ID", "issuer": f.Issuer, "client_id": f.ClientID, "client_secret": f.Secret}
}

// startSSO asks SipDeck to start and gets the way back from the login system.
func startSSO(t *testing.T, b *browser, path string, body any) string {
	t.Helper()
	rec, out := b.do("POST", path, body)
	if rec.Code != 200 {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(out["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.Header.Get("Location")
}

// back follows the way back as a browser does: a navigation from another
// site, which carries the Lax cookie but not the Strict session cookie.
func back(b *browser, loc string) string {
	sess, had := b.cookies[auth.CookieName]
	delete(b.cookies, auth.CookieName)
	rec := b.nav(loc, "cross-site")
	if _, fresh := b.cookies[auth.CookieName]; had && !fresh {
		b.cookies[auth.CookieName] = sess
	}
	return rec.Header().Get("Location")
}

func connect(t *testing.T, b *browser) {
	t.Helper()
	if got := back(b, startSSO(t, b, "/api/account/sso", map[string]any{})); got != "/#/accounts?sso=connected" {
		t.Fatalf("connect: %q", got)
	}
}

func fresh(t *testing.T, h http.Handler) *browser {
	return &browser{t: t, h: h, cookies: map[string]string{}}
}

func signedIn(b *browser) string {
	_, out := b.do("GET", "/api/session", nil)
	if out["authenticated"] != true {
		return ""
	}
	return out["username"].(string)
}

func TestSSOConnectThenSignIn(t *testing.T) {
	s, h, _, b := ssoServer(t)

	// Not connected yet: the login system vouches for them, SipDeck still says no.
	x := fresh(t, h)
	if _, out := x.do("GET", "/api/session", nil); out["sso"] != "Pocket ID" {
		t.Fatalf("sign-in page isn't told about the button: %v", out)
	}
	if got := back(x, startSSO(t, x, "/api/login/sso", nil)); got != "/#/?sso=unknown" || signedIn(x) != "" {
		t.Fatalf("unconnected login: %q signed in as %q", got, signedIn(x))
	}

	connect(t, b)
	// Two-step sign-in isn't asked for on top.
	s.Store.Update(false, func(st *store.State) error { st.Users[0].TOTPSecret = auth.NewTOTPSecret(); return nil })
	if got := back(x, startSSO(t, x, "/api/login/sso", nil)); got != "/#/" || signedIn(x) != "admin" {
		t.Fatalf("sign in: %q as %q", got, signedIn(x))
	}
	// The password still works.
	if rec, _ := fresh(t, h).do("POST", "/api/login", map[string]string{"username": "admin", "password": "correct horse battery"}); rec.Code != 200 {
		t.Fatalf("password sign-in: %d", rec.Code)
	}
}

func TestSSOBelongsToTheBrowserThatStartedIt(t *testing.T) {
	srv, h, _, b := ssoServer(t)
	connect(t, b)
	victim, attacker := fresh(t, h), fresh(t, h)
	loc := startSSO(t, attacker, "/api/login/sso", nil)
	if got := back(victim, loc); got != "/#/?sso=expired" || signedIn(victim) != "" {
		t.Fatalf("no cookie: %q", got)
	}
	startSSO(t, victim, "/api/login/sso", nil) // has a cookie of its own now
	if got := back(victim, loc); got != "/#/?sso=expired" || signedIn(victim) != "" {
		t.Fatalf("other cookie: %q", got)
	}
	// The stranger's try didn't use it up; the owner's works once.
	if got := back(attacker, loc); got != "/#/" {
		t.Fatalf("owner: %q", got)
	}
	if got := back(attacker, loc); got != "/#/?sso=expired" {
		t.Fatalf("twice: %q", got)
	}
	// Too late.
	late := startSSO(t, victim, "/api/login/sso", nil)
	srv.ssoFlows.mu.Lock()
	for _, p := range srv.ssoFlows.m {
		p.at = time.Now().Add(-ssoLife - time.Second)
	}
	srv.ssoFlows.mu.Unlock()
	if got := back(victim, late); got != "/#/?sso=expired" {
		t.Fatalf("late: %q", got)
	}
}

func TestSSOErrorsComingBack(t *testing.T) {
	_, h, f, b := ssoServer(t)
	connect(t, b)
	x := fresh(t, h)
	change := func(set func(url.Values)) string {
		u, _ := url.Parse(startSSO(t, x, "/api/login/sso", nil))
		q := u.Query()
		set(q)
		u.RawQuery = q.Encode()
		return back(x, u.String())
	}
	if got := change(func(q url.Values) { q.Del("code"); q.Set("error", "access_denied") }); got != "/#/?sso=denied" {
		t.Errorf("denied: %q", got)
	}
	if got := change(func(q url.Values) { q.Set("iss", "https://evil.example") }); got != "/#/?sso=failed" {
		t.Errorf("mix-up: %q", got)
	}
	if got := change(func(q url.Values) { q.Set("code", "guess") }); got != "/#/?sso=failed" {
		t.Errorf("bad code: %q", got)
	}
	f.WrongKey = true
	if got := change(func(url.Values) {}); got != "/#/?sso=failed" || signedIn(x) != "" {
		t.Errorf("forged: %q", got)
	}
	// Starting from another site is refused.
	req := httptest.NewRequest("POST", "https://"+testHost+"/api/login/sso", nil)
	req.Host, req.RemoteAddr = testHost, "192.168.1.20:5"
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("cross-site start: %d", rec.Code)
	}
}

func TestSSOConfirmsItsYou(t *testing.T) {
	s, _, f, b := ssoServer(t)
	connect(t, b)
	recent := func() bool { _, out := b.do("GET", "/api/account", nil); return out["recent"] == true }
	confirm := func() string { return back(b, startSSO(t, b, "/api/reauth/sso", map[string]any{})) }

	ageSessions(s)
	f.OldSignIn = true
	if got := confirm(); got != "/#/confirmed?sso=stale" || recent() {
		t.Fatalf("an old sign-in confirmed: %q", got)
	}
	f.OldSignIn, f.Sub = false, "someone-else"
	if got := confirm(); got != "/#/confirmed?sso=other" || recent() {
		t.Fatalf("someone else confirmed: %q", got)
	}
	f.Sub = "sub-admin"
	if got := confirm(); got != "/#/confirmed?sso=ok" || !recent() {
		t.Fatalf("confirm: %q", got)
	}
	// Connecting a login needs it too, or a stolen session could add its own.
	ageSessions(s)
	if rec, out := b.do("POST", "/api/account/sso", map[string]any{}); rec.Code != 403 || out["reauth"] != true {
		t.Fatalf("connect without confirming: %d", rec.Code)
	}
}

func TestSSOInviteAndNoPassword(t *testing.T) {
	s, h, f, b := ssoServer(t)
	connect(t, b)
	_, out := b.do("POST", "/api/users", map[string]string{"username": "sam", "name": "Sam"})
	link := out["invite_url"].(string)
	tok := link[strings.LastIndex(link, "/")+1:]

	x := fresh(t, h)
	// Garrett's login is taken; the link survives the mistake.
	if got := back(x, startSSO(t, x, "/api/invite/sso", map[string]string{"token": tok})); got != "/#/?sso=taken" || signedIn(x) != "" {
		t.Fatalf("taken: %q", got)
	}
	f.Sub, f.User = "sub-sam", "sam"
	loc, second := startSSO(t, x, "/api/invite/sso", map[string]string{"token": tok}), startSSO(t, x, "/api/invite/sso", map[string]string{"token": tok})
	if got := back(x, loc); got != "/#/accounts?sso=connected" || signedIn(x) != "sam" {
		t.Fatalf("invite: %q as %q", got, signedIn(x))
	}
	if got := back(x, second); got != "/#/?sso=expired" {
		t.Fatalf("link used twice: %q", got)
	}

	// Sam has no password: nothing may take away their only way in.
	if rec, _ := x.do("DELETE", "/api/account/sso", nil); rec.Code != 422 {
		t.Fatalf("disconnect: %d", rec.Code)
	}
	if rec, _ := b.do("DELETE", "/api/sso", nil); rec.Code != 422 || !strings.Contains(rec.Body.String(), "Sam") {
		t.Fatalf("turn off: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := fresh(t, h).do("POST", "/api/login", map[string]string{"username": "sam", "password": ""}); rec.Code != 401 {
		t.Fatalf("empty password: %d", rec.Code)
	}
	// They can set one, after a recent sign-in only.
	ageSessions(s)
	pw := map[string]string{"current": "", "new": "a brand new secret"}
	if rec, _ := x.do("POST", "/api/password", pw); rec.Code != 403 {
		t.Fatalf("password without confirming: %d", rec.Code)
	}
	x = fresh(t, h)
	back(x, startSSO(t, x, "/api/login/sso", nil))
	signedIn(x) // picks up the CSRF token
	if rec, _ := x.do("POST", "/api/password", pw); rec.Code != 200 {
		t.Fatalf("set password: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := x.do("DELETE", "/api/account/sso", nil); rec.Code != 200 {
		t.Fatalf("disconnect: %d", rec.Code)
	}
}

func TestSSOSettings(t *testing.T) {
	_, h, f, b := ssoServer(t)
	rec, out := b.do("GET", "/api/sso", nil)
	if strings.Contains(rec.Body.String(), f.Secret) || out["callback"] != "https://"+testHost+"/api/sso/callback" {
		t.Fatalf("settings: %s", rec.Body)
	}
	form := ssoForm(f)
	form["client_secret"] = Mask
	if rec, _ := b.do("PUT", "/api/sso", form); rec.Code != 200 {
		t.Fatalf("keep the secret: %d %s", rec.Code, rec.Body)
	}
	form["client_secret"] = "wrong"
	if rec, _ := b.do("POST", "/api/sso/test", form); rec.Code != 422 || !strings.Contains(rec.Body.String(), "client ID or secret") {
		t.Fatalf("wrong secret: %d %s", rec.Code, rec.Body)
	}
	// The saved secret never goes to a new address.
	hits := 0
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer evil.Close()
	form["client_secret"], form["issuer"] = Mask, evil.URL
	if rec, _ := b.do("POST", "/api/sso/test", form); rec.Code != 422 || hits != 0 {
		t.Fatalf("secret to a new address: %d, %d requests", rec.Code, hits)
	}
	if rec, _ := fresh(t, h).do("GET", "/api/sso", nil); rec.Code != 401 {
		t.Fatalf("settings without signing in: %d", rec.Code)
	}
	if rec, out := b.do("DELETE", "/api/sso", nil); rec.Code != 200 || out["on"] != false {
		t.Fatalf("turn off: %d", rec.Code)
	}
	if rec, _ := fresh(t, h).do("POST", "/api/login/sso", nil); rec.Code != 404 {
		t.Fatalf("start while off: %d", rec.Code)
	}
}
