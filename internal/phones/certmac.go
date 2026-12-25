package phones

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var reCertMAC = regexp.MustCompile(`^[0-9a-f]{12}$`)

// CertMAC returns the MAC address (12 lowercase hex digits) a phone's web page
// certificate is issued to, or "". Yealink and Grandstream phones ship with
// one. It works across networks, where ARP can't see the phone, and names the
// phone itself where ARP would show a USB Wi-Fi adapter. Like anything a phone
// says about itself it is a claim, not proof: never a reason to send it a
// password.
func CertMAC(ctx context.Context, ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !addrAllowed(a) {
		return ""
	}
	port := HTTPSPort
	if port == 0 {
		port = 443
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // phones use their makers' own certificates
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(a.String(), strconv.Itoa(port)))
	if err != nil {
		return ""
	}
	defer c.Close()
	certs := c.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return ""
	}
	cn := strings.ToLower(strings.NewReplacer(":", "", "-", "").Replace(strings.TrimSpace(certs[0].Subject.CommonName)))
	if !reCertMAC.MatchString(cn) {
		return ""
	}
	return cn
}

// PhoneMAC is the MAC to know a phone by: the one ARP shows if it belongs to a
// phone maker, else the one in the phone's certificate, else whatever ARP shows.
func PhoneMAC(ctx context.Context, ip, arp string) string {
	if len(arp) == 12 && vendorOUI[arp[:6]] != "" {
		return arp
	}
	if m := CertMAC(ctx, ip); m != "" {
		return m
	}
	return arp
}
