// Package fake is a stand-in for the parts of Telnyx's API SipDeck uses, for
// tests. It listens only on a local address and records every request.
package fake

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// Req is one request the fake saw.
type Req struct {
	Method, Path, Query string
}

// Number is a phone number on the fake account.
type Number struct {
	ID, E164, ConnectionID, ConnectionName string
	EmergencyEnabled                       bool
	EmergencyAddressID                     string
}

// Conn is a connection on the fake account.
type Conn struct {
	ID, Name, ProfileID string
	Credential          bool
}

// Profile is an outbound voice profile.
type Profile struct{ ID, Name string }

// Telnyx is the fake.
type Telnyx struct {
	*httptest.Server
	mu sync.Mutex

	Reqs     []Req
	Numbers  []*Number
	Conns    map[string]*Conn
	Profiles []Profile
	APIKeys  map[string]bool

	// Failure switches.
	FailPatch    int  // fail this many PATCH calls with a 500
	FailCreate   bool // fail connection creation
	Registered   int  // how many OAuth clients were registered
	ForgetClient bool // act as if every registered client were unknown
	// ForgetClientTimes answers the next this-many authorize calls as if the
	// client were unknown (then behaves normally).
	ForgetClientTimes int
	// FailPatchApplied applies this many PATCH calls, then answers 500 anyway.
	FailPatchApplied int

	clients map[string]string // client id -> redirect uri
	codes   map[string]codeInfo
	access  map[string]bool
	refresh map[string]bool
	seq     int

	// Revoked gets each token sent to /v2/oauth/revoke.
	Revoked chan string
	// Tokens handed out (so tests can search for them).
	TokensGiven []string
	// ExpiresIn is the token life reported, in seconds (0 = 3600).
	ExpiresIn int
}

type codeInfo struct{ challenge, redirect string }

func build() *Telnyx {
	return &Telnyx{Conns: map[string]*Conn{}, APIKeys: map[string]bool{}, clients: map[string]string{}, codes: map[string]codeInfo{},
		access: map[string]bool{}, refresh: map[string]bool{}, Revoked: make(chan string, 20)}
}

// New starts a fake. Close it with Close.
func New() *Telnyx {
	t := build()
	t.Server = httptest.NewServer(http.HandlerFunc(t.serve))
	return t
}

// Listen starts a fake on a fixed local address (for the browser suite).
func Listen(addr string) (*Telnyx, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	t := build()
	t.Server = httptest.NewUnstartedServer(http.HandlerFunc(t.serve))
	t.Server.Listener.Close()
	t.Server.Listener = l
	t.Server.Start()
	return t, nil
}

// AddNumber puts a number on the account. conn may be a connection id or "".
func (t *Telnyx) AddNumber(id, e164, conn string) *Number {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := &Number{ID: id, E164: e164, ConnectionID: conn, EmergencyEnabled: true, EmergencyAddressID: "addr-1"}
	if c := t.Conns[conn]; c != nil {
		n.ConnectionName = c.Name
	}
	t.Numbers = append(t.Numbers, n)
	return n
}

// AddConn puts a connection on the account.
func (t *Telnyx) AddConn(id, name, profile string, credential bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Conns[id] = &Conn{ID: id, Name: name, ProfileID: profile, Credential: credential}
}

// Requests returns a copy of what the fake has seen.
func (t *Telnyx) Requests() []Req {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Req(nil), t.Reqs...)
}

