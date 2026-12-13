package web

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/telnyxline"
)

// Sign in with Telnyx. The sign-in lives in memory (telnyxline.Holder), is
// tied to the admin session that started it, and is never saved.

const needHTTPS = "To sign in with Telnyx, open SipDeck by its https address. Or use an API key instead."

func (s *Server) telnyxRoutes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/telnyx/signin", a(s.handleTelnyxSignin))
	// The one route without a session: the session cookie is SameSite=Strict,
	// so the browser doesn't send it when Telnyx sends the person back. The
	// single-use state ties the answer to the sign-in that began it.
	s.mux.HandleFunc("GET /api/telnyx/callback", s.handleTelnyxCallback)
	s.mux.HandleFunc("POST /api/telnyx/key", a(s.handleTelnyxKey))
	s.mux.HandleFunc("GET /api/telnyx/status", a(s.handleTelnyxStatus))
	s.mux.HandleFunc("POST /api/telnyx/signout", a(s.handleTelnyxSignout))
	s.telnyxLineRoutes()
}

// telnyxHolder wires the sign-in holder into the server and the sessions.
func (s *Server) telnyxHolder() {
	if s.Telnyx == nil {
		s.Telnyx = &telnyxline.Holder{BaseURL: s.Cfg.TelnyxURL}
	}
	s.Telnyx.OnFinish = func(sessionID string) {
		s.auditTelnyx("", sessionID, "Signed in to Telnyx", "", true)
	}
	s.Telnyx.Live = s.sessions.Alive
	s.Telnyx.OnClientRejected = func(redirect string) {
		s.Store.Update(false, func(st *store.State) error { delete(st.Settings.TelnyxOAuthClients, redirect); return nil })
	}
	s.sessions.OnEnd = s.Telnyx.Forget
}

// auditTelnyx writes one line to the activity log: names and numbers only.
func (s *Server) auditTelnyx(ip, sessionID, action, target string, ok bool) {
	if s.Audit == nil {
		return
	}
	s.Audit.Add(audit.Entry{User: s.sessions.Username(sessionID), IP: ip, Action: action, Target: target, Kind: "change", OK: ok})
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.Unmap().IsLoopback()
}

// telnyxRedirect builds the address Telnyx sends the person back to, from
// the request they made. It's https, or http on this computer only.
func (s *Server) telnyxRedirect(r *http.Request) (string, bool) {
	scheme := "https"
	if s.Cfg.DisableTLS {
		scheme = "http"
		// Only a proxy we were told to trust says what the browser used.
		if s.Cfg.TrustedProxy {
			if x := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); x != "" {
				scheme = x
			}
		}
	}
	if scheme != "https" && scheme != "http" {
		return "", false
	}
	u, err := url.Parse(scheme + "://" + r.Host)
	if err != nil || u.Host != r.Host || u.Hostname() == "" || u.User != nil || u.Path != "" {
		return "", false
	}
	if scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return "", false
	}
	return scheme + "://" + r.Host + "/api/telnyx/callback", true
}

