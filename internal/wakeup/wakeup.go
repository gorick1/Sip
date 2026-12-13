// Package wakeup runs the wake-up call service: the phone IVR (FastAGI),
// the scheduler that places the calls, and optional Home Assistant events.
package wakeup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/agi"
	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/store"
)

type Service struct {
	Store     *store.Store
	PBX       *pbx.PBX
	SoundsDir string
	TZ        *time.Location
	Log       *slog.Logger

	mu       sync.Mutex
	inflight map[string]time.Time // call id -> give-up deadline
	answered map[string]bool
	http     *http.Client
}

func New(st *store.Store, p *pbx.PBX, soundsDir string, tz *time.Location, log *slog.Logger) *Service {
	return &Service{Store: st, PBX: p, SoundsDir: soundsDir, TZ: tz, Log: log,
		inflight: map[string]time.Time{}, answered: map[string]bool{},
		http: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}}
}

// Built-in fallbacks (Asterisk core sounds) when no recording is uploaded.
const (
	sndBeep      = "beep"
	sndInvalid   = "pbx-invalid"
	sndTryAgain  = "please-try-again"
	sndThanks    = "auth-thankyou"
	sndGoodbye   = "goodbye"
	sndCancelled = "cancelled"
	sndTimeIs    = "at-tone-time-exactly"
	sndYouHave   = "vm-youhave"
)

func (s *Service) file(mediaID, fallback string) string {
	if mediaID != "" && store.ValidID(mediaID) {
		return filepath.Join(s.SoundsDir, mediaID)
	}
	return fallback
}

// ---------------- scheduling helpers ----------------

// NextAt returns the next time hh:mm occurs after now, honouring repeat.
func NextAt(now time.Time, hh, mm int, repeat string, tz *time.Location) time.Time {
	now = now.In(tz)
	t := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, tz)
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	if repeat == "weekdays" {
		for t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
			t = t.AddDate(0, 0, 1)
		}
	}
	return t
}

// Schedule adds a wake-up call.
func (s *Service) Schedule(extID, charID string, hh, mm int, repeat, source string) (*store.WakeupCall, error) {
	if hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return nil, &store.ValidationError{Msg: "time must be HH:MM"}
	}
	c := store.WakeupCall{ID: store.NewID(), ExtensionID: extID, CharacterID: charID, Repeat: repeat,
		Time: time.Date(2000, 1, 1, hh, mm, 0, 0, time.UTC).Format("15:04"),
		At:   NextAt(time.Now(), hh, mm, repeat, s.TZ), Status: "scheduled", Source: source, CreatedAt: time.Now()}
	err := s.Store.Update(false, func(st *store.State) error {
		n := 0
		for _, w := range st.WakeupCalls {
			if w.ExtensionID == extID && w.Status == "scheduled" {
				n++
			}
		}
		if n >= 10 {
			return &store.ValidationError{Msg: "too many wake-up calls for this extension"}
		}
		st.WakeupCalls = append(st.WakeupCalls, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.notify("wakeup_scheduled", c)
	return &c, nil
}

// Run is the scheduler loop.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

func (s *Service) tick(ctx context.Context) {
	now := time.Now()
	var w store.Wakeup
	var due []store.WakeupCall
	exts := map[string]string{}
	s.Store.Read(func(st *store.State) {
		w = st.Wakeup
		for _, e := range st.Extensions {
			exts[e.ID] = e.Number
		}
		for _, c := range st.WakeupCalls {
			if c.Status == "scheduled" && !c.At.After(now) {
				due = append(due, c)
			}
		}
	})

	// Calls that rang out without being answered.
	s.mu.Lock()
	var expired []string
	for id, deadline := range s.inflight {
		if now.After(deadline) {
			if !s.answered[id] {
				expired = append(expired, id)
			}
			delete(s.inflight, id)
			delete(s.answered, id)
		}
	}
	s.mu.Unlock()
	for _, id := range expired {
		s.unanswered(id, w)
	}

	if !w.Enabled || !s.PBX.AMI.Connected() {
		return
	}
	for _, c := range due {
		num := exts[c.ExtensionID]
		if num == "" {
			continue
		}
		// Skip calls that are hours late (e.g. PBX was down): roll forward instead.
		if now.Sub(c.At) > 2*time.Hour {
			s.finish(c.ID, "missed", "PBX was offline at the scheduled time")
			continue
		}
		err := s.Store.Update(false, func(st *store.State) error {
			for i := range st.WakeupCalls {
				if st.WakeupCalls[i].ID == c.ID {
					st.WakeupCalls[i].Status = "calling"
					st.WakeupCalls[i].Attempts++
				}
			}
			return nil
		})
		if err != nil {
			s.Log.Error("wakeup update", "err", err)
			continue
		}
		s.mu.Lock()
		s.inflight[c.ID] = now.Add(time.Duration(w.RingSeconds+20) * time.Second)
		s.mu.Unlock()
		if err := s.PBX.OriginateAGI(ctx, num, "deliver,"+c.ID, w.CallerIDName, w.RingSeconds, onSpeaker(c, w)); err != nil {
			s.Log.Warn("wakeup originate failed", "ext", num, "err", err)
		}
	}
}

func (s *Service) unanswered(id string, w store.Wakeup) {
	var call store.WakeupCall
	retry := false
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			c := &st.WakeupCalls[i]
			if c.ID != id || c.Status != "calling" {
				continue
			}
			if c.Attempts < w.MaxAttempts {
				c.Status = "scheduled"
				c.At = time.Now().Add(time.Duration(w.RetryMinutes) * time.Minute)
				c.LastResult = "no answer, retrying"
				retry = true
			}
			call = *c
		}
		return nil
	})
	if !retry && call.ID != "" {
		s.finish(id, "missed", "no answer after "+strconv.Itoa(call.Attempts)+" attempts")
	}
}

