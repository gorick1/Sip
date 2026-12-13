package aitools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/alerts"
	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/store"
)

type fakes struct {
	mu     sync.Mutex
	texts  []string // "extID|text"
	alerts []alerts.Event
	rings  []string // "target|message"
}

type rig struct {
	srv *Server
	st  *store.State
	f   *fakes
	now time.Time
	tok map[string]string // assistant id -> token
}

func newRig() *rig {
	now := time.Unix(1767225600, 0)
	r := &rig{f: &fakes{}, now: now, tok: map[string]string{}}
	r.st = &store.State{
		Tunnel: &store.Tunnel{Enabled: true, Hostname: "sipdeck.example.test"},
		Extensions: []store.Extension{
			{ID: "e1", Number: "201", Name: "Ann", Cell: "+15550101", TextsAgreed: true},
			{ID: "e2", Number: "202", Name: "Annie", Cell: "+15550102", TextsAgreed: true},
			{ID: "e3", Number: "203", Name: "Bob", Cell: "+15550103"}, // hasn't agreed
			{ID: "e4", Number: "204", Name: "Kitchen"},
		},
		PageGroups: []store.PageGroup{{ID: "g1", Number: "*81", Name: "Downstairs"}},
	}
	for _, id := range []string{"A", "B"} {
		tok, hash := NewToken()
		r.tok[id] = tok
		r.st.Assistants = append(r.st.Assistants, store.Assistant{ID: id, Name: "Robot" + id, Number: "30" + id, ToolTokenHash: hash})
	}
	r.st.Assistants[0].Tools = []string{"text_person", "send_alert", "ring_room"}
	r.st.Assistants[1].Tools = []string{"text_person", "send_alert", "ring_room", "recent_calls"}
	r.srv = &Server{
		State: func() *store.State { return r.st },
		Text: func(_ context.Context, id, text, _ string) error {
			r.f.mu.Lock()
			defer r.f.mu.Unlock()
			r.f.texts = append(r.f.texts, id+"|"+text)
			return nil
		},
		Alert: func(_ context.Context, e alerts.Event) {
			r.f.mu.Lock()
			defer r.f.mu.Unlock()
			r.f.alerts = append(r.f.alerts, e)
		},
		Ring: func(_ context.Context, target, msg string) error {
			r.f.mu.Lock()
			defer r.f.mu.Unlock()
			r.f.rings = append(r.f.rings, target+"|"+msg)
			return nil
		},
		Now: func() time.Time { return r.now },
	}
	return r
}

