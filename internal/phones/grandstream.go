package phones

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Grandstream desk phones (GXP and GRP): the JSON value API under /cgi-bin.
type gxpDriver struct {
	w   *web
	sid string
}

func newGXP(base string) *gxpDriver { return &gxpDriver{w: newWeb(base, driverTimeout)} }

// Tested is true, but only the codes marked Verified in the table are used to
// change anything.
func (d *gxpDriver) Caps() Caps {
	return Caps{SignIn: true, Read: true, PointAt: true, Restart: true, PutBack: false, Tested: true} // put back waits for the large test
}

func gxpModel(body string) string {
	var m struct {
		Body map[string]any `json:"body"`
	}
	if json.Unmarshal([]byte(body), &m) != nil {
		return ""
	}
	return str(m.Body["phone_model"])
}

func (d *gxpDriver) Identify(ctx context.Context) (Info, error) {
	r, err := d.w.get(ctx, "/cgi-bin/api.values.get?request=phone_model")
	if err != nil {
		return Info{}, err
	}
	m := gxpModel(r.body)
	if r.status != 200 || m == "" {
		return Info{}, fmt.Errorf("%w: not a Grandstream phone page", ErrUnexpected)
	}
	return Info{Vendor: "grandstream", Model: m}, nil
}

func (d *gxpDriver) SignIn(ctx context.Context, user, pass string) error {
	form := url.Values{"username": {user}, "password": {pass}}
	// The one and only sign-in request.
	r, err := d.w.do(ctx, http.MethodPost, "/cgi-bin/dologin", strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if err != nil {
		return err
	}
	var p struct {
		Response string `json:"response"`
		Body     any    `json:"body"`
	}
	if r.status != 200 || json.Unmarshal([]byte(r.body), &p) != nil {
		return fmt.Errorf("%w: the sign-in answer wasn't readable", ErrUnexpected)
	}
	if p.Response != "success" {
		if strings.Contains(strings.ToLower(r.body), "lock") {
			return ErrLocked
		}
		return ErrBadPassword
	}
	b, _ := p.Body.(map[string]any)
	sid := str(b["sid"])
	if sid == "" {
		return fmt.Errorf("%w: the phone signed in but gave no session", ErrUnexpected)
	}
	d.sid = sid
	return nil
}

// values reads codes with the session. A read where every value is blank is
// how the phone answers when it isn't signed in; it is never data.
func (d *gxpDriver) values(ctx context.Context, codes []string) (map[string]string, error) {
	if d.sid == "" {
		return nil, ErrNotSignedIn
	}
	out := map[string]string{}
	for i := 0; i < len(codes); i += 40 {
		end := min(i+40, len(codes))
		q := url.Values{"request": {strings.Join(codes[i:end], ":")}, "sid": {d.sid}}
		r, err := d.w.get(ctx, "/cgi-bin/api.values.get?"+q.Encode())
		if err != nil {
			return nil, err
		}
		if r.status == 401 {
			d.sid = ""
			return nil, ErrNotSignedIn
		}
		var p struct {
			Response string         `json:"response"`
			Body     map[string]any `json:"body"`
		}
		if r.status != 200 || json.Unmarshal([]byte(r.body), &p) != nil || (p.Response != "" && p.Response != "success") {
			return nil, fmt.Errorf("%w: the phone's answer to a settings read wasn't expected", ErrUnexpected)
		}
		for k, v := range p.Body {
			out[k] = str(v)
		}
	}
	blank := true
	for k, v := range out {
		if k != "phone_model" && v != "" {
			blank = false
		}
	}
	if blank {
		d.sid = ""
		return nil, ErrNotSignedIn
	}
	return out, nil
}

func (d *gxpDriver) Read(ctx context.Context) (map[string]string, error) {
	codes := make([]string, 0, len(codeTable))
	for _, c := range codeTable {
		codes = append(codes, c.Code)
	}
	return d.values(ctx, codes)
}

func (d *gxpDriver) Write(ctx context.Context, values map[string]string) error {
	if d.sid == "" {
		return ErrNotSignedIn
	}
	if len(values) == 0 {
		return nil
	}
	form := url.Values{"sid": {d.sid}}
	for k, v := range values {
		if _, ok := lookupCode(k); !ok {
			return fmt.Errorf("%w: %s isn't a setting SipDeck knows for this phone", ErrUnexpected, k)
		}
		form.Set(k, v)
	}
	r, err := d.w.do(ctx, http.MethodPost, "/cgi-bin/api.values.post", strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if err != nil {
		return err
	}
	if r.status == 401 {
		d.sid = ""
		return ErrNotSignedIn
	}
	var p struct {
		Response string `json:"response"`
	}
	if r.status != 200 || (json.Unmarshal([]byte(r.body), &p) == nil && p.Response != "" && p.Response != "success") {
		return fmt.Errorf("%w: the phone refused the settings", ErrUnexpected)
	}
	d.sysOp(ctx, "APPLY")
	return nil
}

func (d *gxpDriver) sysOp(ctx context.Context, op string) error {
	form := url.Values{"request": {op}, "sid": {d.sid}}
	_, err := d.w.do(ctx, http.MethodPost, "/cgi-bin/api-sys_operation", strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	return err
}

// PointAt writes the settings address and, when the target has a login, the
// phone's own settings-file login (P1360 and P1361). The
// caller must already have saved the phone's old settings. Everything written
// is read back; if the phone didn't keep it, the phone needs the reset path.
func (d *gxpDriver) PointAt(ctx context.Context, t Target) error {
	if d.sid == "" {
		return ErrNotSignedIn
	}
	vals := map[string]string{"P237": t.URL, "P212": "1"} // P212: fetch by HTTP, not TFTP or HTTPS
	if t.User != "" {
		vals["P1360"], vals["P1361"] = t.User, t.Pass
	}
	if err := d.Write(ctx, vals); err != nil {
		return err
	}
	codes := []string{"P237", "P212"}
	if t.User != "" {
		codes = append(codes, "P1360", "P1361")
	}
	got, err := d.values(ctx, codes)
	if err != nil {
		return err
	}
	// A phone may hide a stored password (blank or all stars) when read back.
	hidden := strings.Trim(got["P1361"], "*") == ""
	if trimScheme(got["P237"]) != trimScheme(t.URL) || (got["P212"] != "" && got["P212"] != "1") || (t.User != "" && (got["P1360"] != t.User || (!hidden && got["P1361"] != t.Pass))) {
		return fmt.Errorf("%w: This phone needs the reset path.", ErrUnexpected)
	}
	return d.sysOp(ctx, "PROV")
}

func trimScheme(s string) string {
	s = strings.TrimPrefix(s, "http://")
	return strings.TrimPrefix(s, "https://")
}

func (d *gxpDriver) Restart(ctx context.Context) error {
	if d.sid == "" {
		return ErrNotSignedIn
	}
	if err := d.sysOp(ctx, "REBOOT"); err != nil && err != ErrUnreachable {
		return err
	}
	d.sid = ""
	return nil
}

// No Grandstream button codes are verified yet.
func (d *gxpDriver) Buttons(context.Context) ([]Button, error) { return nil, errNotSupported }
