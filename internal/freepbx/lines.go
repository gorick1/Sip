package freepbx

import (
	"strconv"
	"strings"

	"github.com/gorick1/Sip/internal/store"
)

// isTelnyx says whether a host is Telnyx: exactly telnyx.com or a name under it.
func isTelnyx(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return h == "telnyx.com" || strings.HasSuffix(h, ".telnyx.com")
}

func transportOf(s string) string {
	s = strings.ToLower(s)
	for _, t := range []string{"tls", "tcp", "udp"} {
		if s == t || strings.HasSuffix(s, "-"+t) {
			return t
		}
	}
	return "udp"
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (p *planner) lines() {
	for _, tr := range p.f.Trunks {
		it := Item{ID: "trunk:" + tr.ID, Kind: "trunk", Name: tr.Name}
		name, nameNote := nameFor(tr.Name, "Phone line "+tr.ID)
		it.Name = name
		host := strings.TrimSpace(tr.Host)
		kind := "generic"
		if isTelnyx(host) {
			kind = "telnyx"
		}
		transport := transportOf(tr.Transport)
		port := tr.Port
		if port < 1 || port > 65535 {
			port = 5060
			if transport == "tls" {
				port = 5061
			}
		}
		user, secret := strings.TrimSpace(tr.User), tr.Secret
		if s, ok := p.ch.TrunkSecrets[it.ID]; ok && s != "" {
			secret = s
		}
		bits := []string{}
		if host != "" {
			bits = append(bits, host)
		}
		if user != "" {
			bits = append(bits, "user "+user)
		}
		if secret != "" {
			bits = append(bits, "password "+Mask)
		}
		notes := []string{strings.Join(bits, ", ") + ".", nameNote, "Comes over switched off, so FreePBX keeps your calls until you move your number."}
		if tr.Disabled {
			notes = append(notes, "It was switched off in FreePBX.")
		}
		it.Detail = joinNotes(notes...)
		var existing *store.Trunk
		for i := range p.st.Trunks {
			t := &p.st.Trunks[i]
			if t.Name == name && t.Host == host && t.Username == user && t.Port == port {
				existing = t
				break
			}
		}
		switch {
		case existing != nil:
			it.State = "same"
			p.setTarget("trunk:"+tr.ID, &it, true, existing.ID, name)
		case !store.ValidHost(host):
			it.State, it.Why = "needs", "The backup has no usable server address for this line. Add the line yourself under Connections."
		case user != "" && !store.ValidUsername(user):
			it.State, it.Why = "needs", "Its user name has characters SipDeck doesn't accept. Add the line yourself under Connections."
		case user != "" && secret == "":
			it.State, it.Why, it.NeedsSecret = "needs", "FreePBX didn't keep this line's password in the backup. Type it here to bring the line over.", true
		case secret != "" && !store.ValidSecret(secret):
			it.State, it.NeedsSecret = "needs", true
			it.Why = "Its password isn't one SipDeck accepts (12 to 64 letters, numbers and ! @ % ^ * _ + = . ~ -). Type the right one here to bring the line over."
		default:
			it.State, it.Ticked = "add", !p.skip[it.ID]
			t := store.Trunk{ID: store.NewID(), Name: name, Kind: kind, Host: host, Port: port, Transport: transport, Username: user,
				Secret: secret, Register: tr.Register == "send" && user != "" && secret != "", E164: kind == "telnyx",
				Codecs: []string{"ulaw", "alaw"}, Enabled: false, Headers: []store.Header{}, Match: []string{}}
			if kind == "telnyx" {
				t.Match = append([]string{}, store.TelnyxMatch...)
			}
			if d := digitsOnly(tr.CallerID); d != "" && store.ValidCallerID(d) {
				t.CallerIDNum = d
			}
			if fd := strings.TrimSpace(tr.FromDomain); fd != "" && store.ValidHost(fd) {
				t.FromDomain = fd
			}
			if it.Ticked {
				p.b.trunks = append(p.b.trunks, t)
				p.b.count++
			}
			p.setTarget("trunk:"+tr.ID, &it, it.Ticked, t.ID, name)
		}
		if it.State != "add" && it.State != "same" {
			p.setTarget("trunk:"+tr.ID, &it, false, "", name)
		}
		p.push(it)
	}
}

// featureActions maps FreePBX feature code names to SipDeck's star codes.
var featureActions = map[string]string{
	"myvoicemail": "vm_own", "dialvoicemail": "vm_any", "dnd_toggle": "dnd", "pickupexten": "pickup",
	"echotest": "echo", "echo": "echo", "intercom-prefix": "intercom", "fmf_toggle": "followme", "wakeup": "wakeup",
}

func (p *planner) features() {
	byAction := map[string]*store.FeatureCode{}
	for i := range p.st.FeatureCodes {
		fc := &p.st.FeatureCodes[i]
		if fc.Builtin {
			if _, ok := byAction[fc.Action]; !ok {
				byAction[fc.Action] = fc
			}
		}
	}
	handled := map[string]bool{}
	seenFeat := map[string]bool{}
	for _, f := range p.f.Features {
		fid := "feature:" + clip(f.Name, 60)
		for n := 2; seenFeat[fid]; n++ {
			fid = "feature:" + clip(f.Name, 60) + "~" + strconv.Itoa(n)
		}
		seenFeat[fid] = true
		it := Item{ID: fid, Kind: "feature", Number: f.Code, Name: f.Name}
		action, known := featureActions[strings.ToLower(f.Name)]
		fc := byAction[action]
		switch {
		case !known || fc == nil:
			it.State, it.Why = "cant", "SipDeck has no star code that does the same thing."
		case handled[action]:
			it.State, it.Why = "cant", "SipDeck already has this star code from another FreePBX one."
		case !f.Enabled:
			it.State, it.Why = "cant", "It was switched off in FreePBX."
		case !store.ValidFeatureCode(f.Code) || (action == "intercom" && !(len(f.Code) >= 2 && len(f.Code) <= 5 && f.Code[0] == '*' && isDigits(f.Code[1:]))):
			it.State, it.Why = "cant", "SipDeck can't use the code “"+clip(f.Code, 20)+"”."
		default:
			handled[action] = true
			it.Name = fc.Name
			switch {
			case fc.Code == f.Code:
				it.State = "same"
				it.Detail = "SipDeck's “" + fc.Name + "” already uses " + f.Code + "."
			case func() bool { _, taken := p.used[f.Code]; return taken }():
				it.State, it.NoRenumber = "clash", true
				it.Why = f.Code + " is already used by " + p.used[f.Code] + ", so SipDeck's “" + fc.Name + "” keeps " + fc.Code + "."
				it.Suggest = ""
			default:
				it.State, it.Ticked = "add", !p.skip[it.ID]
				it.Detail = "SipDeck's “" + fc.Name + "” changes from " + fc.Code + " to " + f.Code + "."
				if it.Ticked {
					delete(p.used, fc.Code)
					p.used[f.Code] = "the star code " + fc.Name
					p.b.codes[fc.ID] = f.Code
					p.b.count++
				}
			}
		}
		p.push(it)
	}
}

// ---- incoming ----

// normDID writes an incoming number one way: +1NXXNXXXXXX for US and Canada
// numbers however they were typed, else the digits (with a leading + kept).
func normDID(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "any") {
		return "any"
	}
	plus := strings.HasPrefix(s, "+")
	d := digitsOnly(s)
	nxx := func(x string) bool { return len(x) == 10 && x[0] >= '2' && x[0] <= '9' && x[3] >= '2' && x[3] <= '9' }
	switch {
	case nxx(d):
		return "+1" + d
	case len(d) == 11 && d[0] == '1' && nxx(d[1:]):
		return "+" + d
	case plus:
		return "+" + d
	}
	return d
}

