package web

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/cloudflare"
	"github.com/gorick1/Sip/internal/store"
)

// The whole sign-in: a stand-in cloudflared gives the link and the
// certificate, a stand-in Cloudflare API makes the tunnel and its DNS name.
func TestCloudflareSignInMakesAndRemovesTunnel(t *testing.T) {
	const zone, acct, apiTok = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210", "cf-api-token-secret"
	const tunID = "11111111-2222-3333-4444-555555555555"
	runTok := strings.Repeat("A", 80)
	var mu sync.Mutex
	var calls []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		ok := func(res string) { io.WriteString(w, `{"success":true,"errors":[],"result":`+res+`}`) }
		switch {
		case r.URL.Path == "/zones/"+zone && r.Method == "GET":
			ok(`{"name":"example.com"}`)
		case strings.HasSuffix(r.URL.Path, "/cfd_tunnel") && r.Method == "POST":
			ok(`{"id":"` + tunID + `","name":"sipdeck-x","token":"` + runTok + `"}`)
		case strings.HasSuffix(r.URL.Path, "/routes"):
			ok(`{"cname":"new"}`)
		case strings.HasSuffix(r.URL.Path, "/dns_records") && r.Method == "GET":
			ok(`[{"id":"rec1","type":"CNAME","content":"` + tunID + `.cfargotunnel.com"}]`)
		default:
			ok(`null`)
		}
	}))
	defer api.Close()

	dir := t.TempDir()
	certJSON, _ := json.Marshal(cloudflare.Cert{ZoneID: zone, AccountID: acct, APIToken: apiTok})
	certFile := filepath.Join(dir, "cert.pem")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "ARGO TUNNEL TOKEN", Bytes: certJSON}), 0o600)
	bin := filepath.Join(dir, "cloudflared")
	os.WriteFile(bin, []byte("#!/bin/sh\necho 'https://dash.cloudflare.com/argotunnel?aud=&callback=x'\nmkdir -p \"$HOME/.cloudflared\"\ncp "+certFile+" \"$HOME/.cloudflared/cert.pem\"\n"), 0o755)

	s, _ := newTestServer(t)
	s.CFLogin = &cloudflare.Login{Bin: bin, API: api.URL, Timeout: 20 * time.Second}
	h := s.Handler()
	c := login(t, h, "admin", "correct horse battery")

	if rec, _ := c.do("POST", "/api/tunnel/cloudflare/create", map[string]any{"hostname": "sipdeck.example.com"}); rec.Code != 409 {
		t.Fatalf("create before sign-in: %d", rec.Code)
	}
	rec, out := c.do("POST", "/api/tunnel/cloudflare/start", nil)
	if rec.Code != 200 || !strings.HasPrefix(out["url"].(string), "https://dash.cloudflare.com/argotunnel") {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	var st map[string]any
	for i := 0; i < 200; i++ {
		_, st = c.do("GET", "/api/tunnel/cloudflare", nil)
		if st["state"] != cloudflare.Waiting {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if st["state"] != cloudflare.Ready || st["domain"] != "example.com" {
		t.Fatalf("status %v", st)
	}
	if rec, _ := c.do("POST", "/api/tunnel/cloudflare/create", map[string]any{"hostname": "sipdeck.other.com"}); rec.Code != 422 {
		t.Fatalf("a name outside the domain: %d", rec.Code)
	}
	rec, out = c.do("POST", "/api/tunnel/cloudflare/create", map[string]any{"hostname": "SipDeck.example.com"})
	if rec.Code != 200 || out["signed_in"] != true || out["hostname"] != "sipdeck.example.com" || out["enabled"] != true {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), apiTok) || strings.Contains(rec.Body.String(), runTok) {
		t.Fatal("a secret came back from the API")
	}
	var saved store.Tunnel
	s.Store.Read(func(x *store.State) { saved = *x.Tunnel })
	if saved.Token != runTok || saved.Cloudflare == nil || saved.Cloudflare.TunnelID != tunID || saved.Cloudflare.APIToken != apiTok {
		t.Fatalf("saved %+v", saved)
	}
	if _, st = c.do("GET", "/api/tunnel/cloudflare", nil); st["state"] != cloudflare.Idle {
		t.Fatalf("the sign-in should be finished with: %v", st)
	}

	rec, out = c.do("POST", "/api/tunnel/cloudflare/disconnect", nil)
	if rec.Code != 200 || out["note"] != "" {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body)
	}
	s.Store.Read(func(x *store.State) { saved = *x.Tunnel })
	if saved.Enabled || saved.Token != "" || saved.Cloudflare != nil {
		t.Fatalf("after disconnect %+v", saved)
	}
	mu.Lock()
	joined := strings.Join(calls, "\n")
	mu.Unlock()
	for _, want := range []string{"DELETE /zones/" + zone + "/dns_records/rec1", "DELETE /accounts/" + acct + "/cfd_tunnel/" + tunID} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in\n%s", want, joined)
		}
	}
}
