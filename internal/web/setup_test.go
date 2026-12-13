package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gorick1/Sip/internal/config"
	"github.com/gorick1/Sip/internal/store"
)

func freshServer(t *testing.T, cfg *config.Config) (*Server, http.Handler) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Cfg: cfg, Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Static: fstest.MapFS{}, SetupToken: "the-code"}
	return s, s.Handler()
}

func postSetup(h http.Handler, ip, origin, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "https://"+testHost+"/api/setup", strings.NewReader(body))
	r.Host, r.RemoteAddr = testHost, ip
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestFirstAccountNeedsNoCodeAtHome(t *testing.T) {
	const good = `{"username":"garrett","password":"correct horse battery"}`
	own := "https://" + testHost

	for _, ip := range []string{"192.168.1.20:5", "127.0.0.1:5", "10.0.0.4:5", "100.101.1.2:5", "[::1]:5", "[fd00::5]:5", "[::ffff:192.168.1.9]:5"} {
		_, h := freshServer(t, &config.Config{})
		if w := postSetup(h, ip, own, good); w.Code != 200 || !strings.Contains(w.Body.String(), `"onboarding":true`) {
			t.Errorf("%s: %d %s", ip, w.Code, w.Body)
		}
	}

	// From anywhere else the code is still needed.
	_, h := freshServer(t, &config.Config{})
	if w := postSetup(h, "8.8.8.8:5", own, good); w.Code != 403 {
		t.Errorf("internet without code: %d", w.Code)
	}
	if w := postSetup(h, "8.8.8.8:5", own, `{"token":"the-code","username":"garrett","password":"correct horse battery"}`); w.Code != 200 {
		t.Errorf("internet with code: %d %s", w.Code, w.Body)
	}
	// A proxy that hides who is calling makes everyone look local.
	_, h = freshServer(t, &config.Config{DisableTLS: true})
	if w := postSetup(h, "127.0.0.1:5", own, good); w.Code != 403 {
		t.Errorf("opaque proxy without code: %d", w.Code)
	}

	// Another website can't do it, and it works exactly once.
	_, h = freshServer(t, &config.Config{})
	if w := postSetup(h, "192.168.1.20:5", "https://evil.example", good); w.Code != 403 {
		t.Errorf("cross-site setup: %d", w.Code)
	}
	if w := postSetup(h, "192.168.1.20:5", own, good); w.Code != 200 {
		t.Fatalf("setup: %d", w.Code)
	}
	if w := postSetup(h, "192.168.1.21:5", own, `{"username":"mallory","password":"correct horse battery"}`); w.Code != 403 {
		t.Errorf("second setup: %d", w.Code)
	}
}

func TestOnboardingUntilDone(t *testing.T) {
	_, h := freshServer(t, &config.Config{})
	b := &browser{t: t, h: h, cookies: map[string]string{}}
	if _, out := b.do("GET", "/api/session", nil); out["setup_required"] != true || out["setup_code_required"] != false {
		t.Fatalf("before setup: %v", out)
	}
	b.do("POST", "/api/setup", map[string]string{"username": "garrett", "password": "correct horse battery"})
	b2 := login(t, h, "garrett", "correct horse battery") // closed the browser halfway
	if _, out := b2.do("GET", "/api/session", nil); out["onboarding"] != true {
		t.Fatalf("not resumed: %v", out)
	}
	if rec, _ := b2.do("POST", "/api/wizard/done", nil); rec.Code != 200 {
		t.Fatalf("done: %d", rec.Code)
	}
	if _, out := b2.do("GET", "/api/session", nil); out["onboarding"] != false {
		t.Fatalf("still onboarding: %v", out)
	}
}

func TestSuggestAddress(t *testing.T) {
	addrs := []lanAddr{{IP: "10.0.0.9"}}
	for host, want := range map[string]string{"192.168.1.5:8443": "192.168.1.5", "localhost:8443": "10.0.0.9", "127.0.0.1:8443": "10.0.0.9", "pbx.lan": "10.0.0.9", "8.8.8.8:8443": "10.0.0.9"} {
		if got := suggestAddress(host, addrs); got != want {
			t.Errorf("suggestAddress(%q)=%q want %q", host, got, want)
		}
	}
}

func TestNewExtension(t *testing.T) {
	a, b := newExtension("105", "Sam"), newExtension("106", "Kim")
	if a.ID == "" || a.Number != "105" || a.Name != "Sam" {
		t.Fatalf("identity: %+v", a)
	}
	if len(a.Secret) != 24 || a.Secret == b.Secret {
		t.Fatalf("secret should be random and 24 long: %q %q", a.Secret, b.Secret)
	}
	if len(a.VMPin) != 6 || !a.Voicemail {
		t.Fatalf("voicemail: pin %q on=%v", a.VMPin, a.Voicemail)
	}
	if strings.Join(a.Codecs, ",") != "g722,ulaw" {
		t.Fatalf("codecs %v", a.Codecs)
	}
	if !a.Outbound || a.PickupGroup != 1 || a.MaxContacts != 3 {
		t.Fatalf("outbound=%v pickup=%d contacts=%d", a.Outbound, a.PickupGroup, a.MaxContacts)
	}
}
