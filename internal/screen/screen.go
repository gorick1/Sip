// Package screen names outside callers from the contacts and applies spam
// screening (block/allow lists, withheld numbers, a "press N" challenge).
// It runs as a FastAGI handler; the dialplan lets the call through if
// SipDeck doesn't answer.
package screen

import (
	"context"
	"crypto/rand"
	"log/slog"
	"math/big"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/agi"
	"github.com/gorick1/Sip/internal/store"
)

type Service struct {
	Store     *store.Store
	SoundsDir string
	Log       *slog.Logger
}

const maxLog = 200

// Normalize keeps digits and a leading +. Withheld numbers return "".
func Normalize(raw string) string {
	raw = strings.TrimSpace(raw)
	var b strings.Builder
	for i, r := range raw {
		if r >= '0' && r <= '9' || (r == '+' && i == 0) {
			b.WriteRune(r)
		}
	}
	n := b.String()
	if len(strings.TrimPrefix(n, "+")) < 2 {
		return ""
	}
	if len(n) > 21 {
		n = n[:21]
	}
	return n
}

// Typed checks a number someone typed: only digits, spaces and + - ( ) .
// are allowed (+ only first), plus a trailing * when star is true. It
// returns the number reduced to digits (keeping + and *), or ok=false for
// anything else, so stray text is refused rather than silently dropped.
func Typed(raw string, star bool) (string, bool) {
	raw = strings.TrimSpace(raw)
	hasStar := star && strings.HasSuffix(raw, "*")
	if hasStar {
		raw = strings.TrimSpace(strings.TrimSuffix(raw, "*"))
	}
	for i, r := range raw {
		switch {
		case r >= '0' && r <= '9', r == ' ', r == '-', r == '(', r == ')', r == '.':
		case r == '+' && i == 0:
		default:
			return "", false
		}
	}
	n := Normalize(raw)
	if n == "" || len(digits(n)) > 20 {
		return "", false
	}
	if hasStar {
		n += "*"
	}
	return n, true
}

func digits(n string) string { return strings.TrimPrefix(n, "+") }

// Same compares two numbers, treating +1 5551234567, 15551234567 and
// 5551234567 as the same when both have at least 10 digits.
func Same(a, b string) bool {
	a, b = digits(a), digits(b)
	if a == b {
		return a != ""
	}
	if len(a) >= 10 && len(b) >= 10 {
		return a[len(a)-10:] == b[len(b)-10:]
	}
	return false
}

// Matches reports whether a caller matches a list entry (exact or prefix*).
func Matches(entry, caller string) bool {
	if p, ok := strings.CutSuffix(entry, "*"); ok {
		p, c := digits(p), digits(caller)
		if strings.HasPrefix(c, p) {
			return true
		}
		// A US prefix like 900* should also match 1900... and +1900...
		return len(p) <= 3 && strings.HasPrefix(c, "1"+p) && len(c) == 11
	}
	return Same(entry, caller)
}

// ContactFor returns the contact that owns a number.
func ContactFor(st *store.State, num string) *store.Contact {
	if num == "" {
		return nil
	}
	for i := range st.Contacts {
		for _, n := range st.Contacts[i].Numbers {
			if Same(n.Number, num) {
				return &st.Contacts[i]
			}
		}
	}
	return nil
}

// Decision is what to do with a caller before any challenge.
type Decision struct {
	Verdict string // contact|allowed|blocked|anonymous|unknown|emergency
	Action  string // ok|block|challenge
	Name    string
	EntryID string
}

// Decide applies the rules. Order: block list, contacts, allow list,
// withheld numbers, unknown callers. For a while after a 911 call every
// caller gets through, because 911 may call back from any number.
func Decide(st *store.State, num string, now time.Time) Decision {
	sc := st.Screening
	d := Decision{Action: "ok"}
	emergency := st.EmergencyUntil != nil && now.Before(*st.EmergencyUntil)
	if c := ContactFor(st, num); c != nil {
		d.Name = c.Name
	}
	if num != "" && !emergency {
		for _, e := range st.ScreenList {
			if e.Kind == "block" && Matches(e.Number, num) {
				d.Verdict, d.EntryID = "blocked", e.ID
				if sc.Enabled {
					d.Action = "block"
				}
				return d
			}
		}
	}
	if d.Name != "" {
		d.Verdict = "contact"
		return d
	}
	if num != "" {
		for _, e := range st.ScreenList {
			if e.Kind == "allow" && Matches(e.Number, num) {
				d.Verdict, d.EntryID = "allowed", e.ID
				return d
			}
		}
	}
	if emergency {
		d.Verdict = "emergency"
		return d
	}
	if num == "" {
		d.Verdict = "anonymous"
		if sc.Enabled && sc.Anonymous != "allow" {
			d.Action = sc.Anonymous
		}
		return d
	}
	d.Verdict = "unknown"
	if sc.Enabled && sc.Unknown == "challenge" {
		d.Action = "challenge"
	}
	return d
}

func (s *Service) Handle(ctx context.Context, a *agi.Session) error {
	switch a.Path {
	case "screen":
		return s.screen(ctx, a)
	case "screen-block":
		return s.blockLast(a)
	case "ai-first":
		var res string
		s.Store.Read(func(st *store.State) { res = AIFirst(st, time.Now()) })
		return a.SetVariable("SIPDECK_AIFIRST", res)
	}
	return nil
}

