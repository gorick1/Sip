package phones

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testPass  = "Sup3rSecretPass99"
	wrongPass = "N0tTheRightOne77"
)

var testKey, _ = rsa.GenerateKey(rand.Reader, 1024)

// fake is one pretend phone web interface. Every sign-in request is counted.
type fake struct {
	srv      *httptest.Server
	signIns  atomic.Int32
	loginOut string // what the sign-in answers when the password is wrong
	signedIn atomic.Bool
	keyCode  int // status for /servlet?key=
	echo     bool
}

func (f *fake) pageHTML() string {
	return fmt.Sprintf(`<script>var g_rsa_n = "%s"; var g_rsa_e = "010001"; var g_phonetype = "T48S"; var g_strFirmware = "66.86.0.15";</script>`,
		testKey.N.Text(16))
}

// decryptPass undoes the phone page's encryption and returns the password.
func decryptPass(r *http.Request) string {
	r.ParseForm()
	dec := func(h string) []byte {
		n, _ := new(big.Int).SetString(h, 16)
		b := make([]byte, 128)
		n.FillBytes(b)
		out, err := rsa.DecryptPKCS1v15(nil, testKey, b)
		if err != nil {
			return nil
		}
		k, _ := hex.DecodeString(string(out))
		return k
	}
	key, iv := dec(r.Form.Get("rsakey")), dec(r.Form.Get("rsaiv"))
	ct, _ := base64.StdEncoding.DecodeString(r.Form.Get("pwd"))
	if len(key) != 16 || len(iv) != 16 || len(ct)%16 != 0 || len(ct) == 0 {
		return ""
	}
	pt := make([]byte, len(ct))
	blk, _ := aes.NewCipher(key)
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(pt, ct)
	parts := strings.SplitN(strings.TrimRight(string(pt), "\x00"), ";", 3)
	if len(parts) != 3 {
		return ""
	}
	return parts[2]
}

func newYealinkFake() *fake {
	f := &fake{loginOut: `<div id="_RES_INFO_">{"authstatus":"error","errorno":"-3"}</div>`, keyCode: 401}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "sid1", Path: "/"})
		w.Write([]byte(f.pageHTML()))
	})
	mux.HandleFunc("/servlet", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("key") != "":
			w.WriteHeader(f.keyCode)
		case q.Get("q") == "loginForm":
			w.Write([]byte(f.pageHTML()))
		case q.Get("q") == "login":
			f.signIns.Add(1)
			if decryptPass(r) == testPass {
				f.signedIn.Store(true)
				w.Write([]byte(`<div id="_RES_INFO_">{"authstatus":"done"}</div>`))
				return
			}
			if f.echo {
				fmt.Fprintf(w, "%s %s", f.loginOut, r.FormValue("pwd"))
				return
			}
			w.Write([]byte(f.loginOut))
		case q.Get("q") == "exportcfgconfig":
			if !f.signedIn.Load() {
				w.Write([]byte(`<div id="_RES_INFO_">{"authstatus":"none"}</div>`))
				return
			}
			w.Write([]byte("#!version:1.0.0.1\nstatic.auto_provision.server.url = http://old\nlinekey.1.type = 16\nlinekey.1.value = 101\nlinekey.1.label = Bed\nlinekey.1.line = 1\n"))
		case q.Get("q") == "reboot" || q.Get("q") == "autopnow":
			w.WriteHeader(200)
		default:
			w.WriteHeader(404)
		}
	})
	f.srv = httptest.NewServer(mux)
	return f
}

type gxpFake struct {
	srv      *httptest.Server
	signIns  atomic.Int32
	blank    bool
	out      string
	dropAuth bool
	stored   map[string]string
	writes   atomic.Int32
	mu       sync.Mutex
	ops      []string // system operations, sent the way the phone's page does
}

