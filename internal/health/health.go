// Package health watches everything SipDeck depends on (Asterisk, trunks,
// phones, disk, backups, certificates, voice and mail servers) and raises
// an alert when something stays broken, and again when it recovers.
package health

import (
	"bufio"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"
)

// Level is how a check is doing.
type Level string

const (
	OK   Level = "ok"
	Info Level = "info" // worth showing, never a problem (e.g. changes waiting)
	Warn Level = "warn"
	Bad  Level = "bad"
	Off  Level = "off" // not set up; nothing to check
)

func (l Level) rank() int {
	switch l {
	case Bad:
		return 3
	case Warn:
		return 2
	}
	return 0
}

// Check is one thing being watched.
type Check struct {
	ID     string    `json:"id"`
	Group  string    `json:"group"`
	Title  string    `json:"title"`
	Level  Level     `json:"level"`
	Detail string    `json:"detail"`
	Fix    string    `json:"fix,omitempty"` // UI route that fixes it
	Since  time.Time `json:"since"`         // when it reached this level
	// Alert says whether this check may raise an alert; Grace is how long
	// a problem must last first (so a blip doesn't wake anyone).
	Alert bool `json:"-"`
	// Personal says a person may be told when this goes wrong, whatever the
	// house-wide alert settings are (an offline line or phone).
	Personal bool          `json:"-"`
	Grace    time.Duration `json:"-"`
}

// Alert is a problem that started or ended.
type Alert struct {
	Time      time.Time `json:"time"`
	Check     string    `json:"check"`
	Title     string    `json:"title"`
	Level     Level     `json:"level"` // the level that raised it (for recoveries too)
	Detail    string    `json:"detail"`
	Recovered bool      `json:"recovered,omitempty"`
	Sent      []string  `json:"sent,omitempty"`   // where it went
	Errors    []string  `json:"errors,omitempty"` // destinations that failed
	Test      bool      `json:"test,omitempty"`
}

// Probe looks at one area and reports its checks.
type Probe func(ctx context.Context) []Check

// Notifier delivers an alert; it reports where it went and what failed.
// It returns nothing sent when alerts are off.
type Notifier func(ctx context.Context, a Alert) (sent, errs []string)

// Policy says whether an alert should be raised for a level right now.
type Policy func(c Check) bool

// Monitor runs the probes and raises alerts.
type Monitor struct {
	Probes []Probe
	Notify Notifier
	Policy Policy // nil = alert on Bad only
	// OnPersonal is called once when a Personal check has been down past its
	// grace time. It is separate from the house-wide alerts and their policy.
	OnPersonal func(Alert)
	File       string        // alert history (JSON lines, 0600); "" = memory only
	Interval   time.Duration // default 30 s
	Log        *slog.Logger
	Now        func() time.Time

	mu      sync.Mutex
	state   map[string]*state
	checks  []Check
	ran     time.Time
	history []Alert
	loaded  bool
}

type state struct {
	level    Level
	since    time.Time
	alerted  Level // level last alerted for; "" = none open
	personal Level // level last passed to OnPersonal
	title    string
}

const keepHistory = 200

func (m *Monitor) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Run checks every Interval until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	iv := m.Interval
	if iv <= 0 {
		iv = 30 * time.Second
	}
	// Give Asterisk and phones a moment after start-up before judging.
	select {
	case <-ctx.Done():
		return
	case <-time.After(5 * time.Second):
	}
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		m.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick runs every probe once and raises any alerts due.
func (m *Monitor) Tick(ctx context.Context) {
	var all []Check
	for _, p := range m.Probes {
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		all = append(all, p(pctx)...)
		cancel()
	}
	now := m.now()
	m.mu.Lock()
	m.load()
	if m.state == nil {
		m.state = map[string]*state{}
	}
	var due, personal []Alert
	seen := map[string]bool{}
	for i := range all {
		c := &all[i]
		seen[c.ID] = true
		s := m.state[c.ID]
		if s == nil {
			s = &state{level: c.Level, since: now}
			m.state[c.ID] = s
		} else if s.level != c.Level {
			s.level, s.since = c.Level, now
		}
		s.title = c.Title
		c.Since = s.since
		if c.Personal && c.Level.rank() > 0 && s.personal != c.Level && now.Sub(s.since) >= c.Grace {
			s.personal = c.Level
			personal = append(personal, Alert{Time: now, Check: c.ID, Title: c.Title, Level: c.Level, Detail: c.Detail})
		} else if c.Level.rank() == 0 {
			s.personal = ""
		}
		switch {
		case c.Level.rank() > 0 && c.Alert && s.alerted != c.Level && now.Sub(s.since) >= c.Grace && m.allowed(*c):
			// A problem that's lasted long enough (or got worse/better
			// between warning and problem).
			s.alerted = c.Level
			due = append(due, Alert{Time: now, Check: c.ID, Title: c.Title, Level: c.Level, Detail: c.Detail})
		case c.Level.rank() == 0 && s.alerted != "":
			due = append(due, Alert{Time: now, Check: c.ID, Title: c.Title, Level: s.alerted, Detail: c.Detail, Recovered: true})
			s.alerted = ""
		}
	}
	for id := range m.state {
		if !seen[id] {
			delete(m.state, id) // removed (a deleted trunk, say): nothing to recover
		}
	}
	sortChecks(all)
	m.checks, m.ran = all, now
	m.mu.Unlock()
	if m.OnPersonal != nil {
		for _, a := range personal {
			m.OnPersonal(a)
		}
	}
	for _, a := range due {
		m.send(ctx, a)
	}
}

