package freepbx

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

func fixtureFound(t *testing.T) *Found {
	t.Helper()
	return mustRead(t, BuildFixture(FixtureOpts{}))
}

func findItem(p *Plan, id string) (Item, bool) {
	var all []Item
	for _, g := range p.Groups {
		all = append(all, g.Items...)
	}
	all = append(all, p.Already...)
	all = append(all, p.NeedsYou...)
	all = append(all, p.CantComeOver...)
	for _, it := range all {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

func must(t *testing.T, p *Plan, id, state string) Item {
	t.Helper()
	it, ok := findItem(p, id)
	if !ok {
		t.Fatalf("%s is nowhere in the plan", id)
	}
	if it.State != state {
		t.Fatalf("%s is %q (%s), want %q", id, it.State, it.Why, state)
	}
	return it
}

func freshStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func apply(t *testing.T, s *store.Store, f *Found, ch Choices) (int, error) {
	t.Helper()
	n := 0
	err := s.Update(true, func(st *store.State) error {
		var err error
		n, err = Apply(st, f, ch)
		return err
	})
	return n, err
}

func extByNum(st *store.State, n string) *store.Extension {
	for i := range st.Extensions {
		if st.Extensions[i].Number == n {
			return &st.Extensions[i]
		}
	}
	return nil
}

func TestNothingLostQuietly(t *testing.T) {
	f := fixtureFound(t)
	p := BuildPlan(f, store.Defaults(), Choices{})
	count := map[string]int{}
	var all []Item
	for _, g := range p.Groups {
		all = append(all, g.Items...)
	}
	all = append(all, p.Already...)
	all = append(all, p.NeedsYou...)
	all = append(all, p.CantComeOver...)
	for _, it := range all {
		count[it.ID]++
		if it.State == "needs" || it.State == "cant" {
			if it.Why == "" {
				t.Errorf("%s is under %s without a reason", it.ID, it.State)
			}
		}
	}
	// Everything the backup has in the parts SipDeck reads: exactly one place each.
	for _, id := range []string{"user:201", "user:202", "user:203", "user:204", "user:205", "user:206", "box:300",
		"rg:700", "rg:701", "page:600", "did:0", "did:1", "did:2", "did:3", "did:4", "did:5",
		"route:0", "route:1", "route:2", "route:3", "route:4", "trunk:1", "trunk:2", "dropped-trunk:3", "dropped-trunk:4", "module:Ivr", "module:Timeconditions",
		"contact:0", "feature:myvoicemail", "feature:dnd_toggle", "feature:blindxfer", "feature:pickupexten"} {
		if count[id] != 1 {
			t.Errorf("%s appears %d times", id, count[id])
		}
	}
	// The odd rows: a second 201, a row with no number, a ring group with no number, a contact with no number.
	dropped := 0
	for _, it := range p.CantComeOver {
		if strings.HasPrefix(it.ID, "dropped:") {
			dropped++
		}
	}
	if dropped < 4 {
		t.Errorf("odd rows listed as can't come over: %d", dropped)
	}
	// Parts it doesn't read are named.
	if len(p.Unread) != 0 {
		t.Errorf("call menus and time conditions are listed under can't come over, not as unread: %+v", p.Unread)
	}
	if it := must(t, p, "module:Ivr", "cant"); !strings.Contains(it.Why, "Add it under Where calls go") {
		t.Errorf("call menus point at the page: %q", it.Why)
	}
	if p.Version != "16.0.40.7" || p.Tested {
		t.Errorf("version %q tested %v", p.Version, p.Tested)
	}
	// What each odd one did.
	must(t, p, "user:205", "add")
	if it, _ := findItem(p, "user:205"); it.Name != "Dad's Phone Main" {
		t.Errorf("name %q", it.Name)
	}
	must(t, p, "user:206", "add")
	must(t, p, "rg:700", "add")
	if _, ok := findItem(p, "rgout:700"); !ok {
		t.Error("the outside number of group 700 should be listed")
	}
	must(t, p, "did:0", "add")
	must(t, p, "did:1", "add")
	must(t, p, "did:2", "needs") // the same number again
	must(t, p, "did:3", "needs") // a call menu
	must(t, p, "did:4", "needs") // one caller only
	must(t, p, "did:5", "add")
	must(t, p, "trunk:1", "add")
	if it := must(t, p, "trunk:2", "needs"); !it.NeedsSecret {
		t.Error("the line without a password should ask for it")
	}
	must(t, p, "dropped-trunk:4", "cant")
	must(t, p, "feature:myvoicemail", "same")
	must(t, p, "feature:dnd_toggle", "add")
	must(t, p, "feature:blindxfer", "cant")
	if p.Ticked == 0 {
		t.Error("nothing ticked")
	}
}

func TestClashSkipMovesDependentsToNeedsYou(t *testing.T) {
	s := freshStore(t)
	s.Update(true, func(st *store.State) error {
		e := extFor("201", "Someone Else")
		st.Extensions = append(st.Extensions, e)
		return nil
	})
	f := fixtureFound(t)
	p := BuildPlan(f, s.Snapshot(), Choices{})
	c := must(t, p, "user:201", "clash")
	if c.Suggest == "" || c.NoRenumber {
		t.Fatalf("a clash offers a free number: %+v", c)
	}
	must(t, p, "rg:700", "needs")
	must(t, p, "page:600", "needs")
	must(t, p, "did:5", "needs") // voicemail of 201
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatal(err)
	}
	st := s.Snapshot()
	old := extByNum(st, "201")
	if old.Name != "Someone Else" {
		t.Fatalf("an existing extension was changed: %+v", old)
	}
	for _, g := range st.RingGroups {
		for _, m := range g.Members {
			if m == old.ID {
				t.Fatalf("group %s points at the extension SipDeck already had", g.Name)
			}
		}
	}
	for _, g := range st.PageGroups {
		for _, m := range g.Members {
			if m == old.ID {
				t.Fatalf("page group %s points at the extension SipDeck already had", g.Name)
			}
		}
	}
	for _, r := range st.InboundRoutes {
		if r.Dest.Target == old.ID {
			t.Fatalf("incoming rule %s points at the extension SipDeck already had", r.Name)
		}
	}
}

func extFor(num, name string) store.Extension {
	return store.Extension{ID: store.NewID(), Number: num, Name: name, Secret: store.RandomString(24), Codecs: []string{"ulaw"}, MaxContacts: 1}
}

func TestClashRenumberFollows(t *testing.T) {
	s := freshStore(t)
	s.Update(true, func(st *store.State) error {
		st.Extensions = append(st.Extensions, extFor("201", "Someone Else"))
		return nil
	})
	f := fixtureFound(t)
	ch := Choices{Renumber: map[string]string{"user:201": "250"}}
	p := BuildPlan(f, s.Snapshot(), ch)
	if it := must(t, p, "user:201", "add"); it.Use != "250" || !it.Ticked {
		t.Fatalf("%+v", it)
	}
	must(t, p, "rg:700", "add")
	if _, err := apply(t, s, f, ch); err != nil {
		t.Fatal(err)
	}
	st := s.Snapshot()
	moved := extByNum(st, "250")
	if moved == nil || moved.Name != "Office" {
		t.Fatalf("renumbered extension: %+v", moved)
	}
	var g *store.RingGroup
	for i := range st.RingGroups {
		if st.RingGroups[i].Number == "700" {
			g = &st.RingGroups[i]
		}
	}
	found := false
	for _, m := range g.Members {
		if m == moved.ID {
			found = true
		}
		if m == extByNum(st, "201").ID {
			t.Fatal("the group follows the old 201")
		}
	}
	if !found || g.Failover == nil || g.Failover.Target != moved.ID {
		t.Fatalf("ring group should follow the new number: %+v", g)
	}
	for _, r := range st.InboundRoutes {
		if r.DID == "any" && r.Dest.Target != moved.ID {
			t.Fatalf("the catch-all rule should follow: %+v", r)
		}
	}
	// A number that's taken can't be picked.
	p = BuildPlan(f, s.Snapshot(), Choices{Renumber: map[string]string{"user:203": "250"}})
	if it, _ := findItem(p, "user:203"); it.State == "add" {
		t.Fatalf("a taken number was accepted: %+v", it)
	}
}

func TestUntickedTargetNotLinked(t *testing.T) {
	s := freshStore(t)
	f := fixtureFound(t)
	ch := Choices{Untick: []string{"user:201"}}
	p := BuildPlan(f, s.Snapshot(), ch)
	if it := must(t, p, "user:201", "add"); it.Ticked {
		t.Fatal("unticked item shows ticked")
	}
	must(t, p, "rg:700", "needs")
	must(t, p, "did:5", "needs")
	if _, err := apply(t, s, f, ch); err != nil {
		t.Fatal(err)
	}
	st := s.Snapshot()
	if extByNum(st, "201") != nil {
		t.Fatal("an unticked extension came over")
	}
	for _, g := range st.RingGroups {
		if g.Number == "700" {
			t.Fatal("a group that needs the unticked extension came over")
		}
	}
	// Unticking a phone line leaves the rules that use it behind.
	p = BuildPlan(f, freshStoreState(t), Choices{Untick: []string{"trunk:1"}})
	must(t, p, "route:1", "needs")
}

// The whole thing is saved together or not at all.
func TestApplyAllOrNothing(t *testing.T) {
	s := freshStore(t)
	before := len(s.Snapshot().Extensions)
	f := fixtureFound(t)
	err := s.Update(true, func(st *store.State) error {
		if _, err := Apply(st, f, Choices{}); err != nil {
			return err
		}
		st.Extensions[len(st.Extensions)-1].Number = "x" // the store refuses this at the end
		return nil
	})
	if err == nil || !store.IsValidation(err) || !strings.Contains(err.Error(), "extension") {
		t.Fatalf("err %v", err)
	}
	st := s.Snapshot()
	if len(st.Extensions) != before || len(st.RingGroups) != 0 || len(st.Trunks) != 0 || len(st.Contacts) != 0 || len(st.InboundRoutes) != 0 {
		t.Fatalf("part of it was saved: %d extensions, %d groups", len(st.Extensions), len(st.RingGroups))
	}
	if n, err := apply(t, s, f, Choices{}); err != nil || n < 10 {
		t.Fatalf("a clean apply: %d %v", n, err)
	}
}

func TestReimportOffersOnlyNew(t *testing.T) {
	s := freshStore(t)
	f := fixtureFound(t)
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatal(err)
	}
	p := BuildPlan(f, s.Snapshot(), Choices{})
	if p.Ticked != 0 {
		for _, g := range p.Groups {
			for _, it := range g.Items {
				t.Logf("still offered: %s %s %s", it.ID, it.State, it.Why)
			}
		}
		t.Fatalf("a second import offered %d things", p.Ticked)
	}
	if len(p.Already) < 15 {
		t.Fatalf("already here: %d", len(p.Already))
	}
	must(t, p, "user:201", "same")
	must(t, p, "rg:700", "same")
	must(t, p, "trunk:1", "same")
	must(t, p, "route:1", "same")
	must(t, p, "did:0", "same")
	must(t, p, "contact:0", "same")
	if _, err := apply(t, s, f, Choices{}); err == nil {
		t.Fatal("applying nothing should say so")
	}
	// A newer backup with one more person and one changed name offers just those.
	g := *f
	g.Users = append(append([]User{}, f.Users...), User{Number: "207", Name: "Garage"})
	for i := range g.Users {
		if g.Users[i].Number == "202" {
			g.Users[i].Name = "Main Bedroom"
		}
	}
	p = BuildPlan(&g, s.Snapshot(), Choices{})
	must(t, p, "user:207", "add")
	must(t, p, "user:202", "clash") // same number, different name: shown, not guessed
	if p.Ticked != 1 {
		t.Fatalf("ticked %d", p.Ticked)
	}
}