func newGXPFake() *gxpFake {
	f := &gxpFake{out: `{"response":"error","body":"wrong password"}`, stored: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/cgi-bin/api.values.post", func(w http.ResponseWriter, r *http.Request) {
		f.writes.Add(1)
		r.ParseForm()
		for k, v := range r.Form {
			if k == "sid" || (f.dropAuth && (k == "P1360" || k == "P1361")) {
				continue
			}
			f.stored[k] = v[0]
		}
		w.Write([]byte(`{"response":"success"}`))
	})
	mux.HandleFunc("/cgi-bin/api-sys_operation", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			f.mu.Lock()
			f.ops = append(f.ops, r.FormValue("request"))
			f.mu.Unlock()
		}
		w.Write([]byte(`{"response":"success"}`))
	})
	mux.HandleFunc("/cgi-bin/dologin", func(w http.ResponseWriter, r *http.Request) {
		f.signIns.Add(1)
		r.ParseForm()
		if r.Form.Get("password") == testPass {
			w.Write([]byte(`{"response":"success","body":{"sid":"abc"}}`))
			return
		}
		w.Write([]byte(f.out))
	})
	mux.HandleFunc("/cgi-bin/api.values.get", func(w http.ResponseWriter, r *http.Request) {
		req := r.URL.Query().Get("request")
		if req == "phone_model" {
			w.Write([]byte(`{"response":"success","body":{"phone_model":"GXP2170"}}`))
			return
		}
		vals := []string{}
		for _, c := range strings.Split(req, ":") {
			v := ""
			if !f.blank {
				v = "x" + c
				if sv, ok := f.stored[c]; ok {
					v = sv
				}
			}
			vals = append(vals, fmt.Sprintf("%q:%q", c, v))
		}
		w.Write([]byte(`{"response":"success","body":{` + strings.Join(vals, ",") + `}}`))
	})
	f.srv = httptest.NewServer(mux)
	return f
}

// gacFake answers like a GAC2500: settings are bare numbers, and everything
// but the product name and the sign-in needs the session cookie.
type gacFake struct {
	srv     *httptest.Server
	signIns atomic.Int32
	msg     string
	cfg     map[string]string
	applied bool
	polls   int
	reboots int
	flag    string
	forgets bool // says yes to new settings but doesn't keep them
}

func newGACFake() *gacFake {
	f := &gacFake{msg: "Authentication Failed", cfg: map[string]string{"237": "fm.grandstream.com/gs", "212": "2", "35": "204", "270": "Conference room"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/manager", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("action") {
		case "product":
			w.Write([]byte("Response=Success\r\nProduct=GAC2500\r\n"))
		case "loginrealm":
			w.Write([]byte("nonce12345"))
		case "login":
			f.signIns.Add(1)
			sum := sha256.Sum256([]byte("admin:nonce12345:" + testPass))
			if q.Get("Secret") == hex.EncodeToString(sum[:]) {
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "s1", Path: "/"})
				w.Write([]byte("Response=Success\r\nSID=s\r\n"))
				return
			}
			w.Write([]byte("Response=Error\r\nMessage=" + f.msg + "\r\n"))
		default:
			if c, err := r.Cookie("session"); err != nil || c.Value != "s1" {
				w.Write([]byte("Response=Error\r\nMessage=Authentication Required\r\n"))
				return
			}
			f.signedIn(w, q)
		}
	})
	f.srv = httptest.NewServer(mux)
	return f
}

func (f *gacFake) signedIn(w http.ResponseWriter, q url.Values) {
	out := "Response=Success\r\n"
	switch q.Get("action") {
	case "get":
		for i := 0; q.Has(fmt.Sprintf("var-%04d", i)); i++ {
			k := q.Get(fmt.Sprintf("var-%04d", i))
			out += k + "=" + url.PathEscape(f.cfg[k]) + "\r\n"
		}
	case "put":
		f.flag = q.Get("flag")
		for i := 0; !f.forgets && q.Has(fmt.Sprintf("var-%04d", i)); i++ {
			f.cfg[q.Get(fmt.Sprintf("var-%04d", i))] = q.Get(fmt.Sprintf("val-%04d", i))
		}
	case "applypvalue":
		f.applied = true
	case "applypvaluersps":
		f.polls++
		out += fmt.Sprintf("phrebootresponse=%d\r\n", max(0, 2-f.polls))
	case "network":
		out += "mac=00:0B:82:AA:BB:CC\r\nip=192.0.2.9\r\n"
	case "reboot":
		f.reboots++
	default:
		out = "Response=Error\r\nMessage=Unknown\r\n"
	}
	io.WriteString(w, out)
}

