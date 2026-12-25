package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/oidc"
	"github.com/gorick1/Sip/internal/store"
)

// Signing in with the owner's own login system (Pocket ID, Authentik…).
//
// A person is let in only if their SipDeck account was connected to that
// login first: by themselves while signed in, or with an invite link. A
// sign-in under way is held in memory, works once, and belongs to the browser
// that started it (ssoCookie). That cookie is SameSite=Lax because the browser
// comes back from another site, where the session cookie isn't sent.

const (
	ssoCookie   = "__Host-sipdeck-sso"
	ssoLife     = 10 * time.Minute
	ssoMax      = 200 // sign-ins under way, all browsers together
	ssoMaxPerIP = 10
	ssoCallback = "/api/sso/callback"
)

const ssoNeedHTTPS = "To use a login system, open SipDeck by its https address."

type ssoPending struct {
	req      oidc.Request
	provider *oidc.Provider
	client   oidc.Client
	mode     string // login | link | reauth | invite
	userID   string // link, reauth, invite
	session  string // link, reauth: TokenKey of the session
	invite   string // invite: hash of the link
	ip       string
	browser  string // sha256 of the browser's ssoCookie
	at       time.Time
}

type ssoFlows struct {
	mu sync.Mutex
	m  map[string]*ssoPending // by state
}

func (f *ssoFlows) add(p *ssoPending) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string]*ssoPending{}
	}
	// Drop finished ones, then the oldest while there are too many.
	for {
		all, mine := 0, 0
		oldest, oldestMine := "", ""
		for k, x := range f.m {
			if time.Since(x.at) > ssoLife {
				delete(f.m, k)
				continue
			}
			all++
			if oldest == "" || x.at.Before(f.m[oldest].at) {
				oldest = k
			}
			if x.ip == p.ip {
				mine++
				if oldestMine == "" || x.at.Before(f.m[oldestMine].at) {
					oldestMine = k
				}
			}
		}
		if mine >= ssoMaxPerIP {
			delete(f.m, oldestMine)
		} else if all >= ssoMax {
			delete(f.m, oldest)
		} else {
			break
		}
	}
	f.m[p.req.State] = p
}

// take removes and returns the sign-in with this state, if this browser
// started it.
func (f *ssoFlows) take(state, browser string) *ssoPending {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.m[state]
	if p == nil || browser == "" || !auth.ConstantEqual(p.browser, auth.TokenKey(browser)) {
		return nil
	}
	delete(f.m, state)
	if time.Since(p.at) > ssoLife {
		return nil
	}
	return p
}

func (s *Server) ssoRoutes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/login/sso", s.handleSSOLogin)
	s.mux.HandleFunc("POST /api/invite/sso", s.handleSSOInvite)
	s.mux.HandleFunc("GET "+ssoCallback, s.handleSSOCallback)
	s.mux.HandleFunc("POST /api/reauth/sso", a(s.handleSSOReauth))
	s.mux.HandleFunc("POST /api/account/sso", a(s.handleSSOLink))
	s.mux.HandleFunc("DELETE /api/account/sso", a(s.handleSSOUnlink))
	s.mux.HandleFunc("GET /api/sso", a(s.handleSSO))
	s.mux.HandleFunc("PUT /api/sso", a(s.handleSSOSave))
	s.mux.HandleFunc("POST /api/sso/test", a(s.handleSSOTest))
	s.mux.HandleFunc("DELETE /api/sso", a(s.handleSSORemove))
}

func (s *Server) sso() (store.SSO, bool) {
	var c store.SSO
	s.Store.Read(func(st *store.State) {
		if st.SSO != nil {
			c = *st.SSO
		}
	})
	return c, c.Issuer != ""
}

// ssoName is what the button on the sign-in page says, or "".
func (s *Server) ssoName() string {
	c, _ := s.sso()
	return c.Name
}

// ---- starting ----

