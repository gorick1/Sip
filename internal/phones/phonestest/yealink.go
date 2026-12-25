// Package phonestest holds pretend phones for tests and for trying SipDeck
// without hardware. The pretend Yealink speaks the servlet web interface: the
// encrypted sign-in, config export and upload, restart and "fetch now".
package phonestest

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// Yealink is a pretend T48S.
type Yealink struct {
	Password string // the web password it accepts
	Model    string
	// FormOnly makes "/" send visitors to the login form over https, and
	// /api/common/info answer without a name, as firmware 66.86 does.
	FormOnly bool

	mu       sync.Mutex
	key      *rsa.PrivateKey
	config   map[string]string
	signedIn bool
	signIns  int
	reboots  int
	locked   bool
}

const token = "tok123"

// NewYealink makes a pretend phone with a few settings already set.
func NewYealink(password string) *Yealink {
	k, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		panic(err)
	}
	return &Yealink{Password: password, Model: "T48S", key: k, config: map[string]string{
		"static.auto_provision.server.url": "http://old-pbx.example/",
		"account.1.user_name":              "old",
		"local_time.time_zone":             "-5",
		"linekey.1.type":                   "15",
		"linekey.1.label":                  "Line",
		"linekey.2.type":                   "16",
		"linekey.2.value":                  "101",
		"linekey.2.label":                  "Kitchen",
		"linekey.3.type":                   "17",
		"linekey.3.value":                  "http://ha.example:8123/api/webhook/lights",
		"linekey.3.label":                  "Lights",
		"linekey.4.type":                   "99",
		"linekey.4.label":                  "Odd one",
	}}
}

// Config returns a copy of what the phone currently holds.
func (y *Yealink) Config() map[string]string {
	y.mu.Lock()
	defer y.mu.Unlock()
	out := map[string]string{}
	for k, v := range y.config {
		out[k] = v
	}
	return out
}

// SignIns is how many sign-in requests the phone has seen.
func (y *Yealink) SignIns() int { y.mu.Lock(); defer y.mu.Unlock(); return y.signIns }

// Reboots is how many times it was restarted.
func (y *Yealink) Reboots() int { y.mu.Lock(); defer y.mu.Unlock(); return y.reboots }

// Lock makes every sign-in answer "locked".
func (y *Yealink) Lock() { y.mu.Lock(); y.locked = true; y.mu.Unlock() }

func (y *Yealink) page() string {
	return fmt.Sprintf(`<script>var g_rsa_n = "%s"; var g_rsa_e = "010001"; var g_phonetype = "%s"; var g_strFirmware = "66.86.0.15";</script>`,
		y.key.N.Text(16), y.Model)
}

func (y *Yealink) decrypt(r *http.Request) string {
	r.ParseForm()
	dec := func(h string) []byte {
		n, ok := new(big.Int).SetString(h, 16)
		if !ok {
			return nil
		}
		b := make([]byte, y.key.Size())
		n.FillBytes(b)
		out, err := rsa.DecryptPKCS1v15(nil, y.key, b)
		if err != nil {
			return nil
		}
		k, _ := hex.DecodeString(string(out))
		return k
	}
	key, iv := dec(r.Form.Get("rsakey")), dec(r.Form.Get("rsaiv"))
	ct, _ := base64.StdEncoding.DecodeString(r.Form.Get("pwd"))
	if len(key) != 16 || len(iv) != 16 || len(ct) == 0 || len(ct)%16 != 0 {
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

// Handler serves the phone's web interface.
func (y *Yealink) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if y.FormOnly {
			switch {
			case r.URL.Path == "/api/common/info":
				io.WriteString(w, `{"ret":"failed","data":false,"error":{"webStatus":"noauth"}}`)
			case r.URL.Path == "/":
				w.Header().Set("Location", "https://"+r.Host+"/servlet?m=mod_listener&p=login&q=loginForm&jumpto=status")
				w.WriteHeader(http.StatusFound)
			default:
				http.NotFound(w, r)
			}
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "fakesession", Path: "/"})
		io.WriteString(w, y.page())
	})
	mux.HandleFunc("/servlet", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if y.FormOnly {
			if r.TLS == nil {
				w.Header().Set("Location", "https://"+r.Host+r.URL.RequestURI())
				w.WriteHeader(http.StatusFound)
				return
			}
			if q.Get("q") == "loginForm" {
				http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "fakesession", Path: "/"})
			}
		}
		y.mu.Lock()
		defer y.mu.Unlock()
		switch {
		case q.Get("key") != "":
			w.WriteHeader(http.StatusUnauthorized) // the action URI list doesn't allow us
		case q.Get("q") == "loginForm":
			io.WriteString(w, y.page())
		case q.Get("q") == "login":
			y.signIns++
			switch {
			case y.locked:
				io.WriteString(w, `<div id="_RES_INFO_">{"authstatus":"error","errorno":"-4"}</div>`)
			case y.decrypt(r) == y.Password:
				y.signedIn = true
				io.WriteString(w, `<div id="_RES_INFO_">{"authstatus":"done"}</div>`)
			default:
				io.WriteString(w, `<div id="_RES_INFO_">{"authstatus":"error","errorno":"-3"}</div>`)
			}
		case q.Get("q") == "exportcfgconfig":
			if !y.signedIn {
				io.WriteString(w, `<div id="_RES_INFO_">{"authstatus":"none"}</div>`)
				return
			}
			keys := make([]string, 0, len(y.config))
			for k := range y.config {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			io.WriteString(w, "#!version:1.0.0.1\n")
			for _, k := range keys {
				fmt.Fprintf(w, "%s = %s\n", k, y.config[k])
			}
		case q.Get("p") == "upload":
			if !y.signedIn {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			r.ParseMultipartForm(1 << 20)
			f, _, err := r.FormFile("UploadName")
			if err != nil {
				io.WriteString(w, `<div id="_RES_INFO_">{"result":"failed"}</div>`)
				return
			}
			defer f.Close()
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				l := strings.TrimSpace(sc.Text())
				if k, v, ok := strings.Cut(l, "="); ok && !strings.HasPrefix(l, "#") {
					y.config[strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
			}
			io.WriteString(w, `<div id="_RES_INFO_">{"status":"ok"}</div>`)
		case q.Get("p") == "settings-config" && y.signedIn:
			io.WriteString(w, `<script>var g_strToken = "`+token+`";</script>`)
		case q.Get("q") == "reboot" && q.Get("m") == "mod_upgrade", q.Get("q") == "autopnow":
			// Like the real phone: only the page's own request, with its token.
			if !y.signedIn || r.Method != http.MethodPost || r.FormValue("token") != token {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if q.Get("q") == "reboot" {
				y.reboots++
				y.signedIn = false
			}
		default:
			http.NotFound(w, r)
		}
	})
	return mux
}
