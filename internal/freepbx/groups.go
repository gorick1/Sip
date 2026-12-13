package freepbx

import (
	"strconv"
	"strings"

	"github.com/gorick1/Sip/internal/store"
)

func (p *planner) people() {
	byNum := map[string]*store.Extension{}
	for i := range p.st.Extensions {
		byNum[p.st.Extensions[i].Number] = &p.st.Extensions[i]
	}
	for _, u := range p.f.Users {
		it := Item{ID: "user:" + u.Number, Kind: "user", Number: u.Number}
		name, nameNote := nameFor(u.Name, "Extension "+u.Number)
		it.Name = name
		pin, pinNote, email, emailNote := "", "", u.Email, ""
		if u.Voicemail && store.ValidPIN(u.PIN) {
			pin = u.PIN
		} else if u.Voicemail {
			pin, pinNote = store.RandomDigits(6), "Gets a new voicemail PIN."
		}
		if email != "" && !store.ValidEmail(email) {
			email, emailNote = "", "Its e-mail address wasn't usable, so it was left out."
		}
		vmText := "Voicemail off"
		if u.Voicemail {
			vmText = "Voicemail on"
		}
		it.Detail = joinNotes(vmText+".", nameNote, pinNote, emailNote)
		same := func() bool {
			ex := byNum[u.Number]
			return ex != nil && ex.Name == name && ex.Voicemail == u.Voicemail && ex.Email == email &&
				(!u.Voicemail || !store.ValidPIN(u.PIN) || ex.VMPin == u.PIN)
		}
		use, ok := p.claimNum(&it, u.Number, "the extension "+name+" (from the backup)", same)
		id, vm := "", u.Voicemail
		switch {
		case ok && it.State == "add":
			e := store.Extension{ID: store.NewID(), Number: use, Name: name, Secret: store.RandomString(24),
				Codecs: []string{"g722", "ulaw"}, MaxContacts: 3, Outbound: true, PickupGroup: 1,
				Voicemail: u.Voicemail, VMPin: pin, Email: email}
			p.b.ext = append(p.b.ext, e)
			p.b.count++
			id = e.ID
		case ok && it.State == "same":
			id, vm = byNum[u.Number].ID, byNum[u.Number].Voicemail
		}
		p.setTarget("ext:"+u.Number, &it, ok, id, labelOf(name, u.Number))
		t := p.res["ext:"+u.Number]
		t.vm = vm
		p.res["ext:"+u.Number] = t
		p.push(it)
	}
}

func (p *planner) boxes() {
	byNum := map[string]*store.Mailbox{}
	for i := range p.st.Mailboxes {
		byNum[p.st.Mailboxes[i].Number] = &p.st.Mailboxes[i]
	}
	for _, b := range p.f.SharedBoxes {
		it := Item{ID: "box:" + b.Number, Kind: "box", Number: b.Number}
		name, nameNote := nameFor(b.Name, "Mailbox "+b.Number)
		it.Name = name
		pin, pinNote, email, emailNote := b.PIN, "", b.Email, ""
		if !store.ValidPIN(pin) {
			pin, pinNote = store.RandomDigits(6), "Gets a new PIN."
		}
		if email != "" && !store.ValidEmail(email) {
			email, emailNote = "", "Its e-mail address wasn't usable, so it was left out."
		}
		it.Detail = joinNotes("Shared mailbox.", nameNote, pinNote, emailNote)
		same := func() bool {
			ex := byNum[b.Number]
			return ex != nil && ex.Name == name && ex.Email == email && (pinNote != "" || ex.PIN == b.PIN)
		}
		use, ok := p.claimNum(&it, b.Number, "the shared mailbox "+name+" (from the backup)", same)
		id := ""
		switch {
		case ok && it.State == "add":
			m := store.Mailbox{ID: store.NewID(), Number: use, Name: name, PIN: pin, Email: email}
			p.b.boxes = append(p.b.boxes, m)
			p.b.count++
			id = m.ID
		case ok && it.State == "same":
			id = byNum[b.Number].ID
		}
		p.setTarget("box:"+b.Number, &it, ok, id, labelOf(name, b.Number))
		p.push(it)
	}
}

type rgWork struct {
	idx     int // in p.items
	g       RingGroup
	obj     *store.RingGroup // set when it is going ahead (new)
	existID string           // set when it is already here
}

