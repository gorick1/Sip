package phonesetup

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/phones"
	"github.com/gorick1/Sip/internal/store"
)

const (
	discID   = "d1d1d1d1d1d1d1d1"
	phoneID  = "a1a1a1a1a1a1a1a1"
	testMAC  = "805ec0112233"
	testIP   = "192.0.2.10"
	rightPW  = "RightPassword11"
	sharedPW = "SharedPassword22"
)

// fakeDriver is a pretend phone that counts what it is asked to do.
type fakeDriver struct {
	mu          sync.Mutex
	caps        phones.Caps
	signIns     int
	reads       int
	pointAts    int
	writes      []map[string]string
	restarts    int
	readErr     error
	readVals    map[string]string
	pointAtErr  error
	onPointAt   func()
	block       chan struct{}
	signInTried []string
	signErr     error
	restartErr  error
	onRestart   func()
	mac         string
}

func (f *fakeDriver) PhoneMAC(context.Context) (string, error) {
	if f.mac == "" {
		return "", phones.ErrUnexpected
	}
	return f.mac, nil
}

func (f *fakeDriver) Caps() phones.Caps { return f.caps }
func (f *fakeDriver) Identify(context.Context) (phones.Info, error) {
	return phones.Info{Vendor: "yealink", Model: "T48S"}, nil
}
func (f *fakeDriver) SignIn(ctx context.Context, user, pass string) error {
	f.mu.Lock()
	f.signIns++
	f.signInTried = append(f.signInTried, pass)
	b := f.block
	f.mu.Unlock()
	if b != nil {
		select {
		case <-b:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.signErr != nil {
		return f.signErr
	}
	if pass != rightPW {
		return phones.ErrBadPassword
	}
	return nil
}
func (f *fakeDriver) Read(context.Context) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.readVals, f.readErr
}
func (f *fakeDriver) PointAt(context.Context, phones.Target) error {
	f.mu.Lock()
	f.pointAts++
	cb, err := f.onPointAt, f.pointAtErr
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
	return err
}
func (f *fakeDriver) Restart(context.Context) error {
	f.mu.Lock()
	f.restarts++
	cb, err := f.onRestart, f.restartErr
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
	return err
}
func (f *fakeDriver) Write(_ context.Context, v map[string]string) error {
	f.mu.Lock()
	f.writes = append(f.writes, v)
	f.mu.Unlock()
	return nil
}
func (f *fakeDriver) Buttons(context.Context) ([]phones.Button, error) { return nil, nil }

func (f *fakeDriver) count() (signIns, pointAts, writes int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.signIns, f.pointAts, len(f.writes)
}

// fakePBX registers the extension.
type fakePBX struct{ st *store.Store }

func (fakePBX) Apply(context.Context) (*pbx.ApplyResult, error) { return &pbx.ApplyResult{}, nil }
func (f fakePBX) Contacts(context.Context) ([]pbx.Contact, error) {
	return []pbx.Contact{{Endpoint: "100", Status: "Avail", IP: testIP}}, nil
}

// fetches makes the phone fetch its file shortly after it is restarted.
func fetches(st *store.Store) func() {
	return func() {
		go func() {
			time.Sleep(15 * time.Millisecond)
			st.Update(false, func(s *store.State) error {
				now := time.Now()
				for i := range s.Phones {
					s.Phones[i].LastProvisioned = &now
				}
				return nil
			})
		}()
	}
}

type rig struct {
	t   *testing.T
	m   *Manager
	st  *store.Store
	drv *fakeDriver
	dir string
	ext store.Extension
}

func newRig(t *testing.T, tested bool) *rig {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ext := store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 1}
	if err := st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions, ext)
		s.Discovered = append(s.Discovered, store.Discovered{ID: discID, MAC: testMAC, IP: testIP, Vendor: "yealink", Model: "T48S"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	drv := &fakeDriver{caps: phones.Caps{SignIn: true, Read: true, PointAt: true, Restart: true, PutBack: true, Tested: tested},
		readVals: map[string]string{"static.auto_provision.server.url": "http://old.example", "linekey.1.type": "16"}}
	drv.onRestart = fetches(st)
	r := &rig{t: t, st: st, drv: drv, dir: dir, ext: ext}
	r.m = r.manager()
	return r
}

func (r *rig) manager() *Manager {
	return &Manager{Store: r.st, PBX: fakePBX{r.st}, Dir: r.dir, Log: slog.New(slog.DiscardHandler),
		Detect: func(context.Context, string) (phones.Driver, phones.Info, error) {
			return r.drv, phones.Info{Vendor: "yealink", Model: "T48S"}, nil
		},
		ARP:     func(ip string) string { return map[bool]string{true: testMAC, false: ""}[ip == testIP] },
		FileURL: func(string) string { return "http://192.0.2.1:8088" },
		Poll:    5 * time.Millisecond, ConnectWait: time.Second, Ceiling: 5 * time.Second}
}

func (r *rig) wait(id string, cond func(Job) bool) Job {
	r.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if j := r.m.Get(id); cond(j) {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	j := r.m.Get(id)
	r.t.Fatalf("job never got there: %+v", j)
	return j
}

func state(s string) func(Job) bool { return func(j Job) bool { return j.State == s } }

func (r *rig) setShared(pw string) {
	r.st.Update(false, func(s *store.State) error { s.PhoneAdmin = store.PhoneAdmin{User: "admin", Password: pw}; return nil })
}

func TestJobOneTryPerPassword(t *testing.T) {
	r := newRig(t, true)
	r.setShared(sharedPW)
	id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID})
	if err != nil {
		t.Fatal(err)
	}
	j := r.wait(id, state("waiting"))
	if j.Need != "own-password" {
		t.Fatalf("need %q", j.Need)
	}
	if n, p, _ := r.drv.count(); n != 1 || p != 0 {
		t.Fatalf("%d sign-ins, %d point-ats", n, p)
	}
	// The same password again is refused without asking the phone.
	if err := r.m.Retry(id, sharedPW); !errors.Is(err, ErrAlreadyTried) {
		t.Fatalf("retry with the same password: %v", err)
	}
	if err := r.m.Retry(id, ""); !errors.Is(err, ErrNeedPassword) {
		t.Fatalf("retry with no password: %v", err)
	}
	// Another job for the same phone doesn't try it again either.
	id2, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID})
	if err != nil {
		t.Fatal(err)
	}
	r.wait(id2, state("waiting"))
	if n, _, _ := r.drv.count(); n != 1 {
		t.Fatalf("the refused password was sent again: %d sign-ins", n)
	}
	// A different password gets exactly one more try.
	if err := r.m.GoAhead(id); err == nil {
		t.Fatal("go ahead only applies to the line password pause")
	}
	if err := r.m.Retry(id, rightPW); err != nil {
		t.Fatal(err)
	}
	j = r.wait(id, state("waiting"))
	if j.Need != "line-password" {
		t.Fatalf("need %q, want the line password pause", j.Need)
	}
	if n, p, _ := r.drv.count(); n != 2 || p != 0 {
		t.Fatalf("%d sign-ins, %d point-ats before the pause is answered", n, p)
	}
	if err := r.m.GoAhead(id); err != nil {
		t.Fatal(err)
	}
	r.wait(id, state("done"))
	if n, _, _ := r.drv.count(); n != 3 {
		t.Fatalf("%d sign-ins, want 2", n)
	}
}

