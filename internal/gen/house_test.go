package gen

import (
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

// dialplan renders the state and returns sipdeck_extensions.conf.
func dialplan(t *testing.T, st *store.State) string {
	t.Helper()
	files, err := Render(st, Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	for n, c := range files {
		if strings.HasSuffix(n, "sipdeck_extensions.conf") {
			return c
		}
	}
	t.Fatal("no sipdeck_extensions.conf rendered")
	return ""
}

// section returns one [name] block of a config file.
func section(conf, name string) string {
	i := strings.Index(conf, "["+name+"]\n")
	if i < 0 {
		return ""
	}
	rest := conf[i+len(name)+3:]
	if j := strings.Index(rest, "\n["); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func mustContain(t *testing.T, s string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q", w)
		}
	}
}

func TestBusyLightHints(t *testing.T) {
	local := section(dialplan(t, Sample()), "sipdeck-local")
	mustContain(t, local, "exten => 100,hint,PJSIP/100", "exten => 101,hint,PJSIP/101")
}

func TestPickupOnePhone(t *testing.T) {
	conf := dialplan(t, Sample())
	f := section(conf, "sipdeck-features")
	mustContain(t, f, "exten => *8,1,Pickup()", "exten => *8101,1,PickupChan(PJSIP/101)", "exten => **101,1,PickupChan(PJSIP/101)")
	if strings.Contains(section(conf, "sipdeck-local"), "PickupChan") {
		t.Error("pickup codes must stay out of sipdeck-local")
	}
}

func TestPickupNeverReplacesAnotherCode(t *testing.T) {
	st := Sample()
	st.FeatureCodes = append(st.FeatureCodes, store.FeatureCode{ID: store.NewID(), Code: "*8101", Name: "Ask the AI too", Action: "dest", Enabled: true,
		Dest: &store.Dest{Type: "trunk", Target: st.Trunks[1].ID, Number: "100"}})
	f := section(dialplan(t, st), "sipdeck-features")
	if strings.Contains(f, "exten => *8101,1,PickupChan") {
		t.Error("PickupChan rendered for *8101")
	}
	if strings.Count(f, "exten => *8101,") != 1 {
		t.Errorf("*8101 rendered %d times", strings.Count(f, "exten => *8101,"))
	}

	st = Sample()
	st.Extensions = append(st.Extensions, store.Extension{ID: store.NewID(), Number: "0100", Name: "Odd", Secret: "Qwertyui12345ab", Codecs: []string{"ulaw"}, MaxContacts: 1})
	f = section(dialplan(t, st), "sipdeck-features")
	if strings.Contains(f, "*80100,") {
		t.Error("*80100 must stay intercom, not pickup")
	}
	mustContain(t, f, "exten => _*80X.,1,Gosub(sipdeck-intercom")
	mustContain(t, f, "exten => **0100,1,PickupChan(PJSIP/0100)")
}

func TestPickupOff(t *testing.T) {
	st := Sample()
	for i := range st.FeatureCodes {
		if st.FeatureCodes[i].Action == "pickup" {
			st.FeatureCodes[i].Enabled = false
		}
	}
	if strings.Contains(dialplan(t, st), "PickupChan") {
		t.Error("PickupChan rendered with pickup off")
	}
}

// dialOptions returns the options (third argument) of a Dial( line with every
// nested (...) group and ${...} variable removed, so only bare option letters stay.
func dialOptions(line string) string {
	i := strings.Index(line, "Dial(")
	if i < 0 {
		return ""
	}
	s := line[i+len("Dial("):]
	depth, commas, start := 1, 0, -1
	for j := 0; j < len(s) && start < 0; j++ {
		switch s[j] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 1 {
				commas++
				if commas == 2 {
					start = j + 1
				}
			}
		}
		if depth == 0 {
			return ""
		}
	}
	if start < 0 {
		return ""
	}
	var out strings.Builder
	depth = 0
	for j := start; j < len(s); j++ {
		c := s[j]
		switch {
		case c == '$' && j+1 < len(s) && s[j+1] == '{':
			for j < len(s) && s[j] != '}' {
				j++
			}
		case c == '(':
			depth++
		case c == ')':
			if depth == 0 {
				return out.String()
			}
			depth--
		case depth == 0:
			out.WriteByte(c)
		}
	}
	return out.String()
}