func (p *planner) ringGroups() {
	byNum := map[string]*store.RingGroup{}
	for i := range p.st.RingGroups {
		byNum[p.st.RingGroups[i].Number] = &p.st.RingGroups[i]
	}
	var work []*rgWork
	for _, g := range p.f.RingGroups {
		it := Item{ID: "rg:" + g.Number, Kind: "ringgroup", Number: g.Number}
		name, nameNote := nameFor(g.Name, "Ring group "+g.Number)
		it.Name = name
		var ids, bad, outside []string
		seen := map[string]bool{}
		for _, m := range g.Members {
			if n, ok := strings.CutSuffix(m, "#"); ok {
				outside = append(outside, n)
				continue
			}
			t, found := p.res["ext:"+m]
			switch {
			case !found:
				bad = append(bad, "extension "+clip(m, 20)+" isn't in the backup")
			case !t.ok:
				bad = append(bad, t.label+" "+t.why)
			case !seen[t.id]:
				seen[t.id] = true
				ids = append(ids, t.id)
			}
		}
		secs := g.RingSeconds
		secNote := ""
		if secs < 5 || secs > 300 {
			secs, secNote = p.st.Settings.RingSeconds, "Rings for the usual time, since its ring time wasn't usable."
		}
		stratNote := ""
		if st := strings.ToLower(strings.TrimSpace(g.Strategy)); st != "" && st != "ringall" && st != "ringallv2" && st != "ringallv2-prim" && st != "ringall-prim" {
			stratNote = "Rings everyone at once (it rang in turn in FreePBX)."
		}
		it.Detail = joinNotes(strconv.Itoa(len(ids))+" phones, ring "+strconv.Itoa(secs)+" seconds.", nameNote, secNote, stratNote)
		w := &rgWork{idx: len(p.items), g: g}
		switch {
		case len(bad) > 0:
			it.State, it.Why = "needs", "Its members must come over first. "+strings.Join(bad, "; ")+"."
			p.setTarget("rg:"+g.Number, &it, false, "", labelOf(name, g.Number))
		case len(ids) == 0:
			it.State, it.Why = "needs", "It has no phones SipDeck can ring."
			p.setTarget("rg:"+g.Number, &it, false, "", labelOf(name, g.Number))
		case len(ids) > 64:
			it.State, it.Why = "needs", "SipDeck ring groups hold up to 64 phones."
			p.setTarget("rg:"+g.Number, &it, false, "", labelOf(name, g.Number))
		default:
			same := func() bool {
				ex := byNum[g.Number]
				return ex != nil && ex.Name == name && ex.RingSeconds == secs && sameStrings(ex.Members, ids)
			}
			use, ok := p.claimNum(&it, g.Number, "the ring group "+name+" (from the backup)", same)
			id := ""
			switch {
			case ok && it.State == "add":
				obj := &store.RingGroup{ID: store.NewID(), Number: use, Name: name, Members: ids, RingSeconds: secs}
				w.obj, id = obj, obj.ID
			case ok && it.State == "same":
				w.existID, id = byNum[g.Number].ID, byNum[g.Number].ID
			}
			p.setTarget("rg:"+g.Number, &it, ok, id, labelOf(name, g.Number))
		}
		p.push(it)
		work = append(work, w)
		if len(outside) > 0 {
			p.push(Item{ID: "rgout:" + g.Number, Kind: "ringgroup", Number: g.Number, Name: name, State: "needs",
				Detail: "Also rang: " + strings.Join(outside, ", "),
				Why:    "In FreePBX this group also rang outside numbers. SipDeck groups ring phones in the house. To ring a cell phone, use “Ring my cell too” on the person's page."})
		}
	}
	// Second pass: where callers go when nobody answers, now that every group has a place.
	for _, w := range work {
		it := &p.items[w.idx]
		if w.obj == nil { // not coming over, or already here (the failover isn't compared)
			continue
		}
		if strings.TrimSpace(w.g.Failover) != "" {
			d, why := p.resolveDest(w.g.Failover)
			switch {
			case why != "":
				it.Detail = joinNotes(it.Detail, "Its “if nobody answers” step didn't come over.")
				p.push(Item{ID: "rgfail:" + w.g.Number, Kind: "ringgroup", Number: w.g.Number, Name: it.Name, State: "needs",
					Why: "When nobody answered, FreePBX sent callers to " + why + " Choose where they go in Where calls go."})
			case w.obj != nil:
				w.obj.Failover = &d
			}
		}
		if w.obj != nil {
			p.b.rgs = append(p.b.rgs, *w.obj)
			p.b.count++
		}
	}
}

