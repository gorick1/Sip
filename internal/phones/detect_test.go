package phones_test

import (
	"context"
	"net"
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
