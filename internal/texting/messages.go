package texting

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

const (
	maxMessages = 10000
	keepDays    = 400
	eventKeep   = 24 * time.Hour
)

// Message is one text, in or out.
type Message struct {
	ID         string    `json:"id"`
	Conv       string    `json:"conv"` // house number + "|" + other number
	Dir        string    `json:"dir"`  // in | out
	House      string    `json:"house"`
	Other      string    `json:"other"`
	Text       string    `json:"text"`
	At         time.Time `json:"at"`
	Status     string    `json:"status"` // received | sending | sent | delivered | failed | refused
	ProviderID string    `json:"provider_id,omitempty"`
	Person     string    `json:"person,omitempty"` // extension id when the other number is a person's cell
}

// Conversation is one thread, for the list.
type Conversation struct {
	Conv     string    `json:"conv"`
	House    string    `json:"house"`
	Other    string    `json:"other"`
	Person   string    `json:"person,omitempty"`
	LastText string    `json:"last_text"`
	LastDir  string    `json:"last_dir"`
	LastAt   time.Time `json:"last_at"`
	Unread   int       `json:"unread"`
}

// ConvID names the thread between a house number and another number.
func ConvID(house, other string) string { return house + "|" + other }

// SplitConv is the other way round.
func SplitConv(conv string) (house, other string, ok bool) {
	house, other, ok = strings.Cut(conv, "|")
	return house, other, ok && store.ValidE164(house) && store.ValidE164(other)
}

type msgFile struct {
	Messages []Message            `json:"messages"`
	OptOut   map[string]time.Time `json:"opt_out"` // numbers that sent STOP
	Seen     map[string]time.Time `json:"seen"`    // webhook event ids
	Read     map[string]time.Time `json:"read"`    // conversation -> when it was last opened
}

// ErrDamaged means messages.json couldn't be read. Nothing is sent or
// stored until it is fixed: starting empty would forget who said STOP.
var ErrDamaged = errors.New("The saved texts can't be read, so texting is paused. If the file was damaged, a copy was kept next to it with .bad on the end. Fix or remove texting/messages.json in SipDeck's data folder, then try again")

// Messages keeps every text in one file (0600), in <data>/texting/messages.json.
type Messages struct {
	Path string
	Now  func() time.Time

	mu     sync.Mutex
	loaded bool
	broken error
	d      msgFile
	// pending: STOPs that arrived while the file couldn't be read.
	pending  map[string]time.Time
	inflight map[string]bool
}

func (m *Messages) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (f *msgFile) fill() {
	if f.OptOut == nil {
		f.OptOut = map[string]time.Time{}
	}
	if f.Seen == nil {
		f.Seen = map[string]time.Time{}
	}
	if f.Read == nil {
		f.Read = map[string]time.Time{}
	}
}

// load reads the file once. A file that exists but can't be read or parsed
// is kept as .bad and everything fails closed until it is fixed (each call
// looks at the file again).
func (m *Messages) load() error {
	if m.loaded {
		return nil
	}
	var d msgFile
	b, err := os.ReadFile(m.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		m.broken = ErrDamaged
		return m.broken
	default:
		if err := json.Unmarshal(b, &d); err != nil {
			store.WriteFileAtomic(m.Path+".bad", b, 0o600)
			m.broken = ErrDamaged
			return m.broken
		}
	}
	d.fill()
	for k, t := range m.pending {
		d.OptOut[k] = t
	}
	m.d, m.loaded, m.broken = d, true, nil
	if len(m.pending) > 0 {
		m.pending = nil
		m.save()
	}
	return nil
}

// Damaged says why texting is paused, or "".
func (m *Messages) Damaged() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return err.Error()
	}
	return ""
}

func (m *Messages) save() error {
	b, err := json.Marshal(m.d)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.Path), 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(m.Path, b, 0o600)
}

// AddPending remembers a STOP that couldn't be saved because the file is
// damaged; it is merged in as soon as the file loads.
func (m *Messages) AddPending(number string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pending == nil {
		m.pending = map[string]time.Time{}
	}
	m.pending[number] = m.now()
}

// MergeRestored folds a restored messages file (the bytes from a backup)
// into the current one under the lock: the union of opt-outs, event ids and
// read marks, and every text not already here. The current file is read
// first, wherever it was loaded or not, so nothing newer is overwritten.
func (m *Messages) MergeRestored(b []byte) error {
	var r msgFile
	if err := json.Unmarshal(b, &r); err != nil {
		return errors.New("the texts in the backup can't be read")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return err
	}
	for k, t := range r.OptOut {
		if _, ok := m.d.OptOut[k]; !ok {
			m.d.OptOut[k] = t
		}
	}
	for k, t := range r.Seen {
		if _, ok := m.d.Seen[k]; !ok {
			m.d.Seen[k] = t
		}
	}
	for k, t := range r.Read {
		if t.After(m.d.Read[k]) {
			m.d.Read[k] = t
		}
	}
	have := map[string]bool{}
	for _, x := range m.d.Messages {
		have[x.ID] = true
		if x.ProviderID != "" {
			have[x.Dir+"/"+x.ProviderID] = true
		}
	}
	for _, x := range r.Messages {
		if have[x.ID] || (x.ProviderID != "" && have[x.Dir+"/"+x.ProviderID]) {
			continue
		}
		m.d.Messages = append(m.d.Messages, x)
	}
	sort.SliceStable(m.d.Messages, func(i, j int) bool { return m.d.Messages[i].At.Before(m.d.Messages[j].At) })
	m.prune()
	return m.save()
}

// HasIncoming says whether a received text with this phone-company id is stored.
func (m *Messages) HasIncoming(providerID string) bool {
	if providerID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.load() != nil {
		return false
	}
	for _, x := range m.d.Messages {
		if x.Dir == "in" && x.ProviderID == providerID {
			return true
		}
	}
	return false
}

