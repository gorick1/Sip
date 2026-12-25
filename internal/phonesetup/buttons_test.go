package phonesetup

import (
	"strconv"
	"testing"

	"github.com/gorick1/Sip/internal/phones"
	"github.com/gorick1/Sip/internal/store"
)

func TestImportIntercomButtons(t *testing.T) {
	for value, want := range map[string]string{"203": "203", "*80203": "203", " *80203 ": "203"} {
		keys, lost := ImportButtons("yealink", []phones.Button{{Index: 1, Type: "14", Value: value, Label: "Office"}}, nil)
		if len(lost) != 0 || len(keys) != 1 || keys[0].Type != "intercom" || keys[0].Value != want {
			t.Errorf("%q: %+v, lost %v", value, keys, lost)
		}
	}
	for _, value := range []string{"", "*80", "*99203", "Office", "7", "1234567"} {
		keys, lost := ImportButtons("yealink", []phones.Button{{Index: 2, Type: "14", Value: value, Label: "Office"}}, nil)
		if len(lost) != 1 || lost[0] != "Office" || len(keys) != 0 {
			t.Errorf("%q: %+v, lost %v", value, keys, lost)
		}
	}
}

// Whatever a phone's buttons hold, what is carried over can be saved: one odd
// button must never stop the whole setup.
func TestImportedButtonsCanAlwaysBeSaved(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	types := []string{"24", "17", "99", "0", ""}
	for typ := range yealinkKey {
		types = append(types, typ)
	}
	values := []string{"", "1", "203", "*80203", "*80", "*8", "+13035550100", "sip:a@b", "http://ha.example/api/webhook/x", "12345678901234567890123456789012345"}
	for _, typ := range types {
		for _, v := range values {
			for _, i := range []int{1, 64, 65} {
				keys, _ := ImportButtons("yealink", []phones.Button{{Index: i, Type: typ, Value: v, Label: "Büro <1> with a very long label on it"}}, nil)
				err := st.Update(false, func(s *store.State) error {
					s.Phones = []store.Phone{{ID: store.NewID(), Name: "Office", MAC: testMAC, Vendor: "yealink", Model: "T48S", KeyOverrides: keys}}
					return nil
				})
				if err != nil {
					t.Errorf("type %q value %q at %s: %v", typ, v, strconv.Itoa(i), err)
				}
			}
		}
	}
}
