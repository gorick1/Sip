package web

import (
	"context"
	"errors"
	"net"
	"time"
)

// publicDNS answers the way the rest of the internet sees a name. Many homes
// answer names of their own domain with an address inside the house, which
// says nothing about whether the tunnel works.
var publicDNS = []string{"1.1.1.1:53", "8.8.8.8:53"}

// lookupPublic finds a name's address through servers. Only when none of
// them can be reached does it ask this computer's own DNS.
func lookupPublic(ctx context.Context, host string, servers []string) ([]net.IP, error) {
	for _, server := range servers {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			d := net.Dialer{Timeout: 2 * time.Second}
			return d.DialContext(ctx, network, server)
		}}
		one, cancel := context.WithTimeout(ctx, 2*time.Second)
		ips, err := r.LookupIP(one, "ip4", host+".")
		cancel()
		if err == nil {
			return ips, nil
		}
		var dns *net.DNSError
		if errors.As(err, &dns) && dns.IsNotFound {
			return nil, err // a real answer: the internet doesn't know it
		}
	}
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// dialPublic connects to addr at the address the internet knows.
func dialPublic(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	if net.ParseIP(host) != nil {
		return d.DialContext(ctx, network, addr)
	}
	ips, err := lookupPublic(ctx, host, publicDNS)
	if err != nil {
		return nil, err
	}
	err = errors.New("no address")
	for _, ip := range ips {
		var c net.Conn
		if c, err = d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
			return c, nil
		}
	}
	return nil, err
}
