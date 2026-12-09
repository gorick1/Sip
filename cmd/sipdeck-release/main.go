// sipdeck-release makes and signs SipDeck releases. Keep the private key
// off the PBX (a laptop or a USB stick).
//
//	sipdeck-release keygen -out release.key
//	sipdeck-release sign -key release.key -version 1.2.0 -notes notes.txt -out dist dist/sipdeck-linux-amd64 dist/sipdeck-linux-arm64
//	sipdeck-release verify -pub BASE64 dist/manifest.json
package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/update"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: sipdeck-release keygen|sign|verify (see -h on each)")
	os.Exit(2)
}

func keygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	out := fs.String("out", "sipdeck-release.key", "private key file to write (0600)")
	fs.Parse(args)
	if _, err := os.Stat(*out); err == nil {
		return fmt.Errorf("%s already exists", *out)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Println("Private key written to", *out, "- keep it offline and backed up.")
	fmt.Println("Public key (put it in internal/update/keys.go):")
	fmt.Println(base64.StdEncoding.EncodeToString(pub))
	return nil
}

func readKey(path string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s isn't a release key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

var rePlat = regexp.MustCompile(`^sipdeck-([a-z0-9]+-[a-z0-9]+)$`)

func sign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	keyPath := fs.String("key", "sipdeck-release.key", "private key")
	version := fs.String("version", "", "release version, e.g. 1.2.0")
	notesPath := fs.String("notes", "", "file with release notes (optional)")
	outDir := fs.String("out", "dist", "output folder")
	fs.Parse(args)
	if _, ok := update.ParseVersion(*version); !ok {
		return fmt.Errorf("-version must look like 1.2.0")
	}
	priv, err := readKey(*keyPath)
	if err != nil {
		return err
	}
	m := update.Manifest{Version: strings.TrimPrefix(*version, "v"), Date: time.Now().UTC().Truncate(time.Second), Files: map[string]update.File{}}
	if *notesPath != "" {
		b, err := os.ReadFile(*notesPath)
		if err != nil {
			return err
		}
		m.Notes = strings.TrimSpace(string(b))
	}
	bins := map[string][]byte{}
	for _, p := range fs.Args() {
		name := filepath.Base(p)
		mm := rePlat.FindStringSubmatch(name)
		if mm == nil {
			return fmt.Errorf("%s: binaries must be named sipdeck-<os>-<arch>", p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		m.Files[mm[1]] = update.File{Name: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(b))}
		bins[mm[1]] = b
	}
	if len(m.Files) == 0 {
		return fmt.Errorf("give at least one binary")
	}
	raw, _ := json.MarshalIndent(m, "", "  ")
	sig := update.Sign(priv, raw)
	if _, err := update.Verify(raw, sig, []ed25519.PublicKey{priv.Public().(ed25519.PublicKey)}); err != nil {
		return err
	}
	os.MkdirAll(*outDir, 0o755)
	if err := os.WriteFile(filepath.Join(*outDir, "manifest.json"), raw, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*outDir, "manifest.json.sig"), []byte(sig+"\n"), 0o644); err != nil {
		return err
	}
	// One bundle per platform, for uploading in the web page.
	for plat, f := range m.Files {
		bundle := filepath.Join(*outDir, fmt.Sprintf("sipdeck-%s-%s.tar.gz", m.Version, plat))
		if err := writeBundle(bundle, map[string][]byte{"manifest.json": raw, "manifest.json.sig": []byte(sig + "\n"), f.Name: bins[plat]}); err != nil {
			return err
		}
		fmt.Println("wrote", bundle)
	}
	fmt.Println("signed", m.Version, "for", len(m.Files), "platform(s)")
	return nil
}

func writeBundle(path string, files map[string][]byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"manifest.json", "manifest.json.sig"} {
		if err := addFile(tw, name, files[name]); err != nil {
			return err
		}
		delete(files, name)
	}
	for name, b := range files {
		if err := addFile(tw, name, b); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

func addFile(tw *tar.Writer, name string, b []byte) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(b)), ModTime: time.Now(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err := tw.Write(b)
	return err
}

func verify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	pub := fs.String("pub", "", "base64 public key (default: the keys built into SipDeck)")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("give the manifest.json path")
	}
	raw, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(fs.Arg(0) + ".sig")
	if err != nil {
		return err
	}
	keys := update.Keys()
	if *pub != "" {
		update.KeyList = *pub
		keys = update.Keys()
	}
	m, err := update.Verify(raw, string(sig), keys)
	if err != nil {
		return err
	}
	fmt.Println("OK:", m.Version)
	return nil
}
