package store

import "testing"

func TestDefaultWakeFlowPlacesOldGreeting(t *testing.T) {
	w := Wakeup{RootMenu: "m1", Characters: []Character{{ID: "c1", Name: "Stitch"}},
		Menus: []Menu{{ID: "m1", Name: "Character", Greeting: "g1", Options: []MenuOption{{Digit: "1", Action: "character", Target: "c1"}}}}}
	_, steps := DefaultWakeFlow(w)
	for _, st := range steps {
		if st.Kind == StepMenu && st.Prompt != "" {
			t.Fatal("a character menu's recording went on the main menu")
		}
		if st.Kind == StepSound && (st.Prompt != "g1" || len(st.Options) != 1 || st.Options[0].Character != "c1") {
			t.Fatalf("who calls back: %+v", st)
		}
	}
	_, none := DefaultWakeFlow(Wakeup{})
	for _, st := range none {
		if st.Kind == StepSound {
			t.Fatal("with no characters there should be no who-calls-back step")
		}
	}
}