// finish marks a call done/missed, or rolls a repeating call forward.
func (s *Service) finish(id, status, result string) {
	var call store.WakeupCall
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			c := &st.WakeupCalls[i]
			if c.ID != id {
				continue
			}
			c.LastResult = result
			c.Attempts = 0
			c.Snoozes = 0
			if c.Repeat != "once" {
				hh, mm, _ := parseHHMM(c.Time[:2] + c.Time[3:])
				c.At = NextAt(time.Now(), hh, mm, c.Repeat, s.TZ)
				c.Status = "scheduled"
			} else {
				c.Status = status
			}
			call = *c
		}
		// Keep history bounded.
		var keep []store.WakeupCall
		old := time.Now().Add(-14 * 24 * time.Hour)
		for _, c := range st.WakeupCalls {
			if (c.Status == "done" || c.Status == "missed" || c.Status == "cancelled") && c.At.Before(old) {
				continue
			}
			keep = append(keep, c)
		}
		st.WakeupCalls = keep
		return nil
	})
	if call.ID != "" {
		s.notify("wakeup_"+status, call)
	}
}

// notify posts an event to the Home Assistant webhook, if configured.
func (s *Service) notify(event string, c store.WakeupCall) {
	var url, ext, char string
	s.Store.Read(func(st *store.State) {
		url = st.Settings.HAWebhookURL
		for _, e := range st.Extensions {
			if e.ID == c.ExtensionID {
				ext = e.Number
			}
		}
		for _, ch := range st.Wakeup.Characters {
			if ch.ID == c.CharacterID {
				char = ch.Name
			}
		}
	})
	if url == "" {
		return
	}
	body, _ := json.Marshal(map[string]any{"event": event, "extension": ext, "character": char,
		"time": c.At.In(s.TZ).Format(time.RFC3339), "repeat": c.Repeat})
	go func() {
		resp, err := s.http.Post(url, "application/json", bytes.NewReader(body))
		if err != nil {
			s.Log.Warn("home assistant webhook failed", "err", err)
			return
		}
		resp.Body.Close()
	}()
}

// ---------------- AGI ----------------

// Handle dispatches AGI requests.
func (s *Service) Handle(ctx context.Context, a *agi.Session) error {
	switch a.Path {
	case "wakeup":
		if len(a.Args) < 1 || !store.ValidExtNum(a.Args[0]) {
			return errors.New("wakeup: bad extension argument")
		}
		return s.phoneMenu(ctx, a, a.Args[0])
	case "deliver":
		if len(a.Args) < 1 || !store.ValidID(a.Args[0]) {
			return errors.New("deliver: bad call id")
		}
		return s.deliver(ctx, a, a.Args[0])
	}
	return errors.New("unknown AGI path")
}