// Writes returns the requests that could change something (not GETs).
func (t *Telnyx) Writes() []Req {
	var out []Req
	for _, r := range t.Requests() {
		if r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

// Count counts requests with this method whose path starts with prefix.
func (t *Telnyx) Count(method, prefix string) int {
	n := 0
	for _, r := range t.Requests() {
		if r.Method == method && strings.HasPrefix(r.Path, prefix) {
			n++
		}
	}
	return n
}

// Number finds a number by id.
func (t *Telnyx) NumberByID(id string) *Number {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, n := range t.Numbers {
		if n.ID == id {
			c := *n
			return &c
		}
	}
	return nil
}

// SetE164 changes a number's phone number.
func (t *Telnyx) SetE164(id, e164 string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, n := range t.Numbers {
		if n.ID == id {
			n.E164 = e164
		}
	}
}

// ForgetClientNext makes the next n authorize calls say the client is unknown.
func (t *Telnyx) ForgetClientNext(n int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ForgetClientTimes = n
}

// Drop makes the fake forget a connection (as if deleted in the portal).
func (t *Telnyx) Drop(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.Conns, id)
}

func (t *Telnyx) next(p string) string {
	t.seq++
	return fmt.Sprintf("%s-%d", p, t.seq)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (t *Telnyx) serve(w http.ResponseWriter, r *http.Request) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Reqs = append(t.Reqs, Req{r.Method, r.URL.Path, r.URL.RawQuery})
	p := r.URL.Path
	switch {
	case p == "/v2/oauth/register" && r.Method == http.MethodPost:
		var in struct {
			RedirectURIs []string `json:"redirect_uris"`
			AuthMethod   string   `json:"token_endpoint_auth_method"`
			Scope        string   `json:"scope"`
			Name         string   `json:"client_name"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if len(in.RedirectURIs) != 1 || in.AuthMethod != "none" || in.Name != "SipDeck" || in.Scope != "voice.read voice.write numbers.read numbers.write" {
			writeJSON(w, 400, map[string]string{"error": "invalid_client_metadata"})
			return
		}
		id := t.next("client")
		t.clients[id] = in.RedirectURIs[0]
		t.Registered++
		writeJSON(w, 201, map[string]any{"client_id": id})
		return
	case p == "/v2/oauth/authorize" && r.Method == http.MethodGet:
		q := r.URL.Query()
		red, ok := t.clients[q.Get("client_id")]
		if t.ForgetClientTimes > 0 {
			t.ForgetClientTimes--
			ok = false
		}
		if !ok || t.ForgetClient {
			writeJSON(w, 404, map[string]string{"error": "client not found"})
			return
		}
		if q.Get("redirect_uri") != red || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" ||
			q.Get("scope") != "voice.read voice.write numbers.read numbers.write" {
			writeJSON(w, 400, map[string]string{"error": "invalid_request"})
			return
		}
		code := t.next("code")
		t.codes[code] = codeInfo{q.Get("code_challenge"), red}
		u, _ := url.Parse(red)
		uq := u.Query()
		uq.Set("code", code)
		uq.Set("state", q.Get("state"))
		u.RawQuery = uq.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
		return
	case p == "/v2/oauth/token" && r.Method == http.MethodPost:
		r.ParseForm()
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			ci, ok := t.codes[r.PostForm.Get("code")]
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if !ok || ci.challenge != base64.RawURLEncoding.EncodeToString(sum[:]) || ci.redirect != r.PostForm.Get("redirect_uri") {
				writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
				return
			}
			delete(t.codes, r.PostForm.Get("code"))
		case "refresh_token":
			if !t.refresh[r.PostForm.Get("refresh_token")] {
				writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
				return
			}
		default:
			writeJSON(w, 400, map[string]string{"error": "unsupported_grant_type"})
			return
		}
		a, rf := t.next("access"), t.next("refresh")
		t.access[a], t.refresh[rf] = true, true
		t.TokensGiven = append(t.TokensGiven, a, rf)
		exp := t.ExpiresIn
		if exp == 0 {
			exp = 3600
		}
		writeJSON(w, 200, map[string]any{"access_token": a, "refresh_token": rf, "token_type": "Bearer", "expires_in": exp})
		return
	case p == "/v2/oauth/revoke" && r.Method == http.MethodPost:
		r.ParseForm()
		tok := r.PostForm.Get("token")
		delete(t.access, tok)
		delete(t.refresh, tok)
		select {
		case t.Revoked <- tok:
		default:
		}
		writeJSON(w, 200, map[string]any{})
		return
	}

	// Everything else needs a good bearer credential.
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !t.access[tok] && !t.APIKeys[tok] {
		writeJSON(w, 401, map[string]any{"errors": []map[string]string{{"title": "Unauthorized", "detail": "bad credential " + tok}}})
		return
	}
	switch {
	case p == "/v2/phone_numbers" && r.Method == http.MethodGet:
		size, _ := strconv.Atoi(r.URL.Query().Get("page[size]"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page[number]"))
		if size <= 0 {
			size = 20
		}
		if page <= 0 {
			page = 1
		}
		pages := (len(t.Numbers) + size - 1) / size
		if pages == 0 {
			pages = 1
		}
		var data []map[string]any
		for i := (page - 1) * size; i < len(t.Numbers) && i < page*size; i++ {
			n := t.Numbers[i]
			data = append(data, map[string]any{"id": n.ID, "phone_number": n.E164, "connection_id": nullable(n.ConnectionID),
				"connection_name": n.ConnectionName, "emergency_enabled": n.EmergencyEnabled, "emergency_address_id": nullable(n.EmergencyAddressID)})
		}
		writeJSON(w, 200, map[string]any{"data": data, "meta": map[string]any{"page_number": page, "total_pages": pages}})
	case strings.HasPrefix(p, "/v2/phone_numbers/") && r.Method == http.MethodPatch:
		id := strings.TrimPrefix(p, "/v2/phone_numbers/")
		var in struct {
			ConnectionID string `json:"connection_id"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &in)
		if t.FailPatch > 0 {
			t.FailPatch--
			writeJSON(w, 500, map[string]any{"errors": []map[string]string{{"title": "boom"}}})
			return
		}
		for _, n := range t.Numbers {
			if n.ID == id {
				n.ConnectionID = in.ConnectionID
				n.ConnectionName = ""
				if c := t.Conns[in.ConnectionID]; c != nil {
					n.ConnectionName = c.Name
				}
				if t.FailPatchApplied > 0 {
					t.FailPatchApplied--
					writeJSON(w, 500, map[string]any{"errors": []map[string]string{{"title": "applied, but the answer was lost"}}})
					return
				}
				writeJSON(w, 200, map[string]any{"data": map[string]any{"id": n.ID}})
				return
			}
		}
		writeJSON(w, 404, map[string]any{})
	case p == "/v2/outbound_voice_profiles" && r.Method == http.MethodGet:
		var data []map[string]string
		for _, pr := range t.Profiles {
			data = append(data, map[string]string{"id": pr.ID, "name": pr.Name})
		}
		writeJSON(w, 200, map[string]any{"data": data, "meta": map[string]any{"total_pages": 1}})
	case strings.HasPrefix(p, "/v2/connections/") && r.Method == http.MethodGet:
		if c := t.Conns[strings.TrimPrefix(p, "/v2/connections/")]; c != nil {
			writeJSON(w, 200, map[string]any{"data": map[string]any{"id": c.ID, "connection_name": c.Name, "outbound": map[string]any{"outbound_voice_profile_id": c.ProfileID}}})
			return
		}
		writeJSON(w, 404, map[string]any{})
	case strings.HasPrefix(p, "/v2/credential_connections/") && r.Method == http.MethodGet:
		if c := t.Conns[strings.TrimPrefix(p, "/v2/credential_connections/")]; c != nil && c.Credential {
			writeJSON(w, 200, map[string]any{"data": map[string]any{"id": c.ID, "connection_name": c.Name, "outbound": map[string]any{"outbound_voice_profile_id": c.ProfileID}}})
			return
		}
		writeJSON(w, 404, map[string]any{})
	case p == "/v2/credential_connections" && r.Method == http.MethodGet:
		want := strings.ToLower(r.URL.Query().Get("filter[connection_name][contains]"))
		var data []map[string]string
		for _, c := range t.Conns {
			if c.Credential && strings.Contains(strings.ToLower(c.Name), want) {
				data = append(data, map[string]string{"id": c.ID, "connection_name": c.Name})
			}
		}
		writeJSON(w, 200, map[string]any{"data": data, "meta": map[string]any{"total_pages": 1}})
	case p == "/v2/credential_connections" && r.Method == http.MethodPost:
		var in struct {
			Name     string `json:"connection_name"`
			User     string `json:"user_name"`
			Password string `json:"password"`
			Active   bool   `json:"active"`
			Outbound struct {
				Profile string `json:"outbound_voice_profile_id"`
			} `json:"outbound"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if t.FailCreate {
			writeJSON(w, 500, map[string]any{"errors": []map[string]string{{"title": "boom"}}})
			return
		}
		if in.Name == "" || len(in.User) < 4 || len(in.User) > 32 || len(in.Password) < 8 || len(in.Password) > 128 || !in.Active {
			writeJSON(w, 422, map[string]any{"errors": []map[string]string{{"title": "invalid", "detail": "bad connection " + in.Password}}})
			return
		}
		id := t.next("conn")
		t.Conns[id] = &Conn{ID: id, Name: in.Name, ProfileID: in.Outbound.Profile, Credential: true}
		writeJSON(w, 201, map[string]any{"data": map[string]any{"id": id}})
	default:
		writeJSON(w, 404, map[string]any{})
	}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
