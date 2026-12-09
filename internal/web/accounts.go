package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Accounts: people who can manage SipDeck, their sign-in methods (password,
// passkeys, linked Google / Apple accounts), their signed-in devices, and
// invite links. Every account is a full administrator.
//
// Changing how anyone signs in needs a "recent" session: one that signed in
// or confirmed it's you within auth.ReauthWindow. A stolen session cookie
// alone therefore can't add a passkey or link an attacker's Google account.

const inviteTTL = 72 * time.Hour

func (s *Server) accountRoutes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/password", a(s.handlePassword))
	s.mux.HandleFunc("DELETE /api/account/password", a(s.handleRemovePassword))
	s.mux.HandleFunc("POST /api/reauth", a(s.handleReauthPassword))
	s.mux.HandleFunc("POST /api/reauth/passkey/begin", a(s.handleReauthPasskeyBegin))
	s.mux.HandleFunc("POST /api/reauth/passkey/finish", a(s.handleReauthPasskeyFinish))
	s.mux.HandleFunc("GET /api/account", a(s.handleAccount))
	s.mux.HandleFunc("PUT /api/account", a(s.handleAccountUpdate))
	s.mux.HandleFunc("POST /api/account/passkeys/begin", a(s.handlePasskeyRegisterBegin))
	s.mux.HandleFunc("POST /api/account/passkeys/finish", a(s.handlePasskeyRegisterFinish))
	s.mux.HandleFunc("PUT /api/account/passkeys/{id}", a(s.handlePasskeyRename))
	s.mux.HandleFunc("DELETE /api/account/passkeys/{id}", a(s.handlePasskeyDelete))
	s.mux.HandleFunc("DELETE /api/account/identities/{provider}", a(s.handleIdentityUnlink))
	s.mux.HandleFunc("GET /api/account/sessions", a(s.handleSessions))
	s.mux.HandleFunc("DELETE /api/account/sessions/{id}", a(s.handleSessionRevoke))
	s.mux.HandleFunc("POST /api/account/sessions/revoke-others", a(s.handleSessionRevokeOthers))
	s.mux.HandleFunc("GET /api/users", a(s.handleUsers))
	s.mux.HandleFunc("POST /api/users", a(s.handleUserCreate))
	s.mux.HandleFunc("POST /api/users/{id}/invite", a(s.handleUserInvite))
	s.mux.HandleFunc("DELETE /api/users/{id}", a(s.handleUserDelete))
	s.mux.HandleFunc("GET /api/auth/settings", a(s.handleAuthSettings))
	s.mux.HandleFunc("PUT /api/auth/settings", a(s.handleAuthSettingsPut))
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

func (s *Server) authSettings() store.AuthSettings {
	var a store.AuthSettings
	s.Store.Read(func(st *store.State) { a = st.Auth })
	return a
}

// sessTokenKey returns the TokenKey of the request's session (set by authed).
func sessTokenKey(r *http.Request) string {
	k, _ := r.Context().Value(sessKey).(string)
	return k
}

// requireRecent answers 403 {reauth:true} unless the session confirmed who
// it is recently; the UI then asks for a password / passkey and retries.
func (s *Server) requireRecent(w http.ResponseWriter, sess *auth.Session) bool {
	if sess.Recent() {
		return true
	}
	jsonOut(w, http.StatusForbidden, map[string]any{"error": "Please confirm it’s you to continue.", "reauth": true})
	return false
}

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
	return map[string]any{"authenticated": true, "username": u.Username, "csrf": sess.CSRF}
}

// publicOrigin is the configured https origin, or "" if unset/invalid.
func publicOrigin(a store.AuthSettings) (*url.URL, string) {
	if a.PublicURL == "" {
		return nil, ""
	}
	u, err := url.Parse(a.PublicURL)
	if err != nil || !store.ValidPublicURL(a.PublicURL) {
		return nil, ""
	}
	return u, "https://" + u.Host
}

// hostOK reports whether the request arrived at the configured address.
// Passkeys and Google/Apple are bound to that exact origin.
func hostOK(r *http.Request, a store.AuthSettings) bool {
	u, _ := publicOrigin(a)
	if u == nil {
		return false
	}
	want := strings.ToLower(u.Host)
	got := strings.ToLower(r.Host)
	if u.Port() == "" {
		got = strings.TrimSuffix(got, ":443")
	}
	return got == want
}

