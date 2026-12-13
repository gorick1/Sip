package gen

import (
	"strings"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/screen"
	"github.com/gorick1/Sip/internal/store"
)

// assistantHome is plainHome plus assistant 301 on its own line ai2.
func assistantHome(phonesOnly bool, reach ...string) *store.State {
	st := plainHome()
	st.Trunks = append(st.Trunks, store.Trunk{ID: "ai2", Name: "Receptionist (AI)", Kind: "ai", Host: "sip.thunderphone.com", Port: 5061,
		Transport: "tls", Username: "agent", Secret: "Abcdefgh1234xyz", Codecs: []string{"g722", "ulaw"}, Enabled: true, CallHouse: true, AssistantID: "as1"})
	st.Assistants = []store.Assistant{{ID: "as1", Number: "301", Name: "Receptionist", Provider: "thunderphone", TrunkID: "ai2",
		Agent: "agent-12-abc", PhonesOnly: phonesOnly, Reach: reach}}
	return st
}

func inOrder(t *testing.T, s string, lines ...string) {
	t.Helper()
	pos := 0
	for _, l := range lines {
		i := strings.Index(s[pos:], l)
		if i < 0 {
			t.Errorf("missing or out of order: %q in\n%s", l, s)
			return
		}
		pos += i + len(l)
	}
}

func TestAssistantRender(t *testing.T) {
	conf := dialplan(t, assistantHome(false))
	mustContain(t, section(conf, "sipdeck-local"), "exten => 301,1,Goto(sipdeck-assistant-as1,s,1)\n")
	sec := section(conf, "sipdeck-assistant-as1")
	inOrder(t, sec,
		"; Receptionist (301)\n",
		"exten => s,1,NoOp(SipDeck assistant)\n"+hopGuard,
		`same => n,GotoIf($["${SIPDECK_EXT}" != ""]?ai)`+"\n",
		" same => n,AGI(agi://127.0.0.1:4573/ai-first)\n",
		` same => n,GotoIf($["${SIPDECK_AIFIRST}" != "go"]?ai)`+"\n",
		" same => n(ai),Dial(PJSIP/agent-12-abc@trunk-ai2,10,b(sipdeck-aihdr^s^1(${SIPDECK_DID})))\n",
		` same => n,GotoIf($["${DIALSTATUS}" = "ANSWER"]?done)`+"\n",
		" same => n,UserEvent(SipDeckAIMissed,Assistant: as1,Status: ${DIALSTATUS})\n",
		" same => n(then),Hangup()\n",
		" same => n(done),Hangup()\n")
	if strings.Contains(sec, "Congestion") || strings.Contains(sec, "hones") {
		t.Errorf("an assistant that takes anyone has no phones-only lines:\n%s", sec)
	}
	mustContain(t, section(conf, "sipdeck-aihdr"),
		`exten => s,1,ExecIf($["${ARG1}" != ""]?Set(PJSIP_HEADER(add,X-Original-To)=${ARG1}))`+"\n same => n,Return()\n")
	// Nothing dials the assistant's line except its own context.
	if strings.Contains(conf, "sipdeck-trunk-ai2") {
		t.Error("the assistant's line must have no dial helper")
	}
}

func TestAssistantPhonesOnly(t *testing.T) {
	sec := section(dialplan(t, assistantHome(true)), "sipdeck-assistant-as1")
	inOrder(t, sec,
		` same => n,GotoIf($["${SIPDECK_EXT}" != ""]?ai)`+"\n same => n,Congestion(5)\n same => n,AGI(")
}

