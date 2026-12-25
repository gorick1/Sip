package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Accounts: the people who can manage SipDeck, their passwords, their
// signed-in devices, and invite / sign-in links. Every account is a full
// administrator.
//
// Adding or removing people needs a "recent" session: one that signed in
// or re-entered its password within auth.ReauthWindow, so a stolen session
// cookie alone can't hand out invite links.

const inviteTTL = 72 * time.Hour

func (s *Server) accountRoutes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/password", a(s.handlePassword))
	s.mux.HandleFunc("POST /api/reauth", a(s.handleReauthPassword))
	s.mux.HandleFunc("GET /api/account", a(s.handleAccount))
	s.mux.HandleFunc("PUT /api/account", a(s.handleAccountUpdate))
	s.mux.HandleFunc("GET /api/account/sessions", a(s.handleSessions))
	s.mux.HandleFunc("DELETE /api/account/sessions/{id}", a(s.handleSessionRevoke))
	s.mux.HandleFunc("POST /api/account/sessions/revoke-others", a(s.handleSessionRevokeOthers))
	s.mux.HandleFunc("GET /api/users", a(s.handleUsers))
	s.mux.HandleFunc("POST /api/users", a(s.handleUserCreate))
	s.mux.HandleFunc("POST /api/users/{id}/invite", a(s.handleUserInvite))
	s.mux.HandleFunc("DELETE /api/users/{id}", a(s.handleUserDelete))
}

// ---- helpers ----

func (s *Server) userByID(id string) (store.User, bool) {
	var u store.User
	var ok bool
	s.Store.Read(func(st *store.State) {
		for _, x := range st.Users {
			if x.ID == id {
				u, ok = x, true
			}
		}
	})
	return u, ok
}

// sessTokenKey returns the TokenKey of the request's session (set by authed).
func sessTokenKey(r *http.Request) string {
	k, _ := r.Context().Value(sessKey).(string)
	return k
}

// requireRecent answers 403 {reauth:true} unless the session confirmed who
// it is recently; the UI then asks for the password and retries.
func (s *Server) requireRecent(w http.ResponseWriter, sess *auth.Session) bool {
	if sess.Recent() {
		return true
	}
	jsonOut(w, http.StatusForbidden, map[string]any{"error": "Please confirm it’s you to continue.", "reauth": true})
	return false
}

var signInText = map[string]string{"password": "Signed in", "invite": "Set a password from a sign-in link and signed in", "setup": "Created the first admin and signed in", "totp": "Signed in (password + code)", "recovery": "Signed in with a recovery code", "sso": "Signed in with the login system"}

// issueSession signs the browser in as u.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, u store.User, method string) map[string]any {
	tok, sess := s.sessions.Create(u.ID, u.Username, method, s.clientIP(r), r.UserAgent())
	s.setCookie(w, tok, int(auth.AbsoluteTimeout.Seconds()))
	now := time.Now()
	if err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == u.ID {
				st.Users[i].LastLogin = &now
			}
		}
		return nil
	}); err != nil {
		s.Log.Warn("could not record last login", "err", err)
	}
	s.Log.Info("login", "user", u.Username, "method", method, "ip", s.clientIP(r))
	s.auditSignIn(r, u.Username, signInText[method], true, "")
	return map[string]any{"authenticated": true, "username": u.Username, "csrf": sess.CSRF, "onboarding": u.Onboarding}
}