func (p *planner) pageGroups() {
	byNum := map[string]*store.PageGroup{}
	for i := range p.st.PageGroups {
		byNum[p.st.PageGroups[i].Number] = &p.st.PageGroups[i]
	}
	for _, g := range p.f.PageGroups {
		it := Item{ID: "page:" + g.Number, Kind: "page", Number: g.Number}
		name, nameNote := nameFor(g.Name, "Page group "+g.Number)
		it.Name = name
		var ids, bad []string
		seen := map[string]bool{}
		for _, m := range g.Members {
			t, found := p.res["ext:"+m]
			switch {
			case !found:
				bad = append(bad, "extension "+clip(m, 20)+" isn't in the backup")
			case !t.ok:
				bad = append(bad, t.label+" "+t.why)
			case !seen[t.id]:
				seen[t.id] = true
				ids = append(ids, t.id)
			}
		}
		it.Detail = joinNotes(strconv.Itoa(len(ids))+" phones.", nameNote)
		switch {
		case len(bad) > 0:
			it.State, it.Why = "needs", "Its members must come over first. "+strings.Join(bad, "; ")+"."
			p.setTarget("page:"+g.Number, &it, false, "", labelOf(name, g.Number))
		case len(ids) == 0 || len(ids) > 64:
			it.State, it.Why = "needs", "A SipDeck page group holds 1 to 64 phones."
			p.setTarget("page:"+g.Number, &it, false, "", labelOf(name, g.Number))
		default:
			same := func() bool {
				ex := byNum[g.Number]
				return ex != nil && ex.Name == name && sameStrings(ex.Members, ids)
			}
			use, ok := p.claimNum(&it, g.Number, "the page group "+name+" (from the backup)", same)
			id := ""
			switch {
			case ok && it.State == "add":
				pg := store.PageGroup{ID: store.NewID(), Number: use, Name: name, Members: ids, Beep: true}
				p.b.pgs = append(p.b.pgs, pg)
				p.b.count++
				id = pg.ID
			case ok && it.State == "same":
				id = byNum[g.Number].ID
			}
			p.setTarget("page:"+g.Number, &it, ok, id, labelOf(name, g.Number))
		}
		p.push(it)
	}
}

// resolveDest turns a FreePBX destination into a SipDeck one. When it can't,
// the second answer says where FreePBX sent callers, as a sentence ending in
// a full stop.
func (p *planner) resolveDest(raw string) (store.Dest, string) {
	d := ParseDest(raw)
	pointing := func(key string) (target, string) {
		t, found := p.res[key]
		switch {
		case !found:
			return t, ""
		case !t.ok:
			return t, t.label + " " + t.why
		}
		return t, ""
	}
	switch d.Kind {
	case "extension":
		t, why := pointing("ext:" + d.Target)
		if _, found := p.res["ext:"+d.Target]; !found {
			return store.Dest{}, "extension " + d.Target + ", which isn't in the backup."
		}
		if why != "" {
			return store.Dest{}, why
		}
		return store.Dest{Type: "extension", Target: t.id}, ""
	case "voicemail":
		if t, found := p.res["ext:"+d.Target]; found {
			if !t.ok {
				return store.Dest{}, t.label + " " + t.why
			}
			if !t.vm {
				return store.Dest{}, "the voicemail of " + t.label + ", which is switched off."
			}
			return store.Dest{Type: "voicemail", Target: t.id}, ""
		}
		if t, found := p.res["box:"+d.Target]; found {
			if !t.ok {
				return store.Dest{}, t.label + " " + t.why
			}
			return store.Dest{Type: "voicemail", Target: t.id}, ""
		}
		return store.Dest{}, "the voicemail of " + d.Target + ", which isn't in the backup."
	case "ringgroup":
		t, found := p.res["rg:"+d.Target]
		if !found {
			return store.Dest{}, "ring group " + d.Target + ", which isn't in the backup."
		}
		if !t.ok {
			return store.Dest{}, t.label + " " + t.why
		}
		return store.Dest{Type: "ringgroup", Target: t.id}, ""
	case "page":
		t, found := p.res["page:"+d.Target]
		if !found {
			return store.Dest{}, "page group " + d.Target + ", which isn't in the backup."
		}
		if !t.ok {
			return store.Dest{}, t.label + " " + t.why
		}
		return store.Dest{Type: "page", Target: t.id}, ""
	case "hangup":
		return store.Dest{Type: "hangup"}, ""
	}
	if strings.TrimSpace(raw) == "" {
		return store.Dest{}, "nowhere: no destination was set."
	}
	return store.Dest{}, otherPlace(d.Raw)
}

// otherPlace says in words where a destination SipDeck can't read leads.
func otherPlace(raw string) string {
	ctx := strings.ToLower(strings.SplitN(raw, ",", 2)[0])
	for _, m := range []struct{ prefix, what string }{
		{"ivr", "a call menu (IVR)"}, {"timeconditions", "a time condition"}, {"app-daynight", "a day/night switch"},
		{"ext-queues", "a queue"}, {"app-queue", "a queue"}, {"ext-miscdests", "a misc destination"}, {"app-miscdest", "a misc destination"},
		{"app-announcement", "an announcement"}, {"ext-findmefollow", "follow-me"}, {"findmefollow", "follow-me"},
		{"app-vmblast", "a voicemail blast group"}, {"vmblast", "a voicemail blast group"}, {"conferences", "a conference"},
		{"ext-meetme", "a conference"}, {"app-recordings", "a recording"}, {"app-directory", "a directory"}, {"directory", "a directory"},
		{"from-did-direct-ivr", "a call menu (IVR)"}, {"ext-trunk", "a phone line"}, {"app-blackhole", "a hang-up or busy signal"},
		{"app-pagegroups", "a page group"}, {"ext-paging", "a page group"},
	} {
		if strings.HasPrefix(ctx, m.prefix) {
			return m.what + ", which can't come over."
		}
	}
	return "a place SipDeck can't read (" + clip(ctx, 30) + ")."
}