func destEq(a, b *store.Dest) bool {
	if a == nil || a.Type == "hangup" {
		return b == nil || b.Type == "hangup"
	}
	return b != nil && *a == *b
}

func (p *planner) incoming() {
	exByDID := map[string]*store.InboundRoute{}
	for i := range p.st.InboundRoutes {
		r := &p.st.InboundRoutes[i]
		exByDID[store.DIDKey(r.DID)] = r
	}
	seen := map[string]string{} // the store's number key -> item id that has it
	for i, d := range p.f.DIDs {
		it := Item{ID: "did:" + strconv.Itoa(i), Kind: "did", Number: d.Number}
		did := normDID(d.Number)
		key := store.DIDKey(rawDID(d.Number)) // the same test the store and dialplan use
		if did == "any" {
			it.Number = "any number"
		} else {
			it.Number = did
		}
		name, nameNote := nameFor(d.Name, "Incoming "+did)
		it.Name = name
		dest, why := p.resolveDest(d.Dest)
		it.Detail = joinNotes(nameNote)
		switch {
		case strings.TrimSpace(d.CIDNum) != "":
			it.State, it.Why = "needs", "Only calls from one caller number used this rule in FreePBX; SipDeck can't limit a rule by caller yet. Make it yourself under Where calls go if you still need it."
		case did != "any" && !store.ValidCallerID(did):
			it.State, it.Why = "needs", "SipDeck can't use the number “"+clip(d.Number, 30)+"”."
		case seen[key] != "":
			it.State, it.Why = "needs", "The backup has more than one rule for this number (see "+seen[key]+"). Pick which one to keep under Where calls go."
		case why != "":
			it.State, it.Why = "needs", "It sent callers to "+why+" Make this rule yourself under Where calls go."
		default:
			seen[key] = it.ID
			if ex := exByDID[key]; ex != nil {
				if destEq(&ex.Dest, &dest) {
					it.State = "same"
				} else {
					it.State, it.Why = "needs", "SipDeck already has a rule (“"+ex.Name+"”) for this number, and it goes somewhere else. Change it under Where calls go if you want “"+name+"” from FreePBX."
				}
				break
			}
			it.State, it.Ticked = "add", !p.skip[it.ID]
			if it.Ticked {
				// Stored the way the Where calls go page saves a number (digits, a
				// leading + kept), as FreePBX had it. The dialplan matches the
				// other spellings of a US or Canada number too.
				p.b.inbound = append(p.b.inbound, store.InboundRoute{ID: store.NewID(), Name: name, DID: rawDID(d.Number), Dest: dest})
				p.b.count++
			}
		}
		p.push(it)
	}
}

