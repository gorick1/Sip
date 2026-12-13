// Package calls keeps the call history (one record per finished call, fed by
// Asterisk's cdr_manager "Cdr" AMI events) and reads the live channel list.
package calls

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/ami"
)

// Record is one call in the history.
type Record struct {
	ID          string    `json:"id"`
	Start       time.Time `json:"start"`
	Answered    bool      `json:"answered"`
	Duration    int       `json:"duration"` // seconds, ring + talk
	Talk        int       `json:"talk"`     // billable seconds
	From        string    `json:"from"`
	FromName    string    `json:"from_name,omitempty"`
	To          string    `json:"to"`
	Direction   string    `json:"direction"`   // in|out|internal|door
	Disposition string    `json:"disposition"` // answered|missed|busy|failed
	Trunk       string    `json:"trunk,omitempty"`
	AnsweredBy  string    `json:"answered_by,omitempty"` // extension that picked up
	App         string    `json:"app,omitempty"`         // last dialplan application
	Transferred bool      `json:"transferred,omitempty"` // this leg followed a transfer
	AIMissed    bool      `json:"ai_missed,omitempty"`   // an AI assistant was tried and the call went to its backup step
	Path        []string  `json:"path,omitempty"`        // steps through SipDeck (number, schedule, menu, key...), see gen.step
}

// History is the on-disk call log: one JSONL file per month under Dir.
type History struct {
	Dir        string
	KeepMonths int // files older than this are removed; 0 = 13

	mu     sync.Mutex
	recs   []Record // oldest first
	ids    map[string]bool
	loaded bool
	month  string // month file last written
	now    func() time.Time
	subs   []func(Record)
	missed map[string]time.Time // channel id -> when an AI missed it, until its record arrives
}

const maxInMemory = 200000

func (h *History) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// Load reads the month files and prunes expired ones.
func (h *History) Load() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.loadLocked()
}

// ensureLocked loads the files on first use.
func (h *History) ensureLocked() {
	if !h.loaded {
		h.loadLocked()
	}
}

func (h *History) loadLocked() error {
	h.loaded = true
	h.ids = map[string]bool{}
	h.recs = nil
	if err := os.MkdirAll(h.Dir, 0o700); err != nil {
		return err
	}
	h.pruneLocked()
	files, _ := filepath.Glob(filepath.Join(h.Dir, "calls-*.jsonl"))
	sort.Strings(files)
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 64*1024), 64*1024)
		for sc.Scan() {
			var r Record
			if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == "" || h.ids[r.ID] {
				continue
			}
			h.ids[r.ID] = true
			h.recs = append(h.recs, r)
		}
		fh.Close()
	}
	sort.SliceStable(h.recs, func(i, j int) bool { return h.recs[i].Start.Before(h.recs[j].Start) })
	if len(h.recs) > maxInMemory {
		h.recs = h.recs[len(h.recs)-maxInMemory:]
	}
	return nil
}

var reMonthFile = regexp.MustCompile(`^calls-(\d{4})-(\d{2})\.jsonl$`)

func (h *History) pruneLocked() {
	keep := h.KeepMonths
	if keep <= 0 {
		keep = 13
	}
	now := h.clock()
	cut := now.Year()*12 + int(now.Month()) - 1 - keep
	ents, _ := os.ReadDir(h.Dir)
	for _, e := range ents {
		m := reMonthFile.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if y*12+mo-1 < cut {
			os.Remove(filepath.Join(h.Dir, e.Name()))
		}
	}
}

// Subscribe registers fn, called after each new record is stored.
func (h *History) Subscribe(fn func(Record)) {
	h.mu.Lock()
	h.subs = append(h.subs, fn)
	h.mu.Unlock()
}