func googleReady(a store.AuthSettings) bool {
	return a.GoogleClientID != "" && a.GoogleClientSecret != ""
}
func appleReady(a store.AuthSettings) bool {
	return a.AppleServicesID != "" && a.AppleTeamID != "" && a.AppleKeyID != "" && a.ApplePrivateKey != ""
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

func (s *Server) inviteURL(r *http.Request, tok string) string {
	_, origin := publicOrigin(s.authSettings())
	if origin == "" {
		origin = "https://" + r.Host
	}
	return origin + "/#/invite/" + tok
}

// ---- session, login, first-run setup ----

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	needsSetup := false
	s.Store.Read(func(st *store.State) { needsSetup = len(st.Users) == 0 })
	a := s.authSettings()
	ok := hostOK(r, a)
	resp := map[string]any{"setup_required": needsSetup, "authenticated": false,
		"methods":    map[string]bool{"passkey": ok, "google": ok && googleReady(a), "apple": ok && appleReady(a)},
		"public_url": a.PublicURL, "host_ok": ok}
	if c, err := r.Cookie(auth.CookieName); err == nil {
		if sess := s.sessions.Get(c.Value); sess != nil {
			resp["authenticated"] = true
			resp["username"] = sess.Username
			resp["csrf"] = sess.CSRF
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
	// hash (passkey-only account) verifies against a dummy and fails.
	ok := auth.VerifyPassword(user.PasswordHash, req.Password) && user.ID != "" && user.PasswordHash != ""
	if !ok {
		s.limiter.Fail(keys...)
		s.Log.Warn("login failed", "ip", s.clientIP(r))
		jsonErr(w, http.StatusUnauthorized, "invalid username or password")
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
	if s.SetupToken == "" || !auth.ConstantEqual(strings.TrimSpace(req.Token), s.SetupToken) {
		s.limiter.Fail(keys...)
		jsonErr(w, http.StatusForbidden, "setup token is wrong (see the SipDeck log or setup-token file)")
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
	u := store.User{ID: store.NewID(), Username: req.Username, PasswordHash: hash, CreatedAt: time.Now(), PasswordAt: time.Now()}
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
	jsonOut(w, http.StatusOK, s.issueSession(w, r, u, "password"))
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
	if u.PasswordHash != "" {
		if !auth.VerifyPassword(u.PasswordHash, req.Current) {
			s.limiter.Fail(keys...)
			jsonErr(w, http.StatusForbidden, "current password is wrong")
			return
		}
	} else if !s.requireRecent(w, sess) { // passkey/Google-only account adding a password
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

// handleRemovePassword makes the account passkey / Google / Apple only.
func (s *Server) handleRemovePassword(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].PasswordHash = ""
				st.Users[i].PasswordAt = time.Now()
			}
		}
		return nil
	})
	if err != nil {
		s.fail(w, err) // validation refuses if no other sign-in method is left
		return
	}
	s.Log.Info("password removed", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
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
	a := s.authSettings()
	type pk struct {
		ID        string     `json:"id"`
		Name      string     `json:"name"`
		Synced    bool       `json:"synced"`
		CreatedAt time.Time  `json:"created_at"`
		LastUsed  *time.Time `json:"last_used"`
	}
	type ident struct {
		Provider string    `json:"provider"`
		Email    string    `json:"email"`
		LinkedAt time.Time `json:"linked_at"`
	}
	pks := []pk{}
	for _, p := range u.Passkeys {
		pks = append(pks, pk{p.ID, p.Name, p.Synced, p.CreatedAt, p.LastUsed})
	}
	ids := []ident{}
	for _, i := range u.Identities {
		ids = append(ids, ident{i.Provider, i.Email, i.LinkedAt})
	}
	ok2 := hostOK(r, a)
	jsonOut(w, http.StatusOK, map[string]any{
		"id": u.ID, "username": u.Username, "name": u.Name, "has_password": u.PasswordHash != "", "password_at": u.PasswordAt,
		"created_at": u.CreatedAt, "passkeys": pks, "identities": ids, "recent": sess.Recent(),
		"available":  map[string]bool{"passkey": ok2, "google": ok2 && googleReady(a), "apple": ok2 && appleReady(a)},
		"configured": map[string]bool{"public_url": a.PublicURL != "", "google": googleReady(a), "apple": appleReady(a)},
		"public_url": a.PublicURL,
	})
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

func (s *Server) handlePasskeyRename(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	found := false
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID != sess.UserID {
				continue
			}
			for j := range st.Users[i].Passkeys {
				if st.Users[i].Passkeys[j].ID == id {
					st.Users[i].Passkeys[j].Name = strings.TrimSpace(req.Name)
					found = true
				}
			}
		}
		return nil
	})
	if err == nil && !found {
		err = errNotFound
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePasskeyDelete(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	id := r.PathValue("id")
	found := false
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID != sess.UserID {
				continue
			}
			keep := st.Users[i].Passkeys[:0]
			for _, p := range st.Users[i].Passkeys {
				if p.ID == id {
					found = true
					continue
				}
				keep = append(keep, p)
			}
			st.Users[i].Passkeys = keep
		}
		return nil
	})
	if err == nil && !found {
		err = errNotFound
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("passkey removed", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleIdentityUnlink(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	prov := r.PathValue("provider")
	found := false
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID != sess.UserID {
				continue
			}
			keep := st.Users[i].Identities[:0]
			for _, id := range st.Users[i].Identities {
				if id.Provider == prov {
					found = true
					continue
				}
				keep = append(keep, id)
			}
			st.Users[i].Identities = keep
		}
		return nil
	})
	if err == nil && !found {
		err = errNotFound
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("sign-in account unlinked", "user", sess.Username, "provider", prov)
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
			provs := []string{}
			for _, i := range u.Identities {
				provs = append(provs, i.Provider)
			}
			pending := u.InviteHash != "" && u.InviteExpires != nil && time.Now().Before(*u.InviteExpires)
			out = append(out, map[string]any{"id": u.ID, "username": u.Username, "name": u.Name, "you": u.ID == sess.UserID,
				"password": u.PasswordHash != "", "passkeys": len(u.Passkeys), "linked": provs,
				"invite_pending": pending, "invite_expires": u.InviteExpires, "last_login": u.LastLogin, "created_at": u.CreatedAt})
		}
	})
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) newInvite(id string) (string, error) {
	tok := auth.RandomToken()
	exp := time.Now().Add(inviteTTL)
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == id {
				st.Users[i].InviteHash = hashInvite(tok)
				st.Users[i].InviteExpires = &exp
				return nil
			}
		}
		return errNotFound
	})
	return tok, err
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

