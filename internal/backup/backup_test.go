package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

const pass = "correct horse battery"

var hash, _ = auth.HashPassword("correct horse battery")

func defaultsJSON() string {
	b, _ := json.Marshal(store.Defaults())
	return string(b)
}

func roundTrip(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := Encrypt(&buf, pass)
	if err != nil {
		t.Fatal(err)
	}
	// Odd write sizes exercise chunk boundaries.
	for p := data; len(p) > 0; {
		n := 7777
		if n > len(p) {
			n = len(p)
		}
		w.Write(p[:n])
		p = p[n:]
	}
	w.Close()
	r, err := Decrypt(bytes.NewReader(buf.Bytes()), pass)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("len %d: %v", len(data), err)
	}
	return out
}

func TestCryptRoundTrip(t *testing.T) {
	for _, n := range []int{0, 1, chunkSize - 1, chunkSize, chunkSize + 1, 3*chunkSize + 5} {
		data := make([]byte, n)
		rand.Read(data)
		if out := roundTrip(t, data); !bytes.Equal(out, data) {
			t.Fatalf("size %d mismatch", n)
		}
	}
}

func TestCryptTamper(t *testing.T) {
	data := make([]byte, 2*chunkSize+100)
	rand.Read(data)
	var buf bytes.Buffer
	w, _ := Encrypt(&buf, pass)
	w.Write(data)
	w.Close()
	enc := buf.Bytes()
	read := func(b []byte, p string) error {
		r, err := Decrypt(bytes.NewReader(b), p)
		if err != nil {
			return err
		}
		_, err = io.ReadAll(r)
		return err
	}
	if err := read(enc, "wrong passphrase!"); !errors.Is(err, ErrPassphrase) {
		t.Fatal("wrong passphrase:", err)
	}
	flip := append([]byte{}, enc...)
	flip[len(flip)/2] ^= 1
	if err := read(flip, pass); !errors.Is(err, ErrPassphrase) {
		t.Fatal("flipped bit:", err)
	}
	hdr := len(magic) + saltSize
	// Drop the final chunk: the new last chunk was sealed as non-final.
	if err := read(enc[:hdr+2*(chunkSize+16)], pass); !errors.Is(err, ErrPassphrase) {
		t.Fatal("dropped tail:", err)
	}
	if err := read(enc[:len(enc)-5], pass); !errors.Is(err, ErrPassphrase) {
		t.Fatal("truncated:", err)
	}
	if err := read([]byte("PK\x03\x04 not a backup at all"), pass); !errors.Is(err, ErrNotBackup) {
		t.Fatal("not a backup:", err)
	}
	if _, err := Encrypt(io.Discard, "short"); err == nil {
		t.Fatal("short passphrase accepted")
	}
}

