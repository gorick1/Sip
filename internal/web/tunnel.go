package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/cloudflare"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/tunnel"
)

// The tunnel: the one way in from the internet (see public.go). The token
// is a secret and never comes back from the API.

func (s *Server) tunnelRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/tunnel", a(s.handleTunnelGet))
	s.mux.HandleFunc("PUT /api/tunnel", a(s.handleTunnelPut))
	s.mux.HandleFunc("POST /api/tunnel/check", a(s.handleTunnelCheck))
	s.mux.HandleFunc("GET /api/tunnel/cloudflare", a(s.handleCFStatus))
	s.mux.HandleFunc("POST /api/tunnel/cloudflare/start", a(s.handleCFStart))
	s.mux.HandleFunc("POST /api/tunnel/cloudflare/cancel", a(s.handleCFCancel))
	s.mux.HandleFunc("POST /api/tunnel/cloudflare/create", a(s.handleCFCreate))
	s.mux.HandleFunc("POST /api/tunnel/cloudflare/disconnect", a(s.handleCFDisconnect))
}

type tunnelView struct {
	Enabled   bool          `json:"enabled"`
	Token     string        `json:"token"` // masked
	Hostname  string        `json:"hostname"`
	Status    tunnel.Status `json:"status"`
	PublicURL string        `json:"public_url"`
	DoorURL   string        `json:"door_url"` // where the tunnel should point, on this computer
	// SignedIn: SipDeck made this tunnel through the Cloudflare sign-in.
	SignedIn bool   `json:"signed_in"`
	Domain   string `json:"domain,omitempty"`
}

func (s *Server) tunnelView() tunnelView {
	var t store.Tunnel
	s.Store.Read(func(st *store.State) {
		if st.Tunnel != nil {
			t = *st.Tunnel
		}
	})
	v := tunnelView{Enabled: t.Enabled, Hostname: t.Hostname, Status: tunnel.Status{State: "off"}}
	if t.Token != "" {
		v.Token = Mask
	}
	v.DoorURL = "http://localhost:" + s.publicPort()
	if t.Hostname != "" {
		v.PublicURL = "https://" + t.Hostname
	}
	if t.Cloudflare != nil {
		v.SignedIn, v.Domain = true, t.Cloudflare.Domain
	}
	if s.Tunnel != nil {
		v.Status = s.Tunnel.Status()
	}
	return v
}

func (s *Server) handleTunnelGet(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.tunnelView())
}