func TestEmergencyRouteNeverImported(t *testing.T) {
	f := fixtureFound(t)
	line := f.Trunks[0].ID
	add := func(name string, pats ...Pattern) {
		f.Routes = append(f.Routes, Route{Name: name, Patterns: pats, Trunks: []string{line}})
	}
	add("Nine first", Pattern{Prefix: "9", Pass: "911"})
	add("Everything", Pattern{Pass: "X."})
	add("Called 911 Calls", Pattern{Pass: "NXXNXXXXXX"})
	add("Test line", Pattern{Pass: "933"})
	add("Fine", Pattern{Pass: "1888NXXXXXX"})
	p := BuildPlan(f, store.Defaults(), Choices{})
	must(t, p, "route:0", "cant")
	for i := 5; i <= 8; i++ {
		must(t, p, fmt.Sprintf("route:%d", i), "cant")
	}
	must(t, p, "route:9", "add")
	if it, _ := findItem(p, "route:0"); !strings.Contains(it.Why, "911") {
		t.Fatalf("the reason names 911: %q", it.Why)
	}
	s := freshStore(t)
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Snapshot().OutboundRoutes {
		for _, pat := range r.Patterns {
			if store.PatternMatch(pat, "911") || store.PatternMatch(pat, "933") {
				t.Fatalf("a rule that matches 911 or 933 came over: %s %s", r.Name, pat)
			}
		}
	}
}

