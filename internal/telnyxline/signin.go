package telnyxline

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// SignInLife is how long a sign-in is kept, whatever Telnyx's token says.
	SignInLife = time.Hour
	// pendingLife is how long a started sign-in waits for the person to come back.
	pendingLife = 10 * time.Minute
	maxPending  = 5 // per admin session
)

// Holder keeps Telnyx sign-ins in memory only. Nothing here is written to
// disk, to a log, to an error message or to a URL. Each sign-in belongs to
// the admin session that started it.
type Holder struct {
	BaseURL string
	Now     func() time.Time
	HTTP    *http.Client

	// OnFinish hears about each sign-in that was completed by the Telnyx
	// page, with the admin session it belongs to.
	OnFinish func(sessionID string)
	// Live says whether an admin session still exists; a sign-in that
	// finishes for a session that has ended is revoked, not kept.
	Live func(sessionID string) bool
	// OnClientRejected hears that Telnyx doesn't accept the OAuth client
	// registered for this return address, so it can be forgotten.
	OnClientRejected func(redirect string)

	once sync.Once

	mu      sync.Mutex
	pending map[string]*pendingSignIn // by state
	in      map[string]*signIn        // by admin session id
}

type pendingSignIn struct {
	session, redirect, clientID, verifier, ret string
	at                                         time.Time
}

type signIn struct {
	by        string // "signin" or "key"
	access    string // the OAuth access token, or the pasted API key
	refresh   string
	clientID  string
	tokenExp  time.Time  // when the access token stops working (zero = unknown)
	expires   time.Time  // when SipDeck forgets this sign-in
	refreshes sync.Mutex // guards access, refresh, tokenExp and dead
	dead      bool       // forgotten: never refresh or use again
}

func (h *Holder) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Holder) hc() *http.Client {
	if h.HTTP != nil {
		return h.HTTP
	}
	return plain
}

// sweep drops stale pending sign-ins. Callers hold h.mu.
// It returns the expired sign-ins; the caller revokes them after unlocking.
func (h *Holder) sweep() (expired []*signIn) {
	now := h.now()
	for id, s := range h.in {
		if !now.Before(s.expires) {
			delete(h.in, id)
			expired = append(expired, s)
		}
	}
	for k, p := range h.pending {
		if now.Sub(p.at) > pendingLife {
			delete(h.pending, k)
		}
	}
	return expired
}

// Register makes a public OAuth client for this return address, through the
// same base address and HTTP client as the rest of the sign-in.
func (h *Holder) Register(ctx context.Context, redirect string) (string, error) {
	return register(ctx, h.hc(), h.BaseURL, redirect)
}

// Start begins a sign-in for an admin session and returns the Telnyx page
// to send the person to. If Telnyx doesn't know clientID any more it answers
// ErrClientUnknown so the caller can register again.
func (h *Holder) Start(sessionID, redirect, clientID, ret string) (string, error) {
	verifier := randString(64, urlSafe)
	state := randString(32, urlSafe)
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "scope": {Scopes},
		"state": {state}, "code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"},
	}
	authURL := baseOf(h.BaseURL) + "/v2/oauth/authorize?" + q.Encode()

	// Ask Telnyx whether it knows this client before sending the person there.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if req, err := http.NewRequestWithContext(ctx, http.MethodGet, authURL, nil); err == nil {
		if resp, err := h.hc().Do(req); err == nil {
			resp.Body.Close()
			if c := resp.StatusCode; c == http.StatusNotFound || c == http.StatusBadRequest || c == http.StatusGone {
				return "", ErrClientUnknown
			}
		}
	}

	var expired []*signIn
	defer func() { h.revokeAll(expired) }() // after the lock is released
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pending == nil {
		h.pending = map[string]*pendingSignIn{}
	}
	expired = h.sweep()
	// At most maxPending per session: drop the oldest.
	for {
		n, oldest := 0, ""
		for k, p := range h.pending {
			if p.session != sessionID {
				continue
			}
			n++
			if oldest == "" || p.at.Before(h.pending[oldest].at) {
				oldest = k
			}
		}
		if n < maxPending {
			break
		}
		delete(h.pending, oldest)
	}
	h.pending[state] = &pendingSignIn{session: sessionID, redirect: redirect, clientID: clientID, verifier: verifier, ret: ret, at: h.now()}
	return authURL, nil
}