func hashInvite(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

// inviteUser finds the user an invite token belongs to (if not expired).
func (s *Server) inviteUser(tok string) (store.User, bool) {
	tok = strings.TrimSpace(tok)
	if len(tok) < 20 || len(tok) > 100 {
		return store.User{}, false
	}
	want := hashInvite(tok)
	var u store.User
	var ok bool
	now := time.Now()
	s.Store.Read(func(st *store.State) {
		for _, x := range st.Users {
			if x.InviteHash != "" && auth.ConstantEqual(x.InviteHash, want) && x.InviteExpires != nil && now.Before(*x.InviteExpires) {
				u, ok = x, true
			}
		}
	})
	return u, ok
}

// inviteURL builds the link on the address the admin is using right now
// (e.g. https://192.168.1.50:8443), which is where the invitee will open it.
func (s *Server) inviteURL(r *http.Request, tok string) string {
	return "https://" + r.Host + "/#/invite/" + tok
}

// ---- session, login, first-run setup ----

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	needsSetup := false
	s.Store.Read(func(st *store.State) { needsSetup = len(st.Users) == 0 })
	resp := map[string]any{"setup_required": needsSetup, "authenticated": false}
	if n := s.ssoName(); n != "" && !needsSetup {
		resp["sso"] = n
	}
	if needsSetup {
		resp["setup_code_required"] = s.setupCodeNeeded(r)
	}
	if c, err := r.Cookie(auth.CookieName); err == nil {
		if sess := s.sessions.Get(c.Value); sess != nil {
			resp["authenticated"] = true
			resp["username"] = sess.Username
			resp["csrf"] = sess.CSRF
			s.Store.Read(func(st *store.State) {
				for _, u := range st.Users {
					if u.ID == sess.UserID {
						resp["onboarding"] = u.Onboarding
					}
				}
			})
		}
	}
	jsonOut(w, http.StatusOK, resp)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	if len(req.Username) > 64 || len(req.Password) > 256 {
		jsonErr(w, http.StatusBadRequest, "invalid credentials")
		return
	}
	keys := []string{"ip:" + s.clientIP(r), "user:" + req.Username}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		s.auditSignIn(r, req.Username, "Sign-in refused", false, "too many failed attempts")
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts; try again in "+wait.String())
		return
	}
	var user store.User
	s.Store.Read(func(st *store.State) {
		for _, u := range st.Users {
			if u.Username == req.Username {
				user = u
			}
		}
	})
	// Always run a hash so timing doesn't reveal valid usernames. An empty
	// hash (invite not used yet) verifies against a dummy and fails.
	ok := auth.VerifyPassword(user.PasswordHash, req.Password) && user.ID != "" && user.PasswordHash != ""
	if !ok {
		s.limiter.Fail(keys...)
		s.Log.Warn("login failed", "ip", s.clientIP(r))
		s.auditSignIn(r, req.Username, "Sign-in failed", false, "wrong user name or password")
		jsonErr(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	if user.TOTPSecret != "" {
		// Password right; the code comes next. The limiter is cleared only
		// once the code is right too.
		jsonOut(w, http.StatusOK, map[string]any{"totp_required": true, "ticket": s.totpTickets.issue(user.ID, s.clientIP(r))})
		return
	}
	s.limiter.Success(keys...)
	jsonOut(w, http.StatusOK, s.issueSession(w, r, user, "password"))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.sessions.Delete(c.Value)
	}
	s.setCookie(w, "", -1)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// setupCodeNeeded reports whether creating the first account needs the code
// from the server's log. On the home network (or VPN) it doesn't: whoever
// opens SipDeck first makes the account, like a new router. It's still asked
// for when the request comes from anywhere else (SIPDECK_ADMIN_ALLOW=any), or
// through a proxy that doesn't tell us who is really calling.
func (s *Server) setupCodeNeeded(r *http.Request) bool {
	if s.Cfg.DisableTLS && !s.Cfg.TrustedProxy {
		return true
	}
	ip, err := netip.ParseAddr(s.clientIP(r))
	if err != nil {
		return true
	}
	ip = ip.Unmap().WithZone("")
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || tailnet.Contains(ip))
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	var req struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	keys := []string{"ip:" + s.clientIP(r)}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many attempts; try again in "+wait.String())
		return
	}
	done := false
	s.Store.Read(func(st *store.State) { done = len(st.Users) > 0 })
	if done {
		jsonErr(w, http.StatusForbidden, "SipDeck is already set up; reload the page and sign in")
		return
	}
	if s.setupCodeNeeded(r) && (s.SetupToken == "" || !auth.ConstantEqual(strings.TrimSpace(req.Token), s.SetupToken)) {
		s.limiter.Fail(keys...)
		s.auditSignIn(r, "", "First-run setup refused", false, "wrong setup code")
		jsonErr(w, http.StatusForbidden, "that setup code is wrong (it's in the SipDeck log and the setup-token file)")
		return
	}
	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	if err := auth.CheckPasswordPolicy(req.Password, req.Username); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	u := store.User{ID: store.NewID(), Username: req.Username, PasswordHash: hash, CreatedAt: time.Now(), PasswordAt: time.Now(), Onboarding: true}
	err = s.Store.Update(false, func(st *store.State) error {
		if len(st.Users) > 0 {
			return &store.ValidationError{Msg: "setup already completed"}
		}
		st.Users = append(st.Users, u)
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.SetupToken = ""
	s.Log.Info("initial admin created", "user", u.Username)
	jsonOut(w, http.StatusOK, s.issueSession(w, r, u, "setup"))
}

// ---- password ----

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	keys := []string{"ip:" + s.clientIP(r), "user:" + sess.Username}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many attempts; try again in "+wait.String())
		return
	}
	u, ok := s.userByID(sess.UserID)
	if !ok {
		jsonErr(w, http.StatusUnauthorized, "session expired")
		return
	}
	if u.PasswordHash == "" {
		// They sign in with the login system; a fresh sign-in stands in for
		// the password they don't have.
		if !s.requireRecent(w, sess) {
			return
		}
	} else if !auth.VerifyPassword(u.PasswordHash, req.Current) {
		s.limiter.Fail(keys...)
		jsonErr(w, http.StatusForbidden, "current password is wrong")
		return
	}
	if err := auth.CheckPasswordPolicy(req.New, sess.Username); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	nh, err := auth.HashPassword(req.New)
	if err != nil {
		s.fail(w, err)
		return
	}
	err = s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].PasswordHash = nh
				st.Users[i].PasswordAt = time.Now()
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	// Revoke all sessions (including this one) and issue a fresh one.
	s.sessions.DeleteUser(sess.UserID)
	tok, ns := s.sessions.Create(sess.UserID, sess.Username, sess.Method, s.clientIP(r), r.UserAgent())
	s.setCookie(w, tok, int(auth.AbsoluteTimeout.Seconds()))
	s.Log.Info("password changed", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "csrf": ns.CSRF})
}