// Claim takes a webhook event id: false if it was handled already or is
// being handled right now. Release it if handling fails, MarkSeen when done.
func (m *Messages) Claim(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	if t, ok := m.d.Seen[id]; ok && m.now().Sub(t) <= eventKeep {
		return false
	}
	if m.inflight[id] {
		return false
	}
	if m.inflight == nil {
		m.inflight = map[string]bool{}
	}
	m.inflight[id] = true
	return true
}

// Release gives up a claim after a failure so a retry can run.
func (m *Messages) Release(id string) {
	m.mu.Lock()
	delete(m.inflight, id)
	m.mu.Unlock()
}

func rank(status string) int {
	switch status {
	case "sending":
		return 1
	case "sent":
		return 2
	case "delivered", "failed":
		return 3
	}
	return 0
}

// prune forgets old texts and keeps the file to the limit. Outgoing texts
// from the last hour stay: the hourly limit counts them.
func (m *Messages) prune() {
	now := m.now()
	cut := now.AddDate(0, 0, -keepDays)
	hour := now.Add(-time.Hour)
	keep := m.d.Messages[:0]
	for _, x := range m.d.Messages {
		if x.At.After(cut) {
			keep = append(keep, x)
		}
	}
	m.d.Messages = keep
	over := len(m.d.Messages) - maxMessages
	if over <= 0 {
		return
	}
	out := m.d.Messages[:0:0]
	for _, x := range m.d.Messages {
		if over > 0 && !(x.Dir == "out" && x.At.After(hour)) {
			over--
			continue
		}
		out = append(out, x)
	}
	m.d.Messages = out
}

// Add stores a message, giving it an id and a time if it has none.
func (m *Messages) Add(x Message) (Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return x, err
	}
	if x.ID == "" {
		x.ID = store.NewID()
	}
	if x.At.IsZero() {
		x.At = m.now()
	}
	if x.Conv == "" {
		x.Conv = ConvID(x.House, x.Other)
	}
	m.d.Messages = append(m.d.Messages, x)
	m.prune()
	return x, m.save()
}

// Update sets the status of the message the phone company knows as providerID.
// A status only moves forward.
func (m *Messages) Update(providerID, status string) {
	if providerID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.load() != nil {
		return
	}
	for i := range m.d.Messages {
		x := &m.d.Messages[i]
		if x.ProviderID == providerID && x.Dir == "out" {
			if rank(status) > rank(x.Status) {
				x.Status = status
				m.save()
			}
			return
		}
	}
}

// finish records how handing a message to the phone company went.
func (m *Messages) finish(id, providerID, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.load() != nil {
		return
	}
	for i := range m.d.Messages {
		if m.d.Messages[i].ID == id {
			m.d.Messages[i].ProviderID, m.d.Messages[i].Status = providerID, status
			m.save()
			return
		}
	}
}

// Conversations lists the threads, newest first.
func (m *Messages) Conversations() []Conversation {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	by := map[string]*Conversation{}
	for _, x := range m.d.Messages {
		c := by[x.Conv]
		if c == nil {
			c = &Conversation{Conv: x.Conv, House: x.House, Other: x.Other}
			by[x.Conv] = c
		}
		if x.Person != "" {
			c.Person = x.Person
		}
		if !x.At.Before(c.LastAt) {
			c.LastAt, c.LastText, c.LastDir = x.At, x.Text, x.Dir
		}
		if x.Dir == "in" && x.At.After(m.d.Read[x.Conv]) {
			c.Unread++
		}
	}
	out := make([]Conversation, 0, len(by))
	for _, c := range by {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastAt.After(out[j].LastAt) })
	return out
}

// Thread is a conversation's messages, oldest first.
func (m *Messages) Thread(conv string) []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	return m.threadLocked(conv)
}

func (m *Messages) threadLocked(conv string) []Message {
	var out []Message
	for _, x := range m.d.Messages {
		if x.Conv == conv {
			out = append(out, x)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// MarkRead says the conversation was opened now.
func (m *Messages) MarkRead(conv string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	m.d.Read[conv] = m.now()
	m.save()
}

// StartedIncoming says whether the conversation's first real message was a
// text someone sent in.
func (m *Messages) StartedIncoming(conv string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	for _, x := range m.threadLocked(conv) {
		if x.Status == "refused" {
			continue
		}
		return x.Dir == "in"
	}
	return false
}

// MarkSeen remembers a handled event id for 24 hours.
func (m *Messages) MarkSeen(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.inflight, id)
	if err := m.load(); err != nil {
		return err
	}
	now := m.now()
	for k, t := range m.d.Seen {
		if now.Sub(t) > eventKeep {
			delete(m.d.Seen, k)
		}
	}
	m.d.Seen[id] = now
	return m.save()
}

// SetOptOut records that a number sent STOP (or START, with false).
func (m *Messages) SetOptOut(number string, stopped bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return err
	}
	if stopped {
		m.d.OptOut[number] = m.now()
	} else {
		delete(m.d.OptOut, number)
	}
	return m.save()
}

// OptedOut says whether a number sent STOP. It is the authority: a number on
// it is never texted, whatever the saved person says. If the file can't be
// read, everyone counts as opted out.
func (m *Messages) OptedOut(number string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.load() != nil {
		return true
	}
	_, ok := m.d.OptOut[number]
	return ok
}

// sentSince counts texts handed to the phone company since t.
func (m *Messages) sentSince(t time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.load()
	n := 0
	for _, x := range m.d.Messages {
		if x.Dir == "out" && x.Status != "refused" && x.At.After(t) {
			n++
		}
	}
	return n
}
