// Package phonesetup runs phone setup jobs on the server: sign in to a phone,
// save its old settings, point it at SipDeck, restart it and wait for it to
// register. Closing the page doesn't stop a job. A job never retries a
// password: each password is sent to a phone at most once.
package phonesetup

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/discovery"
	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/phones"
	"github.com/gorick1/Sip/internal/provision"
	"github.com/gorick1/Sip/internal/store"
)

// PBX is what jobs need from the phone system.
type PBX interface {
	Apply(ctx context.Context) (*pbx.ApplyResult, error)
	Contacts(ctx context.Context) ([]pbx.Contact, error)
}

// Request starts a setup job.
type Request struct {
	DiscoveredID string `json:"discovered_id,omitempty"`
	PhoneID      string `json:"phone_id,omitempty"`
	ExtensionID  string `json:"extension_id"`
	KeepButtons  bool   `json:"keep_buttons"`
	// Password is the phone's web password, only ever typed by the user. It is
	// never saved in the job.
	Password    string `json:"-"`
	ApplyOthers bool   `json:"apply_others,omitempty"`
	// Reset is the reset path: the phone was reset by hand and found by its
	// MAC. The job never signs in to it.
	Reset bool `json:"reset,omitempty"`
	// NoLinePassword is "go ahead without it" at the line password pause.
	NoLinePassword bool `json:"no_line_password,omitempty"`
}

// Step is one line of a job's progress. State is pending, running, done or failed.
type Step struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// Job is a setup (or put back) as the page sees it.
type Job struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // setup|putback
	PhoneID string `json:"phone_id"`
	MAC     string `json:"mac"`
	Name    string `json:"name"`
	Steps   []Step `json:"steps"`
	State   string `json:"state"` // running|waiting|done|failed|interrupted
	Need    string `json:"need"`  // ""|password|own-password|locked|apply-others|line-password|put-back-password
	Error   string `json:"error,omitempty"`
	Notice  string `json:"notice,omitempty"`
	// Was is the name the phone had on its old system; ButtonNames are the
	// labels of its buttons; Untested says this model hasn't been tried yet.
	Was         string    `json:"was,omitempty"`
	ButtonNames []string  `json:"button_names,omitempty"`
	Untested    bool      `json:"untested,omitempty"`
	Request     Request   `json:"request"`
	Updated     time.Time `json:"updated"`
}

// Step names, as the spec words them.
const (
	StepSignedIn   = "Signed in"
	StepSaved      = "Saved its old settings"
	StepPointed    = "Pointed it at SipDeck"
	StepRestarting = "Restarting, usually about 2 minutes"
	StepConnected  = "Connected"
	StepPutBack    = "Put its old settings back"
	StepWaiting    = "Waiting for the phone"
)

var (
	ErrNeedLinePassword = errors.New("The saved copy doesn't include this phone's line password. Enter it to put the phone back.")
	ErrAlreadyTried     = errors.New("SipDeck already tried that password on this phone. Enter a different one.")
	ErrNeedPassword     = errors.New("Enter the phone's password first.")
	ErrBusy             = errors.New("This phone is already being set up.")
	ErrNotRetryable     = errors.New("This job can't be run again.")
	ErrNotFound         = errors.New("not found")
)

// Manager runs and remembers jobs.
type Manager struct {
	Store *store.Store
	PBX   PBX
	Dir   string // data folder
	// Detect finds a phone's driver; nil uses phones.Detect.
	Detect func(ctx context.Context, ip string) (phones.Driver, phones.Info, error)
	// ARP maps an address to a MAC; nil uses discovery.LookupMAC.
	ARP func(ip string) string
	// CertMAC reads the MAC in a phone's certificate; nil uses phones.CertMAC.
	CertMAC func(ctx context.Context, ip string) string
	// OnApply runs after a setup applied the configuration (to save a version).
	OnApply func()
	// FileURL is where a phone of that vendor should fetch its settings.
	FileURL func(vendor string) string
	// Server is the address phones register to. Without it, a phone gets its
	// line only from its settings file.
	Server func() string
	Log    *slog.Logger

	// Timings; zero values use the defaults (5 s, 4 min, 10 min).
	Poll, ConnectWait, Ceiling time.Duration

	mu     sync.Mutex
	jobs   map[string]*Job
	order  []string
	tried  map[string]map[string]bool // mac -> hash of passwords already sent
	lines  map[string]string          // job id -> line password (memory only)
	key    []byte                     // per-install key for hashing tried passwords
	epoch  int                        // bumped when passwords are forgotten
	worked map[string]string          // job id -> the password that signed in (memory only, while waiting)
}

type fileData struct {
	Jobs  []*Job              `json:"jobs"`
	Tried map[string][]string `json:"tried,omitempty"`
	Key   string              `json:"key,omitempty"`
}

func (m *Manager) poll() time.Duration {
	if m.Poll > 0 {
		return m.Poll
	}
	return 5 * time.Second
}
func (m *Manager) connectWait() time.Duration {
	if m.ConnectWait > 0 {
		return m.ConnectWait
	}
	return 4 * time.Minute
}
func (m *Manager) ceiling() time.Duration {
	if m.Ceiling > 0 {
		return m.Ceiling
	}
	return 10 * time.Minute
}
func (m *Manager) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

func (m *Manager) file() string { return filepath.Join(m.Dir, "phone-jobs.json") }

func (m *Manager) init() {
	if m.jobs == nil {
		m.jobs, m.tried, m.lines = map[string]*Job{}, map[string]map[string]bool{}, map[string]string{}
	}
	if m.worked == nil {
		m.worked = map[string]string{}
	}
	if len(m.key) == 0 {
		m.key = make([]byte, 32)
		if _, err := rand.Read(m.key); err != nil {
			panic(err)
		}
	}
}