func (s *Service) phoneMenu(ctx context.Context, a *agi.Session, extNum string) error {
	var w store.Wakeup
	var extID string
	s.Store.Read(func(st *store.State) {
		w = st.Wakeup
		for _, e := range st.Extensions {
			if e.Number == extNum {
				extID = e.ID
			}
		}
	})
	if extID == "" || !w.Enabled {
		a.Stream(sndInvalid, "")
		return nil
	}
	if err := a.Answer(); err != nil {
		return err
	}
	start, steps := w.WakeFlow()
	return s.walk(ctx, a, w, extID, start, steps)
}

// draft is what a caller has chosen so far on the way through the steps.
type draft struct {
	hh, mm   int
	haveTime bool
	repeat   string
	char     string
	music    string
	delivery string
	saved    string // call id once Confirm has saved it
}

// walk plays the wake-up call path step by step.
func (s *Service) walk(ctx context.Context, a *agi.Session, w store.Wakeup, extID, start string, steps []store.WakeStep) error {
	byID := map[string]store.WakeStep{}
	for _, st := range steps {
		byID[st.ID] = st
	}
	chars := map[string]store.Character{}
	for _, c := range w.Characters {
		chars[c.ID] = c.Lines()
	}
	d := draft{repeat: "once"}
	bye := func() { a.Stream(s.file(w.Prompts.Goodbye, sndGoodbye), "") }
	cur := start
	for hops := 0; cur != "" && hops < 100 && ctx.Err() == nil; hops++ {
		st, ok := byID[cur]
		if !ok {
			break
		}
		next := st.Next
		switch st.Kind {
		case store.StepPlay:
			if st.Prompt != "" {
				if _, err := a.Stream(s.file(st.Prompt, ""), ""); err != nil {
					return err
				}
			}
		case store.StepMenu, store.StepSound, store.StepDelivery:
			o, err := s.askKey(a, w, st)
			if err != nil {
				return err
			}
			if o == nil {
				bye()
				return nil
			}
			if o.Next != "" {
				next = o.Next
			}
			if o.Character != "" || o.Music != "" {
				d.char, d.music = o.Character, o.Music
				if c, ok := chars[o.Character]; ok && c.Intro != "" {
					if _, err := a.Stream(s.file(c.Intro, ""), ""); err != nil {
						return err
					}
				}
			}
			if o.Delivery != "" {
				d.delivery = o.Delivery
			}
			s.updateSaved(&d)
		case store.StepTime:
			ask := st.Prompt
			if ask == "" {
				ask = chars[d.char].AskTime
			}
			if ask == "" {
				ask = w.Prompts.EnterTime
			}
			ok := false
			for try := 0; try < 3 && !ok; try++ {
				got, err := a.GetData(s.file(ask, sndBeep), 8*time.Second, 4)
				if err != nil {
					return err
				}
				if d.hh, d.mm, ok = parseHHMM(got); !ok {
					if _, err := a.Stream(s.file(w.Prompts.Invalid, sndTryAgain), ""); err != nil {
						return err
					}
				}
			}
			if !ok {
				bye()
				return nil
			}
			d.haveTime = true
		case store.StepAMPM:
			if d.haveTime && d.hh >= 1 && d.hh <= 12 {
				got, err := a.GetData(s.file(st.Prompt, s.file(w.Prompts.AMPM, sndBeep)), 6*time.Second, 1)
				if err != nil {
					return err
				}
				switch {
				case got == "1" && d.hh == 12:
					d.hh = 0
				case got == "2" && d.hh != 12:
					d.hh += 12
				}
			}
		case store.StepRepeat:
			got, err := a.GetData(s.file(st.Prompt, s.file(w.Prompts.Repeat, sndBeep)), 6*time.Second, 1)
			if err != nil {
				return err
			}
			d.repeat = map[string]string{"2": "daily", "3": "weekdays"}[got]
			if d.repeat == "" {
				d.repeat = "once"
			}
		case store.StepConfirm:
			if !d.haveTime {
				break // nothing to save yet: no time was entered on the way here
			}
			call, err := s.Schedule(extID, d.char, d.hh, d.mm, d.repeat, "phone")
			if err != nil {
				a.Stream(s.file(w.Prompts.Invalid, sndInvalid), "")
				return nil
			}
			d.saved = call.ID
			s.updateSaved(&d)
			conf := st.Prompt
			if conf == "" {
				conf = chars[d.char].Confirm
			}
			if conf == "" {
				conf = w.Prompts.Confirmed
			}
			if _, err := a.Stream(s.file(conf, sndThanks), ""); err != nil {
				return err
			}
			if err := a.SayTime(call.At, s.TZ.String()); err != nil {
				return err
			}
		case store.StepReview:
			if err := s.review(a, w, extID, st.Prompt); err != nil {
				return err
			}
		case store.StepCancel:
			s.cancelAll(extID)
			p := st.Prompt
			if p == "" {
				p = w.Prompts.Cancelled
			}
			if _, err := a.Stream(s.file(p, sndCancelled), ""); err != nil {
				return err
			}
		case store.StepGoodbye:
			p := st.Prompt
			if p == "" {
				p = chars[d.char].Goodbye
			}
			if p == "" {
				p = w.Prompts.Goodbye
			}
			a.Stream(s.file(p, sndGoodbye), "")
			return nil
		}
		cur = next
	}
	return nil
}