// take removes and returns a pending sign-in. A state works once.
func (h *Holder) take(state string) (*pendingSignIn, bool) {
	var expired []*signIn
	defer func() { h.revokeAll(expired) }() // after the lock is released
	h.mu.Lock()
	defer h.mu.Unlock()
	expired = h.sweep()
	p, ok := h.pending[state]
	if ok {
		delete(h.pending, state)
	}
	return p, ok
}

// Abort forgets a waiting sign-in that Telnyx answered with an error, and
// says where the person was heading.
// code is Telnyx's error code; one that blames the client forgets it.
func (h *Holder) Abort(state, code string) (ret string, ok bool) {
	p, ok := h.take(state)
	if !ok {
		return "", false
	}
	if (code == "invalid_client" || code == "unauthorized_client" || code == "invalid_request") && h.OnClientRejected != nil {
		h.OnClientRejected(p.redirect)
	}
	return p.ret, true
}

// Finish trades the code for a sign-in held under the session that started it.
func (h *Holder) Finish(ctx context.Context, state, code string) (string, error) {
	p, ok := h.take(state)
	if !ok {
		return "", ErrBadState
	}
	if code == "" || len(code) > 2000 {
		return p.ret, errors.New("Telnyx sent no code")
	}
	tk, err := tokenCall(ctx, h.hc(), h.BaseURL, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {p.redirect},
		"client_id": {p.clientID}, "code_verifier": {p.verifier},
	})
	if err != nil {
		if errors.Is(err, errClientRejected) && h.OnClientRejected != nil {
			h.OnClientRejected(p.redirect)
		}
		return p.ret, errors.New(h.scrubAll(err.Error(), code, p.verifier))
	}
	now := h.now()
	if h.Live != nil && !h.Live(p.session) {
		// The admin session ended while Telnyx was answering: don't keep it.
		h.revokeAsync(&signIn{by: "signin", access: tk.Access, refresh: tk.Refresh, clientID: p.clientID})
		return p.ret, errors.New("the SipDeck session ended")
	}
	s := &signIn{by: "signin", access: tk.Access, refresh: tk.Refresh, clientID: p.clientID, expires: now.Add(SignInLife)}
	if tk.Expires > 0 {
		s.tokenExp = now.Add(tk.Expires)
		if s.tokenExp.Before(s.expires) && tk.Refresh == "" {
			s.expires = s.tokenExp // no way to renew it: it ends with the token
		}
	}
	h.set(p.session, s)
	if h.OnFinish != nil {
		h.OnFinish(p.session)
	}
	return p.ret, nil
}

func (h *Holder) scrubAll(s string, extra ...string) string {
	for _, x := range extra {
		if x != "" {
			s = strings.ReplaceAll(s, x, "…")
		}
	}
	return s
}

// set stores a sign-in for a session, forgetting any earlier one.
func (h *Holder) set(sessionID string, s *signIn) {
	h.mu.Lock()
	if h.in == nil {
		h.in = map[string]*signIn{}
	}
	old := h.in[sessionID]
	h.in[sessionID] = s
	h.mu.Unlock()
	h.revokeAsync(old)
	h.once.Do(func() { go h.expireLoop() })
}

