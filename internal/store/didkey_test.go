package store

import (
	"testing"
)

// Three spellings of one US number are one incoming number when a rule is
// made or changed; a state that already has such a pair still loads and saves.
func TestInboundNumberSpellings(t *testing.T) {
	d := Dest{Type: "hangup"}
	st := Defaults()
	st.InboundRoutes = []InboundRoute{{ID: NewID(), Name: "First", DID: "+12025550100", Dest: d}}
	for _, n := range []string{"2025550100", "12025550100", "+12025550100"} {
		if got := st.DIDSpellingClash(InboundRoute{ID: NewID(), Name: "New", DID: n}); got != "First" {
			t.Errorf("%s: clash %q", n, got)
		}
	}
	for _, n := range []string{"2025550101", "5550100", "any"} {
		if got := st.DIDSpellingClash(InboundRoute{ID: NewID(), DID: n}); got != "" {
			t.Errorf("%s: clash %q", n, got)
		}
	}
	if got := st.DIDSpellingClash(st.InboundRoutes[0]); got != "" {
		t.Errorf("a rule clashes with itself: %q", got)
	}
	// An existing pair is not an error.
	st.InboundRoutes = append(st.InboundRoutes, InboundRoute{ID: NewID(), Name: "Second", DID: "2025550100", Dest: d})
	if err := st.Validate(); err != nil {
		t.Fatalf("a state with two spellings must still validate: %v", err)
	}
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(true, func(x *State) error { x.InboundRoutes = st.InboundRoutes; return nil }); err != nil {
		t.Fatalf("saving: %v", err)
	}
	if err := s.Update(true, func(x *State) error { x.Settings.RingSeconds = 25; return nil }); err != nil || len(s.Snapshot().InboundRoutes) != 2 {
		t.Fatalf("saving again: %v", err)
	}
}
