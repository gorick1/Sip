package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Version is one saved configuration, taken each time changes are applied.
type Version struct {
	ID      string     `json:"id"`
	Time    time.Time  `json:"time"`
	User    string     `json:"user"`
	Note    string     `json:"note,omitempty"`    // rollback | restore | free text
	From    *time.Time `json:"from,omitempty"`    // the version or backup it came from
	Summary string     `json:"summary,omitempty"` // what changed since the previous version
}

type versionFile struct {
	Version
	State *store.State `json:"state"`
}

// Versions keeps the last Keep configurations in Dir.
type Versions struct {
	Dir  string
	Keep int // 0 = 50

	mu sync.Mutex
}

var reVersionID = regexp.MustCompile(`^[0-9]{16}-[0-9a-f]{6}$`)

// ValidVersionID reports whether id could name a version file.
func ValidVersionID(id string) bool { return reVersionID.MatchString(id) }

// keepCurrent copies the parts of src a rollback never touches into dst:
// accounts, runtime data, the address book and block lists, and anything
// tied to files (recordings, pictures).
func keepCurrent(dst, src *store.State) {
	dst.Version = src.Version
	dst.Users = src.Users
	dst.SSO = src.SSO
	dst.Discovered = src.Discovered
	dst.ScreenLog = src.ScreenLog
	dst.WakeupCalls = src.WakeupCalls
	dst.Provisioning = src.Provisioning
	dst.SetupWindows = src.SetupWindows
	dst.PhoneAdmin = src.PhoneAdmin
	dst.Contacts = src.Contacts
	dst.ScreenList = src.ScreenList
	dst.Media = src.Media
	dst.Pictures = src.Pictures
	dst.Backup = src.Backup
	dst.Mail = src.Mail
	dst.SIPGuard = src.SIPGuard
	dst.Alerts = src.Alerts
	dst.ThunderPhone = src.ThunderPhone
	dst.Tunnel = src.Tunnel
	dst.Texting = src.Texting
	dst.EmergencyUntil = src.EmergencyUntil
	dst.AppliedAt = src.AppliedAt
	dst.Dirty = src.Dirty
	KeepTexting(dst, src, true)
	KeepToolTokens(dst, src, true)
	// A phone's settings-file login is current-only: a rollback must not
	// bring back an old password.
	cur := map[string]store.Phone{}
	for _, p := range src.Phones {
		cur[p.MAC] = p
	}
	for i := range dst.Phones {
		c := cur[dst.Phones[i].MAC]
		dst.Phones[i].FileUser, dst.Phones[i].FilePass, dst.Phones[i].FileUsed = c.FileUser, c.FilePass, c.FileUsed
		dst.Phones[i].FileAuthOK, dst.Phones[i].AdminPassword = c.FileAuthOK, c.AdminPassword
	}
}

// configOnly returns a copy of st without what keepCurrent preserves.
func configOnly(st *store.State) *store.State {
	b, _ := json.Marshal(st)
	c := &store.State{}
	json.Unmarshal(b, c)
	keepCurrent(c, &store.State{})
	return c
}

func (v *Versions) keep() int {
	if v.Keep <= 0 {
		return 50
	}
	return v.Keep
}

func (v *Versions) files() []string {
	ents, _ := os.ReadDir(v.Dir)
	var out []string
	for _, e := range ents {
		n := strings.TrimSuffix(e.Name(), ".json")
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".json") && ValidVersionID(n) {
			out = append(out, n)
		}
	}
	sort.Strings(out) // ids start with the time
	return out
}

func (v *Versions) load(id string) (*versionFile, error) {
	if !ValidVersionID(id) {
		return nil, os.ErrNotExist
	}
	b, err := os.ReadFile(filepath.Join(v.Dir, id+".json"))
	if err != nil {
		return nil, err
	}
	var f versionFile
	if err := json.Unmarshal(b, &f); err != nil || f.State == nil {
		return nil, fmt.Errorf("version %s is damaged", id)
	}
	return &f, nil
}

