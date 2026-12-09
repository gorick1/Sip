package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/qr"
	"github.com/gorick1/Sip/internal/store"
)

// Two-step sign-in (authenticator app codes + recovery codes).
//
// Signing in with a password for an account that has it turned on returns a
// short-lived ticket instead of a session; POST /api/login/totp exchanges
// ticket + code for the session. A ticket lasts 5 minutes, is tied to the
// address that got it, and allows 5 tries.

type totpTicket struct {
	userID, ip string
	expires    time.Time
	tries      int
}

type ticketStore struct {
	mu sync.Mutex
	m  map[string]*totpTicket // sha256(ticket) -> ticket
}

func ticketKey(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func (t *ticketStore) issue(userID, ip string) string {
	b := make([]byte, 32)
	rand.Read(b)
	tok := base64.RawURLEncoding.EncodeToString(b)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]*totpTicket{}
	}
	now := time.Now()
	for k, v := range t.m {
		if now.After(v.expires) {
			delete(t.m, k)
		}
	}
	t.m[ticketKey(tok)] = &totpTicket{userID: userID, ip: ip, expires: now.Add(5 * time.Minute)}
	return tok
}

// take returns the ticket's user if it is valid for ip, counting a try.
func (t *ticketStore) take(tok, ip string) (*totpTicket, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := ticketKey(tok)
	x, ok := t.m[k]
	if !ok || time.Now().After(x.expires) || x.ip != ip || x.tries >= 5 {
		if ok && (x.tries >= 5 || time.Now().After(x.expires)) {
			delete(t.m, k)
		}
		return nil, false
	}
	x.tries++
	return x, true
}

func (t *ticketStore) done(tok string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.m, ticketKey(tok))
}

func (s *Server) totpRoutes() {
	a := s.authed
	s.mux.HandleFunc("POST /api/login/totp", s.handleLoginTOTP)
	s.mux.HandleFunc("POST /api/totp/start", a(s.handleTOTPStart))
	s.mux.HandleFunc("POST /api/totp/enable", a(s.handleTOTPEnable))
	s.mux.HandleFunc("POST /api/totp/disable", a(s.handleTOTPDisable))
	s.mux.HandleFunc("POST /api/totp/recovery", a(s.handleTOTPRecovery))
	s.mux.HandleFunc("POST /api/users/{id}/totp/reset", a(s.handleTOTPReset))
}

// checkSecondFactor checks a 6-digit code or a recovery code for u and, if
// right, records it (step / used recovery code). It returns the method.
func (s *Server) checkSecondFactor(userID, code string) (string, bool) {
	method := ""
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			u := &st.Users[i]
			if u.ID != userID || u.TOTPSecret == "" {
				continue
			}
			c := strings.TrimSpace(code)
			if step, ok := auth.VerifyTOTP(u.TOTPSecret, c, time.Now(), u.TOTPStep); ok {
				u.TOTPStep = step
				method = "totp"
				return nil
			}
			if len(c) >= 8 && len(c) <= 12 {
				if left, ok := auth.UseRecovery(u.Recovery, c); ok {
					u.Recovery = left
					method = "recovery"
					return nil
				}
			}
		}
		return errWrongCode
	})
	return method, err == nil
}

var errWrongCode = &store.ValidationError{Msg: "That code isn't right."}

