package freepbx

import (
	"sort"
	"strconv"
	"strings"

	"github.com/gorick1/Sip/internal/store"
)

// Mask stands in for a secret in anything shown to a person.
const Mask = "••••••••"

// Choices are what the person decided on the check screen.
type Choices struct {
	Untick       []string          `json:"untick"`        // item ids not to bring over
	Renumber     map[string]string `json:"renumber"`      // item id -> the number to use instead
	Skip         []string          `json:"skip"`          // clashing item ids to leave out
	TrunkSecrets map[string]string `json:"trunk_secrets"` // item id -> password typed in
}

// Group is one titled list on the check screen.
type Group struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Items []Item `json:"items"`
}

// Plan is what bringing a backup over would do.
type Plan struct {
	Groups       []Group  `json:"groups"`
	NeedsYou     []Item   `json:"needs_you"`
	CantComeOver []Item   `json:"cant_come_over"`
	Already      []Item   `json:"already"`
	Unread       []Part   `json:"unread"`
	Problems     []string `json:"problems"`
	Version      string   `json:"version"`
	Tested       bool     `json:"tested"`
	Legacy       bool     `json:"legacy"`
	Ticked       int      `json:"ticked"` // how many things Bring these over will add or change
}

var groupTitles = []struct{ key, title string }{
	{"people", "People and rooms"},
	{"voicemail", "Voicemail"},
	{"ringgroups", "Ring groups"},
	{"paging", "Paging"},
	{"codes", "Codes"},
	{"incoming", "Incoming calls"},
	{"outgoing", "Outgoing calls"},
	{"lines", "Phone lines"},
	{"contacts", "Phone book"},
}

var kindGroup = map[string]string{"user": "people", "box": "voicemail", "ringgroup": "ringgroups", "page": "paging",
	"feature": "codes", "did": "incoming", "route": "outgoing", "trunk": "lines", "contact": "contacts"}

// what Apply would add.
type built struct {
	ext      []store.Extension
	boxes    []store.Mailbox
	rgs      []store.RingGroup
	pgs      []store.PageGroup
	trunks   []store.Trunk
	outbound []store.OutboundRoute
	inbound  []store.InboundRoute
	contacts []store.Contact
	codes    map[string]string // feature code id -> new code
	count    int
}

// target is where something that other items point at ended up.
type target struct {
	ok    bool
	id    string // SipDeck id when ok
	label string // "Office (201)"
	why   string // when not ok
	vm    bool   // a person with voicemail on
}

type planner struct {
	unread    []Part // parts of the backup SipDeck doesn't know at all
	f         *Found
	st        *store.State
	ch        Choices
	skip      map[string]bool
	used      map[string]string // number -> who has it
	fromState map[string]bool   // used by something already in SipDeck
	suggested map[string]bool
	items     []Item
	b         built
	res       map[string]target // "ext:201", "box:300", "rg:700", "page:600", "trunk:1"
	nextN     int
}

// BuildPlan works out what bringing f over would do, against what SipDeck
// holds now. It changes nothing.
func BuildPlan(f *Found, st *store.State, ch Choices) *Plan {
	p, _ := newPlan(f, st, ch)
	return p
}

// Apply adds what BuildPlan lists as ticked to st, all together. The caller
// saves st (through Store.Update, which validates it once, at the end).
func Apply(st *store.State, f *Found, ch Choices) (added int, err error) {
	_, b := newPlan(f, st, ch)
	if b.count == 0 {
		return 0, &store.ValidationError{Msg: "There's nothing ticked to bring over."}
	}
	st.Extensions = append(st.Extensions, b.ext...)
	st.Mailboxes = append(st.Mailboxes, b.boxes...)
	st.RingGroups = append(st.RingGroups, b.rgs...)
	st.PageGroups = append(st.PageGroups, b.pgs...)
	st.Trunks = append(st.Trunks, b.trunks...)
	// Imported rules go after the ones SipDeck already has, so a call that
	// matched an existing rule still takes it.
	st.OutboundRoutes = append(st.OutboundRoutes, b.outbound...)
	st.InboundRoutes = append(st.InboundRoutes, b.inbound...)
	st.Contacts = append(st.Contacts, b.contacts...)
	for i := range st.FeatureCodes {
		if c, ok := b.codes[st.FeatureCodes[i].ID]; ok {
			st.FeatureCodes[i].Code = c
		}
	}
	return b.count, nil
}