func (s *Server) handleTelnyxSignin(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Return string `json:"return"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Return != "wizard" && in.Return != "trunks" && in.Return != "move" {
		jsonErr(w, http.StatusUnprocessableEntity, "Say where to come back to")
		return
	}
	redirect, ok := s.telnyxRedirect(r)
	if !ok {
		jsonErr(w, http.StatusUnprocessableEntity, needHTTPS)
		return
	}
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	var clientID string
	s.Store.Read(func(st *store.State) { clientID = st.Settings.TelnyxOAuthClients[redirect] })
	register := func() error {
		id, err := s.Telnyx.Register(ctx, redirect)
		if err != nil {
			return err
		}
		clientID = id
		return s.Store.Update(false, func(st *store.State) error {
			if st.Settings.TelnyxOAuthClients == nil {
				st.Settings.TelnyxOAuthClients = map[string]string{}
			}
			// Make room by dropping one other address, not all of them.
			for len(st.Settings.TelnyxOAuthClients) >= 20 {
				drop := ""
				for k := range st.Settings.TelnyxOAuthClients {
					if k != redirect && (drop == "" || k < drop) {
						drop = k
					}
				}
				delete(st.Settings.TelnyxOAuthClients, drop)
			}
			st.Settings.TelnyxOAuthClients[redirect] = id
			return nil
		})
	}
	if clientID == "" {
		if err := register(); err != nil {
			s.telnyxFail(w, err)
			return
		}
	}
	authURL, err := s.Telnyx.Start(sess.ID, redirect, clientID, in.Return)
	if errors.Is(err, telnyxline.ErrClientUnknown) {
		// Telnyx forgot this box's client: make a new one.
		if err = register(); err == nil {
			authURL, err = s.Telnyx.Start(sess.ID, redirect, clientID, in.Return)
		}
	}
	if err != nil {
		s.telnyxFail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]string{"url": authURL})
}

// telnyxFail answers a failed Telnyx call in plain words (502).
func (s *Server) telnyxFail(w http.ResponseWriter, err error) {
	if store.IsValidation(err) {
		s.fail(w, err)
		return
	}
	msg := err.Error()
	if len(msg) > 300 || msg == "" {
		msg = "Telnyx didn't answer as expected"
	}
	jsonErr(w, http.StatusBadGateway, msg)
}

func telnyxBack(w http.ResponseWriter, r *http.Request, ret, result, why string) {
	if ret != "wizard" && ret != "move" {
		ret = "trunks"
	}
	loc := "/#/" + ret + "?telnyx=" + result
	if why != "" {
		loc += "&why=" + why
	}
	w.Header().Set("Location", loc)
	w.WriteHeader(http.StatusSeeOther)
}

func (s *Server) handleTelnyxCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	if e := q.Get("error"); e != "" {
		ret, _ := s.Telnyx.Abort(state, e)
		why := "failed"
		if e == "access_denied" {
			why = "denied"
		}
		telnyxBack(w, r, ret, "error", why)
		return
	}
	ctx, cancel := withTimeout(r, 20*time.Second)
	defer cancel()
	ret, err := s.Telnyx.Finish(ctx, state, q.Get("code"))
	if err != nil {
		why := "failed"
		if errors.Is(err, telnyxline.ErrBadState) {
			why = "state"
		}
		telnyxBack(w, r, ret, "error", why)
		return
	}
	telnyxBack(w, r, ret, "ok", "")
}

func (s *Server) handleTelnyxKey(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Key string `json:"key"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ctx, cancel := withTimeout(r, 20*time.Second)
	defer cancel()
	if err := s.Telnyx.UseKey(ctx, sess.ID, in.Key); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.auditTelnyx(s.clientIP(r), sess.ID, "Signed in to Telnyx with an API key", "", true)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTelnyxStatus(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	out := map[string]any{"signed_in": false, "by": "", "expires_at": nil, "can_signin": true, "signin_problem": ""}
	if _, ok := s.telnyxRedirect(r); !ok {
		out["can_signin"], out["signin_problem"] = false, needHTTPS
	}
	if _, exp, ok := s.Telnyx.Client(sess.ID); ok {
		out["signed_in"], out["by"], out["expires_at"] = true, s.Telnyx.SignedInBy(sess.ID), exp
	}
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleTelnyxSignout(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	s.Telnyx.Forget(sess.ID)
	s.auditTelnyx(s.clientIP(r), sess.ID, "Signed out of Telnyx", "", true)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// telnyxClient returns the session's Telnyx client, or answers 401.
func (s *Server) telnyxClient(w http.ResponseWriter, sess *auth.Session, what string) *telnyxline.Client {
	c, _, ok := s.Telnyx.Client(sess.ID)
	if !ok {
		jsonErr(w, http.StatusUnauthorized, "Sign in with Telnyx again to "+what)
		return nil
	}
	return c
}

// ---- making the line ----

func (s *Server) telnyxLineRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/telnyx/numbers", a(s.handleTelnyxNumbers))
	s.mux.HandleFunc("POST /api/telnyx/line", a(s.handleTelnyxLine))
	s.mux.HandleFunc("POST /api/trunks/{id}/telnyx/move", a(s.handleTelnyxMove))
	s.mux.HandleFunc("POST /api/trunks/{id}/telnyx/move-back", a(s.handleTelnyxMoveBack))
}

const (
	portalProfiles = "https://portal.telnyx.com/#/app/outbound-profiles"
	portalNumbers  = "https://portal.telnyx.com/#/app/numbers/my-numbers"
)

// telnyxProblem answers a failed Telnyx call: 401 when the sign-in has ended,
// else 502 with what was made so far.
func (s *Server) telnyxProblem(w http.ResponseWriter, sess *auth.Session, err error, what string, made []string) {
	if errors.Is(err, telnyxline.ErrUnauthorized) {
		s.Telnyx.Forget(sess.ID)
		jsonErr(w, http.StatusUnauthorized, "Sign in with Telnyx again to "+what)
		return
	}
	msg := err.Error()
	if len(msg) > 300 || msg == "" {
		msg = "Telnyx didn't answer as expected"
	}
	out := map[string]any{"error": msg}
	if len(made) > 0 {
		out["made"] = made
	}
	jsonOut(w, http.StatusBadGateway, out)
}

// ownedConnections is the set of Telnyx connection ids SipDeck made.
func ownedConnections(st *store.State) map[string]bool {
	m := map[string]bool{}
	for _, t := range st.Trunks {
		if t.TelnyxConnectionID != "" {
			m[t.TelnyxConnectionID] = true
		}
	}
	return m
}

type numberView struct {
	telnyxline.Number
	Pretty        string `json:"pretty"`
	UsedBySipDeck bool   `json:"used_by_sipdeck"`
}

func (s *Server) handleTelnyxNumbers(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	c := s.telnyxClient(w, sess, "see your numbers")
	if c == nil {
		return
	}
	ctx, cancel := withTimeout(r, 40*time.Second)
	defer cancel()
	nums, err := c.Numbers(ctx)
	if err != nil {
		s.telnyxProblem(w, sess, err, "see your numbers", nil)
		return
	}
	profiles, err := c.Profiles(ctx)
	if err != nil {
		s.telnyxProblem(w, sess, err, "see your numbers", nil)
		return
	}
	own := map[string]bool{}
	s.Store.Read(func(st *store.State) { own = ownedConnections(st) })
	views := make([]numberView, 0, len(nums))
	for _, n := range nums {
		views = append(views, numberView{Number: n, Pretty: telnyxline.ShowNumber(n.E164), UsedBySipDeck: n.ConnectionID != "" && own[n.ConnectionID]})
	}
	jsonOut(w, http.StatusOK, map[string]any{"numbers": views, "profiles": profiles, "numbers_url": portalNumbers})
}

func findNumber(nums []telnyxline.Number, id string) *telnyxline.Number {
	for i := range nums {
		if nums[i].ID == id {
			return &nums[i]
		}
	}
	return nil
}

// lineHasRoutes says whether the trunk already has outgoing rules.
func lineHasRoutes(st *store.State, trunkID string) bool {
	for _, o := range st.OutboundRoutes {
		for _, id := range o.Trunks {
			if id == trunkID {
				return true
			}
		}
	}
	return false
}

func has911Route(st *store.State) bool {
	for _, o := range st.OutboundRoutes {
		for _, p := range o.Patterns {
			if p == "911" {
				return true
			}
		}
	}
	return false
}

// pendingConn is a connection made at Telnyx whose line wasn't saved yet.
// It stays in memory so a retry reuses it instead of making another.
type pendingConn struct{ id, user, pass string }

func (s *Server) pendingGet(id string) (pendingConn, bool) {
	s.telnyxPendMu.Lock()
	defer s.telnyxPendMu.Unlock()
	pc, ok := s.telnyxPending[id]
	return pc, ok
}

func (s *Server) pendingPut(id string, pc pendingConn) {
	s.telnyxPendMu.Lock()
	defer s.telnyxPendMu.Unlock()
	if s.telnyxPending == nil {
		s.telnyxPending = map[string]pendingConn{}
	}
	s.telnyxPending[id] = pc
}

func (s *Server) pendingDrop(id string) {
	s.telnyxPendMu.Lock()
	defer s.telnyxPendMu.Unlock()
	delete(s.telnyxPending, id)
}

func (s *Server) handleTelnyxLine(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		NumberID  string   `json:"number_id"`
		ProfileID string   `json:"profile_id"`
		Ring      []string `json:"ring"`
		Confirm   bool     `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	c := s.telnyxClient(w, sess, "set up your line")
	if c == nil {
		return
	}
	if in.Confirm { // one change at a time on this box
		s.telnyxMu.Lock()
		defer s.telnyxMu.Unlock()
	}
	ctx, cancel := withTimeout(r, 90*time.Second)
	defer cancel()
	const what = "set up your line"
	nums, err := c.Numbers(ctx)
	if err != nil {
		s.telnyxProblem(w, sess, err, what, nil)
		return
	}
	num := findNumber(nums, in.NumberID)
	if num == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "Pick one of the numbers on your Telnyx account")
		return
	}
	// A line SipDeck already saved for this number, and bad requests, before anything changes.
	var ex *store.Trunk
	var checkErr error
	s.Store.Read(func(st *store.State) {
		for i := range st.Trunks {
			if t := st.Trunks[i]; t.Kind == "telnyx" && t.TelnyxConnectionID != "" && t.TelnyxNumberID == num.ID {
				ex = &t
			}
		}
		if len(in.Ring) > 0 && (ex == nil || !lineHasRoutes(st, ex.ID)) {
			checkErr = checkRing(st, in.Ring)
		}
	})
	if checkErr != nil {
		s.fail(w, checkErr)
		return
	}
	reuse := false
	var have pendingConn // the connection to reuse, if any
	if ex != nil {
		have = pendingConn{ex.TelnyxConnectionID, ex.Username, ex.Secret}
	} else if pc, ok := s.pendingGet(num.ID); ok {
		have = pc // made earlier, but the line was never saved
	}
	if have.id != "" {
		if reuse, err = c.ConnectionExists(ctx, have.id); err != nil {
			s.telnyxProblem(w, sess, err, what, nil)
			return
		}
		if !reuse {
			s.pendingDrop(num.ID)
		}
	}

	// Which outgoing-call profile the new connection gets.
	profileID, connName := "", ""
	if !reuse {
		if num.ConnectionID != "" {
			if profileID, err = c.ConnectionProfile(ctx, num.ConnectionID); err != nil {
				s.telnyxProblem(w, sess, err, what, nil)
				return
			}
		}
		if profileID == "" {
			profiles, err := c.Profiles(ctx)
			if err != nil {
				s.telnyxProblem(w, sess, err, what, nil)
				return
			}
			switch {
			case in.ProfileID != "":
				for _, p := range profiles {
					if p.ID == in.ProfileID {
						profileID = p.ID
					}
				}
				if profileID == "" {
					jsonOut(w, http.StatusUnprocessableEntity, map[string]any{"error": "Pick one of your outbound voice profiles", "need": "profile", "profiles": profiles})
					return
				}
			case len(profiles) == 1:
				profileID = profiles[0].ID
			case len(profiles) == 0:
				jsonOut(w, http.StatusUnprocessableEntity, map[string]any{"error": "Add an outbound voice profile in Telnyx first", "url": portalProfiles})
				return
			default:
				jsonOut(w, http.StatusUnprocessableEntity, map[string]any{"error": "Which outbound voice profile should the line use?", "need": "profile", "profiles": profiles})
				return
			}
		}
		if connName, err = telnyxline.ConnectionName(ctx, c); err != nil {
			s.telnyxProblem(w, sess, err, what, nil)
			return
		}
	}
	pretty := telnyxline.ShowNumber(num.E164)
	// A number still pointing at a connection SipDeck made that is gone counts as unused.
	free := num.ConnectionID == "" || (ex != nil && !reuse && num.ConnectionID == ex.TelnyxConnectionID)

	if !in.Confirm {
		var plan []string
		if reuse {
			plan = append(plan, "Use the connection SipDeck made in Telnyx earlier")
		} else {
			plan = append(plan, "Create a connection “"+connName+"” in Telnyx, with its own user name and password")
		}
		if ex == nil {
			plan = append(plan, "Add a phone line for "+pretty+" in SipDeck, with 911 and outgoing call rules")
		}
		switch {
		case free:
			plan = append(plan, "Connect "+pretty+" to that connection")
		case reuse && num.ConnectionID == ex.TelnyxConnectionID:
		default:
			plan = append(plan, "Leave "+pretty+" with “"+num.ConnectionName+"” for now. It only moves when you press Move my number to SipDeck")
		}
		jsonOut(w, http.StatusOK, map[string]any{"plan": plan})
		return
	}

	made := []string{}
	ip := s.clientIP(r)
	var connID, user, pass string
	if reuse {
		connID, user, pass = have.id, have.user, have.pass
	} else {
		user, pass = telnyxline.NewCredentials()
		if connID, err = c.CreateConnection(ctx, connName, user, pass, profileID); err != nil {
			s.telnyxProblem(w, sess, err, what, made)
			return
		}
		s.pendingPut(num.ID, pendingConn{connID, user, pass}) // kept until the line is saved
		made = append(made, "Created connection “"+connName+"” in Telnyx")
		s.auditTelnyx(ip, sess.ID, "Created connection in Telnyx", connName, true)
	}

	// Save the line straight away, so a retry reuses the connection.
	trunkName := "Telnyx " + telnyxline.PrettyNumber(num.E164)
	var trunkID string
	err = s.Store.Update(true, func(st *store.State) error {
		if ex != nil {
			for i := range st.Trunks {
				if st.Trunks[i].ID == ex.ID {
					t := &st.Trunks[i]
					t.TelnyxConnectionID, t.Username, t.Secret = connID, user, pass
					trunkID = t.ID
				}
			}
			if trunkID != "" {
				return nil
			}
		}
		t := store.Trunk{ID: store.NewID(), Name: trunkName, Kind: "telnyx", Host: "sip.telnyx.com", Port: 5060, Transport: "udp",
			Username: user, Secret: pass, Register: true, E164: true, CallerIDNum: strings.TrimPrefix(num.E164, "+"),
			Codecs: []string{"ulaw", "g722"}, Enabled: true,
			TelnyxConnectionID: connID, TelnyxNumberID: num.ID, TelnyxNumber: num.E164}
		st.Trunks = append(st.Trunks, t)
		trunkID = t.ID
		return nil
	})
	if err != nil {
		if store.IsValidation(err) {
			err = errors.New(err.Error())
		} else {
			s.Log.Error("saving the Telnyx line failed", "err", err)
			err = errors.New("SipDeck couldn't save the line")
		}
		s.telnyxProblem(w, sess, err, what, made)
		return
	}
	s.pendingDrop(num.ID)
	if ex == nil {
		made = append(made, "Added the phone line “"+trunkName+"”")
	}

	// Outgoing and incoming rules, once.
	err = s.Store.Update(true, func(st *store.State) error {
		if lineHasRoutes(st, trunkID) {
			return nil
		}
		if len(in.Ring) > 0 {
			if err := checkRing(st, in.Ring); err != nil {
				return err
			}
			addLineRoutes(st, trunkID, in.Ring)
			made = append(made, "Added 911, outgoing and incoming call rules")
		} else if !has911Route(st) {
			addOutboundRoutes(st, trunkID)
			made = append(made, "Added 911 and outgoing call rules")
		}
		return nil
	})
	if err != nil {
		if !store.IsValidation(err) {
			s.Log.Error("saving the call rules failed", "err", err)
			err = errors.New("SipDeck couldn't save the call rules")
		}
		s.telnyxProblem(w, sess, err, what, made)
		return
	}

	// A number nobody uses is connected now; one in use stays put.
	moved := false
	if free {
		if err := c.SetNumberConnection(ctx, num.ID, connID); err != nil {
			s.telnyxProblem(w, sess, err, what, made)
			return
		}
		moved = true
		made = append(made, "Connected "+pretty+" to SipDeck")
		s.auditTelnyx(ip, sess.ID, "Connected number in Telnyx", pretty, true)
		if err := s.Store.Update(false, func(st *store.State) error {
			for i := range st.Trunks {
				if st.Trunks[i].ID == trunkID {
					st.Trunks[i].TelnyxMoved = true
				}
			}
			return nil
		}); err != nil {
			s.telnyxProblem(w, sess, errors.New("SipDeck couldn't save that the number is connected"), what, made)
			return
		}
	}
	if num.ConnectionID == connID {
		moved = true // it was already on SipDeck's connection
	}
	jsonOut(w, http.StatusOK, map[string]any{"made": made, "trunk_id": trunkID, "moved": moved})
}

// telnyxTrunk finds the line a move is about and the number it holds.
func (s *Server) telnyxTrunk(w http.ResponseWriter, r *http.Request) (store.Trunk, bool) {
	var t store.Trunk
	found := false
	s.Store.Read(func(st *store.State) {
		for _, x := range st.Trunks {
			if x.ID == r.PathValue("id") {
				t, found = x, true
			}
		}
	})
	if !found {
		jsonErr(w, http.StatusNotFound, "not found")
		return t, false
	}
	if t.Kind != "telnyx" || t.TelnyxConnectionID == "" || t.TelnyxNumberID == "" {
		jsonErr(w, http.StatusConflict, "SipDeck didn't make this line by signing in to Telnyx, so it won't change its number there")
		return t, false
	}
	return t, true
}

func (s *Server) setTrunkMove(id string, f func(t *store.Trunk)) error {
	return s.Store.Update(false, func(st *store.State) error {
		for i := range st.Trunks {
			if st.Trunks[i].ID == id {
				f(&st.Trunks[i])
			}
		}
		return nil
	})
}

func (s *Server) handleTelnyxMove(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	const what = "move your number"
	c := s.telnyxClient(w, sess, what)
	if c == nil {
		return
	}
	if in.Confirm {
		s.telnyxMu.Lock()
		defer s.telnyxMu.Unlock()
	}
	t, ok := s.telnyxTrunk(w, r)
	if !ok {
		return
	}
	ctx, cancel := withTimeout(r, 40*time.Second)
	defer cancel()
	nums, err := c.Numbers(ctx)
	if err != nil {
		s.telnyxProblem(w, sess, err, what, nil)
		return
	}
	num := findNumber(nums, t.TelnyxNumberID)
	if num == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "That number isn't on this Telnyx account any more")
		return
	}
	pretty := telnyxline.ShowNumber(num.E164)
	if num.ConnectionID == t.TelnyxConnectionID && (t.TelnyxMoved || t.TelnyxPrevConnectionID == "") {
		jsonErr(w, http.StatusConflict, pretty+" already uses SipDeck's connection")
		return
	}
	if !in.Confirm {
		from := "no connection"
		if num.ConnectionName != "" {
			from = "“" + num.ConnectionName + "”"
		}
		jsonOut(w, http.StatusOK, map[string]any{"plan": []string{
			"Change " + pretty + " in Telnyx from " + from + " to SipDeck’s connection. Nothing else changes",
			"SipDeck remembers where it was, so Move it back undoes this"}})
		return
	}
	if num.ConnectionID != t.TelnyxConnectionID {
		// Remember where it was before changing anything.
		if err := s.setTrunkMove(t.ID, func(x *store.Trunk) { x.TelnyxPrevConnectionID = num.ConnectionID }); err != nil {
			s.telnyxProblem(w, sess, errors.New("SipDeck couldn't save where the number was"), what, nil)
			return
		}
		if err := c.SetNumberConnection(ctx, num.ID, t.TelnyxConnectionID); err != nil {
			// Never forget where it was. If Telnyx applied it anyway (a timeout,
			// say), the number's real connection decides.
			if !s.numberIsOn(c, num.ID, t.TelnyxConnectionID) {
				s.telnyxProblem(w, sess, err, what, nil)
				return
			}
		}
	}
	if err := s.setTrunkMove(t.ID, func(x *store.Trunk) { x.TelnyxMoved = true }); err != nil {
		s.telnyxProblem(w, sess, errors.New("SipDeck couldn't save that the number moved"), what, nil)
		return
	}
	s.auditTelnyx(s.clientIP(r), sess.ID, "Moved number to SipDeck in Telnyx", pretty, true)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "moved": true})
}

func (s *Server) handleTelnyxMoveBack(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Confirm bool `json:"confirm"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	const what = "move your number back"
	c := s.telnyxClient(w, sess, what)
	if c == nil {
		return
	}
	if in.Confirm {
		s.telnyxMu.Lock()
		defer s.telnyxMu.Unlock()
	}
	t, ok := s.telnyxTrunk(w, r)
	if !ok {
		return
	}
	if !t.TelnyxMoved || t.TelnyxPrevConnectionID == "" {
		jsonErr(w, http.StatusConflict, "SipDeck didn't move this number, so there is nothing to move back")
		return
	}
	ctx, cancel := withTimeout(r, 40*time.Second)
	defer cancel()
	nums, err := c.Numbers(ctx)
	if err != nil {
		s.telnyxProblem(w, sess, err, what, nil)
		return
	}
	num := findNumber(nums, t.TelnyxNumberID)
	if num == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "That number isn't on this Telnyx account any more")
		return
	}
	pretty := telnyxline.ShowNumber(num.E164)
	if num.ConnectionID != t.TelnyxConnectionID {
		jsonErr(w, http.StatusConflict, pretty+" isn't on SipDeck's connection any more, so SipDeck left it alone")
		return
	}
	if !in.Confirm {
		jsonOut(w, http.StatusOK, map[string]any{"plan": []string{
			"Change " + pretty + " in Telnyx back to the connection it used before. Nothing else changes"}})
		return
	}
	if err := c.SetNumberConnection(ctx, num.ID, t.TelnyxPrevConnectionID); err != nil {
		if !s.numberIsOn(c, num.ID, t.TelnyxPrevConnectionID) {
			s.telnyxProblem(w, sess, err, what, nil)
			return
		}
	}
	if err := s.setTrunkMove(t.ID, func(x *store.Trunk) { x.TelnyxMoved, x.TelnyxPrevConnectionID = false, "" }); err != nil {
		s.telnyxProblem(w, sess, errors.New("SipDeck couldn't save that the number moved back"), what, nil)
		return
	}
	s.auditTelnyx(s.clientIP(r), sess.ID, "Moved number back in Telnyx", pretty, true)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "moved": false})
}

// numberIsOn re-reads a number after a failed change and says whether it is
// on the given connection after all.
func (s *Server) numberIsOn(c *telnyxline.Client, numberID, connID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	nums, err := c.Numbers(ctx)
	if err != nil {
		return false
	}
	n := findNumber(nums, numberID)
	return n != nil && n.ConnectionID == connID
}