// Save records st as a new version unless its configuration equals the
// latest one. It returns the version, or nil when nothing changed.
func (v *Versions) Save(st *store.State, user, note string, from *time.Time) (*Version, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := os.MkdirAll(v.Dir, 0o700); err != nil {
		return nil, err
	}
	cfg := configOnly(st)
	files := v.files()
	summary := "First saved version"
	if len(files) > 0 {
		prev, err := v.load(files[len(files)-1])
		if err == nil {
			a, _ := json.Marshal(prev.State)
			b, _ := json.Marshal(cfg)
			if bytes.Equal(a, b) {
				return nil, nil
			}
			summary = Summarize(Diff(prev.State, cfg))
		}
	}
	now := time.Now().UTC()
	// Ids sort in the order versions were saved: microseconds, kept strictly
	// increasing even if the clock steps back.
	us := now.UnixMicro()
	if len(files) > 0 {
		var last int64
		fmt.Sscanf(files[len(files)-1][:16], "%d", &last)
		if us <= last {
			us = last + 1
		}
	}
	ver := Version{ID: fmt.Sprintf("%016d-%s", us, store.NewID()[:6]), Time: now.Truncate(time.Second), User: user, Note: note, From: from, Summary: summary}
	b, err := json.Marshal(versionFile{Version: ver, State: cfg})
	if err != nil {
		return nil, err
	}
	if err := store.WriteFileAtomic(filepath.Join(v.Dir, ver.ID+".json"), b, 0o600); err != nil {
		return nil, err
	}
	files = append(files, ver.ID)
	for len(files) > v.keep() {
		os.Remove(filepath.Join(v.Dir, files[0]+".json"))
		files = files[1:]
	}
	return &ver, nil
}

// List returns the versions, newest first.
func (v *Versions) List() []Version {
	v.mu.Lock()
	defer v.mu.Unlock()
	files := v.files()
	out := make([]Version, 0, len(files))
	for i := len(files) - 1; i >= 0; i-- {
		if f, err := v.load(files[i]); err == nil {
			out = append(out, f.Version)
		}
	}
	return out
}

// ErrNoVersion means the id names no saved version.
var ErrNoVersion = errors.New("no such version")

// Get returns a version's configuration and the one saved before it (nil
// for the oldest).
func (v *Versions) Get(id string) (ver Version, st, prev *store.State, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	f, err := v.load(id)
	if err != nil {
		return ver, nil, nil, ErrNoVersion
	}
	files := v.files()
	for i, x := range files {
		if x == id && i > 0 {
			if p, err := v.load(files[i-1]); err == nil {
				prev = p.State
			}
		}
	}
	return f.Version, f.State, prev, nil
}

// Rollback returns cur with its configuration replaced by version id's.
func (v *Versions) Rollback(id string, cur *store.State) (*store.State, Version, error) {
	ver, st, _, err := v.Get(id)
	if err != nil {
		return nil, ver, err
	}
	keepCurrent(st, cur)
	return st, ver, nil
}

// ConfigOf strips st down to what versions compare.
func ConfigOf(st *store.State) *store.State { return configOnly(st) }

// KeepToolTokens copies each assistant's tool token hash, its time and its
// ThunderPhone tool ids from src into dst, so a token that was revoked stays
// revoked. An assistant src doesn't have gets none when clearMissing is set
// (a rollback). Otherwise it comes back without a token if src has other
// assistants (removed here on purpose), and keeps dst's own on a fresh box.
func KeepToolTokens(dst, src *store.State, clearMissing bool) {
	cur := map[string]store.Assistant{}
	for _, a := range src.Assistants {
		cur[a.ID] = a
	}
	for i := range dst.Assistants {
		c, ok := cur[dst.Assistants[i].ID]
		if !ok && !clearMissing {
			// A restore onto this box: an assistant that was removed here comes
			// back without its token (the admin makes a new one). On a box with
			// no assistants at all (a fresh install) the backup's token stays.
			if len(src.Assistants) > 0 {
				dst.Assistants[i].ToolTokenHash, dst.Assistants[i].ToolTokenAt = "", nil
			}
			continue
		}
		dst.Assistants[i].ToolTokenHash, dst.Assistants[i].ToolTokenAt, dst.Assistants[i].Integrations = c.ToolTokenHash, c.ToolTokenAt, c.Integrations
	}
}

// KeepTexting copies each person's cell number and texting flags from src
// into the person with the same id in dst, so an older copy of the people
// (a rollback, a restore) can't text someone who has since said no, or a
// number that changed hands. A person who isn't in src has the fields
// cleared when clearMissing is set (rollback); otherwise they stand (a
// restore onto a fresh install).
func KeepTexting(dst, src *store.State, clearMissing bool) {
	now := map[string]store.Extension{}
	for _, e := range src.Extensions {
		now[e.ID] = e
	}
	for i := range dst.Extensions {
		c, ok := now[dst.Extensions[i].ID]
		if !ok && !clearMissing {
			continue
		}
		e := &dst.Extensions[i]
		e.Cell, e.TextsAgreed, e.TextsAgreedAt, e.TextsStopped, e.TextsIntroduced = c.Cell, c.TextsAgreed, c.TextsAgreedAt, c.TextsStopped, c.TextsIntroduced
	}
}