// handleUserInvite issues a fresh sign-in link (also the way to help
// someone who forgot their password). Existing sign-in methods stay.
func (s *Server) handleUserInvite(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	tok, err := s.newInvite(r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("sign-in link issued", "user_id", r.PathValue("id"), "by", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"invite_url": s.inviteURL(r, tok), "expires": time.Now().Add(inviteTTL)})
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
	a := s.authSettings()
	jsonOut(w, http.StatusOK, map[string]any{"username": u.Username, "name": u.Name, "has_password": u.PasswordHash != "", "passkey": hostOK(r, a)})
}

// consumeInvite clears the invite and applies fn to the user, atomically,
// only if the invite is still the one presented.
func (s *Server) consumeInvite(hash string, fn func(u *store.User)) (store.User, error) {
	var out store.User
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			u := &st.Users[i]
			if u.InviteHash != "" && auth.ConstantEqual(u.InviteHash, hash) && u.InviteExpires != nil && time.Now().Before(*u.InviteExpires) {
				u.InviteHash, u.InviteExpires = "", nil
				fn(u)
				out = *u
				return nil
			}
		}
		return errNotFound
	})
	return out, err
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
	u, err = s.consumeInvite(hashInvite(req.Token), func(u *store.User) { u.PasswordHash = nh; u.PasswordAt = time.Now() })
	if err != nil {
		s.badInvite(w, keys)
		return
	}
	s.sessions.DeleteUser(u.ID) // a reset link signs out old sessions
	jsonOut(w, http.StatusOK, s.issueSession(w, r, u, "invite"))
}

// ---- sign-in settings ----

func (s *Server) presentAuth(r *http.Request, a store.AuthSettings) map[string]any {
	mask := func(v string) string {
		if v == "" {
			return ""
		}
		return Mask
	}
	_, origin := publicOrigin(a)
	cb := func(p string) string {
		if origin == "" {
			return ""
		}
		return origin + "/api/oauth/" + p + "/callback"
	}
	return map[string]any{
		"public_url": a.PublicURL, "google_client_id": a.GoogleClientID, "google_client_secret": mask(a.GoogleClientSecret),
		"apple_services_id": a.AppleServicesID, "apple_team_id": a.AppleTeamID, "apple_key_id": a.AppleKeyID,
		"apple_private_key": mask(a.ApplePrivateKey),
		"google_redirect":   cb("google"), "apple_redirect": cb("apple"), "current_origin": "https://" + r.Host,
		"host_ok": hostOK(r, a),
	}
}

func (s *Server) handleAuthSettings(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.presentAuth(r, s.authSettings()))
}

func (s *Server) handleAuthSettingsPut(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	var req store.AuthSettings
	if !readJSON(w, r, &req) {
		return
	}
	req.PublicURL = strings.TrimRight(strings.TrimSpace(req.PublicURL), "/")
	req.GoogleClientID = strings.TrimSpace(req.GoogleClientID)
	req.GoogleClientSecret = strings.TrimSpace(req.GoogleClientSecret)
	req.AppleServicesID = strings.TrimSpace(req.AppleServicesID)
	req.AppleTeamID = strings.TrimSpace(req.AppleTeamID)
	req.AppleKeyID = strings.TrimSpace(req.AppleKeyID)
	req.ApplePrivateKey = strings.TrimSpace(req.ApplePrivateKey)
	var out store.AuthSettings
	err := s.Store.Update(false, func(st *store.State) error {
		if req.GoogleClientSecret == Mask {
			req.GoogleClientSecret = st.Auth.GoogleClientSecret
		}
		if req.ApplePrivateKey == Mask {
			req.ApplePrivateKey = st.Auth.ApplePrivateKey
		}
		if req.ApplePrivateKey != "" {
			if _, err := parseAppleKey(req.ApplePrivateKey); err != nil {
				return &store.ValidationError{Msg: err.Error()}
			}
		}
		st.Auth = req
		out = req
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.oidcMu.Lock()
	s.oidcCache = map[string]*oidcProvider{} // client settings may have changed
	s.oidcMu.Unlock()
	s.Log.Info("sign-in settings changed", "by", sess.Username)
	jsonOut(w, http.StatusOK, s.presentAuth(r, out))
}
