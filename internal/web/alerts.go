package web

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Per-person alerts: what tells them, how, and when to stay quiet.
func (s *Server) alertRoutes() {
	a := s.authed
	s.mux.HandleFunc("PUT /api/extensions/{id}/alerts", a(s.handleAlertsSave))
	s.mux.HandleFunc("POST /api/extensions/{id}/alerts/test", a(s.handleAlertsTest))
}

// pruneAlerts drops channels a person no longer has set up (a cell number or
// e-mail address was cleared), so editing someone never fails over them.
func pruneAlerts(e *store.Extension) {
	for i := range e.Alerts.Rules {
		var via []string
		for _, c := range e.Alerts.Rules[i].Via {
			if (c == "text" && e.Cell == "") || (c == "email" && e.Email == "") || (c == "ha" && e.Alerts.HANotify == "") {
				continue
			}
			via = append(via, c)
		}
		e.Alerts.Rules[i].Via = via
	}
}

func (s *Server) handleAlertsSave(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	var in store.PersonAlerts
	if !readJSON(w, r, &in) {
		return
	}
	in.HANotify = strings.TrimSpace(in.HANotify)
	var rules []store.AlertRule
	for _, rl := range in.Rules {
		if len(rl.Via) > 0 { // a row with nothing ticked isn't a rule
			rules = append(rules, rl)
		}
	}
	in.Rules = rules
	if !in.QuietOn {
		// Quiet hours are off: a half-typed time must not stop the save.
		_, e1 := time.Parse("15:04", in.QuietFrom)
		_, e2 := time.Parse("15:04", in.QuietTo)
		if e1 != nil || e2 != nil {
			in.QuietFrom, in.QuietTo = "", ""
		}
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Extensions {
			if st.Extensions[i].ID == id {
				st.Extensions[i].Alerts = in
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

var personAlertTestMu sync.Mutex
var personAlertTestLast time.Time

func (s *Server) handleAlertsTest(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	id := r.PathValue("id")
	if s.Alerts == nil {
		jsonErr(w, http.StatusUnprocessableEntity, "Alerts aren't available.")
		return
	}
	personAlertTestMu.Lock()
	if time.Since(personAlertTestLast) < 3*time.Second {
		personAlertTestMu.Unlock()
		jsonErr(w, http.StatusTooManyRequests, "Wait a few seconds before sending another test.")
		return
	}
	personAlertTestLast = time.Now()
	personAlertTestMu.Unlock()
	ctx, cancel := withTimeout(r, 40*time.Second)
	defer cancel()
	jsonOut(w, http.StatusOK, map[string]any{"results": s.Alerts.Test(ctx, id)})
}
