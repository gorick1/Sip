package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Sample builds a realistic state used by tests and the Asterisk smoke test.
func Sample() *store.State {
	st := store.Defaults()
	e1 := store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"g722", "ulaw"},
		MaxContacts: 2, Outbound: true, Voicemail: true, VMPin: "4321", Email: "me@example.com", PickupGroup: 1,
		FollowMe: store.FollowMe{Numbers: []string{"+15551230000"}, Mode: "after", DeskSeconds: 15, CellSeconds: 25, Confirm: true}}
	e2 := store.Extension{ID: store.NewID(), Number: "101", Name: "Bedroom O'Neil", Secret: "Zyxwvuts9876abc", Codecs: []string{"ulaw"},
		MaxContacts: 1, Voicemail: false}
	st.Extensions = []store.Extension{e1, e2}
	m := store.Media{ID: store.NewID(), Name: "song.mp3", Category: "moh", Seconds: 3}
	st.Media = []store.Media{m}
	moh := store.MOHClass{ID: store.NewID(), Name: "Jazz", Shuffle: true, Media: []string{m.ID}}
	st.MOHClasses = []store.MOHClass{moh}
	st.Settings.DefaultMOH = moh.ID
	tel := store.Trunk{ID: store.NewID(), Name: "Telnyx", Kind: "telnyx", Host: "sip.telnyx.com", Port: 5060, Transport: "udp",
		Username: "myuser", Secret: "SuperSecret123", Register: true, E164: true, CallerIDNum: "+15551234567",
		Match: []string{"192.76.120.0/24", "64.16.250.0/24"}, Codecs: []string{"ulaw", "g722"}, Enabled: true}
	ai := store.Trunk{ID: store.NewID(), Name: "AI Agent", Kind: "ai", Host: "agent.example.com", Port: 5061, Transport: "tls",
		Headers: []store.Header{{Name: "X-Agent-Id", Value: "concierge-1"}}, Codecs: []string{"ulaw"}, Enabled: true}
	ha := store.Trunk{ID: store.NewID(), Name: "Home Assistant", Kind: "homeassistant", Host: "192.168.1.20", Port: 5060, Transport: "udp",
		Codecs: []string{"ulaw"}, Enabled: true}
	st.Trunks = []store.Trunk{tel, ai, ha}
	st.OutboundRoutes = []store.OutboundRoute{{ID: store.NewID(), Name: "US", Patterns: []string{"NXXNXXXXXX", "1NXXNXXXXXX", "+1NXXNXXXXXX"}, Trunks: []string{tel.ID}},
		{ID: store.NewID(), Name: "Emergency", Patterns: []string{"911"}, Trunks: []string{tel.ID}}}
	rg := store.RingGroup{ID: store.NewID(), Number: "600", Name: "Everyone", Members: []string{e1.ID, e2.ID}, RingSeconds: 20,
		Failover: &store.Dest{Type: "voicemail", Target: e1.ID}}
	st.RingGroups = []store.RingGroup{rg}
	st.InboundRoutes = []store.InboundRoute{{ID: store.NewID(), Name: "Main", DID: "+15551234567", Dest: store.Dest{Type: "ringgroup", Target: rg.ID}},
		{ID: store.NewID(), Name: "Other", DID: "any", Dest: store.Dest{Type: "trunk", Target: ai.ID, Number: "concierge"[:0] + "100"}}}
	st.FeatureCodes = append(st.FeatureCodes,
		store.FeatureCode{ID: store.NewID(), Code: "*200", Name: "Ask the AI", Action: "dest", Enabled: true, Dest: &store.Dest{Type: "trunk", Target: ai.ID, Number: "100"}},
		store.FeatureCode{ID: store.NewID(), Code: "*300", Name: "Home Assistant", Action: "dest", Enabled: true, Dest: &store.Dest{Type: "trunk", Target: ha.ID, Number: "100"}},
		store.FeatureCode{ID: store.NewID(), Code: "*301", Name: "Jingle", Action: "dest", Enabled: true, Dest: &store.Dest{Type: "playback", Target: m.ID}},
	)
	// Call flow: main number -> office-hours schedule -> main menu, whose
	// key 2 opens a submenu with a "back" key.
	sub := store.IVR{ID: store.NewID(), Name: "Assistants", Timeout: 5, Repeats: 2}
	mainMenu := store.IVR{ID: store.NewID(), Name: "Main menu", Number: "700", Greeting: m.ID, Timeout: 5, Repeats: 3, DirectDial: true,
		Options: []store.IVROption{
			{Digit: "1", Label: "Kitchen", Dest: store.Dest{Type: "extension", Target: e1.ID}},
			{Digit: "2", Label: "Assistants", Dest: store.Dest{Type: "ivr", Target: sub.ID}},
			{Digit: "0", Label: "Everyone", Dest: store.Dest{Type: "ringgroup", Target: rg.ID}},
		},
		Fallback: &store.Dest{Type: "voicemail", Target: e1.ID}}
	sub.Options = []store.IVROption{
		{Digit: "1", Label: "AI concierge", Dest: store.Dest{Type: "trunk", Target: ai.ID, Number: "100"}},
		{Digit: "*", Label: "Back", Dest: store.Dest{Type: "ivr", Target: mainMenu.ID}},
	}
	st.IVRs = []store.IVR{mainMenu, sub}
	hours := store.TimeRule{ID: store.NewID(), Name: "Office hours",
		Ranges: []store.TimeRange{{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "09:00", End: "17:00"}, {Days: []string{"sat"}, Start: "10:00", End: "12:00"}},
		Open:   store.Dest{Type: "ivr", Target: mainMenu.ID}, Closed: store.Dest{Type: "voicemail", Target: e1.ID}}
	st.TimeRules = []store.TimeRule{hours}
	st.InboundRoutes[0].Dest = store.Dest{Type: "timerule", Target: hours.ID}
	// Intercom and paging: a two-way "House" group and a doorbell route.
	st.PageGroups = []store.PageGroup{{ID: store.NewID(), Name: "House", Number: "800", Members: []string{e1.ID, e2.ID}, Duplex: true, Beep: true}}
	st.InboundRoutes = append(st.InboundRoutes, store.InboundRoute{ID: store.NewID(), Name: "Doorbell", DID: "5550000",
		Dest: store.Dest{Type: "page", Target: st.PageGroups[0].ID}})
	st.HAActions = []store.HAAction{{ID: store.NewID(), Name: "Lights off", Code: "*901", WebhookID: "sipdeck_abcdefgh12345678",
		Service: "light.turn_off", EntityID: "light.kitchen,light.hall"}}
	st.Contacts = []store.Contact{{ID: store.NewID(), Name: "Grand-mère Zoë", Numbers: []store.ContactNumber{{Label: "mobile", Number: "+15550001111"}}}}
	st.ScreenList = []store.ScreenEntry{{ID: store.NewID(), Number: "1900*", Kind: "block", Source: "manual"}}
	st.Screening.Enabled = true
	st.Doorbells = []store.Doorbell{{ID: "d00bd00bd00bd00b", Name: "Front Door", Number: "199", Host: "192.168.1.50", RTSPPort: 554,
		Username: "admin", Password: "x", StreamPath: "h264Preview_01_sub", Talk: true, Ring: store.Dest{Type: "page", Target: st.PageGroups[0].ID},
		RingSeconds: 30, HookKey: strings.Repeat("k", 32), UnlockKey: "#"}}
	return st
}

