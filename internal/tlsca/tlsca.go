// Package tlsca gives SipDeck a trusted HTTPS certificate on the LAN with no
// public domain: SipDeck makes its own certificate authority, which you
// trust once on each device, and issues itself short-lived server
// certificates for every name and address it's reached by. Certificates are
// renewed automatically, and re-issued when the box's addresses change.
//
// The CA is name-constrained to private addresses and local names, so even
// if its key were stolen it couldn't be used to impersonate a real website.
package tlsca

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	caYears   = 10
	leafDays  = 397 // under Apple's 398-day limit
	renewDays = 30
)

// Private ranges the CA may sign for.
var permittedNets = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "127.0.0.0/8",
	"169.254.0.0/16", "fc00::/7", "fe80::/10", "::1/128"}

// Local DNS suffixes the CA may sign for (plus the box's own names).
var permittedDomains = []string{"localhost", "local", "lan", "home", "home.arpa", "internal", "localdomain"}

// Manager owns the CA and the current server certificate.
type Manager struct {
	Dir string
	// Names returns the names and addresses SipDeck should answer to
	// (host name, PBX address...). Interface addresses are added
	// automatically.
	Names func() []string
	Log   *slog.Logger
	Now   func() time.Time
	// Addrs overrides interface discovery (tests).
	Addrs func() []netip.Addr

	mu   sync.Mutex
	ca   *x509.Certificate
	caK  *ecdsa.PrivateKey
	leaf *tls.Certificate
	crt  *x509.Certificate
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) path(n string) string { return filepath.Join(m.Dir, n) }

// CertFile is the current server certificate (for health checks).
func (m *Manager) CertFile() string { return m.path("cert.pem") }

// Ensure loads or creates the CA and a current server certificate. It
// re-reads the files, so call it again after a backup is restored.
func (m *Manager) Ensure() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.crt = nil
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	if err := m.loadCA(); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			// A damaged CA: keep it aside rather than silently losing trust.
			m.logf("CA unreadable; making a new one (devices must trust it again)", "err", err)
			os.Rename(m.path("ca.pem"), m.path("ca.pem.bad"))
			os.Rename(m.path("ca-key.pem"), m.path("ca-key.pem.bad"))
		}
		if err := m.newCA(); err != nil {
			return err
		}
	}
	return m.refreshLocked(false)
}

// Refresh re-issues the server certificate if it's due for renewal, its
// names changed, or force is set.
func (m *Manager) Refresh(force bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ca == nil {
		return errors.New("no CA")
	}
	return m.refreshLocked(force)
}

// Run re-checks every hour (addresses can change with DHCP).
func (m *Manager) Run(done <-chan struct{}) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			if err := m.Refresh(false); err != nil {
				m.logf("certificate renewal failed", "err", err)
			}
		}
	}
}

// GetCertificate is for tls.Config: renewals take effect without a restart.
func (m *Manager) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.leaf == nil {
		return nil, errors.New("no certificate")
	}
	return m.leaf, nil
}

// Info describes the CA and the server certificate for the UI.
type Info struct {
	CAName        string    `json:"ca_name"`
	CAFingerprint string    `json:"ca_fingerprint"` // SHA-256, colon-separated
	CAExpires     time.Time `json:"ca_expires"`
	CertExpires   time.Time `json:"cert_expires"`
	CertIssued    time.Time `json:"cert_issued"`
	Names         []string  `json:"names"`
	Addresses     []string  `json:"addresses"`
}

func (m *Manager) Info() Info {
	m.mu.Lock()
	defer m.mu.Unlock()
	var in Info
	if m.ca != nil {
		in.CAName = m.ca.Subject.CommonName
		in.CAFingerprint = Fingerprint(m.ca.Raw)
		in.CAExpires = m.ca.NotAfter
	}
	if m.crt != nil {
		in.CertExpires, in.CertIssued = m.crt.NotAfter, m.crt.NotBefore
		in.Names = append([]string{}, m.crt.DNSNames...)
		for _, ip := range m.crt.IPAddresses {
			in.Addresses = append(in.Addresses, ip.String())
		}
	}
	return in
}

// CADER is the CA certificate (DER), for downloads.
func (m *Manager) CADER() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ca == nil {
		return nil
	}
	return append([]byte(nil), m.ca.Raw...)
}

// Fingerprint formats a certificate's SHA-256 the way devices show it.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