func TestGAC(t *testing.T) {
	old := applyWait
	applyWait = time.Millisecond
	defer func() { applyWait = old }()
	ctx := context.Background()
	f := newGACFake()
	defer f.srv.Close()
	d := newGAC(f.srv.URL)
	if _, err := d.Read(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("read with no session: %v", err)
	}
	if err := d.SignIn(ctx, "admin", testPass); err != nil {
		t.Fatal(err)
	}
	got, err := d.Read(ctx)
	if err != nil || got["P35"] != "204" || got["P270"] != "Conference room" {
		t.Fatalf("read: %v %v", got, err)
	}
	if mac, err := d.PhoneMAC(ctx); err != nil || mac != "00:0B:82:AA:BB:CC" {
		t.Fatalf("mac: %q %v", mac, err)
	}
	pass := "a+b &c=d%"
	if err := d.PointAt(ctx, Target{URL: "http://192.0.2.1:8088/", User: "pabcd1234", Pass: pass}); err != nil {
		t.Fatal(err)
	}
	if f.cfg["237"] != "192.0.2.1:8088/" || f.cfg["212"] != "1" || f.cfg["1360"] != "pabcd1234" || f.cfg["1361"] != pass || !f.applied || f.polls != 2 {
		t.Fatalf("after pointing: %v, applied %v after %d polls", f.cfg, f.applied, f.polls)
	}
	secret := "S3cret+/&=%"
	if err := d.SetLine(ctx, map[string]string{"P271": "1", "P35": "204", "P36": "204", "P34": secret, "P47": "192.0.2.1:5060", "P48": ""}); err != nil {
		t.Fatal(err)
	}
	if f.cfg["34"] != secret || f.cfg["47"] != "192.0.2.1:5060" || f.flag != "1" || f.cfg["20713"] != "1" {
		t.Fatalf("after setting the line: %v, flag %s", f.cfg, f.flag)
	}
	if err := d.Restart(ctx); err != nil || f.reboots != 1 {
		t.Fatalf("restart: %v, %d restarts", err, f.reboots)
	}
	if err := d.Restart(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("restart with no session: %v", err)
	}
	// A phone that says yes but keeps the old address is found out.
	f2 := newGACFake()
	defer f2.srv.Close()
	f2.forgets = true
	d = newGAC(f2.srv.URL)
	if err := d.SignIn(ctx, "admin", testPass); err != nil {
		t.Fatal(err)
	}
	if err := d.PointAt(ctx, Target{URL: "http://192.0.2.1:8088/"}); !errors.Is(err, ErrUnexpected) {
		t.Fatalf("an address that wasn't kept: %v", err)
	}
	if err := d.SetLine(ctx, map[string]string{"P35": "299"}); !errors.Is(err, ErrUnexpected) {
		t.Fatalf("a line that wasn't kept: %v", err)
	}
}

// restFake answers like a T46U: sign-in is a form, and every other POST needs
// the token it gives whoever is signed in.
type restFake struct {
	srv       *httptest.Server
	signIns   atomic.Int32
	reboots   atomic.Int32
	fetches   atomic.Int32
	locked    bool
	nested    bool
	refuse    string // the path that answers "failed"
	msg       string
	signedIn  bool
	cfg       map[string]string
	lastToken string
}

func newRESTFake() *restFake {
	f := &restFake{msg: "error_username_or_password_is_wrong", cfg: map[string]string{"static.auto_provision.server.url": "http://old.example/", "account.1.user_name": "203"}}
	failed := func(w http.ResponseWriter, status, msg string) {
		fmt.Fprintf(w, `{"ret":"failed","data":false,"error":{"webStatus":%q,"msg":%q,"phoneName":"T46U","firmware":"108.86.0.70"}}`, status, msg)
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.locked {
			failed(w, "lock", "")
			return
		}
		switch r.URL.Path {
		case "/api/auth/login":
			f.signIns.Add(1)
			if r.Method != http.MethodPost || r.PostFormValue("username") != "admin" || r.PostFormValue("pwd") != testPass {
				failed(w, "noauth", f.msg)
				return
			}
			f.signedIn = true
			io.WriteString(w, `{"ret":"ok","data":true}`)
			return
		case "/api/common/info":
			b, _ := io.ReadAll(r.Body)
			switch {
			case !f.signedIn:
				failed(w, "noauth", "")
			case !strings.Contains(string(b), `"wui"`):
				io.WriteString(w, `{"ret":"ok","data":{"phoneName":"T46U"}}`)
			default:
				f.lastToken = fmt.Sprintf("t%d", time.Now().UnixNano())
				if f.nested {
					fmt.Fprintf(w, `{"ret":"ok","data":{"wui":{"common":{"token":%q}}}}`, f.lastToken)
				} else {
					fmt.Fprintf(w, `{"ret":"ok","data":{"wui.common.token":%q,"wui.device.phoneName":"T46U"}}`, f.lastToken)
				}
			}
			return
		}
		if !f.signedIn || r.Method != http.MethodPost || r.FormValue("token") != f.lastToken || f.lastToken == "" {
			failed(w, "noauth", "")
			return
		}
		if r.URL.Path == f.refuse {
			failed(w, "", "error_busy")
			return
		}
		switch {
		case r.URL.Path == "/api/diagnosis/cfg/file" && r.URL.Query().Get("action") == "export":
			io.WriteString(w, renderCfg(f.cfg))
			return
		case r.URL.Path == "/api/diagnosis/cfg/file":
			up, h, err := r.FormFile("file")
			if err != nil || !strings.HasSuffix(h.Filename, ".cfg") {
				failed(w, "", "error_file")
				return
			}
			b, _ := io.ReadAll(up)
			for k, v := range parseCfg(string(b)) {
				f.cfg[k] = v
			}
		case r.URL.Path == "/api/autop/now":
			f.fetches.Add(1)
		case r.URL.Path == "/api/system/reboot":
			f.reboots.Add(1)
			f.signedIn = false
		default:
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, `{"ret":"ok","data":true}`)
	}))
	return f
}

