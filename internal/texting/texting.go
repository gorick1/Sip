// Package texting sends and receives texts through a phone company (Telnyx
// first). Every text SipDeck sends goes through Sender: it is the one place
// that decides who may be texted, and nothing in this package or the web
// layer takes a bare number from a caller. A send names a person (by
// extension id) or a conversation that someone else started.
package texting

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorick1/Sip/internal/store"
)

const (
	maxSendsPerHour    = 100
	maxForwardsPerHour = 10 // texts forwarded an hour, counting each person, per outside sender
	maxForwardsTotal   = 50 // and in all, so your own texts always have room under the 100
	maxTextLen         = 1600
	stopLine           = "\n\nReply STOP to stop."
)

// Provider is a phone company that carries texts.
type Provider interface {
	Send(ctx context.Context, from, to, text string) (id string, err error)
	NumberStatus(ctx context.Context, number string) (NumberStatus, error)
}

// NumberStatus says whether a number can text, in plain words.
type NumberStatus struct {
	CanText bool   `json:"can_text"`
	Kind    string `json:"kind"` // "toll-free" | "local"
	Detail  string `json:"detail"`
	FixURL  string `json:"fix_url"`
}

// ErrRefused marks a text SipDeck chose not to send. Its message is plain
// words for the person who asked.
var ErrRefused = errors.New("refused")

type refusal string

func (r refusal) Error() string        { return string(r) }
func (r refusal) Is(target error) bool { return target == ErrRefused }

func refuse(format string, a ...any) error { return refusal(fmt.Sprintf(format, a...)) }

// Sender is the gate every outgoing text passes.
type Sender struct {
	P      Provider
	Msgs   *Messages
	State  func() *store.State
	Update func(func(*store.State) error) error
	Audit  func(action, detail string) // never gets the text itself
	Now    func() time.Time
	// Async answers the phone company before forwarding finishes.
	Async bool

	mu      sync.Mutex
	fwd     map[string][]time.Time // sender number -> recent forwards
	fwdAll  []time.Time
	ignored map[string]bool // numbers texted that aren't ours, audited once
}

type userKey struct{}

// WithUser notes who asked, for the activity log.
func WithUser(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, userKey{}, name)
}

func (s *Sender) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Sender) audit(ctx context.Context, action, detail string) {
	if s.Audit == nil {
		return
	}
	if u, _ := ctx.Value(userKey{}).(string); u != "" {
		detail += " (by " + u + ")"
	}
	s.Audit(action, detail)
}

// Pretty writes a number the way a person says it.
func Pretty(n string) string {
	if len(n) == 12 && strings.HasPrefix(n, "+1") {
		return "(" + n[2:5] + ") " + n[5:8] + "-" + n[8:]
	}
	return n
}

func ext(st *store.State, id string) *store.Extension {
	for i := range st.Extensions {
		if st.Extensions[i].ID == id {
			return &st.Extensions[i]
		}
	}
	return nil
}

// PersonByCell finds the person whose cell number this is.
func PersonByCell(st *store.State, n string) *store.Extension {
	if n == "" {
		return nil
	}
	for i := range st.Extensions {
		if st.Extensions[i].Cell == n {
			return &st.Extensions[i]
		}
	}
	return nil
}

func houseNumber(st *store.State, n string) bool {
	if st.Texting == nil {
		return false
	}
	for _, x := range st.Texting.Numbers {
		if x.Number == n {
			return true
		}
	}
	return false
}

func (s *Sender) refused(ctx context.Context, house, other, person, text, who string, err error) error {
	return s.refusedFor(ctx, "", house, other, person, text, who, err)
}