// ssoStart answers with the page to send the browser to.
func (s *Server) ssoStart(w http.ResponseWriter, r *http.Request, p *ssoPending) {
	c, ok := s.sso()
	if !ok {
		jsonErr(w, http.StatusNotFound, "That way of signing in isn't set up.")
		return
	}
	back, ok := s.callbackURL(r, ssoCallback)
	if !ok {
		jsonErr(w, http.StatusUnprocessableEntity, ssoNeedHTTPS)
		return
	}
	ctx, cancel := withTimeout(r, 12*time.Second)
	defer cancel()
	prov, err := oidc.Discover(ctx, c.Issuer)
	if err != nil {
		s.Log.Warn("login system unavailable", "err", err)
		jsonErr(w, http.StatusBadGateway, c.Name+" isn't answering. Use your password for now.")
		return
	}
	browser := ""
	if ck, err := r.Cookie(ssoCookie); err == nil && len(ck.Value) == 43 {
		browser = ck.Value // another tab may be signing in too
	} else {
		browser = auth.RandomToken()
	}
	p.req, p.provider, p.client = oidc.NewRequest(back), prov, oidc.Client{ID: c.ClientID, Secret: c.ClientSecret}
	p.ip, p.browser, p.at = s.clientIP(r), auth.TokenKey(browser), time.Now()
	s.ssoFlows.add(p)
	http.SetCookie(w, &http.Cookie{Name: ssoCookie, Value: browser, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteLaxMode, MaxAge: int(ssoLife.Seconds())})
	jsonOut(w, http.StatusOK, map[string]string{"url": prov.StartURL(p.client, p.req, p.mode == "reauth")})
}

func (s *Server) handleSSOLogin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	s.ssoStart(w, r, &ssoPending{mode: "login"})
}

func (s *Server) handleSSOInvite(w http.ResponseWriter, r *http.Request) {
	keys, ok := s.inviteGuard(w, r)
	if !ok {
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u, ok := s.inviteUser(req.Token)
	if !ok {
		s.badInvite(w, keys)
		return
	}
	s.ssoStart(w, r, &ssoPending{mode: "invite", userID: u.ID, invite: u.InviteHash})
}

func (s *Server) handleSSOLink(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	s.ssoStart(w, r, &ssoPending{mode: "link", userID: sess.UserID, session: sessTokenKey(r)})
}

func (s *Server) handleSSOReauth(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	s.ssoStart(w, r, &ssoPending{mode: "reauth", userID: sess.UserID, session: sessTokenKey(r)})
}

// ---- coming back ----

func (s *Server) handleSSOCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	browser := ""
	if ck, err := r.Cookie(ssoCookie); err == nil {
		browser = ck.Value
	}
	// to sends the browser to a page of SipDeck; result is one of the words
	// SSO_RESULT in accounts.js knows.
	to := func(page, result string) {
		w.Header().Set("Location", "/#/"+page+"?sso="+result)
		w.WriteHeader(http.StatusSeeOther)
	}
	p := s.ssoFlows.take(q.Get("state"), browser)
	if p == nil {
		to("", "expired")
		return
	}
	page := map[string]string{"link": "accounts", "reauth": "confirmed"}[p.mode]
	refuse := func(user, result, detail string) {
		s.auditSignIn(r, user, "Sign-in failed", false, detail)
		to(page, result)
	}
	c, ok := s.sso()
	if !ok || c.Issuer != p.provider.Issuer || c.ClientID != p.client.ID {
		refuse("", "failed", "the login system's settings changed meanwhile")
		return
	}
	if e := q.Get("error"); e != "" {
		if e == "access_denied" {
			refuse("", "denied", "cancelled or refused at "+c.Name)
		} else {
			s.Log.Warn("login system answered with an error", "error", clip(e, 80))
			refuse("", "failed", c.Name+" answered with an error")
		}
		return
	}
	if iss := q.Get("iss"); iss != "" && iss != p.provider.Issuer {
		refuse("", "failed", "the answer came from another login system")
		return
	}
	ctx, cancel := withTimeout(r, 25*time.Second)
	defer cancel()
	who, err := p.provider.Finish(ctx, p.client, p.req, q.Get("code"))
	if err != nil {
		s.Log.Warn("sign-in with the login system failed", "err", err)
		refuse("", "failed", clip(err.Error(), 200))
		return
	}

	switch p.mode {
	case "login":
		u, ok := s.userBySSO(who)
		if !ok {
			refuse(clip(who.Name, 64), "unknown", "no SipDeck account is connected to this "+c.Name+" login")
			return
		}
		s.issueSession(w, r, u, "sso")
		w.Header().Set("Location", "/#/")
		w.WriteHeader(http.StatusSeeOther)
	case "reauth":
		sess := s.sessions.GetKey(p.session, false)
		u, ok := s.userBySSO(who)
		switch {
		case sess == nil || sess.UserID != p.userID:
			to(page, "expired")
		case !ok || u.ID != p.userID:
			refuse(sess.Username, "other", "confirmed with someone else's "+c.Name+" login")
		case who.AuthTime.Before(p.at.Add(-2 * time.Minute)):
			// It let the person through on an earlier sign-in, which proves nothing now.
			refuse(sess.Username, "stale", c.Name+" didn't ask for a new sign-in")
		default:
			s.sessions.MarkAuth(p.session)
			s.auditSignIn(r, sess.Username, "Confirmed it's them ("+c.Name+")", true, "")
			to(page, "ok")
		}
	case "link":
		sess := s.sessions.GetKey(p.session, false)
		if sess == nil || sess.UserID != p.userID {
			to("", "expired")
			return
		}
		if _, err := s.connectSSO(p, who); err != nil {
			refuse(sess.Username, ssoLinkResult(err), "couldn't connect a "+c.Name+" login")
			return
		}
		s.auditSSO(r, sess.Username, "Connected their "+c.Name+" login", who.Name)
		to(page, "connected")
	case "invite":
		u, err := s.connectSSO(p, who)
		if err != nil {
			refuse("", ssoLinkResult(err), "couldn't use a sign-in link with "+c.Name)
			return
		}
		s.sessions.DeleteUser(u.ID) // like setting a password from the link
		s.auditSSO(r, u.Username, "Connected their "+c.Name+" login from a sign-in link", who.Name)
		s.issueSession(w, r, u, "sso")
		to("accounts", "connected")
	}
}

