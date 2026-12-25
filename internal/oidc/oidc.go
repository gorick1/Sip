// Package oidc signs people in with a login system of their own (Pocket ID,
// Authentik, Keycloak…) over OpenID Connect: discovery, the authorization
// code flow with PKCE, and ID token checks. It keeps nothing.
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	_ "crypto/sha512" // SHA-384 for ES384
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	maxBody = 1 << 20
	skew    = 2 * time.Minute
)

// ErrClient means the login system doesn't accept the client ID or secret.
var ErrClient = errors.New("the login system doesn't accept this client ID or secret")

// Provider is what a login system publishes about itself.
type Provider struct {
	Issuer      string   `json:"issuer"`
	AuthURL     string   `json:"authorization_endpoint"`
	TokenURL    string   `json:"token_endpoint"`
	JWKSURL     string   `json:"jwks_uri"`
	TokenAuth   []string `json:"token_endpoint_auth_methods_supported"`
	PKCEMethods []string `json:"code_challenge_methods_supported"`
}

// Client is SipDeck's entry in the login system.
type Client struct{ ID, Secret string }

// Request is one sign-in under way. Keep it on the server.
type Request struct{ State, Nonce, Verifier, Redirect string }

// Claims are the parts of an ID token SipDeck uses.
type Claims struct {
	Issuer   string
	Subject  string
	Name     string    // something a person recognises: user name, e-mail or name
	AuthTime time.Time // zero when the login system didn't say
}

func random() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// NewRequest makes the secrets for one sign-in.
func NewRequest(redirect string) Request {
	return Request{State: random(), Nonce: random(), Verifier: random(), Redirect: redirect}
}

// httpClient never follows redirects: a login system's published addresses
// answer directly, and following one could carry the secret elsewhere.
var httpClient = &http.Client{
	Timeout:       10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// CheckURL accepts https addresses, and http ones only on this computer.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || len(raw) > 500 {
		return errors.New("the address must look like https://id.example.com")
	}
	if u.Scheme == "https" {
		return nil
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || err == nil && ip.Unmap().IsLoopback()) {
		return nil
	}
	return errors.New("the address must start with https://")
}

func do(req *http.Request) (int, []byte, error) {
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address and its query
		}
		return 0, nil, fmt.Errorf("couldn't reach the login system: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return 0, nil, fmt.Errorf("couldn't read the login system's answer: %w", err)
	}
	if len(b) > maxBody {
		return 0, nil, errors.New("the login system's answer is too large")
	}
	return resp.StatusCode, b, nil
}

func getJSON(ctx context.Context, addr string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return err
	}
	code, b, err := do(req)
	if err != nil {
		return err
	}
	if code != http.StatusOK || json.Unmarshal(b, v) != nil {
		return fmt.Errorf("no login system answered at that address (HTTP %d)", code)
	}
	return nil
}

// Discover reads the login system's settings.
func Discover(ctx context.Context, issuer string) (*Provider, error) {
	if err := CheckURL(issuer); err != nil {
		return nil, err
	}
	var p Provider
	if err := getJSON(ctx, strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration", &p); err != nil {
		return nil, err
	}
	if strings.TrimRight(p.Issuer, "/") != strings.TrimRight(issuer, "/") {
		return nil, fmt.Errorf("that login system says its address is %.200s; use that one", p.Issuer)
	}
	for _, u := range []string{p.AuthURL, p.TokenURL, p.JWKSURL} {
		if CheckURL(u) != nil {
			return nil, errors.New("the login system's published settings aren't usable")
		}
	}
	if len(p.PKCEMethods) > 0 && !slices.Contains(p.PKCEMethods, "S256") {
		return nil, errors.New("the login system doesn't support PKCE with S256")
	}
	return &p, nil
}

