// Package audit keeps the activity log: who changed what, from where, and
// every sign-in. Entries are appended to monthly JSON-lines files (0600) and
// kept for a year. Request bodies are never logged (they hold secrets).
package audit

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Entry struct {
	Time   time.Time `json:"time"`
	User   string    `json:"user,omitempty"`
	IP     string    `json:"ip,omitempty"`
	Action string    `json:"action"`           // human text, e.g. "Changed extension"
	Target string    `json:"target,omitempty"` // e.g. "101 · Kitchen"
	Kind   string    `json:"kind"`             // change | signin | security
	OK     bool      `json:"ok"`
	Detail string    `json:"detail,omitempty"` // e.g. the error for a refused change
}

type Log struct {
	Dir        string
	KeepMonths int // default 12
	Now        func() time.Time

	mu      sync.Mutex
	entries []Entry
	loaded  bool
	month   string
}

var reFile = regexp.MustCompile(`^audit-[0-9]{4}-[0-9]{2}\.jsonl$`)

func (l *Log) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = s[:max]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

func (l *Log) ensureLocked() {
	if l.loaded {
		return
	}
	l.loaded = true
	os.MkdirAll(l.Dir, 0o700)
	l.pruneLocked()
	names, _ := os.ReadDir(l.Dir)
	var files []string
	for _, n := range names {
		if reFile.MatchString(n.Name()) {
			files = append(files, n.Name())
		}
	}
	sort.Strings(files)
	for _, f := range files {
		fh, err := os.Open(filepath.Join(l.Dir, f))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var e Entry
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				l.entries = append(l.entries, e)
			}
		}
		fh.Close()
	}
}

func (l *Log) pruneLocked() {
	keep := l.KeepMonths
	if keep <= 0 {
		keep = 12
	}
	cut := l.now().AddDate(0, -keep, 0).Format("2006-01")
	names, _ := os.ReadDir(l.Dir)
	for _, n := range names {
		if reFile.MatchString(n.Name()) && n.Name()[6:13] < cut {
			os.Remove(filepath.Join(l.Dir, n.Name()))
		}
	}
	i := 0
	for i < len(l.entries) && l.entries[i].Time.Format("2006-01") < cut {
		i++
	}
	l.entries = l.entries[i:]
}

// Add records e (Time is set if empty).
func (l *Log) Add(e Entry) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	if e.Time.IsZero() {
		e.Time = l.now()
	}
	e.User, e.IP = clean(e.User, 64), clean(e.IP, 64)
	e.Action, e.Target, e.Detail = clean(e.Action, 120), clean(e.Target, 120), clean(e.Detail, 300)
	if e.Kind == "" {
		e.Kind = "change"
	}
	m := e.Time.Format("2006-01")
	if m != l.month {
		l.month = m
		l.pruneLocked()
	}
	b, _ := json.Marshal(e)
	f, err := os.OpenFile(filepath.Join(l.Dir, "audit-"+m+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		f.Write(append(b, '\n'))
		f.Close()
	}
	l.entries = append(l.entries, e)
}

type Query struct {
	Text   string
	User   string
	Kind   string
	Failed bool // only refused / failed
	Since  time.Time
	Until  time.Time
	Limit  int
	Offset int
}

// Find returns matching entries, newest first, and the total match count.
func (l *Log) Find(q Query) ([]Entry, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	out := []Entry{}
	total := 0
	for i := len(l.entries) - 1; i >= 0; i-- {
		e := l.entries[i]
		if (!q.Since.IsZero() && e.Time.Before(q.Since)) || (!q.Until.IsZero() && !e.Time.Before(q.Until)) {
			continue
		}
		if (q.User != "" && e.User != q.User) || (q.Kind != "" && e.Kind != q.Kind) || (q.Failed && e.OK) {
			continue
		}
		if text != "" && !strings.Contains(strings.ToLower(e.Action+" "+e.Target+" "+e.User+" "+e.IP+" "+e.Detail), text) {
			continue
		}
		total++
		if total > q.Offset && len(out) < q.Limit {
			out = append(out, e)
		}
	}
	return out, total
}

// Users lists everyone who appears in the log, for the filter.
func (l *Log) Users() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLocked()
	seen := map[string]bool{}
	var out []string
	for _, e := range l.entries {
		if e.User != "" && !seen[e.User] {
			seen[e.User] = true
			out = append(out, e.User)
		}
	}
	sort.Strings(out)
	return out
}