func write(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func testState(t *testing.T) *store.State {
	st := store.Defaults()
	st.Extensions = append(st.Extensions, store.Extension{ID: "0123456789abcdef", Number: "101", Name: "Kitchen", Secret: "s3cretS3cretS3cretS3cret", Codecs: []string{"ulaw"}, MaxContacts: 1})
	st.Users = append(st.Users, store.User{ID: "1111111111111111", Username: "garrett", PasswordHash: hash})
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestArchive(t *testing.T) {
	root := t.TempDir()
	src := Sources{DataDir: filepath.Join(root, "data"), SoundsDir: filepath.Join(root, "snd"), VoicemailDir: filepath.Join(root, "vm")}
	write(t, filepath.Join(src.DataDir, "calls", "calls-2026-12.jsonl"), `{"id":"a"}`)
	write(t, filepath.Join(src.DataDir, "tls", "cert.pem"), "CERT")
	write(t, filepath.Join(src.DataDir, "tmp", "junk"), "junk")
	write(t, filepath.Join(src.DataDir, "setup-token"), "tok")
	write(t, filepath.Join(src.DataDir, "backup-passphrase"), pass)
	write(t, filepath.Join(src.SoundsDir, "abc.wav"), "RIFF")
	write(t, filepath.Join(src.VoicemailDir, "101", "INBOX", "msg0000.wav"), "VM")
	st := testState(t)

	for _, vm := range []bool{true, false} {
		var buf bytes.Buffer
		m, err := Create(context.Background(), &buf, pass, st, src, Options{Voicemail: vm})
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(buf.Bytes(), []byte("Kitchen")) || bytes.Contains(buf.Bytes(), []byte("s3cret")) {
			t.Fatal("backup is not encrypted")
		}
		wantFiles := 3
		if vm {
			wantFiles = 4
		}
		if m.Files != wantFiles || m.Counts["extensions"] != 1 {
			t.Fatalf("manifest %+v", m)
		}
		if _, err := Stage(bytes.NewReader(buf.Bytes()), "not the passphrase", filepath.Join(root, "stage")); !errors.Is(err, ErrPassphrase) {
			t.Fatal("staged with a wrong passphrase:", err)
		}
		sg, err := Stage(bytes.NewReader(buf.Bytes()), pass, filepath.Join(root, "stage"))
		if err != nil {
			t.Fatal(err)
		}
		if sg.Manifest.Voicemail != vm || len(sg.State.Extensions) != 1 || sg.State.Extensions[0].Secret != st.Extensions[0].Secret {
			t.Fatalf("staged %+v", sg.Manifest)
		}
		for _, bad := range []string{"data/tmp/junk", "data/setup-token", "data/backup-passphrase"} {
			if _, err := os.Stat(filepath.Join(sg.Dir, bad)); err == nil {
				t.Fatalf("%s was backed up", bad)
			}
		}
		dst := Sources{DataDir: filepath.Join(root, "new", "data"), SoundsDir: filepath.Join(root, "new", "snd"), VoicemailDir: filepath.Join(root, "new", "vm")}
		n, err := sg.RestoreFiles(dst)
		if err != nil || n != wantFiles {
			t.Fatal(n, err)
		}
		if b, _ := os.ReadFile(filepath.Join(dst.DataDir, "calls", "calls-2026-12.jsonl")); string(b) != `{"id":"a"}` {
			t.Fatal("calls not restored")
		}
		_, err = os.Stat(filepath.Join(dst.VoicemailDir, "101", "INBOX", "msg0000.wav"))
		if (err == nil) != vm {
			t.Fatal("voicemail restore mismatch", vm, err)
		}
		sg.Remove()
		os.RemoveAll(filepath.Join(root, "new"))
	}
}

// evil builds an encrypted archive by hand.
func evil(t *testing.T, entries func(tw *tar.Writer)) []byte {
	var buf bytes.Buffer
	ew, _ := Encrypt(&buf, pass)
	gz := gzip.NewWriter(ew)
	tw := tar.NewWriter(gz)
	entries(tw)
	tw.Close()
	gz.Close()
	ew.Close()
	return buf.Bytes()
}

func file(tw *tar.Writer, name, body string) {
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg})
	tw.Write([]byte(body))
}

func TestStageRefusesBadEntries(t *testing.T) {
	tmp := t.TempDir()
	good := func(tw *tar.Writer) {
		file(tw, "manifest.json", `{"format":1,"app":"sipdeck"}`)
		file(tw, "state.json", defaultsJSON())
	}
	for _, name := range []string{"../evil", "data/../../evil", "/etc/passwd", "data/tmp/x", "data/calls", "other/file", "data//calls/x", `sounds\..\x`} {
		b := evil(t, func(tw *tar.Writer) { good(tw); file(tw, name, "x") })
		if _, err := Stage(bytes.NewReader(b), pass, tmp); err == nil {
			t.Errorf("entry %q accepted", name)
		}
	}
	b := evil(t, func(tw *tar.Writer) {
		good(tw)
		tw.WriteHeader(&tar.Header{Name: "sounds/link", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink})
	})
	if _, err := Stage(bytes.NewReader(b), pass, tmp); err == nil {
		t.Error("symlink accepted")
	}
	b = evil(t, func(tw *tar.Writer) { good(tw); file(tw, "sounds/a.wav", "1"); file(tw, "sounds/a.wav", "2") })
	if _, err := Stage(bytes.NewReader(b), pass, tmp); err == nil {
		t.Error("duplicate accepted")
	}
	b = evil(t, func(tw *tar.Writer) {
		file(tw, "manifest.json", `{"format":1,"app":"sipdeck"}`)
		file(tw, "state.json", `{"extensions":[{"id":"bad id","number":"x"}]}`)
	})
	if _, err := Stage(bytes.NewReader(b), pass, tmp); err == nil || !strings.Contains(err.Error(), "isn't valid") {
		t.Error("invalid state accepted:", err)
	}
	b = evil(t, func(tw *tar.Writer) {
		file(tw, "manifest.json", `{"format":2,"app":"sipdeck"}`)
		file(tw, "state.json", defaultsJSON())
	})
	if _, err := Stage(bytes.NewReader(b), pass, tmp); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Error("future format accepted:", err)
	}
	if ents, _ := os.ReadDir(tmp); len(ents) != 0 {
		t.Errorf("staging directories left behind: %d", len(ents))
	}
	b = evil(t, func(tw *tar.Writer) { good(tw); file(tw, "sounds/sub/a.wav", "1") })
	sg, err := Stage(bytes.NewReader(b), pass, tmp)
	if err != nil {
		t.Fatal(err)
	}
	sg.Remove()
}

