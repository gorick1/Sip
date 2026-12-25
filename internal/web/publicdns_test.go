package web

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// dnsServer answers every A question with ip, or "no such name" when ip is nil.
func dnsServer(t *testing.T, ip net.IP) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			end := 12
			for end < n && b[end] != 0 {
				end += int(b[end]) + 1
			}
			end += 5 // the root label, type and class
			if end > n {
				continue
			}
			out := append([]byte{b[0], b[1], 0x81, 0x80, 0, 1, 0, 0, 0, 0, 0, 0}, b[12:end]...)
			if ip == nil {
				out[3] = 0x83
			} else {
				out[7] = 1
				out = append(out, 0xC0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4)
				out = append(out, ip.To4()...)
			}
			pc.WriteTo(out, from)
		}
	}()
	return pc.LocalAddr().String()
}

func TestLookupPublic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	good := dnsServer(t, net.IPv4(203, 0, 113, 7))
	ips, err := lookupPublic(ctx, "sipdeck.example.com", []string{"127.0.0.1:1", good})
	if err != nil || len(ips) != 1 || ips[0].String() != "203.0.113.7" {
		t.Fatalf("got %v, %v; want the second server's answer", ips, err)
	}
	var dns *net.DNSError
	if _, err := lookupPublic(ctx, "sipdeck.example.com", []string{dnsServer(t, nil), good}); !errors.As(err, &dns) || !dns.IsNotFound {
		t.Fatalf("a name the internet doesn't know: got %v", err)
	}
	if ips, err := lookupPublic(ctx, "localhost", []string{"127.0.0.1:1"}); err != nil || !ips[0].IsLoopback() {
		t.Fatalf("no public DNS: got %v, %v; want this computer's own answer", ips, err)
	}
}
