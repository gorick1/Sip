package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/thunderphone"
)

// An assistant is an AI with a number. It owns a hidden AI line that holds
// its SIP address and sign-in, so the page and the API work with one thing:
// the request carries sip_uri, username and password, and the answer shows
// the address again with the password hidden.

const (
	thunderPhoneHost = "sip.thunderphone.com"
	thunderPhonePort = 5061
)

type assistantReq struct {
	store.Assistant
	SipURI   string `json:"sip_uri"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type assistantView struct {
	store.Assistant
	SipURI    string        `json:"sip_uri"`
	Username  string        `json:"username"`
	Password  string        `json:"password,omitempty"`
	Sync      *syncStatus   `json:"sync,omitempty"`
	Addresses []addressView `json:"addresses"`
	// The tool token's hash never leaves SipDeck: the page learns only
	// whether one was made, and when.
	HasToolToken bool `json:"has_tool_token"`
}

// addressView is a number the AI may transfer to, as it is written in the
// AI's own transfer list.
type addressView struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// syncStatus is how the last update of a ThunderPhone transfer list went.
type syncStatus struct {
	OK      bool      `json:"ok"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

func (s *Server) assistantRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/assistants", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		out := []assistantView{}
		s.Store.Read(func(st *store.State) {
			for _, as := range st.Assistants {
				out = append(out, presentAssistant(st, as))
			}
		})
		for i := range out {
			out[i].Sync = s.syncOf(out[i].ID)
		}
		jsonOut(w, http.StatusOK, out)
	}))
	s.mux.HandleFunc("POST /api/assistants", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var req assistantReq
		if !readJSON(w, r, &req) {
			return
		}
		req.AgentID, req.EndpointID = 0, 0 // only /assistants/thunderphone sets the ThunderPhone ids
		var out assistantView
		err := s.Store.Update(true, func(st *store.State) error {
			if len(st.Assistants) >= 100 {
				return &store.ValidationError{Msg: "too many assistants"}
			}
			req.ID = store.NewID()
			as, line, err := prepareAssistant(st, &req, nil, nil)
			if err != nil {
				return err
			}
			st.Trunks = append(st.Trunks, line)
			st.Assistants = append(st.Assistants, as)
			out = presentAssistant(st, as)
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		jsonOut(w, http.StatusCreated, out)
	}))
	s.mux.HandleFunc("PUT /api/assistants/{id}", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		id := r.PathValue("id")
		if !store.ValidID(id) {
			jsonErr(w, http.StatusNotFound, "not found")
			return
		}
		var req assistantReq
		if !readJSON(w, r, &req) {
			return
		}
		req.ID = id
		req.AgentID, req.EndpointID = 0, 0 // only /assistants/thunderphone sets the ThunderPhone ids
		var out assistantView
		err := s.Store.Update(true, func(st *store.State) error {
			old := st.Assistant(id)
			if old == nil {
				return errNotFound
			}
			prev := *old
			var oldLine *store.Trunk
			li := -1
			for i := range st.Trunks {
				if st.Trunks[i].ID == prev.TrunkID {
					li = i
					c := st.Trunks[i]
					oldLine = &c
				}
			}
			as, line, err := prepareAssistant(st, &req, &prev, oldLine)
			if err != nil {
				return err
			}
			if li >= 0 {
				st.Trunks[li] = line
			} else {
				st.Trunks = append(st.Trunks, line)
			}
			*st.Assistant(id) = as
			out = presentAssistant(st, as)
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		jsonOut(w, http.StatusOK, out)
	}))
	s.mux.HandleFunc("DELETE /api/assistants/{id}", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		id := r.PathValue("id")
		var label string
		var gone store.Assistant
		err := s.Store.Update(true, func(st *store.State) error {
			for i, as := range st.Assistants {
				if as.ID != id {
					continue
				}
				gone = as
				label = "Can't remove " + as.Name + " (" + as.Number + "): "
				st.Assistants = append(st.Assistants[:i:i], st.Assistants[i+1:]...)
				// Its own line goes with it; anything that still uses either is
				// named by Validate and the removal is refused.
				var lines []store.Trunk
				for _, t := range st.Trunks {
					if t.ID != as.TrunkID && t.AssistantID != id {
						lines = append(lines, t)
					}
				}
				st.Trunks = lines
				for j := range st.OutboundRoutes {
					st.OutboundRoutes[j].Trunks = without(st.OutboundRoutes[j].Trunks, as.TrunkID)
				}
				return nil
			}
			return errNotFound
		})
		if err != nil && label != "" && store.IsValidation(err) {
			err = &store.ValidationError{Msg: label + err.Error()}
		}
		if err != nil {
			s.fail(w, err)
			return
		}
		out := map[string]any{"ok": true}
		// Tools SipDeck added to the agent would only ever be refused now.
		if key := s.tpKey(); key != "" && gone.AgentID != 0 && len(gone.Integrations) > 0 {
			var ids []string
			for _, v := range gone.Integrations {
				ids = append(ids, v)
			}
			ctx, cancel := withTimeout(r, 60*time.Second)
			defer cancel()
			s.tpSync.Lock()
			err := thunderphone.RemoveTools(ctx, thunderphone.New(key), gone.AgentID, ids)
			s.tpSync.Unlock()
			if err != nil {
				out["warning"] = "SipDeck couldn't take its tools off the agent in ThunderPhone. Remove the SipDeck tools there yourself."
			}
		}
		jsonOut(w, http.StatusOK, out)
	}))

	s.mux.HandleFunc("GET /api/thunderphone/agents", a(s.handleTPAgents))
	s.mux.HandleFunc("POST /api/assistants/thunderphone", a(s.handleTPAdd))
	s.mux.HandleFunc("POST /api/assistants/{id}/check", a(s.handleAssistantCheck))
	s.mux.HandleFunc("POST /api/assistants/{id}/sync", a(s.handleAssistantSync))
	s.mux.HandleFunc("GET /api/thunderphone", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var acc store.ThunderPhoneAccount
		s.Store.Read(func(st *store.State) { acc.APIKey = st.ThunderPhoneKey() })
		jsonOut(w, http.StatusOK, maskThunderPhone(acc))
	}))
	s.mux.HandleFunc("PUT /api/thunderphone", a(func(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
		var in store.ThunderPhoneAccount
		if !readJSON(w, r, &in) {
			return
		}
		err := s.Store.Update(false, func(st *store.State) error {
			if in.APIKey == Mask {
				in.APIKey = st.ThunderPhoneKey()
			}
			in.APIKey = strings.TrimSpace(in.APIKey)
			// The signing secret belongs to the account the key opens: keep it
			// while the key stays, drop it when the key changes.
			if st.ThunderPhone != nil && st.ThunderPhone.APIKey == in.APIKey {
				in.WebhookSecret = st.ThunderPhone.WebhookSecret
			} else {
				in.WebhookSecret = ""
			}
			st.ThunderPhone = &in
			if in.APIKey == "" {
				st.ThunderPhone = nil
			}
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		jsonOut(w, http.StatusOK, maskThunderPhone(in))
	}))
}

func maskThunderPhone(a store.ThunderPhoneAccount) map[string]string {
	if a.APIKey != "" {
		a.APIKey = Mask
	}
	return map[string]string{"api_key": a.APIKey}
}

// presentAssistant is the assistant as the page sees it: the address built
// from its line and agent, and the password hidden.
func presentAssistant(st *store.State, a store.Assistant) assistantView {
	v := assistantView{Assistant: a, Addresses: []addressView{}, HasToolToken: a.ToolTokenHash != ""}
	v.ToolTokenHash = ""
	v.Integrations = nil
	for _, t := range thunderphone.Want(st, &a) {
		v.Addresses = append(v.Addresses, addressView{Name: t.Name, Address: t.Number})
	}
	for _, t := range st.Trunks {
		if t.ID != a.TrunkID {
			continue
		}
		uri := "sip:" + a.Agent + "@" + t.Host
		if t.Port != 0 && t.Port != 5060 && !(t.Transport == "tls" && t.Port == 5061) {
			uri += ":" + strconv.Itoa(t.Port)
		} else if t.Transport == "tls" {
			uri += ":5061"
		}
		if t.Transport == "tls" || t.Transport == "tcp" {
			uri += ";transport=" + t.Transport
		}
		v.SipURI, v.Username = uri, t.Username
		if t.Secret != "" {
			v.Password = Mask
		}
	}
	return v
}

// parseSIPURI takes "sip:user@host:port;transport=tls", with or without the
// scheme. sips: means TLS.
func parseSIPURI(in string) (user, host string, port int, transport string, err error) {
	bad := &store.ValidationError{Msg: "the SIP address should look like sip:agent-name@host.example.com"}
	rest := strings.TrimSpace(in)
	tls := false
	switch {
	case strings.HasPrefix(rest, "sips:"):
		rest, tls = rest[5:], true
	case strings.HasPrefix(rest, "sip:"):
		rest = rest[4:]
	}
	rest, params, _ := strings.Cut(rest, ";")
	user, hostport, ok := strings.Cut(rest, "@")
	if !ok || user == "" || hostport == "" {
		return "", "", 0, "", bad
	}
	host = hostport
	if h, p, found := strings.Cut(hostport, ":"); found {
		host = h
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return "", "", 0, "", bad
		}
		port = n
	}
	if !store.ValidHost(host) || !store.ValidAgent(user) {
		return "", "", 0, "", bad
	}
	transport = "udp"
	if tls {
		transport = "tls"
	}
	for _, p := range strings.Split(params, ";") {
		if k, val, ok := strings.Cut(p, "="); ok && strings.EqualFold(k, "transport") {
			val = strings.ToLower(val)
			if val != "udp" && val != "tcp" && val != "tls" {
				return "", "", 0, "", bad
			}
			transport = val
		}
	}
	if port == 0 {
		port = 5060
		if transport == "tls" {
			port = 5061
		}
	}
	return user, host, port, transport, nil
}

