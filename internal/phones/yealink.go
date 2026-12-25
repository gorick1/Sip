package phones

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	crand "crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const driverTimeout = 10 * time.Second

// Yealink servlet web interface (T48S and similar). Ported from PhoneFleet:
// the password is encrypted the way the phone's own page does it, and the
// verdict comes only from the sign-in response.
const (
	yLoginForm = "/servlet?m=mod_listener&p=login&q=loginForm"
	yLogin     = "/servlet?m=mod_listener&p=login&q=login"
	yExport    = "/servlet?m=mod_configfile&q=exportcfgconfig&type=all"
	yUpload    = "/servlet?m=mod_res&p=upload&type=localcfg"
	yReboot    = "/servlet?m=mod_upgrade&q=reboot"
	yFetchNow  = "/servlet?m=mod_data&p=settings-autop&q=autopnow"
	yConfig    = "/servlet?m=mod_data&p=settings-config&q=load"
	yMaxLen    = "5MB"
)

var (
	reRSAN  = regexp.MustCompile(`g_rsa_n\s*=\s*"([0-9A-Fa-f]+)"`)
	reRSAE  = regexp.MustCompile(`g_rsa_e\s*=\s*"([0-9A-Fa-f]+)"`)
	reModel = regexp.MustCompile(`g_phonetype\s*=\s*"([^"]+)"`)
	reFirm  = regexp.MustCompile(`g_strFirmware\s*=\s*"([^"]+)"`)
	reRes   = regexp.MustCompile(`(?s)<div id="_RES_INFO_"[^>]*>(.*?)</div>`)
)

func first(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return ""
}