// UseKey checks a pasted API key and holds it for the session.
func (h *Holder) UseKey(ctx context.Context, sessionID, key string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 300 || strings.ContainsAny(key, " \t\r\n") {
		return errors.New("That doesn't look like a Telnyx API key")
	}
	s := &signIn{by: "key", access: key, expires: h.now().Add(SignInLife)}
	c := h.clientFor(s)
	if err := c.check(ctx); err != nil {
		if errors.Is(err, ErrUnauthorized) {
			return errors.New("Telnyx didn't accept that key")
		}
		return errors.New(h.scrubAll(err.Error(), key))
	}
	h.set(sessionID, s)
	return nil
}

// Client gives the session's Telnyx client and when its sign-in ends. It is
// not ok when there is no sign-in or it has ended (which forgets it).
func (h *Holder) Client(sessionID string) (*Client, time.Time, bool) {
	h.mu.Lock()
	s := h.in[sessionID]
	h.mu.Unlock()
	if s == nil {
		return nil, time.Time{}, false
	}
	if !h.now().Before(s.expires) {
		h.Forget(sessionID)
		return nil, time.Time{}, false
	}
	return h.clientFor(s), s.expires, true
}

// SignedInBy says how the session signed in to Telnyx ("signin" or "key"), or "".
func (h *Holder) SignedInBy(sessionID string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.in[sessionID]; s != nil {
		return s.by
	}
	return ""
}

// Forget ends a session's sign-in and any it was waiting for. An OAuth
// sign-in is revoked at Telnyx on a best-effort basis.
func (h *Holder) Forget(sessionID string) {
	h.mu.Lock()
	old := h.in[sessionID]
	delete(h.in, sessionID)
	for k, p := range h.pending {
		if p.session == sessionID {
			delete(h.pending, k)
		}
	}
	h.mu.Unlock()
	h.revokeAsync(old)
}

// expireLoop forgets sign-ins that reached their hour even if nobody asks.
func (h *Holder) expireLoop() {
	for range time.Tick(time.Minute) {
		h.mu.Lock()
		expired := h.sweep()
		h.mu.Unlock()
		h.revokeAll(expired)
	}
}

func (h *Holder) revokeAll(list []*signIn) {
	for _, s := range list {
		h.revokeAsync(s)
	}
}

func (h *Holder) revokeAsync(s *signIn) {
	if s == nil {
		return
	}
	s.refreshes.Lock()
	s.dead = true
	access, refresh, id, base, hc := s.access, s.refresh, s.clientID, h.BaseURL, h.hc()
	by := s.by
	s.refreshes.Unlock()
	if by != "signin" {
		return
	}
	go func() {
		revoke(hc, base, id, access, "access_token")
		revoke(hc, base, id, refresh, "refresh_token")
	}()
}

func (h *Holder) clientFor(s *signIn) *Client {
	return &Client{BaseURL: h.BaseURL, HTTP: h.HTTP,
		token: func(ctx context.Context) (string, error) { return h.bearer(ctx, s) },
		scrub: func(t string) string {
			s.refreshes.Lock()
			a, r := s.access, s.refresh
			s.refreshes.Unlock()
			return h.scrubAll(t, a, r)
		}}
}

// bearer returns a usable access token, renewing it first if it is about to end.
func (h *Holder) bearer(ctx context.Context, s *signIn) (string, error) {
	s.refreshes.Lock()
	defer s.refreshes.Unlock()
	if s.dead {
		return "", ErrUnauthorized
	}
	if s.by == "signin" && s.refresh != "" && !s.tokenExp.IsZero() && h.now().Add(time.Minute).After(s.tokenExp) {
		tk, err := tokenCall(ctx, h.hc(), h.BaseURL, url.Values{
			"grant_type": {"refresh_token"}, "refresh_token": {s.refresh}, "client_id": {s.clientID}})
		if err != nil {
			return "", ErrUnauthorized
		}
		s.access = tk.Access
		if tk.Refresh != "" {
			s.refresh = tk.Refresh
		}
		s.tokenExp = time.Time{}
		if tk.Expires > 0 {
			s.tokenExp = h.now().Add(tk.Expires)
		}
	}
	return s.access, nil
}
