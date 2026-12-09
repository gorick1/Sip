package web

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

func TestTwoStepSignIn(t *testing.T) {
	s, h := newTestServer(t)
	s.Audit = &audit.Log{Dir: filepath.Join(t.TempDir(), "audit")}
	b := login(t, h, "admin", "correct horse battery")

	// Setup needs a recent sign-in.
	ageSessions(s)
	if rec, _ := b.do("POST", "/api/totp/start", map[string]any{}); rec.Code != 403 {
		t.Fatalf("start without recent sign-in: %d", rec.Code)
	}
	b = login(t, h, "admin", "correct horse battery")
	rec, out := b.do("POST", "/api/totp/start", map[string]any{})
	if rec.Code != 200 || !strings.HasPrefix(out["qr"].(string), "data:image/png;base64,") {
		t.Fatalf("start: %d %v", rec.Code, out)
	}
	secret := strings.ReplaceAll(out["secret"].(string), " ", "")
	if rec, _ := b.do("POST", "/api/totp/enable", map[string]any{"code": "000000"}); rec.Code != 422 {
		t.Fatalf("wrong code enabled it: %d", rec.Code)
	}
	rec, out = b.do("POST", "/api/totp/enable", map[string]any{"code": auth.TOTPCode(secret, time.Now())})
	if rec.Code != 200 {
		t.Fatalf("enable: %d %v", rec.Code, out)
	}
	codes := out["recovery_codes"].([]any)
	if len(codes) != 10 {
		t.Fatal(codes)
	}
	// Nothing secret comes back from the account endpoints.
	for _, p := range []string{"/api/account", "/api/users"} {
		rec, _ := b.do("GET", p, nil)
		if strings.Contains(rec.Body.String(), secret) || strings.Contains(rec.Body.String(), codes[0].(string)) {
			t.Fatalf("%s leaks the secret", p)
		}
	}
	if _, acct := b.do("GET", "/api/account", nil); acct["totp"] != true || acct["recovery_left"].(float64) != 10 {
		t.Fatal(acct)
	}

	// The password alone now gives a ticket, not a session.
	nb := &browser{t: t, h: h, cookies: map[string]string{}}
	rec, out = nb.do("POST", "/api/login", map[string]string{"username": "admin", "password": "correct horse battery"})
	if rec.Code != 200 || out["totp_required"] != true || out["authenticated"] == true || len(nb.cookies) != 0 {
		t.Fatalf("login with 2-step: %d %v %v", rec.Code, out, nb.cookies)
	}
	ticket := out["ticket"].(string)
	if rec, _ := nb.do("GET", "/api/extensions", nil); rec.Code != 401 {
		t.Fatal("ticket gave access")
	}
	if rec, _ := nb.do("POST", "/api/login/totp", map[string]string{"ticket": ticket, "code": "123456"}); rec.Code != 401 {
		t.Fatalf("wrong code: %d", rec.Code)
	}
	// The code used to turn it on can't be used again (same step).
	if rec, _ := nb.do("POST", "/api/login/totp", map[string]string{"ticket": "made-up", "code": auth.TOTPCode(secret, time.Now())}); rec.Code != 401 {
		t.Fatal("made-up ticket accepted")
	}
	// A recovery code works once.
	rec, out = nb.do("POST", "/api/login/totp", map[string]string{"ticket": ticket, "code": codes[0].(string)})
	if rec.Code != 200 || out["authenticated"] != true || out["recovery_left"].(float64) != 9 {
		t.Fatalf("recovery login: %d %v", rec.Code, out)
	}
	if rec, _ := nb.do("POST", "/api/login/totp", map[string]string{"ticket": ticket, "code": codes[1].(string)}); rec.Code != 401 {
		t.Fatal("ticket used twice")
	}
	nb2 := &browser{t: t, h: h, cookies: map[string]string{}}
	_, out = nb2.do("POST", "/api/login", map[string]string{"username": "admin", "password": "correct horse battery"})
	if rec, _ := nb2.do("POST", "/api/login/totp", map[string]string{"ticket": out["ticket"].(string), "code": codes[0].(string)}); rec.Code != 401 {
		t.Fatal("recovery code used twice")
	}
	// Five wrong codes end the ticket.
	t2 := out["ticket"].(string)
	for i := 0; i < 5; i++ {
		nb2.do("POST", "/api/login/totp", map[string]string{"ticket": t2, "code": "000000"})
	}
	if rec, _ := nb2.do("POST", "/api/login/totp", map[string]string{"ticket": t2, "code": codes[2].(string)}); rec.Code != 401 && rec.Code != 429 {
		t.Fatalf("ticket survived 5 wrong codes: %d", rec.Code)
	}

	// Wrong codes count towards the account lockout, like wrong passwords.
	nb3 := &browser{t: t, h: h, cookies: map[string]string{}}
	if rec, _ := nb3.do("POST", "/api/login", map[string]string{"username": "admin", "password": "correct horse battery"}); rec.Code != 429 {
		t.Fatalf("not locked out after wrong codes: %d", rec.Code)
	}
	s.limiter = auth.NewLimiter()

	// Turning it off needs a code.
	b = login2(t, s, h, secret)
	if rec, _ := b.do("POST", "/api/totp/disable", map[string]any{"code": "000000"}); rec.Code != 422 {
		t.Fatalf("disabled with a wrong code: %d", rec.Code)
	}
	if rec, _ := b.do("POST", "/api/totp/disable", map[string]any{"code": codes[3].(string)}); rec.Code != 200 {
		t.Fatalf("disable: %d", rec.Code)
	}
	if b := login(t, h, "admin", "correct horse battery"); b == nil {
		t.Fatal()
	}

	// The activity log has the sign-ins and changes, no secrets.
	entries, _ := s.Audit.Find(audit.Query{})
	var acts []string
	for _, e := range entries {
		acts = append(acts, e.Action)
	}
	all := strings.Join(acts, "|")
	for _, want := range []string{"Turned on two-step sign-in", "Signed in with a recovery code", "Sign-in failed", "Turned off two-step sign-in", "Started setting up two-step sign-in"} {
		if !strings.Contains(all, want) {
			t.Fatalf("activity log lacks %q: %s", want, all)
		}
	}
	for _, e := range entries {
		if strings.Contains(e.Detail+e.Target, secret) {
			t.Fatal("secret in the activity log")
		}
	}
}

