package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	old := KeyList
	KeyList = base64.StdEncoding.EncodeToString(pub)
	t.Cleanup(func() { KeyList = old })
	return priv
}

func release(t *testing.T, priv ed25519.PrivateKey, version string, bin []byte) ([]byte, string) {
	t.Helper()
	sum := sha256.Sum256(bin)
	m := Manifest{Version: version, Date: time.Now().UTC(), Notes: "Fixes", Files: map[string]File{
		Platform(): {Name: "sipdeck-" + Platform(), SHA256: hex.EncodeToString(sum[:]), Size: int64(len(bin))}}}
	raw, _ := json.Marshal(m)
	return raw, Sign(priv, raw)
}

func TestVerify(t *testing.T) {
	priv := testKey(t)
	raw, sig := release(t, priv, "1.2.0", []byte("BIN"))
	if m, err := Verify(raw, sig, Keys()); err != nil || m.Version != "1.2.0" {
		t.Fatal(m, err)
	}
	tampered := bytes.Replace(raw, []byte("1.2.0"), []byte("9.2.0"), 1)
	if _, err := Verify(tampered, sig, Keys()); !errors.Is(err, ErrSignature) {
		t.Fatal("tampered manifest accepted", err)
	}
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := Verify(raw, Sign(other, raw), Keys()); !errors.Is(err, ErrSignature) {
		t.Fatal("other key accepted")
	}
	// A plain ed25519 signature without the context isn't a release signature.
	plain := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, raw))
	if _, err := Verify(raw, plain, Keys()); !errors.Is(err, ErrSignature) {
		t.Fatal("signature without context accepted")
	}
	if _, err := Verify(raw, sig, nil); !errors.Is(err, ErrNoKeys) {
		t.Fatal("no keys should turn updates off")
	}
	bad, _ := json.Marshal(map[string]any{"version": "1.0.0", "files": map[string]any{"linux-amd64": map[string]any{"name": "../../etc/passwd", "sha256": strings.Repeat("a", 64), "size": 1}}})
	if _, err := Verify(bad, Sign(priv, bad), Keys()); err == nil {
		t.Fatal("path in file name accepted")
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.2.0", "1.1.9", true}, {"1.10.0", "1.9.0", true}, {"1.2.0", "1.2.0", false}, {"1.1.0", "1.2.0", false},
		{"v2.0.0", "dev", true}, {"junk", "1.0.0", false}, {"1.2.3-rc1", "1.2.2", true}} {
		if Newer(c.a, c.b) != c.want {
			t.Errorf("Newer(%s,%s) != %v", c.a, c.b, c.want)
		}
	}
}

func TestStageChecksHash(t *testing.T) {
	priv := testKey(t)
	dir := t.TempDir()
	raw, sig := release(t, priv, "1.2.0", []byte("GOOD"))
	if err := Stage(dir, raw, sig, []byte("EVIL")); err == nil {
		t.Fatal("wrong binary staged")
	}
	if err := Stage(dir, raw, sig, []byte("GOOD")); err != nil {
		t.Fatal(err)
	}
	if m := StagedManifest(dir); m == nil || m.Version != "1.2.0" {
		t.Fatal("staged manifest", m)
	}
}

