package door

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// A Visit is one press of a doorbell (or one call a phone made to the
// door): when, who picked up, whether the door was opened, a snapshot,
// and what was said. Audio is never kept.
type Visit struct {
	ID          string     `json:"id"`
	Door        string     `json:"door"`
	DoorName    string     `json:"door_name"`
	Kind        string     `json:"kind"` // "ring": someone pressed; "call": a phone dialled the door
	Via         string     `json:"via"`
	Time        time.Time  `json:"time"`
	RingSeconds int        `json:"ring_seconds"`
	Answered    *time.Time `json:"answered,omitempty"`
	AnsweredBy  string     `json:"answered_by,omitempty"`
	Ended       *time.Time `json:"ended,omitempty"`
	Unlocked    bool       `json:"unlocked"`
	Snapshot    bool       `json:"snapshot"`
	Transcribe  bool       `json:"transcribe"` // a transcript was being made
	Pending     int        `json:"pending"`    // phrases still with the transcriber
	Lines       []Line     `json:"lines"`
	Note        string     `json:"note,omitempty"`
	Status      string     `json:"status"` // ringing, live, missed, answered (filled when read)
}

// Line is one phrase of a transcript.
type Line struct {
	At   float64 `json:"at"`  // seconds after pick-up
	Who  string  `json:"who"` // "visitor" or "you"
	Text string  `json:"text"`
}

func (v *Visit) status(now time.Time) string {
	switch {
	case v.Answered != nil && v.Ended == nil:
		return "live"
	case v.Answered != nil:
		return "answered"
	case v.Ended == nil && now.Before(v.Time.Add(time.Duration(v.RingSeconds+10)*time.Second)):
		return "ringing"
	}
	return "missed"
}

// Visit log limits.
const (
	keepVisits = 1000
	keepDays   = 30
	maxLines   = 400
)

// Visits keeps the visit log on disk: one JSON file (and maybe one JPEG)
// per visit, all held in memory too.
type Visits struct {
	Dir string

	mu     sync.Mutex
	m      map[string]*Visit
	loaded bool
	subs   map[chan struct{}]bool
}