func (s *Server) handleReauthPassword(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	keys := []string{"ip:" + s.clientIP(r), "user:" + sess.Username}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many attempts; try again in "+wait.String())
		return
	}
	u, _ := s.userByID(sess.UserID)
	if u.PasswordHash == "" || !auth.VerifyPassword(u.PasswordHash, req.Password) {
		s.limiter.Fail(keys...)
		jsonErr(w, http.StatusUnauthorized, "password is wrong")
		return
	}
	s.limiter.Success(keys...)
	s.sessions.MarkAuth(sessTokenKey(r))
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- your account ----

func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	u, ok := s.userByID(sess.UserID)
	if !ok {
		jsonErr(w, http.StatusUnauthorized, "session expired")
		return
	}
	sso, _ := s.sso()
	jsonOut(w, http.StatusOK, map[string]any{"id": u.ID, "username": u.Username, "name": u.Name,
		"password_at": u.PasswordAt, "created_at": u.CreatedAt, "recent": sess.Recent(),
		"totp": u.TOTPSecret != "", "recovery_left": len(u.Recovery), "password": u.PasswordHash != "",
		"sso": sso.Name, "sso_connected": sso.Name != "" && u.SSOSubject != "" && u.SSOIssuer == sso.Issuer, "sso_as": u.SSOName})
}

func (s *Server) handleAccountUpdate(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].Name = strings.TrimSpace(req.Name)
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