func TestImportedRoutesAfterExisting(t *testing.T) {
	s := freshStore(t)
	s.Update(true, func(st *store.State) error {
		tr := store.Trunk{ID: store.NewID(), Name: "Mine", Kind: "generic", Host: "sip.example.invalid", Port: 5060, Transport: "udp", Codecs: []string{"ulaw"}, Enabled: true}
		st.Trunks = append(st.Trunks, tr)
		st.OutboundRoutes = append(st.OutboundRoutes,
			store.OutboundRoute{ID: store.NewID(), Name: "Emergency 911", Patterns: []string{"911", "933"}, Trunks: []string{tr.ID}},
			store.OutboundRoute{ID: store.NewID(), Name: "US & Canada", Patterns: []string{"NXXNXXXXXX"}, Trunks: []string{tr.ID}})
		return nil
	})
	before := s.Snapshot().OutboundRoutes
	if _, err := apply(t, s, fixtureFound(t), Choices{}); err != nil {
		t.Fatal(err)
	}
	after := s.Snapshot().OutboundRoutes
	if len(after) <= len(before) {
		t.Fatal("no rules came over")
	}
	for i := range before {
		if after[i].ID != before[i].ID {
			t.Fatalf("existing rules moved: position %d", i)
		}
	}
	// The imported local rule can't take a call an existing rule already takes.
	res := s.Snapshot().WhatHappens("2025551234", "")
	if res.Name != "US & Canada" {
		t.Fatalf("a call took %q", res.Name)
	}
}