func (r *rig) call(tool, token, body string, hdr map[string]string) (int, map[string]any) {
	req := httptest.NewRequest("POST", "/tools/"+tool, strings.NewReader(body))
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.srv.Handler(tool).ServeHTTP(w, req)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (r *rig) nothingDone(t *testing.T) {
	t.Helper()
	if len(r.f.texts)+len(r.f.alerts)+len(r.f.rings) != 0 {
		t.Fatalf("something was done: %v %v %v", r.f.texts, r.f.alerts, r.f.rings)
	}
}

func TestToolAuth(t *testing.T) {
	r := newRig()
	body := `{"person":"Ann","message":"hi"}`
	if c, _ := r.call("text_person", "", body, nil); c != 401 {
		t.Fatalf("no token: %d", c)
	}
	if c, _ := r.call("text_person", "sdt_wrong", body, nil); c != 401 {
		t.Fatalf("wrong token: %d", c)
	}
	// A has no recent_calls; only B does.
	if c, _ := r.call("recent_calls", r.tok["A"], `{}`, nil); c != 403 {
		t.Fatalf("A on B's tool: %d", c)
	}
	// A new token for A makes the old one useless.
	old := r.tok["A"]
	tok, hash := NewToken()
	r.st.Assistants[0].ToolTokenHash = hash
	if c, _ := r.call("text_person", old, body, nil); c != 401 {
		t.Fatalf("old token: %d", c)
	}
	// GET is refused.
	req := httptest.NewRequest("GET", "/tools/text_person", nil)
	req.Header.Set(TokenHeader, tok)
	w := httptest.NewRecorder()
	r.srv.Handler("text_person").ServeHTTP(w, req)
	if w.Code != 405 {
		t.Fatalf("GET: %d", w.Code)
	}
	r.nothingDone(t)
	if c, o := r.call("text_person", tok, body, nil); c != 200 || o["ok"] != true {
		t.Fatalf("new token should work: %d %v", c, o)
	}
}

func TestToolSignature(t *testing.T) {
	// The documented worked example, as a unit check of the signer.
	got := Sign("whsec_example_4c1f2a9b", 1767225600, "POST", "/tools/lookup?region=us", []byte(`{"customer_id":"cust_123"}`))
	if got != "03a89bec521f78d55727237ca4713bb0b8dcdf2e09e450865b5b5637b80c1c4e" {
		t.Fatalf("signer disagrees with the documented example: %s", got)
	}
	r := newRig()
	r.st.ThunderPhone = &store.ThunderPhoneAccount{APIKey: "key_0123456789", WebhookSecret: "whsec_example_4c1f2a9b"}
	body := `{"person":"Ann","message":"hi"}`
	tok := r.tok["A"]
	signed := func(ts int64, secret string) map[string]string {
		sig := Sign(secret, ts, "POST", "/tools/text_person", []byte(body))
		return map[string]string{SignatureHeader: fmt.Sprintf("t=%d,v1=%s", ts, sig)}
	}
	now := r.now.Unix()
	if c, _ := r.call("text_person", tok, body, nil); c != 401 {
		t.Fatalf("missing signature: %d", c)
	}
	if c, _ := r.call("text_person", tok, body, map[string]string{SignatureHeader: fmt.Sprintf("t=%d,v1=%s", now, strings.Repeat("0", 64))}); c != 401 {
		t.Fatalf("bad v1: %d", c)
	}
	if c, _ := r.call("text_person", tok, body, signed(now, "whsec_other")); c != 401 {
		t.Fatalf("wrong secret: %d", c)
	}
	if c, _ := r.call("text_person", tok, body, signed(now-301, "whsec_example_4c1f2a9b")); c != 401 {
		t.Fatalf("stale: %d", c)
	}
	if c, _ := r.call("text_person", tok, body, signed(now+301, "whsec_example_4c1f2a9b")); c != 401 {
		t.Fatalf("from the future: %d", c)
	}
	r.nothingDone(t)
	if c, o := r.call("text_person", tok, body, signed(now-10, "whsec_example_4c1f2a9b")); c != 200 || o["ok"] != true {
		t.Fatalf("signed request: %d %v", c, o)
	}
}

func TestTextPersonOnlySavedPeople(t *testing.T) {
	r := newRig()
	tok := r.tok["A"]
	for _, who := range []string{"555-0142", "+15550142", "nobody", "Bob"} { // Bob hasn't agreed
		c, o := r.call("text_person", tok, fmt.Sprintf(`{"person":%q,"message":"hi"}`, who), nil)
		if c != 200 || o["ok"] != false || o["said"] == "" {
			t.Fatalf("%s: %d %v", who, c, o)
		}
	}
	r.nothingDone(t)
	// "an" starts both Ann and Annie: choices, nothing sent.
	_, o := r.call("text_person", tok, `{"person":"an","message":"hi"}`, nil)
	said, _ := o["said"].(string)
	if o["ok"] != false || !strings.Contains(said, "Ann") || !strings.Contains(said, "Annie") {
		t.Fatalf("choices: %v", o)
	}
	r.nothingDone(t)
	if _, o := r.call("text_person", tok, `{"person":"Ann","message":"hi"}`, nil); o["ok"] != true {
		t.Fatalf("Ann: %v", o)
	}
	if len(r.f.texts) != 1 || r.f.texts[0] != "e1|RobotA: hi" {
		t.Fatalf("texts: %v", r.f.texts)
	}
}

func TestRingRoomOnlyHouse(t *testing.T) {
	r := newRig()
	tok := r.tok["A"]
	for _, room := range []string{"911", "933", "*97", "+15550142", "5550142", "RobotA", "301"} {
		c, o := r.call("ring_room", tok, fmt.Sprintf(`{"room":%q,"message":"dinner"}`, room), nil)
		if c != 200 || o["ok"] != false {
			t.Fatalf("%s: %d %v", room, c, o)
		}
	}
	r.nothingDone(t)
	for _, room := range []string{"Kitchen", "downstairs"} {
		if _, o := r.call("ring_room", tok, fmt.Sprintf(`{"room":%q,"message":"dinner"}`, room), nil); o["ok"] != true {
			t.Fatalf("%s: %v", room, o)
		}
	}
	if len(r.f.rings) != 2 || r.f.rings[0] != "e4|Message from RobotA. dinner" || r.f.rings[1] != "g1|Message from RobotA. dinner" {
		t.Fatalf("rings: %v", r.f.rings)
	}
}

func TestToolHourlyLimits(t *testing.T) {
	r := newRig()
	for i := 0; i < 20; i++ {
		if _, o := r.call("text_person", r.tok["A"], `{"person":"Ann","message":"hi"}`, nil); o["ok"] != true {
			t.Fatalf("text %d refused: %v", i+1, o)
		}
		if _, o := r.call("send_alert", r.tok["A"], `{"message":"hi"}`, nil); o["ok"] != true {
			t.Fatalf("alert %d refused: %v", i+1, o)
		}
	}
	if _, o := r.call("text_person", r.tok["A"], `{"person":"Ann","message":"hi"}`, nil); o["ok"] != false {
		t.Fatalf("21st text went: %v", o)
	}
	if _, o := r.call("send_alert", r.tok["A"], `{"message":"hi"}`, nil); o["ok"] != false {
		t.Fatalf("21st alert went: %v", o)
	}
	if len(r.f.texts) != 20 || len(r.f.alerts) != 20 {
		t.Fatalf("sent %d texts, %d alerts", len(r.f.texts), len(r.f.alerts))
	}
	if _, o := r.call("text_person", r.tok["B"], `{"person":"Ann","message":"hi"}`, nil); o["ok"] != true {
		t.Fatalf("B's first text: %v", o)
	}
	r.now = r.now.Add(61 * time.Minute)
	if _, o := r.call("text_person", r.tok["A"], `{"person":"Ann","message":"hi"}`, nil); o["ok"] != true {
		t.Fatalf("an hour later: %v", o)
	}
}

func TestRingRoomLimitAndQuietHours(t *testing.T) {
	r := newRig()
	tok := r.tok["A"]
	// Quiet hours for Kitchen cover the test clock (UTC 00:00).
	r.st.Extensions[3].Alerts = store.PersonAlerts{QuietOn: true, QuietFrom: "22:00", QuietTo: "07:00"}
	r.srv.Loc = time.UTC
	_, o := r.call("ring_room", tok, `{"room":"Kitchen","message":"hi"}`, nil)
	if o["ok"] != false || o["said"] != "It's quiet hours for Kitchen." || len(r.f.rings) != 0 {
		t.Fatalf("quiet: %v %v", o, r.f.rings)
	}
	// Page groups are only capped.
	for i := 0; i < 20; i++ {
		if _, o := r.call("ring_room", tok, `{"room":"Downstairs","message":"hi"}`, nil); o["ok"] != true {
			t.Fatalf("ring %d: %v", i+1, o)
		}
	}
	if _, o := r.call("ring_room", tok, `{"room":"Downstairs","message":"hi"}`, nil); o["ok"] != false || len(r.f.rings) != 20 {
		t.Fatalf("21st ring went: %v %d", o, len(r.f.rings))
	}
	if _, o := r.call("ring_room", r.tok["B"], `{"room":"Downstairs","message":"hi"}`, nil); o["ok"] != true {
		t.Fatalf("B's first ring: %v", o)
	}
}

func TestReadToolsOnlyForHousePeople(t *testing.T) {
	r := newRig()
	r.srv.Calls = func(int) []calls.Record { return []calls.Record{{Start: r.now, From: "+15550999", Answered: true}} }
	tok := r.tok["B"] // B can read calls and isn't phones-only
	for _, from := range []string{"", "+15550999", "999", "+15550103x"} {
		_, o := r.call("recent_calls", tok, `{}`, map[string]string{"X-ThunderPhone-From-Number": from})
		if o["ok"] != false || o["said"] != "I can only read that to people in the house." {
			t.Fatalf("from %q: %v", from, o)
		}
	}
	for _, from := range []string{"202", "(555) 010-3"} { // an extension; (not a cell: too short)
		_, o := r.call("recent_calls", tok, `{}`, map[string]string{"X-ThunderPhone-From-Number": from})
		if (from == "202") != (o["ok"] == true) {
			t.Fatalf("from %q: %v", from, o)
		}
	}
	if _, o := r.call("recent_calls", tok, `{}`, map[string]string{"X-ThunderPhone-From-Number": "+15550101"}); o["ok"] != true {
		t.Fatalf("a saved cell: %v", o)
	}
	r.st.Assistants[1].PhonesOnly = true
	if _, o := r.call("recent_calls", tok, `{}`, nil); o["ok"] != true {
		t.Fatalf("phones-only assistant: %v", o)
	}
}

func TestRepeatedRequestDoesNothingTwice(t *testing.T) {
	r := newRig()
	h := map[string]string{"X-ThunderPhone-Call-ID": "call-1"}
	body := `{"person":"Ann","message":"hi"}`
	_, o1 := r.call("text_person", r.tok["A"], body, h)
	_, o2 := r.call("text_person", r.tok["A"], body, h)
	if o1["ok"] != true || o2["ok"] != true || len(r.f.texts) != 1 {
		t.Fatalf("repeat sent again: %v %v %d", o1, o2, len(r.f.texts))
	}
	r.call("text_person", r.tok["A"], body, map[string]string{"X-ThunderPhone-Call-ID": "call-2"})
	if len(r.f.texts) != 2 {
		t.Fatalf("a different call should send: %d", len(r.f.texts))
	}
	r.now = r.now.Add(11 * time.Minute)
	r.call("text_person", r.tok["A"], body, h)
	if len(r.f.texts) != 3 {
		t.Fatalf("after 10 minutes it may send again: %d", len(r.f.texts))
	}
}

func TestToolsNeedTunnel(t *testing.T) {
	r := newRig()
	r.st.Tunnel.Enabled = false
	if c, _ := r.call("send_alert", r.tok["A"], `{"message":"hi"}`, nil); c != 503 || len(r.f.alerts) != 0 {
		t.Fatalf("tunnel off: %d", c)
	}
}

func TestSignedReplayAndConcurrentRetry(t *testing.T) {
	r := newRig()
	r.st.ThunderPhone = &store.ThunderPhoneAccount{APIKey: "key_0123456789", WebhookSecret: "whsec_example_4c1f2a9b"}
	body := `{"person":"Ann","message":"hi"}`
	now := r.now.Unix()
	hdr := func(callID string) map[string]string {
		sig := Sign("whsec_example_4c1f2a9b", now, "POST", "/tools/text_person", []byte(body))
		return map[string]string{SignatureHeader: fmt.Sprintf("t=%d,v1=%s", now, sig), "X-ThunderPhone-Call-ID": callID}
	}
	r.call("text_person", r.tok["A"], body, hdr("one"))
	// A replay with another (or no) Call-ID is still the same signed request.
	r.call("text_person", r.tok["A"], body, hdr("two"))
	r.call("text_person", r.tok["A"], body, hdr(""))
	if len(r.f.texts) != 1 {
		t.Fatalf("a replay with a changed Call-ID sent again: %d", len(r.f.texts))
	}

	// A retry that arrives while the first is still running waits for it.
	r2 := newRig()
	started, release := make(chan struct{}), make(chan struct{})
	var runs int
	var mu sync.Mutex
	r2.srv.Text = func(_ context.Context, id, text, _ string) error {
		mu.Lock()
		runs++
		mu.Unlock()
		close(started)
		<-release
		return nil
	}
	h := map[string]string{"X-ThunderPhone-Call-ID": "c"}
	var wg sync.WaitGroup
	var o1, o2 map[string]any
	wg.Add(1)
	go func() { defer wg.Done(); _, o1 = r2.call("text_person", r2.tok["A"], body, h) }()
	<-started
	wg.Add(1)
	go func() { defer wg.Done(); _, o2 = r2.call("text_person", r2.tok["A"], body, h) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if runs != 1 || o1["ok"] != true || o2["ok"] != true {
		t.Fatalf("retry ran twice or got another answer: runs=%d %v %v", runs, o1, o2)
	}
}
