package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Sources says where SipDeck keeps the files a backup covers.
type Sources struct {
	DataDir      string
	SoundsDir    string
	VoicemailDir string
}

// Data directories (under DataDir) that go into a backup. Not included:
// tmp, setup tokens, the backups themselves.
var dataDirs = []string{"calls", "visits", "transcripts", "pictures", "versions", "tls", "phone-saved", "texting"}

// Manifest describes a backup. It is the first file in the archive.
type Manifest struct {
	Format     int            `json:"format"`
	App        string         `json:"app"`
	Created    time.Time      `json:"created"`
	Voicemail  bool           `json:"voicemail"`
	Counts     map[string]int `json:"counts"`
	Files      int            `json:"files"`
	Bytes      int64          `json:"bytes"`
	SourceHost string         `json:"source_host,omitempty"`
}

// Counts summarises a state for people.
func Counts(st *store.State) map[string]int {
	return map[string]int{
		"extensions": len(st.Extensions), "phones": len(st.Phones), "trunks": len(st.Trunks),
		"ring_groups": len(st.RingGroups), "menus": len(st.IVRs), "contacts": len(st.Contacts),
		"recordings": len(st.Media), "mailboxes": len(st.Mailboxes), "doorbells": len(st.Doorbells), "accounts": len(st.Users),
	}
}

// Options for Create.
type Options struct {
	Voicemail bool
	Host      string
}

const (
	maxFiles    = 200000
	maxFileSize = 2 << 30
)

// Create writes an encrypted backup of st and the files under src to w.
func Create(ctx context.Context, w io.Writer, pass string, st *store.State, src Sources, opt Options) (*Manifest, error) {
	ew, err := Encrypt(w, pass)
	if err != nil {
		return nil, err
	}
	gz, _ := gzip.NewWriterLevel(ew, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	m := &Manifest{Format: 1, App: "sipdeck", Created: time.Now().UTC().Truncate(time.Second), Voicemail: opt.Voicemail, Counts: Counts(st), SourceHost: opt.Host}

	type root struct{ name, dir string }
	roots := []root{}
	for _, d := range dataDirs {
		roots = append(roots, root{"data/" + d, filepath.Join(src.DataDir, d)})
	}
	if src.SoundsDir != "" {
		roots = append(roots, root{"sounds", src.SoundsDir})
	}
	if opt.Voicemail && src.VoicemailDir != "" {
		roots = append(roots, root{"voicemail", src.VoicemailDir})
	}
	// Count first so the manifest (written first) is accurate.
	for _, r := range roots {
		filepath.WalkDir(r.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return nil
			}
			if fi, err := d.Info(); err == nil {
				m.Files++
				m.Bytes += fi.Size()
			}
			return nil
		})
	}
	stateJSON, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return nil, err
	}
	mj, _ := json.MarshalIndent(m, "", "  ")
	now := time.Now()
	for _, f := range []struct {
		name string
		b    []byte
	}{{"manifest.json", mj}, {"state.json", stateJSON}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o600, Size: int64(len(f.b)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(f.b); err != nil {
			return nil, err
		}
	}
	for _, r := range roots {
		err := filepath.WalkDir(r.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".tmp-") {
				return nil
			}
			rel, err := filepath.Rel(r.dir, p)
			if err != nil {
				return err
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			fh, err := os.Open(p)
			if err != nil {
				return nil // vanished or unreadable: skip, don't fail the backup
			}
			defer fh.Close()
			hdr := &tar.Header{Name: r.name + "/" + filepath.ToSlash(rel), Mode: int64(fi.Mode().Perm()), Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			_, err = io.CopyN(tw, fh, fi.Size())
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("backing up %s: %w", r.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	if err := ew.Close(); err != nil {
		return nil, err
	}
	return m, nil
}

// Staged is a decrypted, checked backup waiting in a temporary directory.
type Staged struct {
	Dir      string
	Manifest Manifest
	State    *store.State
}

// Remove deletes the staging directory.
func (s *Staged) Remove() { os.RemoveAll(s.Dir) }

// safeName checks a tar entry name: a relative, clean path under one of the
// roots a backup may contain.
func safeName(name string) (string, bool) {
	if name == "" || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) {
		return "", false
	}
	c := path.Clean(name)
	if c != strings.TrimSuffix(name, "/") || c == "." || strings.HasPrefix(c, "../") || c == ".." {
		return "", false
	}
	for _, part := range strings.Split(c, "/") {
		if part == ".." || part == "" {
			return "", false
		}
	}
	if c == "manifest.json" || c == "state.json" {
		return c, true
	}
	top := strings.SplitN(c, "/", 3)
	if len(top) < 2 {
		return "", false
	}
	switch top[0] {
	case "sounds", "voicemail":
		return c, true
	case "data":
		if len(top) < 3 {
			return "", false
		}
		for _, d := range dataDirs {
			if top[1] == d {
				return c, true
			}
		}
	}
	return "", false
}

// Stage decrypts r into a new directory under tmpDir and checks it.
func Stage(r io.Reader, pass, tmpDir string) (*Staged, error) {
	pr, err := Decrypt(r, pass)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tmpDir, "restore-")
	if err != nil {
		return nil, err
	}
	s := &Staged{Dir: dir}
	fail := func(err error) (*Staged, error) { s.Remove(); return nil, err }
	gz, err := gzip.NewReader(pr)
	if err != nil {
		if errors.Is(err, ErrPassphrase) {
			return fail(err)
		}
		return fail(ErrPassphrase)
	}
	tr := tar.NewReader(gz)
	files := 0
	seen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if errors.Is(err, ErrPassphrase) {
				return fail(err)
			}
			return fail(fmt.Errorf("the backup is damaged: %w", err))
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		name, ok := safeName(hdr.Name)
		if !ok || hdr.Typeflag != tar.TypeReg || hdr.Size < 0 || hdr.Size > maxFileSize || seen[name] {
			return fail(fmt.Errorf("the backup contains an unexpected entry %q", clipName(hdr.Name)))
		}
		seen[name] = true
		if files++; files > maxFiles+2 {
			return fail(errors.New("the backup has too many files"))
		}
		dst := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return fail(err)
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fail(err)
		}
		_, err = io.CopyN(f, tr, hdr.Size)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			if errors.Is(err, ErrPassphrase) {
				return fail(err)
			}
			return fail(fmt.Errorf("the backup is damaged: %w", err))
		}
	}
	// Read to the end so a cut-off or altered tail is detected.
	if _, err := io.Copy(io.Discard, pr); err != nil {
		return fail(err)
	}
	mb, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil || json.Unmarshal(mb, &s.Manifest) != nil || s.Manifest.App != "sipdeck" {
		return fail(ErrNotBackup)
	}
	if s.Manifest.Format != 1 {
		return fail(errors.New("this backup was made by a newer SipDeck; update first"))
	}
	sb, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		return fail(ErrNotBackup)
	}
	st, err := store.ParseState(sb)
	if err != nil {
		return fail(fmt.Errorf("the configuration in the backup isn't valid: %w", err))
	}
	s.State = st
	return s, nil
}