// Load reads saved jobs. A job that was running when SipDeck stopped is
// marked interrupted.
func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	b, err := os.ReadFile(m.file())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var fd fileData
	if err := json.Unmarshal(b, &fd); err != nil {
		return err
	}
	for _, j := range fd.Jobs {
		if j.State == "running" {
			j.State, j.Need = "interrupted", ""
			j.Error = "SipDeck restarted while this was running. Press Try again."
			for i := range j.Steps {
				if j.Steps[i].State == "running" {
					j.Steps[i].State = "pending"
				}
			}
		}
		m.jobs[j.ID] = j
		m.order = append(m.order, j.ID)
	}
	if k, err := hex.DecodeString(fd.Key); err == nil && len(k) == 32 {
		m.key = k
	} else {
		m.tried = map[string]map[string]bool{} // hashes made with a lost key mean nothing
	}
	for mac, hs := range fd.Tried {
		m.tried[mac] = map[string]bool{}
		for _, h := range hs {
			m.tried[mac][h] = true
		}
	}
	return m.persistLocked()
}

func (m *Manager) persistLocked() error {
	m.init()
	fd := fileData{Tried: map[string][]string{}, Key: hex.EncodeToString(m.key)}
	for _, id := range m.order {
		fd.Jobs = append(fd.Jobs, m.jobs[id])
	}
	for mac, hs := range m.tried {
		for h := range hs {
			fd.Tried[mac] = append(fd.Tried[mac], h)
		}
		sort.Strings(fd.Tried[mac])
	}
	b, err := json.MarshalIndent(fd, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(m.file(), b, 0o600)
}

func (m *Manager) save() {
	if err := m.persistLocked(); err != nil {
		m.log().Warn("couldn't save phone setup jobs", "err", err)
	}
}

func copyJob(j *Job) Job {
	c := *j
	c.Steps = append([]Step(nil), j.Steps...)
	return c
}

// Get returns a job (zero Job when there is none).
func (m *Manager) Get(id string) Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[id]; j != nil {
		return copyJob(j)
	}
	return Job{}
}

// List returns the jobs, newest first.
func (m *Manager) List() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.order))
	for i := len(m.order) - 1; i >= 0; i-- {
		out = append(out, copyJob(m.jobs[m.order[i]]))
	}
	return out
}

func (m *Manager) update(id string, fn func(*Job)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j := m.jobs[id]; j != nil {
		fn(j)
		j.Updated = time.Now()
		m.save()
	}
}

func (m *Manager) step(id string, i int, state string) {
	m.update(id, func(j *Job) {
		if i < len(j.Steps) {
			j.Steps[i].State = state
		}
	})
}

func newSteps(names ...string) []Step {
	out := make([]Step, len(names))
	for i, n := range names {
		out[i] = Step{Name: n, State: "pending"}
	}
	return out
}

// passHash is a keyed hash, so the saved record of tried passwords can't be
// used to guess them offline without this install's key.
func (m *Manager) passHash(mac, pass string) string {
	m.init()
	h := hmac.New(sha256.New, m.key)
	// The version goes up when a sign-in bug may have had right passwords
	// refused, so passwords recorded before the fix can be tried again.
	h.Write([]byte("v3\x00" + mac + "\x00" + pass))
	return hex.EncodeToString(h.Sum(nil))
}

func (m *Manager) wasTried(mac, pass string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	return m.tried[mac][m.passHash(mac, pass)]
}

func (m *Manager) markTried(mac, pass string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	if m.tried[mac] == nil {
		m.tried[mac] = map[string]bool{}
	}
	m.tried[mac][m.passHash(mac, pass)] = true
	m.save()
}

func (m *Manager) clearTried(mac string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tried, mac)
	m.save()
}

// ForgetPasswords clears the shared phone password, every phone's own
// password, and the record of which passwords were already tried.
func (m *Manager) ForgetPasswords() {
	m.Store.Update(false, func(st *store.State) error {
		st.PhoneAdmin = store.PhoneAdmin{}
		for i := range st.Phones {
			st.Phones[i].AdminPassword = ""
		}
		return nil
	})
	m.mu.Lock()
	m.epoch++ // a running job must not remember a password after this
	m.worked = map[string]string{}
	m.tried = map[string]map[string]bool{}
	m.lines = map[string]string{}
	m.save()
	m.mu.Unlock()
}

// Preflight is what the setup card should say before starting.
type Preflight struct {
	No911         bool // no outgoing rule dials 911
	OthersWaiting bool // other unsaved changes would go live too
}

// Check looks at the phone system before a setup starts.
func (m *Manager) Check() Preflight {
	var p Preflight
	m.Store.Read(func(st *store.State) {
		p.OthersWaiting = st.Dirty
		p.No911 = true
		for _, r := range st.OutboundRoutes {
			for _, pat := range r.Patterns {
				if store.PatternMatch(pat, "911") {
					p.No911 = false
				}
			}
		}
	})
	return p
}

// halt says why a job stopped before the end.
type halt struct{ state, need, msg string }

func failed(msg string) *halt        { return &halt{"failed", "", msg} }
func waiting(need, msg string) *halt { return &halt{"waiting", need, msg} }

const (
	msgUnreachable = "The phone didn't answer. Check that it's plugged in and connected to the network, then press Try again."
	msgTooLong     = "This took too long. Press Try again."
)

func (m *Manager) detect(ctx context.Context, ip string) (phones.Driver, phones.Info, error) {
	if m.Detect != nil {
		return m.Detect(ctx, ip)
	}
	return phones.Detect(ctx, ip)
}

// target is who a job is about.
type target struct {
	mac, ip, vendor, name, phoneID string
	ext                            store.Extension
	lineSet                        bool // the line was put on the phone itself
}