func TestRenderSample(t *testing.T) {
	st := Sample()
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	files, err := Render(st, Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[100]", "type=registration", "PJSIP_HEADER(add,X-Agent-Id)=concierge-1", "sort=random", "100 => 4321,Kitchen",
		"GotoIfTime(09:00-17:00,mon&tue&wed&thu&fri,*,*?open)", "exten => 700,1,Goto(sipdeck-ivr-", "include => sipdeck-local",
		"exten => *,1,NoOp(Menu key)", "Background(/var/lib/asterisk/sounds/sipdeck/", "WaitExten(5)", "IVR_TRIES} < 3]?again",
		"exten => _*80X.,1,Gosub(sipdeck-intercom,s,1(${FILTER(0-9,${EXTEN:3})}))", "Dial(PJSIP/${ARG1},20,b(sipdeck-autoanswer^s^1))",
		"Call-Info)=<uri>\\;answer-after=0", "exten => 800,1,Goto(sipdeck-page-", "Set(PG=${PG}&PJSIP/101)",
		"Page(${PG:1},idb(sipdeck-autoanswer^s^1),20)", "Page(${PG:1},ib(sipdeck-autoanswer^s^1)A(${SIPDECK_ANNOUNCE})n,20)",
		"exten => *80800,1,Goto(sipdeck-page-",                                                                  // the group's number after the intercom code
		"GotoIf($[\"${SIPDECK_MUSIC}\" != \"\"]?music)", "n(music),Page(${PG:1},ib(sipdeck-autoanswer^s^1),20)", // one-way in a two-way group
		"exten => *901,1,Answer()", "/ha,",
		// follow-me, screening, new feature codes
		"exten => 100,1,Gosub(sipdeck-fm-", "[sipdeck-fm-has]", "Set(FMALL=Local/+15551230000@sipdeck-fmout)",
		"Dial(${DIALDEST},15,b(sipdeck-doorpic^s^1))", "Dial(${DIALDEST},${ARG2},b(sipdeck-doorpic^s^1))",
		"[sipdeck-doorpic]", "Set(PJSIP_HEADER(add,Call-Info)=<${SIPDECK_DOORPIC}>\\;purpose=wallpaper)", "Gosub(sipdeck-doorpic,s,1)",
		"n(cells),Dial(${FMALL},25)", "VoiceMail(100@sipdeck,u)",
		"Set(SIPDECK_DIALOPTS=U(sipdeck-fm-confirm))", "Set(GOSUB_RESULT=CONTINUE)", ",,${SIPDECK_DIALOPTS})",
		"exten => 101,1,Gosub(sipdeck-dial-ext,s,1(101,25,0))",
		"Gosub(sipdeck-screen,s,1(${FILTER(0-9+,${EXTEN})}))", "AGI(agi://127.0.0.1:4573/screen,${ARG1})",
		"n(block),Progress()", "Playback(ss-noservice,noanswer)",
		"exten => *21,1,Answer()", "Set(DB(SIPDECK_FM/${SIPDECK_EXT})=1)", "/screen-block,${SIPDECK_EXT})",
		// doorbell
		"[sipdeck-door-d00bd00bd00bd00b]\nexten => s,1,Set(CALLERID(name)=Front Door)\n same => n,Set(CALLERID(num)=199)\n same => n,Goto(sipdeck-page-",
		"exten => 199,1,Answer()\n same => n,AGI(agi://127.0.0.1:4573/door,d00bd00bd00bd00b)",
		"AudioSocket(${SIPDECK_DOORUUID},127.0.0.1:4574)"} {
		found := false
		for _, c := range files {
			if strings.Contains(c, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %q in output", want)
		}
	}
	if dir := os.Getenv("SIPDECK_DUMP"); dir != "" {
		for n, c := range files {
			os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644)
		}
	}
}

