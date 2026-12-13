package web

import (
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Guided setup: the few things a new box needs, each step using the same
// validated store as the rest of the app.
func (s *Server) wizardRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/wizard", a(s.handleWizard))
	s.mux.HandleFunc("POST /api/wizard/address", a(s.handleWizardAddress))
	s.mux.HandleFunc("POST /api/wizard/people", a(s.handleWizardPeople))
	s.mux.HandleFunc("POST /api/wizard/line", a(s.handleWizardLine))
	s.mux.HandleFunc("POST /api/wizard/done", a(s.handleWizardDone))
}

type lanAddr struct {
	IP        string `json:"ip"`
	CIDR      string `json:"cidr"`
	Interface string `json:"interface"`
}

// lanAddrs lists the box's private IPv4 addresses, home networks first.
func lanAddrs() []lanAddr {
	out := []lanAddr{}
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 ||
			strings.HasPrefix(ifc.Name, "docker") || strings.HasPrefix(ifc.Name, "br-") || strings.HasPrefix(ifc.Name, "veth") {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok || !ip.Unmap().Is4() || !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip.Unmap()) {
				continue
			}
			ones, _ := ipn.Mask.Size()
			if ones < 22 {
				ones = 24 // don't offer to scan a /8
			}
			pfx := netip.PrefixFrom(ip.Unmap(), ones).Masked()
			out = append(out, lanAddr{IP: ip.Unmap().String(), CIDR: pfx.String(), Interface: ifc.Name})
		}
	}
	rank := func(ip string) int {
		switch {
		case strings.HasPrefix(ip, "192.168."):
			return 0
		case strings.HasPrefix(ip, "10."):
			return 1
		case strings.HasPrefix(ip, "100."):
			return 3 // Tailscale
		}
		return 2
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].IP) < rank(out[j].IP) })
	return out
}

// suggestAddress guesses the address phones should use: the one the browser
// is using right now if it's a home-network address, else this box's own.
func suggestAddress(host string, addrs []lanAddr) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is4() && ip.IsPrivate() {
		return ip.String()
	}
	if len(addrs) > 0 {
		return addrs[0].IP
	}
	return ""
}