func newPlan(f *Found, st *store.State, ch Choices) (*Plan, *built) {
	f, extra := capped(f)
	p := &planner{f: f, st: st, ch: ch, skip: map[string]bool{}, used: map[string]string{}, fromState: map[string]bool{},
		suggested: map[string]bool{}, res: map[string]target{}, nextN: 100, b: built{codes: map[string]string{}}}
	for _, id := range ch.Untick {
		p.skip[id] = true
	}
	for _, id := range ch.Skip {
		p.skip[id] = true
	}
	p.loadUsed()
	p.people()
	p.boxes()
	p.pageGroups() // before ring groups, which can send callers to a page group
	p.ringGroups()
	p.lines()
	p.features()
	p.incoming()
	p.outgoing()
	p.contacts()
	seen := map[string]bool{}
	for i, d := range append(append([]Item{}, f.Dropped...), extra...) {
		d.State = "cant"
		if d.ID == "" || seen[d.ID] {
			d.ID = "dropped:" + strconv.Itoa(i)
		}
		seen[d.ID] = true
		p.items = append(p.items, d)
	}
	// Rows past the listing limit are counted by kind, one line each.
	var kinds []string
	for k := range f.MoreDropped {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		p.items = append(p.items, Item{ID: "dropped-more:" + k, Kind: k, State: "cant",
			Name: "and " + strconv.Itoa(f.MoreDropped[k]) + " more " + kindWord(k) + " that couldn't come over",
			Why:  "There were too many to list."})
	}
	// Parts of the backup SipDeck knows about but can't read: each is listed
	// with what to do instead.
	var unread []Part
	for _, part := range f.Other {
		m, ok := knownModules[strings.ToLower(part.Module)]
		if !ok {
			unread = append(unread, part)
			continue
		}
		why := m.why
		if m.where != "" {
			why += " Add it under " + m.where + "."
		}
		p.items = append(p.items, Item{ID: "module:" + part.Module, Kind: "module", Name: m.name + " (" + strconv.Itoa(part.Count) + ")", State: "cant", Why: why})
	}
	p.unread = unread
	return p.assemble(), &p.b
}

// capped limits every list to its cap, listing the extras as can't come over.
func capped(f *Found) (*Found, []Item) {
	g := *f
	var extra []Item
	cut := func(kind string, n, cap int, name func(i int) (num, nm string)) int {
		if n <= cap {
			return n
		}
		for i := cap; i < n; i++ {
			num, nm := name(i)
			extra = append(extra, Item{Kind: kind, Number: num, Name: nm, Why: "Too many in one backup (SipDeck reads up to " + strconv.Itoa(cap) + " of these)."})
		}
		return cap
	}
	g.Users = g.Users[:cut("user", len(g.Users), CapExtensions, func(i int) (string, string) { return g.Users[i].Number, g.Users[i].Name })]
	g.SharedBoxes = g.SharedBoxes[:cut("box", len(g.SharedBoxes), CapMailboxes, func(i int) (string, string) { return g.SharedBoxes[i].Number, g.SharedBoxes[i].Name })]
	g.RingGroups = g.RingGroups[:cut("ringgroup", len(g.RingGroups), CapRingGroups, func(i int) (string, string) { return g.RingGroups[i].Number, g.RingGroups[i].Name })]
	g.PageGroups = g.PageGroups[:cut("page", len(g.PageGroups), CapPageGroups, func(i int) (string, string) { return g.PageGroups[i].Number, g.PageGroups[i].Name })]
	g.DIDs = g.DIDs[:cut("did", len(g.DIDs), CapDIDs, func(i int) (string, string) { return g.DIDs[i].Number, g.DIDs[i].Name })]
	g.Routes = g.Routes[:cut("route", len(g.Routes), CapRoutes, func(i int) (string, string) { return "", g.Routes[i].Name })]
	g.Trunks = g.Trunks[:cut("trunk", len(g.Trunks), CapTrunks, func(i int) (string, string) { return "", g.Trunks[i].Name })]
	g.Contacts = g.Contacts[:cut("contact", len(g.Contacts), CapContacts, func(i int) (string, string) { return "", g.Contacts[i].Name })]
	g.Features = g.Features[:cut("feature", len(g.Features), CapFeatures, func(i int) (string, string) { return g.Features[i].Code, g.Features[i].Name })]
	return &g, extra
}