func TestRestartMarksInterrupted(t *testing.T) {
	r := newRig(t, true)
	r.drv.block = make(chan struct{})
	r.setShared(rightPW)
	id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID})
	if err != nil {
		t.Fatal(err)
	}
	r.wait(id, func(j Job) bool { return j.State == "running" && j.Steps[0].State == "running" })
	// SipDeck restarts: a new manager reads what the old one saved.
	m2 := r.manager()
	if err := m2.Load(); err != nil {
		t.Fatal(err)
	}
	j := m2.Get(id)
	if j.State != "interrupted" {
		t.Fatalf("state %q after a restart", j.State)
	}
	if fi, err := os.Stat(filepath.Join(r.dir, "phone-jobs.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("job file: %v %v", fi, err)
	}
	close(r.drv.block)
	r.wait(id, func(j Job) bool { return j.State != "running" }) // let it finish before the folder goes
}

func writeSaved(t *testing.T, dir string, values map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "phone-saved"), 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"mac": testMAC, "vendor": "yealink", "values": values})
	if err := os.WriteFile(SavedPath(dir, testMAC), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPutBackNeedsLinePassword(t *testing.T) {
	for name, vals := range map[string]map[string]string{
		"missing": {"static.auto_provision.server.url": "http://old.example"},
		"blank":   {"account.1.password": "", "static.auto_provision.server.url": "http://old.example"},
		"masked":  {"account.1.password": "••••••••", "static.auto_provision.server.url": "http://old.example"},
		"stars":   {"account.1.password": "********", "static.auto_provision.server.url": "http://old.example"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			r.setShared(rightPW)
			r.st.Update(false, func(s *store.State) error {
				s.Phones = append(s.Phones, store.Phone{ID: phoneID, MAC: testMAC, Vendor: "yealink", IP: testIP, ExtensionID: r.ext.ID})
				return nil
			})
			writeSaved(t, r.dir, vals)
			detects := 0
			base := r.m.Detect
			r.m.Detect = func(ctx context.Context, ip string) (phones.Driver, phones.Info, error) {
				detects++
				return base(ctx, ip)
			}
			if _, err := r.m.PutBack(phoneID, ""); !errors.Is(err, ErrNeedLinePassword) {
				t.Fatalf("got %v", err)
			}
			if n, _, w := r.drv.count(); n != 0 || w != 0 || detects != 0 {
				t.Fatalf("the phone was touched: %d sign-ins, %d writes, %d detects", n, w, detects)
			}
			// With the password it goes ahead and carries it.
			id, err := r.m.PutBack(phoneID, "LinePass12345")
			if err != nil {
				t.Fatal(err)
			}
			r.wait(id, state("done"))
			_, _, w := r.drv.count()
			if w != 1 || r.drv.writes[0]["account.1.password"] != "LinePass12345" {
				t.Fatalf("writes: %v", r.drv.writes)
			}
		})
	}
}