// resInfo reads the JSON verdict Yealink puts in a _RES_INFO_ div (or the
// whole body).
func resInfo(body string) map[string]any {
	raw := strings.TrimSpace(body)
	if m := reRes.FindStringSubmatch(body); m != nil {
		raw = strings.TrimSpace(m[1])
	}
	var out map[string]any
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

// rsaHex is PKCS#1 v1.5 encryption rendered like jsbn: leading zeros dropped,
// padded to an even length.
func rsaHex(nHex, eHex, data string) (string, error) {
	n, ok1 := new(big.Int).SetString(nHex, 16)
	e, ok2 := new(big.Int).SetString(eHex, 16)
	if !ok1 || !ok2 || !e.IsInt64() {
		return "", fmt.Errorf("%w: the phone's key is not usable", ErrUnexpected)
	}
	ct, err := rsa.EncryptPKCS1v15(crand.Reader, &rsa.PublicKey{N: n, E: int(e.Int64())}, []byte(data))
	if err != nil {
		return "", fmt.Errorf("%w: could not encrypt the sign-in", ErrUnexpected)
	}
	h := strings.TrimLeft(hex.EncodeToString(ct), "0")
	if h == "" {
		h = "0"
	}
	if len(h)%2 == 1 {
		h = "0" + h
	}
	return h, nil
}

func md5Random() string {
	s := md5.Sum([]byte(strconv.FormatFloat(rand.Float64(), 'f', -1, 64) + strconv.FormatInt(time.Now().UnixNano(), 10)))
	return hex.EncodeToString(s[:])
}

// loginForm builds the fields of an encrypted sign-in.
func loginForm(user, pass, sid, n, e string) (url.Values, error) {
	keyHex, ivHex := md5Random(), md5Random()
	data := []byte(strconv.FormatFloat(rand.Float64(), 'f', -1, 64) + ";" + sid + ";" + pass)
	if r := len(data) % 16; r != 0 {
		data = append(data, make([]byte, 16-r)...)
	}
	key, _ := hex.DecodeString(keyHex)
	iv, _ := hex.DecodeString(ivHex)
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	enc := make([]byte, len(data))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(enc, data)
	rk, err := rsaHex(n, e, keyHex)
	if err != nil {
		return nil, err
	}
	ri, err := rsaHex(n, e, ivHex)
	if err != nil {
		return nil, err
	}
	return url.Values{"username": {user}, "pwd": {base64.StdEncoding.EncodeToString(enc)}, "rsakey": {rk}, "rsaiv": {ri}}, nil
}

type yealinkDriver struct {
	w          *web
	user, pass string // kept for Action URIs only
	rsaN, rsaE string
	signedIn   bool
}

func newYealink(base string) *yealinkDriver { return &yealinkDriver{w: newWeb(base, driverTimeout)} }

func (d *yealinkDriver) Caps() Caps {
	return Caps{SignIn: true, Read: true, PointAt: true, Restart: true, PutBack: true, Buttons: true, Tested: true}
}

func (d *yealinkDriver) Identify(ctx context.Context) (Info, error) {
	r, err := d.w.get(ctx, "/")
	if err != nil {
		return Info{}, err
	}
	if first(reRSAN, r.body) == "" { // it keeps its details on the login form
		if r, err = d.w.get(ctx, yLoginForm); err != nil {
			return Info{}, err
		}
	}
	m := first(reModel, r.body)
	if m == "" && first(reRSAN, r.body) == "" {
		return Info{}, fmt.Errorf("%w: not a Yealink web page", ErrUnexpected)
	}
	return Info{Vendor: "yealink", Model: m, Firmware: first(reFirm, r.body)}, nil
}

// SignIn makes one sign-in request. The key comes from the login form frame,
// not the outer page: a login signed with the outer key looks fine but leaves
// no session.
func (d *yealinkDriver) SignIn(ctx context.Context, user, pass string) error {
	r, err := d.w.get(ctx, "/")
	if err != nil {
		return err
	}
	n, e := first(reRSAN, r.body), first(reRSAE, r.body)
	f, err := d.w.get(ctx, yLoginForm+"&Random="+strconv.FormatFloat(rand.Float64(), 'f', -1, 64))
	if err != nil {
		return err
	}
	if v := first(reRSAN, f.body); v != "" {
		n = v
	}
	if v := first(reRSAE, f.body); v != "" {
		e = v
	}
	if n == "" || e == "" {
		return fmt.Errorf("%w: this phone uses a different web interface", ErrUnexpected)
	}
	sid := d.w.cookie("JSESSIONID")
	if sid == "" {
		return fmt.Errorf("%w: the phone gave no session", ErrUnexpected)
	}
	form, err := loginForm(user, pass, sid, n, e)
	if err != nil {
		return err
	}
	// The one and only sign-in request.
	lr, err := d.w.do(ctx, http.MethodPost, yLogin, strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if err != nil {
		return err
	}
	switch v, err := judgeLogin(lr.body); {
	case err != nil:
		return err
	case v == loginUnknown:
		// Not a verdict we know. Reading the config is the only proof, and
		// it is not a sign-in attempt.
		d.rsaN, d.rsaE, d.signedIn = n, e, true
		if _, rerr := d.Read(ctx); rerr != nil {
			d.signedIn = false
			return fmt.Errorf("%w: the sign-in answer was not recognised", ErrUnexpected)
		}
	}
	d.user, d.pass, d.rsaN, d.rsaE, d.signedIn = user, pass, n, e, true
	return nil
}

type loginVerdict int

const (
	loginOK loginVerdict = iota
	loginUnknown
)

var successWords = map[string]bool{"success": true, "ok": true, "pass": true, "done": true, "true": true, "1": true}
var failureWords = map[string]bool{"none": true, "fail": true, "failed": true, "error": true, "false": true, "0": true}

// judgeLogin maps the phone's sign-in answer to a verdict or an error.
func judgeLogin(body string) (loginVerdict, error) {
	info := resInfo(body)
	if info == nil {
		return loginUnknown, nil
	}
	status := strings.ToLower(str(info["authstatus"]))
	errno := str(info["errorno"])
	if successWords[status] {
		return loginOK, nil
	}
	if errno == "-4" || strings.Contains(status, "lock") {
		return 0, ErrLocked
	}
	if errno == "-8" {
		return 0, fmt.Errorf("%w: someone else is signed in to the phone's web page", ErrUnexpected)
	}
	if failureWords[status] {
		return 0, ErrBadPassword
	}
	return loginUnknown, nil
}

func (d *yealinkDriver) need() error {
	if !d.signedIn {
		return ErrNotSignedIn
	}
	return nil
}

func looksLikeCfg(body string) bool {
	head := strings.ToLower(body)
	if len(head) > 600 {
		head = head[:600]
	}
	return !(strings.Contains(head, "<html") || strings.Contains(head, "<!doctype") || strings.Contains(head, "_res_info_"))
}

func parseCfg(body string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' || l[0] == '[' {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if k = strings.TrimSpace(k); ok && k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}

func renderCfg(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("#!version:1.0.0.1\n\n## Put back by SipDeck\n\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s = %s\n", k, values[k])
	}
	return b.String()
}

func multipartFile(field, filename string, data []byte) (*bytes.Buffer, string) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename))
	h.Set("Content-Type", "text/plain")
	p, _ := mw.CreatePart(h)
	p.Write(data)
	mw.Close()
	return &buf, mw.FormDataContentType()
}