// Add stores one record (duplicates by ID are ignored).
func (h *History) Add(r Record) error {
	h.mu.Lock()
	h.ensureLocked()
	if r.ID == "" {
		h.mu.Unlock()
		return nil
	}
	// One call can end in several records with the same UniqueID (after a
	// transfer, for example): number the later ones.
	for base, n := r.ID, 2; h.ids[r.ID]; n++ {
		r.ID = base + "-" + strconv.Itoa(n)
	}
	b, err := json.Marshal(r)
	if err != nil {
		h.mu.Unlock()
		return err
	}
	if err := os.MkdirAll(h.Dir, 0o700); err != nil {
		h.mu.Unlock()
		return err
	}
	month := r.Start.Format("2006-01")
	if month != h.month {
		h.month = month
		h.pruneLocked()
	}
	name := filepath.Join(h.Dir, "calls-"+month+".jsonl")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		h.mu.Unlock()
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		h.mu.Unlock()
		return err
	}
	h.ids[r.ID] = true
	// Keep the slice ordered; records normally arrive in order.
	i := len(h.recs)
	for i > 0 && h.recs[i-1].Start.After(r.Start) {
		i--
	}
	h.recs = append(h.recs, Record{})
	copy(h.recs[i+1:], h.recs[i:])
	h.recs[i] = r
	if len(h.recs) > maxInMemory {
		h.recs = h.recs[len(h.recs)-maxInMemory:]
	}
	subs := append([]func(Record){}, h.subs...)
	h.mu.Unlock()
	for _, fn := range subs {
		fn(r)
	}
	return nil
}

// Query filters the history.
type Query struct {
	Text        string // matches numbers and names
	Direction   string
	Disposition string
	Ext         string // calls touching this extension
	Since       time.Time
	Until       time.Time
	Limit       int
	Offset      int
}

// Matcher lets the caller widen text search (e.g. contact names).
type Matcher func(r Record, text string) bool

// Find returns matching records, newest first, and the total match count.
func (h *History) Find(q Query, extra Matcher) ([]Record, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureLocked()
	text := strings.ToLower(strings.TrimSpace(q.Text))
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 100
	}
	out := []Record{}
	total := 0
	for i := len(h.recs) - 1; i >= 0; i-- {
		r := h.recs[i]
		if !q.Since.IsZero() && r.Start.Before(q.Since) {
			break
		}
		if !q.Until.IsZero() && !r.Start.Before(q.Until) {
			continue
		}
		if q.Direction != "" && r.Direction != q.Direction {
			continue
		}
		if q.Disposition != "" && r.Disposition != q.Disposition {
			continue
		}
		if q.Ext != "" && r.From != q.Ext && r.To != q.Ext && r.AnsweredBy != q.Ext {
			continue
		}
		if text != "" && !matchText(r, text) && (extra == nil || !extra(r, text)) {
			continue
		}
		total++
		if total > q.Offset && len(out) < q.Limit {
			out = append(out, r)
		}
	}
	return out, total
}

func matchText(r Record, t string) bool {
	digits := strings.Trim(t, "+ ")
	for _, s := range []string{r.From, r.To, r.AnsweredBy} {
		if digits != "" && strings.Contains(strings.TrimPrefix(s, "+"), digits) {
			return true
		}
	}
	return strings.Contains(strings.ToLower(r.FromName), t)
}

// Stats summarises the calls since t.
type Stats struct {
	Total    int `json:"total"`
	Inbound  int `json:"inbound"`
	Outbound int `json:"outbound"`
	Internal int `json:"internal"`
	Missed   int `json:"missed"`
	TalkSecs int `json:"talk_seconds"`
	AIMissed int `json:"ai_missed"`
}

func (h *History) Stats(since time.Time) Stats {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ensureLocked()
	var s Stats
	for i := len(h.recs) - 1; i >= 0 && !h.recs[i].Start.Before(since); i-- {
		r := h.recs[i]
		if r.Direction == "door" {
			continue
		}
		s.Total++
		switch r.Direction {
		case "in":
			s.Inbound++
			if r.Disposition == "missed" || r.Disposition == "voicemail" {
				s.Missed++
			}
		case "out":
			s.Outbound++
		default:
			s.Internal++
		}
		s.TalkSecs += r.Talk
		if r.AIMissed {
			s.AIMissed++
		}
	}
	return s
}

