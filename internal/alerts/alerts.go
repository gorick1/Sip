// Package alerts tells people about events they chose: a missed call, a new
// voicemail, a 911 call, an AI that couldn't answer, a line or phone that
// went offline, a doorbell press. Each person picks the events and how they
// arrive (text, e-mail, Home Assistant notification or webhook). The
// house-wide health alerts are separate and untouched.
package alerts

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorick1/Sip/internal/store"
)

// The kinds of event, and the channels, as stored.
const (
	KindMissed    = "missed_call"
	KindVoicemail = "voicemail"
	KindEmergency = "emergency"
	KindAIMissed  = "ai_missed"
	KindOffline   = "offline"
	KindDoorbell  = "doorbell"
	KindAssistant = "assistant"
)

const (
	perHour     = 30
	maxText     = 600
	deliverWait = 20 * time.Second
)

// Event is one thing worth telling people about.
type Event struct {
	Kind        string
	Title, Body string
	Ext         string // for voicemail: the box's person; empty = house-wide
	Mailbox     string // shared mailbox id for voicemail
	Key         string // stable id, for once-only
}

// Router works out who wants an event and delivers it. Every channel is a
// function, so tests use fakes.
type Router struct {
	State   func() *store.State
	Text    func(ctx context.Context, extID, text, reason string, urgent bool) error // Sender.ToPerson (ToPersonUrgent for 911) with the first texting number
	Email   func(ctx context.Context, to, subject, body string) error
	Notify  func(ctx context.Context, service, title, body, tag string) error
	Webhook func(ctx context.Context, body map[string]any) error
	Audit   func(action, detail string)
	Now     func() time.Time
	Loc     *time.Location

	mu     sync.Mutex
	sent   map[string][]time.Time // person -> recent alerts
	warned map[string]time.Time   // person -> when the limit was last logged
	wg     sync.WaitGroup
}

func (r *Router) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Router) audit(action, detail string) {
	if r.Audit != nil {
		r.Audit(action, detail)
	}
}

// Wait blocks until every delivery started so far has finished (tests, shutdown).
func (r *Router) Wait() { r.wg.Wait() }

// Quiet reports whether t falls inside the person's quiet hours, which may
// cross midnight (22:00 to 07:00).
func Quiet(a store.PersonAlerts, t time.Time, loc *time.Location) bool {
	if !a.QuietOn {
		return false
	}
	from, ok1 := minutes(a.QuietFrom)
	to, ok2 := minutes(a.QuietTo)
	if !ok1 || !ok2 || from == to {
		return false
	}
	if loc != nil {
		t = t.In(loc)
	}
	m := t.Hour()*60 + t.Minute()
	if from < to {
		return m >= from && m < to
	}
	return m >= from || m < to
}

func minutes(hhmm string) (int, bool) {
	h, m, ok := strings.Cut(hhmm, ":")
	if !ok {
		return 0, false
	}
	hh, e1 := strconv.Atoi(h)
	mm, e2 := strconv.Atoi(m)
	if e1 != nil || e2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, false
	}
	return hh*60 + mm, true
}

// setUp lists the channels this person can be reached on right now.
func setUp(p *store.Extension, st *store.State) []string {
	var out []string
	if p.Cell != "" && p.TextsAgreed {
		out = append(out, "text")
	}
	if p.Email != "" {
		out = append(out, "email")
	}
	if p.Alerts.HANotify != "" {
		out = append(out, "ha")
	}
	return out
}

func (r *Router) recipients(st *store.State, e Event) []*store.Extension {
	var out []*store.Extension
	for i := range st.Extensions {
		p := &st.Extensions[i]
		if e.Kind == KindVoicemail {
			// The person whose own box it is, or everyone who uses the shared box.
			mine := e.Mailbox == "" && e.Ext != "" && p.ID == e.Ext
			shared := e.Mailbox != "" && p.MailboxID == e.Mailbox && p.Voicemail
			if !mine && !shared {
				continue
			}
		}
		out = append(out, p)
	}
	return out
}

