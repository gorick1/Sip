package web

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAdminRefusesTunnelTraffic(t *testing.T) {
	_, h := newTestServer(t)
	for _, hdr := range [][2]string{{"Cf-Connecting-Ip", "203.0.113.9"}, {"Cf-Ray", "abc"}, {"Cdn-Loop", "cloudflare"}, {"Cf-Warp-Tag-Id", "x"}, {"Cf-Visitor", `{"scheme":"https"}`}} {
		for _, path := range []string{"/", "/login", "/api/state", "/app.js"} {
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set(hdr[0], hdr[1])
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 403 {
				t.Errorf("%s %s: got %d, want 403", hdr[0], path, rec.Code)
			}
			if strings.Contains(rec.Body.String(), "<html") {
				t.Errorf("%s %s: body has admin content", hdr[0], path)
			}
		}
	}
	// A client-sent first Cdn-Loop line doesn't hide Cloudflare's own.
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Add("Cdn-Loop", "x")
	req.Header.Add("Cdn-Loop", "cloudflare; loops=1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("second Cdn-Loop line: got %d", rec.Code)
	}
	// Without the headers the login page still works.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/session", nil))
	if rec.Code == 403 {
		t.Fatalf("normal request refused")
	}
}

func TestPublicDoorOnlyServesRegistered(t *testing.T) {
	d := NewPublicDoor(func() string { return "check-value-123" })
	get := func(method, target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		d.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
		return rec
	}
	rec := get("GET", "/.well-known/sipdeck-check")
	if rec.Code != 200 || rec.Body.String() != "check-value-123" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("check: %d %q %q", rec.Code, rec.Body, rec.Header().Get("Content-Type"))
	}
	for _, p := range []string{"/", "/api/state", "/index.html", "/hooks/../api/state", "//api/state",
		"/hooks%2F..%2Fapi/state", "/.well-known/sipdeck-check/extra", "/.well-known/sipdeck-check/"} {
		rec := get("GET", p)
		if rec.Code != 404 {
			t.Errorf("%s: got %d, want 404", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<html") {
			t.Errorf("%s: body has page content", p)
		}
	}
	if rec := get("POST", "/.well-known/sipdeck-check"); rec.Code != 405 {
		t.Errorf("POST to a GET-only path: got %d, want 405", rec.Code)
	}
}

func TestPublicDoorLimitsBody(t *testing.T) {
	d := NewPublicDoor(func() string { return "x" })
	var readErr error
	var got int
	d.Handle("/test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		got, readErr = len(b), err
	}))
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, httptest.NewRequest("POST", "/test", strings.NewReader(strings.Repeat("a", 70<<10))))
	if readErr == nil {
		t.Fatalf("read %d bytes without an error", got)
	}
	readErr = nil
	rec = httptest.NewRecorder()
	d.ServeHTTP(rec, httptest.NewRequest("POST", "/test", strings.NewReader(strings.Repeat("a", 1000))))
	if readErr != nil {
		t.Fatalf("small body failed: %v", readErr)
	}
}

func TestPublicDoorRateLimit(t *testing.T) {
	d := NewPublicDoor(func() string { return "x" })
	var last int
	for i := 0; i < publicRatePerMin+1; i++ {
		req := httptest.NewRequest("GET", "/.well-known/sipdeck-check", nil)
		req.Header.Set("Cf-Connecting-Ip", "203.0.113.9")
		rec := httptest.NewRecorder()
		d.ServeHTTP(rec, req)
		last = rec.Code
	}
	if last != 429 {
		t.Fatalf("got %d after %d requests, want 429", last, publicRatePerMin+1)
	}
	req := httptest.NewRequest("GET", "/.well-known/sipdeck-check", nil)
	req.Header.Set("Cf-Connecting-Ip", "203.0.113.10")
	rec := httptest.NewRecorder()
	d.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("another client limited: %d", rec.Code)
	}
}

func TestPublicDoorRateKeys(t *testing.T) {
	d := NewPublicDoor(func() string { return "x" })
	do := func(ip string) int {
		req := httptest.NewRequest("GET", "/.well-known/sipdeck-check", nil)
		req.Header.Set("Cf-Connecting-Ip", ip)
		rec := httptest.NewRecorder()
		d.ServeHTTP(rec, req)
		return rec.Code
	}
	// Addresses in one IPv6 /64 share a limit.
	var last int
	for i := 0; i < publicRatePerMin+1; i++ {
		last = do(fmt.Sprintf("2001:db8:1:2:%x::1", i+1))
	}
	if last != 429 {
		t.Fatalf("a /64 got %d, want 429", last)
	}
	// Past the cap, new clients are refused instead of growing the table.
	d = NewPublicDoor(func() string { return "x" })
	for i := 0; i < publicMaxClients; i++ {
		do(fmt.Sprintf("10.%d.%d.%d", i>>16, (i>>8)&255, i&255))
	}
	if c := do("203.0.113.77"); c != 429 {
		t.Fatalf("new client past the cap got %d", c)
	}
	if len(d.rate) > publicMaxClients {
		t.Fatalf("table grew to %d", len(d.rate))
	}
}
