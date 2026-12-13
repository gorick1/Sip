package alerts

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/voicemail"
)

var reLegSuffix = regexp.MustCompile(`-[0-9]+$`)

// callKey is one call's id: the history numbers later records of the same
// call (each ring-group leg, a transfer) "<id>-2", "<id>-3".
func callKey(r calls.Record) string { return reLegSuffix.ReplaceAllString(r.ID, "") }

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func pretty(n string) string {
	if len(n) == 12 && strings.HasPrefix(n, "+1") {
		return "(" + n[2:5] + ") " + n[5:8] + "-" + n[8:]
	}
	return n
}

// whoIs is a caller's name, or their number when SipDeck has no name.
func whoIs(st *store.State, name, number string) string {
	if name != "" && name != "<unknown>" && name != number {
		return name
	}
	if d := digits(number); len(d) >= 7 && st != nil {
		for _, c := range st.Contacts {
			for _, n := range c.Numbers {
				if cd := digits(n.Number); len(cd) >= 7 && (strings.HasSuffix(cd, d) || strings.HasSuffix(d, cd)) {
					return c.Name
				}
			}
		}
	}
	if number == "" {
		return "an unknown caller"
	}
	return pretty(number)
}

// MissedCall is the event for an outside call nobody answered: not for
// answered, transferred, internal, outgoing or voicemail-answered calls.
func MissedCall(r calls.Record, st *store.State) (Event, bool) {
	if r.Direction != "in" || r.Disposition != "missed" || r.Answered || r.Transferred ||
		strings.EqualFold(r.App, "VoiceMail") {
		return Event{}, false
	}
	who := whoIs(st, r.FromName, r.From)
	body := ""
	if r.From != "" && !strings.Contains(who, r.From) && who != pretty(r.From) {
		body = pretty(r.From)
	}
	return Event{Kind: KindMissed, Title: "Missed call from " + who, Body: body, Key: "missed-" + callKey(r)}, true
}

// AIMissed is the event for a call an AI assistant couldn't answer.
func AIMissed(r calls.Record, st *store.State) (Event, bool) {
	if !r.AIMissed {
		return Event{}, false
	}
	name := "The AI assistant"
	if st != nil {
		for _, a := range st.Assistants {
			if a.Number != "" && a.Number == r.To {
				name = a.Name
			}
		}
		if name == "The AI assistant" && len(st.Assistants) == 1 {
			name = st.Assistants[0].Name
		}
	}
	return Event{Kind: KindAIMissed, Title: name + " couldn't answer a call", Body: "It went to its backup step.", Key: "ai-" + callKey(r)}, true
}

// Calls turns call history records into alerts. A ring group writes one
// record per phone it rang, so a missed call waits a few seconds to see
// whether another phone answered, and fires once per call.
type Calls struct {
	State func() *store.State
	Raise func(context.Context, Event)
	Delay time.Duration // 0 = 6 s

	mu       sync.Mutex
	answered map[string]time.Time
	pending  map[string]time.Time // calls with a missed alert waiting or sent
	ai       map[string]time.Time
}

// OnRecord is for calls.History.Subscribe.
func (c *Calls) OnRecord(r calls.Record) {
	st := c.State()
	key := callKey(r)
	now := time.Now()
	c.mu.Lock()
	if c.answered == nil {
		c.answered, c.pending, c.ai = map[string]time.Time{}, map[string]time.Time{}, map[string]time.Time{}
	}
	for _, m := range []map[string]time.Time{c.answered, c.pending, c.ai} {
		for k, t := range m {
			if now.Sub(t) > time.Hour {
				delete(m, k)
			}
		}
	}
	// What a person did decides this, not what Asterisk did: a menu, the
	// screener or an AI answering is Answered but "missed", and the phones
	// may still ring and go unanswered after it.
	if r.Direction == "in" && (r.Disposition == "answered" || r.Disposition == "voicemail" || r.Transferred) {
		c.answered[key] = now
	}
	var out []Event
	if e, ok := AIMissed(r, st); ok && c.ai[key].IsZero() {
		c.ai[key] = now
		out = append(out, e)
	}
	if e, ok := MissedCall(r, st); ok && c.pending[key].IsZero() && c.answered[key].IsZero() {
		c.pending[key] = now
		d := c.Delay
		if d == 0 {
			d = 6 * time.Second
		}
		time.AfterFunc(d, func() {
			c.mu.Lock()
			done := !c.answered[key].IsZero()
			c.mu.Unlock()
			if !done {
				c.Raise(context.Background(), e)
			}
		})
	}
	c.mu.Unlock()
	for _, e := range out {
		c.Raise(context.Background(), e)
	}
}

// Once remembers which things were already announced, across restarts.
type Once struct {
	File string
	mu   sync.Mutex
	seen map[string]time.Time
	ok   bool
	Err  error // the last failed write
}

const keepOnce = 30 * 24 * time.Hour

