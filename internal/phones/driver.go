// Package phones signs in to desk phones over their own web interfaces, reads
// their settings, points them at SipDeck and restarts them. There is one
// driver per web interface. No driver ever retries a password: SignIn makes
// exactly one attempt, because some phones lock after about three.
package phones

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Caps says what a driver can do.
type Caps struct{ SignIn, Read, PointAt, Restart, PutBack, Buttons, Tested bool }

// MACReader is a driver that can read the phone's own MAC address once signed
// in. SipDeck uses it to be sure it is talking to the phone it found.
type MACReader interface {
	PhoneMAC(ctx context.Context) (string, error)
}

// LineSetter is a driver that can put the phone line on the phone itself, in
// the phone's own keys, without waiting for it to fetch its settings file.
type LineSetter interface {
	SetLine(ctx context.Context, values map[string]string) error
}

// Info is what a phone says about itself.
type Info struct{ Vendor, Model, Firmware, MAC string }

// Target is where a phone should fetch its settings file, and the phone's
// own password for it.
type Target struct{ URL, User, Pass string }

// Button is one programmable button in the phone's own terms.
type Button struct {
	Index                    int
	Type, Value, Label, Line string
}

// Driver talks to one phone through one web interface.
type Driver interface {
	Caps() Caps
	// Identify needs no password where the phone allows it.
	Identify(ctx context.Context) (Info, error)
	// SignIn makes exactly one attempt.
	SignIn(ctx context.Context, user, pass string) error
	// Read returns the whole config in the phone's own keys.
	Read(ctx context.Context) (map[string]string, error)
	// PointAt writes only what is needed, then confirms by reading back.
	PointAt(ctx context.Context, p Target) error
	Restart(ctx context.Context) error
	// Write puts saved values back on the phone.
	Write(ctx context.Context, values map[string]string) error
	// Buttons returns the phone's current buttons in its own form.
	Buttons(ctx context.Context) ([]Button, error)
}

var (
	ErrBadPassword = errors.New("the phone didn't accept that password")
	ErrLocked      = errors.New("the phone says it's locked after too many tries; wait about 10 minutes, then try again")
	ErrNotSignedIn = errors.New("the phone isn't signed in")
	ErrUnexpected  = errors.New("the phone gave an answer SipDeck doesn't expect")
	ErrUnreachable = errors.New("the phone didn't answer")
	// ErrNotConfirmed means the phone was written but its new settings could not
	// be read back (for example because it restarted on its own). It is also an
	// ErrUnexpected.
	ErrNotConfirmed = errors.New("the phone didn't confirm its new settings address")
	// ErrRefused means the phone said no to a settings upload.
	ErrRefused      = fmt.Errorf("%w: the phone refused the settings", ErrUnexpected)
	errNotSupported = fmt.Errorf("%w: this phone can't be changed from here yet", ErrUnexpected)
)

// Networks, when set, limits which addresses phones may be reached at. When
// empty, only private, loopback and link-local addresses are allowed.
var Networks []netip.Prefix

func addrAllowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	if len(Networks) > 0 {
		for _, p := range Networks {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}

// web is one phone's HTTP client. Phones ship self-signed certificates, so
// TLS is not verified; the dialer only reaches addresses inside the allowed
// networks.
type web struct {
	base string
	c    *http.Client
}

func newWeb(base string, timeout time.Duration) *web {
	jar, _ := cookiejar.New(nil)
	d := &net.Dialer{Timeout: timeout}
	tr := &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // phones use self-signed certificates
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || !addrAllowed(ip) {
				return nil, errors.New("address is outside the phone networks")
			}
			return d.DialContext(ctx, network, addr)
		},
	}
	return &web{base: strings.TrimRight(base, "/"), c: &http.Client{Jar: jar, Transport: tr, Timeout: timeout,
		// A redirect is an answer, not something to follow: a sign-in must be one request.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type reply struct {
	status   int
	body     string
	location string // where a redirect points
}

// do sends one request. Transport errors become ErrUnreachable with no URL or
// body in the text, so nothing sensitive can leak through them.
func (w *web) do(ctx context.Context, method, path string, body io.Reader, hdr map[string]string) (reply, error) {
	req, err := http.NewRequestWithContext(ctx, method, w.base+path, body)
	if err != nil {
		return reply{}, fmt.Errorf("%w: bad address", ErrUnexpected)
	}
	req.Header.Set("User-Agent", "SipDeck")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := w.c.Do(req)
	if err != nil {
		return reply{}, ErrUnreachable
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return reply{}, ErrUnreachable
	}
	return reply{resp.StatusCode, string(b), resp.Header.Get("Location")}, nil
}

func (w *web) get(ctx context.Context, path string) (reply, error) {
	return w.do(ctx, http.MethodGet, path, nil, nil)
}

func (w *web) cookie(name string) string {
	req, err := http.NewRequest("GET", w.base+"/", nil)
	if err != nil {
		return ""
	}
	for _, c := range w.c.Jar.Cookies(req.URL) {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

// HTTPPort and HTTPSPort are where phones' web interfaces are looked for. They
// are the standard ports unless SIPDECK_PHONE_HTTP_PORT / _HTTPS_PORT say
// otherwise (for phones whose web page was moved, and for testing).
var HTTPPort, HTTPSPort = 80, 443

// Timeout for each request while looking for a phone. Desk phones are slow at
// https: about a second a request when idle, several when busy.
const detectTimeout = 8 * time.Second

// Detect finds out which web interface the phone at ip speaks and returns its
// driver and what it says about itself. It sends no password.
func Detect(ctx context.Context, ip string) (Driver, Info, error) {
	a, err := netip.ParseAddr(ip)
	if err != nil || !addrAllowed(a) {
		return nil, Info{}, fmt.Errorf("%w: that address is outside the phone networks", ErrUnreachable)
	}
	host := a.String()
	if a.Is6() {
		host = "[" + host + "]"
	}
	for _, scheme := range []string{"http", "https"} {
		port, def := HTTPPort, 80
		if scheme == "https" {
			port, def = HTTPSPort, 443
		}
		base := scheme + "://" + host
		if port != 0 && port != def {
			base += ":" + strconv.Itoa(port)
		}
		d, info, err := detectAt(ctx, base)
		if err == nil {
			return d, info, nil
		}
		if !errors.Is(err, ErrUnreachable) {
			return nil, Info{}, err
		}
	}
	return nil, Info{}, ErrUnreachable
}

// detectAt probes one base URL.
func detectAt(ctx context.Context, base string) (Driver, Info, error) {
	w := newWeb(base, detectTimeout)
	// Grandstream desk phones answer their model without a session.
	r, err := w.get(ctx, "/cgi-bin/api.values.get?request=phone_model")
	if err != nil {
		return nil, Info{}, err
	}
	if r.status >= 300 && r.status < 400 {
		return nil, Info{}, ErrUnreachable // the phone moved its page (often to https): try the next address
	}
	if r.status == 200 && gxpModel(r.body) != "" {
		return finish(newGXP(base), ctx)
	}
	if r, err := w.get(ctx, "/manager?action=product"); err == nil && r.status == 200 && strings.Contains(r.body, "Product=") {
		return finish(newGAC(base), ctx)
	}
	// A page that didn't answer says nothing about the kind of phone, so it
	// ends the search here rather than letting a later check guess.
	root, err := w.get(ctx, "/")
	if err != nil {
		return nil, Info{}, err
	}
	if strings.Contains(root.body, "g_rsa_n") {
		return finish(newYealink(base), ctx)
	}
	// Later servlet firmware sends "/" to its login form, over https. It also
	// answers /api/common/info, so this must be settled before the newer web
	// interface is considered.
	if strings.Contains(root.location, "/servlet?") {
		r, err := w.get(ctx, yLoginForm)
		if err != nil {
			return nil, Info{}, err
		}
		if strings.Contains(r.body, "g_rsa_n") {
			return finish(newYealink(base), ctx)
		}
		return nil, Info{}, ErrUnreachable // try the next address
	}
	if strings.HasPrefix(base, "http:") && strings.HasPrefix(root.location, "https:") {
		return nil, Info{}, ErrUnreachable // its page is on https, and so should the password be
	}
	if r, err := w.get(ctx, "/api/common/info"); err == nil && (strings.Contains(r.body, "phoneName") || strings.Contains(r.body, "webStatus")) {
		return finish(newYealinkREST(base), ctx)
	}
	return nil, Info{}, fmt.Errorf("%w: this doesn't look like a phone SipDeck knows", ErrUnexpected)
}

func finish(d Driver, ctx context.Context) (Driver, Info, error) {
	info, err := d.Identify(ctx)
	if err != nil {
		return nil, Info{}, err
	}
	return d, info, nil
}
