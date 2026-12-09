package web

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/sipguard"
	"github.com/gorick1/Sip/internal/store"
)

// Security page: SIP sign-in blocking.
func (s *Server) securityRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/security/sip", a(s.handleSIPGuard))
	s.mux.HandleFunc("PUT /api/security/sip/settings", a(s.handleSIPGuardSettings))
	s.mux.HandleFunc("POST /api/security/sip/blocks", a(s.handleSIPBlockAdd))
	s.mux.HandleFunc("DELETE /api/security/sip/blocks", a(s.handleSIPBlockRemove))
}

func (s *Server) guardOn(w http.ResponseWriter) bool {
	if s.SIPGuard == nil {
		jsonErr(w, http.StatusServiceUnavailable, "SIP blocking isn't running")
		return false
	}
	return true
}

func (s *Server) sipGuardView(r *http.Request) map[string]any {
	var cfg store.SIPGuard
	s.Store.Read(func(st *store.State) { cfg = st.SIPGuard })
	blocks, recent := s.SIPGuard.List()
	return map[string]any{"settings": cfg, "blocks": blocks, "recent": recent, "reload_error": s.SIPGuard.ReloadError(), "your_ip": s.clientIP(r)}
}

func (s *Server) handleSIPGuard(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if !s.guardOn(w) {
		return
	}
	jsonOut(w, http.StatusOK, s.sipGuardView(r))
}

func (s *Server) handleSIPGuardSettings(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.guardOn(w) {
		return
	}
	var in store.SIPGuard
	if !readJSON(w, r, &in) {
		return
	}
	trusted := []string{}
	for _, t := range in.Trusted {
		if t = strings.TrimSpace(t); t != "" {
			trusted = append(trusted, t)
		}
	}
	in.Trusted = trusted
	if err := s.Store.Update(false, func(st *store.State) error { st.SIPGuard = in; return nil }); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("SIP blocking settings changed", "user", sess.Username, "enabled", in.Enabled, "max_failures", in.MaxFailures)
	jsonOut(w, http.StatusOK, s.sipGuardView(r))
}

func (s *Server) handleSIPBlockAdd(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.guardOn(w) {
		return
	}
	var in struct {
		Prefix  string `json:"prefix"`
		Minutes int    `json:"minutes"`
		Note    string `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	p, err := sipguard.ParsePrefix(in.Prefix)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if me, err := netip.ParseAddr(s.clientIP(r)); err == nil && p.Contains(me.Unmap()) {
		jsonErr(w, http.StatusUnprocessableEntity, "That would block the address you're using right now.")
		return
	}
	b, err := s.SIPGuard.Add(in.Prefix, in.Minutes, in.Note, sess.Username)
	if err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.Log.Warn("SIP address blocked by hand", "user", sess.Username, "prefix", b.Prefix, "minutes", in.Minutes)
	jsonOut(w, http.StatusOK, s.sipGuardView(r))
}

func (s *Server) handleSIPBlockRemove(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.guardOn(w) {
		return
	}
	prefix := r.URL.Query().Get("prefix")
	if err := s.SIPGuard.Remove(prefix); err != nil {
		code := http.StatusUnprocessableEntity
		if errors.Is(err, sipguard.ErrNotFound) {
			code = http.StatusNotFound
		}
		jsonErr(w, code, err.Error())
		return
	}
	s.Log.Info("SIP address unblocked", "user", sess.Username, "prefix", prefix)
	jsonOut(w, http.StatusOK, s.sipGuardView(r))
}