// refusedFor logs a refusal. Refused forwards aren't kept in the thread, so
// a flood of them can't fill the message file.
func (s *Sender) refusedFor(ctx context.Context, reason, house, other, person, text, who string, err error) error {
	s.audit(ctx, "Refused a text", "to "+who+": "+err.Error())
	if s.Msgs != nil && reason != "forward" && store.ValidE164(house) && store.ValidE164(other) {
		s.Msgs.Add(Message{Conv: ConvID(house, other), Dir: "out", House: house, Other: other, Text: clip(text, maxTextLen), Status: "refused", Person: person})
	}
	return err
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

func checkText(text string) error {
	n := utf8.RuneCountInString(text)
	if n < 1 || n > maxTextLen {
		return refuse("A text needs 1 to %d characters.", maxTextLen)
	}
	return nil
}

// ToPerson texts a person saved in SipDeck, from one of the house numbers.
// They must have a cell, have agreed, and not have sent STOP.
func (s *Sender) ToPerson(ctx context.Context, extID, from, text, reason string) error {
	return s.toPerson(ctx, extID, from, text, reason, false)
}

// ToPersonUrgent is ToPerson for a 911 alert: it is not held back by the
// house's hourly cap. Agreement, STOP and every other rule still apply.
func (s *Sender) ToPersonUrgent(ctx context.Context, extID, from, text, reason string) error {
	return s.toPerson(ctx, extID, from, text, reason, true)
}

func (s *Sender) toPerson(ctx context.Context, extID, from, text, reason string, urgent bool) error {
	st := s.State()
	p := ext(st, extID)
	who := "someone"
	if p != nil {
		who = p.Name
	}
	if !st.TextingReady() {
		return s.refused(ctx, "", "", "", text, who, refuse("Texting is off. Set it up under Connections."))
	}
	if p == nil {
		return s.refused(ctx, "", "", "", text, who, refuse("That person isn't in SipDeck."))
	}
	deny := func(format string, a ...any) error {
		return s.refusedFor(ctx, reason, from, p.Cell, p.ID, text, p.Name, refuse(format, a...))
	}
	body := text
	if !p.TextsIntroduced {
		body += stopLine
	}
	switch {
	case s.Msgs.Damaged() != "":
		return deny("%s", s.Msgs.Damaged())
	case checkText(text) != nil || utf8.RuneCountInString(body) > maxTextLen:
		return deny("A text needs 1 to %d characters.", maxTextLen)
	case p.Cell == "":
		return deny("%s has no cell number saved.", p.Name)
	case !p.TextsAgreed:
		return deny("%s hasn't agreed to texts.", p.Name)
	case p.TextsStopped || (s.Msgs != nil && s.Msgs.OptedOut(p.Cell)):
		return deny("%s replied STOP. Texts to them are off until they reply START.", p.Name)
	case !houseNumber(st, from):
		return deny("That isn't one of your texting numbers.")
	case houseNumber(st, p.Cell):
		return deny("%s's cell number is one of your texting numbers.", p.Name)
	}
	if err := s.deliver(ctx, from, p.Cell, p.ID, text, body, reason, p.Name, urgent); err != nil {
		return err
	}
	if !p.TextsIntroduced {
		s.Update(func(st *store.State) error {
			if e := ext(st, extID); e != nil {
				e.TextsIntroduced = true
			}
			return nil
		})
	}
	return nil
}

// Reply answers a conversation someone else started.
func (s *Sender) Reply(ctx context.Context, conv, text string) error {
	st := s.State()
	house, other, ok := SplitConv(conv)
	if !st.TextingReady() {
		return s.refused(ctx, "", "", "", text, "a conversation", refuse("Texting is off. Set it up under Connections."))
	}
	if !ok {
		return s.refused(ctx, "", "", "", text, "a conversation", refuse("That conversation isn't here."))
	}
	who := Pretty(other)
	p := PersonByCell(st, other)
	if p != nil {
		who = p.Name
	}
	person := ""
	if p != nil {
		person = p.ID
	}
	if d := s.Msgs.Damaged(); d != "" {
		return s.refused(ctx, "", "", "", text, who, refuse("%s", d))
	}
	if !s.Msgs.StartedIncoming(conv) {
		// A person who agreed can be texted by name even when SipDeck wrote first.
		if p != nil && p.TextsAgreed {
			return s.ToPerson(ctx, p.ID, house, text, "reply")
		}
		return s.refused(ctx, "", "", "", text, who, refuse("You can only reply to a text someone sent you."))
	}
	deny := func(format string, a ...any) error {
		return s.refused(ctx, house, other, person, text, who, refuse(format, a...))
	}
	switch {
	case s.Msgs.Damaged() != "":
		return deny("%s", s.Msgs.Damaged())
	case checkText(text) != nil:
		return deny("A text needs 1 to %d characters.", maxTextLen)
	case s.Msgs.OptedOut(other) || (p != nil && p.TextsStopped):
		return deny("They replied STOP. Texts to them are off until they reply START.")
	case !houseNumber(st, house):
		return deny("That number isn't set up for texting any more.")
	case houseNumber(st, other):
		return deny("That is one of your own texting numbers.")
	}
	return s.deliver(ctx, house, other, person, text, text, "reply", who, false)
}

// deliver applies the hourly limit, records the text and hands it to the
// phone company. body is what goes out; text is what the thread shows.
func (s *Sender) deliver(ctx context.Context, house, other, person, text, body, reason, who string, urgent bool) error {
	s.mu.Lock()
	if !urgent && s.Msgs.sentSince(s.now().Add(-time.Hour)) >= maxSendsPerHour {
		s.mu.Unlock()
		return s.refused(ctx, house, other, person, text, who, refuse("SipDeck sends at most %d texts an hour. Try again later.", maxSendsPerHour))
	}
	m, err := s.Msgs.Add(Message{Conv: ConvID(house, other), Dir: "out", House: house, Other: other, Text: text, At: s.now(), Status: "sending", Person: person})
	s.mu.Unlock()
	if err != nil { // can't keep a record, so nothing is sent
		s.audit(ctx, "Refused a text", "to "+who+": SipDeck couldn't save the text")
		return refuse("SipDeck couldn't save the text, so it wasn't sent.")
	}
	id, err := s.P.Send(ctx, house, other, body)
	if errors.Is(err, ErrOptedOut) {
		s.Msgs.finish(m.ID, "", "refused")
		s.setStopped(other, true)
		s.audit(ctx, "Texts stopped", who+" has opted out at the phone company")
		return refuse("%s has opted out of texts. Texts to them are off until they reply START.", who)
	}
	if err != nil {
		s.Msgs.finish(m.ID, "", "failed")
		s.audit(ctx, "Couldn't send a text", "to "+who+" ("+reason+"): "+err.Error())
		return fmt.Errorf("Couldn't send the text: %w", err)
	}
	s.Msgs.finish(m.ID, id, "sent")
	s.audit(ctx, "Sent a text", "to "+who+" ("+reason+")")
	return nil
}

// Forward passes an incoming text on to the people chosen for that number.
// Nobody gets their own text back, and one outside sender can cause at most
// ten forwards an hour.
func (s *Sender) Forward(ctx context.Context, in Message) []error {
	st := s.State()
	if !st.TextingReady() {
		return nil
	}
	var tn *store.TextNumber
	for i := range st.Texting.Numbers {
		if st.Texting.Numbers[i].Number == in.House {
			tn = &st.Texting.Numbers[i]
		}
	}
	if tn == nil || len(tn.Forward) == 0 {
		return nil
	}
	var targets []string
	for _, id := range tn.Forward {
		if p := ext(st, id); p != nil && p.Cell != in.Other {
			targets = append(targets, id)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	now := s.now()
	s.mu.Lock()
	if s.fwd == nil {
		s.fwd = map[string][]time.Time{}
	}
	recent := recentSince(s.fwd[in.Other], now)
	s.fwdAll = recentSince(s.fwdAll, now)
	for k, l := range s.fwd { // senders with nothing recent are forgotten
		if k != in.Other {
			if l = recentSince(l, now); len(l) == 0 {
				delete(s.fwd, k)
			} else {
				s.fwd[k] = l
			}
		}
	}
	if len(recent)+len(targets) > maxForwardsPerHour || len(s.fwdAll)+len(targets) > maxForwardsTotal {
		if len(recent) == 0 {
			delete(s.fwd, in.Other)
		} else {
			s.fwd[in.Other] = recent
		}
		s.mu.Unlock()
		err := refuse("Too many texts forwarded this hour (from %s), so this one wasn't forwarded.", Pretty(in.Other))
		s.audit(ctx, "Refused a text", "forwarding from "+Pretty(in.Other)+": "+err.Error())
		return []error{err}
	}
	for range targets {
		recent = append(recent, now)
		s.fwdAll = append(s.fwdAll, now)
	}
	s.fwd[in.Other] = recent
	s.mu.Unlock()

	name := Pretty(in.Other)
	if p := PersonByCell(st, in.Other); p != nil {
		name = p.Name
	}
	prefix := "Text from " + name + ": "
	room := maxTextLen - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(stopLine)
	text := prefix + clip(in.Text, room)
	var errs []error
	for _, id := range targets {
		if err := s.ToPerson(ctx, id, in.House, text, "forward"); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func recentSince(l []time.Time, now time.Time) []time.Time {
	out := l[:0:0]
	for _, t := range l {
		if now.Sub(t) < time.Hour {
			out = append(out, t)
		}
	}
	return out
}