func (p *planner) assemble() *Plan {
	out := &Plan{Unread: p.unread, Problems: p.f.Problems, Version: p.f.Version, Tested: Tested(p.f.Version), Legacy: p.f.Legacy,
		NeedsYou: []Item{}, CantComeOver: []Item{}, Already: []Item{}, Groups: []Group{}}
	if out.Unread == nil {
		out.Unread = []Part{}
	}
	if out.Problems == nil {
		out.Problems = []string{}
	}
	byKey := map[string]*Group{}
	for _, g := range groupTitles {
		out.Groups = append(out.Groups, Group{Key: g.key, Title: g.title, Items: []Item{}})
	}
	for i := range out.Groups {
		byKey[out.Groups[i].Key] = &out.Groups[i]
	}
	for _, it := range p.items {
		switch it.State {
		case "add", "clash":
			if g := byKey[kindGroup[it.Kind]]; g != nil {
				g.Items = append(g.Items, it)
			}
			if it.State == "add" && it.Ticked {
				out.Ticked++
			}
		case "same":
			out.Already = append(out.Already, it)
		case "needs":
			out.NeedsYou = append(out.NeedsYou, it)
		default:
			out.CantComeOver = append(out.CantComeOver, it)
		}
	}
	if n := len(out.CantComeOver); n > maxListed {
		out.CantComeOver = append(out.CantComeOver[:maxListed:maxListed], Item{ID: "cant:more", Kind: "more", State: "cant",
			Name: "and " + strconv.Itoa(n-maxListed) + " more", Why: "There were too many to list."})
	}
	// Groups with nothing in them are left out.
	kept := out.Groups[:0]
	for _, g := range out.Groups {
		if len(g.Items) > 0 {
			kept = append(kept, g)
		}
	}
	out.Groups = kept
	return out
}

// ---- numbers ----

func (p *planner) loadUsed() {
	st := p.st
	own := func(n, who string) {
		if n != "" {
			p.used[n] = who
			p.fromState[n] = true
		}
	}
	for _, e := range st.Extensions {
		own(e.Number, "the extension "+e.Name)
	}
	for _, m := range st.Mailboxes {
		own(m.Number, "the shared mailbox "+m.Name)
	}
	for _, g := range st.RingGroups {
		own(g.Number, "the ring group "+g.Name)
	}
	for _, g := range st.PageGroups {
		own(g.Number, "the page group "+g.Name)
	}
	for _, a := range st.Assistants {
		own(a.Number, "the AI assistant "+a.Name)
	}
	for _, d := range st.Doorbells {
		own(d.Number, "the doorbell "+d.Name)
	}
	for _, m := range st.IVRs {
		own(m.Number, "the call menu "+m.Name)
	}
	for _, a := range st.HAActions {
		own(a.Code, "the Home Assistant button "+a.Name)
	}
	for _, c := range st.FeatureCodes {
		if c.Enabled {
			own(c.Code, "the star code "+c.Name)
		}
	}
	if st.ParkCode() != "" {
		for _, n := range store.ParkSpots() {
			own(n, "call park")
		}
	}
}

// suggest is the next free house number, never offered twice.
func (p *planner) suggest() string {
	for ; p.nextN < 1000000; p.nextN++ {
		n := strconv.Itoa(p.nextN)
		if _, taken := p.used[n]; !taken && !p.suggested[n] && !store.EmergencyNumber(n) {
			p.suggested[n] = true
			p.nextN++
			return n
		}
	}
	return ""
}

func numberWhy(num string) string {
	switch {
	case store.EmergencyNumber(num):
		return num + " can't be used here: 911 and 933 are kept for emergency calls."
	case num == "" || !store.ValidExtNum(num):
		return "SipDeck numbers are 2 to 6 digits, and “" + clip(num, 20) + "” isn't."
	}
	return ""
}

// claimNum decides what an item does with its number. sameExisting says
// whether SipDeck already has this very thing at the number. The answer is
// the number to use, and whether the item is going ahead (state add or same).
func (p *planner) claimNum(it *Item, num, label string, sameExisting func() bool) (string, bool) {
	why := numberWhy(num)
	if why == "" {
		if owner, taken := p.used[num]; taken {
			if p.fromState[num] && sameExisting != nil && sameExisting() {
				it.State = "same"
				return num, true
			}
			why = num + " is already used by " + owner + "."
			if !p.fromState[num] {
				why = num + " is used twice in this backup (by " + owner + ")."
			}
		} else {
			p.used[num] = label
			it.State = "add"
			it.Ticked = !p.skip[it.ID]
			if !it.Ticked {
				delete(p.used, num)
			}
			return num, it.Ticked
		}
	}
	it.State, it.Why = "clash", why
	it.Suggest = p.suggest()
	if cand := strings.TrimSpace(p.ch.Renumber[it.ID]); cand != "" {
		switch w := numberWhy(cand); {
		case w != "":
			it.State, it.Why = "needs", "The number you picked doesn't work. "+w
		case p.used[cand] != "":
			it.State, it.Why = "needs", "The number you picked, "+cand+", is already used by "+p.used[cand]+"."
		default:
			p.used[cand] = label
			it.State, it.Why, it.Use, it.Ticked = "add", "", cand, !p.skip[it.ID]
			if !it.Ticked {
				delete(p.used, cand)
			}
			return cand, it.Ticked
		}
	}
	return "", false
}

