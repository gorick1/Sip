package texting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

const (
	house  = "+15555550100"
	cellA  = "+15555550111"
	cellB  = "+15555550122"
	nobody = "+15555550199"
)

type sent struct{ from, to, text string }

type fakeProv struct {
	mu   sync.Mutex
	sent []sent
	err  error
}

func (f *fakeProv) Send(ctx context.Context, from, to, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return "", f.err
	}
	f.sent = append(f.sent, sent{from, to, text})
	return fmt.Sprintf("tx-%d", len(f.sent)), nil
}
func (f *fakeProv) NumberStatus(context.Context, string) (NumberStatus, error) {
	return NumberStatus{}, nil
}
func (f *fakeProv) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sent) }

type rig struct {
	t     *testing.T
	st    *store.State
	p     *fakeProv
	s     *Sender
	now   time.Time
	audit []string
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, p: &fakeProv{}, now: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}
	r.st = &store.State{
		Texting: &store.Texting{Enabled: true, Provider: "telnyx", Numbers: []store.TextNumber{{Number: house, Name: "Home", Forward: []string{"aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"}}}},
		Extensions: []store.Extension{
			{ID: "aaaaaaaaaaaaaaaa", Name: "Alex", Cell: cellA, TextsAgreed: true},
			{ID: "bbbbbbbbbbbbbbbb", Name: "Bo", Cell: cellB, TextsAgreed: true},
		},
	}
	r.s = &Sender{P: r.p, Msgs: &Messages{Path: filepath.Join(t.TempDir(), "messages.json"), Now: func() time.Time { return r.now }},
		State:  func() *store.State { return r.st },
		Update: func(f func(*store.State) error) error { return f(r.st) },
		Audit:  func(a, d string) { r.audit = append(r.audit, a+": "+d) },
		Now:    func() time.Time { return r.now }}
	return r
}

func (r *rig) person(id string) *store.Extension { return ext(r.st, id) }

func (r *rig) incoming(from, text string) Message {
	m, err := r.s.Msgs.Add(Message{Dir: "in", House: house, Other: from, Text: text, Status: "received", At: r.now})
	if err != nil {
		r.t.Fatal(err)
	}
	return m
}

func TestGateRefusesUnagreed(t *testing.T) {
	cases := map[string]func(r *rig){
		"no cell":      func(r *rig) { r.person("aaaaaaaaaaaaaaaa").Cell = "" },
		"not agreed":   func(r *rig) { r.person("aaaaaaaaaaaaaaaa").TextsAgreed = false },
		"sent STOP":    func(r *rig) { r.person("aaaaaaaaaaaaaaaa").TextsStopped = true },
		"on opt-out":   func(r *rig) { r.s.Msgs.SetOptOut(cellA, true) },
		"unknown from": nil,
	}
	for name, setup := range cases {
		r := newRig(t)
		from := house
		if setup != nil {
			setup(r)
		} else {
			from = nobody
		}
		err := r.s.ToPerson(context.Background(), "aaaaaaaaaaaaaaaa", from, "hello", "test")
		if !errors.Is(err, ErrRefused) {
			t.Errorf("%s: want ErrRefused, got %v", name, err)
		}
		if r.p.count() != 0 {
			t.Errorf("%s: a text was sent", name)
		}
	}
	// A person who isn't in SipDeck, and texting turned off.
	r := newRig(t)
	if err := r.s.ToPerson(context.Background(), "cccccccccccccccc", house, "hi", "test"); !errors.Is(err, ErrRefused) {
		t.Errorf("unknown person: %v", err)
	}
	r.st.Texting.Enabled = false
	if err := r.s.ToPerson(context.Background(), "aaaaaaaaaaaaaaaa", house, "hi", "test"); !errors.Is(err, ErrRefused) || r.p.count() != 0 {
		t.Errorf("texting off: %v", err)
	}
}

