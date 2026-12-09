package voicemail

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/mail"
	"github.com/gorick1/Sip/internal/store"
)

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
