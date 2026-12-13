// Package telnyxline signs in to a person's own Telnyx account and makes the
// phone line SipDeck needs there. SipDeck ships with no key, no OAuth client
// and no secret: each box registers its own public OAuth client (PKCE, no
// shared secret) and keeps whatever it is given in memory only.
package telnyxline

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBase is where Telnyx lives. Tests replace it.
const DefaultBase = "https://api.telnyx.com"

// Scopes is exactly what SipDeck asks for, and nothing more.
const Scopes = "voice.read voice.write numbers.read numbers.write"

// ErrClientUnknown means Telnyx doesn't know the saved OAuth client any more.
var ErrClientUnknown = errors.New("Telnyx doesn't know this SipDeck's sign-in client")

// errClientRejected is Telnyx saying it doesn't accept this OAuth client.
var errClientRejected = errors.New("Telnyx doesn't accept this SipDeck's sign-in client")

// ErrBadState is a callback that matches no waiting sign-in: unknown, used
// already, or too old.
var ErrBadState = errors.New("that sign-in link is no longer valid")

func baseOf(b string) string {
	if b == "" {
		return DefaultBase
	}
	return strings.TrimRight(b, "/")
}

var plain = &http.Client{Timeout: 15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func randString(n int, alphabet string) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("telnyxline: no randomness")
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

const urlSafe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~"

func challenge(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// Register asks Telnyx for a public OAuth client for this return address.
// The client id is public and may be stored.
func Register(ctx context.Context, baseURL, redirect string) (string, error) {
	return register(ctx, plain, baseURL, redirect)
}

func register(ctx context.Context, hc *http.Client, baseURL, redirect string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"client_name": "SipDeck", "redirect_uris": []string{redirect},
		"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
		"token_endpoint_auth_method": "none", "scope": Scopes,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseOf(baseURL)+"/v2/oauth/register", strings.NewReader(string(body)))
	if err != nil {
		return "", errors.New("the Telnyx address isn't valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", errors.New("couldn't reach Telnyx")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return "", errors.New("Telnyx wouldn't set up a sign-in for SipDeck")
	}
	var out struct {
		ClientID string `json:"client_id"`
	}
	if json.Unmarshal(b, &out) != nil || out.ClientID == "" || len(out.ClientID) > 200 {
		return "", errors.New("Telnyx's answer wasn't what SipDeck expected")
	}
	return out.ClientID, nil
}

type tokens struct {
	Access  string
	Refresh string
	Expires time.Duration // 0 = not stated
}

// tokenCall does one form POST to the token endpoint.
func tokenCall(ctx context.Context, hc *http.Client, baseURL string, form url.Values) (tokens, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseOf(baseURL)+"/v2/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokens{}, errors.New("the Telnyx address isn't valid")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return tokens{}, errors.New("couldn't reach Telnyx")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && (e.Error == "invalid_client" || e.Error == "unauthorized_client") {
			return tokens{}, errClientRejected
		}
		return tokens{}, errors.New("Telnyx wouldn't finish the sign-in")
	}
	var out struct {
		Access    string `json:"access_token"`
		Refresh   string `json:"refresh_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	if json.Unmarshal(b, &out) != nil || out.Access == "" {
		return tokens{}, errors.New("Telnyx's answer wasn't what SipDeck expected")
	}
	return tokens{Access: out.Access, Refresh: out.Refresh, Expires: time.Duration(out.ExpiresIn) * time.Second}, nil
}

// revoke tells Telnyx to forget a token. Best effort; nothing is reported.
func revoke(hc *http.Client, baseURL, clientID, token, hint string) {
	if token == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	form := url.Values{"token": {token}, "client_id": {clientID}, "token_type_hint": {hint}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseOf(baseURL)+"/v2/oauth/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if resp, err := hc.Do(req); err == nil {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
	}
}