// ---- signed-in devices ----

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	out := []map[string]any{}
	for _, x := range s.sessions.List(sess.UserID) {
		out = append(out, map[string]any{"id": x.ID, "created": x.Created, "last_seen": x.LastSeen, "method": x.Method,
			"ip": x.IP, "agent": x.Agent, "current": x.ID == sess.ID})
	}
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleSessionRevoke(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.sessions.DeleteID(sess.UserID, r.PathValue("id")) {
		s.fail(w, errNotFound)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSessionRevokeOthers(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	s.sessions.DeleteUser(sess.UserID, sess.ID)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- people ----

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	out := []map[string]any{}
	s.Store.Read(func(st *store.State) {
		for _, u := range st.Users {
			pending := u.InviteHash != "" && u.InviteExpires != nil && time.Now().Before(*u.InviteExpires)
			out = append(out, map[string]any{"id": u.ID, "username": u.Username, "name": u.Name, "you": u.ID == sess.UserID,
				"password": u.PasswordHash != "", "invite_pending": pending, "invite_expires": u.InviteExpires,
				"last_login": u.LastLogin, "created_at": u.CreatedAt, "totp": u.TOTPSecret != "",
				"sso": st.SSO != nil && u.SSOSubject != "" && u.SSOIssuer == st.SSO.Issuer})
		}
	})
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	var req struct {
		Username string `json:"username"`
		Name     string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	tok := auth.RandomToken()
	exp := time.Now().Add(inviteTTL)
	u := store.User{ID: store.NewID(), Username: strings.ToLower(strings.TrimSpace(req.Username)), Name: strings.TrimSpace(req.Name),
		CreatedAt: time.Now(), InviteHash: hashInvite(tok), InviteExpires: &exp}
	if err := s.Store.Update(false, func(st *store.State) error {
		st.Users = append(st.Users, u)
		return nil
	}); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("user invited", "user", u.Username, "by", sess.Username)
	jsonOut(w, http.StatusCreated, map[string]any{"id": u.ID, "invite_url": s.inviteURL(r, tok), "expires": exp})
}

// handleUserInvite issues a fresh sign-in link (the way to help someone who
// forgot their password). Their current password keeps working until the
// link is used.
func (s *Server) handleUserInvite(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	tok := auth.RandomToken()
	exp := time.Now().Add(inviteTTL)
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == r.PathValue("id") {
				st.Users[i].InviteHash = hashInvite(tok)
				st.Users[i].InviteExpires = &exp
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("sign-in link issued", "user_id", r.PathValue("id"), "by", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"invite_url": s.inviteURL(r, tok), "expires": exp})
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	id := r.PathValue("id")
	if id == sess.UserID {
		jsonErr(w, http.StatusUnprocessableEntity, "you can’t remove your own account")
		return
	}
	found := false
	err := s.Store.Update(false, func(st *store.State) error {
		keep := st.Users[:0]
		for _, u := range st.Users {
			if u.ID == id {
				found = true
				continue
			}
			keep = append(keep, u)
		}
		st.Users = keep
		return nil
	})
	if err == nil && !found {
		err = errNotFound
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.sessions.DeleteUser(id)
	s.Log.Info("user removed", "user_id", id, "by", sess.Username)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- invite links (public) ----

func (s *Server) inviteGuard(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return nil, false
	}
	keys := []string{"ip:" + s.clientIP(r)}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many attempts; try again in "+wait.String())
		return nil, false
	}
	return keys, true
}

func (s *Server) badInvite(w http.ResponseWriter, keys []string) {
	s.limiter.Fail(keys...)
	if s.Audit != nil && len(keys) > 0 {
		s.Audit.Add(audit.Entry{IP: strings.TrimPrefix(keys[0], "ip:"), Action: "Sign-in link refused", Kind: "signin", Detail: "expired or already used"})
	}
	jsonErr(w, http.StatusNotFound, "this link has expired or was already used; ask for a new one")
}

func (s *Server) handleInviteCheck(w http.ResponseWriter, r *http.Request) {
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
	jsonOut(w, http.StatusOK, map[string]any{"username": u.Username, "name": u.Name, "has_password": u.PasswordHash != "", "sso": s.ssoName()})
}

func (s *Server) handleInvitePassword(w http.ResponseWriter, r *http.Request) {
	keys, ok := s.inviteGuard(w, r)
	if !ok {
		return
	}
	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u, ok := s.inviteUser(req.Token)
	if !ok {
		s.badInvite(w, keys)
		return
	}
	if err := auth.CheckPasswordPolicy(req.Password, u.Username); err != nil {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	nh, err := auth.HashPassword(req.Password)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Consume the invite atomically, only if it is still the one presented.
	hash := hashInvite(req.Token)
	err = s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			x := &st.Users[i]
			if x.InviteHash != "" && auth.ConstantEqual(x.InviteHash, hash) && x.InviteExpires != nil && time.Now().Before(*x.InviteExpires) {
				x.InviteHash, x.InviteExpires = "", nil
				x.PasswordHash, x.PasswordAt = nh, time.Now()
				u = *x
				return nil
			}
		}
		return errNotFound
	})
	if err != nil {
		s.badInvite(w, keys)
		return
	}
	s.sessions.DeleteUser(u.ID) // a reset link signs out old sessions
	jsonOut(w, http.StatusOK, s.issueSession(w, r, u, "invite"))
}
