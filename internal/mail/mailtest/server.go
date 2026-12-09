// Package mailtest is a small SMTP server for tests. It accepts STARTTLS
// (or implicit TLS), AUTH PLAIN, and keeps every message it receives.
package mailtest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"
)

type Received struct {
	From    string
	To      []string
	Data    string
	TLS     bool
	User    string
	Arrived time.Time
}

type Server struct {
	Addr     string
	Mode     string // starttls (default) | tls | none (no STARTTLS offered)
	User     string // if set, AUTH is required with User/Pass
	Pass     string
	RejectTo string // RCPT for this address is refused (550)
	CertPool *x509.CertPool
	OnMail   func(Received)

	ln   net.Listener
	tlsc *tls.Config
	mu   sync.Mutex
	got  []Received
}

// Start listens on addr ("127.0.0.1:0" for any port).
func (s *Server) Start(addr string) error {
	cert, pool, err := selfSigned()
	if err != nil {
		return err
	}
	s.CertPool = pool
	s.tlsc = &tls.Config{Certificates: []tls.Certificate{cert}}
	if s.Mode == "tls" {
		s.ln, err = tls.Listen("tcp", addr, s.tlsc)
	} else {
		s.ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		return err
	}
	s.Addr = s.ln.Addr().String()
	go func() {
		for {
			c, err := s.ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return nil
}

func (s *Server) Close() { s.ln.Close() }

func (s *Server) Messages() []Received {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Received(nil), s.got...)
}

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Minute))
	_, isTLS := c.(*tls.Conn)
	r := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	say := func(l string) { w.WriteString(l + "\r\n"); w.Flush() }
	say("220 mailtest ready")
	var cur Received
	authed := false
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			w.WriteString("250-mailtest\r\n")
			if !isTLS && s.Mode != "none" {
				w.WriteString("250-STARTTLS\r\n")
			}
			if s.User != "" {
				w.WriteString("250-AUTH PLAIN\r\n")
			}
			say("250 8BITMIME")
		case cmd == "STARTTLS":
			say("220 go ahead")
			tc := tls.Server(c, s.tlsc)
			if tc.Handshake() != nil {
				return
			}
			c, isTLS = tc, true
			r, w = bufio.NewReader(tc), bufio.NewWriter(tc)
			say = func(l string) { w.WriteString(l + "\r\n"); w.Flush() }
		case strings.HasPrefix(cmd, "AUTH PLAIN"):
			arg := strings.TrimSpace(line[len("AUTH PLAIN"):])
			if arg == "" {
				say("334 ")
				arg, _ = r.ReadString('\n')
				arg = strings.TrimSpace(arg)
			}
			b, _ := base64.StdEncoding.DecodeString(arg)
			parts := strings.Split(string(b), "\x00")
			if len(parts) == 3 && parts[1] == s.User && parts[2] == s.Pass {
				authed = true
				cur.User = parts[1]
				say("235 ok")
			} else {
				say("535 bad credentials")
			}
		case strings.HasPrefix(cmd, "MAIL FROM:"):
			if s.User != "" && !authed {
				say("530 authentication required")
				continue
			}
			cur.From = addrOf(line[len("MAIL FROM:"):])
			say("250 ok")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			to := addrOf(line[len("RCPT TO:"):])
			if s.RejectTo != "" && to == s.RejectTo {
				say("550 no such user")
				continue
			}
			cur.To = append(cur.To, to)
			say("250 ok")
		case cmd == "DATA":
			say("354 send it")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(l, "."))
			}
			cur.Data, cur.TLS, cur.Arrived = b.String(), isTLS, time.Now()
			s.mu.Lock()
			s.got = append(s.got, cur)
			s.mu.Unlock()
			if s.OnMail != nil {
				s.OnMail(cur)
			}
			cur = Received{User: cur.User}
			say("250 queued")
		case cmd == "RSET", cmd == "NOOP":
			say("250 ok")
		case cmd == "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}

// addrOf returns the address in "<a@b> PARAM=x".
func addrOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '>'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimPrefix(s, "<")
}

func selfSigned() (tls.Certificate, *x509.CertPool, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool, nil
}