func TestImportedTrunksSwitchedOff(t *testing.T) {
	s := freshStore(t)
	if _, err := apply(t, s, fixtureFound(t), Choices{}); err != nil {
		t.Fatal(err)
	}
	st := s.Snapshot()
	if len(st.Trunks) != 1 {
		t.Fatalf("trunks: %+v", st.Trunks)
	}
	tr := st.Trunks[0]
	if tr.Enabled {
		t.Fatal("an imported line must come over switched off")
	}
	if tr.Kind != "telnyx" || !tr.E164 || strings.Join(tr.Match, ",") != strings.Join(store.TelnyxMatch, ",") || tr.Secret != FixtureTrunkSecret ||
		tr.Username != "fixtureuser1" || !tr.Register || tr.FromDomain != "sip.telnyx.com" || tr.CallerIDNum != "5550100" || tr.Transport != "udp" || tr.Port != 5060 {
		t.Fatalf("telnyx line: %+v", tr)
	}
	p := BuildPlan(fixtureFound(t), freshStoreState(t), Choices{})
	if it, _ := findItem(p, "trunk:1"); !strings.Contains(it.Detail, "switched off") {
		t.Fatalf("the list should say it comes over switched off: %q", it.Detail)
	}
	if strings.Contains(fmt.Sprintf("%+v", p), FixtureTrunkSecret) {
		t.Fatal("the plan shows the password")
	}
	// A password typed in brings a line that lacked one; a short one doesn't.
	f := fixtureFound(t)
	p = BuildPlan(f, store.Defaults(), Choices{TrunkSecrets: map[string]string{"trunk:2": "short"}})
	must(t, p, "trunk:2", "needs")
	p = BuildPlan(f, store.Defaults(), Choices{TrunkSecrets: map[string]string{"trunk:2": "TypedInPassword99"}})
	must(t, p, "trunk:2", "add")
	s = freshStore(t)
	if _, err := apply(t, s, f, Choices{TrunkSecrets: map[string]string{"trunk:2": "TypedInPassword99"}}); err != nil {
		t.Fatal(err)
	}
	for _, tr := range s.Snapshot().Trunks {
		if tr.Enabled {
			t.Fatal("switched on")
		}
		if tr.Name == "Backup Line" && (tr.Kind != "generic" || tr.Secret != "TypedInPassword99" || len(tr.Match) != 0) {
			t.Fatalf("generic line: %+v", tr)
		}
	}
}