func TestYealinkREST(t *testing.T) {
	ctx := context.Background()
	for _, nested := range []bool{false, true} {
		f := newRESTFake()
		defer f.srv.Close()
		f.nested = nested
		d := newYealinkREST(f.srv.URL)
		if err := d.Restart(ctx); !errors.Is(err, ErrNotSignedIn) {
			t.Fatalf("restart with no session: %v", err)
		}
		if err := d.SignIn(ctx, "admin", testPass); err != nil {
			t.Fatal(err)
		}
		if got, err := d.Read(ctx); err != nil || got["account.1.user_name"] != "203" {
			t.Fatalf("read: %v %v", got, err)
		}
		if err := d.PointAt(ctx, Target{URL: "http://192.0.2.1:8088/", User: "pabcd1234", Pass: "x"}); err != nil {
			t.Fatal(err)
		}
		if f.cfg["static.auto_provision.server.url"] != "http://192.0.2.1:8088/" || f.fetches.Load() != 1 {
			t.Fatalf("after pointing: %v, %d fetches", f.cfg, f.fetches.Load())
		}
		if err := d.Restart(ctx); err != nil || f.reboots.Load() != 1 {
			t.Fatalf("restart: %v, %d restarts", err, f.reboots.Load())
		}
	}
	// Refusals are told apart from a lost session, with the phone's own code.
	f := newRESTFake()
	defer f.srv.Close()
	d := newYealinkREST(f.srv.URL)
	if err := d.SignIn(ctx, "admin", testPass); err != nil {
		t.Fatal(err)
	}
	f.refuse = "/api/system/reboot"
	if err := d.Restart(ctx); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "error_busy") {
		t.Fatalf("refused restart: %v", err)
	}
	f.signedIn = false
	if _, err := d.Read(ctx); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("read after the session ended: %v", err)
	}
}

// wrongPasswordRuns builds every driver against a fake that refuses the
// password, and returns what each made of it.
type run struct {
	name    string
	drv     Driver
	signIns func() int32
	close   func()
}

func wrongRuns(locked bool) []run {
	var out []run
	y := newYealinkFake()
	if locked {
		y.loginOut = `<div id="_RES_INFO_">{"authstatus":"error","errorno":"-4"}</div>`
	}
	out = append(out, run{"yealink", newYealink(y.srv.URL), func() int32 { return y.signIns.Load() }, y.srv.Close})
	g := newGXPFake()
	if locked {
		g.out = `{"response":"error","body":"account locked"}`
	}
	out = append(out, run{"grandstream", newGXP(g.srv.URL), func() int32 { return g.signIns.Load() }, g.srv.Close})
	c := newGACFake()
	if locked {
		c.msg = "Account is locked"
	}
	out = append(out, run{"gac", newGAC(c.srv.URL), func() int32 { return c.signIns.Load() }, c.srv.Close})
	r := newRESTFake()
	if locked {
		r.msg = "error"
		// locked after the first failure rather than before it
		r.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/api/auth/login" {
				r.signIns.Add(1)
				w.Write([]byte(`{"ret":"failed","error":{"webStatus":"lock","lockTime":10}}`))
				return
			}
			w.Write([]byte(`{"ret":"ok","data":{"phoneName":"T46U"}}`))
		})
	}
	out = append(out, run{"yealink-new", newYealinkREST(r.srv.URL), func() int32 { return r.signIns.Load() }, r.srv.Close})
	return out
}