// StartURL is the page to send the person to. fresh asks them to prove who
// they are again, even if the login system remembers them.
func (p *Provider) StartURL(c Client, r Request, fresh bool) string {
	sum := sha256.Sum256([]byte(r.Verifier))
	q := url.Values{
		"response_type": {"code"}, "client_id": {c.ID}, "redirect_uri": {r.Redirect}, "scope": {"openid profile email"},
		"state": {r.State}, "nonce": {r.Nonce},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	if fresh {
		q.Set("prompt", "login")
		q.Set("max_age", "0")
	}
	sep := "?"
	if strings.Contains(p.AuthURL, "?") {
		sep = "&"
	}
	return p.AuthURL + sep + q.Encode()
}

// token trades a code for an ID token; code is the OAuth error, if any.
func (p *Provider) token(ctx context.Context, c Client, form url.Values) (idToken, code string, err error) {
	form.Set("grant_type", "authorization_code")
	basic := c.Secret != "" && (len(p.TokenAuth) == 0 || slices.Contains(p.TokenAuth, "client_secret_basic"))
	if !basic {
		form.Set("client_id", c.ID)
		if c.Secret != "" {
			form.Set("client_secret", c.Secret)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if basic {
		req.SetBasicAuth(url.QueryEscape(c.ID), url.QueryEscape(c.Secret))
	}
	status, b, err := do(req)
	if err != nil {
		return "", "", err
	}
	var out struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(b, &out)
	if status != http.StatusOK || out.IDToken == "" {
		if out.Error == "invalid_client" || out.Error == "unauthorized_client" || status == http.StatusUnauthorized {
			return "", out.Error, ErrClient
		}
		return "", out.Error, fmt.Errorf("the login system refused the sign-in (HTTP %d, %.60q)", status, out.Error)
	}
	return out.IDToken, "", nil
}

// CheckClient tries the client ID and secret with a made-up code. sure is
// false when the answer doesn't settle whether they are right.
func (p *Provider) CheckClient(ctx context.Context, c Client, redirect string) (sure bool, err error) {
	_, code, err := p.token(ctx, c, url.Values{"code": {random()}, "redirect_uri": {redirect}, "code_verifier": {random()}})
	if errors.Is(err, ErrClient) {
		return true, err
	}
	return code == "invalid_grant", nil
}

// Finish trades the code for the person's identity, fully checked.
func (p *Provider) Finish(ctx context.Context, c Client, r Request, code string) (*Claims, error) {
	if code == "" || len(code) > 4000 {
		return nil, errors.New("the login system sent no code")
	}
	raw, _, err := p.token(ctx, c, url.Values{"code": {code}, "redirect_uri": {r.Redirect}, "code_verifier": {r.Verifier}})
	if err != nil {
		return nil, err
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := getJSON(ctx, p.JWKSURL, &set); err != nil {
		return nil, fmt.Errorf("reading the login system's keys: %w", err)
	}
	return verify(raw, set.Keys, p.Issuer, c.ID, r.Nonce, time.Now())
}

// ---- ID tokens ----

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func b64int(s string) *big.Int {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return new(big.Int)
	}
	return new(big.Int).SetBytes(b)
}

// checkSig reports whether k signed the input with alg.
func (k jwk) checkSig(alg string, input, sig []byte) bool {
	if k.Use != "" && k.Use != "sig" || k.Alg != "" && k.Alg != alg {
		return false
	}
	hash, curve, crv := crypto.SHA256, elliptic.P256(), "P-256"
	if alg == "ES384" {
		hash, curve, crv = crypto.SHA384, elliptic.P384(), "P-384"
	}
	hh := hash.New()
	hh.Write(input)
	sum := hh.Sum(nil)
	switch alg {
	case "RS256", "PS256":
		n, e := b64int(k.N), b64int(k.E)
		if k.Kty != "RSA" || n.BitLen() < 2048 || n.BitLen() > 8192 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31-1 {
			return false
		}
		pub := &rsa.PublicKey{N: n, E: int(e.Int64())}
		if alg == "PS256" {
			return rsa.VerifyPSS(pub, hash, sum, sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) == nil
		}
		return rsa.VerifyPKCS1v15(pub, hash, sum, sig) == nil
	case "ES256", "ES384":
		size := (curve.Params().BitSize + 7) / 8
		if k.Kty != "EC" || k.Crv != crv || len(sig) != 2*size {
			return false
		}
		x, y := b64int(k.X), b64int(k.Y)
		if x.BitLen() > size*8 || y.BitLen() > size*8 {
			return false
		}
		point := append([]byte{4}, x.FillBytes(make([]byte, size))...)
		pub, err := ecdsa.ParseUncompressedPublicKey(curve, append(point, y.FillBytes(make([]byte, size))...))
		if err != nil {
			return false
		}
		return ecdsa.Verify(pub, sum, new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:]))
	}
	return false
}

// audience is one string or a list of them.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = audience{one}
		return nil
	}
	return json.Unmarshal(b, (*[]string)(a))
}