// prepareAssistant turns a request into the assistant and its own line. old
// and oldLine are nil when it is new.
func prepareAssistant(st *store.State, req *assistantReq, old *store.Assistant, oldLine *store.Trunk) (store.Assistant, store.Trunk, error) {
	a := req.Assistant
	a.Number = strings.TrimSpace(a.Number)
	a.Name = strings.TrimSpace(a.Name)
	a.Agent = strings.TrimSpace(a.Agent)
	if err := store.RefuseEmergencyNumber(a.Number); err != nil {
		return a, store.Trunk{}, err
	}
	if a.Number == "" {
		a.Number = nextFreeNumber(st)
	}
	uri := strings.TrimSpace(req.SipURI)
	if a.Provider == "" {
		a.Provider = "thunderphone"
		if uri != "" {
			a.Provider = "sip"
		}
	}
	line := store.Trunk{ID: store.NewID(), Kind: "ai", Enabled: true, CallHouse: true, AssistantID: a.ID,
		Transport: "udp", Port: 5060, Codecs: []string{"ulaw", "alaw"}}
	if oldLine != nil {
		line = *oldLine
		line.Kind, line.Enabled, line.CallHouse, line.AssistantID = "ai", true, true, a.ID
	}
	line.Name = a.Name + " (AI)"
	line.Register = false
	a.TrunkID = line.ID
	// Only the tool routes make or change the token and the ThunderPhone tools.
	a.ToolTokenHash, a.ToolTokenAt, a.Integrations = "", nil, nil
	if old != nil {
		a.ToolTokenHash, a.ToolTokenAt, a.Integrations = old.ToolTokenHash, old.ToolTokenAt, old.Integrations
	}
	a.Tools = cleanTools(a.Tools)
	if old != nil {
		a.EndpointID, a.AgentID = old.EndpointID, old.AgentID
		if req.EndpointID != 0 && old.Provider == a.Provider {
			a.EndpointID = req.EndpointID
		}
		if req.AgentID != 0 && old.Provider == a.Provider {
			a.AgentID = req.AgentID
		}
		if old.Provider != a.Provider {
			a.EndpointID, a.AgentID = 0, 0
		}
	}

	switch a.Provider {
	case "thunderphone":
		if uri != "" {
			user, _, _, _, err := parseSIPURI(uri)
			if err != nil {
				return a, line, err
			}
			a.Agent = user
		}
		line.Host, line.Port, line.Transport = thunderPhoneHost, thunderPhonePort, "tls"
		line.Codecs = []string{"g722", "ulaw"}
	case "sip":
		switch {
		case uri != "":
			user, host, port, transport, err := parseSIPURI(uri)
			if err != nil {
				return a, line, err
			}
			a.Agent, line.Host, line.Port, line.Transport = user, host, port, transport
		case oldLine == nil:
			return a, line, &store.ValidationError{Msg: "enter the assistant's SIP address, like sip:agent-name@host.example.com"}
		}
	default:
		return a, line, &store.ValidationError{Msg: fmt.Sprintf("assistant provider must be thunderphone or sip")}
	}

	line.Username = strings.TrimSpace(req.Username)
	switch pw := strings.TrimSpace(req.Password); {
	case pw == "" || pw == Mask:
		if oldLine != nil {
			line.Secret = oldLine.Secret
		}
	default:
		line.Secret = pw
	}

	if len(a.Reach) == 0 {
		a.Reach = nil
	}
	if a.Then != nil && a.Then.Type == "" {
		a.Then = nil
	}
	return a, line, nil
}

