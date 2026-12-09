// Package mail sends e-mail through an SMTP server (no local mail server).
//
// Messages are built here, not from user-supplied header text: every header
// value is either fixed, a validated address, or RFC 2047 encoded, so a caller
// ID like "x\r\nBcc: …" can't add headers.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gorick1/Sip/internal/store"
)

// Attachment is a file sent with a message.
type Attachment struct {
	Name        string // file name shown to the recipient
	ContentType string // e.g. audio/wav
	Data        []byte
}

// Message is one e-mail.
type Message struct {
	To          []string
	Subject     string
	Text        string
	Attachments []Attachment
}

// Sender sends mail with the given settings.
type Sender struct {
	Settings store.MailSettings
	Hostname string         // name given in EHLO; "sipdeck" if empty
	RootCAs  *x509.CertPool // for tests; nil uses the system roots
	Timeout  time.Duration
	Now      func() time.Time
}

var ErrNotConfigured = errors.New("e-mail isn't set up")

func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = s[:max]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// ValidAddress reports whether a is a plain address like name@example.com.
func ValidAddress(a string) bool {
	if len(a) > 254 || strings.ContainsAny(a, "\r\n<>\"(), ;:\\") {
		return false
	}
	p, err := mail.ParseAddress(a)
	return err == nil && p.Address == a && strings.Contains(a, "@")
}

// Build returns the RFC 5322 message, with CRLF line ends.
func (s *Sender) Build(m Message) ([]byte, error) {
	from := s.Settings.From
	if !ValidAddress(from) {
		return nil, fmt.Errorf("sender address %q is invalid", from)
	}
	if len(m.To) == 0 {
		return nil, errors.New("no recipient")
	}
	for _, t := range m.To {
		if !ValidAddress(t) {
			return nil, fmt.Errorf("recipient address %q is invalid", t)
		}
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	var b bytes.Buffer
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", mime.QEncoding.Encode("utf-8", "SipDeck")+" <"+from+">")
	hdr("To", strings.Join(m.To, ", "))
	hdr("Subject", mime.QEncoding.Encode("utf-8", clean(m.Subject, 200)))
	hdr("Date", now().Format(time.RFC1123Z))
	hdr("Message-ID", "<"+randHex(12)+"."+strconv.FormatInt(now().Unix(), 10)+"@"+domainOf(from)+">")
	hdr("MIME-Version", "1.0")
	hdr("Auto-Submitted", "auto-generated")
	text := strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\r", "\n")
	if len(m.Attachments) == 0 {
		hdr("Content-Type", "text/plain; charset=utf-8")
		hdr("Content-Transfer-Encoding", "base64")
		b.WriteString("\r\n")
		writeB64(&b, []byte(text))
		return b.Bytes(), nil
	}
	boundary := "sipdeck-" + randHex(16)
	hdr("Content-Type", `multipart/mixed; boundary="`+boundary+`"`)
	b.WriteString("\r\n--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n")
	writeB64(&b, []byte(text))
	for _, a := range m.Attachments {
		name := safeFileName(a.Name)
		ct := a.ContentType
		if _, _, err := mime.ParseMediaType(ct); err != nil || strings.ContainsAny(ct, "\r\n") {
			ct = "application/octet-stream"
		}
		b.WriteString("\r\n--" + boundary + "\r\n")
		b.WriteString("Content-Type: " + mime.FormatMediaType(ct, map[string]string{"name": name}) + "\r\n")
		b.WriteString("Content-Transfer-Encoding: base64\r\n")
		b.WriteString("Content-Disposition: " + mime.FormatMediaType("attachment", map[string]string{"filename": name}) + "\r\n\r\n")
		writeB64(&b, a.Data)
	}
	b.WriteString("\r\n--" + boundary + "--\r\n")
	return b.Bytes(), nil
}

func safeFileName(n string) string {
	out := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, n)
	if out == "" || len(out) > 100 {
		out = "attachment"
	}
	return out
}

func writeB64(b *bytes.Buffer, data []byte) {
	enc := base64.StdEncoding.EncodeToString(data)
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	if enc != "" {
		b.WriteString(enc + "\r\n")
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func domainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return addr[i+1:]
	}
	return "sipdeck.local"
}

// Send delivers m. Passwords are only ever sent over TLS.
func (s *Sender) Send(ctx context.Context, m Message) error {
	cfg := s.Settings
	if cfg.Host == "" || cfg.From == "" {
		return ErrNotConfigured
	}
	body, err := s.Build(m)
	if err != nil {
		return err
	}
	timeout := s.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	tlsCfg := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12, RootCAs: s.RootCAs}
	d := &net.Dialer{}
	var conn net.Conn
	if cfg.Security == "tls" {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connecting to %s: %w", addr, err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("mail server greeting: %w", err)
	}
	defer c.Close()
	hostname := s.Hostname
	if hostname == "" {
		hostname = "sipdeck"
	}
	if err := c.Hello(hostname); err != nil {
		return fmt.Errorf("mail server refused hello: %w", err)
	}
	if cfg.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the mail server doesn't offer STARTTLS; choose a different security setting")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("starting TLS: %w", err)
		}
	}
	if cfg.Username != "" {
		if cfg.Security == "none" {
			return errors.New("a password is never sent without encryption; choose STARTTLS or TLS")
		}
		if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
			return fmt.Errorf("signing in to the mail server: %w", err)
		}
	}
	if err := c.Mail(cfg.From); err != nil {
		return fmt.Errorf("mail server refused the sender: %w", err)
	}
	for _, t := range m.To {
		if err := c.Rcpt(t); err != nil {
			return fmt.Errorf("mail server refused %s: %w", t, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail server refused the message: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("sending the message: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail server refused the message: %w", err)
	}
	return c.Quit()
}
