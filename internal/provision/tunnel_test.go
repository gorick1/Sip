package provision

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

// A tunnel pointed at the phone setup port gets nothing, and the attempts
// are not counted against the (loopback) address.
func TestProvisioningRefusesTunnelTraffic(t *testing.T) {
	srv, _, _ := testServer(t)
	for _, hdr := range [][2]string{{"Cf-Connecting-Ip", "203.0.113.9"}, {"Cf-Ray", "abc"}, {"Cdn-Loop", "cloudflare"}} {
		for _, path := range []string{"/", "/y000000000000.cfg", "/hooks/door/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "/ca.crt"} {
			for i := 0; i < guardFree+5; i++ {
				r := httptest.NewRequest("POST", path, nil)
				r.RemoteAddr = "127.0.0.1:5000"
				r.Header.Set(hdr[0], hdr[1])
				r.SetBasicAuth("prov", "wrong")
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, r)
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "phone setup port") {
					t.Fatalf("%s %s: %d %q", hdr[0], path, w.Code, w.Body)
				}
			}
		}
	}
	if srv.guard.blocked(netip.MustParseAddr("127.0.0.1")) {
		t.Fatal("tunnel requests were counted against loopback")
	}
}