func (s *Server) handleTunnelPut(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Enabled  bool   `json:"enabled"`
		Token    string `json:"token"`
		Hostname string `json:"hostname"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Token = strings.TrimSpace(in.Token)
	in.Hostname = strings.ToLower(strings.TrimSpace(in.Hostname))
	err := s.Store.Update(false, func(st *store.State) error {
		cur := store.Tunnel{}
		if st.Tunnel != nil {
			cur = *st.Tunnel
		}
		if in.Token == Mask {
			in.Token = cur.Token
		}
		if in.Token != cur.Token {
			cur.Cloudflare = nil // a pasted token is another tunnel: not the one SipDeck made
		}
		if cur.Check == "" {
			cur.Check = store.RandomString(24) // made on the first save
		}
		cur.Enabled, cur.Token, cur.Hostname = in.Enabled, in.Token, in.Hostname
		st.Tunnel = &cur
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("internet tunnel settings changed", "user", sess.Username, "enabled", in.Enabled, "hostname", in.Hostname)
	jsonOut(w, http.StatusOK, s.tunnelView())
}

// publicPort is the port of the public door, for messages.
func (s *Server) publicPort() string {
	if s.Cfg != nil {
		if _, port, err := net.SplitHostPort(s.Cfg.PublicListenAddr); err == nil && port != "" {
			return port
		}
	}
	return "8099"
}

type checkAnswer struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func (s *Server) handleTunnelCheck(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var t store.Tunnel
	s.Store.Read(func(st *store.State) {
		if st.Tunnel != nil {
			t = *st.Tunnel
		}
	})
	if t.Hostname == "" || t.Check == "" {
		jsonOut(w, http.StatusOK, checkAnswer{Message: "Add the hostname first."})
		return
	}
	ctx, cancel := withTimeout(r, 10*time.Second)
	defer cancel()
	jsonOut(w, http.StatusOK, s.checkTunnel(ctx, t))
}

// checkTunnel fetches the check path through the tunnel the way the
// internet would, and says in plain words how that went.
func (s *Server) checkTunnel(ctx context.Context, t store.Tunnel) checkAnswer {
	base := "https://" + t.Hostname
	if s.Cfg != nil && s.Cfg.TunnelCheckURL != "" { // tests
		base = strings.TrimRight(s.Cfg.TunnelCheckURL, "/")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", base+checkPath, nil)
	if err != nil {
		return checkAnswer{Message: "The hostname doesn't look right."}
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: dialPublic, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		var dns *net.DNSError
		switch {
		case errors.As(err, &dns):
			return checkAnswer{Message: t.Hostname + " isn't known yet. In Cloudflare, check that the public hostname is saved and spelled the same here."}
		case errors.Is(err, context.DeadlineExceeded):
			return checkAnswer{Message: t.Hostname + " didn't answer in time. Check that the tunnel shows as connected."}
		}
		return checkAnswer{Message: "Couldn't reach " + t.Hostname + ". Check the hostname and that the tunnel shows as connected."}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	point := "In Cloudflare, point the hostname at http://localhost:" + s.publicPort() + "."
	switch {
	case resp.StatusCode == http.StatusOK && strings.TrimSpace(string(body)) == t.Check:
		return checkAnswer{OK: true, Message: "Connected. The internet reaches SipDeck's door."}
	case resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), "phone setup port"):
		return checkAnswer{Message: "The tunnel reaches SipDeck's phone setup port instead of the internet door. " + point}
	case resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), "admin page"):
		return checkAnswer{Message: "The tunnel reaches SipDeck's admin page instead of the internet door. " + point}
	case resp.StatusCode == http.StatusOK:
		return checkAnswer{Message: "Something else answered at " + t.Hostname + ", not this SipDeck. Check the hostname."}
	case resp.StatusCode == http.StatusNotFound:
		return checkAnswer{Message: "The tunnel answered, but not with SipDeck's door. " + point}
	case resp.StatusCode >= 500:
		return checkAnswer{Message: "Cloudflare couldn't reach SipDeck through the tunnel. Check that the tunnel shows as connected. " + point}
	}
	return checkAnswer{Message: "The tunnel answered with an unexpected error (" + http.StatusText(resp.StatusCode) + ")."}
}

// ---------------- Cloudflare sign-in ----------------

func (s *Server) cfLogin() *cloudflare.Login {
	if s.CFLogin == nil {
		s.CFLogin = &cloudflare.Login{Log: s.Log}
	}
	return s.CFLogin
}

func (s *Server) handleCFStatus(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.cfLogin().Status())
}

func (s *Server) handleCFStart(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	u, err := s.cfLogin().Start(ctx)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	s.Log.Info("cloudflare sign-in started", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]string{"url": u})
}

func (s *Server) handleCFCancel(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	s.cfLogin().Reset()
	jsonOut(w, http.StatusOK, s.cfLogin().Status())
}

func (s *Server) cfClient(c cloudflare.Cert) *cloudflare.Client {
	return &cloudflare.Client{Cert: c, Base: s.cfLogin().API}
}

// handleCFCreate makes a tunnel with the signed-in permission, points the
// chosen name at it, and turns it on. A tunnel SipDeck made before is
// removed first, so there is only ever one.
func (s *Server) handleCFCreate(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		Hostname string `json:"hostname"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	cert, ok := s.cfLogin().Cert()
	if !ok {
		jsonErr(w, http.StatusConflict, "Sign in to Cloudflare first.")
		return
	}
	domain := s.cfLogin().Status().Domain
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.Hostname), "."))
	if !cloudflare.ValidHostname(host, domain) {
		msg := "Choose a name like sipdeck." + domain + "."
		if domain == "" {
			msg = "Choose a name inside the domain you picked, like sipdeck.example.com."
		}
		jsonErr(w, http.StatusUnprocessableEntity, msg)
		return
	}
	ctx, cancel := withTimeout(r, 60*time.Second)
	defer cancel()
	cf := s.cfClient(cert)
	tun, err := cf.CreateTunnel(ctx, cloudflare.TunnelName())
	if err != nil {
		jsonErr(w, http.StatusBadGateway, "Couldn't make the tunnel. "+err.Error())
		return
	}
	if err := cf.RouteDNS(ctx, tun.ID, host); err != nil {
		_ = cf.DeleteTunnel(context.WithoutCancel(ctx), tun.ID)
		msg := "Couldn't point " + host + " at the tunnel. " + err.Error()
		if strings.Contains(strings.ToLower(err.Error()), "already exist") {
			msg = host + " is already used in your Cloudflare DNS. Choose another name, or remove that record in Cloudflare first."
		}
		jsonErr(w, http.StatusBadGateway, msg)
		return
	}
	var old *store.CloudflareLink
	err = s.Store.Update(false, func(st *store.State) error {
		cur := store.Tunnel{}
		if st.Tunnel != nil {
			cur = *st.Tunnel
		}
		old = cur.Cloudflare
		if cur.Check == "" {
			cur.Check = store.RandomString(24)
		}
		cur.Enabled, cur.Token, cur.Hostname = true, tun.Token, host
		cur.Cloudflare = &store.CloudflareLink{AccountID: cert.AccountID, ZoneID: cert.ZoneID, APIToken: cert.APIToken, Domain: domain, TunnelID: tun.ID}
		st.Tunnel = &cur
		return nil
	})
	if err != nil {
		_ = cf.DeleteTunnel(context.WithoutCancel(ctx), tun.ID)
		s.fail(w, err)
		return
	}
	if old != nil && old.TunnelID != tun.ID { // the one made last time
		go s.removeCF(*old, "")
	}
	s.cfLogin().Reset()
	s.Log.Info("internet tunnel made in cloudflare", "user", sess.Username, "hostname", host)
	jsonOut(w, http.StatusOK, s.tunnelView())
}