// ---------------- ThunderPhone ----------------

const (
	msgDraft        = "Your agent has changes that aren't published. Publish or discard them in ThunderPhone, then press Update."
	msgNotPublished = "SipDeck saved the new transfer list on your agent but couldn't publish it. Publish it in ThunderPhone, then press Update."
	msgNoKey        = "Add your ThunderPhone key under Connections, then press Update."
)

// tpMessage is what a person reads when updating ThunderPhone failed.
func tpMessage(err error) string {
	switch {
	case errors.Is(err, thunderphone.ErrAuth):
		return thunderphone.ErrAuth.Error()
	case errors.Is(err, thunderphone.ErrDraft):
		return msgDraft
	case errors.Is(err, thunderphone.ErrNotPublished):
		return msgNotPublished
	}
	return "Couldn't update ThunderPhone: " + strings.TrimRight(err.Error(), ". ") + ". Calls still work. Press Update to try again."
}

func (s *Server) tpKey() string {
	var key string
	s.Store.Read(func(st *store.State) { key = st.ThunderPhoneKey() })
	return key
}

func (s *Server) syncOf(id string) *syncStatus {
	s.tpMu.Lock()
	defer s.tpMu.Unlock()
	if st, ok := s.tpStatus[id]; ok {
		return &st
	}
	return nil
}