func unix(f float64) time.Time {
	if f <= 0 || f > 1e11 {
		return time.Time{}
	}
	return time.Unix(int64(f), 0)
}

func verify(raw string, keys []jwk, issuer, clientID, nonce string, now time.Time) (*Claims, error) {
	bad := func(why string) (*Claims, error) {
		return nil, errors.New("the login system's answer didn't check out: " + why)
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return bad("not a signed token")
	}
	var dec [3][]byte
	for i, s := range parts {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			return bad("not a signed token")
		}
		dec[i] = b
	}
	var head struct {
		Alg  string   `json:"alg"`
		Kid  string   `json:"kid"`
		Crit []string `json:"crit"`
	}
	if json.Unmarshal(dec[0], &head) != nil || len(head.Crit) > 0 {
		return bad("not a signed token")
	}
	if !slices.Contains([]string{"RS256", "PS256", "ES256", "ES384"}, head.Alg) {
		return bad(fmt.Sprintf("it is signed with %.20q; use RS256 or ES256", head.Alg))
	}
	input := []byte(parts[0] + "." + parts[1])
	if !slices.ContainsFunc(keys, func(k jwk) bool {
		return (head.Kid == "" || k.Kid == "" || k.Kid == head.Kid) && k.checkSig(head.Alg, input, dec[2])
	}) {
		return bad("wrong signature")
	}
	var c struct {
		Iss      string   `json:"iss"`
		Sub      string   `json:"sub"`
		Aud      audience `json:"aud"`
		Azp      string   `json:"azp"`
		Exp      float64  `json:"exp"`
		Iat      float64  `json:"iat"`
		Nbf      float64  `json:"nbf"`
		Nonce    string   `json:"nonce"`
		AuthTime float64  `json:"auth_time"`
		User     string   `json:"preferred_username"`
		Email    string   `json:"email"`
		Name     string   `json:"name"`
	}
	if err := json.Unmarshal(dec[1], &c); err != nil {
		return bad("unreadable")
	}
	switch {
	case c.Iss != issuer:
		return bad("wrong issuer")
	case !slices.Contains(c.Aud, clientID) || c.Azp != "" && c.Azp != clientID || len(c.Aud) > 1 && c.Azp == "":
		return bad("meant for another app")
	case c.Exp <= 0 || now.After(unix(c.Exp).Add(skew)):
		return bad("expired; check that both clocks are right")
	case c.Iat > 0 && unix(c.Iat).After(now.Add(skew)), c.Nbf > 0 && unix(c.Nbf).After(now.Add(skew)):
		return bad("made in the future; check that both clocks are right")
	case nonce == "" || c.Nonce != nonce:
		return bad("wrong nonce")
	case c.Sub == "" || len(c.Sub) > 255:
		return bad("no user")
	}
	out := &Claims{Issuer: c.Iss, Subject: c.Sub, AuthTime: unix(c.AuthTime)}
	for _, n := range []string{c.User, c.Email, c.Name} {
		if out.Name = cleanName(n); out.Name != "" {
			break
		}
	}
	return out, nil
}

// cleanName keeps a short printable name, or nothing.
func cleanName(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 100 || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || r == 0xfffd }) {
		return ""
	}
	return s
}