// removeCF deletes a tunnel SipDeck made (and its DNS name, when the
// permission allows). It says what it couldn't remove.
func (s *Server) removeCF(l store.CloudflareLink, host string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cf := s.cfClient(cloudflare.Cert{AccountID: l.AccountID, ZoneID: l.ZoneID, APIToken: l.APIToken})
	var left []string
	if host != "" {
		if err := cf.DeleteDNS(ctx, l.TunnelID, host); err != nil {
			left = append(left, "the DNS name "+host)
		}
	}
	if err := cf.DeleteTunnel(ctx, l.TunnelID); err != nil {
		left = append(left, "the tunnel")
	}
	if len(left) == 0 {
		return ""
	}
	s.Log.Warn("could not remove everything from cloudflare", "left", strings.Join(left, ", "))
	return "Couldn't remove " + strings.Join(left, " and ") + " from Cloudflare; you can delete it in Cloudflare's dashboard."
}

func (s *Server) handleCFDisconnect(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var t store.Tunnel
	s.Store.Read(func(st *store.State) {
		if st.Tunnel != nil {
			t = *st.Tunnel
		}
	})
	if t.Cloudflare == nil {
		jsonErr(w, http.StatusConflict, "This tunnel wasn't made by SipDeck; turn it off instead.")
		return
	}
	// Turn it off here first, so a Cloudflare error never leaves it running.
	err := s.Store.Update(false, func(st *store.State) error {
		if st.Tunnel != nil {
			cur := *st.Tunnel
			cur.Enabled, cur.Token, cur.Hostname, cur.Cloudflare = false, "", "", nil
			st.Tunnel = &cur
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	note := s.removeCF(*t.Cloudflare, t.Hostname)
	s.Log.Info("internet tunnel removed from cloudflare", "user", sess.Username, "hostname", t.Hostname)
	jsonOut(w, http.StatusOK, map[string]any{"tunnel": s.tunnelView(), "note": note})
}
