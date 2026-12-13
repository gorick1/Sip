// Package cloudflare signs in to a person's Cloudflare account the way
// "cloudflared tunnel login" does, and uses that permission to make, point
// and remove the tunnel SipDeck's public door is reached through.
//
// The sign-in leaves a certificate whose "ARGO TUNNEL TOKEN" block holds the
// account id, the chosen domain's zone id and an API token limited to that
// domain's tunnels. The API token is a secret: it is never logged or shown.
package cloudflare

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Cert is what the sign-in gives SipDeck.
type Cert struct {
	ZoneID    string `json:"zoneID"`
	AccountID string `json:"accountID"`
	APIToken  string `json:"apiToken"`
}

// ParseCert reads cloudflared's cert.pem.
func ParseCert(b []byte) (Cert, error) {
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			return Cert{}, errors.New("the Cloudflare sign-in file has no tunnel permission in it")
		}
		if blk.Type != "ARGO TUNNEL TOKEN" {
			continue
		}
		var c Cert
		if err := json.Unmarshal(blk.Bytes, &c); err != nil {
			return Cert{}, errors.New("the Cloudflare sign-in file is in a format SipDeck doesn't know")
		}
		if !idRe.MatchString(c.ZoneID) || !idRe.MatchString(c.AccountID) || c.APIToken == "" {
			return Cert{}, errors.New("the Cloudflare sign-in file is missing the account or domain")
		}
		return c, nil
	}
}

var idRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ---------------- sign-in ----------------

// Login states.
const (
	Idle    = "idle"
	Waiting = "waiting" // link shown, waiting for the person to choose a domain
	Ready   = "ready"   // signed in; Cert is set
	Failed  = "failed"
)

// LoginStatus is what the page shows.
type LoginStatus struct {
	State  string `json:"state"`
	URL    string `json:"url,omitempty"`
	Domain string `json:"domain,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Login runs one "cloudflared tunnel login" at a time, in a throw-away home
// folder so it never touches (or is blocked by) another sign-in file.
type Login struct {
	Bin     string        // default "cloudflared"
	Timeout time.Duration // default 10 minutes
	API     string        // API base, default https://api.cloudflare.com/client/v4 (tests)
	Log     *slog.Logger

	mu     sync.Mutex
	gen    int // which sign-in is current; a replaced one's result is ignored
	st     LoginStatus
	cert   Cert
	cancel context.CancelFunc
}

var linkRe = regexp.MustCompile(`https://dash\.(?:fed\.)?cloudflare\.com/argotunnel\?\S+`)

// Start begins a sign-in and returns the link to open. A sign-in already
// waiting is replaced.
func (l *Login) Start(ctx context.Context) (string, error) {
	l.Reset()
	bin := l.Bin
	if bin == "" {
		bin = "cloudflared"
	}
	home, err := os.MkdirTemp("", "sipdeck-cf-")
	if err != nil {
		return "", err
	}
	timeout := l.Timeout
	if timeout == 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(context.Background(), timeout)
	cmd := exec.CommandContext(runCtx, bin, "tunnel", "--no-autoupdate", "login")
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		cancel()
		os.RemoveAll(home)
		if errors.Is(err, exec.ErrNotFound) {
			return "", errors.New("cloudflared isn't installed on this computer")
		}
		return "", err
	}
	l.mu.Lock()
	l.gen++
	gen := l.gen
	l.st = LoginStatus{State: Waiting}
	l.cancel = cancel
	l.mu.Unlock()

	link := make(chan string, 1)
	go func() { // find the link in cloudflared's output; keep draining
		sc := bufio.NewScanner(pr)
		sent := false
		for sc.Scan() {
			if m := linkRe.FindString(sc.Text()); m != "" && !sent {
				link <- m
				sent = true
			}
		}
	}()
	go func() {
		err := cmd.Wait()
		pw.Close()
		defer cancel()
		defer os.RemoveAll(home)
		b, rerr := os.ReadFile(filepath.Join(home, ".cloudflared", "cert.pem"))
		if rerr != nil {
			msg := "The Cloudflare sign-in didn't finish."
			if runCtx.Err() == context.DeadlineExceeded {
				msg = "The Cloudflare sign-in timed out. Try again and choose your domain within 10 minutes."
			} else if err != nil && runCtx.Err() == context.Canceled {
				return // replaced or cancelled
			}
			l.finish(gen, LoginStatus{State: Failed, Error: msg}, Cert{})
			return
		}
		c, perr := ParseCert(b)
		if perr != nil {
			l.finish(gen, LoginStatus{State: Failed, Error: perr.Error()}, Cert{})
			return
		}
		st := LoginStatus{State: Ready}
		zctx, zcancel := context.WithTimeout(context.Background(), 15*time.Second)
		st.Domain, _ = l.client(c).ZoneName(zctx) // optional: only prefills the name
		zcancel()
		l.finish(gen, st, c)
	}()
	select {
	case u := <-link:
		l.mu.Lock()
		if gen == l.gen && l.st.State == Waiting {
			l.st.URL = u
		}
		l.mu.Unlock()
		return u, nil
	case <-time.After(20 * time.Second):
		l.Reset()
		return "", errors.New("cloudflared didn't give a sign-in link")
	case <-ctx.Done():
		l.Reset()
		return "", ctx.Err()
	}
}

func (l *Login) finish(gen int, st LoginStatus, c Cert) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if gen != l.gen || l.st.State != Waiting {
		return
	}
	l.st, l.cert = st, c
	if l.Log != nil {
		l.Log.Info("cloudflare sign-in finished", "state", st.State, "domain", st.Domain)
	}
}