func rule(p *store.Extension, kind string) *store.AlertRule {
	for i := range p.Alerts.Rules {
		if p.Alerts.Rules[i].Kind == kind {
			return &p.Alerts.Rules[i]
		}
	}
	return nil
}

// allow applies the hourly limit; false means drop (and say so once an hour).
func (r *Router) allow(p *store.Extension, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sent == nil {
		r.sent = map[string][]time.Time{}
	}
	if r.warned == nil {
		r.warned = map[string]time.Time{}
	}
	recent := r.sent[p.ID][:0]
	for _, t := range r.sent[p.ID] {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	if len(recent) >= perHour {
		r.sent[p.ID] = recent
		if last, ok := r.warned[p.ID]; !ok || now.Sub(last) >= time.Hour {
			r.warned[p.ID] = now
			r.audit("Alerts held back", fmt.Sprintf("%s: more than %d alerts in an hour, so the rest are dropped (911 alerts still go through)", p.Name, perHour))
		}
		return false
	}
	r.sent[p.ID] = append(recent, now)
	return true
}

// Raise sends the event to everyone who chose it. It returns at once: the
// deliveries run in the background.
func (r *Router) Raise(ctx context.Context, e Event) {
	if r.State == nil {
		return
	}
	defer r.guard("raising an alert")
	st := r.State()
	now := r.now()
	hook := st.Settings.HAWebhookURL != ""
	for _, p := range r.recipients(st, e) {
		emergency := e.Kind == KindEmergency
		rl := rule(p, e.Kind)
		var via []string
		if rl != nil {
			via = rl.Via
		}
		if emergency && len(via) == 0 {
			via = setUp(p, st)
		}
		if len(via) == 0 {
			continue
		}
		if !emergency {
			if Quiet(p.Alerts, now, r.Loc) || !r.allow(p, now) {
				continue
			}
		}
		if emergency {
			r.raiseEmergency(ctx, p, e, via, setUp(p, st), hook)
			continue
		}
		for _, ch := range via {
			r.deliver(ctx, p.ID, p.Name, ch, e, hook)
		}
	}
}

func clipText(s string) string {
	if utf8.RuneCountInString(s) <= maxText {
		return s
	}
	return string([]rune(s)[:maxText])
}

var channelName = map[string]string{"text": "Text", "email": "E-mail", "ha": "Home Assistant notification", "webhook": "Webhook"}

// send delivers on one channel and returns the plain reason it failed.
func (r *Router) send(ctx context.Context, personID, person, ch string, e Event, hook bool) error {
	kind, title, body := e.Kind, e.Title, e.Body
	switch ch {
	case "text":
		if r.Text == nil {
			return errors.New("texting isn't set up")
		}
		text := title
		if body != "" {
			text += "\n" + body
		}
		return r.Text(ctx, personID, clipText(text), "alert", kind == KindEmergency)
	case "email":
		if r.Email == nil {
			return errors.New("e-mail isn't set up")
		}
		to := ""
		if r.State != nil {
			for _, p := range r.State().Extensions {
				if p.ID == personID {
					to = p.Email
				}
			}
		}
		if to == "" {
			return errors.New("no e-mail address saved")
		}
		return r.Email(ctx, to, title, body+"\n\n— SipDeck")
	case "ha":
		service := ""
		if r.State != nil {
			for _, p := range r.State().Extensions {
				if p.ID == personID {
					service = p.Alerts.HANotify
				}
			}
		}
		if service == "" || r.Notify == nil {
			return errors.New("no Home Assistant notification name saved")
		}
		return r.Notify(ctx, service, title, body, tagFor(e))
	case "webhook":
		if !hook || r.Webhook == nil {
			return errors.New("no Home Assistant webhook is set up under Settings")
		}
		return r.Webhook(ctx, map[string]any{"event": "sipdeck_alert", "kind": kind, "title": title, "body": body, "person": person})
	}
	return errors.New("unknown way to send")
}

// tagFor is a notification tag unique to the event, so a later alert never
// replaces a 911 one on the phone.
func tagFor(e Event) string {
	k := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			return c
		}
		return '-'
	}, e.Key)
	if k == "" {
		k = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return "sipdeck-" + e.Kind + "-" + k
}

