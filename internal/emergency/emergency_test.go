package emergency

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/health"
	"github.com/gorick1/Sip/internal/store"
)

// The house is 5 hours behind UTC, so 20:04 UTC is 3:04 PM.
var start = time.Date(2026, 3, 1, 20, 4, 0, 0, time.UTC)

type house struct {
	t      *testing.T
	dir    string
	w      *Watcher
	now    time.Time
	raised chan health.Alert

	waiting bool // changes were already waiting to be applied
}

// run gives fn a house with extension 201, Office, which may call outside, and
// rules for 911, 933 and the same after a 9. Inside it, synctest.Wait waits
// for everything OnAMI started.
func run(t *testing.T, fn func(h *house)) {
	t.Helper()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		err = st.Update(false, func(s *store.State) error {
			s.Extensions = []store.Extension{{ID: store.NewID(), Number: "201", Name: "Office", Secret: "s3cretS3cretS3cretS3cret", Codecs: []string{"ulaw"}, MaxContacts: 1, Outbound: true}}
			line := store.Trunk{ID: store.NewID(), Name: "Telnyx", Kind: "telnyx", Host: "sip.example.com", Port: 5060, Transport: "udp", Codecs: []string{"ulaw"}, Enabled: true}
			s.Trunks = []store.Trunk{line}
			s.OutboundRoutes = []store.OutboundRoute{{ID: store.NewID(), Name: "Emergency", Patterns: []string{"911", "933"}, Trunks: []string{line.ID}},
				{ID: store.NewID(), Name: "Dial 9", Patterns: []string{"9911", "9933", "9NXXNXXXXXX"}, Strip: 1, Trunks: []string{line.ID}}}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		h := &house{t: t, dir: dir, now: start, raised: make(chan health.Alert, 20)}
		h.w = &Watcher{Store: st, Loc: time.FixedZone("house", -5*3600), Now: func() time.Time { return h.now },
			Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
			Raise: func(_ context.Context, a health.Alert) { h.raised <- a }}
		fn(h)
	})
}

// alerts returns what was raised since the last call.
func (h *house) alerts() []health.Alert {
	synctest.Wait()
	var out []health.Alert
	for len(h.raised) > 0 {
		out = append(out, <-h.raised)
	}
	return out
}

func (h *house) one() health.Alert {
	h.t.Helper()
	got := h.alerts()
	if len(got) != 1 {
		h.t.Fatalf("want one alert, got %+v", got)
	}
	return got[0]
}

func (h *house) change(fn func(*store.State)) {
	h.t.Helper()
	if err := h.w.Store.Update(false, func(s *store.State) error { fn(s); return nil }); err != nil {
		h.t.Fatal(err)
	}
}

func (h *house) until(want time.Time) {
	h.t.Helper()
	synctest.Wait()
	st := h.w.Store.Snapshot()
	if st.EmergencyUntil == nil || !st.EmergencyUntil.Equal(want) {
		h.t.Fatalf("window until %v, want %v", st.EmergencyUntil, want)
	}
	if st.Dirty && !h.waiting {
		h.t.Fatal("marked as changes waiting to be applied")
	}
}

func newchannel(exten, link string) ami.Message {
	return ami.Message{"Event": "Newchannel", "Channel": "PJSIP/201-0000000a", "Context": "sipdeck-internal", "Exten": exten, "Linkedid": link}
}

func dialBegin(dial, link string) ami.Message {
	return ami.Message{"Event": "DialBegin", "Channel": "PJSIP/201-0000000a", "Context": "sipdeck-trunk-x", "Exten": "s", "DialString": dial, "Linkedid": link}
}

func Test911(t *testing.T) {
	run(t, func(h *house) {
		h.w.OnAMI(newchannel("911", "1.1")) // no DialBegin follows: the line is down
		a := h.one()
		want := health.Alert{Time: start, Check: "emergency-1772395440-201", Level: health.Bad, Title: "911 was dialed from Office",
			Detail: "Office (201) dialed 911 at 3:04 PM. Until 5:04 PM, outside calls skip spam screening so 911 can call back."}
		if !a.Time.Equal(want.Time) || a.Check != want.Check || a.Level != want.Level || a.Title != want.Title || a.Detail != want.Detail || a.Test || a.Recovered {
			h.t.Fatalf("got %+v\nwant %+v", a, want)
		}
		h.until(start.Add(2 * time.Hour))
	})
}

