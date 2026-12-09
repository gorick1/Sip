package tlsca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newMgr(t *testing.T, dir string, names *[]string, addrs *[]netip.Addr, now *time.Time) *Manager {
	return &Manager{Dir: dir,
		Names: func() []string { return *names },
		Addrs: func() []netip.Addr { return *addrs },
		Now:   func() time.Time { return *now }}
}

func verify(t *testing.T, m *Manager, host string) error {
	t.Helper()
	pool := x509.NewCertPool()
	ca, _ := x509.ParseCertificate(m.CADER())
	pool.AddCert(ca)
	c, err := m.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	_, err = leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: host, CurrentTime: leaf.NotBefore.Add(2 * time.Hour)})
	return err
}

func TestIssueVerifyAndConstraints(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	names := []string{"pbx.home.example", "192.168.1.10", "Bad Name!", "*.wild.lan"}
	addrs := []netip.Addr{netip.MustParseAddr("192.168.1.10"), netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("fd00::5")}
	m := newMgr(t, dir, &names, &addrs, &now)
	if err := m.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"192.168.1.10", "127.0.0.1", "localhost", "pbx.home.example", "fd00::5"} {
		if err := verify(t, m, h); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
	in := m.Info()
	if strings.Contains(strings.Join(in.Addresses, ","), "8.8.8.8") {
		t.Error("public address in the certificate")
	}
	for _, n := range in.Names {
		if strings.ContainsAny(n, " !*") {
			t.Errorf("bad name %q in certificate", n)
		}
	}
	if !strings.HasPrefix(in.CAName, "SipDeck local CA") || len(in.CAFingerprint) != 95 || in.CertExpires.Sub(in.CertIssued) > 398*24*time.Hour {
		t.Errorf("info %+v", in)
	}
	for f, mode := range map[string]os.FileMode{"ca-key.pem": 0o600, "key.pem": 0o600, "ca.pem": 0o644, "cert.pem": 0o644} {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v", f, fi, err)
		}
	}

	// A certificate for a real website signed with this CA's key is refused
	// by the CA's name constraints.
	ca, _ := x509.ParseCertificate(m.CADER())
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for _, evil := range []*x509.Certificate{
		{SerialNumber: serial(), Subject: pkix.Name{CommonName: "bank.com"}, DNSNames: []string{"bank.com"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}},
		{SerialNumber: serial(), Subject: pkix.Name{CommonName: "x"}, IPAddresses: []net.IP{net.ParseIP("8.8.8.8")}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}},
	} {
		der, err := x509.CreateCertificate(rand.Reader, evil, ca, &k.PublicKey, m.caK)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := x509.ParseCertificate(der)
		pool := x509.NewCertPool()
		pool.AddCert(ca)
		host := "bank.com"
		if len(evil.IPAddresses) > 0 {
			host = "8.8.8.8"
		}
		if _, err := c.Verify(x509.VerifyOptions{Roots: pool, DNSName: host}); err == nil {
			t.Errorf("CA could vouch for %s", host)
		}
	}
}

func TestRenewalAndNameChangesAndReload(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	names := []string{}
	addrs := []netip.Addr{netip.MustParseAddr("192.168.1.10")}
	m := newMgr(t, dir, &names, &addrs, &now)
	if err := m.Ensure(); err != nil {
		t.Fatal(err)
	}
	first := m.Info()
	// Same names, not due: nothing changes, even after a restart.
	m2 := newMgr(t, dir, &names, &addrs, &now)
	if err := m2.Ensure(); err != nil {
		t.Fatal(err)
	}
	if m2.Info().CertIssued != first.CertIssued || m2.Info().CAFingerprint != first.CAFingerprint {
		t.Fatal("restart re-issued the certificate or the CA")
	}
	// DHCP gave a new address: re-issued for it, same CA.
	addrs = []netip.Addr{netip.MustParseAddr("192.168.1.77")}
	if err := m2.Refresh(false); err != nil {
		t.Fatal(err)
	}
	if err := verify(t, m2, "192.168.1.77"); err != nil {
		t.Fatal(err)
	}
	if m2.Info().CAFingerprint != first.CAFingerprint {
		t.Fatal("CA changed")
	}
	// Close to expiry: renewed.
	issued := m2.Info().CertIssued
	now = now.Add(380 * 24 * time.Hour)
	if err := m2.Refresh(false); err != nil {
		t.Fatal(err)
	}
	if !m2.Info().CertIssued.After(issued) {
		t.Fatal("not renewed near expiry")
	}
}

func TestOldSelfSignedCertReplaced(t *testing.T) {
	dir := t.TempDir()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "old"}, NotBefore: time.Now(), NotAfter: time.Now().Add(800 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	kb, _ := x509.MarshalECPrivateKey(k)
	os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
	now := time.Now()
	names := []string{}
	addrs := []netip.Addr{netip.MustParseAddr("10.0.0.2")}
	m := newMgr(t, dir, &names, &addrs, &now)
	if err := m.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := verify(t, m, "10.0.0.2"); err != nil {
		t.Fatal(err)
	}
	c, _ := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	leaf, _ := x509.ParseCertificate(c.Certificate[0])
	if leaf.IsCA || leaf.Subject.CommonName == "old" {
		t.Fatal("old certificate kept")
	}
}

func TestDamagedCAKeptAside(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ca.pem"), []byte("garbage"), 0o644)
	os.WriteFile(filepath.Join(dir, "ca-key.pem"), []byte("garbage"), 0o600)
	now := time.Now()
	names := []string{}
	addrs := []netip.Addr{}
	if err := newMgr(t, dir, &names, &addrs, &now).Ensure(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ca.pem.bad")); err != nil {
		t.Fatal("damaged CA not kept aside")
	}
}

func TestMobileConfig(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	names := []string{}
	addrs := []netip.Addr{}
	m := newMgr(t, dir, &names, &addrs, &now)
	m.Ensure()
	der := m.CADER()
	p := string(MobileConfig(der, "SipDeck <local> & CA"))
	if !strings.Contains(p, "com.apple.security.root") || !strings.Contains(p, "SipDeck &lt;local&gt; &amp; CA") {
		t.Fatal(p)
	}
	i := strings.Index(p, "<data>") + 6
	j := strings.Index(p, "</data>")
	got, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(p[i:j]), ""))
	if err != nil || string(got) != string(der) {
		t.Fatal("profile doesn't carry the CA")
	}
	if strings.Count(p, "<key>PayloadUUID</key>") != 2 || strings.Contains(p, "app.sipdeck.ca.:") {
		t.Fatal("identifiers")
	}
}

// A restored backup brings back another box's CA: Ensure picks it up and
// serves a certificate that chains to it.
func TestRestoreReloadsCA(t *testing.T) {
	now := time.Now()
	names := []string{"pbx.lan"}
	addrs := []netip.Addr{netip.MustParseAddr("192.168.1.10")}
	a, b := t.TempDir(), t.TempDir()
	ma, mb := newMgr(t, a, &names, &addrs, &now), newMgr(t, b, &names, &addrs, &now)
	if err := ma.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := mb.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"ca.pem", "ca-key.pem", "cert.pem", "key.pem"} {
		data, _ := os.ReadFile(filepath.Join(b, f))
		os.WriteFile(filepath.Join(a, f), data, 0o600)
	}
	if err := ma.Ensure(); err != nil {
		t.Fatal(err)
	}
	if string(ma.CADER()) != string(mb.CADER()) {
		t.Fatal("restored CA not loaded")
	}
	if err := verify(t, ma, "pbx.lan"); err != nil {
		t.Fatal("served certificate doesn't chain to the restored CA:", err)
	}
}
