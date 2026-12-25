package phones

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"
)

func serveCert(t *testing.T, cn string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	old := HTTPSPort
	HTTPSPort = l.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { HTTPSPort = old; l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { c.(*tls.Conn).Handshake(); c.Close() }()
		}
	}()
}

func TestCertMAC(t *testing.T) {
	for cn, want := range map[string]string{
		"805ec0112233": "805ec0112233", "C074AD112233": "c074ad112233", "80:5E:C0:11:22:33": "805ec0112233",
		"router.example": "", "": "", "805ec01122334": "", "805ec011223g": "",
	} {
		t.Run(cn, func(t *testing.T) {
			serveCert(t, cn)
			if got := CertMAC(context.Background(), "127.0.0.1"); got != want {
				t.Fatalf("got %q want %q", got, want)
			}
		})
	}
	if got := CertMAC(context.Background(), "8.8.8.8"); got != "" {
		t.Fatalf("asked an outside address: %q", got)
	}
}

func TestPhoneMACPrefersThePhoneOverItsWiFiAdapter(t *testing.T) {
	serveCert(t, "805ec0112233")
	for arp, want := range map[string]string{"": "805ec0112233", "0c8c24aabbcc": "805ec0112233", "805ec0aabbcc": "805ec0aabbcc"} {
		if got := PhoneMAC(context.Background(), "127.0.0.1", arp); got != want {
			t.Errorf("arp %q: got %q want %q", arp, got, want)
		}
	}
	HTTPSPort = 1 // nothing there: keep what ARP says
	if got := PhoneMAC(context.Background(), "127.0.0.1", "0c8c24aabbcc"); got != "0c8c24aabbcc" {
		t.Errorf("got %q", got)
	}
}
