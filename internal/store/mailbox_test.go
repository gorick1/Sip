package store

import (
	"strings"
	"testing"
)

func vmExt(num, mailbox string) Extension {
	e := parkExt(num)
	e.Voicemail = true
	e.VMPin = "1234"
	e.MailboxID = mailbox
	return e
}

func shared(num string) Mailbox {
	return Mailbox{ID: NewID(), Number: num, Name: "Family", PIN: "4321"}
}

func TestBoxFor(t *testing.T) {
	st := Defaults()
	own, usesShared := vmExt("201", ""), vmExt("202", "")
	mb := shared("300")
	usesShared.MailboxID = mb.ID
	st.Mailboxes = []Mailbox{mb}
	if got := st.BoxFor(&own); got != "201" {
		t.Errorf("own box: got %q", got)
	}
	if got := st.BoxFor(&usesShared); got != "300" {
		t.Errorf("shared box: got %q", got)
	}
	// A deleted mailbox falls back to their own box here, and Validate refuses it.
	gone := vmExt("203", "0123456789abcdef")
	if got := st.BoxFor(&gone); got != "203" {
		t.Errorf("deleted mailbox: got %q", got)
	}
	st.Extensions = []Extension{gone}
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "Room 203 (203) is set to use a shared mailbox that is missing or about to be removed. Pick a different mailbox for Room 203 first.") {
		t.Errorf("deleted mailbox: got %v", err)
	}
	own.Voicemail, usesShared.Voicemail = false, false
	if got := st.BoxFor(&own); got != "" {
		t.Errorf("voicemail off: got %q", got)
	}
	if got := st.BoxFor(&usesShared); got != "" {
		t.Errorf("voicemail off, shared: got %q", got)
	}
}

func TestBoxes(t *testing.T) {
	st := Defaults()
	mb := shared("300")
	st.Mailboxes = []Mailbox{mb}
	off := vmExt("203", "")
	off.Voicemail = false
	st.Extensions = []Extension{vmExt("201", ""), vmExt("202", mb.ID), off}
	boxes := st.Boxes()
	var nums []string
	for _, b := range boxes {
		nums = append(nums, b.Number)
		if b.Shared != (b.Number == "300") {
			t.Errorf("box %s: shared = %v", b.Number, b.Shared)
		}
	}
	if got := strings.Join(nums, ","); got != "201,202,300" {
		t.Errorf("boxes: got %s", got)
	}
}

func TestMailboxValidation(t *testing.T) {
	good := func() *State {
		st := Defaults()
		st.Extensions = []Extension{vmExt("201", "")}
		st.Mailboxes = []Mailbox{shared("300")}
		return st
	}
	if err := good().Validate(); err != nil {
		t.Fatalf("good state: %v", err)
	}
	bad := map[string]func(st *State){
		"number too short":  func(st *State) { st.Mailboxes[0].Number = "3" },
		"number not digits": func(st *State) { st.Mailboxes[0].Number = "3x0" },
		"number too long":   func(st *State) { st.Mailboxes[0].Number = "3000000" },
		"PIN too short":     func(st *State) { st.Mailboxes[0].PIN = "123" },
		"PIN not digits":    func(st *State) { st.Mailboxes[0].PIN = "12ab" },
		"empty PIN":         func(st *State) { st.Mailboxes[0].PIN = "" },
		"bad name":          func(st *State) { st.Mailboxes[0].Name = "Fam<ily>" },
		"empty name":        func(st *State) { st.Mailboxes[0].Name = "" },
		"bad e-mail":        func(st *State) { st.Mailboxes[0].Email = "nope" },
		"extension number":  func(st *State) { st.Mailboxes[0].Number = "201" },
		"ring group": func(st *State) {
			st.RingGroups = append(st.RingGroups, RingGroup{ID: NewID(), Number: "300", Name: "Everyone", Members: []string{st.Extensions[0].ID}, RingSeconds: 20})
		},
		"menu": func(st *State) {
			st.IVRs = append(st.IVRs, IVR{ID: NewID(), Name: "Main", Number: "300", Timeout: 5, Repeats: 2})
		},
		"page group": func(st *State) {
			st.PageGroups = append(st.PageGroups, PageGroup{ID: NewID(), Name: "All", Number: "300", Members: []string{st.Extensions[0].ID}})
		},
		"star code": func(st *State) {
			st.FeatureCodes = append(st.FeatureCodes, FeatureCode{ID: NewID(), Code: "300", Name: "Odd", Action: "echo", Enabled: true})
		},
		"park spot":       func(st *State) { st.Mailboxes[0].Number = "75" },
		"unknown mailbox": func(st *State) { st.Extensions[0].MailboxID = "0123456789abcdef" },
		"twice":           func(st *State) { st.Mailboxes = append(st.Mailboxes, shared("300")) },
	}
	for name, mutate := range bad {
		st := good()
		mutate(st)
		if st.Validate() == nil {
			t.Errorf("%s: want a refusal", name)
		}
	}
	// A mailbox can't take a number the other way round either.
	st := good()
	st.Extensions = append(st.Extensions, vmExt("300", ""))
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "300") {
		t.Errorf("extension on a mailbox number: got %v", err)
	}
	// The choice is checked even with voicemail off, so it can't go stale.
	st = good()
	st.Extensions[0].Voicemail = false
	st.Extensions[0].MailboxID = "0123456789abcdef"
	if st.Validate() == nil {
		t.Error("voicemail off, unknown mailbox: want a refusal")
	}
	if numberTaken(good(), "300") != true || numberTaken(good(), "301") {
		t.Error("numberTaken should know mailboxes")
	}
}