func TestRendererRejectsInjection(t *testing.T) {
	st := Sample()
	// Bypass the store validation on purpose: the renderer must still refuse.
	for _, bad := range []string{"x\n[evil]", "a;b", "${SHELL(id)}", "q\"r"} {
		st.Extensions[0].Name = bad
		if _, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"}); err == nil {
			t.Errorf("renderer accepted %q", bad)
		}
	}
	st = Sample()
	st.Doorbells[0].Name = "Door),System(id"
	if _, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"}); err == nil {
		t.Error("renderer accepted doorbell name injection")
	}
	st = Sample()
	st.Trunks[1].Headers[0].Value = "a,b)"
	if _, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"}); err == nil {
		t.Error("renderer accepted header injection")
	}
}

func TestValidationRejectsInjection(t *testing.T) {
	cases := []func(*store.State){
		func(s *store.State) { s.Extensions[0].Name = "Bob\n[x]" },
		func(s *store.State) { s.Extensions[0].Secret = "short" },
		func(s *store.State) { s.Extensions[0].Secret = "abcdefghijkl;x" },
		func(s *store.State) { s.Extensions[0].Number = "1a" },
		func(s *store.State) { s.Trunks[0].Host = "evil.com\nmatch=0.0.0.0/0" },
		func(s *store.State) { s.Trunks[1].Headers[0].Name = "Via" },
		func(s *store.State) { s.OutboundRoutes[0].Patterns[0] = "X,1,System(id)" },
		func(s *store.State) { s.FeatureCodes[0].Code = "*9(" },
		func(s *store.State) {
			s.FeatureCodes[0].Code = s.Extensions[0].Number
			s.FeatureCodes[0].Action = "echo"
		},
		func(s *store.State) { s.Extensions[0].VMPin = "12" },
		func(s *store.State) { s.Settings.HAWebhookURL = "file:///etc/passwd" },
		func(s *store.State) {
			s.InboundRoutes[0].Dest = store.Dest{Type: "extension", Target: "0000000000000000"}
		},
		func(s *store.State) { s.IVRs[0].Options[0].Digit = "12" },
		func(s *store.State) { s.IVRs[0].Options[1].Digit = "1" }, // duplicate key
		func(s *store.State) { s.IVRs[0].Options[0].Label = "a)b,c" },
		func(s *store.State) { s.IVRs[0].Number = "600" },              // ring group's number
		func(s *store.State) { s.IVRs[1].Options[1].Dest.Target = "" }, // dangling
		func(s *store.State) { s.IVRs[0].Options[0].Dest = store.Dest{Type: "wakeup"} },
		func(s *store.State) { s.IVRs[0].Timeout = 0 },
		func(s *store.State) { s.TimeRules[0].Ranges[0].Days = []string{"mon,1,System(id)"} },
		func(s *store.State) { s.TimeRules[0].Ranges[0].Start = "18:00" }, // after end
		func(s *store.State) { s.TimeRules[0].Override = "maybe" },
		func(s *store.State) { s.PageGroups[0].Number = "100" },                                                // extension's number
		func(s *store.State) { s.PageGroups[0].Members = append(s.PageGroups[0].Members, "0123456789abcdef") }, // missing
		func(s *store.State) { s.HAActions[0].Code = "*9,1" },
		func(s *store.State) { s.Extensions[0].FollowMe.Numbers = []string{"555,1,System(id)"} },
		func(s *store.State) { s.Extensions[0].FollowMe.Numbers = []string{"1", "2", "3", "4"} },
		func(s *store.State) { s.Extensions[0].FollowMe.Mode = "x" },
		func(s *store.State) { s.Contacts[0].Name = "<img onerror=x>" },
		func(s *store.State) { s.Contacts[0].Numbers[0].Number = "555;x" },
		func(s *store.State) { s.ScreenList[0].Number = "1900*,1" },
		func(s *store.State) { s.Screening.BlockAction = "System(id)" },
		func(s *store.State) { s.Screening.ChallengeKey = "12" },
		func(s *store.State) { s.FeatureCodes[0].Action = "followme)\nexten => s,1,System(id" },
		func(s *store.State) { s.HAActions[0].WebhookID = "a b" },
		func(s *store.State) { s.HAActions[0].EntityID = "light.x\nfoo: bar" },
		func(s *store.State) { s.HAActions[0].Service = "light.turn_off\n- action: lock.unlock" },
		func(s *store.State) { s.Settings.HAURL = "http://ha.local:8123/api/x" },
		func(s *store.State) {
			s.Phones = []store.Phone{{ID: store.NewID(), MAC: "001565aabbcc", Vendor: "yealink", Settings: map[string]string{"ringtone": "9"}}}
		},
		func(s *store.State) {
			s.Phones = []store.Phone{{ID: store.NewID(), MAC: "001565aabbcc", Vendor: "yealink", Settings: map[string]string{"evil": "1"}}}
		},
		func(s *store.State) {
			s.Phones = []store.Phone{{ID: store.NewID(), MAC: "001565aabbcc", Vendor: "yealink", Wallpaper: "0123456789abcdef"}}
		},
		func(s *store.State) {
			s.KeyProfiles = []store.KeyProfile{{ID: store.NewID(), Name: "x", Keys: []store.Key{{Type: "intercom", Value: "*1"}}}}
		},
		func(s *store.State) { // schedule loop
			s.TimeRules[0].Closed = store.Dest{Type: "timerule", Target: s.TimeRules[0].ID}
		},
	}
	for i, mut := range cases {
		st := Sample()
		mut(st)
		if err := st.Validate(); err == nil {
			t.Errorf("case %d: invalid state accepted", i)
		}
	}
}