func (s *Service) screen(ctx context.Context, a *agi.Session) error {
	num := Normalize(a.Env["agi_callerid"])
	did := ""
	if len(a.Args) > 0 {
		did = Normalize(a.Args[0])
	}
	var d Decision
	var sc store.Screening
	s.Store.Read(func(st *store.State) { d = Decide(st, num, time.Now()); sc = st.Screening })
	if d.Name != "" {
		a.SetCallerName(d.Name)
	}
	verdict, action := d.Verdict, d.Action
	if action == "challenge" {
		if s.challenge(a, sc) {
			verdict, action = "passed", "ok"
		} else {
			verdict, action = "failed", "block"
		}
	}
	s.record(num, did, d, verdict, sc)
	return a.SetVariable("SIPDECK_SCREEN", action)
}

func (s *Service) challenge(a *agi.Session, sc store.Screening) bool {
	key := sc.ChallengeKey
	if key == "random" || key == "" {
		n, err := rand.Int(rand.Reader, big.NewInt(9))
		if err != nil {
			return true // fail open
		}
		key = string(rune('1' + n.Int64()))
	}
	if err := a.Answer(); err != nil {
		return false
	}
	for try := 0; try < 2; try++ {
		got := ""
		if sc.ChallengeMedia != "" && store.ValidID(sc.ChallengeMedia) {
			got, _ = a.Stream(filepath.Join(s.SoundsDir, sc.ChallengeMedia), "0123456789")
		}
		if got == "" {
			got, _ = a.Stream("vm-press", "0123456789")
		}
		if got == "" {
			a.SayDigits(key)
			got, _ = a.WaitDigit(6 * time.Second)
		}
		if got == key {
			return true
		}
		if got == "" && try == 0 {
			continue
		}
		if got != "" && try == 0 {
			a.Stream("privacy-incorrect", "")
		}
	}
	a.Stream("goodbye", "")
	return false
}

func (s *Service) record(num, did string, d Decision, verdict string, sc store.Screening) {
	now := time.Now().UTC()
	logNum := num
	if logNum == "" {
		logNum = "anonymous"
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.ScreenList {
			if st.ScreenList[i].ID == d.EntryID {
				st.ScreenList[i].Hits++
				st.ScreenList[i].LastHit = &now
			}
		}
		if verdict == "passed" && sc.RememberPassed && num != "" && len(st.ScreenList) < 5000 {
			st.ScreenList = append(st.ScreenList, store.ScreenEntry{ID: store.NewID(), Number: num,
				Label: "Passed the challenge", Kind: "allow", Source: "challenge", CreatedAt: now})
		}
		ev := store.ScreenEvent{Time: now, Number: logNum, Name: d.Name, DID: did, Verdict: verdict}
		st.ScreenLog = append([]store.ScreenEvent{ev}, st.ScreenLog...)
		if len(st.ScreenLog) > maxLog {
			st.ScreenLog = st.ScreenLog[:maxLog]
		}
		return nil
	})
	if err != nil {
		s.Log.Warn("screening log", "err", err)
	}
	if verdict == "blocked" || verdict == "failed" {
		s.Log.Info("call screened out", "verdict", verdict)
	}
}

// Block adds a number to the block list (or turns an allow entry into a
// block). Returns the entry's number.
func Block(st *store.State, num, label, source string) string {
	for i := range st.ScreenList {
		if st.ScreenList[i].Number == num {
			if st.ScreenList[i].Kind != "block" {
				// Turning an allowed number into a blocked one: relabel it
				// so the list says why, rather than "Passed the challenge".
				st.ScreenList[i].Kind = "block"
				st.ScreenList[i].Label = label
				st.ScreenList[i].Source = source
			}
			return num
		}
	}
	st.ScreenList = append(st.ScreenList, store.ScreenEntry{ID: store.NewID(), Number: num, Label: label,
		Kind: "block", Source: source, CreatedAt: time.Now().UTC()})
	return num
}

// blockLast blocks the most recent outside caller (feature code *32).
func (s *Service) blockLast(a *agi.Session) error {
	ext := ""
	if len(a.Args) > 0 && store.ValidExtNum(a.Args[0]) {
		ext = a.Args[0]
	}
	blocked := ""
	err := s.Store.Update(false, func(st *store.State) error {
		for _, e := range st.ScreenLog {
			if e.Number == "anonymous" || e.Verdict == "contact" {
				continue
			}
			if !store.ValidScreenNumber(e.Number) {
				return nil
			}
			label := "Blocked from a phone"
			if ext != "" {
				label = "Blocked from phone " + ext
			}
			blocked = Block(st, e.Number, label, "phone")
			return nil
		}
		return nil
	})
	if err != nil {
		blocked = ""
	}
	if blocked != "" {
		s.Log.Info("caller blocked from phone", "extension", ext)
	}
	return a.SetVariable("SIPDECK_BLOCKED", digits(blocked))
}

// AIFirst says whether a call from outside may go to an assistant's AI first:
// "go", or "house" while the window after a 911 call is open, when only house
// phones reach the AI and everyone else goes straight to its backup step.
func AIFirst(st *store.State, now time.Time) string {
	if st.EmergencyUntil != nil && now.Before(*st.EmergencyUntil) {
		return "house"
	}
	return "go"
}
