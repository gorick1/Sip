package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/freepbx"
	"github.com/gorick1/Sip/internal/store"
)

// raw sends bytes as the body, from this browser, with its session.
func (b *browser) raw(method, path string, data []byte, remote string) (*httptest.ResponseRecorder, map[string]any) {
	b.t.Helper()
	req := httptest.NewRequest(method, "https://"+testHost+path, bytes.NewReader(data))
	req.Host = testHost
	req.RemoteAddr = remote
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Origin", "https://"+testHost)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-CSRF-Token", b.csrf)
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec, out
}

func upload(t *testing.T, b *browser, data []byte) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return b.raw("POST", "/api/move/freepbx/upload", data, "192.168.1.20:5555")
}

func TestUploadOutsideAllowedRefused(t *testing.T) {
	s, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")
	s.Cfg.AdminAllow = []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
	rec, _ := b.raw("POST", "/api/move/freepbx/upload", freepbx.BuildFixture(freepbx.FixtureOpts{}), "8.8.8.8:4000")
	if rec.Code != 403 {
		t.Fatalf("from outside the allowed networks: %d", rec.Code)
	}
	if len(s.fp) != 0 {
		t.Fatal("something was kept")
	}
	if rec, _ := upload(t, b, freepbx.BuildFixture(freepbx.FixtureOpts{})); rec.Code != 200 {
		t.Fatalf("from inside: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUploadErrorsAreClear(t *testing.T) {
	_, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")
	rec, out := upload(t, b, []byte("PK\x03\x04 this is a zip"))
	if rec.Code != 422 || !strings.Contains(out["error"].(string), "isn't a FreePBX backup") {
		t.Fatalf("%d %v", rec.Code, out)
	}
	rec, _ = b.raw("POST", "/api/move/freepbx/upload", nil, "192.168.1.20:5555")
	if rec.Code != 422 {
		t.Fatalf("empty: %d", rec.Code)
	}
	// Not signed in at all.
	anon := &browser{t: t, h: h, cookies: map[string]string{}}
	if rec, _ := anon.raw("POST", "/api/move/freepbx/upload", []byte("x"), "192.168.1.20:5555"); rec.Code != 401 {
		t.Fatalf("anonymous: %d", rec.Code)
	}
}

func TestPlanExpiresOnTimer(t *testing.T) {
	s, h := newTestServer(t)
	s.fpTTL, s.fpEvery = 60*time.Millisecond, 15*time.Millisecond
	b := login(t, h, "admin", "correct horse battery")
	if rec, _ := upload(t, b, freepbx.BuildFixture(freepbx.FixtureOpts{})); rec.Code != 200 {
		t.Fatalf("%d", rec.Code)
	}
	s.fpMu.Lock()
	n := len(s.fp)
	s.fpMu.Unlock()
	if n != 1 {
		t.Fatalf("held %d", n)
	}
	// Nobody looks it up: the timer forgets it by itself.
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.fpMu.Lock()
		n = len(s.fp)
		s.fpMu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the backup was never forgotten")
		}
		time.Sleep(10 * time.Millisecond)
	}
	rec, out := b.do("GET", "/api/move/freepbx/plan", nil)
	if rec.Code != 200 || out["held"] != false {
		t.Fatalf("%d %v", rec.Code, out)
	}
	if rec, _ := b.do("POST", "/api/move/freepbx/apply", map[string]any{"choices": map[string]any{}}); rec.Code != 404 {
		t.Fatalf("apply after it expired: %d", rec.Code)
	}
}

func TestSignOutForgetsTheBackup(t *testing.T) {
	s, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")
	upload(t, b, freepbx.BuildFixture(freepbx.FixtureOpts{}))
	if len(s.fp) != 1 {
		t.Fatal("not held")
	}
	if rec, _ := b.do("POST", "/api/logout", map[string]string{}); rec.Code != 200 {
		t.Fatalf("logout %d", rec.Code)
	}
	if len(s.fp) != 0 {
		t.Fatal("still held after signing out")
	}
	// The Telnyx sign-in is still forgotten too (the chain keeps both).
	b2 := login(t, h, "admin", "correct horse battery")
	upload(t, b2, freepbx.BuildFixture(freepbx.FixtureOpts{}))
	if rec, _ := b2.do("POST", "/api/move/freepbx/drop", map[string]string{}); rec.Code != 200 {
		t.Fatal("drop")
	}
	if len(s.fp) != 0 {
		t.Fatal("still held after dropping")
	}
}

type logBuf struct{ bytes.Buffer }

