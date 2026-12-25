package store

import "strings"

// CodeTaken reports whether an enabled star code or a Home Assistant button
// has this exact code.
func (s *State) CodeTaken(code string) bool {
	for _, f := range s.FeatureCodes {
		if f.Enabled && f.Code == code {
			return true
		}
	}
	for _, a := range s.HAActions {
		if a.Code == code {
			return true
		}
	}
	return false
}

// PickupNumbers lists the numbers that pick up the call ringing one
// extension, best first: <pickup code><ext>, then **<ext> (Grandstream's
// default). A number is left out when an enabled star code or Home Assistant
// code already owns it, or when it starts with the enabled intercom code
// (that would reach the intercom instead). Nil when pickup is off.
func (s *State) PickupNumbers(ext string) []string {
	pickup, intercom := "", ""
	taken := map[string]bool{}
	for _, f := range s.FeatureCodes {
		if !f.Enabled {
			continue
		}
		switch f.Action {
		case "pickup":
			pickup = f.Code
		case "intercom":
			intercom = f.Code
		}
		taken[f.Code] = true
	}
	if pickup == "" {
		return nil
	}
	for _, a := range s.HAActions {
		taken[a.Code] = true
	}
	var out []string
	for _, c := range []string{pickup + ext, "**" + ext} {
		if taken[c] || (intercom != "" && strings.HasPrefix(c, intercom)) {
			continue
		}
		taken[c] = true
		out = append(out, c)
	}
	return out
}
