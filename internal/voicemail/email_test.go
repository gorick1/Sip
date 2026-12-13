package voicemail

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/mail"
	"github.com/gorick1/Sip/internal/speech"
	"github.com/gorick1/Sip/internal/store"
)

// shareBox puts both people (100 and 101) on a new shared box 300 with the
// given address.
func shareBox(t *testing.T, ml *Mailer, email string) {
	t.Helper()
	err := ml.Store.Update(false, func(s *store.State) error {
		m := store.Mailbox{ID: store.NewID(), Number: "300", Name: "Family", PIN: "4321", Email: email}
		s.Mailboxes = append(s.Mailboxes, m)
		for i := range s.Extensions {
			s.Extensions[i].MailboxID = m.ID
		}
		s.Extensions[1].Email = "other@example.com"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A message in a shared box is e-mailed once, to the box's own address, not
// to each person who uses it.
func TestMailerSharedBox(t *testing.T) {
	ml, f, spool, now := setup(t, true)
	shareBox(t, ml, "family@example.com")
	ml.Scan(context.Background()) // first run
	writeMsg(t, spool, "300", "INBOX", 0, "1700000010-ab", `"Alice" <5551234>`, now.Add(-time.Minute), 20, []byte("wav"))
	ml.Scan(context.Background())
	ml.Scan(context.Background())
	if len(f.sent) != 1 {
		t.Fatalf("sent %d, want 1: %+v", len(f.sent), f.sent)
	}
	if m := f.sent[0]; len(m.To) != 1 || m.To[0] != "family@example.com" || !strings.Contains(m.Text, "Family (300)") {
		t.Fatalf("%+v", m)
	}
}

// With no address on the box, nobody gets it: not the people who use it.
func TestMailerSharedBoxWithoutAddress(t *testing.T) {
	ml, f, spool, now := setup(t, true)
	shareBox(t, ml, "")
	ml.Scan(context.Background())
	writeMsg(t, spool, "300", "INBOX", 0, "1700000011-ab", `"Alice" <5551234>`, now.Add(-time.Minute), 20, []byte("wav"))
	ml.Scan(context.Background())
	if len(f.sent) != 0 {
		t.Fatalf("sent to %+v", f.sent)
	}
}

// Both loops walk each box exactly once, however many people use a shared one.
func TestLoopsWalkEachBoxOnce(t *testing.T) {
	ml, _, _, _ := setup(t, true)
	shareBox(t, ml, "family@example.com")
	var nums []string
	var mails []box
	ml.Store.Read(func(st *store.State) { nums, mails = boxNumbers(st), mailBoxes(st) })
	if got := strings.Join(nums, ","); got != "100,101,300" {
		t.Errorf("transcriber walks %s", got)
	}
	if len(mails) != 3 || mails[2] != (box{"300", "Family", "family@example.com"}) {
		t.Errorf("mailer walks %+v", mails)
	}
	shareBox2 := func(email string) []box {
		ml.Store.Update(false, func(s *store.State) error { s.Mailboxes[0].Email = email; return nil })
		var m []box
		ml.Store.Read(func(st *store.State) { m = mailBoxes(st) })
		return m
	}
	for _, b := range shareBox2("") {
		if b.number == "300" {
			t.Errorf("a shared box with no address is still e-mailed: %+v", b)
		}
	}
}

// A message in a shared box is picked up by the transcriber.
func TestTranscriberReadsSharedBox(t *testing.T) {
	ml, _, spool, now := setup(t, true)
	shareBox(t, ml, "family@example.com")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var dials atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dials.Add(1)
			c.Close()
		}
	}()
	wav := make([]byte, 48)
	copy(wav, "RIFF")
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 8000)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	writeMsg(t, spool, "300", "INBOX", 0, "1700000012-ab", `"Alice" <5551234>`, now.Add(-time.Minute), 20, wav)
	tr := &Transcriber{Store: ml.Store, Spool: spool, Dir: t.TempDir(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Config: func() (speech.Config, bool) { return speech.Config{WhisperAddr: ln.Addr().String()}, true }, failed: map[string]time.Time{}}
	tr.scan(context.Background())
	if n := dials.Load(); n != 1 {
		t.Fatalf("transcribed %d times, want 1", n)
	}
}

type fakeSend struct {
	sent []mail.Message
	err  error
}

func (f *fakeSend) send(_ context.Context, _ store.MailSettings, m mail.Message) error {
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, m)
	return nil
}