func (s *Server) handleLoginTOTP(w http.ResponseWriter, r *http.Request) {
	if !s.sameOrigin(r) {
		jsonErr(w, http.StatusForbidden, "cross-site request blocked")
		return
	}
	var req struct {
		Ticket string `json:"ticket"`
		Code   string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ip := s.clientIP(r)
	if len(req.Ticket) > 100 || len(req.Code) > 20 {
		jsonErr(w, http.StatusBadRequest, "invalid code")
		return
	}
	t, ok := s.totpTickets.take(req.Ticket, ip)
	if !ok {
		s.auditSignIn(r, "", "Sign-in code refused", false, "sign-in step expired; start again")
		jsonErr(w, http.StatusUnauthorized, "This sign-in has expired. Enter your password again.")
		return
	}
	u, found := s.userByID(t.userID)
	if !found {
		jsonErr(w, http.StatusUnauthorized, "This sign-in has expired. Enter your password again.")
		return
	}
	keys := []string{"ip:" + ip, "user:" + u.Username}
	if allowed, wait := s.limiter.Allowed(keys...); !allowed {
		s.totpTickets.done(req.Ticket)
		jsonErr(w, http.StatusTooManyRequests, "too many failed attempts; try again in "+wait.String())
		return
	}
	method, ok := s.checkSecondFactor(u.ID, req.Code)
	if !ok {
		s.limiter.Fail(keys...)
		s.auditSignIn(r, u.Username, "Sign-in failed", false, "wrong two-step code")
		jsonErr(w, http.StatusUnauthorized, "That code isn't right.")
		return
	}
	s.totpTickets.done(req.Ticket)
	s.limiter.Success(keys...)
	out := s.issueSession(w, r, u, method)
	if method == "recovery" {
		u, _ = s.userByID(u.ID)
		out["recovery_left"] = len(u.Recovery)
	}
	jsonOut(w, http.StatusOK, out)
}

func (s *Server) handleTOTPStart(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	secret := auth.NewTOTPSecret()
	var username string
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].TOTPPending = secret
				username = st.Users[i].Username
			}
		}
		return nil
	})
	if err != nil || username == "" {
		jsonErr(w, http.StatusUnauthorized, "session expired")
		return
	}
	uri := auth.TOTPURI(secret, username, "SipDeck")
	code, err := qr.Encode([]byte(uri))
	if err != nil {
		s.fail(w, err)
		return
	}
	img, err := code.PNG(6)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Grouped in fours for typing into an app by hand.
	var grouped []string
	for i := 0; i < len(secret); i += 4 {
		grouped = append(grouped, secret[i:min(i+4, len(secret))])
	}
	jsonOut(w, http.StatusOK, map[string]any{"qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(img),
		"secret": strings.Join(grouped, " "), "uri": uri})
}

func (s *Server) handleTOTPEnable(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireRecent(w, sess) {
		return
	}
	codes, hashes := auth.NewRecoveryCodes(10)
	err := s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			u := &st.Users[i]
			if u.ID != sess.UserID {
				continue
			}
			if u.TOTPPending == "" {
				return &store.ValidationError{Msg: "Start again: scan the new QR code first."}
			}
			step, ok := auth.VerifyTOTP(u.TOTPPending, req.Code, time.Now(), 0)
			if !ok {
				return &store.ValidationError{Msg: "That code isn't right. Check the phone's clock and try the newest code."}
			}
			u.TOTPSecret, u.TOTPPending, u.TOTPStep, u.Recovery = u.TOTPPending, "", step, hashes
			return nil
		}
		return &store.ValidationError{Msg: "session expired"}
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("two-step sign-in turned on", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireRecent(w, sess) {
		return
	}
	if _, ok := s.checkSecondFactor(sess.UserID, req.Code); !ok {
		jsonErr(w, http.StatusUnprocessableEntity, "That code isn't right.")
		return
	}
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].TOTPSecret, st.Users[i].TOTPStep, st.Users[i].Recovery = "", 0, nil
			}
		}
		return nil
	})
	s.Log.Warn("two-step sign-in turned off", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleTOTPRecovery(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireRecent(w, sess) {
		return
	}
	if _, ok := s.checkSecondFactor(sess.UserID, req.Code); !ok {
		jsonErr(w, http.StatusUnprocessableEntity, "That code isn't right.")
		return
	}
	codes, hashes := auth.NewRecoveryCodes(10)
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == sess.UserID {
				st.Users[i].Recovery = hashes
			}
		}
		return nil
	})
	jsonOut(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}

// handleTOTPReset turns two-step sign-in off for someone else (lost phone).
func (s *Server) handleTOTPReset(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	if !s.requireRecent(w, sess) {
		return
	}
	id := r.PathValue("id")
	if id == sess.UserID {
		jsonErr(w, http.StatusUnprocessableEntity, "Turn your own off from Two-step sign-in above, with a code.")
		return
	}
	found := false
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.Users {
			if st.Users[i].ID == id && st.Users[i].TOTPSecret != "" {
				st.Users[i].TOTPSecret, st.Users[i].TOTPStep, st.Users[i].Recovery, st.Users[i].TOTPPending = "", 0, nil, ""
				found = true
			}
		}
		return nil
	})
	if !found {
		jsonErr(w, http.StatusNotFound, "that account doesn't use two-step sign-in")
		return
	}
	s.Log.Warn("two-step sign-in reset for another account", "user", sess.Username, "target", id)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true})
}
