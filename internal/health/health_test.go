package health

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)} }
func lvl(l Level, alert bool, g time.Duration) Probe {
	return func(context.Context) []Check {
		return []Check{{ID: "x", Group: "Connections", Title: "Line", Level: l, Alert: alert, Grace: g}}
	}
}

func TestAlertAfterGraceAndRecovery(t *testing.T) {
	ck := newClock()
	level := OK
	var got []Alert
	m := &Monitor{Now: ck.now, File: filepath.Join(t.TempDir(), "alerts.jsonl"),
		Probes: []Probe{func(ctx context.Context) []Check { return lvl(level, true, 2*time.Minute)(ctx) }},
		Notify: func(_ context.Context, a Alert) ([]string, []string) {
			got = append(got, a)
			return []string{"test"}, nil
		}}
	ctx := context.Background()
	m.Tick(ctx)
	level = Bad
	m.Tick(ctx)
	ck.add(time.Minute)
	m.Tick(ctx)
	if len(got) != 0 {
		t.Fatalf("alerted inside grace: %+v", got)
	}
	ck.add(90 * time.Second)
	m.Tick(ctx)
	m.Tick(ctx)
	if len(got) != 1 || got[0].Recovered || got[0].Level != Bad {
		t.Fatalf("want one problem alert, got %+v", got)
	}
	// A blip back to OK and straight back to bad: recovery, then a new
	// alert only after the grace again.
	level = OK
	m.Tick(ctx)
	if len(got) != 2 || !got[1].Recovered {
		t.Fatalf("want recovery, got %+v", got)
	}
	level = Bad
	m.Tick(ctx)
	if len(got) != 2 {
		t.Fatalf("re-alerted without grace")
	}
	snap := m.Snapshot(ctx)
	if snap.Problems != 1 || snap.Checks[0].Since != ck.t {
		t.Fatalf("snapshot %+v", snap)
	}
	if h := m.History(10); len(h) != 2 || !h[0].Recovered || h[0].Sent[0] != "test" {
		t.Fatalf("history %+v", h)
	}
	fi, err := os.Stat(m.File)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("history file %v %v", fi, err)
	}
}

func TestWarnNeedsPolicyAndNonAlertingChecks(t *testing.T) {
	ck := newClock()
	var got []Alert
	notify := func(_ context.Context, a Alert) ([]string, []string) { got = append(got, a); return nil, nil }
	ctx := context.Background()
	m := &Monitor{Now: ck.now, Probes: []Probe{lvl(Warn, true, 0)}, Notify: notify}
	m.Tick(ctx)
	if len(got) != 0 {
		t.Fatal("warning alerted under the default policy")
	}
	m2 := &Monitor{Now: ck.now, Probes: []Probe{lvl(Warn, true, 0)}, Notify: notify, Policy: func(c Check) bool { return true }}
	m2.Tick(ctx)
	if len(got) != 1 {
		t.Fatal("warning didn't alert with warnings on")
	}
	m3 := &Monitor{Now: ck.now, Probes: []Probe{lvl(Bad, false, 0)}, Notify: notify}
	m3.Tick(ctx)
	if len(got) != 1 {
		t.Fatal("a check with Alert=false alerted")
	}
}

func TestWorseningAlertsAgain(t *testing.T) {
	ck := newClock()
	level := Warn
	var got []Alert
	m := &Monitor{Now: ck.now, Policy: func(Check) bool { return true },
		Probes: []Probe{func(ctx context.Context) []Check { return lvl(level, true, 0)(ctx) }},
		Notify: func(_ context.Context, a Alert) ([]string, []string) { got = append(got, a); return nil, nil }}
	m.Tick(context.Background())
	level = Bad
	m.Tick(context.Background())
	if len(got) != 2 || got[1].Level != Bad {
		t.Fatalf("%+v", got)
	}
}