func TestVersions(t *testing.T) {
	v := &Versions{Dir: t.TempDir(), Keep: 3}
	st := testState(t)
	ver, err := v.Save(st, "garrett", "", nil)
	if err != nil || ver == nil || ver.Summary != "First saved version" {
		t.Fatal(ver, err)
	}
	if again, _ := v.Save(st, "garrett", "", nil); again != nil {
		t.Fatal("unchanged config saved again")
	}
	// Changes outside the configuration (accounts, contacts) don't make a version.
	st.Users = append(st.Users, store.User{ID: "2222222222222222", Username: "sam", PasswordHash: hash})
	st.Contacts = append(st.Contacts, store.Contact{ID: "3333333333333333", Name: "Aunt May", Numbers: []store.ContactNumber{{Label: "mobile", Number: "5551112222"}}})
	if again, _ := v.Save(st, "garrett", "", nil); again != nil {
		t.Fatal("account change made a version")
	}
	first := ver.ID
	st2 := store.Snapshot(st)
	st2.Extensions[0].Name = "Kitchen phone"
	st2.Extensions[0].Secret = "anotherSecretAnotherSecret"
	st2.Extensions = append(st2.Extensions, store.Extension{ID: "0123456789abcde0", Number: "102", Name: "Office", Secret: "s3cretS3cretS3cretS3cre2", Codecs: []string{"ulaw"}, MaxContacts: 1})
	st2.Settings.RingSeconds = 40
	ver2, err := v.Save(st2, "sam", "", nil)
	if err != nil || ver2 == nil {
		t.Fatal(err)
	}
	if !strings.Contains(ver2.Summary, "102 · Office added") {
		t.Fatalf("summary %q", ver2.Summary)
	}
	_, cfg, prev, err := v.Get(ver2.ID)
	if err != nil || prev == nil {
		t.Fatal(err)
	}
	cs := Diff(prev, cfg)
	var sawSecret, sawRing bool
	for _, c := range cs {
		for _, f := range c.Fields {
			if f.Field == "secret" {
				sawSecret = f.From == "(hidden)" && f.To == "(hidden)"
			}
			if f.Field == "ring seconds" {
				sawRing = f.From == "25" && f.To == "40"
			}
		}
	}
	if !sawSecret || !sawRing {
		t.Fatalf("diff %+v", cs)
	}
	if list := v.List(); len(list) != 2 || list[0].ID != ver2.ID || list[0].User != "sam" {
		t.Fatalf("list %+v", list)
	}
	// Roll back: configuration returns, accounts and contacts stay.
	cur := store.Snapshot(st2)
	cur.Users = st.Users
	cur.Contacts = st.Contacts
	back, _, err := v.Rollback(first, cur)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Extensions) != 1 || back.Extensions[0].Name != "Kitchen" || back.Settings.RingSeconds != 25 || len(back.Users) != 2 || len(back.Contacts) != 1 {
		t.Fatalf("rollback %+v", back.Extensions)
	}
	if err := back.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := v.Rollback("../../etc/passwd", cur); err == nil {
		t.Fatal("bad id accepted")
	}
	// Keep prunes the oldest.
	for i := 0; i < 3; i++ {
		st2.Settings.RingSeconds = 30 + i
		v.Save(st2, "x", "", nil)
	}
	if list := v.List(); len(list) != 3 {
		t.Fatalf("kept %d", len(list))
	}
}

