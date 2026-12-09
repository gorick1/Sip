package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Installer swaps in a staged release. It runs as root (sipdeck
// install-update, from the sipdeck-update systemd unit) and trusts nothing
// the unprivileged service wrote: it verifies the signature again with its
// own compiled-in keys and the binary's hash before anything changes.
type Installer struct {
	Dir     string // <data>/updates
	Exe     string // /usr/local/bin/sipdeck
	Current string // running (installed) version
	// SelfTest runs a binary's "selftest"; Restart restarts the service.
	SelfTest func(ctx context.Context, bin string) (string, error)
	Restart  func(ctx context.Context) error
	Wait     time.Duration // how long to wait for the new version to report in
	Now      func() time.Time
	Log      func(string, ...any)
}

func (in *Installer) now() time.Time {
	if in.Now != nil {
		return in.Now()
	}
	return time.Now()
}

func (in *Installer) logf(f string, a ...any) {
	if in.Log != nil {
		in.Log(f, a...)
	}
}

func (in *Installer) result(r Result) error {
	r.Time = in.now()
	b, _ := json.MarshalIndent(r, "", "  ")
	os.WriteFile(filepath.Join(in.Dir, resultFile), b, 0o644)
	in.logf("%s %s -> %s: ok=%v %s", r.Action, r.From, r.To, r.OK, r.Message)
	if !r.OK {
		return errors.New(r.Message)
	}
	return nil
}

// Run handles a pending request, if any.
func (in *Installer) Run(ctx context.Context) error {
	what := Pending(in.Dir)
	os.Remove(filepath.Join(in.Dir, requestFile))
	switch what {
	case "":
		return nil
	case "install":
		return in.Install(ctx)
	case "rollback":
		return in.Rollback(ctx)
	}
	return in.result(Result{Action: what, OK: false, Message: "unknown request"})
}

// Install verifies, self-tests and swaps in the staged release.
func (in *Installer) Install(ctx context.Context) error {
	r := Result{Action: "install", From: in.Current}
	sd := filepath.Join(in.Dir, stagedDir)
	man, err1 := readRegular(filepath.Join(sd, "manifest.json"), maxManifest)
	sig, err2 := readRegular(filepath.Join(sd, "manifest.json.sig"), 1<<10)
	if err1 != nil || err2 != nil {
		r.Message = "nothing is staged"
		return in.result(r)
	}
	m, err := Verify(man, string(sig), Keys())
	if err != nil {
		r.Message = err.Error()
		return in.result(r)
	}
	r.To = m.Version
	if !Newer(m.Version, in.Current) {
		r.Message = ErrNotNewer.Error()
		return in.result(r)
	}
	f, ok := m.Files[Platform()]
	if !ok {
		r.Message = ErrNoPlatform.Error()
		return in.result(r)
	}
	// Copy the binary next to the installed one (same filesystem, so the
	// swap is an atomic rename), hashing as it goes.
	newPath := in.Exe + ".new"
	if err := copyHashed(filepath.Join(sd, "sipdeck"), newPath, f); err != nil {
		os.Remove(newPath)
		r.Message = err.Error()
		return in.result(r)
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	out, err := in.SelfTest(tctx, newPath)
	cancel()
	want := "sipdeck selftest ok " + m.Version
	if err != nil || !strings.Contains(out, want) {
		os.Remove(newPath)
		r.Message = "the new version failed its self-test: " + firstLine(out, err)
		return in.result(r)
	}
	prev := in.Exe + ".prev"
	if err := copyFile(in.Exe, prev); err != nil {
		os.Remove(newPath)
		r.Message = "couldn't keep the current version for roll-back: " + err.Error()
		return in.result(r)
	}
	if err := os.Rename(newPath, in.Exe); err != nil {
		os.Remove(newPath)
		r.Message = "couldn't replace the program: " + err.Error()
		return in.result(r)
	}
	os.WriteFile(prev+".version", []byte(in.Current+"\n"), 0o644)
	if err := in.restartAndWait(ctx, m.Version); err != nil {
		// Put the old program back.
		if rerr := os.Rename(prev, in.Exe); rerr == nil {
			copyFile(in.Exe, prev)
			in.restartAndWait(ctx, in.Current)
		}
		r.Message = "the new version didn't start (" + err.Error() + "), so " + in.Current + " was put back"
		return in.result(r)
	}
	os.RemoveAll(sd)
	r.OK = true
	r.Message = "Updated to " + m.Version
	return in.result(r)
}

// Rollback puts the previous program back.
func (in *Installer) Rollback(ctx context.Context) error {
	prev := in.Exe + ".prev"
	pv, _ := os.ReadFile(prev + ".version")
	r := Result{Action: "rollback", From: in.Current, To: strings.TrimSpace(string(pv))}
	if _, err := os.Stat(prev); err != nil {
		r.Message = "there is no previous version to go back to"
		return in.result(r)
	}
	tmp := in.Exe + ".cur"
	if err := copyFile(in.Exe, tmp); err != nil {
		r.Message = err.Error()
		return in.result(r)
	}
	if err := os.Rename(prev, in.Exe); err != nil {
		os.Remove(tmp)
		r.Message = err.Error()
		return in.result(r)
	}
	os.Rename(tmp, prev)
	os.WriteFile(prev+".version", []byte(in.Current+"\n"), 0o644)
	if err := in.restartAndWait(ctx, r.To); err != nil {
		r.Message = "restarted, but the previous version didn't report in: " + err.Error()
		return in.result(r)
	}
	r.OK = true
	r.Message = "Went back to " + r.To
	return in.result(r)
}

func (in *Installer) restartAndWait(ctx context.Context, version string) error {
	booted := filepath.Join(in.Dir, bootedFile)
	os.Remove(booted)
	if err := in.Restart(ctx); err != nil {
		return err
	}
	wait := in.Wait
	if wait == 0 {
		wait = 60 * time.Second
	}
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(booted); err == nil && (version == "" || strings.TrimSpace(string(b)) == version) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("no answer within %s", wait)
}

// readRegular reads a plain file (not a link: the staging folder belongs to
// the unprivileged service).
func readRegular(path string, limit int64) ([]byte, error) {
	f, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

func openRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("not a regular file")
	}
	return f, nil
}

func copyHashed(src, dst string, f File) error {
	in, err := openRegular(src)
	if err != nil {
		return errors.New("the staged program is missing")
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, maxBinary+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != f.Size || hex.EncodeToString(h.Sum(nil)) != strings.ToLower(f.SHA256) {
		return errors.New("the staged program doesn't match the signed release")
	}
	return nil
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func firstLine(out string, err error) string {
	s := strings.TrimSpace(out)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if s == "" && err != nil {
		s = err.Error()
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// SelfTestCmd runs "<bin> selftest" as the given user and group (the
// service's), so a new program is never run as root before it's live.
func SelfTestCmd(ctx context.Context, bin string, setUser func(*exec.Cmd)) (string, error) {
	cmd := exec.CommandContext(ctx, bin, "selftest")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	if setUser != nil {
		setUser(cmd)
	}
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return buf.String(), err
}
