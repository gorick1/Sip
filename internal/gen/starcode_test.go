package gen

import (
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

// A menu key can dial a star code, like pressing 5 to set a wake-up call.
func TestMenuKeyDialsStarCode(t *testing.T) {
	st := Sample()
	st.FeatureCodes = append(st.FeatureCodes, store.FeatureCode{ID: store.NewID(), Code: "*68", Name: "Wake-up call", Action: "wakeup", Enabled: true, Builtin: true})
	wake := st.FeatureCodes[len(st.FeatureCodes)-1]
	st.IVRs[0].Options = append(st.IVRs[0].Options, store.IVROption{Digit: "8", Dest: store.Dest{Type: "feature", Target: wake.ID}})
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	files, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files["sipdeck_extensions.conf"], "Goto(sipdeck-features,*68,1)") {
		t.Error("the menu key does not dial the star code")
	}

	// Switched off: the key still works, it just can't reach the code.
	for i := range st.FeatureCodes {
		if st.FeatureCodes[i].ID == wake.ID {
			st.FeatureCodes[i].Enabled = false
		}
	}
	files, _ = Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if strings.Contains(files["sipdeck_extensions.conf"], "Goto(sipdeck-features,*68,1)") {
		t.Error("a switched-off code is still dialled")
	}
}

func TestStarCodeDestinationChecks(t *testing.T) {
	st := Sample()
	ic := store.FeatureCode{ID: store.NewID(), Code: "*81", Name: "Intercom", Action: "intercom", Enabled: true, Builtin: true}
	st.FeatureCodes = append(st.FeatureCodes, ic)
	st.IVRs[0].Options = append(st.IVRs[0].Options, store.IVROption{Digit: "8", Dest: store.Dest{Type: "feature", Target: ic.ID}})
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "intercom") {
		t.Fatalf("intercom code allowed as a destination: %v", err)
	}
	st = Sample()
	self := store.FeatureCode{ID: store.NewID(), Code: "*201", Name: "Loop", Action: "dest", Enabled: true}
	self.Dest = &store.Dest{Type: "feature", Target: self.ID}
	st.FeatureCodes = append(st.FeatureCodes, self)
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "itself") {
		t.Fatalf("a star code sending callers to itself was allowed: %v", err)
	}
	st = Sample()
	st.IVRs[0].Options = append(st.IVRs[0].Options, store.IVROption{Digit: "8", Dest: store.Dest{Type: "feature", Target: store.NewID()}})
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "star code") {
		t.Fatalf("a missing star code was allowed: %v", err)
	}
}