// ---- outgoing ----

// dialLen is how many digits a pattern matches: [2-9] counts one, X N Z one each.
func dialLen(p string) int {
	n := 0
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '[':
			if j := strings.IndexByte(p[i:], ']'); j > 0 {
				i += j
			}
			n++
		case c == '-' || c == '_' || c == '|' || c == ' ':
		default:
			n++
		}
	}
	return n
}

func stripPattern(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "_")
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", ""), " ", "")
}

type routeGroup struct {
	strip    int
	prepend  string
	patterns []string
}

func (p *planner) outgoing() {
	for i, r := range p.f.Routes {
		it := Item{ID: "route:" + strconv.Itoa(i), Kind: "route"}
		name, nameNote := nameFor(r.Name, "Outgoing rule "+strconv.Itoa(i+1))
		it.Name = name
		lower := strings.ToLower(r.Name)
		emergency := "" // direct, prepend or catchall
		if strings.Contains(lower, "911") || strings.Contains(lower, "emergency") {
			emergency = "direct"
		}
		var groups []*routeGroup
		emergencyPat := ""
		var extra []Item
		usable, filtered := 0, 0
		for j, pt := range r.Patterns {
			prefix, pass := stripPattern(pt.Prefix), stripPattern(pt.Pass)
			full := prefix + pass
			if full == "" {
				extra = append(extra, Item{ID: it.ID + ":pat:" + strconv.Itoa(j), Kind: "route", Name: name, State: "needs",
					Why: "One of this rule's patterns was empty, so it can't be brought over."})
				continue
			}
			if k := emergencyKind(prefix, pass, strings.TrimSpace(pt.Prepend)); k != "" {
				if emergency == "" || k == "direct" || (k == "prepend" && emergency == "catchall") {
					emergency = k
				}
				emergencyPat = clip(full, 30)
			}
			if strings.TrimSpace(pt.CID) != "" {
				filtered++
				extra = append(extra, Item{ID: it.ID + ":pat:" + strconv.Itoa(j), Kind: "route", Name: name, Number: full, State: "needs",
					Why: "Only some callers used this in FreePBX; SipDeck can't limit a rule by caller yet."})
				continue
			}
			prep := strings.TrimSpace(pt.Prepend)
			switch {
			case !store.ValidRoutePattern(full):
				extra = append(extra, Item{ID: it.ID + ":pat:" + strconv.Itoa(j), Kind: "route", Name: name, Number: clip(full, 30), State: "needs",
					Why: "SipDeck can't use the pattern “" + clip(full, 30) + "”."})
				continue
			case dialLen(prefix) > 10 || !store.ValidPrepend(prep):
				extra = append(extra, Item{ID: it.ID + ":pat:" + strconv.Itoa(j), Kind: "route", Name: name, Number: clip(full, 30), State: "needs",
					Why: "Its digits to remove or add don't fit SipDeck's rules."})
				continue
			}
			usable++
			strip := dialLen(prefix)
			var g *routeGroup
			for _, x := range groups {
				if x.strip == strip && x.prepend == prep {
					g = x
				}
			}
			if g == nil {
				g = &routeGroup{strip: strip, prepend: prep}
				groups = append(groups, g)
			}
			g.patterns = append(g.patterns, full)
		}
		// Phone lines it uses.
		var trunkIDs, trunkNames, badTrunks []string
		for _, id := range r.Trunks {
			t, found := p.res["trunk:"+id]
			switch {
			case !found:
				d := ""
				for _, x := range p.f.Dropped {
					if x.ID == "dropped-trunk:"+id {
						d = " (" + clip(x.Name, 30) + ")"
					}
				}
				badTrunks = append(badTrunks, "phone line "+clip(id, 20)+d+" isn't coming over")
			case !t.ok:
				badTrunks = append(badTrunks, t.label+" "+t.why)
			default:
				trunkIDs = append(trunkIDs, t.id)
				trunkNames = append(trunkNames, t.label)
			}
		}
		it.Detail = joinNotes(strconv.Itoa(usable)+" patterns.", nameNote)
		switch {
		case emergency != "":
			it.State = "cant"
			switch emergency {
			case "catchall":
				it.Why = "A catch-all pattern (" + emergencyPat + ") would also send 911 and 933 calls through this rule, so SipDeck leaves it out. Make it again under Where calls go without that pattern."
			case "prepend":
				it.Why = "The digits it adds can build a 911 or 933 call (" + emergencyPat + "), so SipDeck leaves it out. SipDeck makes its own 911 rule when you connect a line."
			default:
				it.Why = "It dials 911 or 933. SipDeck makes its own 911 rule when you connect a line."
			}
			extra = nil // the whole rule is left out, so its patterns need no separate lines
		case len(r.Patterns) > 0 && filtered == len(r.Patterns):
			it.State, it.Why = "needs", "Only some callers used this in FreePBX; SipDeck can't limit a rule by caller yet."
			extra = nil
		case usable == 0:
			it.State, it.Why = "needs", "None of its patterns can come over."
			extra = nil
		case len(badTrunks) > 0:
			it.State, it.Why = "needs", "It uses phone lines that aren't coming over first: "+strings.Join(badTrunks, "; ")+"."
		case len(trunkIDs) == 0:
			it.State, it.Why = "needs", "It doesn't use any phone line."
		case len(trunkIDs) > 8:
			it.State, it.Why = "needs", "SipDeck rules use up to 8 phone lines."
		default:
			tooMany := false
			for _, g := range groups {
				if len(g.patterns) > 32 {
					tooMany = true
				}
			}
			if tooMany {
				it.State, it.Why = "needs", "SipDeck rules hold up to 32 patterns."
				break
			}
			var routes []store.OutboundRoute
			for k, g := range groups {
				rn := name
				if k > 0 {
					suffix := " " + strconv.Itoa(k+1)
					if len(rn)+len(suffix) > 40 {
						rn = strings.TrimSpace(rn[:40-len(suffix)])
					}
					rn += suffix
				}
				routes = append(routes, store.OutboundRoute{ID: store.NewID(), Name: rn, Patterns: g.patterns, Strip: g.strip, Prepend: g.prepend, Trunks: trunkIDs})
			}
			it.Detail = joinNotes(it.Detail, "Uses "+strings.Join(trunkNames, ", ")+".", func() string {
				if len(routes) > 1 {
					return "Comes over as " + strconv.Itoa(len(routes)) + " rules, because its patterns remove and add different digits."
				}
				return ""
			}())
			// Already here when every part exists with the same lines.
			allSame := true
			for _, nr := range routes {
				found := false
				for _, ex := range p.st.OutboundRoutes {
					if ex.Strip == nr.Strip && ex.Prepend == nr.Prepend && sameStrings(ex.Patterns, nr.Patterns) && sameStrings(ex.Trunks, nr.Trunks) {
						found = true
					}
				}
				if !found {
					allSame = false
				}
			}
			if allSame {
				it.State = "same"
				break
			}
			it.State, it.Ticked = "add", !p.skip[it.ID]
			if it.Ticked {
				p.b.outbound = append(p.b.outbound, routes...)
				p.b.count++
			}
		}
		p.push(it)
		p.items = append(p.items, extra...)
	}
}

