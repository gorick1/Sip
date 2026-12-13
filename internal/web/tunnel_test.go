package web

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/store"
)

func TestTunnelTokenMasked(t *testing.T) {
	const token = "eyJhIjoiMDEyMzQ1Njc4OWFiY2RlZiIsInQiOiJ0ZXN0LXRva2VuLW5vdC1yZWFsIiwicyI6InNlY3JldCJ9"
	s, h := newTestServer(t)
	var logs bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s.Audit = &audit.Log{Dir: t.TempDir()}
	h = s.Handler()
	c := login(t, h, "admin", "correct horse battery")

	rec, _ := c.do("PUT", "/api/tunnel", map[string]any{"enabled": true, "token": token, "hostname": "Sipdeck.Example.com"})
	if rec.Code != 200 {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), token) {
		t.Fatal("the save answer has the token")
	}
	rec, out := c.do("GET", "/api/tunnel", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), token) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	if out["token"] != Mask || out["hostname"] != "sipdeck.example.com" || out["public_url"] != "https://sipdeck.example.com" {
		t.Fatalf("view: %v", out)
	}
	stored := func() (tok, check string) {
		s.Store.Read(func(st *store.State) { tok, check = st.Tunnel.Token, st.Tunnel.Check })
		return
	}
	if tok, check := stored(); tok != token || len(check) < 16 {
		t.Fatalf("stored token %q check %q", tok, check)
	}
	_, check1 := stored()

	// The mask coming back keeps the stored token, and the check value.
	if rec, _ := c.do("PUT", "/api/tunnel", map[string]any{"enabled": false, "token": Mask, "hostname": "sipdeck.example.com"}); rec.Code != 200 {
		t.Fatalf("mask save: %d %s", rec.Code, rec.Body)
	}
	if tok, check := stored(); tok != token || check != check1 {
		t.Fatalf("mask lost the token or check: %q %q", tok, check)
	}
	// Can't set the check value from outside.
	if rec, _ := c.do("PUT", "/api/tunnel", map[string]any{"enabled": false, "token": Mask, "check": "mine"}); rec.Code != 400 {
		t.Fatalf("check field accepted: %d", rec.Code)
	}
	// Enabled needs a token; a bad hostname is refused.
	if rec, _ := c.do("PUT", "/api/tunnel", map[string]any{"enabled": true, "token": "", "hostname": "x.example.com"}); rec.Code != 422 {
		t.Fatalf("no token: %d", rec.Code)
	}
	if rec, _ := c.do("PUT", "/api/tunnel", map[string]any{"enabled": false, "token": Mask, "hostname": "https://x.example.com/a"}); rec.Code != 422 {
		t.Fatalf("bad hostname: %d", rec.Code)
	}

	if strings.Contains(logs.String(), token) {
		t.Fatal("the token was logged")
	}
	entries, _ := s.Audit.Find(audit.Query{Limit: 100})
	for _, e := range entries {
		if strings.Contains(e.Action+e.Target+e.Detail, token) {
			t.Fatal("the token is in the audit trail")
		}
	}
}