func freshStoreState(t *testing.T) *store.State { return freshStore(t).Snapshot() }

func TestTelnyxHost(t *testing.T) {
	for h, want := range map[string]bool{"sip.telnyx.com": true, "telnyx.com": true, "SIP.TELNYX.COM.": true, "faketelnyx.com": false,
		"telnyx.com.example.invalid": false, "sip.example.invalid": false, "": false} {
		if isTelnyx(h) != want {
			t.Errorf("%q: got %v", h, !want)
		}
	}
}

func TestCallerFilteredPatternNotTicked(t *testing.T) {
	f := fixtureFound(t)
	p := BuildPlan(f, store.Defaults(), Choices{})
	must(t, p, "route:2", "needs") // every pattern had a caller filter
	must(t, p, "route:3", "add")   // one pattern had one, one didn't
	must(t, p, "route:3:pat:1", "needs")
	s := freshStore(t)
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Snapshot().OutboundRoutes {
		for _, pat := range r.Patterns {
			if pat == "1900NXXXXXX" || pat == "NXXXXXX" {
				t.Fatalf("a caller-limited pattern came over: %s", pat)
			}
		}
	}
}

func TestPlusNumbersClash(t *testing.T) {
	for _, a := range []string{"+12025551234", "12025551234", "2025551234", "(202) 555-1234", "1-202-555-1234"} {
		if got := normDID(a); got != "+12025551234" {
			t.Errorf("%q -> %q", a, got)
		}
	}
	if normDID("") != "any" || normDID("+442071234567") != "+442071234567" {
		t.Error("other forms")
	}
	s := freshStore(t)
	s.Update(true, func(st *store.State) error {
		st.Extensions = append(st.Extensions, extFor("100", "Hall"))
		st.InboundRoutes = append(st.InboundRoutes, store.InboundRoute{ID: store.NewID(), Name: "Mine", DID: "+12025550101", Dest: store.Dest{Type: "extension", Target: st.Extensions[0].ID}})
		return nil
	})
	f := fixtureFound(t)
	p := BuildPlan(f, s.Snapshot(), Choices{})
	it := must(t, p, "did:1", "needs") // 5550101 and +15550101 are one number
	if !strings.Contains(it.Why, "already") {
		t.Fatalf("%q", it.Why)
	}
	// The same number going to the same place is simply already here.
	f.DIDs[1].Dest = "ext-local,100,1"
	f.Users = append(f.Users, User{Number: "100", Name: "Hall"})
	p = BuildPlan(f, s.Snapshot(), Choices{})
	must(t, p, "did:1", "same")
}

