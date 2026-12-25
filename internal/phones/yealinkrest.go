package phones

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Yealink's newer web interface (T46U and siblings), a JSON API. The requests
// are the ones the page of a T46U (108.86.0.70) makes. Every POST carries a
// token the phone gives whoever is signed in. The phone locks after about three
// failed sign-ins, so SignIn makes one request.
type yealinkRESTDriver struct {
	w        *web
	signedIn bool
}

func newYealinkREST(base string) *yealinkRESTDriver {
	return &yealinkRESTDriver{w: newWeb(base, driverTimeout)}
}

func (d *yealinkRESTDriver) Caps() Caps {
	return Caps{SignIn: true, Read: true, PointAt: true, Restart: true, PutBack: true}
}

const (
	rLogin  = "/api/auth/login"
	rInfo   = "/api/common/info"
	rExport = "/api/diagnosis/cfg/file?action=export&type=all"
	rImport = "/api/diagnosis/cfg/file?action=import"
	rAutop  = "/api/autop/now"
	rReboot = "/api/system/reboot"
)

// unwrap splits the {"ret","data","error"} envelope.
func unwrap(body string) (ok bool, data any, errBlock map[string]any, valid bool) {
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil || m == nil {
		return false, nil, nil, false
	}
	e, _ := m["error"].(map[string]any)
	return strings.EqualFold(str(m["ret"]), "ok"), m["data"], e, true
}

// info returns the phone's own description; it reports it even while
// refusing a request.
func (d *yealinkRESTDriver) info(ctx context.Context) (map[string]any, error) {
	r, err := d.w.get(ctx, rInfo)
	if err != nil {
		return nil, err
	}
	_, data, e, valid := unwrap(r.body)
	if !valid {
		return nil, fmt.Errorf("%w: the phone's information page isn't what was expected", ErrUnexpected)
	}
	if m, ok := data.(map[string]any); ok && len(m) > 0 {
		return m, nil
	}
	return e, nil
}

func (d *yealinkRESTDriver) Identify(ctx context.Context) (Info, error) {
	m, err := d.info(ctx)
	if err != nil {
		return Info{}, err
	}
	if str(m["phoneName"]) == "" && str(m["webStatus"]) == "" {
		return Info{}, fmt.Errorf("%w: not a Yealink web API", ErrUnexpected)
	}
	return Info{Vendor: "yealink", Model: str(m["phoneName"]), Firmware: str(m["firmware"])}, nil
}

func (d *yealinkRESTDriver) SignIn(ctx context.Context, user, pass string) error {
	m, err := d.info(ctx)
	if err != nil {
		return err
	}
	if strings.EqualFold(str(m["webStatus"]), "lock") {
		return ErrLocked // not even trying while it is locked
	}
	// The one and only sign-in request.
	r, err := d.w.do(ctx, http.MethodPost, rLogin+"?p=Login&token=&t="+nowMS(), strings.NewReader(url.Values{"username": {user}, "pwd": {pass}}.Encode()), map[string]string{"Content-Type": formType, "Accept": "application/json, text/plain, */*"})
	if err != nil {
		return err
	}
	ok, _, e, valid := unwrap(r.body)
	if !valid {
		return fmt.Errorf("%w: the sign-in answer wasn't readable", ErrUnexpected)
	}
	if ok {
		d.signedIn = true
		return nil
	}
	if strings.EqualFold(str(e["webStatus"]), "lock") {
		return ErrLocked
	}
	// The phone's page takes every other refusal as a wrong name or password.
	if m := str(e["msg"]); reCode.MatchString(m) {
		return fmt.Errorf("%w (%s)", ErrBadPassword, m)
	}
	return ErrBadPassword
}

const formType = "application/x-www-form-urlencoded"

func (d *yealinkRESTDriver) need() error {
	if !d.signedIn {
		return ErrNotSignedIn
	}
	return nil
}

// token asks for the current token. Its name in the answer is
// "wui.common.token", written with dots or as nested objects.
func (d *yealinkRESTDriver) token(ctx context.Context) (string, error) {
	r, err := d.w.do(ctx, http.MethodPost, rInfo, strings.NewReader(`{"idlist":["wui"]}`), map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return "", err
	}
	ok, data, _, valid := unwrap(r.body)
	if !valid {
		return "", fmt.Errorf("%w: the phone's information page isn't what was expected", ErrUnexpected)
	}
	if !ok {
		return "", d.refusal(r)
	}
	if t := dotted(data, "wui.common.token"); t != "" {
		return t, nil
	}
	return "", fmt.Errorf("%w: the phone gave no token", ErrUnexpected)
}

