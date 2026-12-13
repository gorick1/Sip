package store

import (
	"reflect"
	"strings"
	"testing"
)

func parkExt(num string) Extension {
	return Extension{ID: NewID(), Number: num, Name: "Room " + num, Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 1}
}

func setPark(st *State, on bool) {
	for i := range st.FeatureCodes {
		if st.FeatureCodes[i].Action == "park" {
			st.FeatureCodes[i].Enabled = on
		}
	}
}

func TestParkSpots(t *testing.T) {
	want := []string{"71", "72", "73", "74", "75", "76", "77", "78", "79"}
	if got := ParkSpots(); !reflect.DeepEqual(got, want) {
		t.Errorf("spots: got %v want %v", got, want)
	}
	st := Defaults()
	if st.ParkCode() != "*70" {
		t.Errorf("park code: got %q", st.ParkCode())
	}
	setPark(st, false)
	if st.ParkCode() != "" {
		t.Errorf("off: got %q", st.ParkCode())
	}
}

func TestParkClash(t *testing.T) {
	kinds := map[string]func(st *State){
		"extension": func(st *State) { st.Extensions = append(st.Extensions, parkExt("75")) },
		"ring group": func(st *State) {
			e := parkExt("101")
			st.Extensions = append(st.Extensions, e)
			st.RingGroups = append(st.RingGroups, RingGroup{ID: NewID(), Number: "75", Name: "Everyone", Members: []string{e.ID}, RingSeconds: 20})
		},
		"menu": func(st *State) {
			st.IVRs = append(st.IVRs, IVR{ID: NewID(), Name: "Main", Number: "75", Timeout: 5, Repeats: 2})
		},
		"page group": func(st *State) {
			e := parkExt("101")
			st.Extensions = append(st.Extensions, e)
			st.PageGroups = append(st.PageGroups, PageGroup{ID: NewID(), Name: "All", Number: "75", Members: []string{e.ID}})
		},
		"star code": func(st *State) {
			st.FeatureCodes = append(st.FeatureCodes, FeatureCode{ID: NewID(), Code: "75", Name: "Odd", Action: "echo", Enabled: true})
		},
	}
	for name, add := range kinds {
		st := Defaults()
		add(st)
		err := st.Validate()
		if err == nil || !strings.Contains(err.Error(), "call park") {
			t.Errorf("%s: want a call park clash, got %v", name, err)
		}
		setPark(st, false)
		if err := st.Validate(); err != nil {
			t.Errorf("%s with park off: %v", name, err)
		}
	}
}

func TestParkArrivesOffWhenTaken(t *testing.T) {
	parkOf := func(st *State) FeatureCode {
		for _, f := range st.FeatureCodes {
			if f.Action == "park" {
				return f
			}
		}
		t.Fatal("no park code")
		return FeatureCode{}
	}
	old := func() *State { // an older config with no park code
		st := Defaults()
		var keep []FeatureCode
		for _, f := range st.FeatureCodes {
			if f.Action != "park" {
				keep = append(keep, f)
			}
		}
		st.FeatureCodes = keep
		return st
	}
	st := old()
	st.Extensions = []Extension{parkExt("72")}
	fillDefaults(st)
	if p := parkOf(st); p.Enabled || !p.Builtin {
		t.Errorf("extension 72: park should be built in and off, got %+v", p)
	}
	if err := st.Validate(); err != nil {
		t.Errorf("extension 72: %v", err)
	}

	st = old()
	st.HAActions = []HAAction{{ID: NewID(), Name: "Lamp", Code: "*70", WebhookID: "lamp-hook"}}
	fillDefaults(st)
	if p := parkOf(st); p.Enabled {
		t.Errorf("HA button on *70: park should be off, got %+v", p)
	}
	if err := st.Validate(); err != nil {
		t.Errorf("HA *70: %v", err)
	}

	st = old()
	fillDefaults(st)
	if p := parkOf(st); !p.Enabled || p.Code != "*70" || p.Name != "Park a call" {
		t.Errorf("nothing in the way: got %+v", p)
	}
	if err := st.Validate(); err != nil {
		t.Errorf("clear: %v", err)
	}
}

func TestParkKeyNeedsNoValue(t *testing.T) {
	for _, val := range []string{"", "*70"} {
		st := Defaults()
		st.KeyProfiles = []KeyProfile{{ID: NewID(), Name: "Park", Keys: []Key{{Type: "park", Value: val, Label: "Park"}}}}
		if err := st.Validate(); err != nil {
			t.Errorf("park key value %q: %v", val, err)
		}
	}
	st := Defaults()
	st.KeyProfiles = []KeyProfile{{ID: NewID(), Name: "Park", Keys: []Key{{Type: "park", Value: "bad value"}}}}
	if st.Validate() == nil {
		t.Error("a bad stored value should still fail")
	}
}