func Test933(t *testing.T) {
	run(t, func(h *house) {
		h.w.OnAMI(newchannel("933", "1.1"))
		a := h.one()
		if a.Level != health.Warn || a.Title != "911 test from Office" || a.Test ||
			a.Detail != "Office (201) dialed 933, the 911 address check, at 3:04 PM. Until 5:04 PM, outside calls skip spam screening so 911 can call back." {
			h.t.Fatalf("%+v", a)
		}
		h.until(start.Add(2 * time.Hour))
	})
}

func TestOneAlertPerCall(t *testing.T) {
	run(t, func(h *house) {
		h.w.OnAMI(newchannel("911", "1.1"))
		h.w.OnAMI(dialBegin("911@trunk-x", "1.1"))
		h.w.OnAMI(dialBegin("911@trunk-y", "1.1")) // the next phone line
		h.one()
		h.now = h.now.Add(9 * time.Minute)
		h.w.OnAMI(dialBegin("911@trunk-z", "1.1"))
		if got := h.alerts(); len(got) != 0 {
			h.t.Fatalf("same call alerted again: %+v", got)
		}
		// Another call, minutes later, is another alert and a longer window.
		h.w.OnAMI(newchannel("911", "1.2"))
		h.one()
		h.until(start.Add(2*time.Hour + 9*time.Minute))
		// Calls are forgotten after 10 minutes.
		h.now = h.now.Add(10*time.Minute + time.Second)
		h.w.OnAMI(newchannel("911", "1.3"))
		h.one()
		if len(h.w.seen) != 1 {
			h.t.Fatalf("old calls kept: %v", h.w.seen)
		}
	})
}

const skips = " Until 5:04 PM, outside calls skip spam screening so 911 can call back."

// 9911 with a rule that drops the 9 is a 911 call, even if no phone line ever
// starts it (no DialBegin).
func TestPrefix(t *testing.T) {
	run(t, func(h *house) {
		h.w.OnAMI(newchannel("9911", "1.1"))
		if a := h.one(); a.Level != health.Bad || a.Title != "911 was dialed from Office" || a.Detail != "Office (201) dialed 911 at 3:04 PM."+skips {
			h.t.Fatalf("%+v", a)
		}
		h.until(start.Add(2 * time.Hour))
		h.w.OnAMI(dialBegin("911@trunk-x", "1.1"))
		h.w.OnAMI(dialBegin("911@trunk-y", "1.1"))
		if got := h.alerts(); len(got) != 0 {
			h.t.Fatalf("same call alerted again: %+v", got)
		}
		h.w.OnAMI(newchannel("9933", "1.2"))
		if a := h.one(); a.Title != "911 test from Office" {
			h.t.Fatalf("%+v", a)
		}
	})
}

// The rule isn't in SipDeck's settings any more but still works in Asterisk:
// the call to the phone line shows 911.
func TestPrefixSeenOnlyByDialBegin(t *testing.T) {
	run(t, func(h *house) {
		h.change(func(s *store.State) { s.OutboundRoutes = nil })
		h.w.OnAMI(newchannel("9911", "1.1"))
		if got := h.alerts(); len(got) != 0 {
			h.t.Fatalf("%+v", got)
		}
		h.w.OnAMI(dialBegin("911@trunk-x", "1.1"))
		h.w.OnAMI(dialBegin("911@trunk-y", "1.1"))
		// A line is calling 911, so nothing says the call didn't go out.
		if a := h.one(); a.Title != "911 was dialed from Office" || a.Detail != "Office (201) dialed 911 at 3:04 PM."+skips {
			h.t.Fatalf("%+v", a)
		}
	})
}

