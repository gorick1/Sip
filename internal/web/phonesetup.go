package web

import (
	"errors"
	"net"
	"net/http"
	"strings"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/phonesetup"
	"github.com/gorick1/Sip/internal/store"
)

func (s *Server) phoneSetupRoutes() {
	a := s.authed
	if s.PhoneSetup != nil && s.PhoneSetup.OnApply == nil {
		s.PhoneSetup.OnApply = func() { s.saveVersion("phone setup", "Set up a phone", nil) }
	}
	s.mux.HandleFunc("POST /api/phone-setup", a(s.handlePhoneSetupStart))
	s.mux.HandleFunc("GET /api/phone-setup", a(s.handlePhoneSetupList))
	s.mux.HandleFunc("GET /api/phone-setup/check", a(s.handlePhoneSetupCheck))
	s.mux.HandleFunc("GET /api/phone-setup/router", a(s.handlePhoneSetupRouter))
	s.mux.HandleFunc("GET /api/phone-setup/{id}", a(s.handlePhoneSetupGet))
	s.mux.HandleFunc("POST /api/phone-setup/{id}/retry", a(s.handlePhoneSetupRetry))
	s.mux.HandleFunc("GET /api/phones/{id}/saved", a(s.handlePhoneSaved))
	s.mux.HandleFunc("POST /api/phones/{id}/put-back", a(s.handlePhonePutBack))
	s.mux.HandleFunc("POST /api/phone-admin/forget", a(s.handlePhoneAdminForget))
}

// setupErr turns a setup manager error into a plain answer.
func (s *Server) setupErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, phonesetup.ErrBusy):
		jsonErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, phonesetup.ErrNotFound):
		jsonErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, phonesetup.ErrAlreadyTried), errors.Is(err, phonesetup.ErrNeedPassword),
		errors.Is(err, phonesetup.ErrNotRetryable), errors.Is(err, phonesetup.ErrNoSavedCopy):
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, phonesetup.ErrNeedLinePassword):
		jsonOut(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "need": "line-password"})
	default:
		s.fail(w, err)
	}
}

func (s *Server) setupReady(w http.ResponseWriter) bool {
	if s.PhoneSetup == nil {
		jsonErr(w, http.StatusServiceUnavailable, "Phone setup isn't available.")
		return false
	}
	return true
}

func (s *Server) handlePhoneSetupStart(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	var in struct {
		DiscoveredID string `json:"discovered_id"`
		PhoneID      string `json:"phone_id"`
		ExtensionID  string `json:"extension_id"`
		KeepButtons  bool   `json:"keep_buttons"`
		Password     string `json:"password"`
		ApplyOthers  bool   `json:"apply_others"`
		Reset        bool   `json:"reset"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, err := s.PhoneSetup.Start(phonesetup.Request{DiscoveredID: in.DiscoveredID, PhoneID: in.PhoneID, ExtensionID: in.ExtensionID,
		KeepButtons: in.KeepButtons, Password: in.Password, ApplyOthers: in.ApplyOthers, Reset: in.Reset})
	if err != nil {
		s.setupErr(w, err)
		return
	}
	jsonOut(w, http.StatusCreated, s.PhoneSetup.Get(id))
}

func (s *Server) handlePhoneSetupList(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	jsonOut(w, http.StatusOK, s.PhoneSetup.List())
}

func (s *Server) handlePhoneSetupGet(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	j := s.PhoneSetup.Get(r.PathValue("id"))
	if j.ID == "" {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	jsonOut(w, http.StatusOK, j)
}

func (s *Server) handlePhoneSetupRetry(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	var in struct {
		Password string `json:"password"`
		GoAhead  bool   `json:"go_ahead"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	var err error
	if in.GoAhead {
		err = s.PhoneSetup.GoAhead(id)
	} else {
		err = s.PhoneSetup.Retry(id, in.Password)
	}
	if err != nil {
		s.setupErr(w, err)
		return
	}
	jsonOut(w, http.StatusOK, s.PhoneSetup.Get(id))
}

// handlePhoneSetupCheck is what the card says before it starts.
func (s *Server) handlePhoneSetupCheck(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	c := s.PhoneSetup.Check()
	jsonOut(w, http.StatusOK, map[string]bool{"no_911": c.No911, "others_waiting": c.OthersWaiting})
}

// handlePhoneSetupRouter gives the value for a router's option 66 (no
// password in it) and says whether a phone has already come that way.
func (s *Server) handlePhoneSetupRouter(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	_, port, _ := net.SplitHostPort(s.Cfg.ProvListenAddr)
	host := s.pbxHost()
	if host == "" { // before the address is set, the one this page was opened on
		host, _, _ = net.SplitHostPort(r.Host)
		if host == "" {
			host = r.Host
		}
	}
	var seen bool
	var sip int
	s.Store.Read(func(st *store.State) {
		sip = st.Settings.SIPPort
		for _, d := range st.Discovered {
			if d.Source == "provisioning" && !d.Ignored {
				seen = true
			}
		}
	})
	jsonOut(w, http.StatusOK, map[string]any{
		"address": "http://" + net.JoinHostPort(host, port), "host": host, "file_port": port, "sip_port": sip,
		"seen_via_router": seen,
	})
}

func (s *Server) handlePhoneSaved(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	has, needs := s.PhoneSetup.SavedInfo(r.PathValue("id"))
	jsonOut(w, http.StatusOK, map[string]bool{"saved": has, "needs_line_password": needs})
}

func (s *Server) handlePhonePutBack(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	var in struct {
		LinePassword string `json:"line_password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, err := s.PhoneSetup.PutBack(r.PathValue("id"), strings.TrimSpace(in.LinePassword))
	if err != nil {
		s.setupErr(w, err)
		return
	}
	jsonOut(w, http.StatusCreated, s.PhoneSetup.Get(id))
}

func (s *Server) handlePhoneAdminForget(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.setupReady(w) {
		return
	}
	s.PhoneSetup.ForgetPasswords()
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}