func TestDialOptionsParser(t *testing.T) {
	for line, want := range map[string]string{
		" same => n,Dial(${DIALDEST},15,tTkKb(sipdeck-doorpic^s^1))": "tTkKb",
		" same => n,Dial(${DIALDEST},15,b(sipdeck-doorpic^s^1))":     "b",
		" same => n,Dial(PJSIP/${NUM}@trunk-x,,${SIPDECK_DIALOPTS})": "",
		" same => n,Dial(${FMALL},25,tTkK)":                          "tTkK",
		" same => n,Dial(${RG:1},20,b(sipdeck-doorpic^s^1))":         "b",
	} {
		if got := dialOptions(line); got != want {
			t.Errorf("%s: got %q want %q", line, got, want)
		}
	}
}

func TestNoTransferKeys(t *testing.T) {
	for _, mode := range []string{"", "together"} {
		st := Sample()
		if mode != "" {
			st.Extensions[0].FollowMe.Mode = mode
		}
		conf := dialplan(t, st)
		dials, trunks := 0, 0
		for _, line := range strings.Split(conf, "\n") {
			if !strings.Contains(line, "Dial(") {
				continue
			}
			dials++
			if opts := dialOptions(line); strings.ContainsAny(opts, "tTkK") {
				t.Errorf("mode %q: transfer option in %q", mode, line)
			}
			if strings.Contains(line, "Dial(PJSIP/${NUM}@trunk-") && !strings.Contains(line, "sipdeck-hdr-") {
				trunks++
				if !strings.HasSuffix(line, ",,${SIPDECK_DIALOPTS})") {
					t.Errorf("mode %q: trunk line should end ,,${SIPDECK_DIALOPTS}): %q", mode, line)
				}
			}
		}
		if dials < 5 {
			t.Errorf("mode %q: only %d Dial lines found", mode, dials)
		}
		if trunks == 0 {
			t.Errorf("mode %q: no plain trunk Dial line found", mode)
		}
	}
}

func TestRingGroupSkipsDND(t *testing.T) {
	st := Sample()
	conf := dialplan(t, st)
	rg := section(conf, "sipdeck-rg-"+st.RingGroups[0].ID)
	want := []string{
		"exten => s,1,Set(RG=)",
		" same => n,Set(RC=${PJSIP_DIAL_CONTACTS(100)})",
		" same => n,GotoIf($[\"${RC}\" = \"\" | \"${DB(SIPDECK_DND/100)}\" = \"1\"]?skip1)",
		" same => n,Set(RG=${RG}&${RC})",
		" same => n(skip1),NoOp()",
		" same => n,Set(RC=${PJSIP_DIAL_CONTACTS(101)})",
		" same => n,GotoIf($[\"${RC}\" = \"\" | \"${DB(SIPDECK_DND/101)}\" = \"1\"]?skip2)",
		" same => n,Set(RG=${RG}&${RC})",
		" same => n(skip2),NoOp()",
		" same => n,GotoIf($[\"${RG}\" = \"\"]?next)",
		" same => n,Dial(${RG:1},20,b(sipdeck-doorpic^s^1))",
		" same => n(next),NoOp()",
		" same => n,Answer()",
		" same => n,VoiceMail(100@sipdeck,u)",
	}
	pos := 0
	for _, w := range want {
		i := strings.Index(rg[pos:], w+"\n")
		if i < 0 {
			t.Fatalf("missing or out of order: %q\nsection:\n%s", w, rg)
		}
		pos += i + len(w)
	}
	// nothing but the rest of the failover and the closing Hangup follows
	if tail := rg[pos:]; !strings.HasSuffix(strings.TrimSpace(tail), "Hangup()") {
		t.Errorf("section should end in Hangup(), got tail %q", tail)
	}
}