func TestDidNotGoOut(t *testing.T) {
	denied := func(s *store.State) { s.Extensions[0].Outbound = false }
	lineOff := func(s *store.State) { s.Trunks[0].Enabled = false }
	noRule := func(s *store.State) { s.OutboundRoutes = nil }
	const notAllowed = "This phone isn't allowed to call outside, so the call didn't go out."
	for _, c := range []struct {
		name, exten string
		change      func(*store.State)
		dialed, why string
	}{
		{"not allowed", "911", denied, "911", notAllowed},
		{"prefix, not allowed", "9911", denied, "911", notAllowed},
		{"line off", "911", lineOff, "911", "SipDeck has no working rule for 911 calls, so the call didn't go out."},
		{"prefix, line off", "9911", lineOff, "911", "SipDeck has no working rule for 911 calls, so the call didn't go out."},
		{"no rule", "911", noRule, "911", "SipDeck has no working rule for 911 calls, so the call didn't go out."},
		{"no rule for 933", "933", noRule, "933, the 911 address check,", "SipDeck has no working rule for 933 calls, so the call didn't go out."},
	} {
		t.Run(c.name, func(t *testing.T) {
			run(t, func(h *house) {
				h.change(c.change)
				h.w.OnAMI(newchannel(c.exten, "1.1"))
				if a, want := h.one(), "Office (201) dialed "+c.dialed+" at 3:04 PM. "+c.why+skips; a.Detail != want {
					h.t.Errorf("got  %s\nwant %s", a.Detail, want)
				}
				h.until(start.Add(2 * time.Hour))
			})
		})
	}
}

// Asterisk runs the settings last applied, so while changes are waiting
// SipDeck can't be sure that the call didn't go out.
func TestMayNotHaveGoneOut(t *testing.T) {
	const unsure = "It may not have gone out, so check on them."
	for _, c := range []struct {
		name, exten string
		change      func(*store.State)
		want        string
	}{
		{"not allowed", "911", func(s *store.State) { s.Extensions[0].Outbound = false }, " " + unsure},
		{"prefix, not allowed", "9911", func(s *store.State) { s.Extensions[0].Outbound = false }, " " + unsure},
		{"line off", "911", func(s *store.State) { s.Trunks[0].Enabled = false }, " " + unsure},
		{"no rule", "911", func(s *store.State) { s.OutboundRoutes = nil }, " " + unsure},
		{"can go out", "911", func(s *store.State) {}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			run(t, func(h *house) {
				h.change(func(s *store.State) { c.change(s); s.Dirty = true })
				h.waiting = true
				h.w.OnAMI(newchannel(c.exten, "1.1"))
				if a, want := h.one(), "Office (201) dialed 911 at 3:04 PM."+c.want+skips; a.Detail != want {
					h.t.Errorf("got  %s\nwant %s", a.Detail, want)
				}
				h.until(start.Add(2 * time.Hour))
			})
		})
	}
}

// A renumbered or deleted extension's phone works until changes are applied.
func TestPhoneNotInSettings(t *testing.T) {
	run(t, func(h *house) {
		h.change(func(s *store.State) { s.Extensions = nil })
		h.w.OnAMI(newchannel("911", "1.1"))
		if a := h.one(); a.Title != "911 was dialed from 201" || a.Detail != "Extension 201 dialed 911 at 3:04 PM."+skips {
			h.t.Fatalf("%+v", a)
		}
		h.until(start.Add(2 * time.Hour))
		h.w.OnAMI(newchannel("9933", "1.2"))
		if a := h.one(); a.Title != "911 test from 201" || !strings.HasPrefix(a.Detail, "Extension 201 dialed 933, the 911 address check, at 3:04 PM.") {
			h.t.Fatalf("%+v", a)
		}
	})
}

func TestIgnored(t *testing.T) {
	run(t, func(h *house) {
		with := func(m ami.Message, k, v string) ami.Message { m[k] = v; return m }
		for _, m := range []ami.Message{
			with(newchannel("911", "1.1"), "Context", "sipdeck-from-trunk"),
			newchannel("9110", "1.1"),
			newchannel("", "1.1"),
			with(newchannel("911", "1.1"), "Channel", "PJSIP/trunk-x-0000000b"),
			with(newchannel("911", "1.1"), "Channel", "PJSIP/-0000000b"),
			with(newchannel("9911", "1.1"), "Context", "sipdeck-from-trunk"),
			newchannel("95552223333", "1.1"),
			with(newchannel("911", "1.1"), "Channel", "Local/201@sipdeck-internal-0000000b;2"),
			with(newchannel("911", "1.1"), "Event", "Hangup"),
			with(dialBegin("911@trunk-x", "1.1"), "Channel", "PJSIP/trunk-x-0000000b"),
			with(dialBegin("911@trunk-x", "1.1"), "Channel", ""),
			dialBegin("9115551234@trunk-x", "1.1"),
			dialBegin("202", "1.1"),
		} {
			h.w.OnAMI(m)
			if got := h.alerts(); len(got) != 0 {
				h.t.Errorf("%v raised %+v", m, got)
			}
		}
		if u := h.w.Store.Snapshot().EmergencyUntil; u != nil {
			h.t.Fatalf("window opened until %v", u)
		}
		// None of them hides a real one on the same call.
		h.w.OnAMI(dialBegin("911@trunk-x", "1.1"))
		h.one()
	})
}