func (m *Manager) resolve(req Request) (target, error) {
	var t target
	var err error
	m.Store.Read(func(st *store.State) {
		extID := req.ExtensionID
		if req.PhoneID != "" {
			found := false
			for _, p := range st.Phones {
				if p.ID == req.PhoneID {
					found = true
					t.mac, t.ip, t.vendor, t.name, t.phoneID = p.MAC, p.IP, p.Vendor, p.Name, p.ID
					if extID == "" {
						extID = p.ExtensionID
					}
				}
			}
			if !found {
				err = ErrNotFound
			}
		} else {
			found := false
			for _, d := range st.Discovered {
				if d.ID == req.DiscoveredID {
					found = true
					t.mac, t.ip, t.vendor = d.MAC, d.IP, d.Vendor
					for _, p := range st.Phones { // already adopted under this MAC
						if p.MAC == d.MAC {
							t.phoneID, t.name = p.ID, p.Name
						}
					}
				}
			}
			if !found {
				err = ErrNotFound
			}
		}
		for _, e := range st.Extensions {
			if e.ID == extID {
				t.ext = e
			}
		}
		if err == nil && t.ext.ID == "" {
			err = &store.ValidationError{Msg: "pick whose phone this is"}
		}
		if err == nil && t.mac == "" {
			err = &store.ValidationError{Msg: "SipDeck can't see this phone's MAC address. Press Look for phones to try again. If it still can't, plug the phone into SipDeck's network with a cable and set it up there. It can go back to its own network afterwards."}
		}
		if err == nil && t.ip == "" && !req.Reset {
			err = &store.ValidationError{Msg: "this phone's address isn't known yet"}
		}
	})
	if t.name == "" {
		t.name = t.ext.Name
	}
	return t, err
}

func (m *Manager) busy(mac string) bool {
	for _, j := range m.jobs {
		if j.MAC == mac && j.State == "running" {
			return true
		}
	}
	return false
}

// Start begins a setup job.
func (m *Manager) Start(req Request) (string, error) {
	t, err := m.resolve(req)
	if err != nil {
		return "", err
	}
	req.ExtensionID = t.ext.ID
	m.mu.Lock()
	m.init()
	if m.busy(t.mac) {
		m.mu.Unlock()
		return "", ErrBusy
	}
	steps := newSteps(StepSignedIn, StepSaved, StepPointed, StepRestarting, StepConnected)
	if req.Reset {
		steps = newSteps(StepWaiting, StepConnected)
	}
	j := &Job{ID: store.NewID(), Kind: "setup", PhoneID: t.phoneID, MAC: t.mac, Name: t.name, State: "running",
		Steps: steps, Request: req, Updated: time.Now()}
	m.jobs[j.ID] = j
	m.order = append(m.order, j.ID)
	m.trim()
	m.save()
	m.mu.Unlock()
	go m.run(j.ID, req.Password)
	return j.ID, nil
}

func (m *Manager) trim() {
	for i := 0; len(m.order) > 50 && i < len(m.order); {
		id := m.order[i]
		if m.jobs[id].State == "running" {
			i++ // a running job is never dropped
			continue
		}
		delete(m.jobs, id)
		delete(m.lines, id)
		m.order = append(m.order[:i], m.order[i+1:]...)
	}
}

// PutBack restores a phone's saved settings. If the saved copy doesn't hold
// the phone line's password, linePassword is required, and nothing is sent to
// the phone without it.
func (m *Manager) PutBack(phoneID, linePassword string) (string, error) {
	t, err := m.resolve(Request{PhoneID: phoneID, ExtensionID: m.phoneExt(phoneID)})
	if err != nil {
		return "", err
	}
	saved, err := loadSaved(m.Dir, t.mac)
	if err != nil {
		return "", err
	}
	if !saved.HasLinePassword() && strings.TrimSpace(linePassword) == "" {
		return "", ErrNeedLinePassword
	}
	m.mu.Lock()
	m.init()
	if m.busy(t.mac) {
		m.mu.Unlock()
		return "", ErrBusy
	}
	j := &Job{ID: store.NewID(), Kind: "putback", PhoneID: phoneID, MAC: t.mac, Name: t.name, State: "running",
		Steps: newSteps(StepSignedIn, StepPutBack, StepRestarting), Request: Request{PhoneID: phoneID, ExtensionID: t.ext.ID}, Updated: time.Now()}
	m.jobs[j.ID] = j
	m.order = append(m.order, j.ID)
	m.lines[j.ID] = linePassword
	m.trim()
	m.save()
	m.mu.Unlock()
	go m.run(j.ID, "")
	return j.ID, nil
}

func (m *Manager) phoneExt(phoneID string) string {
	id := ""
	m.Store.Read(func(st *store.State) {
		for _, p := range st.Phones {
			if p.ID == phoneID {
				id = p.ExtensionID
			}
		}
	})
	return id
}

// Retry runs a stopped job again. When the job is waiting for a password,
// password must be new: SipDeck never sends the same password to a phone
// twice. Pressing Try again after an apply-others stop means "yes, go ahead".
func (m *Manager) Retry(id, password string) error { return m.retry(id, password, false) }

// GoAhead continues a setup that stopped to ask for the phone line's
// password, without it.
func (m *Manager) GoAhead(id string) error { return m.retry(id, "", true) }

func (m *Manager) retry(id, password string, goAhead bool) error {
	m.mu.Lock()
	m.init()
	j := m.jobs[id]
	if j == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	if j.State == "running" || m.busy(j.MAC) {
		m.mu.Unlock()
		return ErrBusy
	}
	if j.State == "done" {
		m.mu.Unlock()
		return ErrNotRetryable
	}
	typed := ""
	switch j.Need {
	case "password", "own-password":
		if password == "" {
			m.mu.Unlock()
			return ErrNeedPassword
		}
		if m.tried[j.MAC][m.passHash(j.MAC, password)] {
			m.mu.Unlock()
			return ErrAlreadyTried
		}
		typed = password
	case "put-back-password":
		if password == "" {
			m.mu.Unlock()
			return ErrNeedLinePassword
		}
		m.lines[id] = password
	case "line-password":
		switch {
		case goAhead:
			j.Request.NoLinePassword = true
		case strings.TrimSpace(password) == "":
			m.mu.Unlock()
			return ErrNeedLinePassword
		default:
			m.lines[id] = password
		}
	case "apply-others":
		j.Request.ApplyOthers = true
	default:
		typed = password
	}
	j.State, j.Need, j.Error, j.Notice = "running", "", "", ""
	for i := range j.Steps {
		j.Steps[i].State = "pending"
	}
	j.Updated = time.Now()
	m.save()
	m.mu.Unlock()
	go m.run(id, typed)
	return nil
}