func TestFirstTextSaysStop(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if err := r.s.ToPerson(ctx, "aaaaaaaaaaaaaaaa", house, "dinner is ready", "test"); err != nil {
		t.Fatal(err)
	}
	if err := r.s.ToPerson(ctx, "aaaaaaaaaaaaaaaa", house, "second", "test"); err != nil {
		t.Fatal(err)
	}
	if got := r.p.sent[0].text; !strings.HasSuffix(got, "Reply STOP to stop.") || !strings.HasPrefix(got, "dinner is ready") {
		t.Errorf("first text: %q", got)
	}
	if got := r.p.sent[1].text; got != "second" {
		t.Errorf("second text: %q", got)
	}
	if r.p.sent[0].to != cellA || r.p.sent[0].from != house {
		t.Errorf("sent to %+v", r.p.sent[0])
	}
	for _, a := range r.audit {
		if strings.Contains(a, "dinner") {
			t.Errorf("the text is in the activity log: %s", a)
		}
	}
}

func TestReplyRules(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	// A thread SipDeck started to a number that isn't a saved person.
	r.s.Msgs.Add(Message{Dir: "out", House: house, Other: nobody, Text: "hi", Status: "sent"})
	if err := r.s.Reply(ctx, ConvID(house, nobody), "again"); !errors.Is(err, ErrRefused) {
		t.Errorf("reply to a thread that started outgoing: %v", err)
	}
	if err := r.s.Reply(ctx, ConvID(house, "+15555550177"), "hello"); !errors.Is(err, ErrRefused) {
		t.Errorf("reply to an unknown conversation: %v", err)
	}
	if err := r.s.Reply(ctx, "not a conversation", "hello"); !errors.Is(err, ErrRefused) {
		t.Errorf("reply to a bad conversation: %v", err)
	}
	// A thread someone else started works, until they send STOP.
	const stranger = "+15555550133"
	r.incoming(stranger, "is the shop open")
	if err := r.s.Reply(ctx, ConvID(house, stranger), "yes until five"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	if r.p.count() != 1 || r.p.sent[0].to != stranger || r.p.sent[0].text != "yes until five" {
		t.Errorf("sent: %+v", r.p.sent)
	}
	r.s.Msgs.SetOptOut(stranger, true)
	err := r.s.Reply(ctx, ConvID(house, stranger), "one more thing")
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "STOP") || r.p.count() != 1 {
		t.Errorf("reply after STOP: %v (sent %d)", err, r.p.count())
	}
	// The refusal is kept in the thread as an outgoing, refused message.
	th := r.s.Msgs.Thread(ConvID(house, stranger))
	if last := th[len(th)-1]; last.Dir != "out" || last.Status != "refused" {
		t.Errorf("last message: %+v", last)
	}
}

func TestUrgentTextIgnoresHouseCapButNotStop(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	for i := 0; i < 100; i++ {
		if err := r.s.ToPerson(ctx, "aaaaaaaaaaaaaaaa", house, "x", "test"); err != nil {
			t.Fatalf("send %d: %v", i+1, err)
		}
	}
	if err := r.s.ToPerson(ctx, "aaaaaaaaaaaaaaaa", house, "x", "test"); !errors.Is(err, ErrRefused) {
		t.Fatalf("a normal text over the cap: %v", err)
	}
	if err := r.s.ToPersonUrgent(ctx, "aaaaaaaaaaaaaaaa", house, "911", "alert"); err != nil || r.p.count() != 101 {
		t.Fatalf("urgent text over the cap: %v (sent %d)", err, r.p.count())
	}
	// STOP still wins.
	r.s.Update(func(st *store.State) error { st.Extensions[0].TextsStopped = true; return nil })
	if err := r.s.ToPersonUrgent(ctx, "aaaaaaaaaaaaaaaa", house, "911", "alert"); !errors.Is(err, ErrRefused) || r.p.count() != 101 {
		t.Fatalf("urgent text after STOP: %v (sent %d)", err, r.p.count())
	}
}