func (vs *Visits) load() {
	if vs.loaded {
		return
	}
	vs.loaded = true
	vs.m = map[string]*Visit{}
	vs.subs = map[chan struct{}]bool{}
	files, _ := filepath.Glob(filepath.Join(vs.Dir, "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var v Visit
		if json.Unmarshal(b, &v) != nil || !store.ValidID(v.ID) || filepath.Base(f) != v.ID+".json" {
			continue
		}
		if v.Ended == nil {
			// SipDeck stopped mid-visit.
			t := v.Time
			if v.Answered != nil {
				t = *v.Answered
			}
			v.Ended, v.Pending = &t, 0
		}
		vs.m[v.ID] = &v
	}
	vs.prune()
}

// Reload re-reads the visit files (after a restore from backup).
func (vs *Visits) Reload() {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	subs := vs.subs
	vs.loaded = false
	vs.load()
	if subs != nil {
		vs.subs = subs
	}
}

func (vs *Visits) path(id, ext string) string { return filepath.Join(vs.Dir, id+ext) }

func (vs *Visits) save(v *Visit) {
	if err := os.MkdirAll(vs.Dir, 0o700); err != nil {
		return
	}
	b, _ := json.Marshal(v)
	tmp := vs.path(v.ID, ".json.tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, vs.path(v.ID, ".json"))
	}
}

func (vs *Visits) remove(id string) {
	delete(vs.m, id)
	os.Remove(vs.path(id, ".json"))
	os.Remove(vs.path(id, ".jpg"))
}

func (vs *Visits) prune() {
	cut := time.Now().AddDate(0, 0, -keepDays)
	var all []*Visit
	for id, v := range vs.m {
		if v.Ended != nil && v.Time.Before(cut) {
			vs.remove(id)
			continue
		}
		all = append(all, v)
	}
	if len(all) > keepVisits {
		sort.Slice(all, func(i, j int) bool { return all[i].Time.After(all[j].Time) })
		for _, v := range all[keepVisits:] {
			vs.remove(v.ID)
		}
	}
}

func (vs *Visits) changed() {
	for c := range vs.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// Subscribe returns a channel that receives a signal whenever the log
// changes, and a function to stop.
func (vs *Visits) Subscribe() (<-chan struct{}, func()) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.load()
	c := make(chan struct{}, 1)
	vs.subs[c] = true
	return c, func() {
		vs.mu.Lock()
		delete(vs.subs, c)
		vs.mu.Unlock()
	}
}

// add stores a new visit and returns its id.
func (vs *Visits) add(v Visit) string {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.load()
	v.ID = store.NewID()
	if v.Lines == nil {
		v.Lines = []Line{}
	}
	vs.m[v.ID] = &v
	vs.prune()
	vs.save(&v)
	vs.changed()
	return v.ID
}

// update changes a visit and saves it. It is a no-op for unknown ids.
func (vs *Visits) update(id string, f func(*Visit)) {
	if vs == nil || id == "" {
		return
	}
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.load()
	v := vs.m[id]
	if v == nil {
		return
	}
	f(v)
	vs.save(v)
	vs.changed()
}

func (vs *Visits) get(id string) (Visit, bool) {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.load()
	v := vs.m[id]
	if v == nil {
		return Visit{}, false
	}
	c := *v
	c.Lines = append([]Line{}, v.Lines...)
	c.Status = v.status(time.Now())
	return c, true
}

// Get returns one visit.
func (vs *Visits) Get(id string) (Visit, bool) {
	if !store.ValidID(id) {
		return Visit{}, false
	}
	return vs.get(id)
}

// List returns visits, newest first. door "" means every doorbell.
func (vs *Visits) List(door string, limit int) []Visit {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.load()
	now := time.Now()
	out := []Visit{}
	for _, v := range vs.m {
		if door != "" && v.Door != door {
			continue
		}
		c := *v
		c.Lines = append([]Line{}, v.Lines...)
		c.Status = v.status(now)
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// Delete removes one visit (and its snapshot).
func (vs *Visits) Delete(id string) bool {
	if !store.ValidID(id) {
		return false
	}
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.load()
	if vs.m[id] == nil {
		return false
	}
	vs.remove(id)
	vs.changed()
	return true
}

// Clear removes every finished visit and returns how many went.
func (vs *Visits) Clear() int {
	vs.mu.Lock()
	defer vs.mu.Unlock()
	vs.load()
	n := 0
	now := time.Now()
	for id, v := range vs.m {
		if s := v.status(now); s != "live" && s != "ringing" {
			vs.remove(id)
			n++
		}
	}
	vs.changed()
	return n
}

// SnapshotFile returns the JPEG taken when the visit began.
func (vs *Visits) SnapshotFile(id string) ([]byte, error) {
	v, ok := vs.Get(id)
	if !ok || !v.Snapshot {
		return nil, errors.New("no snapshot")
	}
	return os.ReadFile(vs.path(id, ".jpg"))
}

func (vs *Visits) saveSnapshot(id string, jpg []byte) {
	if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return
	}
	vs.mu.Lock()
	ok := vs.m[id] != nil
	vs.mu.Unlock()
	if !ok || os.MkdirAll(vs.Dir, 0o700) != nil || os.WriteFile(vs.path(id, ".jpg"), jpg, 0o600) != nil {
		return
	}
	vs.update(id, func(v *Visit) { v.Snapshot = true })
}

// addLine puts a transcribed phrase in order. The doorbell's microphone
// often hears the phone's voice through its own speaker; a visitor line
// that repeats what "you" said a moment earlier (or later) is that echo,
// so only the phone's copy is kept.
func (v *Visit) addLine(l Line) {
	if len(v.Lines) >= maxLines {
		return
	}
	for i, o := range v.Lines {
		if o.Who == l.Who || abs(o.At-l.At) > 6 || !sameWords(o.Text, l.Text) {
			continue
		}
		if l.Who == "visitor" {
			return
		}
		v.Lines = append(v.Lines[:i], v.Lines[i+1:]...)
		break
	}
	i := sort.Search(len(v.Lines), func(i int) bool { return v.Lines[i].At > l.At })
	v.Lines = append(v.Lines, Line{})
	copy(v.Lines[i+1:], v.Lines[i:])
	v.Lines[i] = l
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

// words lower-cases and drops punctuation.
func words(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127:
			b.WriteRune(r)
		default:
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func sameWords(a, b string) bool {
	a, b = words(a), words(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return len(a) >= 8 && strings.Contains(b, a)
}

// answered records that a call to the door connected and starts the
// transcript when one is wanted. visit is "" when a phone dialled the door.
func (b *Bridge) answered(d store.Doorbell, visit string) (string, *transcript) {
	if b.Visits == nil {
		return "", nil
	}
	now := time.Now().UTC()
	if visit == "" {
		visit = b.Visits.add(Visit{Door: d.ID, DoorName: d.Name, Kind: "call", Via: "A phone called the door", Time: now})
	}
	b.mu.Lock()
	b.init()
	b.visit[d.ID] = visit
	b.mu.Unlock()
	var tr TranscribeFunc
	if d.Transcribe && b.Transcriber != nil {
		tr = b.Transcriber()
	}
	b.Visits.update(visit, func(v *Visit) {
		v.Answered = &now
		v.Transcribe = tr != nil
		if d.Transcribe && tr == nil {
			v.Note = "No transcript: set up a Whisper server under Voices."
		}
	})
	if tr == nil {
		return visit, nil
	}
	return visit, b.startTranscript(visit, tr)
}

// finish closes a visit once the call is over; the last phrases are
// transcribed in the background.
func (b *Bridge) finish(d store.Doorbell, visit string, tx *transcript) {
	if visit == "" {
		return
	}
	now := time.Now().UTC()
	b.Visits.update(visit, func(v *Visit) { v.Ended = &now })
	b.mu.Lock()
	if b.visit[d.ID] == visit {
		delete(b.visit, d.ID)
	}
	b.mu.Unlock()
	go func() {
		if tx != nil {
			tx.stop()
		}
		b.Visits.update(visit, func(v *Visit) { v.Pending = 0 })
		if v, ok := b.Visits.get(visit); ok && b.OnVisit != nil {
			b.OnVisit(v)
		}
	}()
}

// missed closes a visit nobody picked up.
func (b *Bridge) missed(door, visit string) {
	v, ok := b.Visits.get(visit)
	if !ok || v.Answered != nil || v.Ended != nil {
		return
	}
	b.mu.Lock()
	if b.visit[door] == visit {
		delete(b.visit, door)
	}
	b.mu.Unlock()
	now := time.Now().UTC()
	b.Visits.update(visit, func(v *Visit) { v.Ended = &now })
	if v, ok := b.Visits.get(visit); ok && b.OnVisit != nil {
		b.OnVisit(v)
	}
}

// dialEnd notes which phone picked up a doorbell ring (from the AMI
// DialEnd event of the doorbell's ring context).
func (b *Bridge) dialEnd(m map[string]string) {
	const pfx = "@sipdeck-door-"
	ch := m["Channel"]
	i := strings.Index(ch, pfx)
	if m["DialStatus"] != "ANSWER" || i < 0 || len(ch) < i+len(pfx)+16 {
		return
	}
	id := ch[i+len(pfx) : i+len(pfx)+16]
	if !store.ValidID(id) {
		return
	}
	who := label(m["DestCallerIDName"], m["DestCallerIDNum"])
	if who == "" {
		return
	}
	b.mu.Lock()
	b.init()
	visit := b.visit[id]
	b.mu.Unlock()
	b.Visits.update(visit, func(v *Visit) {
		if v.AnsweredBy == "" {
			v.AnsweredBy = who
		}
	})
}

func label(name, num string) string {
	clean := func(s string) string {
		s = strings.Map(func(r rune) rune {
			if r < 32 || r == 127 {
				return -1
			}
			return r
		}, strings.TrimSpace(s))
		if s == "<unknown>" || len(s) > 40 {
			return ""
		}
		return s
	}
	name, num = clean(name), clean(num)
	switch {
	case name != "" && num != "" && name != num:
		return name + " (" + num + ")"
	case num != "":
		return num
	}
	return name
}