// handleWizardDone stops guided setup from opening at sign-in.
func (s *Server) handleWizardDone(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].Onboarding = false
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleWizard(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	addrs := lanAddrs()
	out := map[string]any{"addresses": addrs, "pbx_host": s.pbxHost(), "env_pbx_host": s.Cfg.PBXHost, "suggested": suggestAddress(r.Host, addrs)}
	s.Store.Read(func(st *store.State) {
		inbound := false
		for _, ir := range st.InboundRoutes {
			if ir.DID == "any" {
				inbound = true
			}
		}
		var exts []map[string]string
		for _, e := range st.Extensions {
			exts = append(exts, map[string]string{"id": e.ID, "number": e.Number, "name": e.Name})
		}
		out["extensions"] = exts
		out["next_number"] = nextFreeNumber(st)
		out["phones"] = len(st.Phones)
		out["trunks"] = len(st.Trunks)
		out["has_inbound"] = inbound
		out["saved_address"] = st.Settings.PBXHost
	})
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleWizardAddress(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var in struct {
		PBXHost string `json:"pbx_host"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.PBXHost = strings.TrimSpace(in.PBXHost)
	if in.PBXHost == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "Pick or type the address phones should use")
		return
	}
	err := s.Store.Update(true, func(st *store.State) error {
		st.Settings.PBXHost = in.PBXHost
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.tlsNamesChanged()
	jsonOut(w, http.StatusOK, map[string]string{"pbx_host": in.PBXHost})
}

type wizardPerson struct {
	Name   string `json:"name"`
	Number string `json:"number"`
	Email  string `json:"email"`
}

// handleWizardPeople adds an extension with voicemail for each person.
func (s *Server) handleWizardPeople(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var in struct {
		People []wizardPerson `json:"people"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len(in.People) == 0 || len(in.People) > 50 {
		jsonErr(w, http.StatusUnprocessableEntity, "Add between 1 and 50 people")
		return
	}
	var made []map[string]string
	err := s.Store.Update(true, func(st *store.State) error {
		made = nil
		for _, p := range in.People {
			p.Name, p.Number, p.Email = strings.TrimSpace(p.Name), strings.TrimSpace(p.Number), strings.TrimSpace(p.Email)
			if p.Name == "" {
				return &store.ValidationError{Msg: "every person needs a name"}
			}
			if p.Number == "" {
				p.Number = nextFreeNumber(st)
			}
			if err := store.RefuseEmergencyNumber(p.Number); err != nil {
				return err
			}
			for _, e := range st.Extensions {
				if e.Number == p.Number {
					return &store.ValidationError{Msg: "extension " + p.Number + " is already taken"}
				}
			}
			e := newExtension(p.Number, p.Name)
			e.Email = p.Email
			st.Extensions = append(st.Extensions, e)
			made = append(made, map[string]string{"id": e.ID, "number": e.Number, "name": e.Name})
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"made": made})
}

// handleWizardLine connects a Telnyx number in one go: the trunk, outbound
// routes for US & Canada and 911, and incoming calls ringing the chosen
// extensions, then the first one's voicemail.
func (s *Server) handleWizardLine(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var in struct {
		Kind     string   `json:"kind"` // telnyx (default) or generic: another company
		Host     string   `json:"host"`
		Port     int      `json:"port"`
		Username string   `json:"username"`
		Secret   string   `json:"secret"`
		CallerID string   `json:"caller_id"`
		Ring     []string `json:"ring"` // extension ids
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Username, in.CallerID, in.Host = strings.TrimSpace(in.Username), strings.TrimSpace(in.CallerID), strings.TrimSpace(in.Host)
	if in.Kind == "" {
		in.Kind = "telnyx"
	}
	if in.Kind != "telnyx" && in.Kind != "generic" {
		jsonErr(w, http.StatusUnprocessableEntity, "Pick Telnyx or another company")
		return
	}
	if in.Kind == "generic" {
		if in.Host == "" {
			jsonErr(w, http.StatusUnprocessableEntity, "Enter your phone company's server address")
			return
		}
		if in.Port == 0 {
			in.Port = 5060
		}
	}
	if in.Username == "" || in.Secret == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "Enter the user name and password your phone company gave you")
		return
	}
	if len(in.Ring) == 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "Pick at least one extension to ring")
		return
	}
	t := store.Trunk{ID: store.NewID(), Name: "Telnyx", Kind: "telnyx", Host: "sip.telnyx.com", Port: 5060, Transport: "udp",
		Username: in.Username, Secret: in.Secret, Register: true, E164: true, CallerIDNum: strings.TrimPrefix(in.CallerID, "+"),
		Codecs: []string{"ulaw", "g722"}, Enabled: true}
	if in.Kind == "generic" {
		t.Name, t.Kind, t.Host, t.Port, t.E164 = "Phone line", "generic", in.Host, in.Port, false
		t.Codecs = []string{"ulaw", "alaw"}
	}
	err := s.Store.Update(true, func(st *store.State) error { return addLine(st, t, in.Ring) })
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// addLine adds a phone line and what it needs: outgoing rules for 911 and US &
// Canada, and incoming calls ringing the chosen extensions (then the first
// one's voicemail).
func addLine(st *store.State, t store.Trunk, ring []string) error {
	if err := checkRing(st, ring); err != nil {
		return err
	}
	st.Trunks = append(st.Trunks, t)
	addLineRoutes(st, t.ID, ring)
	return nil
}

// checkRing makes sure the extensions to ring exist and incoming calls aren't set up yet.
func checkRing(st *store.State, ring []string) error {
	known := map[string]bool{}
	for _, e := range st.Extensions {
		known[e.ID] = true
	}
	for _, id := range ring {
		if !known[id] {
			return &store.ValidationError{Msg: "unknown extension"}
		}
	}
	for _, ir := range st.InboundRoutes {
		if ir.DID == "any" {
			return &store.ValidationError{Msg: "incoming calls are already set up; change them in Where calls go"}
		}
	}
	return nil
}

// addOutboundRoutes adds the 911/933 and US & Canada rules for a line.
func addOutboundRoutes(st *store.State, trunkID string) {
	st.OutboundRoutes = append(st.OutboundRoutes,
		store.OutboundRoute{ID: store.NewID(), Name: "Emergency 911", Patterns: []string{"911", "933"}, Trunks: []string{trunkID}},
		store.OutboundRoute{ID: store.NewID(), Name: "US & Canada", Patterns: []string{"NXXNXXXXXX", "1NXXNXXXXXX", "+1NXXNXXXXXX"}, Trunks: []string{trunkID}})
}

// addLineRoutes adds the rules around a line already in the state.
func addLineRoutes(st *store.State, trunkID string, ring []string) {
	addOutboundRoutes(st, trunkID)
	if len(ring) == 0 {
		return
	}
	vm := &store.Dest{Type: "voicemail", Target: ring[0]}
	dest := store.Dest{Type: "extension", Target: ring[0]}
	if len(ring) > 1 {
		g := store.RingGroup{ID: store.NewID(), Number: nextFreeNumber(st), Name: "Everyone", Members: ring, RingSeconds: 25, Failover: vm}
		st.RingGroups = append(st.RingGroups, g)
		dest = store.Dest{Type: "ringgroup", Target: g.ID}
	}
	st.InboundRoutes = append(st.InboundRoutes, store.InboundRoute{ID: store.NewID(), Name: "Incoming calls", DID: "any", Dest: dest})
}
