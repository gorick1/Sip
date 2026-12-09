package web

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/store"
)

// Passkeys (WebAuthn): Face ID / Touch ID / Windows Hello / security keys.
// Credentials are discoverable ("usernameless") and always require user
// verification, so a passkey alone is a full, phishing-resistant sign-in.

// ---- ceremony state (server-side, single use, 5 minutes) ----

type ceremony struct {
	data       webauthn.SessionData
	kind       string // login | reauth | register | invite
	userID     string
	sessKey    string // session that started a reauth/register
	inviteHash string
	exp        time.Time
}

type ceremonies struct {
	mu sync.Mutex
	m  map[string]*ceremony
}

const maxCeremonies = 500

func (c *ceremonies) put(x *ceremony) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for k, v := range c.m {
		if now.After(v.exp) {
			delete(c.m, k)
		}
	}
	if len(c.m) >= maxCeremonies {
		return "", errors.New("too many sign-in attempts in progress; try again shortly")
	}
	x.exp = now.Add(5 * time.Minute)
	id := auth.RandomToken()
	c.m[id] = x
	return id, nil
}

func (c *ceremonies) take(id, kind string) *ceremony {
	c.mu.Lock()
	defer c.mu.Unlock()
	x, ok := c.m[id]
	if !ok {
		return nil
	}
	delete(c.m, id)
	if x.kind != kind || time.Now().After(x.exp) {
		return nil
	}
	return x
}

// ---- adapter between store.User and the webauthn library ----

type waUser struct {
	u     store.User
	creds []webauthn.Credential
}

func newWAUser(u store.User) *waUser {
	w := &waUser{u: u}
	for _, p := range u.Passkeys {
		var c webauthn.Credential
		if json.Unmarshal(p.Credential, &c) == nil {
			w.creds = append(w.creds, c)
		}
	}
	return w
}

func (w *waUser) WebAuthnID() []byte {
	b, _ := base64.RawURLEncoding.DecodeString(w.u.Handle)
	return b
}
func (w *waUser) WebAuthnName() string { return w.u.Username }
func (w *waUser) WebAuthnDisplayName() string {
	if w.u.Name != "" {
		return w.u.Name
	}
	return w.u.Username
}
func (w *waUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

var b64 = base64.RawURLEncoding

// webAuthn builds the relying party for the configured public address. It
// refuses when the browser is not on that address: a passkey is bound to
// one host name, and IP addresses can't have passkeys at all.
func (s *Server) webAuthn(r *http.Request) (*webauthn.WebAuthn, error) {
	a := s.authSettings()
	u, origin := publicOrigin(a)
	if u == nil {
		return nil, &store.ValidationError{Msg: "Passkeys need SipDeck’s web address set first (Accounts → Sign-in settings)."}
	}
	if !hostOK(r, a) {
		return nil, &store.ValidationError{Msg: fmt.Sprintf("Passkeys only work when SipDeck is opened at %s", a.PublicURL)}
	}
	return webauthn.New(&webauthn.Config{
		RPID:          u.Hostname(),
		RPDisplayName: "SipDeck",
		RPOrigins:     []string{origin},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationRequired,
		},
		AttestationPreference: protocol.PreferNoAttestation,
	})
}

// ensureHandle gives the user a random WebAuthn user handle if needed.
func (s *Server) ensureHandle(userID string) (store.User, error) {
	var out store.User
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == userID {
				if st.Users[i].Handle == "" {
					b := make([]byte, 32)
					if _, err := rand.Read(b); err != nil {
						return err
					}
					st.Users[i].Handle = b64.EncodeToString(b)
				}
				out = st.Users[i]
				return nil
			}
		}
		return errNotFound
	})
	return out, err
}

// saveCredential updates (sign count, flags, last used) or adds a passkey.
func (s *Server) saveCredential(userID string, c *webauthn.Credential, name string) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	id := b64.EncodeToString(c.ID)
	now := time.Now()
	return s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			u := &st.Users[i]
			if u.ID != userID {
				continue
			}
			for j := range u.Passkeys {
				if u.Passkeys[j].CredID == id {
					u.Passkeys[j].Credential = raw
					u.Passkeys[j].LastUsed = &now
					return nil
				}
			}
			if name == "" {
				return errNotFound
			}
			u.Passkeys = append(u.Passkeys, store.Passkey{ID: store.NewID(), Name: name, CredID: id, Credential: raw,
				Synced: c.Flags.BackupEligible, CreatedAt: now})
			return nil
		}
		return errNotFound
	})
}

