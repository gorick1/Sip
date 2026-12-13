package web

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/voicemail"
)

func TestVoicemailInbox(t *testing.T) {
	s, h := newTestServer(t)
	s.Cfg.VoicemailDir = t.TempDir()
	err := s.Store.Update(false, func(st *store.State) error {
		for _, e := range []store.Extension{{Number: "100", Name: "Kitchen", Voicemail: true}, {Number: "101", Name: "Office", Voicemail: true}, {Number: "102", Name: "Garage"}} {
			e.ID, e.Secret, e.VMPin, e.Codecs, e.MaxContacts = store.NewID(), "Abcdefgh12345678", "1234", []string{"ulaw"}, 1
			st.Extensions = append(st.Extensions, e)
		}
		st.Contacts = append(st.Contacts, store.Contact{ID: store.NewID(), Name: "Mom", Numbers: []store.ContactNumber{{Label: "mobile", Number: "+15551112222"}}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	put := func(box, folder, id, caller string, at int) {
		dir := filepath.Join(s.Cfg.VoicemailDir, box, folder)
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, id+".txt"), []byte(fmt.Sprintf("[message]\ncallerid=%s\norigtime=%d\nduration=9\n", caller, at)), 0o600)
	}
	put("100", "INBOX", "msg0000", `"WIRELESS CALLER" <+15551112222>`, 1000)
	put("101", "Old", "msg0000", `"Dentist" <+15556667777>`, 3000)
	put("100", "INBOX", "msg0001", `"Office" <101>`, 2000)
	put("101", "INBOX", "msg0000", `Unknown`, 500)
	put("102", "INBOX", "msg0000", `"Hidden" <103>`, 9000) // voicemail is off

	// Signed out: nothing.
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "https://"+testHost+"/api/voicemail", nil)
	r.Host = testHost
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("signed out: %d", w.Code)
	}

	rec, _ := login(t, h, "admin", "correct horse battery").do("GET", "/api/voicemail", nil)
	var got []inboxMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != 200 || err != nil {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	want := []string{"Office|Dentist|+15556667777", "Kitchen|Office|101", "Kitchen|Mom|+15551112222", "Office||"}
	if len(got) != len(want) {
		t.Fatalf("got %d messages: %s", len(got), rec.Body)
	}
	for i, m := range got {
		if x := m.BoxName + "|" + m.From + "|" + m.Number; x != want[i] {
			t.Errorf("message %d: %s, want %s", i, x, want[i])
		}
	}
}

// A shared box shows up once in the inbox, the box list and the mail page,
// however many people use it, and its messages can be listed.
func TestSharedMailboxInInbox(t *testing.T) {
	s, h := newTestServer(t)
	s.Cfg.VoicemailDir = t.TempDir()
	err := s.Store.Update(false, func(st *store.State) error {
		m := store.Mailbox{ID: store.NewID(), Number: "300", Name: "Family", PIN: "4321", Email: "family@example.com"}
		st.Mailboxes = append(st.Mailboxes, m)
		for _, e := range []store.Extension{{Number: "100", Name: "Kitchen"}, {Number: "101", Name: "Office"}} {
			e.ID, e.Secret, e.VMPin, e.Codecs, e.MaxContacts = store.NewID(), "Abcdefgh12345678", "1234", []string{"ulaw"}, 1
			e.Voicemail, e.MailboxID = true, m.ID
			st.Extensions = append(st.Extensions, e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.Cfg.VoicemailDir, "300", "INBOX")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "msg0000.txt"), []byte("[message]\ncallerid=\"Dentist\" <+15556667777>\norigtime=1000\nduration=9\n"), 0o600)

	c := login(t, h, "admin", "correct horse battery")
	rec, _ := c.do("GET", "/api/voicemail", nil)
	var got []inboxMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != 200 || err != nil {
		t.Fatalf("%d %v %s", rec.Code, err, rec.Body)
	}
	if len(got) != 1 || got[0].BoxName != "Family" || got[0].Mailbox != "300" {
		t.Fatalf("inbox: %s", rec.Body)
	}
	rec, _ = c.do("GET", "/api/voicemail/300", nil)
	var list []voicemail.Message
	if err := json.Unmarshal(rec.Body.Bytes(), &list); rec.Code != 200 || err != nil || len(list) != 1 {
		t.Fatalf("list: %d %v %s", rec.Code, err, rec.Body)
	}
	n := 0
	for _, b := range s.mailView()["mailboxes"].([]map[string]any) {
		if b["number"] == "300" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("mail page lists box 300 %d times", n)
	}
}
