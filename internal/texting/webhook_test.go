package texting

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

type hook struct {
	r    *rig
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
	h    http.Handler
	n    int
}

func newHook(t *testing.T) *hook {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := newRig(t)
	k := &hook{r: r, pub: pub, priv: priv}
	k.h = r.s.TelnyxWebhook(func() string { return base64.StdEncoding.EncodeToString(pub) })
	return k
}

func event(id, kind, from, to, text string) string {
	return fmt.Sprintf(`{"data":{"id":%q,"event_type":%q,"payload":{"id":"m-%s","direction":"inbound","from":{"phone_number":%q},"to":[{"phone_number":%q,"status":"delivered"}],"text":%q}}}`,
		id, kind, id, from, to, text)
}

// post sends a body signed with the test key at the given time.
func (k *hook) post(body string, at time.Time) int {
	ts := strconv.FormatInt(at.Unix(), 10)
	sig := ed25519.Sign(k.priv, []byte(ts+"|"+body))
	req := httptest.NewRequest("POST", "/hooks/texts/telnyx", strings.NewReader(body))
	req.Header.Set("telnyx-timestamp", ts)
	req.Header.Set("telnyx-signature-ed25519", base64.StdEncoding.EncodeToString(sig))
	rec := httptest.NewRecorder()
	k.h.ServeHTTP(rec, req)
	return rec.Code
}

func (k *hook) text(from, to, text string) int {
	k.n++
	return k.post(event(fmt.Sprintf("ev%d", k.n), "message.received", from, to, text), k.r.now)
}

func TestWebhookRefusesBadSignature(t *testing.T) {
	k := newHook(t)
	body := event("evbad", "message.received", nobody, house, "hello")
	serve := func(mod func(r *http.Request)) int {
		ts := strconv.FormatInt(k.r.now.Unix(), 10)
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("telnyx-timestamp", ts)
		req.Header.Set("telnyx-signature-ed25519", base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, []byte(ts+"|"+body))))
		mod(req)
		rec := httptest.NewRecorder()
		k.h.ServeHTTP(rec, req)
		return rec.Code
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	ts := strconv.FormatInt(k.r.now.Unix(), 10)
	cases := map[string]func(r *http.Request){
		"wrong signature": func(r *http.Request) {
			r.Header.Set("telnyx-signature-ed25519", base64.StdEncoding.EncodeToString(ed25519.Sign(other, []byte(ts+"|"+body))))
		},
		"missing signature": func(r *http.Request) { r.Header.Del("telnyx-signature-ed25519") },
		"missing timestamp": func(r *http.Request) { r.Header.Del("telnyx-timestamp") },
		"garbage signature": func(r *http.Request) { r.Header.Set("telnyx-signature-ed25519", "!!!") },
	}
	for name, mod := range cases {
		if code := serve(mod); code != 401 {
			t.Errorf("%s: %d", name, code)
		}
	}
	// A correctly signed body that is 6 minutes old.
	if code := k.post(body, k.r.now.Add(-6*time.Minute)); code != 401 {
		t.Errorf("old timestamp: %d", code)
	}
	if code := k.post(body, k.r.now.Add(6*time.Minute)); code != 401 {
		t.Errorf("future timestamp: %d", code)
	}
	// Signed for another body.
	if code := serve(func(r *http.Request) { r.Body = http.NoBody }); code != 401 {
		t.Errorf("body changed: %d", code)
	}
	if n := len(k.r.s.Msgs.Conversations()); n != 0 {
		t.Errorf("%d conversations stored", n)
	}
	// None of the above used up the event id.
	if code := k.post(body, k.r.now); code != 200 || len(k.r.s.Msgs.Thread(ConvID(house, nobody))) != 1 {
		t.Errorf("a good one afterwards: %d", code)
	}
	// Without a stored public key nothing is accepted.
	k.h = k.r.s.TelnyxWebhook(func() string { return "" })
	if code := k.post(event("ev2", "message.received", nobody, house, "x"), k.r.now); code != 401 {
		t.Errorf("no key: %d", code)
	}
}

func TestWebhookReplayIgnored(t *testing.T) {
	k := newHook(t)
	body := event("evsame", "message.received", nobody, house, "hello")
	for i := 0; i < 3; i++ {
		if code := k.post(body, k.r.now); code != 200 {
			t.Fatalf("post %d: %d", i, code)
		}
	}
	if th := k.r.s.Msgs.Thread(ConvID(house, nobody)); len(th) != 1 {
		t.Errorf("%d messages stored", len(th))
	}
	if k.r.p.count() != 2 { // one forward each to Alex and Bo
		t.Errorf("%d forwards", k.r.p.count())
	}
	// The event id is forgotten after a day, but the same text id still isn't stored twice.
	k.r.now = k.r.now.Add(25 * time.Hour)
	if code := k.post(body, k.r.now); code != 200 || len(k.r.s.Msgs.Thread(ConvID(house, nobody))) != 1 {
		t.Errorf("after a day: %d", code)
	}
}