// Things the store would refuse are shown as needing the person, not as ready.
func TestStoreRefusalShownAsNeedsYou(t *testing.T) {
	s := freshStore(t)
	f := fixtureFound(t)
	var pats []Pattern
	for i := 0; i < 33; i++ {
		pats = append(pats, Pattern{Pass: fmt.Sprintf("1555%06d", i)})
	}
	f.Routes = append(f.Routes, Route{Name: "Too many patterns", Patterns: pats, Trunks: []string{"1"}})
	var many []string
	for i := 0; i < 9; i++ {
		many = append(many, "1")
	}
	f.Routes = append(f.Routes, Route{Name: "Too many lines", Patterns: []Pattern{{Pass: "1777NXXXXXX"}}, Trunks: many})
	f.DIDs = append(f.DIDs, DID{Number: "+12025550100", Name: "again", Dest: "ext-local,201,1"})
	f.Trunks = append(f.Trunks, Trunk{ID: "9", Name: "No server", Host: "not a host!", Register: "send"})
	var members []string
	for i := 0; i < 70; i++ {
		members = append(members, "201")
	}
	f.RingGroups = append(f.RingGroups, RingGroup{Number: "710", Name: "Big", Members: members})
	f.Users = append(f.Users, User{Number: "7", Name: "Short"}, User{Number: "911", Name: "Emergency"}, User{Number: "30", Name: "Badpin", Voicemail: true, PIN: "12", Email: "not an address"})
	p := BuildPlan(f, s.Snapshot(), Choices{})
	must(t, p, "route:5", "needs")
	must(t, p, "route:6", "needs") // 9 lines (it lists the same line 9 times)
	must(t, p, "did:6", "needs")
	must(t, p, "trunk:9", "needs")
	if it, _ := findItem(p, "rg:710"); it.State != "add" {
		// 201 appears 70 times but counts once, so this one is fine.
		t.Fatalf("rg:710 %+v", it)
	}
	if it, _ := findItem(p, "user:7"); it.State != "clash" {
		t.Fatalf("a one-digit extension: %+v", it)
	}
	if it, _ := findItem(p, "user:911"); it.State != "clash" || !strings.Contains(it.Why, "911") {
		t.Fatalf("911: %+v", it)
	}
	if it := must(t, p, "user:30", "add"); !strings.Contains(it.Detail, "new voicemail PIN") || !strings.Contains(it.Detail, "e-mail") {
		t.Fatalf("a bad PIN and e-mail are fixed and said so: %q", it.Detail)
	}
	// Everything shown as ready is accepted by the store.
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatalf("something shown as ready was refused: %v", err)
	}
}

func TestStripFromPatternLength(t *testing.T) {
	for in, want := range map[string]int{"9": 1, "[2-9]": 1, "NXX": 3, "1": 1, "011": 3, "[2-9]9": 2, "": 0, "9-": 1, "[2-9][0-9]X": 3} {
		if got := dialLen(in); got != want {
			t.Errorf("dialLen(%q) = %d, want %d", in, got, want)
		}
	}
	f := &Found{Trunks: []Trunk{{ID: "1", Name: "Line", Host: "sip.example.invalid"}}, Routes: []Route{
		{Name: "Bracket", Patterns: []Pattern{{Prefix: "[2-9]", Pass: "NXXNXXXXXX"}}, Trunks: []string{"1"}},
		{Name: "Plain", Patterns: []Pattern{{Prefix: "9", Pass: "1NXXNXXXXXX", Prepend: "+"}, {Prefix: "9", Pass: "NXXNXXXXXX", Prepend: "+1"}}, Trunks: []string{"1"}},
	}}
	s := freshStore(t)
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatal(err)
	}
	rs := s.Snapshot().OutboundRoutes
	if len(rs) != 3 {
		t.Fatalf("a rule whose patterns add different digits comes over as separate rules: %+v", rs)
	}
	if rs[0].Strip != 1 || rs[0].Patterns[0] != "[2-9]NXXNXXXXXX" {
		t.Fatalf("bracket: %+v", rs[0])
	}
	if rs[1].Strip != 1 || rs[1].Prepend != "+" || rs[2].Strip != 1 || rs[2].Prepend != "+1" || rs[2].Name != "Plain 2" {
		t.Fatalf("plain: %+v %+v", rs[1], rs[2])
	}
	if got := rs[2].Rewrite("95551234567"); got != "+15551234567" {
		t.Fatalf("rewrite %q", got)
	}
}