// ---- contacts ----

// canonNumber writes a phone number one way so two spellings compare equal.
func canonNumber(s string) string {
	d := digitsOnly(s)
	switch {
	case len(d) == 10:
		return "+1" + d
	case len(d) == 11 && d[0] == '1':
		return "+" + d
	}
	if strings.HasPrefix(strings.TrimSpace(s), "+") {
		return "+" + d
	}
	return d
}

func contactLabel(t string) string {
	t = strings.ToLower(t)
	switch {
	case strings.Contains(t, "cell") || strings.Contains(t, "mobile") || strings.Contains(t, "iphone"):
		return "mobile"
	case strings.Contains(t, "home"):
		return "home"
	case strings.Contains(t, "work") || strings.Contains(t, "office"):
		return "work"
	}
	return "other"
}

func (p *planner) contacts() {
	byNum := map[string]*store.Contact{}
	for i := range p.st.Contacts {
		c := &p.st.Contacts[i]
		for _, n := range c.Numbers {
			byNum[canonNumber(n.Number)] = c
		}
	}
	room := 5000 - len(p.st.Contacts)
	seen := map[string]string{}
	for i, c := range p.f.Contacts {
		it := Item{ID: "contact:" + strconv.Itoa(i), Kind: "contact"}
		name := strings.Join(strings.Fields(c.Name), " ")
		if len([]rune(name)) > 60 {
			name = string([]rune(name)[:60])
		}
		it.Name = name
		var nums []store.ContactNumber
		have := map[string]bool{}
		for _, n := range c.Numbers {
			cn := canonNumber(n.Number)
			if !store.ValidCallerID(cn) || have[cn] {
				continue
			}
			have[cn] = true
			nums = append(nums, store.ContactNumber{Label: contactLabel(n.Type), Number: cn})
		}
		note := ""
		if len(nums) > 8 {
			nums, note = nums[:8], "Only its first 8 numbers came over."
		}
		if len(nums) > 0 {
			it.Number = nums[0].Number
		}
		company := strings.Join(strings.Fields(c.Company), " ")
		it.Detail = note
		var dupOf string
		for _, n := range nums {
			if x := seen[n.Number]; x != "" {
				dupOf = x
			}
		}
		var clashWith *store.Contact
		for _, n := range nums {
			if x := byNum[n.Number]; x != nil {
				clashWith = x
			}
		}
		switch {
		case !store.ValidContactName(name):
			it.State, it.Why = "cant", "The name “"+clip(name, 30)+"” can't be used in SipDeck's phone book."
		case len(nums) == 0:
			it.State, it.Why = "cant", "None of its phone numbers can be used."
		case dupOf != "":
			it.State, it.Why = "cant", "The same person is listed twice in the backup."
		case clashWith != nil:
			if clashWith.Name == name {
				it.State = "same"
			} else {
				it.State, it.Why = "needs", "SipDeck's phone book already has “"+clashWith.Name+"” with one of these numbers. Change it by hand if the name should differ."
			}
		case room <= 0:
			it.State, it.Why = "cant", "SipDeck's phone book is full (5000)."
		default:
			it.State, it.Ticked = "add", !p.skip[it.ID]
			if it.Ticked {
				room--
				ct := store.Contact{ID: store.NewID(), Name: name, Numbers: nums}
				if company != "" && store.ValidContactName(company) {
					ct.Company = company
				}
				p.b.contacts = append(p.b.contacts, ct)
				p.b.count++
			}
		}
		if it.State == "add" || it.State == "same" || it.State == "needs" {
			for _, n := range nums {
				seen[n.Number] = it.ID
			}
		}
		p.push(it)
	}
}

