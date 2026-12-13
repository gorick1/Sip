package web

import (
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

func TestWakeFlowAndSpeakerSetting(t *testing.T) {
	s, h := newTestServer(t)
	c := login(t, h, "admin", "correct horse battery")

	rec, out := c.do("GET", "/api/wakeup/flow", nil)
	if rec.Code != 200 || out["saved"] != false || out["start"] == "" {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	steps := out["steps"].([]any)
	if rec, _ := c.do("PUT", "/api/wakeup/flow", map[string]any{"start": out["start"], "steps": steps}); rec.Code != 200 {
		t.Fatalf("saving the standard path: %d %s", rec.Code, rec.Body)
	}
	var saved int
	s.Store.Read(func(st *store.State) { saved = len(st.Wakeup.Steps) })
	if saved != len(steps) {
		t.Fatalf("saved %d steps, sent %d", saved, len(steps))
	}
	// A key that goes nowhere is refused, and nothing changes.
	bad := map[string]any{"id": "0000000000000abc", "kind": "menu", "name": "Broken", "options": []any{map[string]any{"digit": "1", "next": "00000000000000ff"}}}
	if rec, _ := c.do("PUT", "/api/wakeup/flow", map[string]any{"start": "0000000000000abc", "steps": []any{bad}}); rec.Code != 422 {
		t.Fatalf("a key to a missing step: %d %s", rec.Code, rec.Body)
	}

	_, set := c.do("GET", "/api/wakeup/settings", nil)
	set["intercom"] = true
	if rec, _ := c.do("PUT", "/api/wakeup/settings", set); rec.Code != 200 {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
	}
	var on bool
	s.Store.Read(func(st *store.State) { on = st.Wakeup.Intercom })
	if !on {
		t.Fatal("the speaker setting wasn't saved")
	}
}