func TestCapsAndSpeed(t *testing.T) {
	f := &Found{}
	for i := 0; i < CapExtensions+1; i++ {
		f.Users = append(f.Users, User{Number: fmt.Sprint(10000 + i), Name: fmt.Sprintf("Person %d", i), Voicemail: i%2 == 0, PIN: "4821"})
	}
	for i := 0; i < CapMailboxes+1; i++ {
		f.SharedBoxes = append(f.SharedBoxes, Box{Number: fmt.Sprint(20000 + i), Name: fmt.Sprintf("Box %d", i), PIN: "5566"})
	}
	for i := 0; i < CapRingGroups+1; i++ {
		f.RingGroups = append(f.RingGroups, RingGroup{Number: fmt.Sprint(30000 + i), Name: fmt.Sprintf("Group %d", i), Members: []string{"10000", "10001"}, RingSeconds: 20, Failover: "ext-local,vmu10000,1"})
	}
	for i := 0; i < CapPageGroups+1; i++ {
		f.PageGroups = append(f.PageGroups, PageGroup{Number: fmt.Sprint(40000 + i), Name: fmt.Sprintf("Page %d", i), Members: []string{"10000", "10001"}})
	}
	for i := 0; i < CapTrunks+1; i++ {
		f.Trunks = append(f.Trunks, Trunk{ID: fmt.Sprint(i + 1), Name: fmt.Sprintf("Line %d", i), Host: fmt.Sprintf("h%d.example.invalid", i)})
	}
	for i := 0; i < CapDIDs+1; i++ {
		f.DIDs = append(f.DIDs, DID{Number: fmt.Sprintf("+1202%07d", i), Name: fmt.Sprintf("Number %d", i), Dest: "ext-group,30000,1"})
	}
	for i := 0; i < CapRoutes+1; i++ {
		f.Routes = append(f.Routes, Route{Name: fmt.Sprintf("Rule %d", i), Patterns: []Pattern{{Pass: fmt.Sprintf("1800%06d", i)}}, Trunks: []string{"1"}})
	}
	for i := 0; i < CapContacts+1; i++ {
		f.Contacts = append(f.Contacts, Contact{Name: fmt.Sprintf("Contact %d", i), Numbers: []Number{{Number: fmt.Sprintf("1555%07d", i), Type: "cell"}}})
	}
	for i := 0; i < CapFeatures+1; i++ {
		f.Features = append(f.Features, Feature{Name: fmt.Sprintf("odd_%d", i), Code: "*5", Enabled: true})
	}
	s := freshStore(t)
	start := time.Now()
	p := BuildPlan(f, s.Snapshot(), Choices{})
	extras := 0
	for _, it := range p.CantComeOver {
		if strings.Contains(it.Why, "Too many in one backup") {
			extras++
		}
	}
	if extras != 9 {
		t.Fatalf("each list over its cap lists its extra: %d", extras)
	}
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("plan and apply took %v", d)
	}
	st := s.Snapshot()
	if len(st.Extensions) != CapExtensions || len(st.Mailboxes) != CapMailboxes || len(st.RingGroups) != CapRingGroups ||
		len(st.PageGroups) != CapPageGroups || len(st.Trunks) != CapTrunks || len(st.InboundRoutes) != CapDIDs || len(st.Contacts) != CapContacts {
		t.Fatalf("counts: %d %d %d %d %d %d %d", len(st.Extensions), len(st.Mailboxes), len(st.RingGroups), len(st.PageGroups), len(st.Trunks), len(st.InboundRoutes), len(st.Contacts))
	}
}

func TestIncomingNumberStoredAsFreePBXHadIt(t *testing.T) {
	f := fixtureFound(t)
	s := freshStore(t)
	if _, err := apply(t, s, f, Choices{}); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, r := range s.Snapshot().InboundRoutes {
		got[r.DID] = true
	}
	// FreePBX had 2025550101 (ten digits) and +12025550100: stored as typed, not rewritten.
	if !got["2025550101"] || !got["+12025550100"] || got["+12025550101"] {
		t.Fatalf("stored numbers: %v", got)
	}
	// A rule saved the other way is still the same number.
	p := BuildPlan(f, s.Snapshot(), Choices{})
	must(t, p, "did:1", "same")
}