// askKey plays a step's recording and waits for one of its keys; a wrong
// key or none plays "invalid" and asks again, three tries in all.
func (s *Service) askKey(a *agi.Session, w store.Wakeup, st store.WakeStep) (*store.StepOption, error) {
	for try := 0; try < 3; try++ {
		got, err := a.GetData(s.file(st.Prompt, sndBeep), 6*time.Second, 1)
		if err != nil {
			return nil, err
		}
		for i := range st.Options {
			if st.Options[i].Digit == got {
				return &st.Options[i], nil
			}
		}
		if _, err := a.Stream(s.file(w.Prompts.Invalid, sndInvalid), ""); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// updateSaved puts choices made after Confirm onto the call it saved.
func (s *Service) updateSaved(d *draft) {
	if d.saved == "" {
		return
	}
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			if c := &st.WakeupCalls[i]; c.ID == d.saved {
				c.CharacterID, c.Music, c.Delivery = d.char, d.music, d.delivery
			}
		}
		return nil
	})
}

func parseHHMM(d string) (int, int, bool) {
	if len(d) == 3 {
		d = "0" + d
	}
	if len(d) != 4 {
		return 0, 0, false
	}
	hh, err1 := strconv.Atoi(d[:2])
	mm, err2 := strconv.Atoi(d[2:])
	if err1 != nil || err2 != nil || hh > 23 || mm > 59 {
		return 0, 0, false
	}
	return hh, mm, true
}

func (s *Service) review(a *agi.Session, w store.Wakeup, extID, noneSet string) error {
	if noneSet == "" {
		noneSet = w.Prompts.NoneSet
	}
	var calls []store.WakeupCall
	s.Store.Read(func(st *store.State) {
		for _, c := range st.WakeupCalls {
			if c.ExtensionID == extID && c.Status == "scheduled" {
				calls = append(calls, c)
			}
		}
	})
	if len(calls) == 0 {
		_, err := a.Stream(s.file(noneSet, sndCancelled), "")
		return err
	}
	if _, err := a.Stream(sndYouHave, ""); err != nil {
		return err
	}
	if err := a.SayNumber(len(calls)); err != nil {
		return err
	}
	for _, c := range calls {
		if err := a.SayTime(c.At, s.TZ.String()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) cancelAll(extID string) {
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			if st.WakeupCalls[i].ExtensionID == extID && st.WakeupCalls[i].Status == "scheduled" {
				st.WakeupCalls[i].Status = "cancelled"
				st.WakeupCalls[i].LastResult = "cancelled by phone"
			}
		}
		return nil
	})
}

