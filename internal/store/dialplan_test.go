package store

import (
	"reflect"
	"testing"
)

func TestWhatHappens(t *testing.T) {
	st := &State{
		Extensions: []Extension{{ID: "k", Number: "100", Name: "Kitchen", Outbound: true}, {ID: "g", Number: "102", Name: "Garage"},
			{ID: "o", Number: "101", Name: "Office", Outbound: true, CallerIDNum: "15550009999"}},
		PageGroups:   []PageGroup{{Number: "800", Name: "House"}},
		RingGroups:   []RingGroup{{Number: "600", Name: "Everyone"}},
		FeatureCodes: []FeatureCode{{Code: "*97", Name: "My voicemail", Action: "vm_own", Enabled: true}, {Code: "*80", Name: "Intercom", Action: "intercom", Enabled: true}, {Code: "*43", Name: "Echo"}},
		Trunks: []Trunk{{ID: "t1", Name: "Telnyx", Enabled: true, E164: true, CallerIDNum: "15551234567"}, {ID: "t2", Name: "Backup", Enabled: true},
			{ID: "off", Name: "Old", Enabled: false}},
		OutboundRoutes: []OutboundRoute{
			{ID: "e", Name: "Emergency", Patterns: []string{"911"}, Trunks: []string{"t1"}},
			{ID: "us", Name: "US", Patterns: []string{"NXXNXXXXXX", "1NXXNXXXXXX"}, Trunks: []string{"off", "t1", "t2"}},
			{ID: "nine", Name: "Dial 9", Patterns: []string{"9NXXNXXXXXX"}, Strip: 1, Prepend: "", Trunks: []string{"t2"}},
			{ID: "dead", Name: "Abroad", Patterns: []string{"011."}, Trunks: []string{"off"}},
		},
	}
	for _, c := range []struct {
		num, from string
		want      DialResult
	}{
		{"100", "", DialResult{Kind: "extension", Name: "Kitchen"}},
		{"600", "", DialResult{Kind: "group", Name: "Everyone"}},
		{"*97", "", DialResult{Kind: "code", Name: "My voicemail"}},
		{"*80100", "", DialResult{Kind: "intercom", Name: "Kitchen"}},
		{"*80800", "", DialResult{Kind: "page", Name: "House"}},
		{"*43", "", DialResult{Kind: "none"}}, // switched off
		{"5552223333", "k", DialResult{Kind: "outside", Name: "US", RouteID: "us", Lines: []string{"Telnyx", "Backup"}, Sends: "+15552223333", CallerID: "15551234567"}},
		{"15552223333", "o", DialResult{Kind: "outside", Name: "US", RouteID: "us", Lines: []string{"Telnyx", "Backup"}, Sends: "+15552223333", CallerID: "15550009999"}},
		{"95552223333", "", DialResult{Kind: "outside", Name: "Dial 9", RouteID: "nine", Lines: []string{"Backup"}, Sends: "5552223333"}},
		{"911", "", DialResult{Kind: "outside", Name: "Emergency", RouteID: "e", Lines: []string{"Telnyx"}, Sends: "911", CallerID: "15551234567"}},
		{"911", "g", DialResult{Kind: "blocked", Name: "Emergency", RouteID: "e"}},
		{"01144123", "", DialResult{Kind: "noline", Name: "Abroad", RouteID: "dead"}},
		{"42", "", DialResult{Kind: "none"}},
	} {
		if got := st.WhatHappens(c.num, c.from); !reflect.DeepEqual(got, c.want) {
			t.Errorf("WhatHappens(%q,%q)\n got %+v\nwant %+v", c.num, c.from, got, c.want)
		}
	}
}