func bundle(t *testing.T, files map[string][]byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for n, b := range files {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
		tw.Write(b)
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func TestStageBundle(t *testing.T) {
	priv := testKey(t)
	dir := t.TempDir()
	raw, sig := release(t, priv, "1.3.0", []byte("PROGRAM"))
	name := "sipdeck-" + Platform()
	m, err := StageBundle(dir, bytes.NewReader(bundle(t, map[string][]byte{"manifest.json": raw, "manifest.json.sig": []byte(sig), "dir/" + name: []byte("PROGRAM")})))
	if err != nil || m.Version != "1.3.0" {
		t.Fatal(m, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "staged", "sipdeck")); string(b) != "PROGRAM" {
		t.Fatal("binary not staged")
	}
	if _, err := StageBundle(dir, bytes.NewReader(bundle(t, map[string][]byte{"manifest.json": raw, "manifest.json.sig": []byte(sig), name: []byte("OTHER!!")}))); err == nil {
		t.Fatal("swapped binary accepted")
	}
	if _, err := StageBundle(dir, bytes.NewReader(bundle(t, map[string][]byte{"manifest.json": raw, name: []byte("PROGRAM")}))); err == nil {
		t.Fatal("unsigned bundle accepted")
	}
	if _, err := StageBundle(dir, strings.NewReader("not gzip")); err == nil {
		t.Fatal("junk accepted")
	}
}

func TestLatestFromGitHub(t *testing.T) {
	priv := testKey(t)
	bin := []byte("NEWPROGRAM")
	raw, sig := release(t, priv, "2.0.0", bin)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			json.NewEncoder(w).Encode(map[string]any{"assets": []map[string]string{
				{"name": "manifest.json", "browser_download_url": srv.URL + "/m"},
				{"name": "manifest.json.sig", "browser_download_url": srv.URL + "/s"},
				{"name": "sipdeck-" + Platform(), "browser_download_url": srv.URL + "/b"}}})
		case "/m":
			w.Write(raw)
		case "/s":
			w.Write([]byte(sig))
		case "/b":
			w.Write(bin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := &Source{API: srv.URL, Repo: "o/r"}
	rel, err := s.Latest(context.Background(), Keys())
	if err != nil || rel.Manifest.Version != "2.0.0" {
		t.Fatal(rel, err)
	}
	dir := t.TempDir()
	if err := s.Download(context.Background(), rel, dir); err != nil {
		t.Fatal(err)
	}
	if StagedManifest(dir) == nil {
		t.Fatal("not staged")
	}
}

func installer(t *testing.T, dir, exe, current string, selftest func(string) (string, error), boots func(ver string) bool) *Installer {
	running := current
	return &Installer{Dir: dir, Exe: exe, Current: current, Wait: 2 * time.Second,
		SelfTest: func(_ context.Context, bin string) (string, error) { return selftest(bin) },
		Restart: func(context.Context) error {
			b, _ := os.ReadFile(exe)
			running = strings.TrimPrefix(string(b), "PROGRAM ")
			if boots(running) {
				Booted(dir, running)
			}
			return nil
		}}
}

func TestInstallAndRollback(t *testing.T) {
	priv := testKey(t)
	dir, bindir := t.TempDir(), t.TempDir()
	exe := filepath.Join(bindir, "sipdeck")
	os.WriteFile(exe, []byte("PROGRAM 1.0.0"), 0o755)
	newBin := []byte("PROGRAM 1.1.0")
	raw, sig := release(t, priv, "1.1.0", newBin)
	if err := Stage(dir, raw, sig, newBin); err != nil {
		t.Fatal(err)
	}
	Request(dir, "install")
	in := installer(t, dir, exe, "1.0.0", func(bin string) (string, error) {
		b, _ := os.ReadFile(bin)
		return "sipdeck selftest ok " + strings.TrimPrefix(string(b), "PROGRAM "), nil
	}, func(string) bool { return true })
	if err := in.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "PROGRAM 1.1.0" {
		t.Fatal("not installed:", string(b))
	}
	if b, _ := os.ReadFile(exe + ".prev"); string(b) != "PROGRAM 1.0.0" {
		t.Fatal("previous not kept")
	}
	if r := LastResult(dir); r == nil || !r.OK || r.To != "1.1.0" {
		t.Fatal("result", r)
	}
	if Pending(dir) != "" {
		t.Fatal("request not cleared")
	}
	// Installing the same release again is refused (no downgrade/replay).
	Stage(dir, raw, sig, newBin)
	in.Current = "1.1.0"
	if err := in.Install(context.Background()); err == nil {
		t.Fatal("same version installed again")
	}
	// Roll back.
	if err := in.Rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "PROGRAM 1.0.0" {
		t.Fatal("rollback didn't restore:", string(b))
	}
	if r := LastResult(dir); !r.OK || r.To != "1.0.0" {
		t.Fatal("rollback result", r)
	}
}

func TestInstallFailures(t *testing.T) {
	priv := testKey(t)
	dir, bindir := t.TempDir(), t.TempDir()
	exe := filepath.Join(bindir, "sipdeck")
	os.WriteFile(exe, []byte("PROGRAM 1.0.0"), 0o755)
	newBin := []byte("PROGRAM 1.1.0")
	raw, sig := release(t, priv, "1.1.0", newBin)
	ok := func(bin string) (string, error) { return "sipdeck selftest ok 1.1.0", nil }

	// Self-test fails: nothing changes.
	Stage(dir, raw, sig, newBin)
	in := installer(t, dir, exe, "1.0.0", func(string) (string, error) { return "panic: boom", errors.New("exit 2") }, func(string) bool { return true })
	if err := in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "self-test") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "PROGRAM 1.0.0" {
		t.Fatal("changed after failed self-test")
	}

	// Staged binary swapped after the service verified it: refused.
	os.WriteFile(filepath.Join(dir, "staged", "sipdeck"), []byte("PROGRAM EVIL!"), 0o640)
	in = installer(t, dir, exe, "1.0.0", ok, func(string) bool { return true })
	if err := in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "doesn't match") {
		t.Fatal("tampered staged binary:", err)
	}

	// Staged manifest re-signed by someone else: refused.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	Stage(dir, raw, sig, newBin)
	os.WriteFile(filepath.Join(dir, "staged", "manifest.json.sig"), []byte(Sign(other, raw)), 0o640)
	if err := in.Install(context.Background()); !errors.Is(err, ErrSignature) && (err == nil || !strings.Contains(err.Error(), "signature")) {
		t.Fatal("foreign signature:", err)
	}

	// New version doesn't start: the old one is put back.
	Stage(dir, raw, sig, newBin)
	in = installer(t, dir, exe, "1.0.0", ok, func(v string) bool { return v != "1.1.0" })
	if err := in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "put back") {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "PROGRAM 1.0.0" {
		t.Fatal("not rolled back:", string(b))
	}
	if r := LastResult(dir); r.OK {
		t.Fatal("result should say it failed")
	}
}

func TestInstallRefusesSymlinks(t *testing.T) {
	priv := testKey(t)
	dir, bindir := t.TempDir(), t.TempDir()
	exe := filepath.Join(bindir, "sipdeck")
	os.WriteFile(exe, []byte("PROGRAM 1.0.0"), 0o755)
	newBin := []byte("PROGRAM 1.1.0")
	raw, sig := release(t, priv, "1.1.0", newBin)
	Stage(dir, raw, sig, newBin)
	real := filepath.Join(t.TempDir(), "elsewhere")
	os.WriteFile(real, newBin, 0o644)
	os.Remove(filepath.Join(dir, "staged", "sipdeck"))
	os.Symlink(real, filepath.Join(dir, "staged", "sipdeck"))
	in := installer(t, dir, exe, "1.0.0", func(string) (string, error) { return "sipdeck selftest ok 1.1.0", nil }, func(string) bool { return true })
	if err := in.Install(context.Background()); err == nil {
		t.Fatal("followed a symlink in the staging folder")
	}
}
