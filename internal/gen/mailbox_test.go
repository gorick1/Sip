package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

var testPaths = Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"}

// plainHome is a home with no shared mailboxes that uses voicemail, ring my
// cell, ring groups, park, *97, a phone line, an AI line (ring switch off) and
// a menu. Every ID is fixed so the output is the
// same on every run.
func plainHome() *store.State {
	st := store.Defaults()
	for i := range st.FeatureCodes {
		st.FeatureCodes[i].ID = "fc" + string(rune('a'+i))
	}
	st.Provisioning = store.Provisioning{Username: "provtest", Password: "provpassword"}
	a := store.Extension{ID: "e201", Number: "201", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"g722", "ulaw"},
		MaxContacts: 2, Outbound: true, Voicemail: true, VMPin: "4321", Email: "a@example.com", PickupGroup: 1}
	b := store.Extension{ID: "e202", Number: "202", Name: "Office", Secret: "Zyxwvuts9876abc", Codecs: []string{"ulaw"},
		MaxContacts: 1, Voicemail: true, VMPin: "5678", Email: "b@example.com",
		FollowMe: store.FollowMe{Numbers: []string{"+15550100"}, Mode: "after", DeskSeconds: 15, CellSeconds: 25, Confirm: true}}
	c := store.Extension{ID: "e203", Number: "203", Name: "Garage", Secret: "Qwertyui1234abc", Codecs: []string{"ulaw"}, MaxContacts: 1}
	st.Extensions = []store.Extension{a, b, c}
	st.RingGroups = []store.RingGroup{{ID: "rg1", Number: "600", Name: "Everyone", Members: []string{a.ID, b.ID, c.ID}, RingSeconds: 20,
		Failover: &store.Dest{Type: "voicemail", Target: a.ID}}}
	st.InboundRoutes = []store.InboundRoute{{ID: "ir1", Name: "Main", DID: "any", Dest: store.Dest{Type: "voicemail", Target: b.ID}}}
	st.Trunks = []store.Trunk{
		{ID: "tel1", Name: "Phone", Kind: "telnyx", Host: "sip.example.com", Port: 5060, Transport: "udp", Username: "linetest", Secret: "Linepassword1234",
			Register: true, E164: true, Match: []string{"192.0.2.10"}, Codecs: []string{"ulaw"}, Enabled: true},
		{ID: "ai1", Name: "Assistant", Kind: "ai", Host: "192.0.2.20", Port: 5060, Transport: "udp", Match: []string{"192.0.2.20"}, Codecs: []string{"ulaw"}, Enabled: true},
	}
	st.IVRs = []store.IVR{{ID: "iv1", Name: "Menu", Number: "700", Timeout: 5, Repeats: 2,
		Options: []store.IVROption{{Digit: "1", Label: "Kitchen", Dest: store.Dest{Type: "extension", Target: a.ID}},
			{Digit: "2", Label: "Everyone", Dest: store.Dest{Type: "ringgroup", Target: "rg1"}}},
		Fallback: &store.Dest{Type: "voicemail", Target: b.ID}}}
	return st
}

