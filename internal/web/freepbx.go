package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/freepbx"
	"github.com/gorick1/Sip/internal/store"
)

// Moving from FreePBX. A backup file is read while it uploads. What it holds
// (it has phone line passwords and voicemail PINs) is kept in memory only,
// for the admin session that uploaded it, and forgotten when it is brought
// over, dropped, the person signs out, or 24 hours pass.

const fpHoldFor = 24 * time.Hour

// fpUploadTime is the longest one upload may take.
const fpUploadTime = 45 * time.Minute

// limitSeen notes when the body hit its size limit, which Read would report as a damaged file.
type limitSeen struct {
	r      io.Reader
	tooBig bool
}

func (l *limitSeen) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		l.tooBig = true
	}
	return n, err
}

type fpHeld struct {
	found *freepbx.Found
	at    time.Time
}

func (s *Server) freepbxRoutes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/move/freepbx/upload", a(s.handleFPUpload))
	s.mux.HandleFunc("GET /api/move/freepbx/plan", a(s.handleFPPlanGet))
	s.mux.HandleFunc("POST /api/move/freepbx/plan", a(s.handleFPPlan))
	s.mux.HandleFunc("POST /api/move/freepbx/apply", a(s.handleFPApply))
	s.mux.HandleFunc("POST /api/move/freepbx/drop", a(s.handleFPDrop))
	s.mux.HandleFunc("GET /api/move", a(s.handleMoveGet))
	s.mux.HandleFunc("POST /api/move", a(s.handleMovePost))
	// A sign-out forgets the backup too.
	prev := s.sessions.OnEnd
	s.sessions.OnEnd = func(id string) {
		if prev != nil {
			prev(id)
		}
		s.fpForget(id)
	}
}

func (s *Server) fpForget(sessionID string) {
	s.fpMu.Lock()
	delete(s.fp, sessionID)
	s.fpMu.Unlock()
}

func (s *Server) fpGet(sessionID string) *fpHeld {
	s.fpMu.Lock()
	defer s.fpMu.Unlock()
	h := s.fp[sessionID]
	if h != nil && time.Since(h.at) > s.fpTTLOrDefault() {
		delete(s.fp, sessionID)
		return nil
	}
	return h
}

func (s *Server) fpTTLOrDefault() time.Duration {
	if s.fpTTL > 0 {
		return s.fpTTL
	}
	return fpHoldFor
}

func (s *Server) fpPut(sessionID string, f *freepbx.Found) {
	s.fpMu.Lock()
	if s.fp == nil {
		s.fp = map[string]*fpHeld{}
	}
	s.fp[sessionID] = &fpHeld{found: f, at: time.Now()}
	s.fpMu.Unlock()
	// The 24 hours are counted by a timer, not only when the backup is next looked up.
	s.fpOnce.Do(func() {
		every := s.fpEvery
		if every <= 0 {
			every = time.Minute
		}
		go func() {
			for range time.Tick(every) {
				s.fpSweep()
			}
		}()
	})
}

func (s *Server) fpSweep() {
	s.fpMu.Lock()
	defer s.fpMu.Unlock()
	ttl := s.fpTTLOrDefault()
	for k, h := range s.fp {
		if time.Since(h.at) > ttl {
			delete(s.fp, k)
		}
	}
}

// auditMove writes one line to the activity log: never a password or PIN.
func (s *Server) auditMove(r *http.Request, sess *auth.Session, action, target string, ok bool, detail string) {
	if s.Audit == nil {
		return
	}
	s.Audit.Add(audit.Entry{User: sess.Username, IP: s.clientIP(r), Action: action, Target: target, Kind: "change", OK: ok, Detail: detail})
}

func countFound(f *freepbx.Found) int {
	return len(f.Users) + len(f.SharedBoxes) + len(f.RingGroups) + len(f.PageGroups) + len(f.Features) + len(f.DIDs) +
		len(f.Routes) + len(f.Trunks) + len(f.Contacts)
}

func (s *Server) fpPlan(f *freepbx.Found, ch freepbx.Choices) *freepbx.Plan {
	var p *freepbx.Plan
	s.Store.Read(func(st *store.State) { p = freepbx.BuildPlan(f, st, ch) })
	return p
}