// dotted finds a value whose name is spread over nested objects in any way.
func dotted(v any, name string) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	if x, ok := m[name]; ok {
		return str(x)
	}
	for k, x := range m {
		if rest, ok := strings.CutPrefix(name, k+"."); ok {
			if s := dotted(x, rest); s != "" {
				return s
			}
		}
	}
	return ""
}

// refusal says why the phone said no, in its own short code when it has one.
func (d *yealinkRESTDriver) refusal(r reply) error {
	_, _, e, _ := unwrap(r.body)
	switch ws := strings.ToLower(str(e["webStatus"])); {
	case ws == "lock":
		return ErrLocked
	case ws == "noauth", r.status == 401, r.status == 403:
		d.signedIn = false
		return ErrNotSignedIn
	}
	if m := str(e["msg"]); reCode.MatchString(m) {
		return fmt.Errorf("%w (%s)", ErrRefused, m)
	}
	return fmt.Errorf("%w (status %d)", ErrRefused, r.status)
}

var reCode = regexp.MustCompile(`^[a-z_]{1,60}$`)

// post makes one of the page's own requests, with the token in the address.
func (d *yealinkRESTDriver) post(ctx context.Context, path string, body io.Reader, contentType string) error {
	if err := d.need(); err != nil {
		return err
	}
	tok, err := d.token(ctx)
	if err != nil {
		return err
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var hdr map[string]string
	if contentType != "" {
		hdr = map[string]string{"Content-Type": contentType}
	}
	r, err := d.w.do(ctx, http.MethodPost, path+sep+"token="+url.QueryEscape(tok), body, hdr)
	if err != nil {
		return err
	}
	if ok, _, _, valid := unwrap(r.body); r.status != 200 || !valid || !ok {
		return d.refusal(r)
	}
	return nil
}

// Read exports the settings as a file, the way the page does: a form with the
// token in it.
func (d *yealinkRESTDriver) Read(ctx context.Context) (map[string]string, error) {
	if err := d.need(); err != nil {
		return nil, err
	}
	tok, err := d.token(ctx)
	if err != nil {
		return nil, err
	}
	r, err := d.w.do(ctx, http.MethodPost, rExport, strings.NewReader(url.Values{"token": {tok}}.Encode()), map[string]string{"Content-Type": formType})
	if err != nil {
		return nil, err
	}
	if _, _, _, isJSON := unwrap(r.body); isJSON || r.status != 200 {
		return nil, d.refusal(r)
	}
	if !looksLikeCfg(r.body) {
		return nil, fmt.Errorf("%w: the settings export wasn't a settings file", ErrUnexpected)
	}
	out := parseCfg(r.body)
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: the settings export was empty", ErrUnexpected)
	}
	return out, nil
}

func (d *yealinkRESTDriver) Write(ctx context.Context, values map[string]string) error {
	if err := d.need(); err != nil {
		return err
	}
	if len(values) == 0 {
		return nil
	}
	buf, ct := multipartFile("file", "sipdeck.cfg", []byte(renderCfg(values)))
	return d.post(ctx, rImport, buf, ct)
}

func (d *yealinkRESTDriver) PointAt(ctx context.Context, t Target) error {
	vals := map[string]string{"static.auto_provision.server.url": t.URL}
	if t.User != "" {
		vals["static.auto_provision.server.username"] = t.User
		vals["static.auto_provision.server.password"] = t.Pass
	}
	if err := d.Write(ctx, vals); err != nil {
		return err
	}
	if err := confirm(ctx, d.Read, t); err != nil {
		return err
	}
	// It fetches when it restarts too, so a no here undoes nothing.
	d.post(ctx, rAutop, nil, "")
	return nil
}

func (d *yealinkRESTDriver) Restart(ctx context.Context) error {
	// A phone dropping the connection while it restarts is expected.
	if err := d.post(ctx, rReboot, nil, ""); err != nil && !errors.Is(err, ErrUnreachable) {
		return err
	}
	d.signedIn = false
	return nil
}

func (d *yealinkRESTDriver) Buttons(context.Context) ([]Button, error) { return nil, errNotSupported }