func (m *Manager) logf(msg string, args ...any) {
	if m.Log != nil {
		m.Log.Warn(msg, args...)
	}
}

func (m *Manager) loadCA() error {
	cb, err := os.ReadFile(m.path("ca.pem"))
	if err != nil {
		return err
	}
	kb, err := os.ReadFile(m.path("ca-key.pem"))
	if err != nil {
		return err
	}
	cblk, _ := pem.Decode(cb)
	kblk, _ := pem.Decode(kb)
	if cblk == nil || kblk == nil {
		return errors.New("bad PEM")
	}
	crt, err := x509.ParseCertificate(cblk.Bytes)
	if err != nil {
		return err
	}
	key, err := x509.ParseECPrivateKey(kblk.Bytes)
	if err != nil {
		return err
	}
	if !crt.IsCA || !key.PublicKey.Equal(crt.PublicKey) {
		return errors.New("CA certificate and key don't match")
	}
	if m.now().After(crt.NotAfter.Add(-2 * leafDays * 24 * time.Hour)) {
		return errors.New("CA expiring")
	}
	m.ca, m.caK = crt, key
	return nil
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	return n
}

func (m *Manager) newCA() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	domains := append([]string{}, permittedDomains...)
	for _, n := range m.wantNames() {
		if !isIP(n) && !permitted(n, domains) {
			domains = append(domains, n)
		}
	}
	var nets []*net.IPNet
	for _, c := range permittedNets {
		_, n, _ := net.ParseCIDR(c)
		nets = append(nets, n)
	}
	now := m.now()
	tmpl := &x509.Certificate{
		SerialNumber:                serial(),
		Subject:                     pkix.Name{CommonName: "SipDeck local CA (" + safeName(host) + ")", Organization: []string{"SipDeck"}},
		NotBefore:                   now.Add(-time.Hour),
		NotAfter:                    now.AddDate(caYears, 0, 0),
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         domains,
		PermittedIPRanges:           nets,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	if err := writeAtomic(m.path("ca-key.pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return err
	}
	if err := writeAtomic(m.path("ca.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	m.ca, _ = x509.ParseCertificate(der)
	m.caK = key
	m.leaf, m.crt = nil, nil
	os.Remove(m.path("cert.pem")) // issued by an older CA (or self-signed)
	if m.Log != nil {
		m.Log.Info("made a new local certificate authority", "fingerprint", Fingerprint(der))
	}
	return nil
}

// wantNames is every name and address the server certificate should cover,
// limited to what the CA may sign.
func (m *Manager) wantNames() []string {
	host, _ := os.Hostname()
	set := map[string]bool{"localhost": true}
	if host != "" {
		set[strings.ToLower(host)] = true
		if !strings.Contains(host, ".") {
			set[strings.ToLower(host)+".local"] = true
		}
	}
	if m.Names != nil {
		for _, n := range m.Names() {
			n = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(n), "."))
			if n != "" && validName(n) {
				set[n] = true
			}
		}
	}
	addrs := m.Addrs
	if addrs == nil {
		addrs = interfaceAddrs
	}
	for _, a := range addrs() {
		set[a.String()] = true
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func (m *Manager) refreshLocked(force bool) error {
	want := m.wantNames()
	var dns []string
	var ips []net.IP
	for _, n := range want {
		if a, err := netip.ParseAddr(n); err == nil {
			if m.ipAllowed(a) {
				ips = append(ips, net.IP(a.AsSlice()))
			}
		} else if permitted(n, m.ca.PermittedDNSDomains) {
			dns = append(dns, n)
		}
	}
	if !force && m.crt == nil {
		m.loadLeaf()
	}
	if !force && m.crt != nil && m.crt.CheckSignatureFrom(m.ca) == nil &&
		m.now().Before(m.crt.NotAfter.Add(-renewDays*24*time.Hour)) && sameNames(m.crt, dns, ips) {
		return nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	cn := "localhost"
	if len(dns) > 0 {
		cn = dns[0]
	}
	now := m.now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"SipDeck"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(leafDays * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dns,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, m.ca, &key.PublicKey, m.caK)
	if err != nil {
		return err
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := writeAtomic(m.path("key.pem"), keyPEM, 0o600); err != nil {
		return err
	}
	if err := writeAtomic(m.path("cert.pem"), certPEM, 0o644); err != nil {
		return err
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return err
	}
	m.leaf = &pair
	m.crt, _ = x509.ParseCertificate(der)
	if m.Log != nil {
		m.Log.Info("issued a new HTTPS certificate", "names", dns, "addresses", len(ips), "expires", m.crt.NotAfter.Format("2006-01-02"))
	}
	return nil
}

func (m *Manager) loadLeaf() {
	cb, err1 := os.ReadFile(m.path("cert.pem"))
	kb, err2 := os.ReadFile(m.path("key.pem"))
	if err1 != nil || err2 != nil {
		return
	}
	pair, err := tls.X509KeyPair(cb, kb)
	if err != nil {
		return
	}
	crt, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || crt.IsCA {
		return // the old self-signed certificate: replace it
	}
	m.leaf, m.crt = &pair, crt
}

func (m *Manager) ipAllowed(a netip.Addr) bool {
	for _, n := range m.ca.PermittedIPRanges {
		if n.Contains(net.IP(a.AsSlice())) {
			return true
		}
	}
	return false
}

func sameNames(c *x509.Certificate, dns []string, ips []net.IP) bool {
	a := slices.Clone(c.DNSNames)
	b := slices.Clone(dns)
	slices.Sort(a)
	slices.Sort(b)
	if !slices.Equal(a, b) || len(c.IPAddresses) != len(ips) {
		return false
	}
	for _, ip := range ips {
		if !slices.ContainsFunc(c.IPAddresses, func(x net.IP) bool { return x.Equal(ip) }) {
			return false
		}
	}
	return true
}

func permitted(name string, domains []string) bool {
	for _, d := range domains {
		if name == d || strings.HasSuffix(name, "."+d) {
			return true
		}
	}
	return false
}

func isIP(s string) bool { _, err := netip.ParseAddr(s); return err == nil }

func validName(n string) bool {
	if isIP(n) {
		return true
	}
	if len(n) > 253 || strings.HasPrefix(n, "*") {
		return false
	}
	for _, l := range strings.Split(n, ".") {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func safeName(s string) string {
	var b bytes.Buffer
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "sipdeck"
	}
	return b.String()
}

func interfaceAddrs() []netip.Addr {
	var out []netip.Addr
	ifs, _ := net.InterfaceAddrs()
	for _, a := range ifs {
		if ipn, ok := a.(*net.IPNet); ok {
			if ad, ok := netip.AddrFromSlice(ipn.IP); ok {
				ad = ad.Unmap()
				if ad.IsLinkLocalUnicast() {
					continue // fe80:: needs a zone; never useful in a URL
				}
				out = append(out, ad)
			}
		}
	}
	return out
}

func writeAtomic(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// MobileConfig is an iOS/macOS configuration profile that installs the CA.
// (On iPhone, full trust must then be turned on in Settings → General →
// About → Certificate Trust Settings.)
func MobileConfig(der []byte, name string) []byte {
	uuid := func(seed string) string {
		s := sha256.Sum256([]byte(seed))
		h := hex.EncodeToString(s[:16])
		return strings.ToUpper(h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32])
	}
	fp := Fingerprint(der)
	id := strings.ToLower(strings.ReplaceAll(fp, ":", "")[:16])
	b64 := pemBody(der)
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadCertificateFileName</key>
			<string>sipdeck-ca.cer</string>
			<key>PayloadContent</key>
			<data>
%s
			</data>
			<key>PayloadDescription</key>
			<string>Lets this device open SipDeck securely on your home network.</string>
			<key>PayloadDisplayName</key>
			<string>%s</string>
			<key>PayloadIdentifier</key>
			<string>app.sipdeck.ca.%s</string>
			<key>PayloadType</key>
			<string>com.apple.security.root</string>
			<key>PayloadUUID</key>
			<string>%s</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
		</dict>
	</array>
	<key>PayloadDescription</key>
	<string>Trust SipDeck on your home network. It can only vouch for local addresses and names, not for websites.</string>
	<key>PayloadDisplayName</key>
	<string>SipDeck (trust this box)</string>
	<key>PayloadIdentifier</key>
	<string>app.sipdeck.profile.%s</string>
	<key>PayloadRemovalDisallowed</key>
	<false/>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>%s</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`, b64, xmlEscape(name), id, uuid("ca"+fp), id, uuid("profile"+fp)))
}

func pemBody(der []byte) string {
	p := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	lines := strings.Split(strings.TrimSpace(p), "\n")
	return strings.Join(lines[1:len(lines)-1], "\n")
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	for _, r := range s {
		switch r {
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '&':
			b.WriteString("&amp;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
