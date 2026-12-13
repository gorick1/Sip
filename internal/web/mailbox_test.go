package web

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/store"
)

// Shared mailboxes are added, changed and removed like other lists. A blank
// PIN gets six digits, and removing a box someone uses says which box.
func TestSharedMailboxAPI(t *testing.T) {
	s, h := newTestServer(t)
	c := login(t, h, "admin", "correct horse battery")

	rec, box := c.do("POST", "/api/mailboxes", map[string]any{"number": " 300 ", "name": " Family ", "pin": "   ", "email": ""})
	if rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if !regexp.MustCompile(`^\d{6}$`).MatchString(box["pin"].(string)) || box["number"] != "300" || box["name"] != "Family" {
		t.Fatalf("created box: %v", box)
	}
	id := box["id"].(string)
	rec, got := c.do("PUT", "/api/mailboxes/"+id, map[string]any{"number": "300", "name": "Family", "pin": "4321", "email": "family@example.com"})
	if rec.Code != 200 || got["pin"] != "4321" {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}
	if rec, _ := c.do("POST", "/api/mailboxes", map[string]any{"number": "300", "name": "Twin"}); rec.Code != 422 {
		t.Fatalf("duplicate number: %d %s", rec.Code, rec.Body)
	}

	err := s.Store.Update(false, func(st *store.State) error {
		st.Extensions = append(st.Extensions, store.Extension{ID: store.NewID(), Number: "202", Name: "Room 202", Secret: "Abcdefgh12345678", VMPin: "1234", Codecs: []string{"ulaw"}, MaxContacts: 1, Voicemail: true, MailboxID: id})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, out := c.do("DELETE", "/api/mailboxes/"+id, nil)
	want := "Can't remove Family (300): Room 202 (202) is set to use a shared mailbox that is missing or about to be removed. Pick a different mailbox for Room 202 first."
	if rec.Code != 422 || out["error"] != want {
		t.Fatalf("delete in use: %d %s", rec.Code, rec.Body)
	}

	s.Store.Update(false, func(st *store.State) error { st.Extensions = nil; return nil })
	if rec, _ := c.do("DELETE", "/api/mailboxes/"+id, nil); rec.Code != 200 {
		t.Fatalf("delete free box: %d %s", rec.Code, rec.Body)
	}
	if n := len(s.Store.Snapshot().Mailboxes); n != 0 {
		t.Fatalf("%d boxes left", n)
	}
}

func TestMailboxNamedInAuditAndBackup(t *testing.T) {
	if describe("POST /api/mailboxes") != "Added shared mailbox" || describe("DELETE /api/mailboxes/{id}") != "Removed shared mailbox" {
		t.Fatal("audit wording")
	}
	st := &store.State{Mailboxes: []store.Mailbox{{ID: store.NewID()}, {ID: store.NewID()}}}
	if backup.Counts(st)["mailboxes"] != 2 {
		t.Fatal("backup counts")
	}
	pinBefore := &store.State{Mailboxes: []store.Mailbox{{ID: "aaaaaaaaaaaaaaaa", Number: "300", Name: "Family", PIN: "482913"}}}
	pinAfter := &store.State{Mailboxes: []store.Mailbox{{ID: "aaaaaaaaaaaaaaaa", Number: "300", Name: "Family", PIN: "765402"}}}
	out, _ := json.Marshal(backup.Diff(pinBefore, pinAfter))
	if strings.Contains(string(out), "482913") || strings.Contains(string(out), "765402") || !strings.Contains(string(out), "(hidden)") {
		t.Fatalf("a changed PIN shows in the comparison: %s", out)
	}
	then := &store.State{}
	now := &store.State{Mailboxes: []store.Mailbox{{ID: store.NewID(), Number: "300", Name: "Family", PIN: "4321"}}}
	ch := backup.Diff(then, now)
	if len(ch) != 1 || ch[0].Section != "Shared mailboxes" || ch[0].Item != "300 · Family" || ch[0].Kind != "added" {
		t.Fatalf("version comparison: %+v", ch)
	}
}

// The call-flow data lists shared boxes and says where a person's voicemail
// really goes.
func TestFlowShowsSharedMailbox(t *testing.T) {
	s, h := newTestServer(t)
	mid := store.NewID()
	err := s.Store.Update(false, func(st *store.State) error {
		st.Mailboxes = append(st.Mailboxes, store.Mailbox{ID: mid, Number: "300", Name: "Family", PIN: "4321"})
		for _, e := range []store.Extension{{Number: "201", Name: "Kitchen", MailboxID: mid}, {Number: "202", Name: "Office"}} {
			e.ID, e.Secret, e.VMPin, e.Codecs, e.MaxContacts, e.Voicemail = store.NewID(), "Abcdefgh12345678", "1234", []string{"ulaw"}, 1, true
			st.Extensions = append(st.Extensions, e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, out := login(t, h, "admin", "correct horse battery").do("GET", "/api/flow", nil)
	boxes, _ := out["mailboxes"].([]any)
	if len(boxes) != 1 || boxes[0].(map[string]any)["number"] != "300" {
		t.Fatalf("mailboxes: %v", out["mailboxes"])
	}
	for _, x := range out["extensions"].([]any) {
		e := x.(map[string]any)
		if got, _ := e["box"].(string); (e["number"] == "201") != (got == mid) {
			t.Errorf("%v goes to box %q", e["number"], got)
		}
	}
}

func TestMailViewMarksSharedBoxes(t *testing.T) {
	s, _ := newTestServer(t)
	s.Store.Update(false, func(st *store.State) error {
		st.Mailboxes = append(st.Mailboxes, store.Mailbox{ID: store.NewID(), Number: "300", Name: "Family", PIN: "4321"})
		st.Extensions = append(st.Extensions, store.Extension{ID: store.NewID(), Number: "201", Name: "Kitchen", Voicemail: true, VMPin: "1234"})
		return nil
	})
	for _, b := range s.mailView()["mailboxes"].([]map[string]any) {
		if (b["number"] == "300") != (b["shared"] == true) {
			t.Errorf("box %v shared=%v", b["number"], b["shared"])
		}
	}
}

// Extensions and ring groups can't take 911 or 933 either, for new or changed
// ones. (Validate leaves them alone so an older saved state still loads.)
func TestEmergencyNumbersRefusedInAPI(t *testing.T) {
	_, h := newTestServer(t)
	c := login(t, h, "admin", "correct horse battery")
	for _, n := range []string{"911", "933"} {
		rec, out := c.do("POST", "/api/extensions", map[string]any{"number": n, "name": "Room", "voicemail": false})
		if rec.Code != 422 || !strings.Contains(out["error"].(string), "kept for emergency calls") {
			t.Fatalf("extension %s: %d %s", n, rec.Code, rec.Body)
		}
		rec, out = c.do("POST", "/api/ringgroups", map[string]any{"number": n, "name": "Everyone", "members": []string{}})
		if rec.Code != 422 || !strings.Contains(out["error"].(string), "kept for emergency calls") {
			t.Fatalf("ring group %s: %d %s", n, rec.Code, rec.Body)
		}
	}
	rec, ext := c.do("POST", "/api/extensions", map[string]any{"number": "201", "name": "Room 201"})
	if rec.Code != 201 {
		t.Fatalf("create 201: %d %s", rec.Code, rec.Body)
	}
	rec, out := c.do("PUT", "/api/extensions/"+ext["id"].(string), map[string]any{"number": "911", "name": "Room 201"})
	if rec.Code != 422 || !strings.Contains(out["error"].(string), "kept for emergency calls") {
		t.Fatalf("change to 911: %d %s", rec.Code, rec.Body)
	}
}

// Guided setup's people step takes the same refusal, and picking the next free
// number never lands on 911, 933 or a shared box's number.
func TestWizardPeopleRefusesEmergencyNumbers(t *testing.T) {
	_, h := newTestServer(t)
	c := login(t, h, "admin", "correct horse battery")
	for _, n := range []string{"911", "933"} {
		rec, out := c.do("POST", "/api/wizard/people", map[string]any{"people": []map[string]any{{"name": "Kitchen", "number": " " + n + " "}}})
		if rec.Code != 422 || out["error"] != n+" can't be used here: 911 and 933 are kept for emergency calls." {
			t.Fatalf("wizard %s: %d %s", n, rec.Code, rec.Body)
		}
	}
}

func TestNextFreeNumberSkipsReserved(t *testing.T) {
	st := store.Defaults()
	for n := 100; n <= 910; n++ {
		st.Extensions = append(st.Extensions, store.Extension{Number: strconv.Itoa(n)})
	}
	if got := nextFreeNumber(st); got != "912" {
		t.Errorf("100-910 taken: got %s, want 912", got)
	}
	st = store.Defaults()
	st.Mailboxes = []store.Mailbox{{Number: "100"}}
	if got := nextFreeNumber(st); got != "101" {
		t.Errorf("box on 100: got %s, want 101", got)
	}
}
