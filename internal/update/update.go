// Package update checks for, verifies and stages signed SipDeck releases.
//
// A release is a manifest (version, notes, one entry per platform with the
// binary's SHA-256 and size) signed with an ed25519 release key. The public
// keys are compiled in. The web service, which runs unprivileged and can't
// touch its own binary, only downloads, verifies and stages a release under
// <data>/updates; a root helper (sipdeck install-update, started by a
// systemd path unit) verifies it again with the installed binary's keys,
// self-tests it, swaps it in, and rolls back if it doesn't come up.
package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// KeyList holds the base64 ed25519 public keys releases may be signed with,
// separated by commas. Set it at build time:
//
//	-ldflags "-X github.com/gorick1/Sip/internal/update.KeyList=BASE64KEY"
//
// or edit keys.go. Empty means in-app updates are off.
var KeyList = defaultKeys

// sigContext separates release signatures from anything else the key signs.
const sigContext = "sipdeck-release-v1\n"

// Limits.
const (
	maxManifest = 64 << 10
	maxBinary   = 200 << 20
	maxBundle   = maxBinary + 1<<20
)

var (
	ErrNoKeys     = errors.New("this build has no release key, so in-app updates are off")
	ErrSignature  = errors.New("the release signature doesn't match a SipDeck release key")
	ErrNotNewer   = errors.New("that version isn't newer than the one running")
	ErrNoPlatform = errors.New("this release has no build for " + Platform())
	ErrMismatch   = errors.New("the downloaded program doesn't match the signed release")
	errTooLarge   = errors.New("download too large")
)

// Platform is e.g. linux-amd64.
func Platform() string { return runtime.GOOS + "-" + runtime.GOARCH }

// File is one platform's binary in a release.
type File struct {
	Name   string `json:"name"` // asset / file name
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest describes a release.
type Manifest struct {
	Version string          `json:"version"`
	Date    time.Time       `json:"date"`
	Notes   string          `json:"notes"`
	Files   map[string]File `json:"files"` // by platform
}

// Keys parses KeyList.
func Keys() []ed25519.PublicKey {
	var out []ed25519.PublicKey
	for _, k := range strings.Split(KeyList, ",") {
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(k))
		if err == nil && len(b) == ed25519.PublicKeySize {
			out = append(out, ed25519.PublicKey(b))
		}
	}
	return out
}

// Sign signs manifest bytes (used by the release tool).
func Sign(priv ed25519.PrivateKey, manifest []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, append([]byte(sigContext), manifest...)))
}