func (m *Manager) run(id, typed string) {
	ctx, cancel := context.WithTimeout(context.Background(), m.ceiling())
	defer cancel()
	m.mu.Lock()
	j := copyJob(m.jobs[id])
	line := m.lines[id]
	m.mu.Unlock()
	m.mu.Lock()
	if typed == "" {
		typed = m.worked[id]
	}
	m.mu.Unlock()
	var h *halt
	if j.Kind == "putback" {
		h = m.runPutBack(ctx, j, typed, line)
	} else {
		h = m.runSetup(ctx, j, typed)
	}
	if h != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		h = failed(msgTooLong)
	}
	if h == nil || h.need != "line-password" {
		m.mu.Lock()
		delete(m.worked, id)
		m.mu.Unlock()
	}
	m.update(id, func(j *Job) {
		for i := range j.Steps {
			if j.Steps[i].State == "running" {
				j.Steps[i].State = "pending"
				if h != nil && h.state == "failed" {
					j.Steps[i].State = "failed"
				}
			}
		}
		if h == nil {
			j.State, j.Need, j.Error = "done", "", ""
			return
		}
		j.State, j.Need, j.Error = h.state, h.need, h.msg
	})
}

func (m *Manager) arp(ip string) string {
	if m.ARP != nil {
		return m.ARP(ip)
	}
	return discovery.LookupMAC(ip)
}

func (m *Manager) certMAC(ctx context.Context, ip string) string {
	if m.CertMAC != nil {
		return m.CertMAC(ctx, ip)
	}
	return phones.CertMAC(ctx, ip)
}

// trusted says whether the phone at t.ip is known to be this phone: ARP ties
// the address to the MAC, and the MAC's vendor prefix is the driver's vendor.
// Anything SipDeck already holds (the shared password, a phone's own saved
// password) goes only to such a phone. Where ARP can't tell (another network),
// it isn't trusted.
func (m *Manager) trusted(t target, vendor string) bool {
	return store.NormalizeMAC(m.arp(t.ip)) == t.mac && phones.MACMatchesVendor(t.mac, vendor)
}

// signIn makes one sign-in attempt with one password, never one that was
// already sent to this phone. A password the user typed goes to whatever is at
// the address they were shown; one SipDeck already holds goes only to a phone
// that is trusted.
func (m *Manager) signIn(ctx context.Context, t target, typed string, drv phones.Driver, trusted bool) (string, *halt) {
	mac := t.mac
	var user, pw string
	m.Store.Read(func(st *store.State) {
		user = st.PhoneAdmin.User
		pw = typed
		if pw == "" && trusted {
			for _, p := range st.Phones {
				if p.MAC == mac {
					pw = p.AdminPassword
				}
			}
			if pw == "" {
				pw = st.PhoneAdmin.Password
			}
		}
	})
	if user == "" {
		user = "admin"
	}
	if pw == "" && !trusted {
		return "", waiting("own-password", "SipDeck can't confirm that the phone at "+t.ip+" is this phone, so it hasn't tried any password it knows. Type this phone's own password to go on.")
	}
	if pw == "" {
		return "", waiting("password", "")
	}
	if m.wasTried(mac, pw) {
		return "", waiting("own-password", "This phone didn't accept the password SipDeck has, so SipDeck didn't send it again. Enter this phone's own password.")
	}
	// From here the password counts as tried unless nothing was sent.
	err := drv.SignIn(ctx, user, pw)
	switch {
	case err == nil:
		m.clearTried(mac)
		return pw, nil
	case errors.Is(err, phones.ErrUnreachable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return "", failed(msgUnreachable)
	}
	m.markTried(mac, pw)
	switch {
	case errors.Is(err, phones.ErrBadPassword):
		m.log().Warn("phone setup: the phone refused the sign-in", "mac", mac, "ip", t.ip, "reason", err.Error())
		msg := "The phone didn't accept that password. Enter this phone's own password."
		if _, code, ok := strings.Cut(err.Error(), " ("); ok {
			msg += " The phone's answer: " + strings.TrimSuffix(code, ")") + "."
		}
		return "", waiting("own-password", msg)
	case errors.Is(err, phones.ErrLocked):
		return "", waiting("locked", "The phone says it's locked after too many tries. Wait about 10 minutes, then try again.")
	}
	return "", failed("The phone gave an answer SipDeck doesn't expect, so it hasn't changed anything.")
}

// remember keeps a password that worked: as the shared one if there isn't
// one yet, otherwise as this phone's own.
func (m *Manager) remember(mac, pw string, epoch int) {
	m.mu.Lock()
	forgot := m.epoch != epoch
	m.mu.Unlock()
	if forgot {
		return
	}
	m.Store.Update(false, func(st *store.State) error {
		if st.PhoneAdmin.Password == "" {
			st.PhoneAdmin.Password = pw
			if st.PhoneAdmin.User == "" {
				st.PhoneAdmin.User = "admin"
			}
			return nil
		}
		if pw == st.PhoneAdmin.Password {
			return nil
		}
		for i := range st.Phones {
			if st.Phones[i].MAC == mac {
				st.Phones[i].AdminPassword = pw
			}
		}
		return nil
	})
}

func capsOK(c phones.Caps) bool { return c.SignIn && c.Read && c.PointAt && c.Restart }

// checkOwnMAC is for an address ARP couldn't vouch for: once signed in, the
// phone must say its own MAC, and it must be the one SipDeck found. Anything
// else stops the job before the phone is changed.
func (m *Manager) checkOwnMAC(ctx context.Context, drv phones.Driver, t target) *halt {
	if mr, ok := drv.(phones.MACReader); ok {
		if got, err := mr.PhoneMAC(ctx); err == nil && store.NormalizeMAC(got) == t.mac {
			return nil
		}
	}
	if m.certMAC(ctx, t.ip) == t.mac {
		return nil
	}
	return failed("SipDeck can't confirm this is the phone it found at " + t.ip + ". Use Set it up with a reset instead.")
}

func (m *Manager) epochNow() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.epoch
}