func TestNotTestedSavesFirst(t *testing.T) {
	run := func(name string, setup func(r *rig), wantPointAt bool) {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, false)
			r.setShared(rightPW)
			setup(r)
			sawSaved := false
			r.drv.onPointAt = func() {
				if fi, err := os.Stat(SavedPath(r.dir, testMAC)); err == nil && fi.Size() > 0 {
					sawSaved = true
				}
			}
			id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, NoLinePassword: true})
			if err != nil {
				t.Fatal(err)
			}
			j := r.wait(id, func(j Job) bool { return j.State == "done" || j.State == "failed" || j.State == "waiting" })
			_, p, _ := r.drv.count()
			if wantPointAt {
				if j.State != "done" || p != 1 || !sawSaved {
					t.Fatalf("state %s, %d point-ats, saved first: %v", j.State, p, sawSaved)
				}
				return
			}
			if p != 0 || j.State == "done" {
				t.Fatalf("state %s, %d point-ats: the phone was changed without a saved copy", j.State, p)
			}
		})
	}
	run("read fails", func(r *rig) { r.drv.readErr = phones.ErrNotSignedIn }, false)
	run("read is all blank", func(r *rig) { r.drv.readVals = map[string]string{"P237": "", "P64": ""} }, false)
	run("empty read", func(r *rig) { r.drv.readVals = map[string]string{} }, false)
	run("copy can't be saved", func(r *rig) { os.WriteFile(filepath.Join(r.dir, "phone-saved"), []byte("x"), 0o600) }, false)
	run("saved, then changed", func(r *rig) {}, true)
}