func (s *Server) handleFPUpload(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.adminAllowed(r) {
		jsonErr(w, http.StatusForbidden, "forbidden")
		return
	}
	// A big file over a slow link can take longer than the server's usual limit.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(fpUploadTime))
	_ = rc.SetWriteDeadline(time.Now().Add(fpUploadTime))
	if r.ContentLength > freepbx.UploadLimit {
		w.Header().Set("Connection", "close")
		jsonErr(w, http.StatusRequestEntityTooLarge, "The file is bigger than 2 GiB, which SipDeck won't read.")
		return
	}
	select {
	case s.uploadSem <- struct{}{}:
		// Released with defer so a panic can't keep the slot; and early, below, once reading is over.
	default:
		jsonErr(w, http.StatusTooManyRequests, "another upload is being processed; try again shortly")
		return
	}
	body := &limitSeen{r: http.MaxBytesReader(w, r.Body, freepbx.UploadLimit)}
	f, err := func() (*freepbx.Found, error) {
		defer func() { <-s.uploadSem }() // the slot is free as soon as the reading is over
		f, err := freepbx.Read(body)
		if err == nil {
			// Whatever small tail the reader left is drained so the connection ends cleanly.
			_, _ = io.CopyN(io.Discard, body, 1<<20)
		}
		return f, err
	}()
	if body.tooBig || err != nil {
		// Stop here: nothing more of the body is read, and the connection closes.
		w.Header().Set("Connection", "close")
	}
	if body.tooBig {
		s.auditMove(r, sess, "Read a FreePBX backup", "", false, "bigger than 2 GiB")
		jsonErr(w, http.StatusRequestEntityTooLarge, "The file is bigger than 2 GiB, which SipDeck won't read.")
		return
	}
	if err != nil {
		s.auditMove(r, sess, "Read a FreePBX backup", "", false, err.Error())
		msg := err.Error()
		jsonErr(w, http.StatusUnprocessableEntity, strings.ToUpper(msg[:1])+msg[1:])
		return
	}
	s.fpPut(sess.ID, f)
	if !s.sessions.Alive(sess.ID) { // signed out while the file was being read
		s.fpForget(sess.ID)
		jsonErr(w, http.StatusUnauthorized, "You were signed out while the file was being read. Sign in and upload it again.")
		return
	}
	label := "FreePBX backup"
	if f.Version != "" {
		label = "FreePBX " + f.Version + " backup"
	}
	s.auditMove(r, sess, "Read a "+label+" ("+strconv.Itoa(countFound(f))+" items)", "", true, "")
	jsonOut(w, http.StatusOK, map[string]any{"held": true, "plan": s.fpPlan(f, freepbx.Choices{})})
}

func (s *Server) handleFPPlanGet(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	h := s.fpGet(sess.ID)
	if h == nil {
		jsonOut(w, http.StatusOK, map[string]any{"held": false})
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"held": true, "plan": s.fpPlan(h.found, freepbx.Choices{})})
}

type fpChoices struct {
	Choices freepbx.Choices `json:"choices"`
	// Ticked is the items the person saw ticked. When it is sent and the
	// list is not the same now, nothing is brought over.
	Ticked *[]string `json:"ticked"`
}

var errListChanged = errors.New("The list changed since you checked it. Look at it again, then bring it over.")

func (s *Server) handleFPPlan(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in fpChoices
	if !readJSON(w, r, &in) {
		return
	}
	h := s.fpGet(sess.ID)
	if h == nil {
		jsonErr(w, http.StatusNotFound, "That backup is no longer here. Upload it again.")
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"held": true, "plan": s.fpPlan(h.found, in.Choices)})
}

func (s *Server) handleFPApply(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in fpChoices
	if !readJSON(w, r, &in) {
		return
	}
	h := s.fpGet(sess.ID)
	if h == nil {
		jsonErr(w, http.StatusNotFound, "That backup is no longer here. Upload it again.")
		return
	}
	added := 0
	err := s.Store.Update(true, func(st *store.State) error {
		if in.Ticked != nil && !sameSet(*in.Ticked, freepbx.TickedIDs(freepbx.BuildPlan(h.found, st, in.Choices))) {
			return errListChanged
		}
		n, err := freepbx.Apply(st, h.found, in.Choices)
		if err != nil {
			return err
		}
		added = n
		ensureMove(st)
		st.Move.Done["check"] = time.Now().UTC()
		return nil
	})
	if err != nil {
		if errors.Is(err, errListChanged) {
			jsonErr(w, http.StatusConflict, err.Error())
			return
		}
		if store.IsValidation(err) {
			s.auditMove(r, sess, "Brought over a FreePBX backup", "", false, err.Error())
			jsonErr(w, http.StatusUnprocessableEntity, "Nothing was brought over. "+err.Error())
			return
		}
		s.fail(w, err)
		return
	}
	s.fpForget(sess.ID)
	s.auditMove(r, sess, "Brought over "+strconv.Itoa(added)+" items from FreePBX", "", true, "")
	jsonOut(w, http.StatusOK, map[string]any{"added": added})
}