// guard keeps one failed delivery from taking SipDeck down.
func (r *Router) guard(what string) {
	if p := recover(); p != nil {
		r.audit("Alert not sent", fmt.Sprintf("%s: something went wrong (%v)", what, p))
	}
}

func (r *Router) deliver(ctx context.Context, personID, person, ch string, e Event, hook bool) {
	r.wg.Add(1)
	base := context.WithoutCancel(ctx)
	go func() {
		defer r.wg.Done()
		defer r.guard(person)
		dctx, cancel := context.WithTimeout(base, deliverWait)
		defer cancel()
		if err := r.send(dctx, personID, person, ch, e, hook); err != nil {
			r.audit("Alert not sent", fmt.Sprintf("%s, %s: %s", person, strings.ToLower(channelName[ch]), err.Error()))
		}
	}()
}

// raiseEmergency sends a 911 alert on the channels the person chose. If none
// of them gets through, it tries every other channel they have set up, and
// the activity log says which went.
func (r *Router) raiseEmergency(ctx context.Context, p *store.Extension, e Event, chosen, available []string, hook bool) {
	id, name := p.ID, p.Name
	r.wg.Add(1)
	base := context.WithoutCancel(ctx)
	go func() {
		defer r.wg.Done()
		defer r.guard(name)
		tried := map[string]bool{}
		try := func(chs []string) (ok []string) {
			var mu sync.Mutex
			var wg sync.WaitGroup
			for _, ch := range chs {
				if tried[ch] {
					continue
				}
				tried[ch] = true
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer r.guard(name)
					dctx, cancel := context.WithTimeout(base, deliverWait)
					defer cancel()
					if err := r.send(dctx, id, name, ch, e, hook); err != nil {
						r.audit("Alert not sent", fmt.Sprintf("%s, %s: %s", name, strings.ToLower(channelName[ch]), err.Error()))
						return
					}
					mu.Lock()
					ok = append(ok, strings.ToLower(channelName[ch]))
					mu.Unlock()
				}()
			}
			wg.Wait()
			return ok
		}
		sent := try(chosen)
		if len(sent) == 0 {
			sent = try(available)
		}
		if len(sent) > 0 {
			r.audit("911 alert sent", fmt.Sprintf("%s: %s", name, strings.Join(sent, ", ")))
		} else {
			r.audit("911 alert not sent", name+": no channel got through")
		}
	}()
}

// Test sends "SipDeck test alert" on every channel the person has set up
// and says, for each, "sent" or the plain reason. It waits for the answers.
func (r *Router) Test(ctx context.Context, extID string) []string {
	if r.State == nil {
		return nil
	}
	st := r.State()
	var p *store.Extension
	for i := range st.Extensions {
		if st.Extensions[i].ID == extID {
			p = &st.Extensions[i]
		}
	}
	if p == nil {
		return []string{"That person isn't in SipDeck."}
	}
	chans := []string{}
	if p.Cell != "" {
		chans = append(chans, "text")
	}
	if p.Email != "" {
		chans = append(chans, "email")
	}
	if p.Alerts.HANotify != "" {
		chans = append(chans, "ha")
	}
	hook := st.Settings.HAWebhookURL != ""
	if hook {
		chans = append(chans, "webhook")
	}
	if len(chans) == 0 {
		return []string{"Nothing is set up for this person yet. Add a cell number, an e-mail address or a Home Assistant notification name."}
	}
	out := make([]string, len(chans))
	var wg sync.WaitGroup
	for i, ch := range chans {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer r.guard(p.Name)
			dctx, cancel := context.WithTimeout(ctx, deliverWait)
			defer cancel()
			res := "sent"
			ev := Event{Kind: "test", Title: "SipDeck test alert", Body: "If you can read this, alerts reach you here."}
			if err := r.send(dctx, p.ID, p.Name, ch, ev, hook); err != nil {
				res = err.Error()
			}
			out[i] = channelName[ch] + ": " + res
		}()
	}
	wg.Wait()
	return out
}
