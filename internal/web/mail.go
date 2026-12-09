package web

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/mail"
	"github.com/gorick1/Sip/internal/store"
)

// Outgoing e-mail (SMTP) settings, used for voicemail to e-mail.
func (s *Server) mailRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/mail", a(s.handleMailGet))
	s.mux.HandleFunc("PUT /api/mail", a(s.handleMailPut))
	s.mux.HandleFunc("POST /api/mail/test", a(s.handleMailTest))
}

var mailTestMu sync.Mutex
var mailTestLast time.Time

func (s *Server) mailView() map[string]any {
	var cfg store.MailSettings
	var boxes []map[string]any
	s.Store.Read(func(st *store.State) {
		cfg = st.Mail
		for _, e := range st.Extensions {
			if e.Voicemail {
				boxes = append(boxes, map[string]any{"number": e.Number, "name": e.Name, "email": e.Email})
			}
		}
	})
	if cfg.Password != "" {
		cfg.Password = Mask
	}
	out := map[string]any{"settings": cfg, "mailboxes": boxes}
	if s.Mailer != nil {
		out["status"] = s.Mailer.Status()
	}
	return out
}

func (s *Server) handleMailGet(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	jsonOut(w, http.StatusOK, s.mailView())
}

func (s *Server) handleMailPut(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in store.MailSettings
	if !readJSON(w, r, &in) {
		return
	}
	in.Host = strings.TrimSpace(in.Host)
	in.From = strings.TrimSpace(in.From)
	in.Username = strings.TrimSpace(in.Username)
	if in.From != "" && !mail.ValidAddress(in.From) {
		jsonErr(w, http.StatusUnprocessableEntity, "The sender isn't a valid e-mail address.")
		return
	}
	err := s.Store.Update(false, func(st *store.State) error {
		if in.Password == Mask {
			in.Password = st.Mail.Password
		}
		if in.Username == "" {
			in.Password = ""
		}
		st.Mail = in
		return nil
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("mail settings changed", "user", sess.Username, "enabled", in.Enabled, "host", in.Host)
	if s.Mailer != nil && in.Enabled {
		go s.Mailer.Scan(context.Background())
	}
	jsonOut(w, http.StatusOK, s.mailView())
}

// handleMailTest sends a test message with the saved settings.
func (s *Server) handleMailTest(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in struct {
		To string `json:"to"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.To = strings.TrimSpace(in.To)
	if !mail.ValidAddress(in.To) {
		jsonErr(w, http.StatusUnprocessableEntity, "Enter a valid e-mail address.")
		return
	}
	mailTestMu.Lock()
	if time.Since(mailTestLast) < 10*time.Second {
		mailTestMu.Unlock()
		jsonErr(w, http.StatusTooManyRequests, "Wait a few seconds before sending another test.")
		return
	}
	mailTestLast = time.Now()
	mailTestMu.Unlock()
	var cfg store.MailSettings
	s.Store.Read(func(st *store.State) { cfg = st.Mail })
	if cfg.Host == "" || cfg.From == "" {
		jsonErr(w, http.StatusUnprocessableEntity, "Save the mail server and sender first.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	err := s.sendMail(ctx, cfg, mail.Message{To: []string{in.To}, Subject: "SipDeck test message",
		Text: "This is a test message from SipDeck.\n\nIf you can read this, voicemail can be e-mailed to you.\n\n— SipDeck\n"})
	if err != nil {
		s.Log.Warn("test e-mail failed", "user", sess.Username, "err", err)
		jsonErr(w, http.StatusBadGateway, "Sending failed: "+err.Error())
		return
	}
	s.Log.Info("test e-mail sent", "user", sess.Username)
	jsonOut(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) sendMail(ctx context.Context, cfg store.MailSettings, m mail.Message) error {
	if s.SendMail != nil {
		return s.SendMail(ctx, cfg, m)
	}
	return (&mail.Sender{Settings: cfg}).Send(ctx, m)
}