func TestOpenProblemSurvivesRestart(t *testing.T) {
	ck := newClock()
	file := filepath.Join(t.TempDir(), "alerts.jsonl")
	var got []Alert
	notify := func(_ context.Context, a Alert) ([]string, []string) { got = append(got, a); return nil, nil }
	m := &Monitor{Now: ck.now, File: file, Probes: []Probe{lvl(Bad, true, 0)}, Notify: notify}
	m.Tick(context.Background())
	// Restarted while still broken: no second alert.
	m2 := &Monitor{Now: ck.now, File: file, Probes: []Probe{lvl(Bad, true, 0)}, Notify: notify}
	m2.Tick(context.Background())
	if len(got) != 1 {
		t.Fatalf("re-alerted after restart: %+v", got)
	}
	// Fixed while stopped: the recovery is announced after the restart.
	m3 := &Monitor{Now: ck.now, File: file, Probes: []Probe{lvl(OK, true, 0)}, Notify: notify}
	m3.Tick(context.Background())
	if len(got) != 2 || !got[1].Recovered {
		t.Fatalf("no recovery after restart: %+v", got)
	}
}

func TestRemovedCheckIsForgotten(t *testing.T) {
	ck := newClock()
	var got []Alert
	present := true
	m := &Monitor{Now: ck.now, Notify: func(_ context.Context, a Alert) ([]string, []string) { got = append(got, a); return nil, nil },
		Probes: []Probe{func(ctx context.Context) []Check {
			if !present {
				return nil
			}
			return lvl(Bad, true, 0)(ctx)
		}}}
	m.Tick(context.Background())
	present = false
	m.Tick(context.Background())
	if len(got) != 1 || len(m.Snapshot(context.Background()).Checks) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestTestAlert(t *testing.T) {
	m := &Monitor{Notify: func(_ context.Context, a Alert) ([]string, []string) {
		return []string{"Home Assistant"}, []string{"e-mail: refused"}
	}}
	a := m.Test(context.Background())
	if !a.Test || a.Sent[0] != "Home Assistant" || a.Errors[0] != "e-mail: refused" || len(m.History(5)) != 1 {
		t.Fatalf("%+v", a)
	}
}

// A one-off alert (911 was dialed) is sent whatever the policy says, and is
// never "OK again", even after a restart.
func TestRaise(t *testing.T) {
	ck := newClock()
	file := filepath.Join(t.TempDir(), "alerts.jsonl")
	var got []Alert
	notify := func(_ context.Context, a Alert) ([]string, []string) {
		got = append(got, a)
		return []string{"test"}, nil
	}
	ctx := context.Background()
	m := &Monitor{Now: ck.now, File: file, Probes: []Probe{lvl(OK, true, 0)}, Notify: notify, Policy: func(Check) bool { return false }}
	m.Raise(ctx, Alert{Time: ck.t, Check: "emergency-1", Title: "911 test from Office", Level: Warn, Detail: "d"})
	if len(got) != 1 || got[0].Check != "emergency-1" || got[0].Title != "911 test from Office" {
		t.Fatalf("sent %+v", got)
	}
	if h := m.History(5); len(h) != 1 || h[0].Check != "emergency-1" || len(h[0].Sent) != 1 {
		t.Fatalf("history %+v", h)
	}
	m.Tick(ctx)
	m2 := &Monitor{Now: ck.now, File: file, Probes: []Probe{lvl(OK, true, 0)}, Notify: notify}
	m2.Tick(ctx)
	m2.Tick(ctx)
	if len(got) != 1 {
		t.Fatalf("sent again: %+v", got[1:])
	}
	if h := m2.History(5); len(h) != 1 {
		t.Fatalf("history after restart %+v", h)
	}
}

type fakeStore struct{ s store.State }

func (f *fakeStore) Read(fn func(*store.State)) { fn(&f.s) }

func testStore(t *testing.T, fn func(s *store.State)) *fakeStore {
	f := &fakeStore{}
	if fn != nil {
		fn(&f.s)
	}
	return f
}

func TestTrunkProbe(t *testing.T) {
	st := testStore(t, func(s *store.State) {
		s.Trunks = []store.Trunk{
			{ID: "a", Name: "Main line", Host: "sip.example.com", Enabled: true, Register: true},
			{ID: "b", Name: "AI", Host: "ai.example.com", Enabled: true},
			{ID: "c", Name: "Old", Enabled: false, Register: true},
			{ID: "d", Name: "Backup line", Host: "sip2.example.com", Enabled: true, Register: true},
		}
	})
	p := TrunkProbe(st, func() bool { return true }, func(context.Context) (map[string]string, error) {
		return map[string]string{"trunk-a": "Registered", "trunk-d": "Rejected"}, nil
	})
	cs := p(context.Background())
	want := map[string]Level{"trunk-a": OK, "trunk-b": OK, "trunk-c": Off, "trunk-d": Bad}
	for _, c := range cs {
		if want[c.ID] != c.Level {
			t.Errorf("%s: %s (%s)", c.ID, c.Level, c.Detail)
		}
	}
	if cs[3].Title != "Backup line isn't signed in" || !cs[3].Alert {
		t.Errorf("%+v", cs[3])
	}
	// Asterisk down: unknown, never an alert.
	cs = TrunkProbe(st, func() bool { return false }, nil)(context.Background())
	if cs[0].Level != Warn || cs[0].Alert {
		t.Errorf("%+v", cs[0])
	}
	if cs := TrunkProbe(testStore(t, nil), func() bool { return true }, nil)(context.Background()); cs[0].Level != Off {
		t.Errorf("no trunks: %+v", cs)
	}
}

func TestPhoneProbeAlertsOnlyAfterSeenOnline(t *testing.T) {
	st := testStore(t, func(s *store.State) {
		s.Extensions = []store.Extension{{ID: "e1", Number: "100", Name: "Kitchen"}}
		s.Phones = []store.Phone{{ID: "p1", Name: "Kitchen T48", ExtensionID: "e1"}, {ID: "p2", Name: "Spare"}}
	})
	online := false
	p := PhoneProbe(st, func() bool { return true }, func(context.Context) (map[string]bool, error) {
		return map[string]bool{"100": online}, nil
	}, nil)
	cs := p(context.Background())
	if cs[0].Level != Warn || cs[0].Alert || cs[1].Level != Off {
		t.Fatalf("never online: %+v", cs)
	}
	online = true
	if cs = p(context.Background()); cs[0].Level != OK {
		t.Fatalf("%+v", cs[0])
	}
	online = false
	cs = p(context.Background())
	if cs[0].Level != Warn || !cs[0].Alert || cs[0].Title != "Kitchen T48 is offline" || cs[0].Grace != 5*time.Minute {
		t.Fatalf("went offline: %+v", cs[0])
	}
	off := PhoneProbe(st, func() bool { return true }, func(context.Context) (map[string]bool, error) { return map[string]bool{"100": true}, nil },
		func() bool { return false })
	off(context.Background())
	if cs := PhoneProbe(st, func() bool { return true }, func(context.Context) (map[string]bool, error) { return nil, nil }, func() bool { return false })(context.Background()); cs[0].Alert {
		t.Fatal("phone alert with phone alerts off")
	}
}

func TestBackupProbe(t *testing.T) {
	now := time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC)
	on := testStore(t, func(s *store.State) { s.Backup.Enabled = true })
	cases := []struct {
		st   *fakeStore
		r    *BackupResult
		want Level
	}{
		{testStore(t, nil), nil, Off},
		{on, nil, Info},
		{on, &BackupResult{Time: now.Add(-3 * time.Hour), OK: true}, OK},
		{on, &BackupResult{Time: now.Add(-3 * time.Hour), Error: "disk full"}, Bad},
		{on, &BackupResult{Time: now.Add(-72 * time.Hour), OK: true}, Warn},
	}
	for i, c := range cases {
		r := c.r
		got := BackupProbe(c.st, func() *BackupResult { return r }, func() time.Time { return now })(context.Background())[0]
		if got.Level != c.want {
			t.Errorf("%d: %s %q", i, got.Level, got.Detail)
		}
	}
}