// A request nobody vouched for must not send the shared password anywhere:
// when ARP can't tie the address to the MAC, the job asks for this phone's own
// password and shows the address, and opens no setup window.
func TestUntiedAddressGetsNoSharedPassword(t *testing.T) {
	r := newRig(t, true)
	r.setShared(rightPW)
	r.m.ARP = func(string) string { return "" } // another network: ARP can't tell
	id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID})
	if err != nil {
		t.Fatal(err)
	}
	j := r.wait(id, state("waiting"))
	if j.Need != "own-password" || !strings.Contains(j.Error, testIP) {
		t.Fatalf("need %q, error %q", j.Need, j.Error)
	}
	if n, p, w := r.drv.count(); n != 0 || p != 0 || w != 0 {
		t.Fatalf("the phone was touched: %d sign-ins", n)
	}
	r.st.Read(func(s *store.State) {
		if len(s.SetupWindows) != 0 {
			t.Fatal("a setup window was opened")
		}
	})
	// A different phone behind the address (ARP says another MAC) is no better.
	r.m.ARP = func(string) string { return "805ec0999999" }
	id2, _ := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID})
	r.wait(id2, state("waiting"))
	if n, _, _ := r.drv.count(); n != 0 {
		t.Fatal("the shared password went to an address ARP ties to another MAC")
	}
}

// Any answer other than success counts as a try: after an answer SipDeck
// doesn't understand, the same password is not sent again.
func TestUnexpectedAnswerCountsAsTried(t *testing.T) {
	r := newRig(t, true)
	r.drv.signErr = phones.ErrUnexpected
	id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, Password: rightPW})
	if err != nil {
		t.Fatal(err)
	}
	r.wait(id, state("failed"))
	if n, _, _ := r.drv.count(); n != 1 {
		t.Fatalf("%d sign-ins", n)
	}
	r.drv.signErr = nil
	if err := r.m.Retry(id, rightPW); err != nil && !errors.Is(err, ErrAlreadyTried) {
		t.Fatal(err)
	}
	r.wait(id, func(j Job) bool { return j.State != "running" })
	if n, _, _ := r.drv.count(); n != 1 {
		t.Fatalf("the same password was sent again: %d sign-ins", n)
	}
}

// Put back never writes a hidden or blank password over a real one.
func TestPutBackDropsHiddenPasswords(t *testing.T) {
	r := newRig(t, true)
	r.setShared(rightPW)
	r.st.Update(false, func(s *store.State) error {
		s.Phones = append(s.Phones, store.Phone{ID: phoneID, MAC: testMAC, Vendor: "yealink", IP: testIP, ExtensionID: r.ext.ID})
		return nil
	})
	writeSaved(t, r.dir, map[string]string{
		"static.auto_provision.server.url": "http://old.example",
		"account.1.password":               "",
		"static.security.user_password":    "********",
		"account.2.auth_pwd":               "••••",
		"some.shared_secret":               "",
		"account.1.label":                  "",
	})
	id, err := r.m.PutBack(phoneID, "LinePass12345")
	if err != nil {
		t.Fatal(err)
	}
	r.wait(id, state("done"))
	w := r.drv.writes[0]
	for _, k := range []string{"static.security.user_password", "account.2.auth_pwd", "some.shared_secret"} {
		if _, ok := w[k]; ok {
			t.Fatalf("%s was written back: %v", k, w)
		}
	}
	if w["account.1.password"] != "LinePass12345" || w["static.auto_provision.server.url"] != "http://old.example" {
		t.Fatalf("writes: %v", w)
	}
	if !passwordLike("P2") || !passwordLike("P1361") || passwordLike("P237") {
		t.Fatal("password-like keys")
	}
}