// ---- small helpers ----

// cleanedName keeps what SipDeck allows in a name (letters, numbers, space
// and . _ ' & -), at most 40 characters.
func cleanedName(n string) string {
	var b strings.Builder
	for _, r := range n {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" ._'&-", r) {
			b.WriteRune(r)
		}
	}
	s := strings.Join(strings.Fields(b.String()), " ")
	if len(s) > 40 {
		s = strings.TrimSpace(s[:40])
	}
	return s
}

// nameFor cleans a name, using fallback when nothing is left. It says if it changed it.
func nameFor(n, fallback string) (string, string) {
	c := cleanedName(n)
	if c == "" {
		return fallback, ""
	}
	if c != strings.TrimSpace(n) {
		return c, "Named “" + c + "” because SipDeck names can't hold some characters."
	}
	return c, ""
}

func joinNotes(notes ...string) string {
	var out []string
	for _, n := range notes {
		if n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

func (p *planner) push(it Item) { p.items = append(p.items, it) }

func labelOf(name, num string) string {
	if name == "" {
		return num
	}
	return name + " (" + num + ")"
}

// unresolved describes why a target didn't come over, for the items that point at it.
func (p *planner) unresolved(key string) string {
	if t, ok := p.res[key]; ok {
		return t.label + " " + t.why
	}
	return ""
}

// setTarget records where an item ended up, for things that point at it.
func (p *planner) setTarget(key string, it *Item, ok bool, id, label string) {
	t := target{label: label}
	switch {
	case ok:
		t.ok, t.id = true, id
	case it.State == "add" && !it.Ticked:
		t.why = "isn't coming over (you unticked it)."
	case it.State == "clash":
		t.why = "isn't coming over (its number is already used in SipDeck; skip or pick another number)."
	case it.State == "needs":
		t.why = "needs you first: " + it.Why
	default:
		t.why = "can't come over: " + it.Why
	}
	p.res[key] = t
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string{}, a...), append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// maxListed is how many can't-come-over rows are listed by name.
const maxListed = 1000

func kindWord(k string) string {
	switch k {
	case "user":
		return "people"
	case "contact":
		return "phone book entries"
	case "did":
		return "incoming call rules"
	case "ringgroup":
		return "ring groups"
	case "page":
		return "page groups"
	case "trunk":
		return "phone lines"
	case "route":
		return "outgoing call rules"
	case "feature":
		return "star codes"
	case "box":
		return "shared mailboxes"
	}
	return "items"
}

// knownModules are parts of a FreePBX backup SipDeck doesn't bring over, with
// what to do instead.
var knownModules = map[string]struct{ name, why, where string }{
	"ivr":            {"Call menus (IVR)", "SipDeck can't read FreePBX call menus.", "Where calls go"},
	"timeconditions": {"Time conditions", "SipDeck can't read FreePBX time conditions.", "Where calls go"},
	"daynight":       {"Day/night switches", "SipDeck can't read FreePBX day/night switches.", "Where calls go"},
	"findmefollow":   {"Follow-me", "SipDeck can't read FreePBX follow-me settings.", "Ring my cell too"},
	"miscdests":      {"Misc destinations", "SipDeck can't read FreePBX misc destinations.", "Where calls go"},
	"announcement":   {"Announcements", "SipDeck can't read FreePBX announcements.", "Recordings & hold music"},
	"recordings":     {"Recordings", "SipDeck can't read FreePBX system recordings.", "Recordings & hold music"},
	"queues":         {"Queues", "SipDeck has no call queues.", ""},
	"conferences":    {"Conference rooms", "SipDeck has no conference rooms.", ""},
	"disa":           {"DISA", "SipDeck has no DISA.", ""},
	"setcid":         {"Set caller ID rules", "SipDeck can't read these.", ""},
	"callback":       {"Callback", "SipDeck has no callback.", ""},
	"parking":        {"Call parking", "SipDeck can't read FreePBX parking settings.", ""},
	"directory":      {"Directories", "SipDeck has no dial-by-name directory.", ""},
	"vmblast":        {"Voicemail blast groups", "SipDeck has no voicemail blast groups.", ""},
	"customcontexts": {"Custom contexts", "SipDeck can't read these.", ""},
}

// TickedIDs lists the items a plan will bring over.
func TickedIDs(p *Plan) []string {
	out := []string{}
	for _, g := range p.Groups {
		for _, it := range g.Items {
			if it.State == "add" && it.Ticked {
				out = append(out, it.ID)
			}
		}
	}
	return out
}
