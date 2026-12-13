package alerts

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// fake records every delivery; nothing here touches a network.
type fake struct {
	mu       sync.Mutex
	texts    []string // "extID|text"
	emails   []string // "to|subject"
	notifies []string // "service|title"
	hooks    []map[string]any
	audits   []string
	textErr  error
	urgent   []bool
	tags     []string
}

func (f *fake) router(st *store.State, now time.Time) *Router {
	return &Router{
		State: func() *store.State { return st },
		Text: func(_ context.Context, id, text, _ string, urgent bool) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.textErr != nil {
				return f.textErr
			}
			f.texts = append(f.texts, id+"|"+text)
			f.urgent = append(f.urgent, urgent)
			return nil
		},
		Email: func(_ context.Context, to, subject, _ string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.emails = append(f.emails, to+"|"+subject)
			return nil
		},
		Notify: func(_ context.Context, service, title, _, tag string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.tags = append(f.tags, tag)
			f.notifies = append(f.notifies, service+"|"+title)
			return nil
		},
		Webhook: func(_ context.Context, body map[string]any) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.hooks = append(f.hooks, body)
			return nil
		},
		Audit: func(action, detail string) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.audits = append(f.audits, action+": "+detail)
		},
		Now: func() time.Time { return now },
		Loc: time.UTC,
	}
}

func person(id string, a store.PersonAlerts) store.Extension {
	return store.Extension{ID: id, Name: "Person " + id, Email: id + "@example.test", Alerts: a}
}

var at = func(h, m int) time.Time { return time.Date(2026, 3, 1, h, m, 0, 0, time.UTC) }

func TestEmergencyIgnoresQuietAndLimit(t *testing.T) {
	a := store.PersonAlerts{
		HANotify: "notify.mobile_app_phone", QuietOn: true, QuietFrom: "22:00", QuietTo: "07:00",
		Rules: []store.AlertRule{{Kind: KindEmergency, Via: []string{"email", "ha"}}, {Kind: KindMissed, Via: []string{"email"}}},
	}
	st := &store.State{Extensions: []store.Extension{person("a", a)}}
	f := &fake{}
	r := f.router(st, at(23, 0))
	// Over the hourly limit as well as in quiet hours.
	r.sent = map[string][]time.Time{"a": make([]time.Time, perHour)}
	for i := range r.sent["a"] {
		r.sent["a"][i] = at(22, 59)
	}
	r.Raise(context.Background(), Event{Kind: KindMissed, Title: "Missed call"})
	r.Raise(context.Background(), Event{Kind: KindEmergency, Title: "911 was dialed"})
	r.Wait()
	if len(f.emails) != 1 || !strings.HasSuffix(f.emails[0], "|911 was dialed") || len(f.notifies) != 1 {
		t.Fatalf("emails=%v notifies=%v", f.emails, f.notifies)
	}
	// Over the limit but not quiet: a missed call is dropped, 911 still goes.
	a.QuietOn = false
	st.Extensions[0].Alerts = a
	f2 := &fake{}
	r2 := f2.router(st, at(23, 0))
	r2.sent = r.sent
	r2.Raise(context.Background(), Event{Kind: KindMissed, Title: "Missed call"})
	r2.Raise(context.Background(), Event{Kind: KindEmergency, Title: "911 was dialed"})
	r2.Wait()
	if len(f2.emails) != 1 || !strings.HasSuffix(f2.emails[0], "|911 was dialed") {
		t.Fatalf("emails=%v", f2.emails)
	}
	held := 0
	for _, a := range f2.audits {
		if strings.Contains(a, "held back") {
			held++
		}
	}
	if held != 1 {
		t.Fatalf("limit not logged once: %v", f2.audits)
	}
}

func TestEmergencyWithoutRuleUsesEverything(t *testing.T) {
	p := person("a", store.PersonAlerts{HANotify: "notify.mobile_app_phone"})
	q := person("b", store.PersonAlerts{}) // email only
	q.Email = ""                           // nothing set up: gets nothing
	st := &store.State{Extensions: []store.Extension{p, q}}
	f := &fake{}
	r := f.router(st, at(12, 0))
	r.Raise(context.Background(), Event{Kind: KindEmergency, Title: "911"})
	r.Wait()
	if len(f.emails) != 1 || len(f.notifies) != 1 || len(f.texts) != 0 {
		t.Fatalf("emails=%v notifies=%v texts=%v", f.emails, f.notifies, f.texts)
	}
}

func TestTextRefusedOthersStillSend(t *testing.T) {
	p := person("a", store.PersonAlerts{Rules: []store.AlertRule{{Kind: KindDoorbell, Via: []string{"text", "email"}}}})
	p.Cell = "+15550100"
	st := &store.State{Extensions: []store.Extension{p}}
	f := &fake{textErr: errors.New("Person a hasn't agreed to texts.")}
	r := f.router(st, at(12, 0))
	r.Raise(context.Background(), Event{Kind: KindDoorbell, Title: "Front: someone's at the door"})
	r.Wait()
	if len(f.texts) != 0 || len(f.emails) != 1 {
		t.Fatalf("texts=%v emails=%v", f.texts, f.emails)
	}
	if len(f.audits) != 1 || !strings.Contains(f.audits[0], "agreed") {
		t.Fatalf("refusal not audited: %v", f.audits)
	}
}