func renderAll(t *testing.T, st *store.State) Files {
	t.Helper()
	files, err := Render(st, testPaths)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// Without shared mailboxes every file must come out exactly as it did before
// they existed. Set UPDATE_GOLDEN=1 only to rewrite the copies on purpose.
func TestNoMailboxesNoChange(t *testing.T) {
	files := renderAll(t, plainHome())
	for name, got := range files {
		p := filepath.Join("testdata", "nomailbox", name)
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(want) != got {
			t.Errorf("%s changed:\n--- want\n%s\n--- got\n%s", name, want, got)
		}
	}
}

// sharedHome is plainHome where 202 (ring my cell) uses shared box 300 and
// 201 keeps its own box.
func sharedHome() *store.State {
	st := plainHome()
	st.Mailboxes = []store.Mailbox{{ID: "m300", Number: "300", Name: "Family", PIN: "9876", Email: "family@example.com"}}
	st.Extensions[1].MailboxID = "m300"
	// A menu that lets outside callers dial an extension number reaches
	// everything in sipdeck-local.
	st.IVRs = []store.IVR{{ID: "iv1", Name: "Menu", Timeout: 5, Repeats: 2, DirectDial: true}}
	return st
}

func TestSharedMailboxFiles(t *testing.T) {
	st := sharedHome()
	files := renderAll(t, st)
	mustContain(t, files["sipdeck_voicemail.conf"], "201 => 4321,Kitchen,,,attach=no|delete=no\n",
		"202 => 5678,Office,,,attach=no|delete=no\n", "300 => 9876,Family,,,attach=no|delete=no\n")

	pj := files["sipdeck_pjsip.conf"]
	e201, e202 := section(pj, "201"), section(pj, "202")
	mustContain(t, e202, "mailboxes=300@sipdeck\n", "set_var=SIPDECK_BOX=300\n")
	mustContain(t, e201, "mailboxes=201@sipdeck\n")
	if strings.Contains(e201, "SIPDECK_BOX") || strings.Contains(e202, "mailboxes=202@") {
		t.Errorf("201 must not get SIPDECK_BOX and 202 must not light for its own box:\n%s\n%s", e201, e202)
	}

	conf := files["sipdeck_extensions.conf"]
	// A missed call to 202 leaves a message in 300: busy and unanswered on the
	// plain path, and unanswered after ring my cell.
	pick := "${IF($[\"${ARG4}\" != \"\"]?${ARG4}:${ARG1})}"
	mustContain(t, section(conf, "sipdeck-dial-ext"), "VoiceMail("+pick+"@sipdeck,b)", "VoiceMail("+pick+"@sipdeck,u)")
	fm := section(conf, "sipdeck-fm-e202")
	mustContain(t, fm, "VoiceMail(300@sipdeck,u)", "Gosub(sipdeck-dial-ext,s,1(202,25,1,300))")
	if strings.Contains(fm, "VoiceMail(202@") {
		t.Errorf("follow-me still uses 202's own box:\n%s", fm)
	}
	local := section(conf, "sipdeck-local")
	mustContain(t, local, "Gosub(sipdeck-dial-ext,s,1(201,25,1))\n")
	if strings.Contains(local, "1(201,25,1,") {
		t.Errorf("201 uses its own box, so there is no fourth argument:\n%s", local)
	}

	// *97 opens the box the person uses.
	mustContain(t, section(conf, "sipdeck-features"),
		"VoiceMailMain(${IF($[\"${SIPDECK_BOX}\" != \"\"]?${SIPDECK_BOX}:${SIPDECK_EXT})}@sipdeck)")

	// Only a house phone (SIPDECK_EXT is set on its own channel only) may open
	// the box and be asked for the PIN. A blind transfer, or anyone else, such
	// as an outside caller through a menu that allows dialing an extension,
	// leaves a message.
	mustContain(t, section(conf, "sipdeck-ivr-iv1"), "include => sipdeck-local\n")
	mustContain(t, local, "exten => 300,1,GotoIf($[\"${SIPDECK_EXT}\" = \"\" | \"${BLINDTRANSFER}\" != \"\"]?leave)\n"+
		" same => n,Answer()\n same => n,Wait(0.5)\n same => n,VoiceMailMain(300@sipdeck)\n same => n,Hangup()\n"+
		" same => n(leave),VoiceMail(300@sipdeck,u)\n same => n,Hangup()\n")

	// Destinations: the person goes to their box, the mailbox to itself.
	st.InboundRoutes[0].Dest = store.Dest{Type: "voicemail", Target: "e202"}
	st.RingGroups[0].Failover = &store.Dest{Type: "voicemail", Target: "m300"}
	conf = dialplan(t, st)
	mustContain(t, section(conf, "sipdeck-rg-rg1"), "VoiceMail(300@sipdeck,u)")
	in := section(conf, "sipdeck-from-trunk")
	mustContain(t, in, " same => n,Answer()\n same => n,VoiceMail(300@sipdeck,u)\n")
	if strings.Contains(in, "VoiceMail(202@") || strings.Contains(conf, "VoiceMail(202@sipdeck,u)") {
		t.Errorf("a voicemail destination for 202 still uses its own box:\n%s", in)
	}
	st.InboundRoutes[0].Dest = store.Dest{Type: "voicemail", Target: "m300"}
	in = section(dialplan(t, st), "sipdeck-from-trunk")
	mustContain(t, in, " same => n,Answer()\n same => n,VoiceMail(300@sipdeck,u)\n")
	if strings.Contains(in, "VoiceMail(202@") {
		t.Errorf("incoming rule for the mailbox uses a person's box:\n%s", in)
	}
}

// Part of the park ring-back: an unanswered parked call goes to the box the
// parker's missed calls use.
func TestParkRingBackUsesTheBox(t *testing.T) {
	back := section(dialplan(t, sharedHome()), "sipdeck-park-back")
	mustContain(t, back, "(unavail),VoiceMail(300@sipdeck,u)", "(busy),VoiceMail(300@sipdeck,b)",
		"(unavail),VoiceMail(201@sipdeck,u)", "(busy),VoiceMail(201@sipdeck,b)")
	if strings.Contains(back, "VoiceMail(202@") {
		t.Errorf("ring-back for 202 still uses its own box:\n%s", back)
	}
}

// The star code stays as before when nobody shares a box.
func TestNoSharedBoxKeepsPlainStarCode(t *testing.T) {
	conf := dialplan(t, plainHome())
	if strings.Contains(conf, "SIPDECK_BOX") || strings.Contains(conf, "ARG4") {
		t.Error("SIPDECK_BOX / ARG4 written without a shared mailbox")
	}
}
