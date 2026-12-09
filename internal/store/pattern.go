package store

import "strings"

// PatternMatch reports whether number would match an outbound-route pattern
// the way Asterisk matches "_" extension patterns: X is 0-9, N is 2-9, Z is
// 1-9, [...] is a set (ranges allowed), "." is one or more of anything, "!"
// is zero or more, and "-" outside a set is ignored. A pattern without any
// of those is an exact number.
func PatternMatch(pattern, number string) bool {
	if !strings.ContainsAny(pattern, "XNZxnz.![") {
		return pattern == number
	}
	return matchFrom(pattern, number)
}

func matchFrom(p, n string) bool {
	for p != "" {
		c := p[0]
		switch {
		case c == '-':
			p = p[1:]
			continue
		case c == '.':
			return len(n) >= 1
		case c == '!':
			return true
		}
		if n == "" {
			return false
		}
		d := n[0]
		switch c {
		case 'X', 'x':
			if d < '0' || d > '9' {
				return false
			}
		case 'N', 'n':
			if d < '2' || d > '9' {
				return false
			}
		case 'Z', 'z':
			if d < '1' || d > '9' {
				return false
			}
		case '[':
			end := strings.IndexByte(p, ']')
			if end < 0 || !inSet(p[1:end], d) {
				return false
			}
			p = p[end:] // the ']' is dropped below
		default:
			if c != d {
				return false
			}
		}
		p, n = p[1:], n[1:]
	}
	return n == ""
}

func inSet(set string, d byte) bool {
	for i := 0; i < len(set); i++ {
		if i+2 < len(set) && set[i+1] == '-' {
			if d >= set[i] && d <= set[i+2] {
				return true
			}
			i += 2
			continue
		}
		if set[i] == d {
			return true
		}
	}
	return false
}

// Routable reports whether some outbound route has a pattern matching num.
func (st *State) Routable(num string) bool {
	for _, r := range st.OutboundRoutes {
		for _, p := range r.Patterns {
			if PatternMatch(p, num) {
				return true
			}
		}
	}
	return false
}

// DialableForm returns the first way of writing num that an outbound route
// matches: as given, without a leading "+", or without the country code 1
// (NANP numbers typed as +1 555 ... while routes use NXXNXXXXXX). It returns
// "" when no route can dial it.
func (st *State) DialableForm(num string) string {
	cands := []string{num}
	d := strings.TrimPrefix(num, "+")
	if d != num {
		cands = append(cands, d)
	}
	if len(d) == 11 && d[0] == '1' {
		cands = append(cands, d[1:])
	}
	for _, c := range cands {
		if st.Routable(c) {
			return c
		}
	}
	return ""
}