func TestSignInOnce(t *testing.T) {
	for _, locked := range []bool{false, true} {
		want := ErrBadPassword
		if locked {
			want = ErrLocked
		}
		for _, r := range wrongRuns(locked) {
			t.Run(fmt.Sprintf("%s/locked=%v", r.name, locked), func(t *testing.T) {
				defer r.close()
				err := r.drv.SignIn(context.Background(), "admin", wrongPass)
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
				if n := r.signIns(); n != 1 {
					t.Fatalf("%d sign-in requests, want exactly 1", n)
				}
			})
		}
	}
	// The right password works, with the same single request.
	y := newYealinkFake()
	g := newGXPFake()
	c := newGACFake()
	rf := newRESTFake()
	defer y.srv.Close()
	defer g.srv.Close()
	defer c.srv.Close()
	defer rf.srv.Close()
	for name, d := range map[string]Driver{"yealink": newYealink(y.srv.URL), "grandstream": newGXP(g.srv.URL), "gac": newGAC(c.srv.URL), "yealink-new": newYealinkREST(rf.srv.URL)} {
		if err := d.SignIn(context.Background(), "admin", testPass); err != nil {
			t.Fatalf("%s: right password refused: %v", name, err)
		}
	}
	// A phone that already says it is locked is not asked at all.
	lf := newRESTFake()
	lf.locked = true
	defer lf.srv.Close()
	if err := newYealinkREST(lf.srv.URL).SignIn(context.Background(), "admin", testPass); !errors.Is(err, ErrLocked) || lf.signIns.Load() != 0 {
		t.Fatalf("locked phone: %v, %d sign-ins", err, lf.signIns.Load())
	}
}

func TestGrandstreamBlankRead(t *testing.T) {
	f := newGXPFake()
	defer f.srv.Close()
	d := newGXP(f.srv.URL)
	if _, err := d.Read(context.Background()); !errors.Is(err, ErrNotSignedIn) {
		t.Fatalf("read with no session: %v", err)
	}
	if err := d.SignIn(context.Background(), "admin", testPass); err != nil {
		t.Fatal(err)
	}
	f.blank = true
	m, err := d.Read(context.Background())
	if !errors.Is(err, ErrNotSignedIn) || m != nil {
		t.Fatalf("all-blank read gave %v, %v", m, err)
	}
	// And a blank answer is never taken as the phone's address either.
	d2 := newGXP(f.srv.URL)
	d2.SignIn(context.Background(), "admin", testPass)
	if err := d2.PointAt(context.Background(), Target{URL: "192.0.2.1/cfg"}); err == nil {
		t.Fatal("point-at passed on a blank read-back")
	}
	f.blank = false
	if m, err := d.Read(context.Background()); err == nil && len(m) == 0 {
		t.Fatal("empty map without an error")
	}
}

func TestServletKey401NotPassword(t *testing.T) {
	f := newYealinkFake() // /servlet?key= answers 401
	defer f.srv.Close()
	d := newYealink(f.srv.URL)
	if err := d.SignIn(context.Background(), "admin", testPass); err != nil {
		t.Fatal(err)
	}
	if err := d.Restart(context.Background()); err != nil {
		t.Fatalf("restart should fall back to the page's own call: %v", err)
	}
	// With the page's own call failing too, the error is still not a password error.
	g := newYealinkFake()
	defer g.srv.Close()
	d = newYealink(g.srv.URL)
	if err := d.SignIn(context.Background(), "admin", testPass); err != nil {
		t.Fatal(err)
	}
	g.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	err := d.refetch(context.Background())
	if err == nil || errors.Is(err, ErrBadPassword) {
		t.Fatalf("a 401 was read as a password verdict: %v", err)
	}
	if d.actionURI(context.Background(), "AutoP") {
		t.Fatal("401 counted as success")
	}
}