func (s *Server) setSync(id string, ok bool, msg string) *syncStatus {
	s.tpMu.Lock()
	defer s.tpMu.Unlock()
	if s.tpStatus == nil {
		s.tpStatus = map[string]syncStatus{}
	}
	st := syncStatus{OK: ok, Message: msg, At: time.Now()}
	s.tpStatus[id] = st
	return &st
}

// syncAssistant brings one ThunderPhone assistant's transfer list in step and
// records how it went. It reports false for an assistant that isn't one.
func (s *Server) syncAssistant(ctx context.Context, id string) (*syncStatus, bool) {
	s.tpSync.Lock() // two syncs of one agent must never overlap
	defer s.tpSync.Unlock()
	var (
		key   string
		a     store.Assistant
		found bool
		want  []thunderphone.Transfer
	)
	s.Store.Read(func(st *store.State) {
		key = st.ThunderPhoneKey()
		if p := st.Assistant(id); p != nil {
			a, found = *p, true
			want = thunderphone.Want(st, p)
		}
	})
	if !found || a.Provider != "thunderphone" || a.AgentID == 0 {
		return nil, false
	}
	if key == "" {
		return s.setSync(id, false, msgNoKey), true
	}
	if _, err := thunderphone.Sync(ctx, thunderphone.New(key), a.AgentID, want); err != nil {
		return s.setSync(id, false, tpMessage(err)), true
	}
	return s.setSync(id, true, "Up to date"), true
}