func TestPrependCannotBuild911(t *testing.T) {
	for _, c := range []struct{ prefix, pass, prepend, want string }{
		{"", "11", "9", "prepend"}, {"", "33", "9", "prepend"}, {"", "1", "91", "prepend"}, {"", "911", "", "direct"},
		{"9", "911", "", "direct"}, {"9", ".", "", "catchall"}, {"", "X.", "", "catchall"}, {"", "NXX", "", "catchall"},
		{"", "NXXNXXXXXX", "", ""}, {"", "11", "1", ""}, {"", "NXXNXXXXXX", "+1", ""},
	} {
		if got := emergencyKind(c.prefix, c.pass, c.prepend); got != c.want {
			t.Errorf("%q %q %q: got %q want %q", c.prefix, c.pass, c.prepend, got, c.want)
		}
	}
	f := &Found{Trunks: []Trunk{{ID: "1", Name: "Line", Host: "sip.example.invalid"}}, Routes: []Route{
		{Name: "Short", Patterns: []Pattern{{Pass: "11", Prepend: "9"}}, Trunks: []string{"1"}},
		{Name: "Outside", Patterns: []Pattern{{Prefix: "9", Pass: "."}}, Trunks: []string{"1"}},
		{Name: "Fine", Patterns: []Pattern{{Pass: "NXXNXXXXXX"}}, Trunks: []string{"1"}},
	}}
	p := BuildPlan(f, store.Defaults(), Choices{})
	if it := must(t, p, "route:0", "cant"); !strings.Contains(it.Why, "digits it adds") {
		t.Errorf("prepend reason: %q", it.Why)
	}
	if it := must(t, p, "route:1", "cant"); !strings.Contains(it.Why, "catch-all") || strings.Contains(it.Why, "makes its own 911 rule when") {
		t.Errorf("catch-all reason names what it is: %q", it.Why)
	}
	must(t, p, "route:2", "add")
}

// Huge lists are read in bounded memory and listed in bounded space.
func TestHugeListsAreCapped(t *testing.T) {
	f := &Found{}
	b := &builder{f: f}
	for i := 0; i < 50000; i++ {
		b.addUser(User{Number: "1", Name: "x"}) // 50000 duplicates
	}
	if len(f.Dropped) != maxDropped || f.MoreDropped["user"] != 50000-1-maxDropped {
		t.Fatalf("dropped %d, more %v", len(f.Dropped), f.MoreDropped)
	}
	p := BuildPlan(f, store.Defaults(), Choices{})
	if len(p.CantComeOver) > maxDropped+2 {
		t.Fatalf("listed %d", len(p.CantComeOver))
	}
	if it, ok := findItem(p, "dropped-more:user"); !ok || !strings.Contains(it.Name, "more people") {
		t.Fatalf("summary row: %+v", it)
	}
	// Millions of list elements: only a bounded number are decoded.
	big := []byte("[" + strings.Repeat("{},", 2000000) + "{}]")
	rows, bad, err := rowsOf[struct{ Name string }](big)
	if err != nil || len(rows) != maxRows || bad != 2000001-maxRows {
		t.Fatalf("rows %d bad %d err %v", len(rows), bad, err)
	}
}

// Two spellings of one number, whether or not it looks like a US number, never both come over.
func TestDuplicateNumberSpellingsNeverBothAdded(t *testing.T) {
	for _, pair := range [][2]string{{"+442071234567", "442071234567"}, {"+15551234567", "15551234567"}, {"+12025550100", "2025550100"}} {
		f := &Found{Users: []User{{Number: "201", Name: "Office"}}, DIDs: []DID{
			{Number: pair[0], Name: "A", Dest: "ext-local,201,1"}, {Number: pair[1], Name: "B", Dest: "ext-local,201,1"}}}
		p := BuildPlan(f, store.Defaults(), Choices{})
		must(t, p, "did:0", "add")
		must(t, p, "did:1", "needs")
		s := freshStore(t)
		if _, err := apply(t, s, f, Choices{}); err != nil || len(s.Snapshot().InboundRoutes) != 1 {
			t.Fatalf("%v: %v", pair, err)
		}
		// and against a rule SipDeck already has
		p = BuildPlan(f, s.Snapshot(), Choices{})
		if it, _ := findItem(p, "did:1"); it.State == "add" {
			t.Fatalf("%v: planned as add against an existing rule", pair)
		}
	}
}