func TestSecretsNotInErrors(t *testing.T) {
	pw := "wrong-" + testPass
	check := func(label string, err error) {
		if err != nil && strings.Contains(err.Error(), pw) {
			t.Errorf("%s: error contains the password: %v", label, err)
		}
	}
	for _, locked := range []bool{false, true} {
		for _, r := range wrongRuns(locked) {
			check(r.name, r.drv.SignIn(context.Background(), "admin", pw))
			r.close()
		}
	}
	// A phone that echoes what it was sent.
	y := newYealinkFake()
	y.echo = true
	y.loginOut = `<div id="_RES_INFO_">{"authstatus":"weird"}</div>`
	defer y.srv.Close()
	check("echo", newYealink(y.srv.URL).SignIn(context.Background(), "admin", pw))
	// A phone that went away.
	gone := httptest.NewServer(http.NotFoundHandler())
	url := gone.URL
	gone.Close()
	for _, d := range []Driver{newYealink(url), newGXP(url), newGAC(url), newYealinkREST(url)} {
		err := d.SignIn(context.Background(), "admin", pw)
		check("unreachable", err)
		if !errors.Is(err, ErrUnreachable) {
			t.Errorf("unreachable phone gave %v", err)
		}
	}
	// Point-at with a password in the target, against a phone that refuses.
	g := newGXPFake()
	defer g.srv.Close()
	d := newGXP(g.srv.URL)
	d.SignIn(context.Background(), "admin", testPass)
	g.dropAuth = true
	err := d.PointAt(context.Background(), Target{URL: "192.0.2.1/x", User: "pabcd1234", Pass: pw})
	check("pointat", err)
	if !errors.Is(err, ErrUnexpected) || !strings.Contains(err.Error(), "reset path") {
		t.Fatalf("a phone that doesn't keep the login should be sent to the reset path: %v", err)
	}
	// A phone that does keep it is fine.
	g.dropAuth = false
	if err := d.PointAt(context.Background(), Target{URL: "192.0.2.1/x", User: "pabcd1234", Pass: pw}); err != nil {
		t.Fatalf("kept login refused: %v", err)
	}
}

func TestDetectAndCaps(t *testing.T) {
	cases := map[string]string{}
	y, g, c, r := newYealinkFake(), newGXPFake(), newGACFake(), newRESTFake()
	defer y.srv.Close()
	defer g.srv.Close()
	defer c.srv.Close()
	defer r.srv.Close()
	cases[y.srv.URL], cases[g.srv.URL], cases[c.srv.URL], cases[r.srv.URL] = "T48S", "GXP2170", "GAC2500", "T46U"
	for base, model := range cases {
		d, info, err := detectAt(context.Background(), base)
		if err != nil || info.Model != model {
			t.Fatalf("%s: %v %+v", base, err, info)
		}
		if _, ok := d.(*gacDriver); ok && (d.Caps() != Caps{SignIn: true, Read: true, PointAt: true, Restart: true}) {
			t.Fatal("GAC caps wrong")
		}
	}
}

// A redirect is never followed: a request is one request, so a password can't
// be sent twice (or to another address) behind the caller's back.
func TestRedirectNotFollowed(t *testing.T) {
	var posts, all int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		all++
		if r.Method == http.MethodPost {
			posts++
		}
		mu.Unlock()
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	w := newWeb(srv.URL, time.Second)
	rep, err := w.do(context.Background(), http.MethodPost, "/login", strings.NewReader("pwd=x"), nil)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if rep.status != http.StatusTemporaryRedirect || posts != 1 || all != 1 {
		t.Fatalf("status %d, %d posts, %d requests", rep.status, posts, all)
	}
}

func TestGXPPointAtUsesHTTPAndThePagesOwnRequests(t *testing.T) {
	f := newGXPFake()
	defer f.srv.Close()
	d := newGXP(f.srv.URL)
	ctx := context.Background()
	if err := d.SignIn(ctx, "admin", testPass); err != nil {
		t.Fatal(err)
	}
	if err := d.PointAt(ctx, Target{URL: "http://192.0.2.1:8088/", User: "pabcd1234", Pass: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Restart(ctx); err != nil {
		t.Fatal(err)
	}
	if f.stored["P212"] != "1" {
		t.Errorf("settings are fetched by %q, want 1 (HTTP)", f.stored["P212"])
	}
	if ops := strings.Join(f.ops, " "); !strings.HasSuffix(ops, "PROV REBOOT") {
		t.Errorf("operations: %s", ops)
	}
}