// Status reports the sign-in.
func (l *Login) Status() LoginStatus {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.st.State == "" {
		return LoginStatus{State: Idle}
	}
	return l.st
}

// Cert returns the signed-in permission, once Ready.
func (l *Login) Cert() (Cert, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cert, l.st.State == Ready
}

// Reset stops any sign-in and forgets its result.
func (l *Login) Reset() {
	l.mu.Lock()
	c := l.cancel
	l.gen++
	l.cancel, l.st, l.cert = nil, LoginStatus{}, Cert{}
	l.mu.Unlock()
	if c != nil {
		c()
	}
}

func (l *Login) client(c Cert) *Client { return &Client{Cert: c, Base: l.API} }

// ---------------- API ----------------

// Client calls the Cloudflare API with a sign-in's permission.
type Client struct {
	Cert Cert
	Base string // default https://api.cloudflare.com/client/v4
	HTTP *http.Client
}

// APIError is an error Cloudflare answered with.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return e.Msg }

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	base := c.Base
	if base == "" {
		base = "https://api.cloudflare.com/client/v4"
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Cert.APIToken)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return errors.New("couldn't reach Cloudflare: check this computer's internet connection")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var env struct {
		Success bool `json:"success"`
		Errors  []struct {
			Code    int
			Message string
		} `json:"errors"`
		Result json.RawMessage `json:"result"`
	}
	_ = json.Unmarshal(raw, &env)
	if resp.StatusCode/100 != 2 || (len(raw) > 0 && !env.Success && len(env.Errors) > 0) {
		msg := http.StatusText(resp.StatusCode)
		if len(env.Errors) > 0 {
			msg = env.Errors[0].Message
		}
		return &APIError{Status: resp.StatusCode, Msg: "Cloudflare said: " + msg}
	}
	if out != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

func (c *Client) acct() string {
	return "/accounts/" + url.PathEscape(c.Cert.AccountID) + "/cfd_tunnel"
}

// ZoneName is the domain the person chose when signing in.
func (c *Client) ZoneName(ctx context.Context) (string, error) {
	var z struct {
		Name string `json:"name"`
	}
	err := c.do(ctx, "GET", "/zones/"+url.PathEscape(c.Cert.ZoneID), nil, &z)
	return z.Name, err
}

// Tunnel is a tunnel Cloudflare made.
type Tunnel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token"`
}

// CreateTunnel makes a tunnel with a fresh secret and returns it with the
// token cloudflared runs it with.
func (c *Client) CreateTunnel(ctx context.Context, name string) (Tunnel, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return Tunnel{}, err
	}
	var t Tunnel
	err := c.do(ctx, "POST", c.acct(), map[string]any{"name": name, "tunnel_secret": secret}, &t)
	if err != nil {
		return Tunnel{}, err
	}
	if t.Token == "" {
		if err := c.do(ctx, "GET", c.acct()+"/"+url.PathEscape(t.ID)+"/token", nil, &t.Token); err != nil {
			return Tunnel{}, err
		}
	}
	if t.ID == "" || t.Token == "" {
		return Tunnel{}, errors.New("Cloudflare made the tunnel but didn't return its token")
	}
	return t, nil
}

// RouteDNS points hostname (inside the signed-in domain) at the tunnel.
// An existing record of that name is never replaced.
func (c *Client) RouteDNS(ctx context.Context, tunnelID, hostname string) error {
	return c.do(ctx, "PUT", "/zones/"+url.PathEscape(c.Cert.ZoneID)+"/tunnels/"+url.PathEscape(tunnelID)+"/routes",
		map[string]any{"type": "dns", "user_hostname": hostname, "overwrite_existing": false}, nil)
}

// DeleteTunnel removes the tunnel and its connections.
func (c *Client) DeleteTunnel(ctx context.Context, tunnelID string) error {
	p := c.acct() + "/" + url.PathEscape(tunnelID)
	_ = c.do(ctx, "DELETE", p+"/connections", nil, nil)
	return c.do(ctx, "DELETE", p+"?cascade=true", nil, nil)
}

// DeleteDNS removes the CNAME that points hostname at tunnelID, if this
// permission is allowed to. It never removes a record pointing elsewhere.
func (c *Client) DeleteDNS(ctx context.Context, tunnelID, hostname string) error {
	var recs []struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Content string `json:"content"`
	}
	z := "/zones/" + url.PathEscape(c.Cert.ZoneID) + "/dns_records"
	if err := c.do(ctx, "GET", z+"?name="+url.QueryEscape(hostname), nil, &recs); err != nil {
		return err
	}
	for _, r := range recs {
		if r.Type == "CNAME" && strings.EqualFold(r.Content, tunnelID+".cfargotunnel.com") {
			if err := c.do(ctx, "DELETE", z+"/"+url.PathEscape(r.ID), nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidHostname reports whether h is a name inside domain (or domain itself).
func ValidHostname(h, domain string) bool {
	h, domain = strings.ToLower(strings.TrimSuffix(h, ".")), strings.ToLower(domain)
	if len(h) > 253 || !hostRe.MatchString(h) {
		return false
	}
	return domain == "" || h == domain || strings.HasSuffix(h, "."+domain)
}

var hostRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// TunnelName is the name SipDeck gives the tunnels it makes.
func TunnelName() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return fmt.Sprintf("sipdeck-%x", b)
}