func (d *yealinkDriver) Read(ctx context.Context) (map[string]string, error) {
	if err := d.need(); err != nil {
		return nil, err
	}
	buf, ct := multipartFile("dummy", "", nil)
	r, err := d.w.do(ctx, http.MethodPost, yExport, buf, map[string]string{"Content-Type": ct, "Referer": d.w.base + yConfig})
	if err != nil {
		return nil, err
	}
	if r.status == 403 {
		d.signedIn = false
		return nil, ErrNotSignedIn
	}
	if r.status != 200 {
		return nil, fmt.Errorf("%w: the settings export answered %d", ErrUnexpected, r.status)
	}
	if !looksLikeCfg(r.body) {
		d.signedIn = false
		return nil, ErrNotSignedIn
	}
	out := parseCfg(r.body)
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: the settings export was empty", ErrUnexpected)
	}
	return out, nil
}

func (d *yealinkDriver) Write(ctx context.Context, values map[string]string) error {
	if err := d.need(); err != nil {
		return err
	}
	if len(values) == 0 {
		return nil
	}
	sid := d.w.cookie("JSESSIONID")
	ml, err := rsaHex(d.rsaN, d.rsaE, sid+";"+yMaxLen)
	if err != nil {
		return err
	}
	// The field is UploadName for every kind of file, as the phone's own page
	// sends it; under any other name the phone answers "failed".
	buf, ct := multipartFile("UploadName", "sipdeck.cfg", []byte(renderCfg(values)))
	r, err := d.w.do(ctx, http.MethodPost, yUpload+"&maxlength="+ml, buf, map[string]string{"Content-Type": ct, "Referer": d.w.base + yConfig})
	if err != nil {
		return err
	}
	if r.status == 403 {
		d.signedIn = false
		return ErrNotSignedIn
	}
	if r.status != 200 {
		return fmt.Errorf("%w: the settings upload answered %d", ErrUnexpected, r.status)
	}
	return judgeUpload(r.body)
}

var refusedWords = map[string]bool{"fail": true, "failed": true, "error": true, "false": true, "large": true, "noparam": true}

// judgeUpload reads the phone's answer to a settings upload the way its own
// page does: only a clear "no" is a refusal. Other words, and a status of 0,
// also come with uploads that worked.
func judgeUpload(body string) error {
	info := resInfo(body)
	if info == nil {
		return nil
	}
	if strings.EqualFold(str(info["authstatus"]), "none") {
		return ErrNotSignedIn
	}
	for _, k := range []string{"result", "status"} {
		if w := strings.ToLower(str(info[k])); refusedWords[w] {
			return fmt.Errorf("%w (%s: %s)", ErrRefused, k, w)
		}
	}
	return nil
}

// Phones can take a moment to show a setting they just accepted.
var readBackWait = 2 * time.Second