func (s *Server) handleFPDrop(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	had := s.fpGet(sess.ID) != nil
	s.fpForget(sess.ID)
	if had {
		s.auditMove(r, sess, "Dropped a FreePBX backup", "", true, "")
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- the move itself ----

func ensureMove(st *store.State) {
	if st.Move == nil {
		st.Move = &store.Move{From: "freepbx", StartedAt: time.Now().UTC()}
	}
	if st.Move.Done == nil {
		st.Move.Done = map[string]time.Time{}
	}
}

var moveTitles = map[string]string{"backup": "Get your backup", "check": "Check what comes over", "line": "Connect your phone line",
	"phones": "Move your phones", "number": "Move your number", "finished": "Finished"}

type moveStep struct {
	Key    string     `json:"key"`
	Title  string     `json:"title"`
	Status string     `json:"status"` // done|next|waiting
	At     *time.Time `json:"at,omitempty"`
}

// moveSteps works out each step's state. Some come from what's in SipDeck: a
// line counts as connected only when one is switched on and has its password.
func moveSteps(st *store.State, held bool) ([]moveStep, string) {
	m := st.Move
	done := func(k string) (bool, *time.Time) {
		if t, ok := m.Done[k]; ok {
			return true, &t
		}
		return false, nil
	}
	has := map[string]bool{}
	var at = map[string]*time.Time{}
	for _, k := range store.MoveSteps {
		has[k], at[k] = done(k)
	}
	has["backup"] = has["backup"] || has["check"] || held
	for _, t := range st.Trunks {
		if t.Enabled && t.Secret != "" && (t.Kind == "telnyx" || t.Kind == "generic") {
			has["line"] = true
		}
		if t.TelnyxMoved {
			has["number"] = true
		}
	}
	var out []moveStep
	next := ""
	for _, k := range store.MoveSteps {
		stp := moveStep{Key: k, Title: moveTitles[k], At: at[k]}
		switch {
		case has[k]:
			stp.Status = "done"
		case next == "":
			next, stp.Status = k, "next"
		default:
			stp.Status = "waiting"
		}
		out = append(out, stp)
	}
	return out, next
}

func (s *Server) handleMoveGet(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	held := s.fpGet(sess.ID) != nil
	out := map[string]any{"held": held, "moving": false}
	s.Store.Read(func(st *store.State) {
		if st.Move == nil {
			return
		}
		steps, next := moveSteps(st, held)
		type line struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Kind         string `json:"kind"`
			Enabled      bool   `json:"enabled"`
			HasSecret    bool   `json:"has_secret"`
			TelnyxLine   bool   `json:"telnyx_line"`
			TelnyxMoved  bool   `json:"telnyx_moved"`
			TelnyxNumber string `json:"telnyx_number,omitempty"`
		}
		lines := []line{}
		for _, t := range st.Trunks {
			if t.AssistantID != "" || (t.Kind != "telnyx" && t.Kind != "generic") {
				continue
			}
			lines = append(lines, line{ID: t.ID, Name: t.Name, Kind: t.Kind, Enabled: t.Enabled, HasSecret: t.Secret != "",
				TelnyxLine: t.TelnyxConnectionID != "", TelnyxMoved: t.TelnyxMoved, TelnyxNumber: t.TelnyxNumber})
		}
		finished := false
		if _, ok := st.Move.Done["finished"]; ok {
			finished = true
		}
		out["moving"] = true
		out["from"] = st.Move.From
		out["hidden"] = st.Move.Hidden
		out["finished"] = finished
		out["card"] = !st.Move.Hidden && !finished
		out["steps"] = steps
		out["next"] = next
		out["lines"] = lines
		out["tested_versions"] = []string{}
	})
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleMovePost(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Action  string `json:"action"`
		Step    string `json:"step"`
		TrunkID string `json:"trunk_id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	log := func(action, target string) { s.auditMove(r, sess, action, target, true, "") }
	switch in.Action {
	case "start":
		err := s.Store.Update(false, func(st *store.State) error {
			ensureMove(st)
			st.Move.Hidden = false
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		log("Started moving from FreePBX", "")
	case "stop":
		err := s.Store.Update(false, func(st *store.State) error {
			if st.Move != nil {
				st.Move.Hidden = true
			}
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		log("Stopped moving from FreePBX", "")
	case "step-done":
		if in.Step != "phones" && in.Step != "number" && in.Step != "finished" {
			jsonErr(w, http.StatusUnprocessableEntity, "That step is marked done by SipDeck itself.")
			return
		}
		err := s.Store.Update(false, func(st *store.State) error {
			ensureMove(st)
			st.Move.Done[in.Step] = time.Now().UTC()
			return nil
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		log("Marked a FreePBX move step done", moveTitles[in.Step])
	case "turn-on-line":
		name := ""
		err := s.Store.Update(true, func(st *store.State) error {
			for i := range st.Trunks {
				t := &st.Trunks[i]
				if t.ID != in.TrunkID || t.AssistantID != "" {
					continue
				}
				if t.Username != "" && t.Secret == "" {
					return &store.ValidationError{Msg: t.Name + " needs its password first. Add it under Connections."}
				}
				t.Enabled = true
				name = t.Name
				return nil
			}
			return errNotFound
		})
		if err != nil {
			s.fail(w, err)
			return
		}
		log("Turned on a phone line (moving from FreePBX)", name)
	default:
		jsonErr(w, http.StatusUnprocessableEntity, "Say what to do: start, stop, step-done or turn-on-line.")
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func sameSet(a, b []string) bool {
	m := map[string]int{}
	for _, x := range a {
		m[x]++
	}
	for _, x := range b {
		m[x]--
	}
	for _, n := range m {
		if n != 0 {
			return false
		}
	}
	return true
}