// A typed password goes to whatever is at the address, but when ARP can't vouch
// for it the phone must prove it is the one found: otherwise nothing is changed.
func TestUntrustedAddressWithWrongMACNeverReachesPointAt(t *testing.T) {
	for name, mac := range map[string]string{"another phone": "805ec0999999", "says nothing": ""} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			r.m.ARP = func(string) string { return "" }
			r.drv.mac = mac
			id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, Password: rightPW, NoLinePassword: true})
			if err != nil {
				t.Fatal(err)
			}
			j := r.wait(id, state("failed"))
			if !strings.Contains(j.Error, "can't confirm this is the phone it found at "+testIP) {
				t.Fatalf("error %q", j.Error)
			}
			if _, p, w := r.drv.count(); p != 0 || w != 0 || r.drv.reads != 0 {
				t.Fatalf("the phone was changed: %d point-ats, %d writes, %d reads", p, w, r.drv.reads)
			}
		})
	}
	// The right MAC carries on.
	r := newRig(t, true)
	r.m.ARP = func(string) string { return "" }
	r.drv.mac = testMAC
	id, _ := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, Password: rightPW, NoLinePassword: true})
	r.wait(id, func(j Job) bool { return j.State != "running" && j.Steps[2].State == "done" || j.State == "failed" })
	if _, p, _ := r.drv.count(); p != 1 {
		t.Fatalf("%d point-ats with the right MAC", p)
	}
	// So does a phone whose settings don't say, if its certificate does; one
	// with another phone's certificate is left alone.
	for cert, want := range map[string]int{testMAC: 1, "805ec0999999": 0} {
		r := newRig(t, true)
		r.m.ARP = func(string) string { return "" }
		r.m.CertMAC = func(context.Context, string) string { return cert }
		id, _ := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, Password: rightPW, NoLinePassword: true})
		r.wait(id, func(j Job) bool { return j.State != "running" && j.Steps[2].State == "done" || j.State == "failed" })
		if _, p, _ := r.drv.count(); p != want {
			t.Fatalf("certificate %s: %d point-ats, want %d", cert, p, want)
		}
	}
	// No password SipDeck already holds is sent on a certificate's word.
	r = newRig(t, true)
	r.setShared(sharedPW)
	r.m.ARP = func(string) string { return "" }
	r.m.CertMAC = func(context.Context, string) string { return testMAC }
	id, _ = r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID})
	r.wait(id, func(j Job) bool { return j.Need == "own-password" })
	if n, _, _ := r.drv.count(); n != 0 {
		t.Fatalf("%d sign-ins with a password SipDeck held", n)
	}
}

// movedPBX still lists the phone's old registration after it restarts; a new
// one appears only once fresh is set.
type movedPBX struct{ fresh atomic.Bool }

func (*movedPBX) Apply(context.Context) (*pbx.ApplyResult, error) { return &pbx.ApplyResult{}, nil }
func (p *movedPBX) Contacts(context.Context) ([]pbx.Contact, error) {
	reg := "old 100"
	if p.fresh.Load() {
		reg = "new 200"
	}
	return []pbx.Contact{{Endpoint: "100", Status: "Reachable", IP: testIP, Reg: reg}}, nil
}

func TestOldRegistrationIsNotConnected(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		r := newRig(t, true)
		p := &movedPBX{}
		r.m.PBX = p
		r.m.ConnectWait = 300 * time.Millisecond
		restarted := r.drv.onRestart
		r.drv.onRestart = func() { restarted(); p.fresh.Store(fresh) }
		r.setShared(rightPW)
		id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, NoLinePassword: true})
		if err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{true: "done", false: "failed"}[fresh]
		if j := r.wait(id, func(j Job) bool { return j.State == "done" || j.State == "failed" }); j.State != want {
			t.Errorf("new registration %v: %s %q, want %s", fresh, j.State, j.Error, want)
		}
	}
}