var (
	errSSOTaken = &store.ValidationError{Msg: "That login is already connected to another account."}
	errSSOGone  = &store.ValidationError{Msg: "This sign-in has expired."}
)

func ssoLinkResult(err error) string {
	switch {
	case errors.Is(err, errSSOTaken):
		return "taken"
	case errors.Is(err, errSSOGone):
		return "expired"
	}
	return "failed"
}

// connectSSO ties the login to the account, using up the invite if there is one.
func (s *Server) connectSSO(p *ssoPending, who *oidc.Claims) (store.User, error) {
	var out store.User
	err := s.Store.Update(false, func(st *store.State) error {
		// The settings may have changed while the login system was answering.
		if st.SSO == nil || st.SSO.Issuer != who.Issuer {
			return errSSOGone
		}
		for _, u := range st.Users {
			if u.ID != p.userID && u.SSOIssuer == who.Issuer && u.SSOSubject == who.Subject {
				return errSSOTaken
			}
		}
		for i := range st.Users {
			u := &st.Users[i]
			if u.ID != p.userID {
				continue
			}
			if p.mode == "invite" {
				if u.InviteHash == "" || !auth.ConstantEqual(u.InviteHash, p.invite) || u.InviteExpires == nil || !time.Now().Before(*u.InviteExpires) {
					return errSSOGone
				}
				u.InviteHash, u.InviteExpires = "", nil
			}
			u.SSOIssuer, u.SSOSubject, u.SSOName = who.Issuer, who.Subject, who.Name
			out = *u
			return nil
		}
		return errSSOGone
	})
	return out, err
}

func (s *Server) userBySSO(who *oidc.Claims) (store.User, bool) {
	var u store.User
	ok := false
	s.Store.Read(func(st *store.State) {
		for _, x := range st.Users {
			if x.SSOSubject != "" && x.SSOIssuer == who.Issuer && x.SSOSubject == who.Subject {
				u, ok = x, true
			}
		}
	})
	return u, ok
}

func (s *Server) auditSSO(r *http.Request, user, action, target string) {
	if s.Audit != nil {
		s.Audit.Add(audit.Entry{User: user, IP: s.clientIP(r), Action: action, Target: target, Kind: "security", OK: true})
	}
}