// Clear deletes the whole history.
func (h *History) Clear() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	files, _ := filepath.Glob(filepath.Join(h.Dir, "calls-*.jsonl"))
	var errs []error
	for _, f := range files {
		if err := os.Remove(f); err != nil {
			errs = append(errs, err)
		}
	}
	h.recs = nil
	h.ids = map[string]bool{}
	h.loaded = true
	return errors.Join(errs...)
}

// --- AMI ---------------------------------------------------------------

var (
	reTrunkChan = regexp.MustCompile(`^PJSIP/(trunk-[a-z0-9]+)-[0-9a-f]+$`)
	rePJSIPChan = regexp.MustCompile(`^PJSIP/([^/-]+)-[0-9a-f]+$`)
)

// chanEndpoint returns the PJSIP endpoint of a channel name, or "".
func chanEndpoint(ch string) string {
	if m := rePJSIPChan.FindStringSubmatch(ch); m != nil {
		return m[1]
	}
	if m := reTrunkChan.FindStringSubmatch(ch); m != nil {
		return m[1]
	}
	return ""
}

// FromCdr turns a cdr_manager event into a record. ok is false for the
// bookkeeping halves of Local channels that would double-count a call.
func FromCdr(m ami.Message, now time.Time) (Record, bool) {
	ch, dch := m["Channel"], m["DestinationChannel"]
	if strings.HasPrefix(ch, "Local/") && !strings.Contains(ch, "@sipdeck-door-") {
		return Record{}, false
	}
	if strings.HasPrefix(ch, "Local/") && strings.HasSuffix(strings.SplitN(ch, ",", 2)[0], ";1") {
		return Record{}, false // the door's AudioSocket half; the ;2 half has who answered
	}
	dur, _ := strconv.Atoi(m["Duration"])
	talk, _ := strconv.Atoi(m["BillableSeconds"])
	if dur < 0 || dur > 7*86400 {
		dur = 0
	}
	if talk < 0 || talk > dur {
		talk = 0
	}
	r := Record{
		Duration: dur,
		Talk:     talk,
		From:     clip(m["Source"], 40),
		To:       clip(m["Destination"], 40),
		App:      clip(m["LastApplication"], 40),
		// The receipt time is when the call ended: this avoids any time zone
		// mismatch with Asterisk's local-time stamps.
		Start: now.Add(-time.Duration(dur) * time.Second).UTC().Truncate(time.Second),
	}
	r.ID = clip(m["UniqueID"], 64)
	if r.ID == "" {
		r.ID = strconv.FormatInt(now.UnixNano(), 36)
	}
	r.FromName = callerName(m["CallerID"])
	r.Path = parsePath(m["SipDeckPath"])
	srcEP, dstEP := chanEndpoint(ch), chanEndpoint(dch)
	switch {
	case strings.HasPrefix(ch, "Local/"):
		r.Direction = "door"
		if i := strings.Index(ch, "@sipdeck-door-"); i >= 0 {
			r.From = "door"
		}
	case strings.HasPrefix(srcEP, "trunk-"):
		r.Direction = "in"
		r.Trunk = srcEP
	case strings.HasPrefix(dstEP, "trunk-"):
		r.Direction = "out"
		r.Trunk = dstEP
	default:
		r.Direction = "internal"
	}
	// The source number of an outgoing call is the trunk's caller ID by the
	// time the record is written; the phone that dialled is the endpoint.
	if srcEP != "" && !strings.HasPrefix(srcEP, "trunk-") {
		r.From = clip(srcEP, 40)
	}
	if r.Direction == "in" && r.To == "s" {
		r.To = ""
	}
	if dstEP != "" && !strings.HasPrefix(dstEP, "trunk-") && talk > 0 {
		r.AnsweredBy = dstEP
	}
	switch strings.ToUpper(m["Disposition"]) {
	case "ANSWERED":
		r.Disposition = "answered"
		r.Answered = true
	case "BUSY":
		r.Disposition = "busy"
	case "FAILED", "CONGESTION":
		r.Disposition = "failed"
	default:
		r.Disposition = "missed"
	}
	// An inbound call that ended in voicemail is "answered" by Asterisk but
	// missed by a person; so is one that only met a menu or the spam screener
	// (Asterisk answered it, nothing was dialled).
	if r.Direction == "in" && r.Answered && dch == "" {
		if strings.EqualFold(r.App, "VoiceMail") {
			r.Disposition = "voicemail"
		} else {
			r.Disposition = "missed"
		}
	}
	return r, true
}

