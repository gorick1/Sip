package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Result is the outcome of the last backup run.
type Result struct {
	Time      time.Time `json:"time"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	File      string    `json:"file,omitempty"`
	Bytes     int64     `json:"bytes,omitempty"`
	Copied    bool      `json:"copied,omitempty"`
	CopyError string    `json:"copy_error,omitempty"`
	Warning   string    `json:"warning,omitempty"`
	Manual    bool      `json:"manual,omitempty"`
}

// File is a backup kept on the SipDeck box.
type File struct {
	Name string    `json:"name"`
	Size int64     `json:"size"`
	Time time.Time `json:"time"`
}

// Scheduler makes the nightly backup and keeps the last few.
type Scheduler struct {
	Store *store.Store
	Src   Sources
	TZ    *time.Location
	Log   *slog.Logger
	Host  string

	mu      sync.Mutex
	running bool
	lastDay string
}

var reBackupName = regexp.MustCompile(`^sipdeck-[0-9]{8}-[0-9]{6}\.sdbackup$`)

// ValidName reports whether name could be a backup SipDeck made.
func ValidName(name string) bool { return reBackupName.MatchString(name) }

func (s *Scheduler) Dir() string      { return filepath.Join(s.Src.DataDir, "backups") }
func (s *Scheduler) passFile() string { return filepath.Join(s.Src.DataDir, "backup-passphrase") }

func (s *Scheduler) tz() *time.Location {
	if s.TZ != nil {
		return s.TZ
	}
	return time.Local
}

// HasPassphrase reports whether nightly backups can run.
func (s *Scheduler) HasPassphrase() bool {
	b, err := os.ReadFile(s.passFile())
	return err == nil && len(strings.TrimSpace(string(b))) >= MinPass
}

func (s *Scheduler) passphrase() (string, error) {
	b, err := os.ReadFile(s.passFile())
	if err != nil {
		return "", errors.New("no backup passphrase is set")
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

// SetPassphrase stores the passphrase nightly backups use.
func (s *Scheduler) SetPassphrase(p string) error {
	if err := CheckPassphrase(p); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Src.DataDir, 0o700); err != nil {
		return err
	}
	return store.WriteFileAtomic(s.passFile(), []byte(p), 0o600)
}

// CheckPassphrase enforces a minimum strength.
func CheckPassphrase(p string) error {
	if len(p) < MinPass || len(p) > 200 {
		return fmt.Errorf("use a passphrase of at least %d characters", MinPass)
	}
	if strings.ContainsAny(p, "\r\n\x00") {
		return errors.New("the passphrase can't contain line breaks")
	}
	return nil
}

// List returns the backups kept on the box, newest first.
func (s *Scheduler) List() []File {
	ents, _ := os.ReadDir(s.Dir())
	out := []File{}
	for _, e := range ents {
		if !e.Type().IsRegular() || !ValidName(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, File{Name: e.Name(), Size: fi.Size(), Time: fi.ModTime().UTC()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out
}

// Open opens a kept backup by name.
func (s *Scheduler) Open(name string) (*os.File, error) {
	if !ValidName(name) {
		return nil, os.ErrNotExist
	}
	return os.Open(filepath.Join(s.Dir(), name))
}

// Last returns the result of the last run, if any.
func (s *Scheduler) Last() *Result {
	b, err := os.ReadFile(filepath.Join(s.Dir(), "last.json"))
	if err != nil {
		return nil
	}
	var r Result
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

// ErrBusy means a backup is already being made.
var ErrBusy = errors.New("a backup is already running")

// RunNow makes a backup with the stored passphrase.
func (s *Scheduler) RunNow(ctx context.Context, manual bool) (*Result, error) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil, ErrBusy
	}
	s.running = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.running = false; s.mu.Unlock() }()

	res := &Result{Time: time.Now().UTC().Truncate(time.Second), Manual: manual}
	err := s.run(ctx, res)
	if err != nil {
		res.Error = err.Error()
	}
	res.OK = err == nil
	if b, jerr := json.Marshal(res); jerr == nil {
		os.MkdirAll(s.Dir(), 0o700)
		store.WriteFileAtomic(filepath.Join(s.Dir(), "last.json"), b, 0o600)
	}
	if s.Log != nil {
		if err != nil {
			s.Log.Error("backup failed", "err", err)
		} else {
			s.Log.Info("backup made", "file", res.File, "bytes", res.Bytes, "copied", res.Copied, "copy_error", res.CopyError)
		}
	}
	return res, err
}

func (s *Scheduler) run(ctx context.Context, res *Result) error {
	pass, err := s.passphrase()
	if err != nil {
		return err
	}
	st := s.Store.Snapshot()
	cfg := st.Backup
	dir := s.Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := "sipdeck-" + time.Now().In(s.tz()).Format("20060102-150405") + ".sdbackup"
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := Create(ctx, f, pass, st, s.Src, Options{Voicemail: cfg.Voicemail, Host: s.Host}); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	fi, _ := f.Stat()
	f.Close()
	final := filepath.Join(dir, name)
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	res.File = name
	if fi != nil {
		res.Bytes = fi.Size()
	}
	prune(dir, cfg.Keep)
	if cfg.CopyDir != "" {
		res.Warning = sameDisk(cfg.CopyDir, dir)
		if err := copyOut(final, cfg.CopyDir, name); err != nil {
			res.CopyError = err.Error()
		} else {
			res.Copied = true
			prune(cfg.CopyDir, cfg.Keep)
		}
	}
	return nil
}

// copyOut copies a finished backup into the share folder. The folder must
// already exist: a share that isn't mounted must not fill the local disk.
func copyOut(src, dir, name string) error {
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("the copy folder %s doesn't exist (is the share mounted?)", dir)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := filepath.Join(dir, ".tmp-"+name)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("can't write to %s: %v", dir, errors.Unwrap(err))
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("copying to %s: %v", dir, err)
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

// sameDisk warns when the share folder is on SipDeck's own disk, which
// usually means the network share isn't mounted.
func sameDisk(a, b string) string {
	var sa, sb syscall.Stat_t
	if syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil {
		return ""
	}
	if sa.Dev == sb.Dev {
		return "The copy folder is on the same disk as SipDeck. If it should be a network share, check that it is mounted."
	}
	return ""
}

func prune(dir string, keep int) {
	if keep < 1 {
		keep = 1
	}
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		if e.Type().IsRegular() && ValidName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for len(names) > keep {
		os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}

// Loop runs the nightly backup at the configured hour until ctx ends.
func (s *Scheduler) Loop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx, time.Now())
		}
	}
}

func (s *Scheduler) tick(ctx context.Context, now time.Time) {
	var cfg store.BackupSettings
	s.Store.Read(func(st *store.State) { cfg = st.Backup })
	local := now.In(s.tz())
	day := local.Format("2006-01-02")
	if !cfg.Enabled || local.Hour() != cfg.Hour || s.lastDay == day {
		return
	}
	s.lastDay = day
	s.RunNow(ctx, false)
}
