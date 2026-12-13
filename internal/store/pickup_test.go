package store

import (
	"reflect"
	"testing"
)

func TestPickupNumbers(t *testing.T) {
	st := Defaults()
	for i := range st.FeatureCodes {
		st.FeatureCodes[i].Enabled = true
	}
	// "*8" pickup and "*80" intercom are both on.
	if got, want := st.PickupNumbers("101"), []string{"*8101", "**101"}; !reflect.DeepEqual(got, want) {
		t.Errorf("101: got %v want %v", got, want)
	}
	// *80201 would reach intercom 201, so only the ** form is left.
	if got, want := st.PickupNumbers("0201"), []string{"**0201"}; !reflect.DeepEqual(got, want) {
		t.Errorf("0201: got %v want %v", got, want)
	}
	// A star code that already owns *8101 wins.
	st.FeatureCodes = append(st.FeatureCodes, FeatureCode{Code: "*8101", Name: "x", Action: "dest", Enabled: true})
	if got, want := st.PickupNumbers("101"), []string{"**101"}; !reflect.DeepEqual(got, want) {
		t.Errorf("clash: got %v want %v", got, want)
	}
	// So does a Home Assistant code.
	st.HAActions = append(st.HAActions, HAAction{Code: "**101"})
	if got := st.PickupNumbers("101"); len(got) != 0 {
		t.Errorf("HA clash: got %v want none", got)
	}
	// A disabled star code does not block.
	st = Defaults()
	for i := range st.FeatureCodes {
		st.FeatureCodes[i].Enabled = true
	}
	st.FeatureCodes = append(st.FeatureCodes, FeatureCode{Code: "*8101", Action: "dest", Enabled: false})
	if got, want := st.PickupNumbers("101"), []string{"*8101", "**101"}; !reflect.DeepEqual(got, want) {
		t.Errorf("disabled: got %v want %v", got, want)
	}
}

func TestPickupNumbersOff(t *testing.T) {
	st := Defaults()
	for i := range st.FeatureCodes {
		st.FeatureCodes[i].Enabled = st.FeatureCodes[i].Action != "pickup"
	}
	if got := st.PickupNumbers("101"); got != nil {
		t.Errorf("pickup off: got %v want nil", got)
	}
}
