package screen

import (
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

func TestNormalizeSame(t *testing.T) {
	cases := map[string]string{"+1 (555) 123-4567": "+15551234567", "anonymous": "", "": "", "5": "", "unknown": "", "101": "101"}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q)=%q want %q", in, got, want)
		}
	}
	if !Same("+15551234567", "5551234567") || !Same("15551234567", "+15551234567") || Same("5551234567", "5551234568") || Same("", "") {
		t.Fatal("Same wrong")
	}
	if !Matches("1900*", "+19005550000") || !Matches("900*", "+19005550000") || Matches("900*", "+15559000000") || !Matches("5551234567", "+15551234567") {
		t.Fatal("Matches wrong")
	}
}

func TestDecide(t *testing.T) {
	st := &store.State{Screening: store.Screening{Enabled: true, Anonymous: "block", Unknown: "challenge", BlockAction: "hangup", ChallengeKey: "5"}}
	st.Contacts = []store.Contact{{ID: "a", Name: "Mom", Numbers: []store.ContactNumber{{Label: "mobile", Number: "+15550001111"}}}}
	st.ScreenList = []store.ScreenEntry{{ID: "b", Number: "1888*", Kind: "block"}, {ID: "c", Number: "5552223333", Kind: "allow"}}
	check := func(num, verdict, action, name string) {
		t.Helper()
		d := Decide(st, num)
		if d.Verdict != verdict || d.Action != action || d.Name != name {
			t.Errorf("%q: got %+v", num, d)
		}
	}
	check("5550001111", "contact", "ok", "Mom")
	check("+18885551212", "blocked", "block", "")
	check("+15552223333", "allowed", "ok", "")
	check("", "anonymous", "block", "")
	check("+15559998888", "unknown", "challenge", "")
	st.Screening.Enabled = false
	check("+18885551212", "blocked", "ok", "")
	check("+15559998888", "unknown", "ok", "")
	check("", "anonymous", "ok", "")
}

func TestBlock(t *testing.T) {
	st := &store.State{ScreenList: []store.ScreenEntry{{ID: "c", Number: "+15552223333", Kind: "allow"}}}
	Block(st, "+15552223333", "x", "phone")
	Block(st, "+15554445555", "x", "phone")
	if len(st.ScreenList) != 2 || st.ScreenList[0].Kind != "block" || st.ScreenList[0].Label != "x" || st.ScreenList[1].Source != "phone" {
		t.Fatalf("%+v", st.ScreenList)
	}
}

func TestTyped(t *testing.T) {
	for in, want := range map[string]string{"+1 (555) 010-9999": "+15550109999", "1900*": "1900*", " 555.222.3333 ": "5552223333"} {
		if got, ok := Typed(in, true); !ok || got != want {
			t.Errorf("Typed(%q)=%q,%v", in, got, ok)
		}
	}
	for _, in := range []string{"1900)\nexten => s,1,System(id)", "555abc", "5+55", "1*9", "*", "", "1", "123456789012345678901"} {
		if got, ok := Typed(in, true); ok {
			t.Errorf("Typed(%q) accepted as %q", in, got)
		}
	}
	if _, ok := Typed("1900*", false); ok {
		t.Error("star accepted when not allowed")
	}
}