var reName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// Verify checks the signature and parses the manifest.
func Verify(manifest []byte, sig string, keys []ed25519.PublicKey) (*Manifest, error) {
	if len(keys) == 0 {
		return nil, ErrNoKeys
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(s) != ed25519.SignatureSize {
		return nil, ErrSignature
	}
	msg := append([]byte(sigContext), manifest...)
	ok := false
	for _, k := range keys {
		if ed25519.Verify(k, msg, s) {
			ok = true
		}
	}
	if !ok {
		return nil, ErrSignature
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(manifest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("release manifest: %w", err)
	}
	if _, ok := ParseVersion(m.Version); !ok {
		return nil, errors.New("release manifest: bad version")
	}
	for p, f := range m.Files {
		if !reName.MatchString(p) || !reName.MatchString(f.Name) || f.Size <= 0 || f.Size > maxBinary || len(f.SHA256) != 64 {
			return nil, errors.New("release manifest: bad file entry")
		}
	}
	return &m, nil
}

// ParseVersion reads 1.2.3 or v1.2.3 (anything after - or + is ignored).
func ParseVersion(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 1e6 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// Newer reports whether a is a newer version than b. A dev build (b not a
// version) is older than any release.
func Newer(a, b string) bool {
	va, ok := ParseVersion(a)
	if !ok {
		return false
	}
	vb, ok := ParseVersion(b)
	if !ok {
		return true
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

// ---- checking GitHub releases ----

// Source finds the latest release on GitHub.
type Source struct {
	API    string // https://api.github.com
	Repo   string // owner/name
	Client *http.Client
}

// Release is a verified release that can be downloaded.
type Release struct {
	Manifest *Manifest
	raw      []byte
	sig      string
	binURL   string
}

// defaultClient follows GitHub's download redirects, but never from HTTPS
// to plain HTTP (the signature is checked anyway; this keeps what we fetch
// private and avoids pointless downloads).
var defaultClient = &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	if len(via) > 0 && via[0].URL.Scheme == "https" && r.URL.Scheme != "https" {
		return errors.New("refusing a redirect from HTTPS to plain HTTP")
	}
	return nil
}}

func (s *Source) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SipDeck-updater")
	req.Header.Set("Accept", "application/octet-stream, application/json")
	c := s.Client
	if c == nil {
		c = defaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errTooLarge
	}
	return b, nil
}

// Latest fetches and verifies the newest release's manifest.
func (s *Source) Latest(ctx context.Context, keys []ed25519.PublicKey) (*Release, error) {
	if len(keys) == 0 {
		return nil, ErrNoKeys
	}
	api := strings.TrimRight(s.API, "/")
	b, err := s.get(ctx, api+"/repos/"+s.Repo+"/releases/latest", 1<<20)
	if err != nil {
		return nil, fmt.Errorf("checking for updates: %w", err)
	}
	var rel struct {
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, errors.New("checking for updates: unexpected answer")
	}
	urls := map[string]string{}
	for _, a := range rel.Assets {
		if strings.HasPrefix(a.URL, "https://") || strings.HasPrefix(a.URL, api) {
			urls[a.Name] = a.URL
		}
	}
	if urls["manifest.json"] == "" || urls["manifest.json.sig"] == "" {
		return nil, errors.New("the latest release has no signed manifest")
	}
	raw, err := s.get(ctx, urls["manifest.json"], maxManifest)
	if err != nil {
		return nil, err
	}
	sig, err := s.get(ctx, urls["manifest.json.sig"], 1<<10)
	if err != nil {
		return nil, err
	}
	m, err := Verify(raw, string(sig), keys)
	if err != nil {
		return nil, err
	}
	r := &Release{Manifest: m, raw: raw, sig: string(sig)}
	if f, ok := m.Files[Platform()]; ok {
		r.binURL = urls[f.Name]
	}
	return r, nil
}

// Download fetches the binary for this platform and stages it.
func (s *Source) Download(ctx context.Context, r *Release, dir string) error {
	f, ok := r.Manifest.Files[Platform()]
	if !ok || r.binURL == "" {
		return ErrNoPlatform
	}
	bin, err := s.get(ctx, r.binURL, f.Size)
	if errors.Is(err, errTooLarge) {
		return ErrMismatch
	}
	if err != nil {
		return err
	}
	return Stage(dir, r.raw, r.sig, bin)
}

// ---- staging ----

// Staged files live in <dir>/staged; asking the root helper to install them
// is writing <dir>/request.
const (
	stagedDir   = "staged"
	requestFile = "request"
	resultFile  = "result.json"
	bootedFile  = "booted"
)

// Stage verifies a release (signature, platform, size, hash) and writes it
// for the installer.
func Stage(dir string, manifest []byte, sig string, bin []byte) error {
	m, err := Verify(manifest, sig, Keys())
	if err != nil {
		return err
	}
	f, ok := m.Files[Platform()]
	if !ok {
		return ErrNoPlatform
	}
	sum := sha256.Sum256(bin)
	if int64(len(bin)) != f.Size || hex.EncodeToString(sum[:]) != strings.ToLower(f.SHA256) {
		return ErrMismatch
	}
	sd := filepath.Join(dir, stagedDir)
	os.RemoveAll(sd)
	if err := os.MkdirAll(sd, 0o750); err != nil {
		return err
	}
	for name, data := range map[string][]byte{"manifest.json": manifest, "manifest.json.sig": []byte(sig), "sipdeck": bin} {
		if err := os.WriteFile(filepath.Join(sd, name), data, 0o640); err != nil {
			return err
		}
	}
	return nil
}

// StageBundle reads an uploaded release bundle (.tar.gz with manifest.json,
// manifest.json.sig and the binary named in the manifest).
func StageBundle(dir string, r io.Reader) (*Manifest, error) {
	gz, err := gzip.NewReader(io.LimitReader(r, maxBundle))
	if err != nil {
		return nil, errors.New("that isn't a SipDeck release file (.tar.gz)")
	}
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errors.New("that release file is damaged")
		}
		name := filepath.Base(h.Name)
		if h.Typeflag != tar.TypeReg || !reName.MatchString(name) || len(files) > 10 {
			continue
		}
		total += h.Size
		if h.Size > maxBinary || total > maxBundle {
			return nil, errors.New("that release file is too large")
		}
		b, err := io.ReadAll(io.LimitReader(tr, maxBinary+1))
		if err != nil {
			return nil, errors.New("that release file is damaged")
		}
		files[name] = b
	}
	man, sig := files["manifest.json"], files["manifest.json.sig"]
	if man == nil || sig == nil {
		return nil, errors.New("that file has no signed release manifest")
	}
	m, err := Verify(man, string(sig), Keys())
	if err != nil {
		return nil, err
	}
	f, ok := m.Files[Platform()]
	if !ok {
		return nil, ErrNoPlatform
	}
	if files[f.Name] == nil {
		return nil, errors.New("that file doesn't contain the program for " + Platform())
	}
	return m, Stage(dir, man, string(sig), files[f.Name])
}

// StagedManifest returns the staged release, if any (re-verified).
func StagedManifest(dir string) *Manifest {
	sd := filepath.Join(dir, stagedDir)
	man, err1 := os.ReadFile(filepath.Join(sd, "manifest.json"))
	sig, err2 := os.ReadFile(filepath.Join(sd, "manifest.json.sig"))
	if err1 != nil || err2 != nil {
		return nil
	}
	m, err := Verify(man, string(sig), Keys())
	if err != nil {
		return nil
	}
	return m
}

// Request asks the root helper to "install" the staged release or
// "rollback" to the previous program.
func Request(dir, what string) error {
	if what != "install" && what != "rollback" {
		return errors.New("bad request")
	}
	os.Remove(filepath.Join(dir, resultFile))
	return os.WriteFile(filepath.Join(dir, requestFile), []byte(what+"\n"), 0o640)
}

// Pending reports an install or rollback that hasn't been picked up yet.
func Pending(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, requestFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Result is what the installer last did.
type Result struct {
	Time    time.Time `json:"time"`
	Action  string    `json:"action"` // install|rollback
	From    string    `json:"from"`
	To      string    `json:"to"`
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
}

func LastResult(dir string) *Result {
	b, err := os.ReadFile(filepath.Join(dir, resultFile))
	if err != nil {
		return nil
	}
	var r Result
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

// Booted records that this version started and is serving; the installer
// waits for it before calling an update good.
func Booted(dir, version string) {
	if os.MkdirAll(dir, 0o750) == nil {
		os.WriteFile(filepath.Join(dir, bootedFile), []byte(version+"\n"), 0o640)
	}
}