func TestAssistantThenAndOtherPaths(t *testing.T) {
	st := assistantHome(true)
	st.Assistants[0].Then = &store.Dest{Type: "voicemail", Target: "e201"}
	st.RingGroups[0].Failover = &store.Dest{Type: "assistant", Target: "as1"}
	st.OutboundRoutes = []store.OutboundRoute{{ID: "or1", Name: "Out", Patterns: []string{"9XXXX"}, Trunks: []string{"ai2", "tel1"}}}
	conf := dialplan(t, st)
	mustContain(t, section(conf, "sipdeck-assistant-as1"), " same => n(then),Set(CDR(sdpath)=${CDR(sdpath)}/noanswer)\n same => n,Set(CDR(sdpath)=${CDR(sdpath)}/vm:e201)\n same => n,Answer()\n")
	// A ring group failover goes through the assistant's own context.
	mustContain(t, section(conf, "sipdeck-rg-rg1"), " same => n,Goto(sipdeck-assistant-as1,s,1)\n")
	// An outgoing rule never uses the assistant's line.
	if strings.Contains(section(conf, "sipdeck-out-or1"), "ai2") {
		t.Error("an outgoing rule must not dial an assistant's line")
	}
	// No dial of the AI line anywhere but the assistant's own context.
	for _, l := range strings.Split(conf, "\n") {
		if strings.Contains(l, "trunk-ai2") && !strings.Contains(l, "agent-12-abc@trunk-ai2") {
			t.Errorf("unexpected use of the assistant's line: %s", l)
		}
	}
}

func TestAssistantReachOnly(t *testing.T) {
	st := assistantHome(false, "e201", "nope")
	conf := dialplan(t, st)
	ai := section(conf, "sipdeck-ai-ai2")
	if !strings.Contains(ai, "exten => 201,1,Gosub(sipdeck-dial-ext,s,1(201,25,1))\n same => n,Hangup()\n") {
		t.Errorf("201 missing:\n%s", ai)
	}
	n := 0
	for _, l := range strings.Split(ai, "\n") {
		if strings.HasPrefix(l, "exten =>") {
			n++
		}
		for _, bad := range []string{"exten => _", "include", "911", "933", "exten => *"} {
			if strings.Contains(l, bad) {
				t.Errorf("forbidden %q in line %q", bad, l)
			}
		}
	}
	if n != 1 {
		t.Errorf("want only 201, got:\n%s", ai)
	}
	// Reaching a group and another assistant.
	st = assistantHome(false, "rg1", "as2")
	st.Trunks = append(st.Trunks, store.Trunk{ID: "ai3", Name: "Other (AI)", Kind: "ai", Host: "sip.thunderphone.com", Port: 5061,
		Transport: "tls", Codecs: []string{"g722"}, Enabled: true, CallHouse: true, AssistantID: "as2"})
	st.Assistants = append(st.Assistants, store.Assistant{ID: "as2", Number: "302", Name: "Other", Provider: "thunderphone", TrunkID: "ai3", Agent: "agent-13-x", PhonesOnly: true})
	ai = section(dialplan(t, st), "sipdeck-ai-ai2")
	mustContain(t, ai, "exten => 600,1,Set(SIPDECK_AI=1)\n same => n,Goto(sipdeck-rg-rg1,s,1)\n",
		"exten => 302,1,Goto(sipdeck-assistant-as2,s,1)\n")
}

func TestAssistantDIDHeader(t *testing.T) {
	st := assistantHome(false)
	st.InboundRoutes = []store.InboundRoute{{ID: "ir9", Name: "Number", DID: "+15550100", Dest: store.Dest{Type: "assistant", Target: "as1"}, SkipScreening: true}}
	conf := dialplan(t, st)
	inb := section(conf, "sipdeck-from-trunk")
	set := " same => n,Set(SIPDECK_DID=${EXTEN})\n same => n,Goto(sipdeck-assistant-as1,s,1)\n"
	for _, form := range []string{"+15550100", "15550100"} {
		i := strings.Index(inb, "exten => "+form+",1,")
		if i < 0 || !strings.Contains(inb[i:min(i+300, len(inb))], set) {
			t.Errorf("form %s should set SIPDECK_DID:\n%s", form, inb)
		}
	}
	// The catch-all "s" never has a number.
	i := strings.Index(inb, "exten => s,1,")
	if i < 0 || strings.Contains(inb[i:], "SIPDECK_DID") {
		t.Errorf("the s catch must not set SIPDECK_DID:\n%s", inb)
	}
}

