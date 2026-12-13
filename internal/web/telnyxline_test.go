package web

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/config"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/telnyxline"
	"github.com/gorick1/Sip/internal/telnyxline/fake"
)

// telnyxServer is a test server pointed at a fake Telnyx.
func telnyxServer(t *testing.T) (*Server, http.Handler, *fake.Telnyx, *bytes.Buffer) {
	t.Helper()
	f := fake.New()
	t.Cleanup(f.Close)
	s, _ := newTestServer(t)
	logs := &bytes.Buffer{}
	s.Log = slog.New(slog.NewTextHandler(io.MultiWriter(logs), nil))
	s.Cfg = &config.Config{TelnyxURL: f.URL}
	s.Audit = &audit.Log{Dir: t.TempDir()}
	// Always aim at the fake, never at the real Telnyx.
	if f.URL == "" {
		t.Fatal("the fake Telnyx has no address")
	}
	s.Telnyx = &telnyxline.Holder{BaseURL: f.URL}
	return s, s.Handler(), f, logs
}

// signinReq sends POST /api/telnyx/signin as if the page was opened at host.
func signinReq(b *browser, host, xfp, ret string) (*httptest.ResponseRecorder, map[string]any) {
	body, _ := json.Marshal(map[string]string{"return": ret})
	scheme := "https"
	if xfp != "" {
		scheme = xfp
	}
	req := httptest.NewRequest("POST", scheme+"://"+host+"/api/telnyx/signin", bytes.NewReader(body))
	req.Host = host
	req.RemoteAddr = "192.168.1.20:5555"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", scheme+"://"+host)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-CSRF-Token", b.csrf)
	if xfp != "" {
		req.Header.Set("X-Forwarded-Proto", xfp)
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

// callback plays Telnyx sending the person back: no cookie, as SameSite=Strict makes it.
func callback(h http.Handler, query string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "https://"+testHost+"/api/telnyx/callback?"+query, nil)
	req.Host = testHost
	req.RemoteAddr = "192.168.1.20:5555"
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// signIn runs the whole sign-in as the browser would and returns the callback answer.
func signIn(t *testing.T, b *browser, h http.Handler, f *fake.Telnyx, ret string) *httptest.ResponseRecorder {
	t.Helper()
	rec, out := signinReq(b, testHost, "", ret)
	if rec.Code != 200 {
		t.Fatalf("signin: %d %s", rec.Code, rec.Body.String())
	}
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Get(out["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 {
		t.Fatalf("authorize answered %d for %s", resp.StatusCode, out["url"])
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	return callback(h, loc.RawQuery)
}

func TestSigninRefusesPlainHTTP(t *testing.T) {
	s, _, _, _ := telnyxServer(t)
	s.Cfg.DisableTLS, s.Cfg.TrustedProxy = true, true
	h := s.Handler()
	b := login(t, h, "admin", "correct horse battery")
	rec, out := signinReq(b, "192.168.1.50:8080", "http", "wizard")
	if rec.Code != 422 || !strings.Contains(out["error"].(string), "https address") {
		t.Fatalf("plain http on a home address: %d %v", rec.Code, out)
	}
	rec, _ = signinReq(b, "127.0.0.1:8080", "http", "wizard")
	if rec.Code != 200 {
		t.Fatalf("plain http on this computer: %d %s", rec.Code, rec.Body.String())
	}
	// Behind a trusted proxy that says https, a home address is fine.
	rec, _ = signinReq(b, "192.168.1.50:8080", "https", "wizard")
	if rec.Code != 200 {
		t.Fatalf("proxy https: %d %s", rec.Code, rec.Body.String())
	}
	// A proxy we weren't told to trust can't say so.
	s.Cfg.TrustedProxy = false
	rec, _ = signinReq(b, "192.168.1.50:8080", "https", "wizard")
	if rec.Code != 422 {
		t.Fatalf("untrusted X-Forwarded-Proto was believed: %d", rec.Code)
	}
}

func TestTelnyxErrorReply(t *testing.T) {
	_, h, _, _ := telnyxServer(t)
	b := login(t, h, "admin", "correct horse battery")
	rec, out := signinReq(b, testHost, "", "trunks")
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	u, _ := url.Parse(out["url"].(string))
	state := u.Query().Get("state")
	rec = callback(h, "error=access_denied&state="+url.QueryEscape(state))
	if rec.Code != 303 || rec.Header().Get("Location") != "/#/trunks?telnyx=error&why=denied" {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Location"))
	}
	_, st := b.do("GET", "/api/telnyx/status", nil)
	if st["signed_in"] != false {
		t.Fatal("an error reply left a sign-in")
	}
	// The state is spent: a code with it now gets nothing.
	rec = callback(h, "code=whatever&state="+url.QueryEscape(state))
	if rec.Header().Get("Location") != "/#/trunks?telnyx=error&why=state" {
		t.Fatalf("%q", rec.Header().Get("Location"))
	}
}

func TestCallbackAcrossSessions(t *testing.T) {
	_, h, f, _ := telnyxServer(t)
	a := login(t, h, "admin", "correct horse battery")
	b := login(t, h, "admin", "correct horse battery")
	rec := signIn(t, a, h, f, "wizard")
	if rec.Header().Get("Location") != "/#/wizard?telnyx=ok" {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, st := a.do("GET", "/api/telnyx/status", nil); st["signed_in"] != true {
		t.Fatalf("A not signed in: %v", st)
	}
	if _, st := b.do("GET", "/api/telnyx/status", nil); st["signed_in"] != false {
		t.Fatalf("B sees A's sign-in: %v", st)
	}
	// Signing A out of SipDeck forgets the sign-in and revokes it.
	a.do("POST", "/api/logout", nil)
	select {
	case <-f.Revoked:
	case <-time.After(3 * time.Second):
		t.Fatal("not revoked when the session ended")
	}
}

func TestOAuthClientReused(t *testing.T) {
	s, h, f, _ := telnyxServer(t)
	b := login(t, h, "admin", "correct horse battery")
	signinReq(b, testHost, "", "wizard")
	signinReq(b, testHost, "", "trunks")
	if f.Registered != 1 {
		t.Fatalf("registered %d times", f.Registered)
	}
	// Telnyx forgets the client once: the next sign-in registers again and works.
	f.ForgetClientNext(1)
	if rec, out := signinReq(b, testHost, "", "wizard"); rec.Code != 200 || out["url"] == nil {
		t.Fatalf("after Telnyx forgot the client: %d %s", rec.Code, rec.Body.String())
	}
	if f.Registered != 2 {
		t.Fatalf("registered %d times, want 2", f.Registered)
	}
	s.Store.Read(func(st *store.State) {
		if len(st.Settings.TelnyxOAuthClients) != 1 {
			t.Fatalf("clients: %v", st.Settings.TelnyxOAuthClients)
		}
	})
}

// A sign-in, a key, a failed request and a backup leave no token anywhere.
func TestTokenNeverPersisted(t *testing.T) {
	s, h, f, logs := telnyxServer(t)
	dir := t.TempDir()
	s.Cfg.DataDir, s.Cfg.SoundsDir, s.Cfg.VoicemailDir = dir, t.TempDir(), t.TempDir()
	b := login(t, h, "admin", "correct horse battery")
	if rec := signIn(t, b, h, f, "trunks"); rec.Header().Get("Location") != "/#/trunks?telnyx=ok" {
		t.Fatalf("%q", rec.Header().Get("Location"))
	}
	f.APIKeys["KEY0123456789SECRET"] = true
	c := login(t, h, "admin", "correct horse battery")
	if rec, _ := c.do("POST", "/api/telnyx/key", map[string]string{"key": "KEY0123456789SECRET"}); rec.Code != 200 {
		t.Fatalf("key: %d %s", rec.Code, rec.Body.String())
	}
	// A key Telnyx refuses is reported without being repeated.
	rec, _ := c.do("POST", "/api/telnyx/key", map[string]string{"key": "BADKEY0123456789"})
	if rec.Code == 200 || strings.Contains(rec.Body.String(), "BADKEY0123456789") {
		t.Fatalf("bad key: %d %s", rec.Code, rec.Body.String())
	}
	if err := s.Store.Update(false, func(st *store.State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := backup.Create(t.Context(), &buf, "a backup passphrase 1", s.Store.Snapshot(),
		backup.Sources{DataDir: dir, SoundsDir: s.Cfg.SoundsDir, VoicemailDir: s.Cfg.VoicemailDir}, backup.Options{}); err != nil {
		t.Fatal(err)
	}
	var texts [][]byte
	texts = append(texts, buf.Bytes(), logs.Bytes())
	filepath.Walk(s.Cfg.DataDir, func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			b, _ := os.ReadFile(p)
			texts = append(texts, b)
		}
		return nil
	})
	state, _ := json.Marshal(s.Store.Snapshot())
	texts = append(texts, state)
	entries, _ := s.Audit.Find(audit.Query{Limit: 500})
	ab, _ := json.Marshal(entries)
	texts = append(texts, ab)
	if len(f.TokensGiven) == 0 {
		t.Fatal("no tokens were handed out")
	}
	secrets := append([]string{"KEY0123456789SECRET", "BADKEY0123456789"}, f.TokensGiven...)
	for _, sec := range secrets {
		for i, tx := range texts {
			if bytes.Contains(tx, []byte(sec)) {
				t.Errorf("%q found in text %d", sec, i)
			}
		}
	}
	_ = fstest.MapFS{}
}

// ---- making the line, moving the number ----

type lineEnv struct {
	s *Server
	h http.Handler
	f *fake.Telnyx
	b *browser
}

func newLineEnv(t *testing.T) *lineEnv {
	s, h, f, _ := telnyxServer(t)
	f.AddConn("old-1", "Old system", "prof-1", true)
	f.AddNumber("n-used", "+15555550101", "old-1")
	f.AddNumber("n-free", "+15555550102", "")
	f.Profiles = []fake.Profile{{ID: "prof-1", Name: "Main"}}
	b := login(t, h, "admin", "correct horse battery")
	if rec := signIn(t, b, h, f, "trunks"); rec.Header().Get("Location") != "/#/trunks?telnyx=ok" {
		t.Fatalf("sign-in: %q", rec.Header().Get("Location"))
	}
	return &lineEnv{s, h, f, b}
}

func (e *lineEnv) line(t *testing.T, number string, confirm bool) (int, map[string]any) {
	t.Helper()
	rec, out := e.b.do("POST", "/api/telnyx/line", map[string]any{"number_id": number, "confirm": confirm})
	return rec.Code, out
}

func (e *lineEnv) trunk(t *testing.T, i int) store.Trunk {
	t.Helper()
	var tr store.Trunk
	e.s.Store.Read(func(st *store.State) {
		if i < len(st.Trunks) {
			tr = st.Trunks[i]
		}
	})
	return tr
}

func countTrunks(s *Server) (n int) {
	s.Store.Read(func(st *store.State) { n = len(st.Trunks) })
	return
}

func TestRetryReusesConnection(t *testing.T) {
	e := newLineEnv(t)
	e.f.FailPatch = 1
	code, out := e.line(t, "n-free", true)
	if code != 502 || out["made"] == nil {
		t.Fatalf("first try: %d %v", code, out)
	}
	code, out = e.line(t, "n-free", true)
	if code != 200 || out["moved"] != true {
		t.Fatalf("retry: %d %v", code, out)
	}
	if n := e.f.Count("POST", "/v2/credential_connections"); n != 1 {
		t.Fatalf("%d connections made", n)
	}
	if countTrunks(e.s) != 1 {
		t.Fatalf("%d lines", countTrunks(e.s))
	}
	tr := e.trunk(t, 0)
	if e.f.NumberByID("n-free").ConnectionID != tr.TelnyxConnectionID || !tr.TelnyxMoved {
		t.Fatalf("number on %q, trunk %+v", e.f.NumberByID("n-free").ConnectionID, tr)
	}
	// Outgoing rules were made once.
	e.s.Store.Read(func(st *store.State) {
		if len(st.OutboundRoutes) != 2 {
			t.Fatalf("%d outgoing rules", len(st.OutboundRoutes))
		}
	})
}

func TestSavedConnectionGoneMakesNew(t *testing.T) {
	e := newLineEnv(t)
	if code, out := e.line(t, "n-free", true); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	first := e.trunk(t, 0).TelnyxConnectionID
	e.f.Drop(first)
	if code, out := e.line(t, "n-free", true); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if n := e.f.Count("POST", "/v2/credential_connections"); n != 2 {
		t.Fatalf("%d connections made", n)
	}
	tr := e.trunk(t, 0)
	if countTrunks(e.s) != 1 || tr.TelnyxConnectionID == first || e.f.Conns[tr.TelnyxConnectionID].Name != "SipDeck" {
		t.Fatalf("trunk %+v", tr)
	}
	if e.f.NumberByID("n-free").ConnectionID != tr.TelnyxConnectionID {
		t.Fatal("the number wasn't connected to the new connection")
	}
}

func TestNameTakenUsesNextName(t *testing.T) {
	e := newLineEnv(t)
	e.f.AddConn("theirs", "SipDeck", "prof-1", true)
	if code, out := e.line(t, "n-free", true); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if c := e.f.Conns[e.trunk(t, 0).TelnyxConnectionID]; c == nil || c.Name != "SipDeck 2" {
		t.Fatalf("connection %+v", c)
	}
	if e.f.Conns["theirs"].Name != "SipDeck" {
		t.Fatal("someone else's connection changed")
	}
}

func TestUsedNumberNotMoved(t *testing.T) {
	e := newLineEnv(t)
	code, out := e.line(t, "n-used", true)
	if code != 200 || out["moved"] != false {
		t.Fatalf("%d %v", code, out)
	}
	if e.f.Count("PATCH", "/v2/phone_numbers/") != 0 || e.f.NumberByID("n-used").ConnectionID != "old-1" {
		t.Fatal("a number in use was moved when the line was made")
	}
	// The new connection uses the profile of the number's old one.
	if c := e.f.Conns[e.trunk(t, 0).TelnyxConnectionID]; c == nil || c.ProfileID != "prof-1" {
		t.Fatalf("%+v", c)
	}
}

func TestMoveAndMoveBack(t *testing.T) {
	e := newLineEnv(t)
	e.line(t, "n-used", true)
	tr := e.trunk(t, 0)
	path := "/api/trunks/" + tr.ID + "/telnyx/"
	rec, out := e.b.do("POST", path+"move", map[string]any{})
	if rec.Code != 200 || out["plan"] == nil || e.f.NumberByID("n-used").ConnectionID != "old-1" {
		t.Fatalf("plan: %d %v", rec.Code, out)
	}
	if rec, out = e.b.do("POST", path+"move", map[string]any{"confirm": true}); rec.Code != 200 {
		t.Fatalf("move: %d %v", rec.Code, out)
	}
	tr = e.trunk(t, 0)
	if e.f.NumberByID("n-used").ConnectionID != tr.TelnyxConnectionID || tr.TelnyxPrevConnectionID != "old-1" || !tr.TelnyxMoved {
		t.Fatalf("after move: %+v on %q", tr, e.f.NumberByID("n-used").ConnectionID)
	}
	if rec, out = e.b.do("POST", path+"move-back", map[string]any{"confirm": true}); rec.Code != 200 {
		t.Fatalf("move back: %d %v", rec.Code, out)
	}
	tr = e.trunk(t, 0)
	if e.f.NumberByID("n-used").ConnectionID != "old-1" || tr.TelnyxMoved || tr.TelnyxPrevConnectionID != "" {
		t.Fatalf("after move back: %+v on %q", tr, e.f.NumberByID("n-used").ConnectionID)
	}
	// Moved back, so there is nothing more to move back.
	if rec, _ = e.b.do("POST", path+"move-back", map[string]any{"confirm": true}); rec.Code != 409 {
		t.Fatalf("second move back: %d", rec.Code)
	}
}

func TestMoveBackRefusedWhenNotMoved(t *testing.T) {
	e := newLineEnv(t)
	e.line(t, "n-used", true)
	tr := e.trunk(t, 0)
	before := len(e.f.Writes())
	if rec, _ := e.b.do("POST", "/api/trunks/"+tr.ID+"/telnyx/move-back", map[string]any{"confirm": true}); rec.Code != 409 {
		t.Fatalf("a number SipDeck didn't move: %d", rec.Code)
	}
	// A line made by hand can't claim a connection or a number.
	rec, out := e.b.do("POST", "/api/trunks", map[string]any{"name": "Mine", "kind": "generic", "host": "sip.example.invalid", "port": 5060,
		"transport": "udp", "codecs": []string{"ulaw"}, "enabled": true, "telnyx_connection_id": "old-1", "telnyx_number_id": "n-used",
		"telnyx_prev_connection_id": "old-1", "telnyx_moved": true})
	if rec.Code != 201 {
		t.Fatalf("add trunk: %d %v", rec.Code, out)
	}
	id, _ := out["id"].(string)
	if rec, _ := e.b.do("POST", "/api/trunks/"+id+"/telnyx/move-back", map[string]any{"confirm": true}); rec.Code != 409 {
		t.Fatalf("a hand-made line moved a number back: %d", rec.Code)
	}
	if rec, _ := e.b.do("POST", "/api/trunks/"+id+"/telnyx/move", map[string]any{"confirm": true}); rec.Code != 409 {
		t.Fatalf("a hand-made line moved a number: %d", rec.Code)
	}
	if len(e.f.Writes()) != before {
		t.Fatal("something was written at Telnyx")
	}
}

// Telnyx applies the move but the answer is lost: the way back is kept.
func TestMoveWithLostAnswerKeepsWayBack(t *testing.T) {
	e := newLineEnv(t)
	e.line(t, "n-used", true)
	tr := e.trunk(t, 0)
	path := "/api/trunks/" + tr.ID + "/telnyx/"
	e.f.FailPatchApplied = 1
	if rec, out := e.b.do("POST", path+"move", map[string]any{"confirm": true}); rec.Code != 200 {
		t.Fatalf("move: %d %v", rec.Code, out)
	}
	tr = e.trunk(t, 0)
	if !tr.TelnyxMoved || tr.TelnyxPrevConnectionID != "old-1" {
		t.Fatalf("after a lost answer: %+v", tr)
	}
	if rec, out := e.b.do("POST", path+"move-back", map[string]any{"confirm": true}); rec.Code != 200 || e.f.NumberByID("n-used").ConnectionID != "old-1" {
		t.Fatalf("move back: %d %v", rec.Code, out)
	}
}

// A move that really fails changes nothing but never forgets the old connection.
func TestFailedMoveKeepsPrev(t *testing.T) {
	e := newLineEnv(t)
	e.line(t, "n-used", true)
	tr := e.trunk(t, 0)
	path := "/api/trunks/" + tr.ID + "/telnyx/"
	e.f.FailPatch = 1
	if rec, _ := e.b.do("POST", path+"move", map[string]any{"confirm": true}); rec.Code != 502 {
		t.Fatalf("%d", rec.Code)
	}
	tr = e.trunk(t, 0)
	if tr.TelnyxMoved || tr.TelnyxPrevConnectionID != "old-1" || e.f.NumberByID("n-used").ConnectionID != "old-1" {
		t.Fatalf("%+v", tr)
	}
	if rec, _ := e.b.do("POST", path+"move", map[string]any{"confirm": true}); rec.Code != 200 {
		t.Fatalf("second try: %d", rec.Code)
	}
	if rec, _ := e.b.do("POST", path+"move-back", map[string]any{"confirm": true}); rec.Code != 200 || e.f.NumberByID("n-used").ConnectionID != "old-1" {
		t.Fatalf("move back: %d", rec.Code)
	}
}

// The connection was made but saving the line failed: the retry reuses it.
func TestRetryAfterSaveFailureReusesConnection(t *testing.T) {
	e := newLineEnv(t)
	e.f.SetE164("n-free", "+1555 555 0102") // makes the line fail validation when saved
	if code, _ := e.line(t, "n-free", true); code != 502 {
		t.Fatalf("first try: %d", code)
	}
	if countTrunks(e.s) != 0 || e.f.Count("POST", "/v2/credential_connections") != 1 {
		t.Fatal("expected a connection and no line")
	}
	e.f.SetE164("n-free", "+15555550102")
	if code, out := e.line(t, "n-free", true); code != 200 {
		t.Fatalf("retry: %d %v", code, out)
	}
	if n := e.f.Count("POST", "/v2/credential_connections"); n != 1 {
		t.Fatalf("%d connections made", n)
	}
	if c := e.f.Conns[e.trunk(t, 0).TelnyxConnectionID]; c == nil || c.Name != "SipDeck" {
		t.Fatalf("%+v", c)
	}
}

// Plan requests and confirmed requests at once (run with -race).
func TestPlanAndConfirmTogether(t *testing.T) {
	e := newLineEnv(t)
	e.f.SetE164("n-free", "+1555 555 0102") // the confirmed one fails after making a connection
	done := make(chan struct{}, 2)
	for _, confirm := range []bool{true, false} {
		go func(c bool) {
			for i := 0; i < 5; i++ {
				(&browser{t: t, h: e.h, cookies: e.b.cookies, csrf: e.b.csrf}).do("POST", "/api/telnyx/line", map[string]any{"number_id": "n-free", "confirm": c})
			}
			done <- struct{}{}
		}(confirm)
	}
	<-done
	<-done
}

// Two presses at once make one connection.
func TestLineRequestsOneAtATime(t *testing.T) {
	e := newLineEnv(t)
	done := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			rec, _ := (&browser{t: t, h: e.h, cookies: e.b.cookies, csrf: e.b.csrf}).do("POST", "/api/telnyx/line", map[string]any{"number_id": "n-free", "confirm": true})
			done <- rec.Code
		}()
	}
	<-done
	<-done
	if n := e.f.Count("POST", "/v2/credential_connections"); n != 1 || countTrunks(e.s) != 1 {
		t.Fatalf("%d connections, %d lines", n, countTrunks(e.s))
	}
}

func TestMoveNeedsSignIn(t *testing.T) {
	e := newLineEnv(t)
	e.line(t, "n-used", true)
	tr := e.trunk(t, 0)
	other := login(t, e.h, "admin", "correct horse battery") // a different session
	before := len(e.f.Writes())
	rec, out := other.do("POST", "/api/trunks/"+tr.ID+"/telnyx/move", map[string]any{"confirm": true})
	if rec.Code != 401 || out["error"] != "Sign in with Telnyx again to move your number" {
		t.Fatalf("%d %v", rec.Code, out)
	}
	if len(e.f.Writes()) != before || e.f.NumberByID("n-used").ConnectionID != "old-1" {
		t.Fatal("a number moved without a sign-in")
	}
}

func TestPlanChangesNothing(t *testing.T) {
	e := newLineEnv(t)
	before := len(e.f.Writes())
	code, out := e.line(t, "n-free", false)
	if code != 200 || out["plan"] == nil {
		t.Fatalf("%d %v", code, out)
	}
	if code, out = e.line(t, "n-used", false); code != 200 || out["plan"] == nil {
		t.Fatalf("%d %v", code, out)
	}
	if len(e.f.Writes()) != before || countTrunks(e.s) != 0 {
		t.Fatal("asking what would happen changed something")
	}
}

func TestNoForeignWrites(t *testing.T) {
	e := newLineEnv(t)
	e.line(t, "n-used", true)
	e.line(t, "n-free", true)
	tr := e.trunk(t, 0)
	e.b.do("POST", "/api/trunks/"+tr.ID+"/telnyx/move", map[string]any{"confirm": true})
	e.b.do("POST", "/api/trunks/"+tr.ID+"/telnyx/move-back", map[string]any{"confirm": true})
	e.b.do("POST", "/api/telnyx/signout", nil)
	for _, r := range e.f.Writes() {
		ok := r.Path == "/v2/credential_connections" && r.Method == "POST" ||
			r.Method == "PATCH" && (r.Path == "/v2/phone_numbers/n-used" || r.Path == "/v2/phone_numbers/n-free") ||
			strings.HasPrefix(r.Path, "/v2/oauth/")
		if !ok {
			t.Errorf("unexpected write %s %s", r.Method, r.Path)
		}
	}
	// "Old system" is untouched.
	if c := e.f.Conns["old-1"]; c == nil || c.Name != "Old system" {
		t.Fatal("a connection that isn't SipDeck's changed")
	}
}
