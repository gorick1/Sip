package store

import (
	"strings"
	"testing"
)

func callHouseState(aiMatch, otherMatch []string, otherOn bool) *State {
	st := Defaults()
	st.Trunks = []Trunk{
		{ID: NewID(), Name: "Phone", Kind: "telnyx", Host: "sip.example.com", Port: 5060, Transport: "udp", Match: otherMatch, Codecs: []string{"ulaw"}, Enabled: otherOn},
		{ID: NewID(), Name: "Assistant", Kind: "ai", Host: "agent.example.com", Port: 5060, Transport: "udp", Match: aiMatch, Codecs: []string{"ulaw"}, Enabled: true, CallHouse: true},
	}
	return st
}

func TestCallHouseOnlyOnAILines(t *testing.T) {
	st := callHouseState([]string{"192.0.2.10"}, []string{"198.51.100.0/24"}, true)
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	st.Trunks[0].CallHouse = true
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "AI") {
		t.Errorf("a phone line can't ring the house: %v", err)
	}
}

func TestCallHouseNeedsItsOwnAddress(t *testing.T) {
	want := `Assistant shares an address with Phone, so SipDeck can't tell their calls apart. Turn off "Let it ring people and groups", or give the AI line its own address.`
	for _, c := range []struct {
		name         string
		ai, other    []string
		otherOn, bad bool
	}{
		{"same IP", []string{"192.0.2.10"}, []string{"192.0.2.10"}, true, true},
		{"IP inside a range", []string{"192.0.2.10"}, []string{"192.0.2.0/24"}, true, true},
		{"ranges that intersect", []string{"192.0.2.0/25"}, []string{"192.0.2.64/26", "203.0.113.0/24"}, true, true},
		{"other line is off", []string{"192.0.2.10"}, []string{"192.0.2.10"}, false, false},
		{"no overlap", []string{"192.0.2.10"}, []string{"192.0.2.128/25", "198.51.100.1"}, true, false},
		{"IPv4 and IPv6", []string{"192.0.2.10"}, []string{"2001:db8::/32"}, true, false},
	} {
		err := callHouseState(c.ai, c.other, c.otherOn).Validate()
		if c.bad && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: want %q, got %v", c.name, want, err)
		}
		if !c.bad && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A line found by name can't be compared without looking it up.
	byName := `Phone is found by name (sip.example.com), so SipDeck can't tell whether it shares an address with Assistant. Enter its IP addresses under "Calls come from", or let the AI line only hand back calls.`
	for _, c := range []struct {
		name      string
		ai, other []string
		bad       bool
	}{
		{"literal AI, other by name", []string{"192.0.2.10"}, []string{"sip.example.com"}, true},
		{"literal AI, other by blank match (its host name)", []string{"192.0.2.10"}, nil, true},
		{"literal AI, other literal", []string{"192.0.2.10"}, []string{"198.51.100.1"}, false},
		{"AI by name, other by name", []string{"agent.example.com"}, []string{"sip.example.com"}, false},
		{"AI by blank match, other by name", nil, []string{"sip.example.com"}, false},
		{"AI by name, other literal", []string{"agent.example.com"}, []string{"192.0.2.10"}, false},
		// One host name in the list is enough: the line is found by name, even
		// when another entry is an IP the other line also uses.
		{"AI mixed name and IP, other same IP", []string{"192.0.2.10", "agent.example.com"}, []string{"192.0.2.10"}, false},
	} {
		err := callHouseState(c.ai, c.other, true).Validate()
		if c.bad && (err == nil || !strings.Contains(err.Error(), byName)) {
			t.Errorf("%s: want %q, got %v", c.name, byName, err)
		}
		if !c.bad && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// An AI line that is turned off is not checked.
	off := callHouseState([]string{"192.0.2.10"}, []string{"192.0.2.10"}, true)
	off.Trunks[1].Enabled = false
	if err := off.Validate(); err != nil {
		t.Errorf("AI line off: %v", err)
	}
	if !(&Trunk{Host: "x", Match: []string{"192.0.2.10", "agent.example.com"}}).FoundByName() {
		t.Error("a name beside an IP still means found by name")
	}
	if !(&Trunk{Host: "agent.example.com"}).FoundByName() || (&Trunk{Host: "x.example.com", Match: []string{"192.0.2.0/24"}}).FoundByName() {
		t.Error("FoundByName reads the match list, or the host when it is blank")
	}

	// With the switch off sharing is fine, as before.
	st := callHouseState([]string{"192.0.2.10"}, []string{"192.0.2.10"}, true)
	st.Trunks[1].CallHouse = false
	if err := st.Validate(); err != nil {
		t.Errorf("switch off: %v", err)
	}
}