// deliver runs when the wake-up call is answered.
func (s *Service) deliver(ctx context.Context, a *agi.Session, id string) error {
	var call store.WakeupCall
	var w store.Wakeup
	var ch store.Character
	s.Store.Read(func(st *store.State) {
		w = st.Wakeup
		for _, c := range st.WakeupCalls {
			if c.ID == id {
				call = c
			}
		}
		for _, c := range w.Characters {
			if c.ID == call.CharacterID {
				ch = c.Lines()
			}
		}
	})
	if call.ID == "" || call.Status != "calling" {
		return errors.New("deliver: call not in progress")
	}
	s.mu.Lock()
	s.answered[id] = true
	s.mu.Unlock()
	if err := a.Answer(); err != nil {
		return err
	}
	// Hanging up: on an intercom call it means you got up to press the
	// button; on a ringing call it counts as a snooze.
	hungUp := func(err error) error {
		if onSpeaker(call, w) {
			s.finish(id, "done", "hung up")
			return err
		}
		return s.snoozeOnHangup(id, w, err)
	}
	// Music chosen on the call ("music instead") replaces the character.
	musicClass, minutes := ch.Music, ch.MusicFor()
	if call.Music != "" {
		ch, musicClass, minutes = store.Character{}, call.Music, 5
	}
	music := musicClass != "" && s.musicExists(musicClass)
	for loop := 0; loop < 3 && ctx.Err() == nil; loop++ {
		d := ""
		var err error
		if ch.Wake != "" {
			d, err = a.Stream(s.file(ch.Wake, ""), "12")
		} else if call.Music != "" && music {
			// music only: no recording first
		} else if d, err = a.Stream(sndTimeIs, "12"); err == nil && d == "" {
			err = a.SayTime(time.Now(), s.TZ.String())
		}
		if err != nil {
			return hungUp(err)
		}
		if music && d == "" {
			// The music is the end of the call: a key answers it, and if it
			// runs out with no key pressed, that's a snooze.
			if d, err = s.playMusic(ctx, a, musicClass, minutes); err != nil {
				return hungUp(err)
			}
			if d == "" {
				s.snooze(id, w)
				a.Stream(s.file(ch.Snooze, sndThanks), "")
				return nil
			}
		}
		if d == "" {
			if d, err = a.GetData(s.file(w.Prompts.WakeMenu, sndBeep), 8*time.Second, 1); err != nil {
				return hungUp(err)
			}
		}
		switch d {
		case "1":
			s.finish(id, "done", "answered")
			g := ch.Goodbye
			if g == "" {
				g = w.Prompts.Goodbye
			}
			a.Stream(s.file(g, sndGoodbye), "")
			return nil
		case "2":
			s.snooze(id, w)
			a.Stream(s.file(ch.Snooze, sndThanks), "")
			return nil
		}
		if music {
			break // a wrong key during the music: one more go at the menu below
		}
	}
	if music && ctx.Err() == nil {
		if d, err := a.GetData(s.file(w.Prompts.WakeMenu, sndBeep), 8*time.Second, 1); err == nil && d == "1" {
			s.finish(id, "done", "answered")
			a.Stream(s.file(w.Prompts.Goodbye, sndGoodbye), "")
			return nil
		}
	}
	s.snooze(id, w)
	return nil
}

// onSpeaker says whether a call comes on by itself: what the caller chose,
// else the wake-up setting.
func onSpeaker(c store.WakeupCall, w store.Wakeup) bool {
	if c.Delivery != "" {
		return c.Delivery == "speaker"
	}
	return w.Intercom
}

// musicExists says whether a hold-music class is still there.
func (s *Service) musicExists(id string) bool {
	ok := false
	s.Store.Read(func(st *store.State) {
		for _, c := range st.MOHClasses {
			if c.ID == id {
				ok = true
			}
		}
	})
	return ok
}

// playMusic plays a character's hold music until 1 or 2 is pressed or its
// time runs out, and returns the key ("" when it ran out).
func (s *Service) playMusic(ctx context.Context, a *agi.Session, class string, minutes int) (string, error) {
	if err := a.Music("sipdeck-" + class); err != nil {
		return "", err
	}
	defer a.Music("")
	end := time.Now().Add(time.Duration(minutes) * time.Minute)
	for ctx.Err() == nil && time.Now().Before(end) {
		wait := min(30*time.Second, time.Until(end))
		d, err := a.WaitDigit(wait)
		if err != nil {
			return "", err
		}
		if d == "1" || d == "2" {
			return d, nil
		}
	}
	return "", nil
}

// snoozeOnHangup: hanging up during the wake message counts as a snooze,
// so a half-asleep caller still gets called again.
func (s *Service) snoozeOnHangup(id string, w store.Wakeup, err error) error {
	s.snooze(id, w)
	return err
}

const maxSnoozes = 6

func (s *Service) snooze(id string, w store.Wakeup) {
	tooMany := false
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.WakeupCalls {
			c := &st.WakeupCalls[i]
			if c.ID == id && c.Status == "calling" {
				if c.Snoozes >= maxSnoozes {
					tooMany = true
					return nil
				}
				c.Snoozes++
				c.Status = "scheduled"
				c.Attempts = 0
				c.At = time.Now().Add(time.Duration(w.SnoozeMinutes) * time.Minute)
				c.LastResult = "snoozed"
			}
		}
		return nil
	})
	if tooMany {
		s.finish(id, "done", "snooze limit reached")
	}
}