func (m *Manager) lineOf(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lines[id]
}

func (m *Manager) closeWindow(mac string) {
	m.Store.Update(false, func(st *store.State) error {
		provision.CloseWindow(st, mac)
		return nil
	})
}

// firstName is the name a phone had on its old system, if it says.
func firstName(vendor string, v map[string]string) string {
	keys := map[string][]string{"yealink": {"account.1.display_name", "account.1.label"}, "grandstream": {"P3"}}[vendor]
	for _, k := range keys {
		if n := strings.TrimSpace(v[k]); n != "" && !maskedValue(n) {
			return n
		}
	}
	return ""
}

func (m *Manager) applied(ctx context.Context) error {
	if _, err := m.PBX.Apply(ctx); err != nil {
		return err
	}
	if m.OnApply != nil {
		m.OnApply()
	}
	return nil
}

func (m *Manager) runSetup(ctx context.Context, j Job, typed string) (h *halt) {
	if j.Request.Reset {
		return m.runReset(ctx, j)
	}
	id, req := j.ID, j.Request
	t, err := m.resolve(req)
	if err != nil {
		return failed("This phone or person isn't in SipDeck any more.")
	}
	epoch := m.epochNow()
	// Setup applies only this phone's own changes: if others are waiting,
	// ask before anything is touched.
	if !req.ApplyOthers && m.Check().OthersWaiting {
		return waiting("apply-others", "Your other unsaved changes will go live too.")
	}

	m.step(id, 0, "running")
	drv, info, err := m.detect(ctx, t.ip)
	if err != nil {
		if errors.Is(err, phones.ErrUnreachable) {
			return failed(msgUnreachable)
		}
		return failed("SipDeck couldn't tell what kind of phone this is, so it hasn't changed anything.")
	}
	vendor := info.Vendor
	if vendor == "" {
		vendor = t.vendor
	}
	if !drv.Caps().Tested {
		m.update(id, func(j *Job) { j.Untested = true })
	}
	if !capsOK(drv.Caps()) {
		return failed(msgNeedsReset)
	}
	trusted := m.trusted(t, vendor)
	pw, hl := m.signIn(ctx, t, typed, drv, trusted)
	if hl != nil {
		return hl
	}
	m.remember(t.mac, pw, epoch)
	m.mu.Lock()
	m.worked[id] = pw
	m.mu.Unlock()
	if !trusted {
		if h := m.checkOwnMAC(ctx, drv, t); h != nil {
			return h
		}
	}
	m.step(id, 0, "done")

	// Save the old settings before anything is changed.
	m.step(id, 1, "running")
	vals, err := drv.Read(ctx)
	if err != nil {
		return failed("SipDeck couldn't read this phone's settings, so it hasn't changed anything. Details: " + err.Error() + ".")
	}
	if !hasData(vals) {
		return failed("The phone gave back empty settings, so SipDeck hasn't changed anything.")
	}
	saved := Saved{MAC: t.mac, Vendor: vendor, Model: info.Model, SavedAt: time.Now().UTC(), Values: vals}
	if err := saveOriginal(m.Dir, saved); err != nil {
		return failed("SipDeck couldn't save the phone's old settings, so it hasn't changed anything.")
	}
	was := firstName(vendor, vals)
	var notes []string
	var keys []store.Key
	var names []string
	if drv.Caps().Buttons {
		if bs, err := drv.Buttons(ctx); err != nil {
			if req.KeepButtons {
				notes = append(notes, "SipDeck couldn't read this phone's buttons, so they start fresh.")
			}
		} else {
			for _, b := range bs {
				if l := strings.TrimSpace(b.Label); l != "" && b.Type != "" && b.Type != "0" {
					names = append(names, l)
				}
			}
			if req.KeepButtons {
				var ha []store.HAAction
				m.Store.Read(func(st *store.State) { ha = append(ha, st.HAActions...) })
				var lost []string
				keys, lost = ImportButtons(vendor, bs, ha)
				if len(lost) > 0 {
					notes = append(notes, "These buttons couldn't be carried over: "+strings.Join(lost, ", ")+".")
				}
			}
		}
	} else if req.KeepButtons {
		notes = append(notes, "SipDeck can't read this phone's buttons yet, so they start fresh.")
	}
	m.update(id, func(j *Job) { j.Was, j.ButtonNames = was, names })
	m.step(id, 1, "done")

	// The saved copy can't hold the phone line's password: ask before the
	// phone is touched. The password stays in memory only.
	if first, err := loadSaved(m.Dir, t.mac); err == nil && !first.HasLinePassword() && m.lineOf(id) != "" {
		// Keep what was typed in the saved copy (0600, never shown), so a later
		// put back has it.
		if err := saveLinePassword(m.Dir, t.mac, m.lineOf(id)); err != nil {
			return failed("SipDeck couldn't save the line password, so it hasn't changed the phone.")
		}
	} else if err == nil && !first.HasLinePassword() && m.lineOf(id) == "" {
		if !req.NoLinePassword {
			if len(notes) > 0 {
				m.update(id, func(j *Job) { j.Notice = strings.Join(notes, " ") })
			}
			return waiting("line-password", "This phone doesn't let SipDeck save its line password. If you put the phone back later you'll need it. Enter it now, or go ahead without it.")
		}
		notes = append(notes, "SipDeck doesn't have this phone's line password. If you put the phone back later, you'll need to enter it.")
	}
	if len(notes) > 0 {
		m.update(id, func(j *Job) { j.Notice = strings.Join(notes, " ") })
	}

	// The phone's own entry, then the normal apply.
	m.step(id, 2, "running")
	if err := m.adopt(req, t, vendor, info.Model, keys); err != nil {
		return failed("SipDeck couldn't save this phone's entry: " + plain(err))
	}
	m.remember(t.mac, pw, epoch)
	m.Store.Read(func(st *store.State) {
		for _, p := range st.Phones {
			if p.MAC == t.mac {
				m.update(id, func(j *Job) { j.PhoneID, j.Request.PhoneID = p.ID, p.ID })
			}
		}
	})
	if err := m.applied(ctx); err != nil {
		return failed("SipDeck couldn't apply the changes: " + plain(err))
	}
	var lg phoneLogin
	var fileAuthOK bool
	m.Store.Update(false, func(st *store.State) error {
		provision.EnsureLogin(st, t.mac)
		for _, p := range st.Phones {
			if p.MAC == t.mac {
				lg, fileAuthOK = phoneLogin{p.FileUser, p.FilePass}, p.FileAuthOK
			}
		}
		return nil
	})
	// A setup window is only for a phone that can't be given its own login to
	// fetch with. It goes away again if anything fails.
	if vendor == "grandstream" && !fileAuthOK {
		if !trusted {
			return failed("SipDeck can't confirm that the phone at " + t.ip + " is this phone, so it hasn't changed it.")
		}
		m.Store.Update(false, func(st *store.State) error {
			provision.OpenWindow(st, t.mac, t.ip, time.Now())
			return nil
		})
		defer func() {
			if h != nil {
				m.closeWindow(t.mac)
			}
		}()
	}
	before := m.registrations(ctx)
	pointedAt := time.Now()
	var notConfirmed error
	err = drv.PointAt(ctx, phones.Target{URL: m.FileURL(vendor), User: lg.user, Pass: lg.pass})
	switch {
	case err == nil:
		if vendor == "grandstream" {
			m.Store.Update(false, func(st *store.State) error {
				for i := range st.Phones {
					if st.Phones[i].MAC == t.mac {
						st.Phones[i].FileAuthOK = true
					}
				}
				return nil
			})
		}
	case errors.Is(err, phones.ErrNotConfirmed):
		notConfirmed = err
	default:
		m.log().Warn("phone setup: the phone's new settings address wasn't accepted", "mac", t.mac, "ip", t.ip, "reason", err.Error())
		ok, left := m.revert(ctx, drv, saved)
		switch {
		case errors.Is(err, phones.ErrRefused):
			return failed("The phone refused its new settings address." + revertNote(ok, left) + " Details: " + err.Error() + ".")
		case strings.Contains(err.Error(), "reset path"):
			return failed(msgNeedsReset + revertNote(ok, left))
		case errors.Is(err, phones.ErrUnreachable), errors.Is(err, phones.ErrNotSignedIn):
			return failed(msgUnreachable)
		}
		return failed("The phone didn't keep its new settings address." + revertNote(ok, left) + " Details: " + err.Error() + ".")
	}
	// Where the phone allows it, its line is put on it now rather than left to
	// the file. If that fails the file can still bring it.
	var lineErr error
	if ls, ok := drv.(phones.LineSetter); ok && notConfirmed == nil && m.Server != nil {
		if line := m.line(t.mac); line != nil {
			if lineErr = ls.SetLine(ctx, line); lineErr != nil {
				m.log().Warn("phone setup: the phone didn't take its line", "mac", t.mac, "ip", t.ip, "reason", lineErr.Error())
			}
			t.lineSet = lineErr == nil
		}
	}
	defer func() {
		if h != nil && lineErr != nil {
			h.msg += " It also didn't take its line settings. Details: " + lineErr.Error() + "."
		}
	}()
	m.step(id, 2, "done")

	// Restart (a phone that already restarted on its own is not restarted again).
	m.step(id, 3, "running")
	if notConfirmed == nil {
		if err := drv.Restart(ctx); err != nil {
			// Phones also fetch as soon as they get the address, so it may
			// connect without a restart. Give that a shorter wait.
			m.log().Warn("phone setup: the phone wouldn't restart", "mac", t.mac, "ip", t.ip, "reason", err.Error())
			if m.waitConnected(ctx, id, t, pointedAt, false, 3, before, min(m.connectWait(), time.Minute)) == nil {
				return nil
			}
			return failed("The phone has its new settings address but wouldn't restart. Unplug it, plug it back in, wait until it's ready, then press Try again. Details: " + err.Error() + ".")
		}
	}
	restartedAt := time.Now()
	return m.waitConnected(ctx, id, t, restartedAt, notConfirmed != nil, 3, before, m.connectWait())
}

