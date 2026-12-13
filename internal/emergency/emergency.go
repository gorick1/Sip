// Package emergency notices 911 calls (and 933, the 911 address check) in
// Asterisk's events. It pauses spam screening so 911 can call back, and
// tells the house who dialed. It only listens, so it can't hold up the call.
package emergency

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/health"
	"github.com/gorick1/Sip/internal/store"
)

const (
	window  = 2 * time.Hour    // how long outside calls skip screening
	forget  = 10 * time.Minute // how long a call is remembered, to alert once
	retries = 5                // more tries if saving the window fails
)

// Watcher opens the window and raises the alert.
type Watcher struct {
	Store      *store.Store
	Raise      func(context.Context, health.Alert)
	Loc        *time.Location // for the times in the alert; nil = local
	Now        func() time.Time
	Log        *slog.Logger
	RetryEvery time.Duration // between tries to save the window; 0 = 25 s

	mu   sync.Mutex
	seen map[string]time.Time // calls already handled
}

// OnAMI handles an AMI event. Newchannel comes as soon as a phone dials, even
// if the call then goes nowhere. DialBegin, when a phone line starts calling,
// catches what SipDeck's current rules don't explain. The rest happens in the
// background, so the event reader never waits for the store or the disk.
func (w *Watcher) OnAMI(m ami.Message) {
	dialed, sent := "", ""
	switch m["Event"] {
	case "Newchannel":
		if m["Context"] == "sipdeck-internal" {
			dialed = m["Exten"]
		}
	case "DialBegin":
		if n, _, line := strings.Cut(m["DialString"], "@"); line && emergency(n) {
			sent = n
		}
	}
	ext := extension(m["Channel"])
	if ext == "" || dialed == "" && sent == "" {
		return
	}
	now := time.Now()
	if w.Now != nil {
		now = w.Now()
	}
	call := m["Linkedid"]
	if call == "" {
		call = m["Channel"]
	}
	go w.handle(ext, dialed, sent, call, now)
}

func emergency(num string) bool { return num == "911" || num == "933" }

// handle deals with a phone that dialed a number, or whose call a phone line
// was asked to send.
func (w *Watcher) handle(ext, dialed, sent, call string, now time.Time) {
	// An extension that was renumbered or deleted still works until changes
	// are applied, so a phone SipDeck doesn't know counts too.
	name, who, num, why := ext, "Extension "+ext, sent, ""
	w.Store.Read(func(st *store.State) {
		id := ""
		for _, e := range st.Extensions {
			if e.Number == ext {
				id, name, who = e.ID, e.Name, e.Name+" ("+ext+")"
			}
		}
		if dialed != "" {
			num, why = lookup(st, dialed, id)
		}
	})
	if !emergency(num) || !w.first(num+" "+call, now) {
		return
	}

	until, err := w.open(now)
	if err != nil {
		if w.Log != nil {
			w.Log.Error("pausing spam screening after a 911 call", "err", err)
		}
		go w.retry(now) // not after Raise, which may hang
	}

	loc := w.Loc
	if loc == nil {
		loc = time.Local
	}
	clock := func(t time.Time) string { return t.In(loc).Format("3:04 PM") }
	a := health.Alert{Time: now, Check: fmt.Sprintf("emergency-%d-%s", now.Unix(), ext), Level: health.Bad, Title: "911 was dialed from " + name}
	what := "911"
	if num == "933" {
		a.Level, a.Title, what = health.Warn, "911 test from "+name, "933, the 911 address check,"
	}
	a.Detail = fmt.Sprintf("%s dialed %s at %s. %s", who, what, clock(now), why)
	if err == nil {
		a.Detail += "Until " + clock(until) + ", outside calls skip spam screening so 911 can call back."
	} else {
		a.Detail += "SipDeck couldn’t pause spam screening, so it may stop 911 calling back."
	}
	w.Raise(context.Background(), a)
}

// lookup returns the number a dialed one stands for (9911 is 911 when a rule
// drops the 9), and a sentence for the alert if the call can't go out.
func lookup(st *store.State, dialed, extID string) (num, why string) {
	res := st.WhatHappens(dialed, extID)
	num = dialed
	if !emergency(num) {
		for i := range st.OutboundRoutes {
			if r := &st.OutboundRoutes[i]; r.ID == res.RouteID {
				num = r.Rewrite(dialed)
			}
		}
	}
	switch res.Kind {
	case "outside":
	case "blocked":
		why = "This phone isn't allowed to call outside, so the call didn't go out. "
	default:
		why = "SipDeck has no working rule for " + num + " calls, so the call didn't go out. "
	}
	if why != "" && st.Dirty {
		// Asterisk still runs the settings applied last, which may differ.
		why = "It may not have gone out, so check on them. "
	}
	return num, why
}

// open saves the window for a call made at now. It never shortens one.
func (w *Watcher) open(now time.Time) (time.Time, error) {
	until := now.Add(window).UTC()
	err := w.Store.Update(false, func(st *store.State) error {
		if st.EmergencyUntil != nil && st.EmergencyUntil.After(until) {
			until = *st.EmergencyUntil
		}
		st.EmergencyUntil = &until
		return nil
	})
	return until, err
}

// retry keeps trying to save the window for about 2 minutes.
func (w *Watcher) retry(now time.Time) {
	every := w.RetryEvery
	if every <= 0 {
		every = 25 * time.Second
	}
	var err error
	for range retries {
		time.Sleep(every)
		if _, err = w.open(now); err == nil {
			if w.Log != nil {
				w.Log.Info("spam screening paused after a 911 call")
			}
			return
		}
	}
	if w.Log != nil {
		w.Log.Error("gave up pausing spam screening after a 911 call", "err", err)
	}
}

// first reports whether a call is new, and remembers it.
func (w *Watcher) first(call string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, t := range w.seen {
		if now.Sub(t) >= forget {
			delete(w.seen, k)
		}
	}
	if _, ok := w.seen[call]; ok {
		return false
	}
	if w.seen == nil {
		w.seen = map[string]time.Time{}
	}
	w.seen[call] = now
	return true
}

// extension returns 201 for PJSIP/201-0000000a, and "" for anything that
// isn't a house phone (phone lines are PJSIP/trunk-...).
func extension(channel string) string {
	ch, ok := strings.CutPrefix(channel, "PJSIP/")
	i := strings.LastIndexByte(ch, '-')
	if !ok || i < 0 || strings.Trim(ch[:i], "0123456789") != "" {
		return ""
	}
	return ch[:i]
}
