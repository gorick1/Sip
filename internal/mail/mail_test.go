package mail

import (
	"context"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/mail/mailtest"
	"github.com/gorick1/Sip/internal/store"
)

func start(t *testing.T, srv *mailtest.Server) (string, int) {
	t.Helper()
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	h, p, _ := net.SplitHostPort(srv.Addr)
	n, _ := strconv.Atoi(p)
	return h, n
}

func parse(t *testing.T, data string) (*mail.Message, string, []byte) {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	mt, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if mt == "text/plain" {
		b, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, msg.Body))
		return msg, string(b), nil
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var text string
	var att []byte
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		b, _ := io.ReadAll(base64.NewDecoder(base64.StdEncoding, p))
		if p.FileName() != "" {
			att = b
		} else {
			text = string(b)
		}
	}
	return msg, text, att
}

func TestSendStartTLSWithAuth(t *testing.T) {
	srv := &mailtest.Server{User: "box", Pass: "pw ok"}
	host, port := start(t, srv)
	s := &Sender{Settings: store.MailSettings{Host: host, Port: port, Security: "starttls", Username: "box", Password: "pw ok",
		From: "pbx@example.com"}, RootCAs: srv.CertPool}
	wav := []byte("RIFF....WAVEfmt fake audio \x00\x01\x02")
	err := s.Send(context.Background(), Message{To: []string{"me@example.com"}, Subject: "Voicemail from Ünïcode\r\nBcc: evil@x.com",
		Text: "hello\nworld", Attachments: []Attachment{{Name: "../../vm 1.wav", ContentType: "audio/wav", Data: wav}}})
	if err != nil {
		t.Fatal(err)
	}
	got := srv.Messages()
	if len(got) != 1 || !got[0].TLS || got[0].User != "box" || got[0].From != "pbx@example.com" || got[0].To[0] != "me@example.com" {
		t.Fatalf("got %+v", got)
	}
	msg, text, att := parse(t, got[0].Data)
	if msg.Header.Get("Bcc") != "" || strings.Contains(got[0].Data, "\r\nBcc:") {
		t.Fatal("header injected")
	}
	subj, _ := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if !strings.HasPrefix(subj, "Voicemail from Ünïcode") {
		t.Fatalf("subject %q", subj)
	}
	if text != "hello\nworld" || string(att) != string(wav) {
		t.Fatalf("text %q att %q", text, att)
	}
	if !strings.Contains(got[0].Data, `filename=.._.._vm_1.wav`) {
		t.Fatalf("file name not cleaned: %s", got[0].Data[:400])
	}
}

func TestImplicitTLS(t *testing.T) {
	srv := &mailtest.Server{Mode: "tls"}
	host, port := start(t, srv)
	s := &Sender{Settings: store.MailSettings{Host: host, Port: port, Security: "tls", From: "pbx@example.com"}, RootCAs: srv.CertPool}
	if err := s.Send(context.Background(), Message{To: []string{"a@example.com"}, Subject: "x", Text: "y"}); err != nil {
		t.Fatal(err)
	}
	if m := srv.Messages(); len(m) != 1 || !m[0].TLS {
		t.Fatal("not delivered over TLS")
	}
}

func TestRefusals(t *testing.T) {
	// Server without STARTTLS: starttls mode refuses, password never sent in clear.
	srv := &mailtest.Server{Mode: "none", User: "u", Pass: "p"}
	host, port := start(t, srv)
	cfg := store.MailSettings{Host: host, Port: port, Security: "starttls", Username: "u", Password: "p", From: "pbx@example.com"}
	m := Message{To: []string{"a@example.com"}, Subject: "x", Text: "y"}
	if err := (&Sender{Settings: cfg}).Send(context.Background(), m); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("want STARTTLS error, got %v", err)
	}
	cfg.Security = "none"
	if err := (&Sender{Settings: cfg}).Send(context.Background(), m); err == nil || !strings.Contains(err.Error(), "never sent without encryption") {
		t.Fatalf("want clear-text refusal, got %v", err)
	}
	// Untrusted certificate is refused.
	srv2 := &mailtest.Server{}
	h2, p2 := start(t, srv2)
	cfg2 := store.MailSettings{Host: h2, Port: p2, Security: "starttls", From: "pbx@example.com"}
	if err := (&Sender{Settings: cfg2}).Send(context.Background(), m); err == nil {
		t.Fatal("self-signed certificate accepted")
	}
	// Wrong password.
	srv3 := &mailtest.Server{User: "u", Pass: "right"}
	h3, p3 := start(t, srv3)
	cfg3 := store.MailSettings{Host: h3, Port: p3, Security: "starttls", Username: "u", Password: "wrong", From: "pbx@example.com"}
	if err := (&Sender{Settings: cfg3, RootCAs: srv3.CertPool}).Send(context.Background(), m); err == nil || len(srv3.Messages()) != 0 {
		t.Fatal("wrong password accepted")
	}
	// Bad addresses never reach the wire.
	for _, to := range []string{"a@example.com\r\nRCPT TO:<x@y.z>", "a@example.com>", "Name <a@example.com>", "", "a@"} {
		if _, err := (&Sender{Settings: cfg2}).Build(Message{To: []string{to}, Text: "x"}); err == nil {
			t.Fatalf("address %q accepted", to)
		}
	}
	if err := (&Sender{}).Send(context.Background(), m); err != ErrNotConfigured {
		t.Fatalf("got %v", err)
	}
}

func TestDotStuffingAndLongLines(t *testing.T) {
	srv := &mailtest.Server{Mode: "none"}
	host, port := start(t, srv)
	s := &Sender{Settings: store.MailSettings{Host: host, Port: port, Security: "none", From: "pbx@example.com"}}
	body := ".\n..leading dots\n" + strings.Repeat("x", 3000)
	if err := s.Send(context.Background(), Message{To: []string{"a@example.com"}, Subject: "x", Text: body}); err != nil {
		t.Fatal(err)
	}
	data := srv.Messages()[0].Data
	for _, l := range strings.Split(data, "\r\n") {
		if len(l) > 998 {
			t.Fatal("line longer than 998")
		}
	}
	_, text, _ := parse(t, data)
	if text != body {
		t.Fatal("body changed in transit")
	}
}