func TestParkClashWithMailbox(t *testing.T) {
	st := Defaults()
	st.Mailboxes = []Mailbox{shared("75")}
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "call park") {
		t.Errorf("want a call park clash, got %v", err)
	}
}

func TestDeleteMailboxInUse(t *testing.T) {
	remove := func(st *State) error {
		st.Mailboxes = nil
		return st.Validate()
	}
	mk := func() (*State, Mailbox) {
		st := Defaults()
		mb := shared("300")
		st.Mailboxes = []Mailbox{mb}
		st.Extensions = []Extension{vmExt("201", ""), vmExt("202", mb.ID)}
		if err := st.Validate(); err != nil {
			t.Fatalf("setup: %v", err)
		}
		return st, mb
	}
	st, _ := mk()
	if err := remove(st); err == nil || !strings.Contains(err.Error(), "Room 202 (202) is set to use a shared mailbox that is missing or about to be removed. Pick a different mailbox for Room 202 first.") {
		t.Errorf("person using it: got %v", err)
	}
	st, _ = mk()
	st.Extensions[1].Voicemail = false
	if err := remove(st); err == nil || !strings.Contains(err.Error(), "Room 202 (202) is set to use a shared mailbox that is missing or about to be removed. Pick a different mailbox for Room 202 first.") {
		t.Errorf("person with voicemail off: got %v", err)
	}
	st, mb := mk()
	st.Extensions[1].MailboxID = ""
	st.RingGroups = []RingGroup{{ID: NewID(), Number: "400", Name: "Everyone", Members: []string{st.Extensions[0].ID}, RingSeconds: 20,
		Failover: &Dest{Type: "voicemail", Target: mb.ID}}}
	if err := st.Validate(); err != nil {
		t.Fatalf("group setup: %v", err)
	}
	if err := remove(st); err == nil || !strings.Contains(err.Error(), "ring group Everyone sends callers to a voicemail box that is missing or about to be removed. Pick another place for them first.") {
		t.Errorf("ring group: got %v", err)
	}
	st, mb = mk()
	st.Extensions[1].MailboxID = ""
	st.InboundRoutes = []InboundRoute{{ID: NewID(), Name: "Main line", DID: "any", Dest: Dest{Type: "voicemail", Target: mb.ID}}}
	if err := st.Validate(); err != nil {
		t.Fatalf("rule setup: %v", err)
	}
	if err := remove(st); err == nil || !strings.Contains(err.Error(), "incoming call rule Main line sends callers to a voicemail box that is missing or about to be removed. Pick another place for them first.") {
		t.Errorf("incoming rule: got %v", err)
	}
	st, _ = mk()
	st.Extensions[1].MailboxID = ""
	if err := remove(st); err != nil {
		t.Errorf("unused mailbox should delete: %v", err)
	}
}

func TestVoicemailDestToMailbox(t *testing.T) {
	st := Defaults()
	mb := shared("300")
	st.Mailboxes = []Mailbox{mb}
	st.Extensions = []Extension{vmExt("201", "")}
	rule := func(d Dest) error {
		st.InboundRoutes = []InboundRoute{{ID: NewID(), Name: "Main line", DID: "any", Dest: d}}
		return st.Validate()
	}
	if err := rule(Dest{Type: "voicemail", Target: st.Extensions[0].ID}); err != nil {
		t.Errorf("extension target: %v", err)
	}
	if err := rule(Dest{Type: "voicemail", Target: mb.ID}); err != nil {
		t.Errorf("mailbox target: %v", err)
	}
	if err := rule(Dest{Type: "voicemail", Target: "0123456789abcdef"}); err == nil {
		t.Error("unknown target should fail")
	}
	rg := RingGroup{ID: NewID(), Number: "400", Name: "Everyone", Members: []string{st.Extensions[0].ID}, RingSeconds: 20}
	st.RingGroups = []RingGroup{rg}
	if err := rule(Dest{Type: "voicemail", Target: rg.ID}); err == nil {
		t.Error("a ring group is not a voicemail box")
	}
	if err := rule(Dest{Type: "extension", Target: mb.ID}); err == nil {
		t.Error("an extension destination must not take a mailbox")
	}
}

func TestWhatHappensMailbox(t *testing.T) {
	st := Defaults()
	st.Mailboxes = []Mailbox{shared("300")}
	got := st.WhatHappens("300", "")
	if got.Kind != "mailbox" || got.Name != "Family" {
		t.Errorf("got %+v", got)
	}
}

func TestMailboxInUseBlankName(t *testing.T) {
	st := Defaults()
	mb := shared("300")
	st.Mailboxes = []Mailbox{mb}
	e := vmExt("202", mb.ID)
	e.Name = ""
	st.Extensions = []Extension{e}
	st.Mailboxes = nil
	want := "Extension 202 is set to use a shared mailbox that is missing or about to be removed. Pick a different mailbox for Extension 202 first."
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("blank name: got %v", err)
	}
}

// 911 and 933 are kept for emergency calls: a box with that number would
// catch every phone's emergency call, because the house numbers come first.
func TestMailboxEmergencyNumbers(t *testing.T) {
	for _, n := range []string{"911", "933"} {
		st := Defaults()
		st.Mailboxes = []Mailbox{shared(n)}
		err := st.Validate()
		if err == nil || !strings.Contains(err.Error(), "kept for emergency calls") {
			t.Errorf("box %s: got %v", n, err)
		}
		if !EmergencyNumber(n) {
			t.Errorf("EmergencyNumber(%s) = false", n)
		}
	}
	if EmergencyNumber("300") || EmergencyNumber("9111") {
		t.Error("EmergencyNumber too broad")
	}
}
