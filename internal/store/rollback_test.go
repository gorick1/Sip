package store

import (
	"testing"
	"time"
)

// A later version may add star codes and screening verdicts. Going back to
// this version must still load its state.json: unknown star codes are kept but
// never dialled, and unknown verdicts are shown as they are.
func TestNewerSettingsStillLoad(t *testing.T) {
	st := Defaults()
	st.FeatureCodes = append(st.FeatureCodes, FeatureCode{ID: NewID(), Code: "*55", Name: "Something new", Action: "future_thing", Builtin: true, Enabled: true})
	st.ScreenLog = append(st.ScreenLog, ScreenEvent{Time: time.Now(), Number: "+12025550199", Verdict: "robot_voice"})
	if err := st.Validate(); err != nil {
		t.Fatalf("newer star code and verdict refused: %v", err)
	}
	if got := st.WhatHappens("*55", ""); got.Kind == "code" {
		t.Errorf("an unknown star code is offered: %+v", got)
	}
	// Still only sensible words.
	for _, bad := range []string{"", "Future Thing", "x;y", "a\nb"} {
		c := *st
		c.FeatureCodes = append([]FeatureCode{}, st.FeatureCodes...)
		c.FeatureCodes[len(c.FeatureCodes)-1].Action = bad
		if c.Validate() == nil {
			t.Errorf("star code action %q accepted", bad)
		}
		c = *st
		c.ScreenLog = []ScreenEvent{{Time: time.Now(), Number: "+12025550199", Verdict: bad}}
		if c.Validate() == nil {
			t.Errorf("verdict %q accepted", bad)
		}
	}
}
