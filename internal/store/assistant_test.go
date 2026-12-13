package store

import (
	"strings"
	"testing"
)

// assistantState has extension 201, ring group 700 and assistant 301 on its
// own line.
func assistantState() (*State, *Assistant) {
	st := Defaults()
	ext := parkExt("201")
	st.Extensions = []Extension{ext}
	st.RingGroups = []RingGroup{{ID: NewID(), Number: "700", Name: "Everyone", Members: []string{ext.ID}, RingSeconds: 20}}
	a := Assistant{ID: NewID(), Number: "301", Name: "Helper", Provider: "thunderphone", Agent: "agent-12-jhxmginwjx", PhonesOnly: true}
	line := Trunk{ID: NewID(), Name: "Helper (AI)", Kind: "ai", Host: "sip.thunderphone.com", Port: 5061, Transport: "tls",
		Username: "agent", Secret: "Abcdefgh1234xyz", Codecs: []string{"g722", "ulaw"}, Enabled: true, CallHouse: true, AssistantID: a.ID}
	a.TrunkID = line.ID
	st.Trunks = []Trunk{line}
	st.Assistants = []Assistant{a}
	return st, &st.Assistants[0]
}

func TestAssistantValidation(t *testing.T) {
	if st, _ := assistantState(); st.Validate() != nil {
		t.Fatalf("good state: %v", st.Validate())
	}
	phonesOnly := `, which answers house phones only. Pick another place for them, or turn off "Phones only".`
	rows := []struct {
		name   string
		mutate func(st *State, a *Assistant)
		want   string // "" means valid
	}{
		{"number taken", func(st *State, a *Assistant) { a.Number = "201" }, "already used"},
		{"number taken by a ring group", func(st *State, a *Assistant) { a.Number = "700" }, "already used"},
		{"911", func(st *State, a *Assistant) { a.Number = "911" }, RefuseEmergencyNumber("911").Error()},
		{"933", func(st *State, a *Assistant) { a.Number = "933" }, RefuseEmergencyNumber("933").Error()},
		{"bad agent", func(st *State, a *Assistant) { a.Agent = "bad agent" }, "agent address"},
		{"blank agent", func(st *State, a *Assistant) { a.Agent = "" }, "agent address"},
		{"no line", func(st *State, a *Assistant) { a.TrunkID = "" }, "has no line"},
		{"line deleted", func(st *State, a *Assistant) { st.Trunks = nil }, "has no line"},
		{"line must stay an AI line", func(st *State, a *Assistant) { st.Trunks[0].CallHouse = false }, "must stay an AI line"},
		{"rule to a phones-only assistant", func(st *State, a *Assistant) {
			st.InboundRoutes = []InboundRoute{{ID: NewID(), Name: "Main line", DID: "any", Dest: Dest{Type: "assistant", Target: a.ID}}}
		}, `incoming call rule Main line sends outside callers to Helper (301)` + phonesOnly},
		{"menu to a phones-only assistant", func(st *State, a *Assistant) {
			st.IVRs = []IVR{{ID: NewID(), Name: "Main", Timeout: 5, Repeats: 2,
				Options: []IVROption{{Digit: "1", Label: "Helper", Dest: Dest{Type: "assistant", Target: a.ID}}}}}
		}, `menu Main key 1 sends outside callers to Helper (301)` + phonesOnly},
		{"menu fallback to a phones-only assistant", func(st *State, a *Assistant) {
			st.IVRs = []IVR{{ID: NewID(), Name: "Main", Timeout: 5, Repeats: 2, Fallback: &Dest{Type: "assistant", Target: a.ID}}}
		}, `menu Main fallback sends outside callers to Helper (301)` + phonesOnly},
		{"time rule to a phones-only assistant", func(st *State, a *Assistant) {
			st.TimeRules = []TimeRule{{ID: NewID(), Name: "Hours", Open: Dest{Type: "hangup"}, Closed: Dest{Type: "assistant", Target: a.ID}}}
		}, `schedule Hours closed sends outside callers to Helper (301)` + phonesOnly},
		{"rule to an assistant that takes anyone", func(st *State, a *Assistant) {
			a.PhonesOnly = false
			a.Then = &Dest{Type: "extension", Target: st.Extensions[0].ID}
			st.InboundRoutes = []InboundRoute{{ID: NewID(), Name: "Main line", DID: "any", Dest: Dest{Type: "assistant", Target: a.ID}}}
		}, ""},
		{"ring group failover to a phones-only assistant", func(st *State, a *Assistant) {
			st.RingGroups[0].Failover = &Dest{Type: "assistant", Target: a.ID}
		}, ""},
		{"removed, still used by a rule", func(st *State, a *Assistant) {
			a.PhonesOnly = false
			st.InboundRoutes = []InboundRoute{{ID: NewID(), Name: "Main line", DID: "any", Dest: Dest{Type: "assistant", Target: a.ID}}}
			st.Assistants, st.Trunks = nil, nil
		}, "incoming call rule Main line sends callers to an assistant that is missing or about to be removed. Pick another place for them first."},
		{"removed, still used by a menu", func(st *State, a *Assistant) {
			a.PhonesOnly = false
			st.IVRs = []IVR{{ID: NewID(), Name: "Main", Timeout: 5, Repeats: 2,
				Options: []IVROption{{Digit: "1", Label: "Helper", Dest: Dest{Type: "assistant", Target: a.ID}}}}}
			st.Assistants, st.Trunks = nil, nil
		}, "menu Main key 1 sends callers to an assistant that is missing or about to be removed"},
		{"removed, still used by a ring group", func(st *State, a *Assistant) {
			st.RingGroups[0].Failover = &Dest{Type: "assistant", Target: a.ID}
			st.Assistants, st.Trunks = nil, nil
		}, "ring group Everyone sends callers to an assistant that is missing or about to be removed"},
		{"removed, still used by a star code", func(st *State, a *Assistant) {
			st.FeatureCodes = append(st.FeatureCodes, FeatureCode{ID: NewID(), Code: "*55", Name: "Ask helper", Action: "dest", Enabled: true,
				Dest: &Dest{Type: "assistant", Target: a.ID}})
			st.Assistants, st.Trunks = nil, nil
		}, "star code *55 sends callers to an assistant that is missing or about to be removed"},
		{"removed, still used by another assistant", func(st *State, a *Assistant) {
			line := Trunk{ID: NewID(), Name: "Backup (AI)", Kind: "ai", Host: "sip.thunderphone.com", Port: 5061, Transport: "tls",
				Codecs: []string{"g722"}, Enabled: true, CallHouse: true}
			b := Assistant{ID: NewID(), Number: "302", Name: "Backup", Provider: "thunderphone", Agent: "agent-13-abc", TrunkID: line.ID,
				Then: &Dest{Type: "assistant", Target: a.ID}}
			line.AssistantID = b.ID
			st.Trunks = append(st.Trunks, line)
			st.Assistants = append(st.Assistants, b)
			// remove the first assistant and its line
			st.Assistants = st.Assistants[1:]
			st.Trunks = st.Trunks[1:]
		}, "assistant Backup if it can't answer sends callers to an assistant that is missing or about to be removed"},
		{"911 window: takes anyone, hangs up", func(st *State, a *Assistant) { a.PhonesOnly = false; a.Then = nil },
			"Helper (301) needs somewhere to send callers when it can't answer, so a call-back after 911 reaches someone. Pick a person, group or voicemail."},
		{"911 window: takes anyone, explicit hang up", func(st *State, a *Assistant) { a.PhonesOnly = false; a.Then = &Dest{Type: "hangup"} },
			"needs somewhere to send callers when it can't answer"},
		{"phones only may hang up", func(st *State, a *Assistant) { a.Then = &Dest{Type: "hangup"} }, ""},
		{"reach an unknown id", func(st *State, a *Assistant) { a.Reach = []string{"nope"} }, ""},
		{"if it can't answer, to a person", func(st *State, a *Assistant) {
			a.Then = &Dest{Type: "extension", Target: st.Extensions[0].ID}
		}, ""},
	}
	for _, r := range rows {
		st, a := assistantState()
		r.mutate(st, a)
		err := st.Validate()
		switch {
		case r.want == "" && err != nil:
			t.Errorf("%s: want valid, got %v", r.name, err)
		case r.want != "" && (err == nil || !strings.Contains(err.Error(), r.want)):
			t.Errorf("%s: want %q, got %v", r.name, r.want, err)
		}
	}
}