func clipName(s string) string {
	if len(s) > 80 {
		return s[:80]
	}
	return s
}

// RestoreFiles copies the staged files into place. Existing files with the
// same name are replaced; other existing files are left alone.
func (s *Staged) RestoreFiles(dst Sources) (int, error) {
	n := 0
	roots := map[string]string{"sounds": dst.SoundsDir, "voicemail": dst.VoicemailDir}
	for _, d := range dataDirs {
		roots["data/"+d] = filepath.Join(dst.DataDir, d)
	}
	for prefix, target := range roots {
		if target == "" || prefix == "data/texting" { // merged by TextingFile's caller, never overwritten
			continue
		}
		srcDir := filepath.Join(s.Dir, filepath.FromSlash(prefix))
		err := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(srcDir, p)
			if err != nil || strings.HasPrefix(rel, "..") {
				return errors.New("bad path")
			}
			out := filepath.Join(target, rel)
			mode := fs.FileMode(0o640)
			if strings.HasPrefix(prefix, "data/") {
				mode = 0o600
			}
			dirMode := fs.FileMode(0o750)
			if strings.Contains(rel, "phone-saved") || strings.HasSuffix(prefix, "phone-saved") {
				dirMode = 0o700 // saved phone settings hold passwords
			}
			if err := os.MkdirAll(filepath.Dir(out), dirMode); err != nil {
				return err
			}
			if err := copyAtomic(p, out, mode); err != nil {
				return err
			}
			n++
			return nil
		})
		if err != nil {
			return n, fmt.Errorf("restoring %s: %w", prefix, err)
		}
	}
	return n, nil
}

// copyAtomic copies src to dst through a temporary file and a rename.
func copyAtomic(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	f, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if _, err := io.Copy(f, in); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// TextingFile returns the texts file from the backup, if it has one.
func (s *Staged) TextingFile() ([]byte, bool) {
	b, err := os.ReadFile(filepath.Join(s.Dir, "data", "texting", "messages.json"))
	return b, err == nil
}