func (m *Monitor) allowed(c Check) bool {
	if m.Policy != nil {
		return m.Policy(c)
	}
	return c.Level == Bad
}

func (m *Monitor) send(ctx context.Context, a Alert) {
	if m.Notify != nil {
		nctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		a.Sent, a.Errors = m.Notify(nctx, a)
		cancel()
	}
	if m.Log != nil {
		if a.Recovered {
			m.Log.Info("health: recovered", "check", a.Check, "title", a.Title, "sent", a.Sent, "errors", a.Errors)
		} else {
			m.Log.Warn("health: problem", "check", a.Check, "title", a.Title, "detail", a.Detail, "sent", a.Sent, "errors", a.Errors)
		}
	}
	m.record(a)
}

// Raise sends and records a one-off alert (911 was dialed, say): the policy
// for checks doesn't apply, and no "OK again" follows.
func (m *Monitor) Raise(ctx context.Context, a Alert) { m.send(ctx, a) }

// Test sends a test alert through every destination.
func (m *Monitor) Test(ctx context.Context) Alert {
	a := Alert{Time: m.now(), Check: "test", Title: "Test alert from SipDeck", Level: Warn,
		Detail: "If you can read this, SipDeck alerts reach you.", Test: true}
	if m.Notify != nil {
		a.Sent, a.Errors = m.Notify(ctx, a)
	}
	m.record(a)
	return a
}

func (m *Monitor) record(a Alert) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	m.history = append(m.history, a)
	if len(m.history) > keepHistory {
		m.history = m.history[len(m.history)-keepHistory:]
	}
	if m.File == "" {
		return
	}
	b, _ := json.Marshal(a)
	f, err := os.OpenFile(m.File, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	f.Write(append(b, '\n'))
	st, _ := f.Stat()
	f.Close()
	// Keep the file small: rewrite it with the recent entries.
	if st != nil && st.Size() > 256<<10 {
		m.rewrite()
	}
}

func (m *Monitor) rewrite() {
	tmp := m.File + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for _, a := range m.history {
		b, _ := json.Marshal(a)
		w.Write(append(b, '\n'))
	}
	w.Flush()
	f.Close()
	os.Rename(tmp, m.File)
}

func (m *Monitor) load() {
	if m.loaded {
		return
	}
	m.loaded = true
	if m.File == "" {
		return
	}
	f, err := os.Open(m.File)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var a Alert
		if json.Unmarshal(sc.Bytes(), &a) == nil {
			m.history = append(m.history, a)
		}
	}
	if len(m.history) > keepHistory {
		m.history = m.history[len(m.history)-keepHistory:]
	}
	// Problems alerted before a restart are still open: remember them so
	// their recovery is announced.
	open := map[string]Alert{}
	for _, a := range m.history {
		if a.Test {
			continue
		}
		if a.Recovered {
			delete(open, a.Check)
		} else {
			open[a.Check] = a
		}
	}
	if m.state == nil {
		m.state = map[string]*state{}
	}
	for id, a := range open {
		m.state[id] = &state{level: a.Level, since: a.Time, alerted: a.Level, title: a.Title}
	}
}

// Snapshot is the latest result.
type Snapshot struct {
	Checks   []Check   `json:"checks"`
	Problems int       `json:"problems"`
	Warnings int       `json:"warnings"`
	Ran      time.Time `json:"ran"`
}

// Snapshot returns the last checks. If none have run yet, it runs them.
func (m *Monitor) Snapshot(ctx context.Context) Snapshot {
	m.mu.Lock()
	ran := !m.ran.IsZero()
	m.mu.Unlock()
	if !ran {
		m.Tick(ctx)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Snapshot{Checks: append([]Check(nil), m.checks...), Ran: m.ran}
	for _, c := range s.Checks {
		switch c.Level {
		case Bad:
			s.Problems++
		case Warn:
			s.Warnings++
		}
	}
	return s
}

// History returns recent alerts, newest first.
func (m *Monitor) History(n int) []Alert {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	out := make([]Alert, 0, n)
	for i := len(m.history) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, m.history[i])
	}
	return out
}

var groupOrder = map[string]int{"Phone system": 0, "Connections": 1, "Phones": 2, "Storage & backups": 3, "Services": 4}

func sortChecks(cs []Check) {
	sort.SliceStable(cs, func(i, j int) bool {
		gi, gj := groupOrder[cs[i].Group], groupOrder[cs[j].Group]
		if gi != gj {
			return gi < gj
		}
		return false
	})
}
