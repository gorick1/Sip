package phones_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gorick1/Sip/internal/phones"
	"github.com/gorick1/Sip/internal/phones/phonestest"
)

// A T48S on firmware 66.86 redirects "/" to its login form and also answers
// the newer interface's info page. Taken for the newer kind, it refuses every
// password, right or wrong.
func TestServletPhoneBehindRedirectIsRecognisedAndSignsIn(t *testing.T) {
	y := phonestest.NewYealink("RightPassword11")
	y.FormOnly = true
	plain, secure := httptest.NewServer(y.Handler()), httptest.NewTLSServer(y.Handler())
	defer plain.Close()
	defer secure.Close()
	hp, sp := phones.HTTPPort, phones.HTTPSPort
	defer func() { phones.HTTPPort, phones.HTTPSPort = hp, sp }()
	phones.HTTPPort = plain.Listener.Addr().(*net.TCPAddr).Port
	phones.HTTPSPort = secure.Listener.Addr().(*net.TCPAddr).Port

	ctx := context.Background()
	d, info, err := phones.Detect(ctx, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if info.Model != "T48S" || info.Firmware != "66.86.0.15" || !d.Caps().Tested {
		t.Fatalf("taken for something else: %+v %+v", info, d.Caps())
	}
	if err := d.SignIn(ctx, "admin", "RightPassword11"); err != nil {
		t.Fatalf("the right password was refused: %v", err)
	}
	if v, err := d.Read(ctx); err != nil || v["linekey.2.value"] != "101" {
		t.Fatalf("read %v %v", v, err)
	}
	if err := d.PointAt(ctx, phones.Target{URL: "http://192.0.2.1:8088/", User: "pabcd1234", Pass: "x"}); err != nil {
		t.Fatalf("the settings address wasn't taken: %v", err)
	}
	if got := y.Config()["static.auto_provision.server.url"]; got != "http://192.0.2.1:8088/" {
		t.Fatalf("the phone holds %q", got)
	}
	if err := d.Restart(ctx); err != nil || y.Reboots() != 1 {
		t.Fatalf("the phone didn't restart: %v", err)
	}
	if y.SignIns() != 1 {
		t.Fatalf("%d sign-ins", y.SignIns())
	}
}

// A T46U serves its page over https only, but answers its information page over
// http too. The password must go to the https one.
func TestNewerYealinkIsReachedOverHTTPS(t *testing.T) {
	const info = `{"ret":"failed","data":false,"error":{"webStatus":"noauth","phoneName":"T46U","firmware":"108.86.0.70"}}`
	logins := map[string]int{}
	handler := func(scheme string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/":
				if scheme == "http" {
					http.Redirect(w, r, "https://127.0.0.1:443/api", http.StatusFound)
				}
			case "/api/common/info":
				io.WriteString(w, info)
			case "/api/auth/login":
				logins[scheme]++
				io.WriteString(w, `{"ret":"ok","data":true}`)
			default:
				http.NotFound(w, r)
			}
		})
	}
	plain, secure := httptest.NewServer(handler("http")), httptest.NewTLSServer(handler("https"))
	defer plain.Close()
	defer secure.Close()
	hp, sp := phones.HTTPPort, phones.HTTPSPort
	defer func() { phones.HTTPPort, phones.HTTPSPort = hp, sp }()
	phones.HTTPPort = plain.Listener.Addr().(*net.TCPAddr).Port
	phones.HTTPSPort = secure.Listener.Addr().(*net.TCPAddr).Port

	d, i, err := phones.Detect(context.Background(), "127.0.0.1")
	if err != nil || i.Model != "T46U" {
		t.Fatalf("%+v %v", i, err)
	}
	if err := d.SignIn(context.Background(), "admin", "x"); err != nil || logins["https"] != 1 || logins["http"] != 0 {
		t.Fatalf("%v, sign-ins %v", err, logins)
	}
}