func TestQuietAcrossMidnight(t *testing.T) {
	a := store.PersonAlerts{QuietOn: true, QuietFrom: "22:00", QuietTo: "07:00"}
	for _, c := range []struct {
		h, m  int
		quiet bool
	}{{23, 30, true}, {6, 59, true}, {7, 0, false}, {21, 59, false}, {22, 0, true}, {0, 0, true}} {
		if got := Quiet(a, at(c.h, c.m), time.UTC); got != c.quiet {
			t.Errorf("%02d:%02d quiet=%v, want %v", c.h, c.m, got, c.quiet)
		}
	}
	// The box's time zone decides, not the clock's.
	zone := time.FixedZone("x", -5*3600)
	if !Quiet(a, at(3, 30), zone) { // 22:30 the evening before, there
		t.Error("expected quiet in the box's zone")
	}
	a.QuietOn = false
	if Quiet(a, at(23, 30), time.UTC) {
		t.Error("quiet hours off")
	}
}

func TestVoicemailGoesToBoxPeople(t *testing.T) {
	via := store.PersonAlerts{Rules: []store.AlertRule{{Kind: KindVoicemail, Via: []string{"email"}}}}
	own, shared, other := person("own", via), person("sh", via), person("ot", via)
	shared.MailboxID, shared.Voicemail = "box1", true
	other.MailboxID = "box2"
	st := &store.State{Extensions: []store.Extension{own, shared, other}}
	f := &fake{}
	r := f.router(st, at(12, 0))
	r.Raise(context.Background(), Event{Kind: KindVoicemail, Title: "New voicemail", Mailbox: "box1"})
	r.Raise(context.Background(), Event{Kind: KindVoicemail, Title: "New voicemail", Ext: "own"})
	r.Wait()
	got := strings.Join(f.emails, ",")
	if len(f.emails) != 2 || !strings.Contains(got, "sh@") || !strings.Contains(got, "own@") || strings.Contains(got, "ot@") {
		t.Fatalf("emails=%v", f.emails)
	}
}

func TestEmergencyFallsBackWhenChosenChannelFails(t *testing.T) {
	p := person("a", store.PersonAlerts{HANotify: "notify.mobile_app_phone", Rules: []store.AlertRule{{Kind: KindEmergency, Via: []string{"text"}}}})
	p.Cell = "+15550100"
	p.TextsAgreed = true
	st := &store.State{Extensions: []store.Extension{p}}
	f := &fake{textErr: errors.New("replied STOP")}
	r := f.router(st, at(12, 0))
	r.Raise(context.Background(), Event{Kind: KindEmergency, Title: "911 was dialed", Key: "k1"})
	r.Wait()
	if len(f.emails) != 1 || len(f.notifies) != 1 || len(f.texts) != 0 {
		t.Fatalf("emails=%v notifies=%v", f.emails, f.notifies)
	}
	if a := strings.Join(f.audits, "\n"); !strings.Contains(a, "911 alert sent: Person a:") || !strings.Contains(a, "e-mail") || !strings.Contains(a, "home assistant") {
		t.Fatalf("audit: %v", f.audits)
	}
	// When the chosen channel works, the others are left alone.
	f2 := &fake{}
	r2 := f2.router(st, at(12, 0))
	r2.Raise(context.Background(), Event{Kind: KindEmergency, Title: "911 was dialed", Key: "k1"})
	r2.Wait()
	if len(f2.texts) != 1 || len(f2.emails) != 0 || !f2.urgent[0] {
		t.Fatalf("texts=%v emails=%v urgent=%v", f2.texts, f2.emails, f2.urgent)
	}
}

func TestNotificationTagsAreUniquePerEvent(t *testing.T) {
	via := store.PersonAlerts{HANotify: "notify.mobile_app_phone", Rules: []store.AlertRule{
		{Kind: KindEmergency, Via: []string{"ha"}}, {Kind: KindMissed, Via: []string{"ha"}}}}
	st := &store.State{Extensions: []store.Extension{person("a", via)}}
	f := &fake{}
	r := f.router(st, at(12, 0))
	r.Raise(context.Background(), Event{Kind: KindEmergency, Title: "911", Key: "emergency-1-a"})
	r.Raise(context.Background(), Event{Kind: KindMissed, Title: "Missed", Key: "missed-9.1"})
	r.Raise(context.Background(), Event{Kind: KindMissed, Title: "Missed", Key: "missed-9.2"})
	r.Wait()
	seen := map[string]bool{}
	for _, tg := range f.tags {
		seen[tg] = true
	}
	if len(f.tags) != 3 || len(seen) != 3 {
		t.Fatalf("tags: %v", f.tags)
	}
}
