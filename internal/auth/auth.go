// Package auth implements password hashing, server-side sessions and
// login throttling for the admin UI.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// Argon2id parameters (OWASP-recommended range).
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 2
	argonKeyLen  = 32
	saltLen      = 16
)

// hashSem bounds concurrent Argon2 computations so login floods can't
// exhaust memory (each one uses 64 MiB).
var hashSem = make(chan struct{}, 2)

func HashPassword(pw string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hashSem <- struct{}{}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	<-hashSem
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// dummyHash is verified against when the user does not exist, so response
// timing does not reveal which usernames are valid.
var dummyHash, _ = HashPassword("sipdeck-timing-equaliser")

func VerifyPassword(encoded, pw string) bool {
	if encoded == "" {
		encoded = dummyHash
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	if m > 256*1024 || t > 10 || p > 8 || p == 0 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil || len(want) == 0 || len(want) > 64 {
		return false
	}
	hashSem <- struct{}{}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	<-hashSem
	return subtle.ConstantTimeCompare(got, want) == 1
}

// CheckPasswordPolicy enforces a minimum length and rejects trivial input.
func CheckPasswordPolicy(pw, username string) error {
	if len(pw) < 12 {
		return errors.New("password must be at least 12 characters")
	}
	if len(pw) > 256 {
		return errors.New("password is too long")
	}
	if strings.EqualFold(pw, username) || strings.Contains(strings.ToLower(pw), "password") {
		return errors.New("password is too easy to guess")
	}
	return nil
}

// ---- sessions ----

const (
	IdleTimeout     = 30 * time.Minute
	AbsoluteTimeout = 12 * time.Hour
	CookieName      = "__Host-sipdeck"
	CookieNameHTTP  = "sipdeck" // used only when TLS is terminated by a local proxy
)

// ReauthWindow is how long after signing in (or confirming it's you) a
// session may change sign-in methods, users and sign-in settings.
const ReauthWindow = 10 * time.Minute

type Session struct {
	ID       string // public identifier (not the token)
	UserID   string
	Username string
	CSRF     string
	Created  time.Time
	LastSeen time.Time
	AuthAt   time.Time // last time the user proved who they are
	Method   string    // password | invite
	IP       string
	Agent    string
}

// Recent reports whether the user authenticated within ReauthWindow.
func (s *Session) Recent() bool { return time.Since(s.AuthAt) < ReauthWindow }

type Sessions struct {
	mu sync.Mutex
	m  map[string]*Session // key: sha256(token) hex
	// OnEnd, if set, hears the public id of every session that ends (signed
	// out, revoked or expired). It must not block or call back into Sessions.
	OnEnd func(sessionID string)
}

// ended tells OnEnd. Callers hold s.mu.
func (s *Sessions) ended(v *Session) {
	if s.OnEnd != nil {
		s.OnEnd(v.ID)
	}
}

// Alive reports whether a session with this public id still exists.
func (s *Sessions) Alive(id string) bool { return s.Username(id) != "" }

// Username returns the user name of a live session by its public id, or "".
func (s *Sessions) Username(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, v := range s.m {
		if v.ID == id && s.valid(v, now) {
			return v.Username
		}
	}
	return ""
}

func NewSessions() *Sessions {
	s := &Sessions{m: map[string]*Session{}}
	go s.gc()
	return s
}

// TokenKey is the map key for a token (its SHA-256). Handlers may keep it to
// find the session again later without holding the token itself.
func TokenKey(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

func randToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// RandomToken returns 32 random bytes, base64url-encoded.
func RandomToken() string { return randToken() }

// Create returns a new session token (to put in the cookie).
func (s *Sessions) Create(userID, username, method, ip, agent string) (string, *Session) {
	tok := randToken()
	now := time.Now()
	if len(agent) > 200 {
		agent = agent[:200]
	}
	sess := &Session{ID: randToken()[:16], UserID: userID, Username: username, CSRF: randToken(), Created: now, LastSeen: now,
		AuthAt: now, Method: method, IP: ip, Agent: agent}
	s.mu.Lock()
	s.m[TokenKey(tok)] = sess
	s.mu.Unlock()
	cp := *sess
	return tok, &cp
}

func (s *Sessions) valid(sess *Session, now time.Time) bool {
	return now.Sub(sess.LastSeen) <= IdleTimeout && now.Sub(sess.Created) <= AbsoluteTimeout
}

// Get validates a token and refreshes its idle timer.
func (s *Sessions) Get(tok string) *Session {
	if len(tok) < 20 || len(tok) > 100 {
		return nil
	}
	return s.GetKey(TokenKey(tok), true)
}

// GetKey looks a session up by TokenKey.
func (s *Sessions) GetKey(k string, touch bool) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.m[k]
	if !ok {
		return nil
	}
	now := time.Now()
	if !s.valid(sess, now) {
		delete(s.m, k)
		s.ended(sess)
		return nil
	}
	if touch {
		sess.LastSeen = now
	}
	cp := *sess
	return &cp
}

// MarkAuth records that the session's user just proved who they are.
func (s *Sessions) MarkAuth(k string) {
	s.mu.Lock()
	if sess, ok := s.m[k]; ok {
		sess.AuthAt = time.Now()
	}
	s.mu.Unlock()
}

// ForgetAuth makes all of a user's sessions confirm who they are again
// before sensitive changes.
func (s *Sessions) ForgetAuth(userID string) {
	s.mu.Lock()
	for _, v := range s.m {
		if v.UserID == userID || userID == "" {
			v.AuthAt = time.Time{}
		}
	}
	s.mu.Unlock()
}

func (s *Sessions) Delete(tok string) {
	s.mu.Lock()
	if v, ok := s.m[TokenKey(tok)]; ok {
		delete(s.m, TokenKey(tok))
		s.ended(v)
	}
	s.mu.Unlock()
}

// List returns copies of a user's live sessions, newest activity first.
func (s *Sessions) List(userID string) []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var out []Session
	for _, v := range s.m {
		if v.UserID == userID && s.valid(v, now) {
			out = append(out, *v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

// DeleteID revokes one of a user's sessions by its public ID.
func (s *Sessions) DeleteID(userID, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.m {
		if v.UserID == userID && v.ID == id {
			delete(s.m, k)
			s.ended(v)
			return true
		}
	}
	return false
}

// DeleteUser revokes every session of a user (password change, removal),
// except the session IDs listed in keep.
func (s *Sessions) DeleteUser(userID string, keep ...string) {
	s.mu.Lock()
	for k, v := range s.m {
		if v.UserID == userID && !slices.Contains(keep, v.ID) {
			delete(s.m, k)
			s.ended(v)
		}
	}
	s.mu.Unlock()
}

func (s *Sessions) gc() {
	for range time.Tick(5 * time.Minute) {
		now := time.Now()
		s.mu.Lock()
		for k, v := range s.m {
			if !s.valid(v, now) {
				delete(s.m, k)
				s.ended(v)
			}
		}
		s.mu.Unlock()
	}
}

// ConstantEqual compares two strings in constant time.
func ConstantEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ---- login throttling ----

// Limiter tracks failed logins per key (client IP and username) and imposes
// an exponentially growing lockout after a few failures.
type Limiter struct {
	mu sync.Mutex
	m  map[string]*attempts
}

type attempts struct {
	fails       int
	lockedUntil time.Time
	last        time.Time
}

func NewLimiter() *Limiter {
	l := &Limiter{m: map[string]*attempts{}}
	go func() {
		for range time.Tick(10 * time.Minute) {
			l.mu.Lock()
			for k, a := range l.m {
				if time.Since(a.last) > 24*time.Hour {
					delete(l.m, k)
				}
			}
			l.mu.Unlock()
		}
	}()
	return l
}

const freeAttempts = 5

// Allowed reports whether a login may be attempted now, and if not, for how long to wait.
func (l *Limiter) Allowed(keys ...string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for _, k := range keys {
		if a, ok := l.m[k]; ok && now.Before(a.lockedUntil) {
			return false, a.lockedUntil.Sub(now).Round(time.Second)
		}
	}
	return true, 0
}

func (l *Limiter) Fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	for _, k := range keys {
		a, ok := l.m[k]
		if !ok || now.Sub(a.last) > time.Hour {
			a = &attempts{}
			l.m[k] = a
		}
		a.fails++
		a.last = now
		if a.fails >= freeAttempts {
			shift := a.fails - freeAttempts
			if shift > 6 {
				shift = 6
			}
			a.lockedUntil = now.Add(time.Minute << shift) // 1m … 64m
		}
	}
}

func (l *Limiter) Success(keys ...string) {
	l.mu.Lock()
	for _, k := range keys {
		delete(l.m, k)
	}
	l.mu.Unlock()
}
