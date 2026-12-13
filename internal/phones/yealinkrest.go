package phones

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Yealink's newer web interface (T46U and siblings), a JSON API. Not tested
// against a working password yet, so every answer is checked and anything
// unexpected stops the job. The phone locks after about three failed
// sign-ins: SignIn tries one payload shape, once.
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
	rRead   = "/api/inner/readconfig"
	rReadAL = "/api/inner/readconfigalllevel"
	rWrite  = "/api/inner/writeconfig"
	rApply  = "/api/common/applycacheconfig"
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
	return strings.EqualFold(str(m["ret"]), "success"), m["data"], e, true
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
	payload := map[string]string{"username": user, "password": pass}
	if n := str(firstNonNil(m["rsaN"], m["rsa_n"], m["g_rsa_n"])); n != "" {
		e := str(firstNonNil(m["rsaE"], m["rsa_e"], m["g_rsa_e"]))
		if e == "" {
			e = "010001"
		}
		f, err := loginForm(user, pass, d.w.cookie("JSESSIONID"), n, e)
		if err != nil {
			return err
		}
		payload = map[string]string{"username": user, "password": f.Get("pwd"), "rsakey": f.Get("rsakey"), "rsaiv": f.Get("rsaiv")}
	}
	b, _ := json.Marshal(payload)
	// The one and only sign-in request.
	r, err := d.w.do(ctx, http.MethodPost, rLogin, strings.NewReader(string(b)), map[string]string{"Content-Type": "application/json"})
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
	msg := strings.ToLower(str(e["msg"]))
	if strings.Contains(msg, "password") || strings.Contains(msg, "username") {
		return ErrBadPassword
	}
	return fmt.Errorf("%w: the phone refused the sign-in for a reason SipDeck doesn't know", ErrUnexpected)
}

func (d *yealinkRESTDriver) need() error {
	if !d.signedIn {
		return ErrNotSignedIn
	}
	return nil
}

func configMap(data any) map[string]string {
	if m, ok := data.(map[string]any); ok {
		flat, dotted := map[string]string{}, 0
		for k, v := range m {
			switch v.(type) {
			case string, float64:
				flat[k] = str(v)
				if strings.Contains(k, ".") {
					dotted++
				}
			}
		}
		if len(flat) >= 10 && dotted*10 >= len(flat)*8 {
			return flat
		}
	}
	if l, ok := data.([]any); ok {
		out := map[string]string{}
		for _, it := range l {
			if m, ok := it.(map[string]any); ok && m["name"] != nil {
				out[str(m["name"])] = str(m["value"])
			}
		}
		if len(out) >= 10 {
			return out
		}
	}
	return nil
}

// Read tries the known read calls (none of them sign in) and accepts only an
// answer that really is a config map.
func (d *yealinkRESTDriver) Read(ctx context.Context) (map[string]string, error) {
	if err := d.need(); err != nil {
		return nil, err
	}
	for _, c := range []struct{ method, path, body string }{
		{"GET", rReadAL, ""}, {"GET", rRead, ""}, {"POST", rRead, "{}"},
	} {
		var body *strings.Reader
		if c.body != "" {
			body = strings.NewReader(c.body)
		}
		var r reply
		var err error
		if body != nil {
			r, err = d.w.do(ctx, c.method, c.path, body, map[string]string{"Content-Type": "application/json"})
		} else {
			r, err = d.w.do(ctx, c.method, c.path, nil, nil)
		}
		if err != nil {
			return nil, err
		}
		if r.status == 401 || r.status == 403 {
			d.signedIn = false
			return nil, ErrNotSignedIn
		}
		ok, data, _, valid := unwrap(r.body)
		if r.status == 200 && valid && ok {
			if cfg := configMap(data); cfg != nil {
				return cfg, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: the phone's settings couldn't be read", ErrUnexpected)
}

func (d *yealinkRESTDriver) Write(ctx context.Context, values map[string]string) error {
	if err := d.need(); err != nil {
		return err
	}
	if len(values) == 0 {
		return nil
	}
	b, _ := json.Marshal(map[string]any{"data": values})
	r, err := d.w.do(ctx, http.MethodPost, rWrite, strings.NewReader(string(b)), map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}
	if ok, _, _, valid := unwrap(r.body); r.status != 200 || !valid || !ok {
		return fmt.Errorf("%w: the phone refused the settings", ErrUnexpected)
	}
	// This firmware stages changes; without this they do nothing.
	if _, err := d.w.do(ctx, http.MethodPost, rApply, strings.NewReader("{}"), map[string]string{"Content-Type": "application/json"}); err != nil {
		return fmt.Errorf("%w: the settings were sent but not applied", ErrUnexpected)
	}
	return nil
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
	got, err := d.Read(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnexpected, ErrNotConfirmed)
	}
	if got["static.auto_provision.server.url"] != t.URL {
		return fmt.Errorf("%w: the phone didn't keep its new settings address", ErrUnexpected)
	}
	r, err := d.w.do(ctx, http.MethodPost, rAutop, strings.NewReader("{}"), map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}
	if ok, _, _, valid := unwrap(r.body); r.status != 200 || (valid && !ok) {
		return fmt.Errorf("%w: the phone wouldn't fetch its settings now", ErrUnexpected)
	}
	return nil
}

func (d *yealinkRESTDriver) Restart(ctx context.Context) error {
	if err := d.need(); err != nil {
		return err
	}
	_, err := d.w.do(ctx, http.MethodPost, rReboot, strings.NewReader("{}"), map[string]string{"Content-Type": "application/json"})
	if err != nil && err != ErrUnreachable {
		return err
	}
	d.signedIn = false
	return nil
}

func (d *yealinkRESTDriver) Buttons(context.Context) ([]Button, error) { return nil, errNotSupported }