func Test933NeverShortens(t *testing.T) {
	run(t, func(h *house) {
		late := start.Add(3 * time.Hour)
		if err := h.w.Store.Update(false, func(s *store.State) error { s.EmergencyUntil = &late; return nil }); err != nil {
			h.t.Fatal(err)
		}
		h.w.OnAMI(newchannel("933", "1.1"))
		if a := h.one(); !strings.Contains(a.Detail, "Until 6:04 PM,") {
			h.t.Fatalf("%+v", a)
		}
		h.until(late)
	})
}

// The window is saved before the alert goes out, and OnAMI returns at once
// even if sending hangs.
func TestHungAlertStillOpensWindow(t *testing.T) {
	run(t, func(h *house) {
		release := make(chan struct{})
		saved := false
		h.w.Raise = func(context.Context, health.Alert) {
			saved = h.w.Store.Snapshot().EmergencyUntil != nil
			<-release
		}
		h.w.OnAMI(newchannel("911", "1.1"))
		h.until(start.Add(2 * time.Hour))
		if !saved {
			h.t.Error("alert sent before the window was saved")
		}
		// A second call isn't held up by the first one's alert.
		h.now = h.now.Add(time.Minute)
		h.w.OnAMI(newchannel("911", "1.2"))
		h.until(start.Add(2*time.Hour + time.Minute))
		close(release)
	})
}

// A full disk doesn't stop the alert, which then mustn't promise a window.
// Saving is tried again, even while the alert hangs.
func TestSavingFails(t *testing.T) {
	run(t, func(h *house) {
		if err := os.RemoveAll(h.dir); err != nil {
			h.t.Fatal(err)
		}
		h.w.RetryEvery = 10 * time.Second
		release := make(chan struct{})
		defer close(release)
		raise := h.w.Raise
		h.w.Raise = func(ctx context.Context, a health.Alert) { raise(ctx, a); <-release }
		h.w.OnAMI(newchannel("911", "1.1"))
		a := h.one()
		if a.Level != health.Bad || a.Title != "911 was dialed from Office" ||
			a.Detail != "Office (201) dialed 911 at 3:04 PM. SipDeck couldn’t pause spam screening, so it may stop 911 calling back." {
			h.t.Fatalf("%+v", a)
		}
		time.Sleep(25 * time.Second) // two more tries fail
		h.now = h.now.Add(25 * time.Second)
		if err := os.Mkdir(h.dir, 0o700); err != nil {
			h.t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		h.until(start.Add(2 * time.Hour)) // from the time of the call
		if got := h.alerts(); len(got) != 0 {
			h.t.Fatalf("alerted again: %+v", got)
		}
	})
}

func TestRetryNeverShortens(t *testing.T) {
	run(t, func(h *house) {
		os.RemoveAll(h.dir)
		h.w.OnAMI(newchannel("911", "1.1"))
		h.one()
		os.Mkdir(h.dir, 0o700)
		h.now = h.now.Add(time.Second)
		h.w.OnAMI(newchannel("911", "1.2"))
		h.one()
		time.Sleep(3 * time.Minute)
		h.until(start.Add(2*time.Hour + time.Second))
	})
}

func TestRetryGivesUp(t *testing.T) {
	run(t, func(h *house) {
		os.RemoveAll(h.dir)
		h.w.OnAMI(newchannel("911", "1.1"))
		h.one()
		time.Sleep(3 * time.Minute)
		os.Mkdir(h.dir, 0o700)
		time.Sleep(time.Hour)
		synctest.Wait()
		if u := h.w.Store.Snapshot().EmergencyUntil; u != nil {
			h.t.Fatalf("still trying an hour later: %v", u)
		}
	})
}