func clip(s string, n int) string {
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

func (s *Server) handleSSOUnlink(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if u := &st.Users[i]; u.ID == sess.UserID {
				if u.PasswordHash == "" {
					return &store.ValidationError{Msg: "Set a password first, or you couldn't sign in any more."}
				}
				u.SSOIssuer, u.SSOSubject, u.SSOName = "", "", ""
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

// ---- settings ----

func (s *Server) ssoView(r *http.Request) map[string]any {
	c, on := s.sso()
	if c.ClientSecret != "" {
		c.ClientSecret = Mask
	}
	n := 0
	s.Store.Read(func(st *store.State) {
		for _, u := range st.Users {
			if on && u.SSOSubject != "" && u.SSOIssuer == c.Issuer {
				n++
			}
		}
	})
	back, ok := s.callbackURL(r, ssoCallback)
	out := map[string]any{"on": on, "settings": c, "callback": back, "connected": n, "problem": ""}
	if !ok {
		out["problem"] = ssoNeedHTTPS
	}
	return out
}

func (s *Server) handleSSO(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.ssoView(r))
}

// readSSO reads settings from the form and checks them with the login system.
// note is a remark for the person when something couldn't be settled.
func (s *Server) readSSO(w http.ResponseWriter, r *http.Request) (in store.SSO, note string, ok bool) {
	if !readJSON(w, r, &in) {
		return
	}
	in.Name, in.ClientID, in.ClientSecret = strings.TrimSpace(in.Name), strings.TrimSpace(in.ClientID), strings.TrimSpace(in.ClientSecret)
	in.Issuer = strings.TrimSpace(in.Issuer)
	if in.Issuer != "" && !strings.Contains(in.Issuer, "://") {
		in.Issuer = "https://" + in.Issuer
	}
	if in.Name == "" {
		in.Name = "Pocket ID"
	}
	bad := func(msg string) (store.SSO, string, bool) {
		jsonErr(w, http.StatusUnprocessableEntity, msg)
		return in, "", false
	}
	back, https := s.callbackURL(r, ssoCallback)
	if !https {
		return bad(ssoNeedHTTPS)
	}
	if in.ClientID == "" {
		return bad("Paste the client ID from your login system.")
	}
	if in.ClientSecret == Mask {
		// The saved secret only ever goes to the address it was saved for.
		old, _ := s.sso()
		if !sameIssuer(old.Issuer, in.Issuer) {
			return bad("The address changed, so paste the client secret again.")
		}
		in.ClientSecret = old.ClientSecret
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	p, err := oidc.Discover(ctx, in.Issuer)
	if err != nil {
		return bad(upperFirst(err.Error()))
	}
	in.Issuer = p.Issuer // exactly as the login system writes it
	sure, err := p.CheckClient(ctx, oidc.Client{ID: in.ClientID, Secret: in.ClientSecret}, back)
	if err != nil {
		if errors.Is(err, oidc.ErrClient) {
			return bad(in.Name + " doesn't accept that client ID or secret.")
		}
		return bad(upperFirst(err.Error()))
	}
	if !sure {
		note = in.Name + " answered, but only a real sign-in can show whether the client ID and secret are right."
	}
	return in, note, true
}

func sameIssuer(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (s *Server) handleSSOTest(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if _, note, ok := s.readSSO(w, r); ok {
		jsonOut(w, http.StatusOK, map[string]string{"note": note})
	}
}

func (s *Server) handleSSOSave(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	in, note, ok := s.readSSO(w, r)
	if !ok {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		if st.SSO != nil && st.SSO.Issuer != in.Issuer {
			if err := lockedOut(st, in.Issuer); err != nil {
				return err
			}
		}
		st.SSO = &in
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("login system settings changed", "user", sess.Username, "issuer", in.Issuer)
	out := s.ssoView(r)
	out["note"] = note
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleSSORemove(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		if err := lockedOut(st, ""); err != nil {
			return err
		}
		st.SSO = nil
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Warn("login system removed", "user", sess.Username)
	jsonOut(w, http.StatusOK, s.ssoView(r))
}

// lockedOut refuses a change that would leave someone who has no password
// without a way to sign in. issuer is the login system there will be.
func lockedOut(st *store.State, issuer string) error {
	for _, u := range st.Users {
		if u.PasswordHash == "" && u.SSOSubject != "" && u.SSOIssuer != issuer {
			name := u.Name
			if name == "" {
				name = u.Username
			}
			return &store.ValidationError{Msg: name + " has no password and couldn't sign in any more. They can set one under Accounts first."}
		}
	}
	return nil
}

// callbackURL builds the address another site sends the person back to, from
// the request they made. It's https, or http on this computer only.
func (s *Server) callbackURL(r *http.Request, path string) (string, bool) {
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
	return scheme + "://" + r.Host + path, true
}