func TestSecretsNotLeaked(t *testing.T) {
	s, h := newTestServer(t)
	var logs logBuf
	s.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	auditDir := t.TempDir()
	s.Audit = &audit.Log{Dir: auditDir}
	b := login(t, h, "admin", "correct horse battery")
	secrets := []string{freepbx.FixtureTrunkSecret, freepbx.FixtureVMPin}
	var bodies []string
	note := func(rec *httptest.ResponseRecorder) {
		bodies = append(bodies, rec.Body.String())
	}
	check := func(stage string, extra ...string) {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(auditDir, "*"))
		all := append([]string{logs.String()}, bodies...)
		all = append(all, extra...)
		for _, f := range files {
			d, _ := os.ReadFile(f)
			all = append(all, string(d))
		}
		for _, text := range all {
			for _, sec := range secrets {
				if strings.Contains(text, sec) {
					t.Fatalf("%s: %q leaked into %.80q", stage, sec, text[max(0, strings.Index(text, sec)-30):])
				}
			}
		}
	}
	stateBackup := func() string {
		var buf bytes.Buffer
		src := backup.Sources{DataDir: t.TempDir(), SoundsDir: t.TempDir(), VoicemailDir: t.TempDir()}
		if _, err := backup.Create(context.Background(), &buf, "correct horse battery", s.Store.Snapshot(), src, backup.Options{}); err != nil {
			t.Fatal(err)
		}
		st, err := backup.Stage(bytes.NewReader(buf.Bytes()), "correct horse battery", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Remove()
		j, _ := json.Marshal(st.State)
		return string(j)
	}

	rec, out := upload(t, b, freepbx.BuildFixture(freepbx.FixtureOpts{}))
	if rec.Code != 200 {
		t.Fatalf("upload %d %s", rec.Code, rec.Body.String())
	}
	note(rec)
	check("after upload", stateBackup(), string(mustJSON(s.Store.Snapshot())))
	plan := out["plan"].(map[string]any)
	if plan["version"] != "16.0.40.7" || plan["tested"] != false {
		t.Fatalf("plan: %v", plan["version"])
	}
	rec, _ = b.do("GET", "/api/move/freepbx/plan", nil)
	note(rec)
	rec, _ = b.do("POST", "/api/move/freepbx/plan", map[string]any{"choices": map[string]any{"untick": []string{"user:203"}, "trunk_secrets": map[string]string{"trunk:2": "TypedSecretValue77"}}})
	note(rec)
	check("after re-plan", stateBackup())
	if strings.Contains(rec.Body.String(), "TypedSecretValue77") {
		t.Fatal("a typed password was echoed")
	}
	rec, out = b.do("POST", "/api/move/freepbx/apply", map[string]any{"choices": map[string]any{"trunk_secrets": map[string]string{"trunk:2": "TypedSecretValue77"}}})
	note(rec)
	if rec.Code != 200 || out["added"].(float64) < 10 {
		t.Fatalf("apply %d %s", rec.Code, rec.Body.String())
	}
	rec, _ = b.do("GET", "/api/move", nil)
	note(rec)
	secrets = append(secrets, "TypedSecretValue77")
	// Once it's brought over, the new line has its password (that is the point);
	// but no answer, log line or activity-log line has it.
	check("after apply")
	st := s.Store.Snapshot()
	if len(st.Trunks) == 0 || st.Trunks[0].Secret != freepbx.FixtureTrunkSecret {
		t.Fatalf("the line should have its password now: %+v", st.Trunks)
	}
	// The held backup is gone, and so is the way to bring it over twice.
	if rec, _ := b.do("POST", "/api/move/freepbx/apply", map[string]any{"choices": map[string]any{}}); rec.Code != 404 {
		t.Fatalf("second apply: %d", rec.Code)
	}
	rec, _ = b.do("POST", "/api/move/freepbx/drop", map[string]string{})
	note(rec)
	check("after drop")
	// The activity log says what happened, without contents.
	entries, _ := s.Audit.Find(audit.Query{Limit: 50})
	var text []string
	for _, e := range entries {
		text = append(text, e.Action)
	}
	joined := strings.Join(text, " | ")
	if !strings.Contains(joined, "Read a FreePBX 16.0.40.7 backup (") || !strings.Contains(joined, "items from FreePBX") {
		t.Fatalf("activity log: %s", joined)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestMoveStepsFollowTheLine(t *testing.T) {
	s, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")
	step := func(out map[string]any, key string) string {
		for _, x := range out["steps"].([]any) {
			m := x.(map[string]any)
			if m["key"] == key {
				return m["status"].(string)
			}
		}
		return ""
	}
	if rec, out := b.do("GET", "/api/move", nil); rec.Code != 200 || out["moving"] != false {
		t.Fatalf("%d %v", rec.Code, out)
	}
	if rec, _ := b.do("POST", "/api/move", map[string]string{"action": "start"}); rec.Code != 200 {
		t.Fatal("start")
	}
	_, out := b.do("GET", "/api/move", nil)
	if step(out, "backup") != "next" || out["card"] != true {
		t.Fatalf("%v", out)
	}
	if rec, _ := upload(t, b, freepbx.BuildFixture(freepbx.FixtureOpts{})); rec.Code != 200 {
		t.Fatal("upload")
	}
	_, out = b.do("GET", "/api/move", nil)
	if step(out, "backup") != "done" || step(out, "check") != "next" {
		t.Fatalf("%v", out["steps"])
	}
	if rec, _ := b.do("POST", "/api/move/freepbx/apply", map[string]any{"choices": map[string]any{}}); rec.Code != 200 {
		t.Fatal("apply")
	}
	_, out = b.do("GET", "/api/move", nil)
	if step(out, "check") != "done" || step(out, "line") != "next" {
		t.Fatalf("imported lines are switched off, so the line step isn't done: %v", out["steps"])
	}
	lines := out["lines"].([]any)
	if len(lines) != 1 || lines[0].(map[string]any)["enabled"] != false {
		t.Fatalf("lines: %v", lines)
	}
	id := lines[0].(map[string]any)["id"].(string)
	// A line with no password can't be turned on.
	if err := s.Store.Update(true, func(st *store.State) error { st.Trunks[0].Secret = ""; return nil }); err != nil {
		t.Logf("the store itself refuses a line with a user name and no password: %v", err)
	}
	if s.Store.Snapshot().Trunks[0].Secret == "" {
		if rec, _ := b.do("POST", "/api/move", map[string]string{"action": "turn-on-line", "trunk_id": id}); rec.Code != 422 {
			t.Fatalf("turn on without a password: %d", rec.Code)
		}
	}
	if rec, _ := b.do("POST", "/api/move", map[string]string{"action": "turn-on-line", "trunk_id": id}); rec.Code != 200 {
		t.Fatal("turn on")
	}
	_, out = b.do("GET", "/api/move", nil)
	if step(out, "line") != "done" || step(out, "phones") != "next" {
		t.Fatalf("%v", out["steps"])
	}
	// The number step is done by Telnyx moving it, or by pressing Done.
	if rec, _ := b.do("POST", "/api/move", map[string]string{"action": "step-done", "step": "check"}); rec.Code != 422 {
		t.Fatal("a derived step can't be pressed")
	}
	b.do("POST", "/api/move", map[string]string{"action": "step-done", "step": "phones"})
	s.Store.Update(true, func(st *store.State) error { st.Trunks[0].TelnyxMoved = true; return nil })
	_, out = b.do("GET", "/api/move", nil)
	if step(out, "number") != "done" || step(out, "finished") != "next" {
		t.Fatalf("%v", out["steps"])
	}
	b.do("POST", "/api/move", map[string]string{"action": "stop"})
	_, out = b.do("GET", "/api/move", nil)
	if out["card"] != false || out["moving"] != true {
		t.Fatalf("stopped: %v", out)
	}
	if len(s.Store.Snapshot().Extensions) == 0 {
		t.Fatal("stopping must keep what was added")
	}
}

func TestApplyRefusesWhenTheListChanged(t *testing.T) {
	s, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")
	_, out := upload(t, b, freepbx.BuildFixture(freepbx.FixtureOpts{}))
	var ids []string
	for _, g := range out["plan"].(map[string]any)["groups"].([]any) {
		for _, it := range g.(map[string]any)["items"].([]any) {
			m := it.(map[string]any)
			if m["state"] == "add" && m["ticked"] == true {
				ids = append(ids, m["id"].(string))
			}
		}
	}
	if len(ids) == 0 {
		t.Fatal("nothing ticked")
	}
	rec, _ := b.do("POST", "/api/move/freepbx/apply", map[string]any{"choices": map[string]any{}, "ticked": ids[1:]})
	if rec.Code != 409 || len(s.Store.Snapshot().Extensions) != 0 {
		t.Fatalf("a different list: %d, %d extensions saved", rec.Code, len(s.Store.Snapshot().Extensions))
	}
	if rec, _ := b.do("POST", "/api/move/freepbx/apply", map[string]any{"choices": map[string]any{}, "ticked": ids}); rec.Code != 200 {
		t.Fatalf("the same list: %d %s", rec.Code, rec.Body.String())
	}
}

func TestOverTheSizeLimitIsNotTakenForDamage(t *testing.T) {
	w := httptest.NewRecorder()
	body := &limitSeen{r: http.MaxBytesReader(w, io.NopCloser(strings.NewReader(strings.Repeat("x", 100))), 10)}
	_, _ = io.ReadAll(body)
	if !body.tooBig {
		t.Fatal("the limit wasn't noticed")
	}
}

func TestNewIncomingRuleRefusesAnotherSpelling(t *testing.T) {
	_, h := newTestServer(t)
	b := login(t, h, "admin", "correct horse battery")
	rule := func(name, did string) map[string]any {
		return map[string]any{"name": name, "did": did, "dest": map[string]any{"type": "hangup"}}
	}
	if rec, _ := b.do("POST", "/api/inbound", rule("First", "+12025550100")); rec.Code != 200 && rec.Code != 201 {
		t.Fatalf("first: %d %s", rec.Code, rec.Body.String())
	}
	rec, out := b.do("POST", "/api/inbound", rule("Second", "2025550100"))
	if rec.Code != 422 || !strings.Contains(out["error"].(string), "First") || !strings.Contains(out["error"].(string), "Second") {
		t.Fatalf("%d %v", rec.Code, out)
	}
}