func TestTimeRuleOpenAt(t *testing.T) {
	r := Sample().TimeRules[0]
	at := func(s string) time.Time { tm, _ := time.ParseInLocation("2006-01-02 15:04", s, time.Local); return tm }
	for when, want := range map[string]bool{
		"2026-12-07 09:00": true,  // Monday
		"2026-12-07 17:00": true,  // end minute included
		"2026-12-07 17:01": false, //
		"2026-12-12 11:00": true,  // Saturday morning
		"2026-12-13 11:00": false, // Sunday
	} {
		if got := r.OpenAt(at(when)); got != want {
			t.Errorf("%s: open=%v, want %v", when, got, want)
		}
	}
	r.Override = "closed"
	if r.OpenAt(at("2026-12-07 10:00")) {
		t.Error("override closed ignored")
	}
}

func TestMenuOverrideRendersFixedBranch(t *testing.T) {
	st := Sample()
	st.TimeRules[0].Override = "closed"
	files, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	ext := files["sipdeck_extensions.conf"]
	if strings.Contains(ext, "GotoIfTime") || !strings.Contains(ext, "same => n,Goto(closed)") {
		t.Error("override did not force the closed branch")
	}
}

// SipDeck e-mails voicemail itself: Asterisk must never get an address
// (it would run sendmail, and a second copy could go out).
func TestVoicemailHasNoEmail(t *testing.T) {
	st := Sample()
	st.Settings.VMFromEmail = "pbx@example.com"
	files, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	vm := files["sipdeck_voicemail.conf"]
	if strings.Contains(vm, "@") || strings.Contains(vm, "serveremail") || strings.Contains(vm, "attach=yes") {
		t.Fatalf("voicemail.conf has e-mail settings:\n%s", vm)
	}
	if !strings.Contains(vm, "=> 4321,") {
		t.Fatalf("mailbox missing:\n%s", vm)
	}
}