// Going back to an older version must not close the window that lets 911
// call back, and the window is no configuration change.
func TestVersionsKeepEmergencyWindow(t *testing.T) {
	v := &Versions{Dir: t.TempDir()}
	st := testState(t)
	ver, err := v.Save(st, "garrett", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(2 * time.Hour).UTC()
	cur := store.Snapshot(st)
	cur.EmergencyUntil = &until
	if again, _ := v.Save(cur, "garrett", "", nil); again != nil {
		t.Error("a 911 call made a version")
	}
	if d := Diff(st, cur); len(d) != 0 {
		t.Errorf("shown as a change: %+v", d)
	}
	back, _, err := v.Rollback(ver.ID, cur)
	if err != nil || back.EmergencyUntil == nil || !back.EmergencyUntil.Equal(until) {
		t.Fatalf("window after rollback: %v %v", back.EmergencyUntil, err)
	}
}

func TestScheduler(t *testing.T) {
	root := t.TempDir()
	stDir := filepath.Join(root, "data")
	s, err := store.Open(stDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Update(false, func(st *store.State) error {
		st.Backup.Keep = 2
		st.Backup.Enabled = true
		st.Backup.Hour = 3
		return nil
	})
	sc := &Scheduler{Store: s, Src: Sources{DataDir: stDir}, TZ: time.UTC}
	if _, err := sc.RunNow(context.Background(), true); err == nil {
		t.Fatal("ran without a passphrase")
	}
	if l := sc.Last(); l == nil || l.OK || !strings.Contains(l.Error, "passphrase") {
		t.Fatalf("last %+v", l)
	}
	if err := sc.SetPassphrase("short"); err == nil {
		t.Fatal("short passphrase accepted")
	}
	if err := sc.SetPassphrase(pass); err != nil || !sc.HasPassphrase() {
		t.Fatal(err)
	}
	fi, _ := os.Stat(filepath.Join(stDir, "backup-passphrase"))
	if fi.Mode().Perm() != 0o600 {
		t.Fatal("passphrase file mode", fi.Mode())
	}
	share := filepath.Join(root, "share")
	s.Update(false, func(st *store.State) error { st.Backup.CopyDir = share; return nil })
	res, err := sc.RunNow(context.Background(), true)
	if err != nil || !res.OK || res.Copied || !strings.Contains(res.CopyError, "mounted") {
		t.Fatalf("missing share: %+v %v", res, err)
	}
	if _, err := os.Stat(share); err == nil {
		t.Fatal("share folder was created")
	}
	os.Mkdir(share, 0o700)
	time.Sleep(1100 * time.Millisecond)
	res, err = sc.RunNow(context.Background(), true)
	if err != nil || !res.Copied || res.Warning == "" {
		t.Fatalf("copy: %+v %v", res, err)
	}
	f, err := sc.Open(res.File)
	if err != nil {
		t.Fatal(err)
	}
	sg, err := Stage(f, pass, filepath.Join(root, "stage"))
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	sg.Remove()
	time.Sleep(1100 * time.Millisecond)
	sc.RunNow(context.Background(), true)
	if n := len(sc.List()); n != 2 {
		t.Fatalf("kept %d", n)
	}
	if ents, _ := os.ReadDir(share); len(ents) != 2 {
		t.Fatalf("share kept %d", len(ents))
	}
	if _, err := sc.Open("../state.json"); err == nil {
		t.Fatal("opened a file outside the backups")
	}
	// The nightly tick runs once at the configured hour.
	sc.lastDay = ""
	before := len(sc.List())
	os.RemoveAll(sc.Dir())
	sc.tick(context.Background(), time.Date(2026, 12, 9, 2, 59, 0, 0, time.UTC))
	if len(sc.List()) != 0 {
		t.Fatal("ran at the wrong hour")
	}
	sc.tick(context.Background(), time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC))
	sc.tick(context.Background(), time.Date(2026, 12, 9, 3, 30, 0, 0, time.UTC))
	if n := len(sc.List()); n != 1 || before == 0 {
		t.Fatalf("nightly runs %d", n)
	}
}

// A rollback must not bring back an agreement or a cell number that changed.
func TestRollbackKeepsCurrentTextingFlags(t *testing.T) {
	now := time.Now()
	cur := &store.State{Extensions: []store.Extension{{ID: "aaaaaaaaaaaaaaaa", Cell: "+15555550222", TextsAgreed: false}}}
	old := &store.State{Extensions: []store.Extension{
		{ID: "aaaaaaaaaaaaaaaa", Cell: "+15555550111", TextsAgreed: true, TextsAgreedAt: &now},
		{ID: "bbbbbbbbbbbbbbbb", Cell: "+15555550333", TextsAgreed: true, TextsAgreedAt: &now},
	}}
	keepCurrent(old, cur)
	a, b := old.Extensions[0], old.Extensions[1]
	if a.Cell != "+15555550222" || a.TextsAgreed || a.TextsAgreedAt != nil {
		t.Errorf("a person who said no is back: %+v", a)
	}
	if b.Cell != "" || b.TextsAgreed {
		t.Errorf("a person who isn't here now came back with a cell: %+v", b)
	}
}

// A full restore keeps the current people's texting state; a person who
// isn't here (a fresh install) keeps the backup's.
func TestRestoreKeepsCurrentTexting(t *testing.T) {
	now := time.Now()
	cur := &store.State{Extensions: []store.Extension{{ID: "aaaaaaaaaaaaaaaa", Cell: "+15555550222"}}}
	bk := &store.State{Extensions: []store.Extension{
		{ID: "aaaaaaaaaaaaaaaa", Cell: "+15555550111", TextsAgreed: true, TextsAgreedAt: &now},
		{ID: "bbbbbbbbbbbbbbbb", Cell: "+15555550333", TextsAgreed: true, TextsAgreedAt: &now},
	}}
	KeepTexting(bk, cur, false)
	if a := bk.Extensions[0]; a.Cell != "+15555550222" || a.TextsAgreed {
		t.Errorf("restore revived an agreement: %+v", a)
	}
	if b := bk.Extensions[1]; b.Cell != "+15555550333" || !b.TextsAgreed {
		t.Errorf("a person not here lost the backup's values: %+v", b)
	}
	KeepTexting(bk, &store.State{}, false) // fresh install
	if !bk.Extensions[1].TextsAgreed {
		t.Error("fresh install should keep the backup")
	}
}

// A rollback or restore must not bring back a tool token that was revoked.
func TestRollbackKeepsCurrentToolTokens(t *testing.T) {
	now := time.Now()
	cur := &store.State{Assistants: []store.Assistant{{ID: "aaaaaaaaaaaaaaaa", ToolTokenHash: "new", ToolTokenAt: &now, Integrations: map[string]string{"send_alert": "i2"}}}}
	mk := func() *store.State {
		return &store.State{Assistants: []store.Assistant{
			{ID: "aaaaaaaaaaaaaaaa", ToolTokenHash: "old", Integrations: map[string]string{"send_alert": "i1"}},
			{ID: "bbbbbbbbbbbbbbbb", ToolTokenHash: "other"},
		}}
	}
	old := mk()
	keepCurrent(old, cur)
	a, b := old.Assistants[0], old.Assistants[1]
	if a.ToolTokenHash != "new" || a.ToolTokenAt == nil || a.Integrations["send_alert"] != "i2" {
		t.Errorf("a rollback brought back an old token: %+v", a)
	}
	if b.ToolTokenHash != "" {
		t.Errorf("an assistant that isn't here now came back with a token: %+v", b)
	}
	bk := mk()
	KeepToolTokens(bk, cur, false)
	if bk.Assistants[0].ToolTokenHash != "new" || bk.Assistants[1].ToolTokenHash != "" {
		t.Errorf("restore: an assistant removed here came back with its token: %+v", bk.Assistants)
	}
	fresh := mk()
	KeepToolTokens(fresh, &store.State{}, false)
	if fresh.Assistants[1].ToolTokenHash != "other" {
		t.Errorf("a fresh box lost the backup's tokens: %+v", fresh.Assistants)
	}
}
