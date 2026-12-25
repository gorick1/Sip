package store

import "strings"

// DialResult says in plain terms what happens when a phone dials a number.
type DialResult struct {
	// Kind is code, intercom, extension, mailbox, group, assistant, page, menu, door, outside,
	// blocked (the phone may not call out), noline (a rule matches but every
	// line it uses is off) or none (nothing matches).
	Kind     string   `json:"kind"`
	Name     string   `json:"name,omitempty"`      // what answers, or the rule used
	RouteID  string   `json:"route_id,omitempty"`  // outbound route
	Lines    []string `json:"lines,omitempty"`     // trunk names, in the order tried
	Sends    string   `json:"sends,omitempty"`     // the number the first line is asked to call
	CallerID string   `json:"caller_id,omitempty"` // what the other person sees
}

// WhatHappens follows a dialled number the way the generated dialplan does:
// star codes first, then numbers inside the house, then the outbound routes
// in order. from is the calling extension's id, or "" for a typical phone
// that may call out.
func (st *State) WhatHappens(number, from string) DialResult {
	ext := &Extension{Outbound: true}
	for i := range st.Extensions {
		if st.Extensions[i].ID == from {
			ext = &st.Extensions[i]
		}
	}
	for _, f := range st.FeatureCodes {
		if !f.Enabled || !KnownFeature(f.Action) {
			continue
		}
		if f.Code == number {
			return DialResult{Kind: "code", Name: f.Name}
		}
		if rest, ok := strings.CutPrefix(number, f.Code); ok && f.Action == "intercom" {
			for _, e := range st.Extensions {
				if e.Number == rest {
					return DialResult{Kind: "intercom", Name: e.Name}
				}
			}
			for _, g := range st.PageGroups {
				if g.Number == rest && !st.CodeTaken(number) {
					return DialResult{Kind: "page", Name: g.Name}
				}
			}
		}
	}
	for _, a := range st.HAActions {
		if a.Code == number {
			return DialResult{Kind: "code", Name: a.Name}
		}
	}
	for _, e := range st.Extensions {
		if e.Number == number {
			return DialResult{Kind: "extension", Name: e.Name}
		}
	}
	for _, b := range st.Mailboxes {
		if b.Number == number {
			return DialResult{Kind: "mailbox", Name: b.Name}
		}
	}
	for _, g := range st.RingGroups {
		if g.Number == number {
			return DialResult{Kind: "group", Name: g.Name}
		}
	}
	for _, a := range st.Assistants {
		if a.Number == number {
			return DialResult{Kind: "assistant", Name: a.Name}
		}
	}
	for _, g := range st.PageGroups {
		if g.Number == number {
			return DialResult{Kind: "page", Name: g.Name}
		}
	}
	for _, m := range st.IVRs {
		if m.Number != "" && m.Number == number {
			return DialResult{Kind: "menu", Name: m.Name}
		}
	}
	for _, d := range st.Doorbells {
		if d.Number != "" && d.Number == number {
			return DialResult{Kind: "door", Name: d.Name}
		}
	}
	for _, r := range st.OutboundRoutes {
		for _, p := range r.Patterns {
			if !PatternMatch(p, number) {
				continue
			}
			res := DialResult{Kind: "outside", Name: r.Name, RouteID: r.ID}
			if !ext.Outbound {
				res.Kind = "blocked"
				return res
			}
			for _, id := range r.Trunks {
				for i := range st.Trunks {
					t := &st.Trunks[i]
					if t.ID != id || !t.Enabled || t.AssistantID != "" {
						continue
					}
					if len(res.Lines) == 0 {
						sends := r.Rewrite(number)
						if t.E164 {
							sends = toE164(sends)
						}
						res.Sends = sends
						res.CallerID = ext.CallerIDNum
						if res.CallerID == "" {
							res.CallerID = t.CallerIDNum
						}
					}
					res.Lines = append(res.Lines, t.Name)
				}
			}
			if len(res.Lines) == 0 {
				res.Kind = "noline"
			}
			return res
		}
	}
	return DialResult{Kind: "none"}
}

// Rewrite is the number the rule asks its lines to call when a phone dials
// number, before any line's own clean-up.
func (o *OutboundRoute) Rewrite(number string) string {
	if o.Strip < len(number) {
		return o.Prepend + number[o.Strip:]
	}
	return o.Prepend
}

// toE164 mirrors the per-trunk US/Canada number clean-up in the dialplan.
func toE164(n string) string {
	if len(n) == 10 && n[0] != '+' {
		return "+1" + n
	}
	if len(n) == 11 && n[0] == '1' {
		return "+" + n
	}
	return n
}