func TestMusicAssistantHold(t *testing.T) {
	st := Sample()
	c := store.MOHClass{ID: store.NewID(), Name: "Lobby", Source: "ma", Playlist: "library://playlist/3", PlaylistName: "Chill (2024)"}
	st.MOHClasses = append(st.MOHClasses, c)
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	files, err := Render(st, Paths{SoundsDir: "/var/lib/asterisk/sounds/sipdeck", SelfExe: "/usr/local/bin/sipdeck", HoldHub: "127.0.0.1:4576"})
	if err != nil {
		t.Fatal(err)
	}
	want := "[sipdeck-" + c.ID + "]\nmode=custom\napplication=/usr/local/bin/sipdeck moh-stream 127.0.0.1:4576 " + c.ID + "\nformat=slin\n"
	if !strings.Contains(files["sipdeck_musiconhold.conf"], want) {
		t.Errorf("musiconhold:\n%s", files["sipdeck_musiconhold.conf"])
	}
	// bad playlists and stray fields are refused
	for _, mut := range []func(*store.MOHClass){
		func(c *store.MOHClass) { c.Playlist = "" },
		func(c *store.MOHClass) { c.Playlist = "library://x\n[evil]" },
		func(c *store.MOHClass) { c.Source = "spotify" },
		func(c *store.MOHClass) { c.Source = "" },
	} {
		s2 := Sample()
		c2 := c
		mut(&c2)
		s2.MOHClasses = append(s2.MOHClasses, c2)
		if s2.Validate() == nil {
			t.Errorf("accepted %+v", c2)
		}
	}
	// a music speaker must point at a page group
	s3 := Sample()
	s3.Music = store.MusicSettings{Enabled: true, URL: "http://192.168.1.20:8095", Speakers: []store.Speaker{{ID: store.NewID(), Name: "Kitchen", PageGroup: store.NewID()}}}
	if s3.Validate() == nil {
		t.Error("speaker without a page group accepted")
	}
	s3.Music.Speakers[0].PageGroup = s3.PageGroups[0].ID
	if err := s3.Validate(); err != nil {
		t.Error(err)
	}
	s3.Music.URL = "http://x/\nfoo"
	if s3.Validate() == nil {
		t.Error("bad URL accepted")
	}
}