// registrations are the ones Asterisk holds now, by pbx.Contact.Reg.
func (m *Manager) registrations(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if cs, err := m.PBX.Contacts(ctx); err == nil {
		for _, c := range cs {
			if c.Reg != "" {
				out[c.Reg] = true
			}
		}
	}
	return out
}

// line is what to put on the phone for its line, or nil if it isn't known.
func (m *Manager) line(mac string) (out map[string]string) {
	server := m.Server()
	if server == "" {
		return nil
	}
	m.Store.Read(func(st *store.State) {
		for _, p := range st.Phones {
			if p.MAC != mac || p.Vendor != "grandstream" {
				continue
			}
			if in, ok := provision.BuildInput(st, p, server); ok {
				out = provision.GrandstreamLine(in)
			}
		}
	})
	return out
}

const msgNotFetched = "The phone is connected, but it hasn't fetched its settings file. Later changes in SipDeck may not reach it until it does."

const msgNeedsReset = "This phone needs a reset. Use Set it up with a reset below."

// waitConnected waits for the phone's first settings fetch after restartedAt
// (which ends the step at fetchStep), then for Asterisk to hold a contact for
// the extension at the phone's own address (which ends the step after it).
// A registration already there before setup doesn't count: Asterisk keeps one
// for up to an hour after the phone has gone to another phone system.
// A phone that was given its line directly can connect without fetching: it is
// then done after a short extra wait, with a note.
func (m *Manager) waitConnected(ctx context.Context, id string, t target, restartedAt time.Time, needOwnFile bool, fetchStep int, before map[string]bool, wait time.Duration) *halt {
	deadline := time.Now().Add(wait)
	fetchedAfter := false
	var upSince time.Time
	for {
		var fetched time.Time
		var used bool
		var phoneIP string
		m.Store.Read(func(st *store.State) {
			for _, p := range st.Phones {
				if p.MAC == t.mac {
					used, phoneIP = p.FileUsed, p.IP
					if p.LastProvisioned != nil {
						fetched = *p.LastProvisioned
					}
				}
			}
		})
		if !fetchedAfter && fetched.After(restartedAt) && (!needOwnFile || used) {
			fetchedAfter = true
			m.step(id, fetchStep, "done")
			m.step(id, fetchStep+1, "running")
		}
		if t.lineSet && !fetchedAfter {
			phoneIP = t.ip
		}
		if fetchedAfter || t.lineSet {
			if cs, err := m.PBX.Contacts(ctx); err == nil {
				for _, c := range cs {
					if c.Endpoint == t.ext.Number && pbx.ContactUp(c.Status) && c.IP != "" && c.IP == phoneIP && !before[c.Reg] {
						if !fetchedAfter {
							if upSince.IsZero() {
								upSince = time.Now()
							}
							if time.Since(upSince) < min(wait/4, 45*time.Second) {
								break
							}
							m.step(id, fetchStep, "done")
							m.update(id, func(j *Job) { j.Notice = strings.TrimSpace(j.Notice + " " + msgNotFetched) })
						}
						m.step(id, fetchStep+1, "done")
						return nil
					}
				}
			}
		}
		if time.Now().After(deadline) {
			if !fetchedAfter {
				if needOwnFile && !used {
					return failed("The phone didn't confirm its new settings address.")
				}
				if t.lineSet {
					return failed("The phone took its line settings, but after restarting it hasn't connected or fetched its settings file. Check it's plugged into the network, then press Try again.")
				}
				return failed("The phone restarted but hasn't fetched its settings. Check it's plugged into the network, then press Try again.")
			}
			return failed("The phone restarted but hasn't connected. Check it's plugged into the network, then press Try again.")
		}
		select {
		case <-ctx.Done():
			return failed(msgTooLong)
		case <-time.After(m.poll()):
		}
	}
}