func TestHourlyLimits(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	// 100 sends in the hour are fine, the 101st isn't.
	for i := 0; i < 100; i++ {
		if err := r.s.ToPerson(ctx, "aaaaaaaaaaaaaaaa", house, "x", "test"); err != nil {
			t.Fatalf("send %d: %v", i+1, err)
		}
	}
	if err := r.s.ToPerson(ctx, "aaaaaaaaaaaaaaaa", house, "x", "test"); !errors.Is(err, ErrRefused) || r.p.count() != 100 {
		t.Fatalf("101st send: %v (sent %d)", err, r.p.count())
	}
	found := false
	for _, a := range r.audit {
		found = found || strings.HasPrefix(a, "Refused a text") && strings.Contains(a, "100 texts an hour")
	}
	if !found {
		t.Errorf("the activity log doesn't say why: %v", r.audit[len(r.audit)-1])
	}
	r.now = r.now.Add(61 * time.Minute)
	if err := r.s.ToPerson(ctx, "aaaaaaaaaaaaaaaa", house, "x", "test"); err != nil {
		t.Errorf("an hour later: %v", err)
	}

	// Forwards: 10 an hour per sender, and another sender still forwards.
	r = newRig(t)
	r.st.Texting.Numbers[0].Forward = []string{"bbbbbbbbbbbbbbbb"}
	const s1, s2 = "+15555550301", "+15555550302"
	for i := 0; i < 10; i++ {
		if errs := r.s.Forward(ctx, Message{House: house, Other: s1, Text: "hi"}); len(errs) != 0 {
			t.Fatalf("forward %d: %v", i+1, errs)
		}
	}
	if errs := r.s.Forward(ctx, Message{House: house, Other: s1, Text: "hi"}); len(errs) != 1 || !errors.Is(errs[0], ErrRefused) {
		t.Fatalf("11th forward: %v", errs)
	}
	if r.p.count() != 10 {
		t.Fatalf("sent %d", r.p.count())
	}
	if errs := r.s.Forward(ctx, Message{House: house, Other: s2, Text: "hi"}); len(errs) != 0 || r.p.count() != 11 {
		t.Fatalf("other sender: %v (sent %d)", errs, r.p.count())
	}
}

func TestForwardSkipsSender(t *testing.T) {
	r := newRig(t)
	errs := r.s.Forward(context.Background(), Message{House: house, Other: cellA, Text: "from my cell"})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if r.p.count() != 1 || r.p.sent[0].to != cellB {
		t.Fatalf("sent: %+v", r.p.sent)
	}
	if got := r.p.sent[0].text; !strings.HasPrefix(got, "Text from Alex: from my cell") {
		t.Errorf("text: %q", got)
	}
	// An outside sender is named by a pretty number.
	r.s.Forward(context.Background(), Message{House: house, Other: nobody, Text: "hello"})
	if got := r.p.sent[len(r.p.sent)-1].text; !strings.HasPrefix(got, "Text from (555) 555-0199: hello") {
		t.Errorf("text: %q", got)
	}
}

