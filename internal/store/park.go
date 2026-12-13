package store

// ParkSpots lists the numbers a parked call waits on. They are fixed.
func ParkSpots() []string {
	return []string{"71", "72", "73", "74", "75", "76", "77", "78", "79"}
}

// ParkCode is the star code that parks a call, or "" when call park is off.
func (s *State) ParkCode() string {
	for _, f := range s.FeatureCodes {
		if f.Action == "park" && f.Enabled {
			return f.Code
		}
	}
	return ""
}

// numberTaken reports whether n is already dialled for something: an
// extension, shared mailbox, ring group, menu, page group, enabled star code,
// Home Assistant button or doorbell. The same kinds Validate claims.
func numberTaken(st *State, n string) bool {
	for _, e := range st.Extensions {
		if e.Number == n {
			return true
		}
	}
	for _, b := range st.Mailboxes {
		if b.Number == n {
			return true
		}
	}
	for _, g := range st.RingGroups {
		if g.Number == n {
			return true
		}
	}
	for _, a := range st.Assistants {
		if a.Number == n {
			return true
		}
	}
	for _, m := range st.IVRs {
		if m.Number == n {
			return true
		}
	}
	for _, g := range st.PageGroups {
		if g.Number == n {
			return true
		}
	}
	for _, f := range st.FeatureCodes {
		if f.Enabled && f.Code == n {
			return true
		}
	}
	for _, a := range st.HAActions {
		if a.Code == n {
			return true
		}
	}
	for _, d := range st.Doorbells {
		if d.Number == n {
			return true
		}
	}
	return false
}