// runReset is the reset path: the phone was reset by hand and asked for its
// settings, so there is nothing to sign in to. It is adopted under its MAC and
// person, its address gets a setup window, and the job waits for it.
func (m *Manager) runReset(ctx context.Context, j Job) *halt {
	id, req := j.ID, j.Request
	t, err := m.resolve(req)
	if err != nil {
		return failed("This phone or person isn't in SipDeck any more.")
	}
	if !req.ApplyOthers && m.Check().OthersWaiting {
		return waiting("apply-others", "Your other unsaved changes will go live too.")
	}
	vendor := t.vendor
	if vendor != "yealink" && vendor != "grandstream" {
		return failed("SipDeck can't set up this kind of phone with a reset yet. Point it at SipDeck by hand.")
	}
	model := ""
	m.Store.Read(func(st *store.State) {
		for _, d := range st.Discovered {
			if d.ID == req.DiscoveredID {
				model = d.Model
			}
		}
	})
	m.step(id, 0, "running")
	// Only an address ARP ties to this MAC is used. Otherwise the phone is
	// adopted without an address and the window admits only what ARP vouches for.
	if t.ip != "" && store.NormalizeMAC(m.arp(t.ip)) != t.mac {
		t.ip = ""
	}
	if err := m.adopt(req, t, vendor, model, nil); err != nil {
		return failed("SipDeck couldn't save this phone's entry: " + plain(err))
	}
	m.Store.Read(func(st *store.State) {
		for _, p := range st.Phones {
			if p.MAC == t.mac {
				m.update(id, func(j *Job) { j.PhoneID, j.Request.PhoneID = p.ID, p.ID })
			}
		}
	})
	if err := m.applied(ctx); err != nil {
		return failed("SipDeck couldn't apply the changes: " + plain(err))
	}
	before := m.registrations(ctx)
	startedAt := time.Now()
	m.Store.Update(false, func(st *store.State) error {
		provision.OpenWindow(st, t.mac, t.ip, startedAt) // ARP covers a changed address
		return nil
	})
	if h := m.waitConnected(ctx, id, t, startedAt, false, 0, before, m.connectWait()); h != nil {
		m.closeWindow(t.mac)
		return h
	}
	return nil
}

type phoneLogin struct{ user, pass string }

func revertNote(ok bool, left []string) string {
	out := " SipDeck couldn't put the old settings address back; use Put it back."
	if ok {
		out = " SipDeck put the phone's old settings address back."
	}
	if len(left) > 0 {
		out += " It couldn't restore: " + strings.Join(left, ", ") + "."
	}
	return out
}

func plain(err error) string {
	var ve *store.ValidationError
	if errors.As(err, &ve) {
		return ve.Msg
	}
	return "something went wrong."
}

// touched are the settings PointAt writes, by vendor.
var touched = map[string][]string{
	"yealink":     {"static.auto_provision.server.url", "static.auto_provision.server.username", "static.auto_provision.server.password"},
	"grandstream": {"P237", "P212", "P1360", "P1361"},
}