// login2 signs in with password + current code (waiting for a fresh step
// if this step's code was already used).
func login2(t *testing.T, s *Server, h http.Handler, secret string) *browser {
	t.Helper()
	var last int64
	s.Store.Read(func(st *store.State) { last = st.Users[0].TOTPStep })
	for time.Now().Unix()/30 <= last {
		time.Sleep(500 * time.Millisecond)
	}
	b := &browser{t: t, h: h, cookies: map[string]string{}}
	_, out := b.do("POST", "/api/login", map[string]string{"username": "admin", "password": "correct horse battery"})
	rec, out := b.do("POST", "/api/login/totp", map[string]string{"ticket": out["ticket"].(string), "code": auth.TOTPCode(secret, time.Now())})
	if rec.Code != 200 {
		t.Fatalf("login with code: %d %v", rec.Code, out)
	}
	return b
}

func TestActivityLogMiddleware(t *testing.T) {
	s, h := newTestServer(t)
	s.Audit = &audit.Log{Dir: filepath.Join(t.TempDir(), "audit")}
	b := login(t, h, "admin", "correct horse battery")
	rec, out := b.do("POST", "/api/extensions", map[string]any{"number": "150", "name": "Garage", "codecs": []string{"ulaw"}, "max_contacts": 1})
	if rec.Code != 201 {
		t.Fatalf("%d %v", rec.Code, out)
	}
	id := out["id"].(string)
	b.do("POST", "/api/extensions", map[string]any{"number": "x", "name": "Bad", "codecs": []string{"ulaw"}, "max_contacts": 1})
	b.do("DELETE", "/api/extensions/"+id, nil)
	b.do("POST", "/api/tts/preview", map[string]any{"text": "hi"})
	nb := &browser{t: t, h: h, cookies: map[string]string{}}
	nb.do("POST", "/api/login", map[string]string{"username": "admin", "password": "nope nope nope"})
	es, _ := s.Audit.Find(audit.Query{})
	var lines []string
	for _, e := range es {
		lines = append(lines, e.Action+"/"+e.Target+"/"+map[bool]string{true: "ok", false: "fail:" + e.Detail}[e.OK]+"/"+e.User)
	}
	got := strings.Join(lines, "\n")
	for _, want := range []string{"Sign-in failed//fail:wrong user name or password/admin", "Removed extension/150 · Garage/ok/admin",
		"Added extension//fail:", "Signed in//ok/admin"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "tts") || strings.Contains(got, "preview") {
		t.Fatal("previews are logged")
	}
	rec, out = b.do("GET", "/api/audit?failed=1", nil)
	if rec.Code != 200 || out["total"].(float64) < 2 {
		t.Fatalf("%d %v", rec.Code, out)
	}
	rec, _ = b.do("GET", "/api/audit.csv", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), "time,user,address,action,item,result,detail") {
		t.Fatal(rec.Body.String())
	}
}