// A US number saved without its +1 (the way FreePBX had it) still matches
// whichever way the carrier sends it.
func TestInboundNumberMatchesEveryCarrierForm(t *testing.T) {
	st := Sample()
	st.InboundRoutes = append(st.InboundRoutes, store.InboundRoute{ID: store.NewID(), Name: "Imported", DID: "2025550100", Dest: st.InboundRoutes[0].Dest})
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	files, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	ext := files["sipdeck_extensions.conf"]
	for _, form := range []string{"2025550100", "+2025550100", "12025550100", "+12025550100"} {
		if !strings.Contains(ext, "; Imported\nexten => "+form+",1,NoOp(Inbound ${EXTEN})") {
			t.Errorf("no rule for %s", form)
		}
	}
	if got := didForms("+15551234567"); len(got) != 2 {
		t.Errorf("a number that isn't a US number keeps its two forms: %v", got)
	}
}

// Two rules for one number spelled differently: the first wins, no error.
func TestDuplicateSpellingsFirstWins(t *testing.T) {
	st := Sample()
	d := st.InboundRoutes[0].Dest
	st.InboundRoutes = append(st.InboundRoutes,
		store.InboundRoute{ID: store.NewID(), Name: "Early", DID: "+12025550100", Dest: d},
		store.InboundRoute{ID: store.NewID(), Name: "Late", DID: "2025550100", Dest: d})
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	files, err := Render(st, Paths{SoundsDir: "/s", AGIAddr: "127.0.0.1:4573", AudioAddr: "127.0.0.1:4574"})
	if err != nil {
		t.Fatal(err)
	}
	ext := files["sipdeck_extensions.conf"]
	if !strings.Contains(ext, "; Early\n") || strings.Contains(ext, "; Late\n") {
		t.Error("the first rule should be written and the later one skipped")
	}
}

// An AI service names the server that answered in Record-Route, and
// rewrite_contact would overwrite it, so the call ends after a few seconds.
func TestAILineKeepsTheAnswersRoute(t *testing.T) {
	for _, c := range []struct{ kind, host, want string }{
		{"ai", "sip.thunderphone.com", "no"},
		{"ai", "192.168.1.20", "yes"},
		{"telnyx", "sip.telnyx.com", "yes"},
	} {
		st := &store.State{Trunks: []store.Trunk{{ID: "aaaaaaaaaaaaaaaa", Name: "Line", Kind: c.kind, Host: c.host, Port: 5061, Transport: "tls", Enabled: true, CallHouse: c.kind == "ai", Codecs: []string{"ulaw"}}}}
		r := &renderer{st: st}
		if got := r.pjsip(); !strings.Contains(got, "\nrewrite_contact="+c.want+"\n") {
			t.Errorf("%s line to %s: want rewrite_contact=%s in\n%s", c.kind, c.host, c.want, got)
		}
	}
}

// Two outside lines joined together hear nothing behind a home router unless
// SipDeck sends each of them a packet first.
func TestOutsideLinesOpenTheRouter(t *testing.T) {
	for kind, want := range map[string]bool{"ai": true, "telnyx": true, "generic": true, "homeassistant": false} {
		st := &store.State{Trunks: []store.Trunk{{ID: "aaaaaaaaaaaaaaaa", Name: "Line", Kind: kind, Host: "sip.example.com", Port: 5060, Transport: "udp", Enabled: true, Codecs: []string{"ulaw"}}}}
		if got := strings.Contains((&renderer{st: st}).pjsip(), "\nrtp_keepalive=5\n"); got != want {
			t.Errorf("%s line: keepalive %v, want %v", kind, got, want)
		}
	}
}
