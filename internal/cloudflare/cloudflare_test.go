package cloudflare

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const zone, acct = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"

func certPEM(t *testing.T) []byte {
	t.Helper()
	b, _ := json.Marshal(Cert{ZoneID: zone, AccountID: acct, APIToken: "tok-secret"})
	return append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")}), pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: b})...)
}

func TestParseCert(t *testing.T) {
	c, err := ParseCert(certPEM(t))
	if err != nil || c.ZoneID != zone || c.AccountID != acct || c.APIToken != "tok-secret" {
		t.Fatalf("got %+v %v", c, err)
	}
	if _, err := ParseCert([]byte("not a pem")); err == nil {
		t.Fatal("garbage accepted")
	}
	bad, _ := json.Marshal(Cert{ZoneID: "../x", AccountID: acct, APIToken: "t"})
	if _, err := ParseCert(pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: bad})); err == nil {
		t.Fatal("a zone id that isn't an id was accepted")
	}
}

func TestClientMakesPointsAndRemovesTunnel(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-secret" {
			w.WriteHeader(403)
			return
		}
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		ok := func(res string) { io.WriteString(w, `{"success":true,"errors":[],"result":`+res+`}`) }
		switch {
		case r.Method == "POST" && r.URL.Path == "/accounts/"+acct+"/cfd_tunnel":
			if !strings.Contains(string(body), `"name":"sipdeck-1"`) || !strings.Contains(string(body), `"tunnel_secret":"`) {
				t.Errorf("create body %s", body)
			}
			ok(`{"id":"tid","name":"sipdeck-1","token":"run-token"}`)
		case r.Method == "PUT" && r.URL.Path == "/zones/"+zone+"/tunnels/tid/routes":
			if !strings.Contains(string(body), `"user_hostname":"sipdeck.example.com"`) || !strings.Contains(string(body), `"overwrite_existing":false`) {
				t.Errorf("route body %s", body)
			}
			ok(`{"cname":"new","name":"sipdeck.example.com"}`)
		case r.Method == "GET" && r.URL.Path == "/zones/"+zone+"/dns_records":
			ok(`[{"id":"r1","type":"CNAME","content":"tid.cfargotunnel.com"},{"id":"r2","type":"CNAME","content":"other.example.net"}]`)
		case r.Method == "GET" && r.URL.Path == "/zones/"+zone:
			ok(`{"name":"example.com"}`)
		case r.Method == "DELETE":
			ok(`null`)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"success":false,"errors":[{"code":7003,"message":"no route"}]}`)
		}
	}))
	defer srv.Close()
	c := &Client{Cert: Cert{ZoneID: zone, AccountID: acct, APIToken: "tok-secret"}, Base: srv.URL}
	ctx := context.Background()
	if n, err := c.ZoneName(ctx); err != nil || n != "example.com" {
		t.Fatalf("zone name %q %v", n, err)
	}
	tun, err := c.CreateTunnel(ctx, "sipdeck-1")
	if err != nil || tun.ID != "tid" || tun.Token != "run-token" {
		t.Fatalf("create %+v %v", tun, err)
	}
	if err := c.RouteDNS(ctx, "tid", "sipdeck.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteDNS(ctx, "tid", "sipdeck.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteTunnel(ctx, "tid"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(calls, "\n")
	if !strings.Contains(joined, "DELETE /zones/"+zone+"/dns_records/r1") || strings.Contains(joined, "dns_records/r2") {
		t.Fatalf("should delete only the tunnel's own record:\n%s", joined)
	}
	if !strings.Contains(joined, "DELETE /accounts/"+acct+"/cfd_tunnel/tid?cascade=true") {
		t.Fatalf("tunnel not deleted:\n%s", joined)
	}
	if err := c.do(ctx, "GET", "/nope", nil, nil); err == nil || !strings.Contains(err.Error(), "no route") {
		t.Fatalf("API error not passed on: %v", err)
	}
}

// A stand-in cloudflared: prints the sign-in link, then writes the
// certificate into $HOME/.cloudflared as the real one does.
func TestLoginFindsLinkAndCertificate(t *testing.T) {
	dir := t.TempDir()
	certFile := filepath.Join(dir, "cert.pem")
	if err := os.WriteFile(certFile, certPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "cloudflared")
	script := "#!/bin/sh\necho 'Please open the following URL and log in with your Cloudflare account:'\necho\necho 'https://dash.cloudflare.com/argotunnel?aud=&callback=https%3A%2F%2Flogin.cloudflareaccess.org%2Fabc'\nsleep 1\nmkdir -p \"$HOME/.cloudflared\"\ncp " + certFile + " \"$HOME/.cloudflared/cert.pem\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	l := &Login{Bin: bin, Timeout: 20 * time.Second, API: "http://127.0.0.1:1"}
	u, err := l.Start(context.Background())
	if err != nil || !strings.HasPrefix(u, "https://dash.cloudflare.com/argotunnel?") {
		t.Fatalf("link %q %v", u, err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for l.Status().State == Waiting && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if st := l.Status(); st.State != Ready {
		t.Fatalf("status %+v", st)
	}
	if c, ok := l.Cert(); !ok || c.ZoneID != zone {
		t.Fatalf("cert %+v %v", c, ok)
	}
	l.Reset()
	if l.Status().State != Idle {
		t.Fatal("reset should forget the sign-in")
	}
}

func TestValidHostname(t *testing.T) {
	for h, ok := range map[string]bool{"sipdeck.example.com": true, "example.com": true, "a.b.example.com": true,
		"sipdeck.other.com": false, "bad_host.example.com": false, "-x.example.com": false, "": false} {
		if ValidHostname(h, "example.com") != ok {
			t.Errorf("%q: want %v", h, ok)
		}
	}
}
