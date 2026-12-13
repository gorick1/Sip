package gen

import (
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

// aiHome is sharedHome with an AI line and a phone line that call in from the
// same address. 202 (ring my cell) uses shared box 300.
func aiHome(callHouse bool) *store.State {
	st := sharedHome()
	st.Trunks = []store.Trunk{
		{ID: "tel1", Name: "Phone", Kind: "telnyx", Host: "sip.example.com", Port: 5060, Transport: "udp", Match: []string{"192.0.2.10"}, Codecs: []string{"ulaw"}, Enabled: true},
		{ID: "ai1", Name: "Assistant", Kind: "ai", Host: "192.0.2.20", Port: 5060, Transport: "udp", Match: []string{"192.0.2.20"}, Codecs: []string{"ulaw"}, Enabled: true, CallHouse: callHouse},
	}
	st.InboundRoutes = append(st.InboundRoutes, store.InboundRoute{ID: "ir2", Name: "Number", DID: "+15550100", Dest: store.Dest{Type: "extension", Target: "e201"}})
	return st
}

// endpoint returns the endpoint block of a name (its AOR has the same name).
func endpoint(conf, name string) string {
	i := strings.Index(conf, "["+name+"]\ntype=endpoint\n")
	if i < 0 {
		return ""
	}
	rest := conf[i:]
	if j := strings.Index(rest[1:], "\n["); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

func TestAIOffChangesNothing(t *testing.T) {
	files := renderAll(t, aiHome(false))
	pj := files["sipdeck_pjsip.conf"]
	mustContain(t, endpoint(pj, "trunk-ai1"), "context=sipdeck-from-trunk\n")
	if strings.Contains(pj, "identify_by") {
		t.Error("with the switch off nothing about identify_by is rendered")
	}
	conf := files["sipdeck_extensions.conf"]
	if strings.Contains(conf, "sipdeck-ai-") || strings.Contains(conf, "SIPDECK_AI") {
		t.Errorf("with the switch off nothing about AI may be rendered:\n%s", conf)
	}
	// Turning on a switch for a line that isn't an AI line is ignored.
	st := aiHome(false)
	st.Trunks[0].CallHouse = true
	if c := dialplan(t, st); strings.Contains(c, "sipdeck-ai-") || strings.Contains(c, "SIPDECK_AI") {
		t.Error("only an AI line can ring the house")
	}
}

func TestAICallsTheHouse(t *testing.T) {
	st := aiHome(true)
	files := renderAll(t, st)
	pj := files["sipdeck_pjsip.conf"]
	mustContain(t, endpoint(pj, "trunk-ai1"), "context=sipdeck-ai-ai1\n", "identify_by=ip\n")
	// The phone line from the same address keeps the incoming rules.
	tel := endpoint(pj, "trunk-tel1")
	mustContain(t, tel, "context=sipdeck-from-trunk\n")
	if strings.Contains(tel, "sipdeck-ai-") {
		t.Errorf("a phone line must not get the AI context:\n%s", tel)
	}

	conf := files["sipdeck_extensions.conf"]
	ai := section(conf, "sipdeck-ai-ai1")
	// Exact numbers only, and nothing included: extensions straight to sipdeck-dial-ext (cells never
	// ring) and groups with the AI mark. 202 leaves messages in 300.
	mustContain(t, ai,
		"exten => 201,1,Gosub(sipdeck-dial-ext,s,1(201,25,1))\n same => n,Hangup()\n",
		"exten => 202,1,Gosub(sipdeck-dial-ext,s,1(202,25,1,300))\n same => n,Hangup()\n",
		"exten => 203,1,Gosub(sipdeck-dial-ext,s,1(203,25,0))\n same => n,Hangup()\n",
		"exten => 600,1,Set(SIPDECK_AI=1)\n same => n,Goto(sipdeck-rg-rg1,s,1)\n")
	if strings.Contains(ai, "sipdeck-fm-") {
		t.Errorf("the AI must not ring cell phones:\n%s", ai)
	}
	for _, l := range strings.Split(ai, "\n") {
		if n, ok := strings.CutPrefix(l, "exten => "); ok {
			num, _, _ := strings.Cut(n, ",")
			if strings.Trim(num, "0123456789") != "" {
				t.Errorf("the AI context has a pattern or code: %q", l)
			}
		}
		if strings.HasPrefix(l, "include") {
			t.Errorf("the AI context includes something: %q", l)
		}
	}
	// A shared-mailbox number is not offered: only extensions and groups.
	if strings.Contains(ai, "exten => 300,") {
		t.Errorf("the AI must not reach the mailbox number:\n%s", ai)
	}

	// It can't reach any way out: no outgoing rule, 911 or star code is in it,
	// and nothing else includes it.
	for _, bad := range []string{"sipdeck-local", "sipdeck-internal", "sipdeck-outbound", "sipdeck-features", "sipdeck-no911", "exten => 911", "exten => _"} {
		if strings.Contains(ai, bad) {
			t.Errorf("the AI context must not contain %q:\n%s", bad, ai)
		}
	}
	if strings.Count(conf, "include => sipdeck-ai-") != 0 {
		t.Error("nothing may include the AI context")
	}
	// Part 1: 911 stays the last include for phones.
	mustContain(t, section(conf, "sipdeck-internal"), "include => sipdeck-outbound\ninclude => sipdeck-no911\n")
	// Only the listed numbers exist for the AI: no incoming rules, no catch-all,
	// so any other number is refused and the AI keeps its call.
	if strings.Contains(ai, "+15550100") || strings.Contains(ai, "exten => s,") || strings.Contains(ai, "exten => _") {
		t.Errorf("the AI context has more than people and groups:\n%s", ai)
	}
	mustContain(t, section(conf, "sipdeck-from-trunk"), "exten => +15550100,1,NoOp(Inbound ${EXTEN})")

	// A ring group won't loop the call back, unless its next step is voicemail.
	mustContain(t, section(conf, "sipdeck-rg-rg1"), "VoiceMail(201@sipdeck,u)")
	if strings.Contains(section(conf, "sipdeck-rg-rg1"), "SIPDECK_AI") {
		t.Errorf("a voicemail next step needs no check:\n%s", section(conf, "sipdeck-rg-rg1"))
	}
	st.RingGroups[0].Failover = &store.Dest{Type: "extension", Target: "e202"}
	rg := section(dialplan(t, st), "sipdeck-rg-rg1")
	mustContain(t, rg, " same => n(next),NoOp()\n same => n,GotoIf($[\"${SIPDECK_AI}\" = \"1\"]?bye)\n same => n,Set(CDR(sdpath)=${CDR(sdpath)}/noanswer)\n same => n,Set(CDR(sdpath)=${CDR(sdpath)}/ext:e202)\n same => n,Gosub(sipdeck-fm-", " same => n(bye),Hangup()\n")
}

// The real loop: a group whose next step is the AI line itself.
func TestAIGroupNextStepIsTheAI(t *testing.T) {
	st := aiHome(true)
	st.RingGroups[0].Failover = &store.Dest{Type: "trunk", Target: "ai1", Number: "100"}
	rg := section(dialplan(t, st), "sipdeck-rg-rg1")
	i, j, k := strings.Index(rg, "?bye)"), strings.Index(rg, "Gosub(sipdeck-trunk-ai1"), strings.Index(rg, "(bye),Hangup()")
	if i < 0 || j < 0 || k < 0 || !(i < j && j < k) {
		t.Errorf("the check must come before the dial to the AI, and bye hangs up:\n%s", rg)
	}
}

func TestAIGroupCheckOnlyWhenSwitchedOn(t *testing.T) {
	st := aiHome(false)
	st.RingGroups[0].Failover = &store.Dest{Type: "extension", Target: "e202"}
	if rg := section(dialplan(t, st), "sipdeck-rg-rg1"); strings.Contains(rg, "SIPDECK_AI") || strings.Contains(rg, "(bye)") {
		t.Errorf("no AI line rings the house, so groups stay as they were:\n%s", rg)
	}
	// A line that is switched on but not in use rings nothing.
	st = aiHome(true)
	st.Trunks[1].Enabled = false
	if c := dialplan(t, st); strings.Contains(c, "sipdeck-ai-") || strings.Contains(c, "SIPDECK_AI") {
		t.Error("a line that is not in use gets no context")
	}
}

// A line found by name gets no identify block while the switch is on, so it
// can't place new calls into the house (a transfer it is sent still arrives).
func TestAIFoundByNameGetsNoIdentify(t *testing.T) {
	st := aiHome(true)
	st.Trunks[1].Host, st.Trunks[1].Match = "agent.example.com", nil
	pj := renderAll(t, st)["sipdeck_pjsip.conf"]
	if strings.Contains(pj, "[trunk-ai1-identify]") {
		t.Errorf("a host name must not identify an AI line that rings the house:\n%s", pj)
	}
	mustContain(t, pj, "[trunk-tel1-identify]\n")
	st.Trunks[1].CallHouse = false
	mustContain(t, renderAll(t, st)["sipdeck_pjsip.conf"], "[trunk-ai1-identify]\n")
}

// One host name in the match list is enough: the line counts as found by name,
// so it gets no identify block (not even for its IP). The store test checks
// that Validate accepts it.
func TestAIMixedMatchIsFoundByName(t *testing.T) {
	st := aiHome(true)
	st.Trunks[1].Host, st.Trunks[1].Match = "agent.example.com", []string{"192.0.2.20", "agent.example.com"}
	pj := renderAll(t, st)["sipdeck_pjsip.conf"]
	if strings.Contains(pj, "[trunk-ai1-identify]") {
		t.Errorf("a mixed list must not identify an AI line that rings the house:\n%s", pj)
	}
	mustContain(t, pj, "[trunk-tel1-identify]\n")
}
