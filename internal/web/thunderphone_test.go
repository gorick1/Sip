package web

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/audit"
)

// The ThunderPhone key is never written to the log or the audit trail.
func TestKeyNeverLogged(t *testing.T) {
	const key = "sk_live_supersecretkey123"
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agents":
			io.WriteString(w, `{"results":[{"id":12,"name":"Helper"}]}`)
		case "GET /v1/agents/12":
			io.WriteString(w, `{"id":12,"name":"Helper","has_draft":false,"updated_at":"T1","transfer_destinations":[]}`)
		case "PATCH /v1/agents/12":
			io.WriteString(w, `{"id":12,"updated_at":"T2"}`)
		case "POST /v1/agents/12/deploy":
			io.WriteString(w, `{"id":12,"updated_at":"T3"}`)
		case "GET /v1/sip-endpoints":
			io.WriteString(w, `{"results":[]}`)
		case "POST /v1/sip-endpoints":
			io.WriteString(w, `{"id":9,"name":"SipDeck","agent_id":12,"username":"u9","password":"Firstpass123456","sip_uri":"sip:agent-12-abc@sip.thunderphone.com"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()
	t.Setenv("SIPDECK_THUNDERPHONE_URL", fake.URL+"/v1")

	s, h := newTestServer(t)
	var logs bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s.Audit = &audit.Log{Dir: t.TempDir()}
	h = s.Handler()
	c := login(t, h, "admin", "correct horse battery")

	if rec, _ := c.do("PUT", "/api/thunderphone", map[string]any{"api_key": key}); rec.Code != 200 {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := c.do("GET", "/api/thunderphone/agents", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Helper") {
		t.Fatalf("agents: %d %s", rec.Code, rec.Body)
	}
	rec, out := c.do("POST", "/api/assistants/thunderphone", map[string]any{"agent_id": 12, "number": "301", "name": "Helper", "phones_only": true})
	if rec.Code != 201 {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := c.do("POST", "/api/assistants/"+out["id"].(string)+"/sync", nil); rec.Code != 200 {
		t.Fatalf("sync: %d %s", rec.Code, rec.Body)
	}
	entries, _ := s.Audit.Find(audit.Query{Limit: 100})
	if len(entries) == 0 {
		t.Error("the changes should be in the audit trail")
	}
	all := logs.String()
	for _, e := range entries {
		all += e.Action + e.Target + e.Detail + "|"
	}
	if strings.Contains(all, key) || strings.Contains(all, "Firstpass123456") {
		t.Errorf("a secret reached the log:\n%s", all)
	}
}