func TestWebhookStop(t *testing.T) {
	k := newHook(t)
	r := k.r
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "hi", "test"); err != nil {
		t.Fatal(err)
	}
	sent := r.p.count()
	if code := k.text(cellA, house, "Stop"); code != 200 {
		t.Fatal(code)
	}
	if !r.person("aaaaaaaaaaaaaaaa").TextsStopped {
		t.Error("TextsStopped not set")
	}
	if r.p.count() != sent {
		t.Errorf("the STOP text was forwarded or answered: %+v", r.p.sent[sent:])
	}
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "again", "test"); err == nil || r.p.count() != sent {
		t.Errorf("sent after STOP: %v", err)
	}
	if err := r.s.Reply(ctxBG, ConvID(house, cellA), "again"); err == nil || r.p.count() != sent {
		t.Errorf("reply after STOP: %v", err)
	}
	k.text(cellA, house, " start ")
	if r.person("aaaaaaaaaaaaaaaa").TextsStopped || r.s.Msgs.OptedOut(cellA) {
		t.Error("START didn't clear it")
	}
	if r.p.count() != sent {
		t.Error("the START text was forwarded or answered")
	}
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "welcome back", "test"); err != nil {
		t.Errorf("after START: %v", err)
	}
	// An outside number's STOP blocks replies and isn't forwarded either.
	k.text(nobody, house, "unsubscribe")
	if !r.s.Msgs.OptedOut(nobody) || r.p.count() != sent+1 {
		t.Errorf("outside STOP: opted out %v, sent %d", r.s.Msgs.OptedOut(nobody), r.p.count())
	}
}

func TestWebhookOtherNumberIgnored(t *testing.T) {
	k := newHook(t)
	if code := k.text(nobody, "+15555550777", "hello"); code != 200 {
		t.Fatal(code)
	}
	if n := len(k.r.s.Msgs.Conversations()); n != 0 {
		t.Errorf("%d conversations stored", n)
	}
	if k.r.p.count() != 0 {
		t.Error("forwarded")
	}
	k.text(nobody, "+15555550777", "again")
	n := 0
	for _, a := range k.r.audit {
		if strings.HasPrefix(a, "Ignored a text") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("audited %d times, want once: %v", n, k.r.audit)
	}
}

func TestWebhookNoBounceBetweenPeople(t *testing.T) {
	k := newHook(t)
	// Alex's own text to the house number is stored, not passed to Bo.
	k.text(cellA, house, "Dinner at six?")
	if k.r.p.count() != 0 {
		t.Errorf("forwarded a person's text: %+v", k.r.p.sent)
	}
	if th := k.r.s.Msgs.Thread(ConvID(house, cellA)); len(th) != 1 || th[0].Person != "aaaaaaaaaaaaaaaa" {
		t.Errorf("thread: %+v", th)
	}
	// A text from one of the house numbers is stored but never forwarded.
	k.r.st.Texting.Numbers = append(k.r.st.Texting.Numbers, k.r.st.Texting.Numbers[0])
	k.r.st.Texting.Numbers[1].Number = "+15555550101"
	k.r.st.Texting.Numbers[1].Forward = nil
	k.text("+15555550101", house, "echo")
	if k.r.p.count() != 0 {
		t.Error("forwarded a text from our own number")
	}
}

// A STOP counts even when texting is off or the number isn't listed.
func TestStopRecordedWhileTextingOff(t *testing.T) {
	k := newHook(t)
	r := k.r
	r.st.Texting.Enabled = false
	if code := k.text(cellA, house, "STOP"); code != 200 {
		t.Fatalf("STOP while off: %d", code)
	}
	if code := k.text(cellB, "+15555550888", "stop please"); code != 200 { // a number that isn't ours
		t.Fatalf("STOP to an unlisted number: %d", code)
	}
	if n := len(r.s.Msgs.Conversations()); n != 0 {
		t.Errorf("%d conversations stored while off", n)
	}
	r.st.Texting.Enabled = true
	for _, id := range []string{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"} {
		if err := r.s.ToPerson(ctxBG, id, house, "hi", "test"); !errors.Is(err, ErrRefused) {
			t.Errorf("%s texted after STOP: %v", id, err)
		}
	}
	if r.p.count() != 0 {
		t.Error("a text went out")
	}
	// The list wins even if the saved person looks fine again (a rollback).
	r.person("aaaaaaaaaaaaaaaa").TextsStopped = false
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "hi", "test"); !errors.Is(err, ErrRefused) {
		t.Errorf("rollback revived a STOP: %v", err)
	}
}