func TestAIFirstDecision(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	st := store.Defaults()
	if got := screen.AIFirst(st, now); got != "go" {
		t.Errorf("no window: %s", got)
	}
	open := now.Add(time.Hour)
	st.EmergencyUntil = &open
	if got := screen.AIFirst(st, now); got != "house" {
		t.Errorf("window open: %s", got)
	}
	past := now.Add(-time.Minute)
	st.EmergencyUntil = &past
	if got := screen.AIFirst(st, now); got != "go" {
		t.Errorf("window over: %s", got)
	}
}

// (safety test) A caller from outside during the 911 window skips the AI and
// takes the assistant's backup step. If that step is nothing or Hangup, they go
// to the AI instead, so a dispatcher's call-back is never cut off. No assistant
// context may send an outside caller to a bare Hangup() in that path.
func TestAssistant911WindowNeverHangsUp(t *testing.T) {
	for _, then := range []*store.Dest{nil, {Type: "hangup"}} {
		st := assistantHome(false)
		st.Assistants[0].Then = then
		sec := section(dialplan(t, st), "sipdeck-assistant-as1")
		mustContain(t, sec, ` same => n,GotoIf($["${SIPDECK_AIFIRST}" != "go"]?ai)`+"\n")
	}
	st := assistantHome(false)
	st.Assistants[0].Then = &store.Dest{Type: "extension", Target: "e201"}
	sec := section(dialplan(t, st), "sipdeck-assistant-as1")
	mustContain(t, sec, ` same => n,GotoIf($["${SIPDECK_AIFIRST}" != "go"]?then)`+"\n")
	i := strings.Index(sec, "(then),")
	if i < 0 || strings.HasPrefix(sec[i+len("(then),"):], "Hangup()") {
		t.Errorf("the backup step must not be a bare Hangup():\n%s", sec)
	}
}

// An assistant's TLS line carries plain RTP (ThunderPhone endpoints have SRTP
// off); other TLS lines keep SDES.
func TestAssistantLineNoSRTP(t *testing.T) {
	st := assistantHome(true)
	st.Trunks = append(st.Trunks, store.Trunk{ID: "tls9", Name: "Other", Kind: "generic", Host: "sip.example.com", Port: 5061, Transport: "tls", Codecs: []string{"ulaw"}, Enabled: true})
	files := renderAll(t, st)
	var pj string
	for name, c := range files {
		if strings.Contains(name, "pjsip") {
			pj += c
		}
	}
	ep := func(n string) string {
		i := strings.Index(pj, "["+n+"]\ntype=endpoint")
		if i < 0 {
			t.Fatalf("no endpoint %s", n)
		}
		rest := pj[i:]
		if j := strings.Index(rest[1:], "\n["); j >= 0 {
			rest = rest[:j+1]
		}
		return rest
	}
	if a := ep("trunk-ai2"); strings.Contains(a, "media_encryption") {
		t.Errorf("the assistant's line must not ask for SRTP:\n%s", a)
	}
	if o := ep("trunk-tls9"); !strings.Contains(o, "media_encryption=sdes") {
		t.Errorf("other TLS lines keep SDES:\n%s", o)
	}
}

// Every hop of a call notes itself for the call's path in call history.
func TestCallPathSteps(t *testing.T) {
	st := assistantHome(true)
	conf := dialplan(t, st)
	for _, ctx := range []string{"sipdeck-rg-rg1", "sipdeck-assistant-as1"} {
		mustContain(t, section(conf, ctx), "Set(CDR(sdpath)=${CDR(sdpath)}/")
	}
	if !strings.Contains(conf, "/in:") {
		t.Errorf("incoming routes should note the number the call came in on:\n%s", section(conf, "sipdeck-from-trunk"))
	}
}