// kept says whether the phone's settings show the new address and user name.
// A user name the phone hides or leaves out can't be checked; one that is
// plainly another is a no.
func kept(got map[string]string, t Target) bool {
	if strings.TrimRight(got["static.auto_provision.server.url"], "/") != strings.TrimRight(t.URL, "/") {
		return false
	}
	u := got["static.auto_provision.server.username"]
	return t.User == "" || u == t.User || strings.Trim(u, "*") == ""
}

func firstNonNil(vs ...any) any {
	for _, v := range vs {
		if v != nil {
			return v
		}
	}
	return nil
}

func (d *yealinkDriver) PointAt(ctx context.Context, t Target) error {
	if err := d.need(); err != nil {
		return err
	}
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
	// The phone has its new address, and fetches from it when it restarts too:
	// being unable to ask for that now is no reason to undo anything.
	d.refetch(ctx)
	return nil
}

// confirm reads the settings back. Phones leave passwords out of their export,
// so the address and user name are what can be checked.
func confirm(ctx context.Context, read func(context.Context) (map[string]string, error), t Target) error {
	for try := 0; ; try++ {
		got, err := read(ctx)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrUnexpected, ErrNotConfirmed)
		}
		if kept(got, t) {
			return nil
		}
		if try == 2 {
			return fmt.Errorf("%w: the phone didn't keep its new settings address", ErrUnexpected)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrUnexpected, ErrNotConfirmed)
		case <-time.After(readBackWait):
		}
	}
}

// actionURI uses HTTP Basic and the phone's Action URI allow list. A 401 here
// means "this address isn't allowed" at least as often as "wrong password",
// so it is never read as a verdict on the password.
func (d *yealinkDriver) actionURI(ctx context.Context, key string) bool {
	hdr := map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(d.user+":"+d.pass))}
	r, err := d.w.do(ctx, http.MethodGet, "/servlet?key="+url.QueryEscape(key), nil, hdr)
	return err == nil && r.status == 200
}

var reToken = regexp.MustCompile(`g_strToken\s*=\s*["']([^"']+)["']`)

// ask makes one of the page's own requests: a POST with the token the phone
// puts in its pages for whoever is signed in.
func (d *yealinkDriver) ask(ctx context.Context, path string) error {
	form := url.Values{}
	if r, err := d.w.get(ctx, yConfig); err == nil {
		if m := reToken.FindStringSubmatch(r.body); m != nil {
			form.Set("token", m[1])
		}
	}
	r, err := d.w.do(ctx, http.MethodPost, path, strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Referer": d.w.base + yConfig})
	if err != nil {
		return err
	}
	if r.status != 200 {
		return fmt.Errorf("%w: the request answered %d", ErrUnexpected, r.status)
	}
	return judgeUpload(r.body)
}

func (d *yealinkDriver) refetch(ctx context.Context) error {
	err := d.ask(ctx, yFetchNow)
	if err == nil || d.actionURI(ctx, "AutoP") {
		return nil
	}
	return err
}

func (d *yealinkDriver) Restart(ctx context.Context) error {
	if err := d.need(); err != nil {
		return err
	}
	// A phone dropping the connection while it restarts is expected.
	err := d.ask(ctx, yReboot)
	if err == nil || errors.Is(err, ErrUnreachable) || d.actionURI(ctx, "Reboot") {
		d.signedIn = false
		return nil
	}
	return err
}

var reLinekey = regexp.MustCompile(`^linekey\.(\d+)\.(type|value|label|line)$`)

func (d *yealinkDriver) Buttons(ctx context.Context) ([]Button, error) {
	cfg, err := d.Read(ctx)
	if err != nil {
		return nil, err
	}
	by := map[int]*Button{}
	for k, v := range cfg {
		m := reLinekey.FindStringSubmatch(k)
		if m == nil {
			continue
		}
		i, _ := strconv.Atoi(m[1])
		b := by[i]
		if b == nil {
			b = &Button{Index: i}
			by[i] = b
		}
		switch m[2] {
		case "type":
			b.Type = v
		case "value":
			b.Value = v
		case "label":
			b.Label = v
		case "line":
			b.Line = v
		}
	}
	out := make([]Button, 0, len(by))
	for _, b := range by {
		out = append(out, *b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}