func TestRingGroupWithoutFailover(t *testing.T) {
	st := Sample()
	st.RingGroups[0].Failover = nil
	rg := section(dialplan(t, st), "sipdeck-rg-"+st.RingGroups[0].ID)
	mustContain(t, rg, " same => n,GotoIf($[\"${RG}\" = \"\"]?next)\n", " same => n(next),NoOp()\n")
	if !strings.HasSuffix(strings.TrimSpace(rg), " same => n(next),NoOp()\n same => n,Hangup()") {
		t.Errorf("without a next step the group should go from next to Hangup(): %q", rg)
	}
}

func TestPark(t *testing.T) {
	st := Sample()
	files, err := Render(st, Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	res := files["res_parking.conf"]
	mustContain(t, res, "[sipdeck]\n", "context=sipdeck-parked\n", "parkpos=71-79\n", "parkingtime=180\n",
		"comebacktoorigin=no\n", "comebackcontext=sipdeck-park-back\n",
		"parkedmusicclass="+MOHName(st.Settings.DefaultMOH)+"\n")
	if strings.Contains(res, "parkext") {
		t.Errorf("res_parking.conf must not set parkext:\n%s", res)
	}
	conf := dialplan(t, st)
	f := section(conf, "sipdeck-features")
	mustContain(t, f, "exten => *70,1,Park(sipdeck)")
	for _, n := range store.ParkSpots() {
		mustContain(t, f, "exten => "+n+",1,ParkedCall(sipdeck,"+n+")", "exten => "+n+",hint,park:"+n+"@sipdeck-parked")
	}
	if strings.Contains(section(conf, "sipdeck-local"), "ParkedCall") {
		t.Error("parked-call spots must stay out of sipdeck-local")
	}
	// A changed code is used; off removes the dialplan but keeps the file.
	for i := range st.FeatureCodes {
		if st.FeatureCodes[i].Action == "park" {
			st.FeatureCodes[i].Code = "*71"
		}
	}
	mustContain(t, section(dialplan(t, st), "sipdeck-features"), "exten => *71,1,Park(sipdeck)")
	for i := range st.FeatureCodes {
		if st.FeatureCodes[i].Action == "park" {
			st.FeatureCodes[i].Enabled = false
		}
	}
	files, err = Render(st, Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	if files["res_parking.conf"] == "" {
		t.Error("res_parking.conf should still render with park off")
	}
	off := section(files["sipdeck_extensions.conf"], "sipdeck-features")
	if strings.Contains(off, "Park(") || strings.Contains(off, "ParkedCall") {
		t.Errorf("park off but dialplan still parks:\n%s", off)
	}
}

// A parked call nobody takes rings the phone that parked it for 30 seconds,
// then goes to that person's voicemail, or says nobody is available. Asterisk
// sends it to comebackcontext at the parker's channel name with "/" made "_"
// (PJSIP_201), or to s when it has no such extension.
func TestParkRingBack(t *testing.T) {
	st := Sample()
	st.Extensions[0].Voicemail, st.Extensions[0].VMPin = true, "1234"
	st.Extensions[1].Voicemail = false
	conf := dialplan(t, st)
	files, err := Render(st, Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	res := files["res_parking.conf"]
	back := section(conf, "sipdeck-park-back")
	// Do not disturb and busy go to the busy greeting, not connected and no
	// answer to the unavailable one; every registered device rings, and
	// follow-me (ring my cell) is left out.
	for i, end := range [][2]string{{"VoiceMail(%s@sipdeck,b)", "VoiceMail(%s@sipdeck,u)"}, {"Playback(vm-nobodyavail)", "Playback(vm-nobodyavail)"}} {
		n := st.Extensions[i].Number
		mustContain(t, back, strings.ReplaceAll("exten => PJSIP_%s,1,GotoIf($[\"${DB(SIPDECK_DND/%s)}\" = \"1\"]?busy)\n"+
			" same => n,Set(DIALDEST=${PJSIP_DIAL_CONTACTS(%s)})\n"+
			" same => n,GotoIf($[\"${DIALDEST}\" = \"\"]?unavail)\n"+
			" same => n,Dial(${DIALDEST},30)\n"+
			" same => n,GotoIf($[\"${DIALSTATUS}\" = \"BUSY\"]?busy)\n"+
			" same => n(unavail),"+end[1]+"\n same => n,Hangup()\n"+
			" same => n(busy),"+end[0]+"\n same => n,Hangup()\n", "%s", n))
	}
	if strings.Contains(back, "sipdeck-fm-") || strings.Contains(res, "comebackdialtime") {
		t.Error("ring-back must not use follow-me; comebackdialtime does nothing with comebacktoorigin=no")
	}
	mustContain(t, back, "exten => s,1,Playback(vm-nobodyavail)\n same => n,Hangup()\n")
	if strings.Contains(conf, "include => sipdeck-park-back") {
		t.Error("no phone or caller may dial into the ring-back context")
	}
	for i := range st.FeatureCodes {
		if st.FeatureCodes[i].Action == "park" {
			st.FeatureCodes[i].Enabled = false
		}
	}
	if strings.Contains(dialplan(t, st), "[sipdeck-park-back]") {
		t.Error("park is off, but the ring-back context is still written")
	}
}

// Without a rule for 911, Asterisk would refuse the call before SipDeck could
// see it, so nobody would be told. sipdeck-no911 takes it, after every rule,
// and plays the message without answering, like call screening does.
func TestNo911Rule(t *testing.T) {
	for _, rules := range []bool{true, false} {
		st := Sample()
		if !rules {
			st.OutboundRoutes = nil
		}
		conf := dialplan(t, st)
		var inc []string
		for _, l := range strings.Split(section(conf, "sipdeck-internal"), "\n") {
			if n, ok := strings.CutPrefix(l, "include => "); ok {
				inc = append(inc, n)
			}
		}
		if got := strings.Join(inc, " "); got != "sipdeck-features sipdeck-local sipdeck-outbound sipdeck-no911" {
			t.Errorf("sipdeck-internal includes %s", got)
		}
		if strings.Count(conf, "include => sipdeck-no911") != 1 {
			t.Error("sipdeck-no911 must be included only in sipdeck-internal")
		}
		want := ""
		for _, n := range []string{"911", "933"} {
			want += "exten => " + n + ",1,Progress()\n same => n,Playback(ss-noservice,noanswer)\n same => n,Congestion(5)\n"
		}
		if got := section(conf, "sipdeck-no911"); strings.TrimSpace(got) != strings.TrimSpace(want) {
			t.Errorf("sipdeck-no911:\n%s\nwant:\n%s", got, want)
		}
		if l := section(conf, "sipdeck-local"); strings.Contains(l, "exten => 911,") || strings.Contains(l, "exten => 933,") {
			t.Error("911 must stay out of sipdeck-local")
		}
	}
}

// A star code from a newer SipDeck (kept after going back a version) is never
// put in the dial plan.
func TestUnknownStarCodeNotRendered(t *testing.T) {
	st := Sample()
	st.FeatureCodes = append(st.FeatureCodes, store.FeatureCode{ID: store.NewID(), Code: "*55", Name: "Something new", Action: "future_thing", Builtin: true, Enabled: true})
	if conf := section(dialplan(t, st), "sipdeck-features"); strings.Contains(conf, "*55") || strings.Contains(conf, "Something new") {
		t.Errorf("unknown star code rendered:\n%s", conf)
	}
}

// The park ring-back copies how sipdeck-dial-ext rings an extension, without
// follow-me. If one changes how it checks do not disturb or finds the
// phones, the other must too.
func TestParkRingBackMatchesDialExt(t *testing.T) {
	st := Sample()
	conf := dialplan(t, st)
	ext, back := section(conf, "sipdeck-dial-ext"), section(conf, "sipdeck-park-back")
	n := st.Extensions[0].Number
	for _, what := range []string{"SIPDECK_DND", "PJSIP_DIAL_CONTACTS"} {
		var in string
		for _, l := range strings.Split(ext, "\n") {
			if strings.Contains(l, what) {
				in = strings.ReplaceAll(l[strings.Index(l, ",")+1:], "${ARG1}", n)
			}
		}
		if in == "" || !strings.Contains(back, ","+in+"\n") {
			t.Errorf("%s: sipdeck-dial-ext has %q, the park ring-back doesn't:\n%s", what, in, back)
		}
	}
}