func TestDiskProbe(t *testing.T) {
	cs := DiskProbe(map[string]string{"data": t.TempDir(), "same": t.TempDir(), "missing": "/nonexistent/x"})(context.Background())
	if len(cs) != 1 || cs[0].Detail == "" {
		t.Fatalf("one check per filesystem, none for missing paths: %+v", cs)
	}
}

func TestServiceProbe(t *testing.T) {
	p := ServiceProbe([]Service{
		{ID: "piper", Title: "Voice server", Addr: func() string { return "10.0.0.5:10200" }, Why: "Prompts can't be made."},
		{ID: "whisper", Title: "Transcription", Addr: func() string { return "" }},
		{ID: "ha", Title: "Home Assistant", Addr: func() string { return "10.0.0.6:8123" }},
	}, func(_ context.Context, addr string) error {
		if addr == "10.0.0.5:10200" {
			return os.ErrDeadlineExceeded
		}
		return nil
	})
	cs := p(context.Background())
	if cs[0].Level != Warn || cs[0].Title != "Voice server is unreachable" || cs[1].Level != Off || cs[2].Level != OK {
		t.Fatalf("%+v", cs)
	}
}

func TestMailProbe(t *testing.T) {
	st := testStore(t, func(s *store.State) { s.Mail.Enabled = true })
	t0 := time.Now().Add(-time.Hour)
	t1 := time.Now()
	if c := MailProbe(st, func() MailStatus { return MailStatus{LastSent: &t0, LastError: "refused", LastErrorAt: &t1} })(context.Background()); c[0].Level != Warn {
		t.Fatalf("%+v", c)
	}
	if c := MailProbe(st, func() MailStatus { return MailStatus{LastSent: &t1, LastError: "refused", LastErrorAt: &t0} })(context.Background()); c[0].Level != OK {
		t.Fatalf("recovered: %+v", c)
	}
	if c := MailProbe(testStore(t, nil), func() MailStatus { return MailStatus{} })(context.Background()); c != nil {
		t.Fatal("mail off should report nothing")
	}
}