// Fresh is true the first time it sees key, and records it.
func (o *Once) Fresh(key string, now time.Time) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.load(now)
	if _, ok := o.seen[key]; ok {
		return false
	}
	o.seen[key] = now
	o.save(now)
	return true
}

// First reports whether the file has never been written (the first run).
func (o *Once) First() bool {
	_, err := os.Stat(o.File)
	return err != nil
}

func (o *Once) load(now time.Time) {
	if o.ok {
		return
	}
	o.ok = true
	o.seen = map[string]time.Time{}
	if b, err := os.ReadFile(o.File); err == nil {
		json.Unmarshal(b, &o.seen)
	}
}

func (o *Once) save(now time.Time) {
	for k, t := range o.seen {
		if now.Sub(t) > keepOnce {
			delete(o.seen, k)
		}
	}
	b, _ := json.Marshal(o.seen)
	o.Err = store.WriteFileAtomic(o.File, b, 0o600)
}

// Voicemail watches the spool and raises one event per new message. It runs
// whether or not voicemail e-mail is on.
type Voicemail struct {
	State      func() *store.State
	Spool      string
	Raise      func(context.Context, Event)
	Transcript func(msgID string) string
	Transcribe func() bool // whether transcripts are being made
	Once       *Once
	Now        func() time.Time
	Wait       time.Duration // how long a message waits for its transcript; 0 = 2 minutes
	Warn       func(string)  // told once if the once-only file can't be written

	mu    sync.Mutex
	first map[string]time.Time // key -> when this watcher first saw it
	// started is set after the first scan, so a file that can't be written
	// never puts the watcher back into first-run mode.
	started bool
	warned  bool
}

func (v *Voicemail) now() time.Time {
	if v.Now != nil {
		return v.Now()
	}
	return time.Now()
}

func msgKey(m voicemail.Message) string {
	if m.MsgID != "" {
		return "vm-" + m.MsgID
	}
	return "vm-" + m.Mailbox + "@" + m.Time.UTC().Format(time.RFC3339)
}

// Scan raises what is due. On the very first run the messages already in
// the spool are marked as announced, so turning this on never sends a backlog.
func (v *Voicemail) Scan(ctx context.Context) {
	now := v.now()
	st := v.State()
	v.mu.Lock()
	firstRun := !v.started && v.Once.First()
	v.mu.Unlock()
	wait := v.Wait
	if wait == 0 {
		wait = 2 * time.Minute
	}
	v.mu.Lock()
	if v.first == nil {
		v.first = map[string]time.Time{}
	}
	for k, t := range v.first {
		if now.Sub(t) > wait+time.Hour {
			delete(v.first, k)
		}
	}
	v.mu.Unlock()
	for _, b := range st.Boxes() {
		var ev Event
		ev.Kind = KindVoicemail
		if b.Shared {
			for _, m := range st.Mailboxes {
				if m.Number == b.Number {
					ev.Mailbox = m.ID
				}
			}
		} else {
			for _, e := range st.Extensions {
				if e.Number == b.Number {
					ev.Ext = e.ID
				}
			}
		}
		for _, m := range voicemail.List(v.Spool, b.Number) {
			key := msgKey(m)
			if firstRun {
				v.Once.Fresh(key, now)
				continue
			}
			if m.Time.IsZero() || now.Sub(m.Time) > time.Hour {
				v.Once.Fresh(key, now) // too old to be news, or no time to judge by
				continue
			}
			text := ""
			if m.MsgID != "" && v.Transcript != nil {
				text = v.Transcript(m.MsgID)
			}
			v.mu.Lock()
			seenAt, ok := v.first[key]
			if !ok {
				seenAt = now
				v.first[key] = now
			}
			v.mu.Unlock()
			if text == "" && v.Transcribe != nil && v.Transcribe() && m.MsgID != "" && m.Duration <= 600 && now.Sub(seenAt) < wait {
				continue // give the transcript a moment
			}
			if !v.Once.Fresh(key, now) {
				continue
			}
			e := ev
			e.Key = key
			caller := m.CallerID
			if caller == "" {
				caller = "an unknown caller"
			}
			e.Title = "New voicemail from " + caller
			if text != "" {
				e.Body = text
			} else {
				e.Body = "No transcript yet."
			}
			v.mu.Lock()
			delete(v.first, key)
			v.mu.Unlock()
			v.Raise(ctx, e)
		}
	}
	if firstRun && v.Once.First() {
		v.Once.Fresh("start", now) // write the file even with an empty spool
	}
	v.mu.Lock()
	v.started = true
	warn := v.Once.Err != nil && !v.warned && v.Warn != nil
	if warn {
		v.warned = true
	}
	v.mu.Unlock()
	if warn {
		v.Warn("SipDeck can't save which voicemail it has told people about: " + v.Once.Err.Error())
	}
}

// Run scans every 15 seconds until ctx ends.
func (v *Voicemail) Run(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	v.Scan(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			v.Scan(ctx)
		}
	}
}
