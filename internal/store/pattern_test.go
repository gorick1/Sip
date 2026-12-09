package store

import "testing"

func TestPatternMatch(t *testing.T) {
	for _, c := range []struct {
		p, n string
		want bool
	}{
		{"NXXNXXXXXX", "5552223333", true},
		{"NXXNXXXXXX", "5551112222", false}, // 4th digit must be 2-9
		{"1NXXNXXXXXX", "15552223333", true},
		{"1NXXNXXXXXX", "5552223333", false},
		{"011.", "01144123", true},
		{"011.", "011", false},
		{"9!", "9", true},
		{"+.", "+4420", true},
		{"[2-4]XX", "399", true},
		{"[2-4]XX", "599", false},
		{"[25]XX", "500", true},
		{"1-NXX-NXX-XXXX", "15552223333", true},
		{"911", "911", true},
		{"911", "9111", false},
		{"Z", "0", false},
	} {
		if got := PatternMatch(c.p, c.n); got != c.want {
			t.Errorf("PatternMatch(%q,%q)=%v", c.p, c.n, got)
		}
	}
}

func TestDialableForm(t *testing.T) {
	st := &State{OutboundRoutes: []OutboundRoute{{Patterns: []string{"NXXNXXXXXX", "011."}}}}
	for in, want := range map[string]string{"+15558675309": "5558675309", "15558675309": "5558675309",
		"5558675309": "5558675309", "01144207946": "01144207946", "+442079460000": "", "5551112222": ""} {
		if got := st.DialableForm(in); got != want {
			t.Errorf("DialableForm(%q)=%q want %q", in, got, want)
		}
	}
	st.OutboundRoutes[0].Patterns = []string{"+."}
	if got := st.DialableForm("+15558675309"); got != "+15558675309" {
		t.Errorf("E.164 route: %q", got)
	}
}