// A damaged file pauses everything and is never overwritten.
func TestDamagedFileFailsClosed(t *testing.T) {
	k := newHook(t)
	r := k.r
	if err := os.WriteFile(r.s.Msgs.Path, []byte(`{"opt_out": {"+1555`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r.s.Msgs.Damaged() == "" {
		t.Fatal("not noticed")
	}
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "hi", "test"); !errors.Is(err, ErrRefused) || r.p.count() != 0 {
		t.Errorf("sent with a damaged file: %v", err)
	}
	if err := r.s.Reply(ctxBG, ConvID(house, nobody), "hi"); !errors.Is(err, ErrRefused) {
		t.Errorf("reply: %v", err)
	}
	if code := k.text(nobody, house, "hello"); code != 503 {
		t.Errorf("webhook with a damaged file: %d", code)
	}
	b, _ := os.ReadFile(r.s.Msgs.Path)
	if string(b) != `{"opt_out": {"+1555` {
		t.Errorf("the file was overwritten: %q", b)
	}
	if _, err := os.Stat(r.s.Msgs.Path + ".bad"); err != nil {
		t.Errorf("no .bad copy: %v", err)
	}
	// Once the file is fixed, it comes back.
	os.WriteFile(r.s.Msgs.Path, []byte(`{"opt_out":{"`+cellB+`":"2026-01-01T00:00:00Z"}}`), 0o600)
	if r.s.Msgs.Damaged() != "" || !r.s.Msgs.OptedOut(cellB) {
		t.Error("not recovered")
	}
}

// A restored file is merged with the current one, even when nothing was
// loaded yet, so no STOP is lost.
func TestRestoreKeepsNewerStop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "texting", "messages.json")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(`{"opt_out":{"`+cellA+`":"2026-02-01T00:00:00Z"}}`), 0o600)
	m := &Messages{Path: path} // memory not loaded
	old := `{"opt_out":{"` + cellB + `":"2026-01-01T00:00:00Z"},"messages":[{"id":"m1","conv":"` + house + `|` + nobody + `","dir":"in","house":"` + house + `","other":"` + nobody + `","text":"old","at":"2026-01-01T00:00:00Z","status":"received","provider_id":"p1"}]}`
	if err := m.MergeRestored([]byte(old)); err != nil {
		t.Fatal(err)
	}
	if err := m.MergeRestored([]byte(old)); err != nil { // again: no duplicates
		t.Fatal(err)
	}
	if !m.OptedOut(cellA) || !m.OptedOut(cellB) {
		t.Error("a STOP was lost")
	}
	if n := len(m.Thread(ConvID(house, nobody))); n != 1 {
		t.Errorf("%d texts after merging twice", n)
	}
	// A damaged current file refuses the merge and is left alone.
	os.WriteFile(path, []byte("{"), 0o600)
	m2 := &Messages{Path: path}
	if err := m2.MergeRestored([]byte(old)); err == nil {
		t.Error("merged into a damaged file")
	}
}

func TestReplayedProviderIDNotForwardedTwice(t *testing.T) {
	k := newHook(t)
	body := func(ev string) string {
		return strings.Replace(event(ev, "message.received", nobody, house, "hello"), "m-"+ev, "m-same", 1)
	}
	k.post(body("e1"), k.r.now)
	k.post(body("e2"), k.r.now) // a new event id for the same text
	if n := len(k.r.s.Msgs.Thread(ConvID(house, nobody))); n != 1 {
		t.Errorf("%d copies stored", n)
	}
	if k.r.p.count() != 2 {
		t.Errorf("%d forwards, want 2", k.r.p.count())
	}
}

func TestStopWhileDamagedIsKept(t *testing.T) {
	k := newHook(t)
	r := k.r
	os.WriteFile(r.s.Msgs.Path, []byte("{"), 0o600)
	if code := k.text(cellA, house, "STOP"); code != 503 {
		t.Fatalf("code %d", code)
	}
	if !r.person("aaaaaaaaaaaaaaaa").TextsStopped {
		t.Error("the person wasn't marked")
	}
	os.WriteFile(r.s.Msgs.Path, []byte("{}"), 0o600)
	if !r.s.Msgs.OptedOut(cellA) {
		t.Error("the STOP was forgotten once the file came back")
	}
}

func TestLeadingStopStillForwards(t *testing.T) {
	k := newHook(t)
	k.text(nobody, house, "Stop by the house at 5")
	if !k.r.s.Msgs.OptedOut(nobody) {
		t.Error("not opted out")
	}
	if k.r.p.count() != 2 {
		t.Errorf("forwarded to %d people, want 2", k.r.p.count())
	}
}