// stepRe is one path step as the dialplan writes it: a word, then up to two
// ":"-separated parts (SipDeck ids, a key, open/closed).
var stepRe = regexp.MustCompile(`^[a-z]{2,10}(:[A-Za-z0-9_.*#+\-]{1,64}){0,2}$`)

// parsePath reads the "/"-separated steps; anything malformed is dropped.
func parsePath(s string) []string {
	var out []string
	for _, p := range strings.Split(s, "/") {
		if stepRe.MatchString(p) && len(out) < 60 {
			out = append(out, p)
		}
	}
	return out
}

func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s)
	if len(s) > n {
		s = s[:n]
	}
	return s
}

// callerName pulls the name out of `"Name" <123>`.
func callerName(cid string) string {
	cid = strings.TrimSpace(cid)
	if i := strings.LastIndex(cid, "<"); i >= 0 {
		cid = strings.TrimSpace(cid[:i])
	}
	cid = strings.Trim(cid, `"`)
	return clip(cid, 60)
}

// OnAMI records Cdr events.
func (h *History) OnAMI(m ami.Message) {
	if m["Event"] == "UserEvent" && m["UserEvent"] == "SipDeckAIMissed" {
		h.noteMissed(m["Uniqueid"])
		return
	}
	if m["Event"] != "Cdr" {
		return
	}
	r, ok := FromCdr(m, h.clock())
	if !ok {
		return
	}
	// After a failed Dial the same channel writes a second, empty record
	// (Congestion/Busy with nothing dialled): drop it, the first one says it.
	h.mu.Lock()
	h.ensureLocked()
	seen := h.ids[r.ID]
	h.mu.Unlock()
	if seen && m["DestinationChannel"] == "" && r.Talk == 0 && r.Duration <= 1 && !r.Answered {
		return
	}
	// A later record of the same call (after a transfer) still names the
	// number first dialled; show where the call went instead.
	if seen && r.AnsweredBy != "" {
		r.To = r.AnsweredBy
		r.Transferred = true
	}
	r.AIMissed = h.takeMissed(m["UniqueID"])
	h.Add(r)
}

const (
	maxMissed = 200
	missedTTL = 10 * time.Minute
)

// noteMissed remembers that an AI assistant didn't answer the call on this
// channel, until the call's record arrives. At most 200 entries, 10 minutes.
func (h *History) noteMissed(id string) {
	if id == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.clock()
	if h.missed == nil {
		h.missed = map[string]time.Time{}
	}
	for k, t := range h.missed {
		if now.Sub(t) > missedTTL {
			delete(h.missed, k)
		}
	}
	if len(h.missed) >= maxMissed {
		var oldest string
		for k, t := range h.missed {
			if oldest == "" || t.Before(h.missed[oldest]) {
				oldest = k
			}
		}
		delete(h.missed, oldest)
	}
	h.missed[id] = now
}

func (h *History) takeMissed(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, ok := h.missed[id]
	delete(h.missed, id)
	return ok && h.clock().Sub(t) <= missedTTL
}