// tpFingerprint changes when something a ThunderPhone transfer list depends
// on changes; "" when there is nothing to keep in step.
func (s *Server) tpFingerprint() string {
	var b strings.Builder
	s.Store.Read(func(st *store.State) {
		if st.ThunderPhoneKey() == "" {
			return
		}
		for i := range st.Assistants {
			a := &st.Assistants[i]
			if a.Provider != "thunderphone" || a.AgentID == 0 {
				continue
			}
			fmt.Fprintf(&b, "%s|%d|", a.ID, a.AgentID)
			for _, t := range thunderphone.Want(st, a) {
				b.WriteString(t.Name + "=" + t.Number + ";")
			}
			b.WriteString("\n")
		}
		if b.Len() > 0 {
			b.WriteString(st.ThunderPhoneKey())
		}
	})
	return b.String()
}

// SyncAssistants asks the background worker to bring every ThunderPhone
// transfer list in step. It is called after each save, never blocks, and
// does nothing unless something the lists depend on changed.
func (s *Server) SyncAssistants() {
	fp := s.tpFingerprint()
	s.tpMu.Lock()
	same := fp == s.tpLast
	s.tpLast = fp
	s.tpMu.Unlock()
	if fp == "" || same {
		return
	}
	s.tpOnce.Do(func() {
		s.tpKick = make(chan struct{}, 1)
		go s.tpWorker()
	})
	select {
	case s.tpKick <- struct{}{}:
	default: // one is already waiting
	}
}

// SyncAssistantsAfter runs one sync after d whatever changed, so the status
// isn't empty after a restart and a change made while SipDeck was down is caught.
func (s *Server) SyncAssistantsAfter(d time.Duration) {
	time.AfterFunc(d, func() {
		s.tpMu.Lock()
		s.tpLast = ""
		s.tpMu.Unlock()
		s.SyncAssistants()
	})
}

func (s *Server) tpWorker() {
	for range s.tpKick {
		var ids []string
		s.Store.Read(func(st *store.State) {
			for _, a := range st.Assistants {
				ids = append(ids, a.ID)
			}
		})
		for _, id := range ids { // each assistant gets its own 30 seconds
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			s.syncAssistant(ctx, id)
			cancel()
		}
	}
}

func (s *Server) handleTPAgents(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	key := s.tpKey()
	if key == "" {
		jsonErr(w, http.StatusBadRequest, "Add your ThunderPhone key under Connections first.")
		return
	}
	ctx, cancel := withTimeout(r, 25*time.Second)
	defer cancel()
	agents, err := thunderphone.New(key).Agents(ctx)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, tpConnectMessage(err))
		return
	}
	type item struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	out := []item{}
	for _, a := range agents {
		out = append(out, item{a.ID, a.Name})
	}
	jsonOut(w, http.StatusOK, out)
}

func tpConnectMessage(err error) string {
	if errors.Is(err, thunderphone.ErrAuth) {
		return thunderphone.ErrAuth.Error()
	}
	return "Couldn't reach ThunderPhone: " + strings.TrimRight(err.Error(), ". ") + "."
}

type tpAddReq struct {
	AgentID    int         `json:"agent_id"`
	Number     string      `json:"number"`
	Name       string      `json:"name"`
	Reach      []string    `json:"reach"`
	PhonesOnly bool        `json:"phones_only"`
	Then       *store.Dest `json:"then"`
}