type ceremonyReq struct {
	Ceremony   string          `json:"ceremony"`
	Name       string          `json:"name,omitempty"`
	Token      string          `json:"token,omitempty"`
	Credential json.RawMessage `json:"credential"`
}

func cleanPasskeyName(n string) string {
	n = strings.TrimSpace(n)
	if n == "" {
		n = "Passkey"
	}
	if len(n) > 60 {
		n = n[:60]
	}
	return n
}

// ---- sign in with a passkey (public) ----

func (s *Server) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	if ok, wait := s.limiter.Allowed("ip:" + s.clientIP(r)); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts; try again in "+wait.String())
		return
	}
	wa, err := s.webAuthn(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	opts, data, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		s.fail(w, err)
		return
	}
	id, err := s.ceremonies.put(&ceremony{data: *data, kind: "login"})
	if err != nil {
		jsonErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"ceremony": id, "options": opts})
}

func (s *Server) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	keys := []string{"ip:" + s.clientIP(r)}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts; try again in "+wait.String())
		return
	}
	var req ceremonyReq
	if !readJSON(w, r, &req) {
		return
	}
	wa, err := s.webAuthn(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	c := s.ceremonies.take(req.Ceremony, "login")
	if c == nil {
		jsonErr(w, http.StatusBadRequest, "that sign-in attempt expired; try again")
		return
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	if err != nil {
		s.limiter.Fail(keys...)
		jsonErr(w, http.StatusBadRequest, "the passkey response was not valid")
		return
	}
	var found store.User
	handler := func(rawID, userHandle []byte) (webauthn.User, error) {
		h, cid := b64.EncodeToString(userHandle), b64.EncodeToString(rawID)
		var ok bool
		s.Store.Read(func(st *store.State) {
			for _, u := range st.Users {
				if u.Handle == "" || !auth.ConstantEqual(u.Handle, h) {
					continue
				}
				for _, p := range u.Passkeys {
					if p.CredID == cid {
						found, ok = u, true
					}
				}
			}
		})
		if !ok {
			return nil, errors.New("unknown passkey")
		}
		return newWAUser(found), nil
	}
	_, cred, err := wa.ValidatePasskeyLogin(handler, c.data, parsed)
	if err == nil && cred.Authenticator.CloneWarning {
		err = errors.New("signature counter went backwards (possible cloned key)")
	}
	if err != nil {
		s.limiter.Fail(keys...)
		s.Log.Warn("passkey login failed", "ip", s.clientIP(r), "err", err)
		jsonErr(w, http.StatusUnauthorized, "That passkey isn’t registered with SipDeck. Sign in another way and add it under Accounts.")
		return
	}
	if err := s.saveCredential(found.ID, cred, ""); err != nil {
		s.fail(w, err)
		return
	}
	s.limiter.Success(keys...)
	jsonOut(w, http.StatusOK, s.issueSession(w, r, found, "passkey"))
}

// ---- confirm it's you with a passkey ----

func (s *Server) handleReauthPasskeyBegin(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	wa, err := s.webAuthn(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	u, ok := s.userByID(sess.UserID)
	if !ok || len(u.Passkeys) == 0 {
		jsonErr(w, http.StatusUnprocessableEntity, "you have no passkeys yet")
		return
	}
	opts, data, err := wa.BeginLogin(newWAUser(u), webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		s.fail(w, err)
		return
	}
	id, err := s.ceremonies.put(&ceremony{data: *data, kind: "reauth", userID: u.ID, sessKey: sessTokenKey(r)})
	if err != nil {
		jsonErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"ceremony": id, "options": opts})
}

func (s *Server) handleReauthPasskeyFinish(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	keys := []string{"ip:" + s.clientIP(r), "user:" + sess.Username}
	if ok, wait := s.limiter.Allowed(keys...); !ok {
		jsonErr(w, http.StatusTooManyRequests, "too many attempts; try again in "+wait.String())
		return
	}
	var req ceremonyReq
	if !readJSON(w, r, &req) {
		return
	}
	wa, err := s.webAuthn(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	c := s.ceremonies.take(req.Ceremony, "reauth")
	if c == nil || c.sessKey != sessTokenKey(r) || c.userID != sess.UserID {
		jsonErr(w, http.StatusBadRequest, "that attempt expired; try again")
		return
	}
	u, _ := s.userByID(sess.UserID)
	parsed, err := protocol.ParseCredentialRequestResponseBytes(req.Credential)
	var cred *webauthn.Credential
	if err == nil {
		cred, err = wa.ValidateLogin(newWAUser(u), c.data, parsed)
	}
	if err == nil && cred.Authenticator.CloneWarning {
		err = errors.New("possible cloned key")
	}
	if err != nil {
		s.limiter.Fail(keys...)
		jsonErr(w, http.StatusUnauthorized, "that passkey didn’t match your account")
		return
	}
	if err := s.saveCredential(u.ID, cred, ""); err != nil {
		s.fail(w, err)
		return
	}
	s.sessions.MarkAuth(sessTokenKey(r))
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- add a passkey ----

func (s *Server) beginRegistration(w http.ResponseWriter, r *http.Request, userID string, c *ceremony) {
	wa, err := s.webAuthn(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	u, err := s.ensureHandle(userID)
	if err != nil {
		s.fail(w, err)
		return
	}
	wu := newWAUser(u)
	var excl []protocol.CredentialDescriptor
	for i := range wu.creds {
		excl = append(excl, wu.creds[i].Descriptor())
	}
	opts, data, err := wa.BeginRegistration(wu, webauthn.WithExclusions(excl),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired))
	if err != nil {
		s.fail(w, err)
		return
	}
	c.data, c.userID = *data, u.ID
	id, err := s.ceremonies.put(c)
	if err != nil {
		jsonErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"ceremony": id, "options": opts})
}

func (s *Server) finishRegistration(r *http.Request, c *ceremony, raw json.RawMessage) (*webauthn.Credential, error) {
	wa, err := s.webAuthn(r)
	if err != nil {
		return nil, err
	}
	u, ok := s.userByID(c.userID)
	if !ok {
		return nil, errNotFound
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(raw)
	if err != nil {
		return nil, &store.ValidationError{Msg: "the passkey response was not valid"}
	}
	cred, err := wa.CreateCredential(newWAUser(u), c.data, parsed)
	if err != nil {
		s.Log.Warn("passkey registration failed", "err", err)
		return nil, &store.ValidationError{Msg: "the passkey could not be verified; try again"}
	}
	return cred, nil
}

func (s *Server) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	s.beginRegistration(w, r, sess.UserID, &ceremony{kind: "register", sessKey: sessTokenKey(r)})
}

func (s *Server) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	var req ceremonyReq
	if !readJSON(w, r, &req) {
		return
	}
	c := s.ceremonies.take(req.Ceremony, "register")
	if c == nil || c.sessKey != sessTokenKey(r) || c.userID != sess.UserID {
		jsonErr(w, http.StatusBadRequest, "that attempt expired; try again")
		return
	}
	cred, err := s.finishRegistration(r, c, req.Credential)
	if err == nil {
		err = s.saveCredential(sess.UserID, cred, cleanPasskeyName(req.Name))
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("passkey added", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- set up a passkey from an invite link (public) ----

func (s *Server) handleInvitePasskeyBegin(w http.ResponseWriter, r *http.Request) {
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
	s.beginRegistration(w, r, u.ID, &ceremony{kind: "invite", inviteHash: hashInvite(req.Token)})
}

func (s *Server) handleInvitePasskeyFinish(w http.ResponseWriter, r *http.Request) {
	keys, ok := s.inviteGuard(w, r)
	if !ok {
		return
	}
	var req ceremonyReq
	if !readJSON(w, r, &req) {
		return
	}
	c := s.ceremonies.take(req.Ceremony, "invite")
	if c == nil || !auth.ConstantEqual(c.inviteHash, hashInvite(req.Token)) {
		s.badInvite(w, keys)
		return
	}
	cred, err := s.finishRegistration(r, c, req.Credential)
	if err != nil {
		s.fail(w, err)
		return
	}
	raw, err := json.Marshal(cred)
	if err != nil {
		s.fail(w, err)
		return
	}
	now := time.Now()
	u, err := s.consumeInvite(c.inviteHash, func(u *store.User) {
		if u.ID != c.userID {
			return
		}
		u.Passkeys = append(u.Passkeys, store.Passkey{ID: store.NewID(), Name: cleanPasskeyName(req.Name), CredID: b64.EncodeToString(cred.ID),
			Credential: raw, Synced: cred.Flags.BackupEligible, CreatedAt: now, LastUsed: &now})
	})
	if err != nil || u.ID != c.userID {
		s.badInvite(w, keys)
		return
	}
	s.sessions.DeleteUser(u.ID)
	s.Log.Info("passkey added from invite", "user", u.Username)
	jsonOut(w, http.StatusOK, s.issueSession(w, r, u, "passkey"))
}
