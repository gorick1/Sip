package discovery

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

// fakePhone answers SIP on a loopback address after ignoring its first `drop`
// packets, and returns its port.
func fakePhone(t *testing.T, ip string, drop int) int {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(ip)})
	if err != nil {
		t.Skipf("can't listen on %s: %v", ip, err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 4096)
		for n := 0; ; n++ {
			_, from, err := c.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n >= drop {
				c.WriteToUDP([]byte("SIP/2.0 200 OK\r\nUser-Agent: Yealink SIP-T48S 66.86.0.15\r\n\r\n"), from)
			}
		}
	}()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func probeLoopback(t *testing.T, cidr string, ports []int, wait time.Duration) map[string]Result {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	return probe(context.Background(), conn, netip.MustParsePrefix(cidr), ports, wait)
}

// Some phones take calls on 5062 rather than 5060.
func TestProbeFindsPhoneOnItsOtherPort(t *testing.T) {
	quiet, port := fakePhone(t, "127.0.0.1", 1000), fakePhone(t, "127.0.0.1", 0)
	got := probeLoopback(t, "127.0.0.1/32", []int{quiet, port}, 300*time.Millisecond)
	if got["127.0.0.1"].UserAgent != "Yealink SIP-T48S 66.86.0.15" {
		t.Fatalf("got %+v", got)
	}
}

// One lost packet must not hide a phone.
func TestProbeAsksAgain(t *testing.T) {
	port := fakePhone(t, "127.0.0.1", 1)
	if got := probeLoopback(t, "127.0.0.1/32", []int{port}, 300*time.Millisecond); len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
}

// The last address still counts when sending takes longer than the wait.
func TestProbeListensUntilEveryoneWasAsked(t *testing.T) {
	port := fakePhone(t, "127.0.0.63", 0)
	if got := probeLoopback(t, "127.0.0.0/26", []int{port}, 100*time.Millisecond); got["127.0.0.63"].UserAgent == "" {
		t.Fatalf("got %+v", got)
	}
}

func TestSIPPortsCoverPhoneDefaults(t *testing.T) {
	want := map[int]bool{5060: true, 5062: true}
	for _, p := range sipPorts {
		delete(want, p)
	}
	if len(want) != 0 {
		t.Fatalf("not searched: %v", want)
	}
}