func writeMsg(t *testing.T, spool, box, folder string, n int, msgID, caller string, at time.Time, dur int, wav []byte) {
	t.Helper()
	dir := filepath.Join(spool, box, folder)
	os.MkdirAll(dir, 0o700)
	base := filepath.Join(dir, fmt.Sprintf("msg%04d", n))
	txt := fmt.Sprintf("[message]\ncallerid=%s\norigtime=%d\nduration=%d\nmsg_id=%s\n", caller, at.Unix(), dur, msgID)
	os.WriteFile(base+".txt", []byte(txt), 0o600)
	os.WriteFile(base+".wav", wav, 0o600)
}

func setup(t *testing.T, enabled bool) (*Mailer, *fakeSend, string, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	err = st.Update(false, func(s *store.State) error {
		s.Extensions = append(s.Extensions,
			store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abcdefgh12345678", Voicemail: true, VMPin: "1234", Email: "me@example.com", Codecs: []string{"ulaw"}, MaxContacts: 1},
			store.Extension{ID: store.NewID(), Number: "101", Name: "Office", Secret: "Abcdefgh12345679", Voicemail: true, VMPin: "1234", Codecs: []string{"ulaw"}, MaxContacts: 1})
		s.Mail = store.MailSettings{Enabled: enabled, Host: "mail.example.com", Port: 587, Security: "starttls", From: "pbx@example.com", Attach: true, MaxAttachMB: 1}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	f := &fakeSend{}
	spool := filepath.Join(dir, "spool")
	os.MkdirAll(spool, 0o700)
	ml := &Mailer{Store: st, Spool: spool, StateFile: filepath.Join(dir, "data", "vm-mailed.json"), TZ: time.UTC,
		Send: f.send, Now: func() time.Time { return now }}
	return ml, f, spool, &now
}

func TestMailerNoBacklogThenSends(t *testing.T) {
	ml, f, spool, now := setup(t, true)
	writeMsg(t, spool, "100", "INBOX", 0, "1700000000-aa", `"Old" <555>`, now.Add(-time.Hour), 10, []byte("old"))
	ml.Scan(context.Background())
	if len(f.sent) != 0 {
		t.Fatal("backlog sent on first run")
	}
	if fi, err := os.Stat(ml.StateFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatal("state file not 0600")
	}
	writeMsg(t, spool, "100", "INBOX", 1, "1700000001-bb", `"Alice" <5551234>`, now.Add(-time.Minute), 75, []byte("RIFFwav"))
	writeMsg(t, spool, "101", "INBOX", 0, "1700000002-cc", `"Bob" <5550000>`, now.Add(-time.Minute), 5, []byte("x")) // no address
	ml.Scan(context.Background())
	if len(f.sent) != 1 {
		t.Fatalf("sent %d", len(f.sent))
	}
	m := f.sent[0]
	if m.To[0] != "me@example.com" || m.Subject != `Voicemail from "Alice" <5551234> (1:15)` {
		t.Fatalf("%+v", m)
	}
	if !strings.Contains(m.Text, "Kitchen (100)") || !strings.Contains(m.Text, "Wed 9 Dec 2026, 11:59") || len(m.Attachments) != 1 ||
		string(m.Attachments[0].Data) != "RIFFwav" || m.Attachments[0].Name != "voicemail-100-20261209-1159.wav" {
		t.Fatalf("%q %+v", m.Text, m.Attachments)
	}
	// Moving to Old (renamed file) doesn't send again; neither does a restart.
	os.Rename(filepath.Join(spool, "100", "INBOX", "msg0001.txt"), filepath.Join(spool, "100", "Old", "msg0000.txt"))
	ml2 := &Mailer{Store: ml.Store, Spool: spool, StateFile: ml.StateFile, Send: f.send, Now: ml.Now}
	ml.Scan(context.Background())
	ml2.Scan(context.Background())
	if len(f.sent) != 1 {
		t.Fatalf("sent again: %d", len(f.sent))
	}
	if st := ml.Status(); st.LastSent == nil || st.LastTo != "me@example.com" {
		t.Fatalf("status %+v", st)
	}
}

func TestMailerWaitsForTranscriptAndRetries(t *testing.T) {
	ml, f, spool, now := setup(t, true)
	ml.Scan(context.Background()) // first run
	transcript := ""
	ml.Transcribe = func() bool { return true }
	ml.Transcript = func(string) string { return transcript }
	writeMsg(t, spool, "100", "Urgent", 0, "1700000003-dd", "", now.Add(-30*time.Second), 3, make([]byte, 2<<20)) // too big to attach
	ml.Scan(context.Background())
	if len(f.sent) != 0 || ml.Status().Waiting != 1 {
		t.Fatal("didn't wait for the transcript")
	}
	transcript = "Hi, call me back."
	f.err = errors.New("connection refused")
	ml.Scan(context.Background())
	if len(f.sent) != 0 || ml.Status().LastError != "connection refused" {
		t.Fatalf("status %+v", ml.Status())
	}
	f.err = nil
	ml.Scan(context.Background()) // backoff: not yet
	if len(f.sent) != 0 {
		t.Fatal("retried too soon")
	}
	*now = now.Add(3 * time.Minute)
	ml.Scan(context.Background())
	if len(f.sent) != 1 {
		t.Fatal("not retried")
	}
	m := f.sent[0]
	if !strings.Contains(m.Text, "Hi, call me back.") || !strings.Contains(m.Text, "urgent") || !strings.Contains(m.Text, "too large") ||
		len(m.Attachments) != 0 || !strings.HasPrefix(m.Subject, "Voicemail from Unknown caller") {
		t.Fatalf("%+v", m)
	}
}

func TestMailerTranscriptTimeoutAndDisabled(t *testing.T) {
	ml, f, spool, now := setup(t, false)
	ml.Scan(context.Background())
	ml.Transcribe = func() bool { return true }
	ml.Transcript = func(string) string { return "" }
	writeMsg(t, spool, "100", "INBOX", 0, "1700000004-ee", "555", now.Add(-time.Minute), 3, []byte("a"))
	ml.Scan(context.Background()) // e-mail off: marked handled, never sent later
	ml.Store.Update(false, func(s *store.State) error { s.Mail.Enabled = true; return nil })
	writeMsg(t, spool, "100", "INBOX", 1, "1700000005-ff", "556", now.Add(-5*time.Minute), 3, []byte("b"))
	writeMsg(t, spool, "100", "INBOX", 2, "1700000006-ab", "557", now.Add(-48*time.Hour), 3, []byte("c")) // too old
	ml.Scan(context.Background())
	if len(f.sent) != 1 || !strings.Contains(f.sent[0].Subject, "556") || strings.Contains(f.sent[0].Text, "Transcript") {
		t.Fatalf("%+v", f.sent)
	}
}

func TestMailerGivesUp(t *testing.T) {
	ml, f, spool, now := setup(t, true)
	ml.Scan(context.Background())
	f.err = errors.New("550 rejected")
	writeMsg(t, spool, "100", "INBOX", 0, "1700000007-ac", "555", now.Add(-time.Minute), 3, []byte("a"))
	start := *now
	for i := 0; i < 40; i++ {
		ml.Scan(context.Background())
		*now = now.Add(70 * time.Minute)
	}
	_ = start
	b, _ := os.ReadFile(ml.StateFile)
	if !strings.Contains(string(b), "550 rejected") {
		t.Fatal("error not recorded")
	}
	f.err = nil
	ml.Scan(context.Background())
	if len(f.sent) != 0 {
		t.Fatal("sent after giving up")
	}
}