func TestTelnyxClient(t *testing.T) {
	const key = "KEY0123456789secret"
	var gotAuth, gotCT string
	var gotBody map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v2/messages", func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotCT = r.Header.Get("Authorization"), r.Header.Get("Content-Type")
		gotBody = map[string]string{}
		var in map[string]any
		decodeJSON(r, &in)
		for k, v := range in {
			gotBody[k] = fmt.Sprint(v)
		}
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"errors":[{"detail":"bad key `+r.Header.Get("Authorization")+`"}]}`)
			return
		}
		fmt.Fprint(w, `{"data":{"id":"msg-1"}}`)
	})
	mux.HandleFunc("GET /v2/phone_numbers/{n}/messaging", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("n") {
		case "+15555550100":
			fmt.Fprint(w, `{"data":{"messaging_profile_id":"p1","type":"toll-free","features":{"sms":{"domestic_two_way":true}}}}`)
		case "+15555550101":
			fmt.Fprint(w, `{"data":{"messaging_profile_id":null,"type":"longcode","features":{}}}`)
		case "+15555550102":
			fmt.Fprint(w, `{"data":{"messaging_profile_id":"p1","type":"longcode","features":{"sms":null}}}`)
		default:
			w.WriteHeader(404)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Telnyx{BaseURL: srv.URL, Key: key}
	ctx := context.Background()

	id, err := c.Send(ctx, house, cellA, "hello")
	if err != nil || id != "msg-1" {
		t.Fatalf("send: %q %v", id, err)
	}
	if gotAuth != "Bearer "+key || gotCT != "application/json" || gotBody["from"] != house || gotBody["to"] != cellA || gotBody["text"] != "hello" {
		t.Errorf("request: %q %q %v", gotAuth, gotCT, gotBody)
	}
	bad := &Telnyx{BaseURL: srv.URL, Key: "KEYwrong0123456"}
	if _, err := bad.Send(ctx, house, cellA, "hello"); err == nil || strings.Contains(err.Error(), "KEYwrong0123456") {
		t.Errorf("401 error: %v", err)
	}

	st, err := c.NumberStatus(ctx, "+15555550100")
	if err != nil || !st.CanText || st.Kind != "toll-free" || st.FixURL != "https://portal.telnyx.com/#/app/messaging" {
		t.Errorf("with a profile: %+v %v", st, err)
	}
	st, err = c.NumberStatus(ctx, "+15555550101")
	if err != nil || st.CanText || st.Kind != "local" || st.Detail == "" {
		t.Errorf("without a profile: %+v %v", st, err)
	}
	if st, _ = c.NumberStatus(ctx, "+15555550102"); st.CanText {
		t.Errorf("profile without sms: %+v", st)
	}
	if _, err := c.NumberStatus(ctx, "+15555550999"); err == nil {
		t.Error("unknown number should be an error")
	}
}

func decodeJSON(r *http.Request, v any) { json.NewDecoder(r.Body).Decode(v) }

var ctxBG = context.Background()

func TestForwardCountsEachPerson(t *testing.T) {
	r := newRig(t) // two people on the list
	const s1 = "+15555550301"
	for i := 0; i < 5; i++ {
		if errs := r.s.Forward(ctxBG, Message{House: house, Other: s1, Text: "hi"}); len(errs) != 0 {
			t.Fatalf("forward %d: %v", i+1, errs)
		}
	}
	if errs := r.s.Forward(ctxBG, Message{House: house, Other: s1, Text: "hi"}); len(errs) != 1 || r.p.count() != 10 {
		t.Fatalf("6th text from one sender: %v (sent %d)", errs, r.p.count())
	}
}

func TestForwardTotalCapAndForgetting(t *testing.T) {
	r := newRig(t)
	for i := 0; i < 5; i++ { // five senders use up 50 forwards
		for j := 0; j < 5; j++ {
			if errs := r.s.Forward(ctxBG, Message{House: house, Other: fmt.Sprintf("+1555555040%d", i), Text: "x"}); len(errs) != 0 {
				t.Fatalf("sender %d text %d: %v", i, j, errs)
			}
		}
	}
	if errs := r.s.Forward(ctxBG, Message{House: house, Other: "+15555550409", Text: "x"}); len(errs) != 1 {
		t.Fatalf("a sixth sender got through: %v", errs)
	}
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "mine", "test"); err != nil {
		t.Errorf("your own text has no room: %v", err)
	}
	r.now = r.now.Add(61 * time.Minute)
	r.s.Forward(ctxBG, Message{House: house, Other: "+15555550409", Text: "x"})
	if len(r.s.fwd) != 1 {
		t.Errorf("%d senders remembered after an hour", len(r.s.fwd))
	}
}

func TestProviderOptOutIsRecorded(t *testing.T) {
	r := newRig(t)
	r.p.err = ErrOptedOut
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "hi", "test"); !errors.Is(err, ErrRefused) {
		t.Fatalf("got %v", err)
	}
	r.p.err = nil
	if !r.s.Msgs.OptedOut(cellA) || !r.person("aaaaaaaaaaaaaaaa").TextsStopped {
		t.Error("the opt-out wasn't recorded")
	}
	if err := r.s.ToPerson(ctxBG, "aaaaaaaaaaaaaaaa", house, "hi", "test"); !errors.Is(err, ErrRefused) || r.p.count() != 0 {
		t.Errorf("tried again: %v", err)
	}
}

func TestTelnyxOptOutCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"errors":[{"code":"40300","title":"Blocked due to STOP message"}]}`)
	}))
	defer srv.Close()
	if _, err := (&Telnyx{BaseURL: srv.URL, Key: "KEY0123456789abcdef"}).Send(ctxBG, house, cellA, "hi"); !errors.Is(err, ErrOptedOut) {
		t.Errorf("got %v", err)
	}
}