// handleTPAdd adds a ThunderPhone agent as an assistant: it makes (or takes
// over) the agent's SipDeck endpoint, creates the assistant with it, then
// brings the agent's transfer list in step.
func (s *Server) handleTPAdd(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var in tpAddReq
	if !readJSON(w, r, &in) {
		return
	}
	key := s.tpKey()
	if key == "" {
		jsonErr(w, http.StatusBadRequest, "Add your ThunderPhone key under Connections first.")
		return
	}
	if in.AgentID <= 0 {
		jsonErr(w, http.StatusBadRequest, "Pick an agent.")
		return
	}
	mk := func(uri, user, pass string) *assistantReq {
		return &assistantReq{Assistant: store.Assistant{Number: in.Number, Name: in.Name, Provider: "thunderphone", AgentID: in.AgentID,
			Reach: in.Reach, PhonesOnly: in.PhonesOnly, Then: in.Then}, SipURI: uri, Username: user, Password: pass}
	}
	// Check everything SipDeck can before touching ThunderPhone: making the
	// endpoint changes its password, which would break another assistant.
	snap := s.Store.Snapshot()
	for _, a := range snap.Assistants {
		if a.Provider == "thunderphone" && a.AgentID == in.AgentID {
			jsonErr(w, http.StatusUnprocessableEntity, "That agent is already "+a.Name+" ("+a.Number+").")
			return
		}
	}
	probe := mk("sip:agent-0@"+thunderPhoneHost, "agent", "Probe-password-123")
	probe.ID = store.NewID()
	pa, pl, err := prepareAssistant(snap, probe, nil, nil)
	if err == nil {
		snap.Trunks = append(snap.Trunks, pl)
		snap.Assistants = append(snap.Assistants, pa)
		err = snap.Validate()
	}
	if err != nil {
		s.fail(w, err)
		return
	}

	ctx, cancel := withTimeout(r, 40*time.Second)
	defer cancel()
	c := thunderphone.New(key)
	ep, err := thunderphone.Setup(ctx, c, in.AgentID)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, tpConnectMessage(err))
		return
	}
	req := mk(ep.SIPURI, ep.Username, ep.Password)
	req.EndpointID = ep.ID
	var out assistantView
	var newID string
	err = s.Store.Update(true, func(st *store.State) error {
		if len(st.Assistants) >= 100 {
			return &store.ValidationError{Msg: "too many assistants"}
		}
		req.ID = store.NewID()
		as, line, err := prepareAssistant(st, req, nil, nil)
		if err != nil {
			return err
		}
		st.Trunks = append(st.Trunks, line)
		st.Assistants = append(st.Assistants, as)
		out = presentAssistant(st, as)
		newID = as.ID
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	if st, ok := s.syncAssistant(ctx, newID); ok {
		out.Sync = st
	}
	jsonOut(w, http.StatusCreated, out)
}

func (s *Server) handleAssistantCheck(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var trunk, agent string
	s.Store.Read(func(st *store.State) {
		if a := st.Assistant(id); a != nil {
			trunk, agent = a.TrunkID, a.Agent
		}
	})
	if trunk == "" {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	if s.PBX == nil || s.PBX.AMI == nil || !s.PBX.AMI.Connected() {
		jsonErr(w, http.StatusServiceUnavailable, "Asterisk isn't running, so the call can't be tried.")
		return
	}
	ctx, cancel := withTimeout(r, 25*time.Second)
	defer cancel()
	answered, reason, err := s.PBX.CheckAssistant(ctx, trunk, agent)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "Couldn't try the call.")
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"answered": answered, "reason": reason})
}

func (s *Server) handleAssistantSync(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	ctx, cancel := withTimeout(r, 35*time.Second)
	defer cancel()
	st, ok := s.syncAssistant(ctx, id)
	if !ok {
		var exists bool
		s.Store.Read(func(x *store.State) { exists = x.Assistant(id) != nil })
		if !exists {
			jsonErr(w, http.StatusNotFound, "not found")
		} else {
			jsonErr(w, http.StatusBadRequest, "Only ThunderPhone assistants have a transfer list to update.")
		}
		return
	}
	jsonOut(w, http.StatusOK, st)
}
