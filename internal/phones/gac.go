package phones

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Grandstream GAC2500 and similar: the /manager API. The requests are the ones
// the pages of a GAC2500 make; its settings have the same numbers as the desk
// phones' for everything SipDeck writes.
type gacDriver struct {
	w        *web
	signedIn bool
}

func newGAC(base string) *gacDriver { return &gacDriver{w: newWeb(base, driverTimeout)} }

func (d *gacDriver) Caps() Caps {
	return Caps{SignIn: true, Read: true, PointAt: true, Restart: true}
}

func parseManager(s string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

func (d *gacDriver) Identify(ctx context.Context) (Info, error) {
	r, err := d.w.get(ctx, "/manager?action=product")
	if err != nil {
		return Info{}, err
	}
	p := parseManager(r.body)["Product"]
	if r.status != 200 || p == "" {
		return Info{}, fmt.Errorf("%w: not a Grandstream conference phone", ErrUnexpected)
	}
	return Info{Vendor: "grandstream", Model: p}, nil
}

func nowMS() string { return strconv.FormatInt(time.Now().UnixMilli(), 10) }

// SignIn gets a fresh nonce (not a sign-in attempt) and then makes one login.
func (d *gacDriver) SignIn(ctx context.Context, user, pass string) error {
	r, err := d.w.get(ctx, "/manager?action=loginrealm&time="+nowMS())
	if err != nil {
		return err
	}
	realm := strings.TrimSpace(r.body)
	if r.status != 200 || realm == "" || strings.Contains(realm, "=") || len(realm) > 128 {
		return fmt.Errorf("%w: the phone gave no sign-in challenge", ErrUnexpected)
	}
	sum := sha256.Sum256([]byte(user + ":" + realm + ":" + pass))
	q := url.Values{"action": {"login"}, "Username": {user}, "Secret": {hex.EncodeToString(sum[:])}, "t": {"sha"}, "time": {nowMS()}}
	// The one and only sign-in request.
	lr, err := d.w.get(ctx, "/manager?"+q.Encode())
	if err != nil {
		return err
	}
	p := parseManager(lr.body)
	if strings.EqualFold(p["Response"], "success") {
		d.signedIn = true
		return nil
	}
	if strings.Contains(strings.ToLower(p["Message"]), "lock") {
		return ErrLocked
	}
	if strings.EqualFold(p["Response"], "error") {
		return ErrBadPassword
	}
	return fmt.Errorf("%w: the sign-in answer wasn't recognised", ErrUnexpected)
}

// call makes one of the page's own requests and returns the answer's fields.
func (d *gacDriver) call(ctx context.Context, query string) (map[string]string, error) {
	if !d.signedIn {
		return nil, ErrNotSignedIn
	}
	r, err := d.w.get(ctx, "/manager?"+query+"&time="+nowMS())
	if err != nil {
		return nil, err
	}
	if r.status != 200 {
		return nil, fmt.Errorf("%w (status %d)", ErrRefused, r.status)
	}
	p := parseManager(r.body)
	if strings.EqualFold(p["Response"], "error") {
		if strings.EqualFold(p["Message"], "authentication required") {
			d.signedIn = false
			return nil, ErrNotSignedIn
		}
		return nil, ErrRefused
	}
	return p, nil
}

// values reads settings by their P codes. The phone's own names for them are
// the bare numbers, and it writes the values URL-encoded.
func (d *gacDriver) values(ctx context.Context, codes []string) (map[string]string, error) {
	out := map[string]string{}
	for i := 0; i < len(codes); i += 20 {
		q := "action=get"
		part := codes[i:min(i+20, len(codes))]
		for n, c := range part {
			q += fmt.Sprintf("&var-%04d=%s", n, strings.TrimPrefix(c, "P"))
		}
		got, err := d.call(ctx, q)
		if err != nil {
			return nil, err
		}
		for _, c := range part {
			v, ok := got[strings.TrimPrefix(c, "P")]
			if !ok {
				continue
			}
			if u, err := url.PathUnescape(v); err == nil {
				v = u
			}
			out[c] = v
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: the phone gave back no settings", ErrUnexpected)
	}
	return out, nil
}

func (d *gacDriver) Read(ctx context.Context) (map[string]string, error) {
	codes := make([]string, 0, len(codeTable))
	for _, c := range codeTable {
		codes = append(codes, c.Code)
	}
	return d.values(ctx, codes)
}

// applyWait is how long to wait between asking whether settings are in use.
var applyWait = time.Second

// Write saves settings and then has the phone use them, as its Save and Apply
// buttons do.
func (d *gacDriver) Write(ctx context.Context, values map[string]string) error {
	if !d.signedIn {
		return ErrNotSignedIn
	}
	for c := range values {
		if _, ok := lookupCode(c); !ok {
			return fmt.Errorf("%w: %s isn't a setting SipDeck knows for this phone", ErrUnexpected, c)
		}
	}
	return d.put(ctx, values, 0)
}

// put saves and applies. The phone's maintenance pages save with flag 0 and its
// account pages with flag 1.
func (d *gacDriver) put(ctx context.Context, values map[string]string, flag int) error {
	codes := make([]string, 0, len(values))
	for c := range values {
		codes = append(codes, c)
	}
	if len(codes) == 0 {
		return nil
	}
	sort.Strings(codes)
	q := fmt.Sprintf("action=put&flag=%d", flag)
	for n, c := range codes {
		q += fmt.Sprintf("&var-%04d=%s&val-%04d=%s", n, strings.TrimPrefix(c, "P"), n, strings.ReplaceAll(url.QueryEscape(values[c]), "+", "%20"))
	}
	if _, err := d.call(ctx, q); err != nil {
		return err
	}
	// The settings are saved from here on. If the phone won't say it is using
	// them yet, it uses them after its restart.
	if _, err := d.call(ctx, "action=applypvalue"); err != nil {
		return nil
	}
	for range 10 {
		p, err := d.call(ctx, "action=applypvaluersps")
		if err != nil || p["phrebootresponse"] == "0" {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(applyWait):
		}
	}
	return nil
}

// PointAt writes the settings address and the phone's own login for it, then
// reads them back. This phone keeps the address without "http://".
func (d *gacDriver) PointAt(ctx context.Context, t Target) error {
	vals := map[string]string{"P237": trimScheme(t.URL), "P212": "1"} // P212: fetch by HTTP
	codes := []string{"P237", "P212"}
	if t.User != "" {
		vals["P1360"], vals["P1361"] = t.User, t.Pass
		vals["P20713"] = "1" // send that login without being asked for it
		codes = append(codes, "P1360")
	}
	if err := d.put(ctx, vals, 0); err != nil {
		return err
	}
	got, err := d.values(ctx, codes)
	if err != nil {
		return err
	}
	same := func(a, b string) bool {
		return strings.TrimRight(trimScheme(a), "/") == strings.TrimRight(trimScheme(b), "/")
	}
	if !same(got["P237"], t.URL) || got["P212"] != "1" || (t.User != "" && got["P1360"] != t.User) {
		return fmt.Errorf("%w: the phone didn't keep its new settings address", ErrUnexpected)
	}
	return nil
}

// SetLine saves the phone line as the phone's Account page does. That page
// never shows the line's password, so everything but that is read back.
func (d *gacDriver) SetLine(ctx context.Context, values map[string]string) error {
	if err := d.put(ctx, values, 1); err != nil {
		return err
	}
	got, err := d.values(ctx, []string{"P271", "P35", "P36", "P47"})
	if err != nil {
		return err
	}
	for c, v := range got {
		if want, ok := values[c]; ok && v != want {
			return fmt.Errorf("%w: the phone didn't keep its line settings (%s)", ErrUnexpected, c)
		}
	}
	return nil
}

// Restart is the page's Reboot. The phone may go before it answers.
func (d *gacDriver) Restart(ctx context.Context) error {
	if _, err := d.call(ctx, "action=reboot&reboottype=0"); err != nil && !errors.Is(err, ErrUnreachable) {
		return err
	}
	d.signedIn = false
	return nil
}

// PhoneMAC reads the phone's own MAC address from its status page.
func (d *gacDriver) PhoneMAC(ctx context.Context) (string, error) {
	p, err := d.call(ctx, "action=network&region=status")
	if err != nil {
		return "", err
	}
	for k, v := range p {
		if strings.EqualFold(k, "mac") && v != "" {
			if u, err := url.PathUnescape(v); err == nil {
				v = u
			}
			return v, nil
		}
	}
	return "", fmt.Errorf("%w: the phone didn't say its MAC address", ErrUnexpected)
}

func (d *gacDriver) Buttons(context.Context) ([]Button, error) { return nil, errNotSupported }
