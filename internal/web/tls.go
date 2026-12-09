package web

import (
	"encoding/base64"
	"net"
	"net/http"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/qr"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/tlsca"
)

// Trusted HTTPS: SipDeck's own certificate authority, for trusting this
// box once on each device.
func (s *Server) tlsRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/tls", a(s.handleTLS))
	s.mux.HandleFunc("GET /api/tls/ca.crt", a(s.handleCACert))
	s.mux.HandleFunc("GET /api/tls/ca.mobileconfig", a(s.handleCAProfile))
	s.mux.HandleFunc("POST /api/tls/renew", a(s.handleTLSRenew))
}

func (s *Server) tlsMode() string {
	switch {
	case s.Cfg.DisableTLS:
		return "proxy" // behind a TLS proxy
	case s.Cfg.TLSCert != "":
		return "custom" // your own certificate
	case s.TLS == nil:
		return "off"
	}
	return "local"
}

// provBase is the plain-HTTP provisioning address phones (and iPhones)
// reach, e.g. http://192.168.1.10:8088.
func (s *Server) provBase() string {
	host := s.Cfg.PBXHost
	s.Store.Read(func(st *store.State) {
		if st.Settings.PBXHost != "" {
			host = st.Settings.PBXHost
		}
	})
	_, port, err := net.SplitHostPort(s.Cfg.ProvListenAddr)
	if host == "" || err != nil {
		return ""
	}
	return "http://" + net.JoinHostPort(host, port)
}

func (s *Server) handleTLS(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	out := map[string]any{"mode": s.tlsMode()}
	if s.tlsMode() == "local" {
		out["info"] = s.TLS.Info()
		if base := s.provBase(); base != "" {
			profile := base + "/sipdeck-ca.mobileconfig"
			out["profile_url"] = profile
			out["crt_url"] = base + "/sipdeck-ca.crt"
			if code, err := qr.Encode([]byte(profile)); err == nil {
				if img, err := code.PNG(6); err == nil {
					out["profile_qr"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)
				}
			}
		}
	}
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleCACert(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.tlsMode() != "local" {
		jsonErr(w, http.StatusNotFound, "SipDeck isn't using its own certificate authority")
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="sipdeck-ca.crt"`)
	w.Write(s.TLS.CADER())
}

func (s *Server) handleCAProfile(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if s.tlsMode() != "local" {
		jsonErr(w, http.StatusNotFound, "SipDeck isn't using its own certificate authority")
		return
	}
	der := s.TLS.CADER()
	w.Header().Set("Content-Type", "application/x-apple-aspen-config")
	w.Header().Set("Content-Disposition", `attachment; filename="sipdeck.mobileconfig"`)
	w.Write(tlsca.MobileConfig(der, s.TLS.Info().CAName))
}

func (s *Server) handleTLSRenew(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if s.tlsMode() != "local" {
		jsonErr(w, http.StatusConflict, "SipDeck isn't using its own certificate authority")
		return
	}
	if err := s.TLS.Refresh(true); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("HTTPS certificate re-issued", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"mode": "local", "info": s.TLS.Info(), "at": time.Now()})
}

// tlsNamesChanged re-issues the certificate after the PBX address changes.
func (s *Server) tlsNamesChanged() {
	if s.tlsMode() == "local" {
		go func() {
			if err := s.TLS.Refresh(false); err != nil {
				s.Log.Warn("certificate refresh failed", "err", err)
			}
		}()
	}
}