// emergencyKind says whether a pattern can put 911 or 933 on the line: "direct"
// when it is written for them, "catchall" when it matches them among many
// other numbers, "prepend" when the digits it adds build them. "" when it can't.
func emergencyKind(prefix, pass, prepend string) string {
	full := prefix + pass
	targets := []string{"911", "933"}
	hit := func(pat string) bool {
		if pat == "" || !store.ValidRoutePattern(pat) {
			return false
		}
		for _, t := range targets {
			if store.PatternMatch(pat, t) {
				return true
			}
		}
		return false
	}
	if hit(full) || hit(pass) {
		// Written for emergencies, or one of many numbers it takes?
		for _, other := range []string{"2025550100", "12025550100", "5550100", "0112025550100", "4155550100", "411"} {
			if (store.ValidRoutePattern(full) && store.PatternMatch(full, other)) || (pass != "" && store.ValidRoutePattern(pass) && store.PatternMatch(pass, other)) {
				return "catchall"
			}
		}
		return "direct"
	}
	if store.ValidRoutePattern(pass) {
		for _, t := range targets {
			for k := 0; k < len(t); k++ {
				if prepend == t[:k] && store.PatternMatch(pass, t[k:]) {
					return "prepend"
				}
			}
		}
	}
	return ""
}

// rawDID is a number as the Where calls go page stores it: digits, with a
// leading + kept, or "any".
func rawDID(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "any") {
		return "any"
	}
	d := digitsOnly(s)
	if strings.HasPrefix(s, "+") {
		return "+" + d
	}
	return d
}