// friendly says in plain words which setting a phone key is.
func friendly(k string) string {
	l := strings.ToLower(k)
	switch {
	case strings.Contains(l, "user"), k == "P1360":
		return "the settings login name"
	case strings.Contains(l, "pass"), k == "P1361":
		return "the settings login password"
	case k == "P212":
		return "how it fetches settings"
	}
	return "the settings address"
}

// revert puts back only the settings PointAt may have changed, and only those
// the saved copy holds a real value for (a blank or hidden value isn't known,
// so it is left alone and reported).
func (m *Manager) revert(ctx context.Context, drv phones.Driver, s Saved) (ok bool, notRestored []string) {
	vals := map[string]string{}
	seen := map[string]bool{}
	for _, k := range touched[s.Vendor] {
		v := s.Values[k]
		if maskedValue(v) {
			if f := friendly(k); !seen[f] {
				seen[f] = true
				notRestored = append(notRestored, f)
			}
			continue
		}
		vals[k] = v
	}
	if len(vals) == 0 {
		return false, notRestored
	}
	return drv.Write(ctx, vals) == nil, notRestored
}

// adopt creates or updates the phone's own entry and marks changes waiting.
func (m *Manager) adopt(req Request, t target, vendor, model string, keys []store.Key) error {
	return m.Store.Update(true, func(st *store.State) error {
		idx := -1
		for i := range st.Phones {
			if st.Phones[i].MAC == t.mac {
				idx = i
			}
		}
		if idx < 0 {
			st.Phones = append(st.Phones, store.Phone{ID: store.NewID(), Name: t.name, MAC: t.mac, Vendor: vendor, Model: model, IP: t.ip})
			idx = len(st.Phones) - 1
			for i, d := range st.Discovered {
				if d.MAC == t.mac {
					st.Discovered = append(st.Discovered[:i], st.Discovered[i+1:]...)
					break
				}
			}
		}
		p := &st.Phones[idx]
		p.ExtensionID = t.ext.ID
		if p.Model == "" {
			p.Model = model
		}
		if p.Vendor == "" || p.Vendor == "generic" {
			p.Vendor = vendor
		}
		if req.KeepButtons && len(keys) > 0 {
			p.KeyOverrides = keys
		}
		return nil
	})
}

// passwordLike says a phone key holds a password: by its name, or one of the
// Grandstream codes for them.
func passwordLike(k string) bool {
	l := strings.ToLower(k)
	if strings.Contains(l, "pass") || strings.Contains(l, "pwd") || strings.Contains(l, "secret") {
		return true
	}
	switch k {
	case "P2", "P196", "P34", "P1361":
		return true
	}
	return false
}

func (m *Manager) runPutBack(ctx context.Context, j Job, typed, linePass string) *halt {
	id := j.ID
	t, err := m.resolve(Request{PhoneID: j.Request.PhoneID, ExtensionID: j.Request.ExtensionID})
	if err != nil {
		return failed("This phone isn't in SipDeck any more.")
	}
	saved, err := loadSaved(m.Dir, t.mac)
	if err != nil {
		return failed(ErrNoSavedCopy.Error() + ".")
	}
	if !saved.HasLinePassword() && strings.TrimSpace(linePass) == "" {
		return waiting("put-back-password", ErrNeedLinePassword.Error())
	}
	epoch := m.epochNow()
	m.step(id, 0, "running")
	drv, info, err := m.detect(ctx, t.ip)
	if err != nil {
		if errors.Is(err, phones.ErrUnreachable) {
			return failed(msgUnreachable)
		}
		return failed("SipDeck couldn't tell what kind of phone this is, so it hasn't changed anything.")
	}
	if !drv.Caps().SignIn || !drv.Caps().PutBack {
		return failed("SipDeck can't put this phone back from here. Reset the phone from its own menu instead.")
	}
	vendor := info.Vendor
	if vendor == "" {
		vendor = t.vendor
	}
	pw, h := m.signIn(ctx, t, typed, drv, m.trusted(t, vendor))
	if h != nil {
		return h
	}
	m.remember(t.mac, pw, epoch)
	if !m.trusted(t, vendor) {
		if h := m.checkOwnMAC(ctx, drv, t); h != nil {
			return h
		}
	}
	m.step(id, 0, "done")
	m.step(id, 1, "running")
	vals := map[string]string{}
	for k, v := range saved.Values {
		// A hidden or blank password in the saved copy is not the password:
		// writing it would wipe the real one.
		if passwordLike(k) && maskedValue(v) {
			continue
		}
		vals[k] = v
	}
	if k := linePasswordKey(saved.Vendor); k != "" && strings.TrimSpace(linePass) != "" {
		vals[k] = linePass
	}
	if err := drv.Write(ctx, vals); err != nil {
		return failed("The phone didn't take its old settings back. SipDeck hasn't changed anything else.")
	}
	m.closeWindow(t.mac)
	m.step(id, 1, "done")
	m.step(id, 2, "running")
	if drv.Caps().Restart {
		if err := drv.Restart(ctx); err != nil {
			return failed("The old settings are back, but the phone wouldn't restart. Unplug it to restart it.")
		}
	}
	m.step(id, 2, "done")
	m.mu.Lock()
	delete(m.lines, id)
	m.mu.Unlock()
	return nil
}

// SavedInfo says whether a phone has a saved copy, and whether putting it
// back would need the line password typed in.
func (m *Manager) SavedInfo(phoneID string) (has, needsLinePassword bool) {
	t, err := m.resolve(Request{PhoneID: phoneID, ExtensionID: m.phoneExt(phoneID)})
	if err != nil {
		return false, false
	}
	s, err := loadSaved(m.Dir, t.mac)
	if err != nil {
		return false, false
	}
	return true, !s.HasLinePassword()
}