// A phone that won't restart may still fetch its settings and connect.
func TestRestartRefused(t *testing.T) {
	for _, connects := range []bool{true, false} {
		r := newRig(t, true)
		r.m.ConnectWait = 300 * time.Millisecond
		r.drv.restartErr = errors.New("the request answered 403")
		if !connects {
			r.drv.onRestart = nil
		}
		r.setShared(rightPW)
		id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, NoLinePassword: true})
		if err != nil {
			t.Fatal(err)
		}
		j := r.wait(id, func(j Job) bool { return j.State == "done" || j.State == "failed" })
		if connects != (j.State == "done") || (!connects && !strings.Contains(j.Error, "answered 403")) {
			t.Errorf("connects %v: %s %q", connects, j.State, j.Error)
		}
	}
}

// A password refused while a driver was broken must not stay refused: records
// made before the fix don't count, and the phone is asked again.
func TestPasswordsTriedBeforeAFixAreTriedAgain(t *testing.T) {
	r := newRig(t, true)
	r.m.wasTried(testMAC, rightPW) // loads the key
	h := hmac.New(sha256.New, r.m.key)
	h.Write([]byte("v2\x00" + testMAC + "\x00" + rightPW))
	r.m.mu.Lock()
	r.m.tried[testMAC] = map[string]bool{hex.EncodeToString(h.Sum(nil)): true}
	r.m.mu.Unlock()
	id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, Password: rightPW})
	if err != nil {
		t.Fatal(err)
	}
	j := r.wait(id, func(j Job) bool { return j.State != "running" })
	if n, _, _ := r.drv.count(); n != 1 || j.Need == "own-password" {
		t.Fatalf("%d sign-ins, need %q", n, j.Need)
	}
}

func TestResetGrandstreamHasNoLinePasswordToAskFor(t *testing.T) {
	s := Saved{Vendor: "grandstream", Values: map[string]string{"P35": "", "P34": "", "P237": "x"}}
	if !s.HasLinePassword() {
		t.Error("a phone with no line was asked for its line password")
	}
	s.Values["P35"] = "204"
	if s.HasLinePassword() {
		t.Error("a hidden line password wasn't noticed")
	}
}

type lineDriver struct {
	*fakeDriver
	line map[string]string
	err  error
}

func (l *lineDriver) SetLine(_ context.Context, v map[string]string) error {
	l.line = v
	return l.err
}

// A Grandstream conference phone is given its line directly, so it connects
// even if it never fetches its settings file.
func TestLineIsPutOnThePhoneItself(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		r := newRig(t, true)
		r.drv.onRestart = nil // it never fetches
		r.drv.readVals = map[string]string{"P35": "", "P237": "old.example"}
		ld := &lineDriver{fakeDriver: r.drv}
		if refuse {
			ld.err = phones.ErrRefused
		}
		const gsMAC = "c074ad112233"
		r.m.ARP = func(string) string { return gsMAC }
		r.m.Server = func() string { return "192.0.2.1" }
		r.m.ConnectWait = 200 * time.Millisecond
		r.m.Detect = func(context.Context, string) (phones.Driver, phones.Info, error) {
			return ld, phones.Info{Vendor: "grandstream", Model: "GAC2500"}, nil
		}
		r.st.Update(false, func(s *store.State) error {
			s.Discovered[0].Vendor, s.Discovered[0].Model, s.Discovered[0].MAC = "grandstream", "GAC2500", gsMAC
			return nil
		})
		id, err := r.m.Start(Request{DiscoveredID: discID, ExtensionID: r.ext.ID, Password: rightPW})
		if err != nil {
			t.Fatal(err)
		}
		j := r.wait(id, func(j Job) bool { return j.State != "running" })
		if ld.line["P35"] != "100" || ld.line["P34"] != r.ext.Secret || !strings.HasPrefix(ld.line["P47"], "192.0.2.1:") {
			t.Fatalf("line: %v (%s %s)", ld.line, j.State, j.Error)
		}
		if refuse {
			if j.State != "failed" || !strings.Contains(j.Error, "didn't take its line settings") {
				t.Fatalf("refused line: %s %q", j.State, j.Error)
			}
			continue
		}
		if j.State != "done" || !strings.Contains(j.Notice, msgNotFetched) {
			t.Fatalf("%s %q, notice %q", j.State, j.Error, j.Notice)
		}
	}
}