func TestMusicProbe(t *testing.T) {
	st, _ := store.Open(filepath.Join(t.TempDir(), "s.json"))
	n, up := 2, 0
	probe := MusicProbe(st, func() (int, int) { return n, up })
	if c := probe(context.Background()); len(c) != 1 || c[0].Level != Off {
		t.Fatalf("off: %+v", c)
	}
	st.Update(false, func(s *store.State) error { s.Music.Enabled, s.Music.URL = true, "http://127.0.0.1:8095"; return nil })
	if c := probe(context.Background()); c[0].Level != Warn || !c[0].Alert {
		t.Fatalf("none connected: %+v", c)
	}
	up = 2
	if c := probe(context.Background()); c[0].Level != OK || c[0].Detail != "2 players connected." {
		t.Fatalf("all connected: %+v", c)
	}
}

func TestPersonalAlertIgnoresHouseSettings(t *testing.T) {
	ck := newClock()
	level := OK
	var house, personal []Alert
	m := &Monitor{Now: ck.now,
		Probes: []Probe{func(context.Context) []Check {
			// Alert false: the house-wide alerts are off for this check.
			return []Check{{ID: "phone-x", Title: "Hall is offline", Level: level, Personal: true, Grace: 5 * time.Minute}}
		}},
		Notify:     func(_ context.Context, a Alert) ([]string, []string) { house = append(house, a); return nil, nil },
		OnPersonal: func(a Alert) { personal = append(personal, a) }}
	ctx := context.Background()
	m.Tick(ctx)
	level = Warn
	m.Tick(ctx)
	ck.add(4 * time.Minute)
	m.Tick(ctx)
	if len(personal) != 0 {
		t.Fatalf("told inside grace: %+v", personal)
	}
	ck.add(2 * time.Minute)
	m.Tick(ctx)
	m.Tick(ctx)
	if len(personal) != 1 || personal[0].Check != "phone-x" || len(house) != 0 {
		t.Fatalf("personal=%+v house=%+v", personal, house)
	}
	level = OK
	m.Tick(ctx)
	level = Warn
	m.Tick(ctx)
	ck.add(6 * time.Minute)
	m.Tick(ctx)
	if len(personal) != 2 || len(house) != 0 {
		t.Fatalf("after recovery: personal=%d house=%d", len(personal), len(house))
	}
}
