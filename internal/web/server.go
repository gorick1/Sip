// Package web serves the admin UI and JSON API.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorick1/Sip/internal/door"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/alerts"
	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/cloudflare"
	"github.com/gorick1/Sip/internal/config"
	"github.com/gorick1/Sip/internal/ha"
	"github.com/gorick1/Sip/internal/health"
	"github.com/gorick1/Sip/internal/mail"
	"github.com/gorick1/Sip/internal/media"
	"github.com/gorick1/Sip/internal/mobile"
	"github.com/gorick1/Sip/internal/music"
	"github.com/gorick1/Sip/internal/netguard"
	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/phonesetup"
	"github.com/gorick1/Sip/internal/pictures"
	"github.com/gorick1/Sip/internal/sipguard"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/telnyxline"
	"github.com/gorick1/Sip/internal/texting"
	"github.com/gorick1/Sip/internal/tlsca"
	"github.com/gorick1/Sip/internal/tunnel"
	"github.com/gorick1/Sip/internal/voicemail"
	"github.com/gorick1/Sip/internal/wakeup"
)

type Server struct {
	Cfg        *config.Config
	Store      *store.Store
	PBX        *pbx.PBX
	Media      *media.Converter
	Wakeup     *wakeup.Service
	Log        *slog.Logger
	Static     fs.FS
	SetupToken string

	Transcriber *voicemail.Transcriber
	Mailer      *voicemail.Mailer
	SIPGuard    *sipguard.Guard
	Audit       *audit.Log
	// SendMail overrides how mail is sent (tests); nil uses SMTP.
	SendMail func(ctx context.Context, cfg store.MailSettings, m mail.Message) error
	HA       *ha.Buttons
	Pictures *pictures.Store
	Mobile   *mobile.Tokens
	Door     *door.Bridge
	Music    *music.Manager
	Calls    *calls.History
	Versions *backup.Versions
	Backups  *backup.Scheduler
	// PhoneSetup runs one-screen phone setup jobs (nil = off).
	PhoneSetup *phonesetup.Manager
	// OnRestore reloads caches after files were restored from a backup.
	OnRestore func()
	Health    *health.Monitor
	// Tunnel runs cloudflared (nil = no tunnel support, e.g. tests).
	Tunnel *tunnel.Runner
	// CFLogin runs the Cloudflare sign-in that makes the tunnel.
	CFLogin *cloudflare.Login
	// Texting is the one gate texts go out through (nil = texting off, e.g. tests).
	Texting *texting.Sender
	// Telnyx holds sign-ins to Telnyx, in memory only (made on first use).
	Telnyx *telnyxline.Holder
	// telnyxMu lets one change at Telnyx run at a time on this box, and
	// telnyxPending holds a connection made but not yet saved, by number id.
	telnyxMu      sync.Mutex
	telnyxPendMu  sync.Mutex // guards telnyxPending, which plan requests read too
	telnyxPending map[string]pendingConn
	// Alerts tells people about the events they chose (nil = off, e.g. tests).
	Alerts   *alerts.Router
	textMu   sync.Mutex
	textStat map[string]textStatus
	Version  string
	// TLS is SipDeck's own certificate authority (nil with a custom
	// certificate or behind a TLS proxy).
	TLS *tlsca.Manager

	// A FreePBX backup being checked, by admin session (memory only).
	fpMu    sync.Mutex
	fp      map[string]*fpHeld
	fpOnce  sync.Once
	fpTTL   time.Duration // how long one is kept; zero means 24 hours (tests shorten it)
	fpEvery time.Duration // how often old ones are swept; zero means a minute

	prevOnce    sync.Once
	prev        *previewStore
	sessions    *auth.Sessions
	limiter     *auth.Limiter
	totpTickets ticketStore
	ssoFlows    ssoFlows
	uploadSem   chan struct{}
	mux         *http.ServeMux

	// ThunderPhone transfer-list sync: one worker, a one-slot queue.
	tpOnce   sync.Once
	tpKick   chan struct{}
	tpMu     sync.Mutex
	tpSync   sync.Mutex // one transfer-list sync at a time, whoever asks
	tpLast   string
	tpStatus map[string]syncStatus
}

func init() {
	// Go's table doesn't know the web app manifest type everywhere.
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

type ctxKey int

const sessKey ctxKey = 1

func (s *Server) Handler() http.Handler {
	s.sessions = auth.NewSessions()
	s.limiter = auth.NewLimiter()
	s.uploadSem = make(chan struct{}, 2)
	s.mux = http.NewServeMux()
	s.telnyxHolder()

	// Public endpoints (no session).
	s.mux.HandleFunc("GET /api/session", s.handleSession)
	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/setup", s.handleSetup)
	s.mux.HandleFunc("POST /api/invite/check", s.handleInviteCheck)
	s.mux.HandleFunc("POST /api/invite/password", s.handleInvitePassword)

	s.routes()
	// Keep ThunderPhone's transfer lists in step after every save.
	s.Store.AddOnChange(s.SyncAssistants)

	static := http.FileServerFS(s.Static)
	s.mux.Handle("GET /", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			jsonErr(w, http.StatusNotFound, "not found")
			return
		}
		if r.URL.Path != "/" && !strings.Contains(r.URL.Path, ".") {
			r.URL.Path = "/" // SPA routes
		}
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	}))
	return s.secure(s.mux)
}

// secure applies headers, body limits and panic recovery to every request.
func (s *Server) secure(next http.Handler) http.Handler {
	csp := strings.Join([]string{
		"default-src 'self'", "script-src 'self'", "style-src 'self'", "img-src 'self' data:",
		"media-src 'self' blob:", "connect-src 'self'", "font-src 'self'", "object-src 'none'",
		"base-uri 'none'", "form-action 'self'", "frame-ancestors 'none'", "manifest-src 'self'", "worker-src 'self'",
	}, "; ")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if netguard.FromTunnel(r) {
			http.Error(w, "SipDeck's admin page can't be opened from the internet.", http.StatusForbidden)
			return
		}
		if !s.adminAllowed(r) {
			s.Log.Warn("admin UI request from outside allowed networks", "ip", s.clientIP(r))
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=(self), payment=(), usb=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if !s.Cfg.DisableTLS {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		defer func() {
			if rec := recover(); rec != nil {
				s.Log.Error("panic", "path", r.URL.Path, "err", rec)
				jsonErr(w, http.StatusInternalServerError, "internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// ---- auth middleware ----

type handlerFunc func(w http.ResponseWriter, r *http.Request, sess *auth.Session)

// authed wraps an API handler: requires a valid session and, for any
// state-changing method, a matching CSRF token and same-origin request.
func (s *Server) authed(h handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(auth.CookieName)
		if err != nil {
			jsonErr(w, http.StatusUnauthorized, "login required")
			return
		}
		sess := s.sessions.Get(c.Value)
		if sess == nil {
			jsonErr(w, http.StatusUnauthorized, "session expired")
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), sessKey, auth.TokenKey(c.Value)))
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.sameOrigin(r) || !auth.ConstantEqual(r.Header.Get("X-CSRF-Token"), sess.CSRF) {
				jsonErr(w, http.StatusForbidden, "request blocked (CSRF check failed); reload the page")
				return
			}
		}
		s.audited(w, r, sess, h)
	}
}

func (s *Server) sameOrigin(r *http.Request) bool {
	if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		return o == "https://"+r.Host || (s.Cfg.DisableTLS && o == "http://"+r.Host)
	}
	return true
}

// adminAllowed checks the client against SIPDECK_ADMIN_ALLOW (LAN/VPN by default).
func (s *Server) adminAllowed(r *http.Request) bool {
	if len(s.Cfg.AdminAllow) == 0 {
		return true // tests / embedded use without config
	}
	ip, err := netip.ParseAddr(s.clientIP(r))
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	for _, p := range s.Cfg.AdminAllow {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) clientIP(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if s.Cfg.TrustedProxy {
		if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() {
			if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
				parts := strings.Split(xf, ",")
				if a, err := netip.ParseAddr(strings.TrimSpace(parts[len(parts)-1])); err == nil {
					return a.String()
				}
			}
		}
	}
	return host
}

func (s *Server) setCookie(w http.ResponseWriter, tok string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: auth.CookieName, Value: tok, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

// ---- JSON helpers ----

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	jsonOut(w, status, map[string]string{"error": msg})
}

// readJSON decodes a bounded JSON body, rejecting unknown fields.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		jsonErr(w, http.StatusUnsupportedMediaType, "expected application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		jsonErr(w, http.StatusBadRequest, "invalid request: "+cleanJSONErr(err))
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		jsonErr(w, http.StatusBadRequest, "invalid request: extra data after the JSON")
		return false
	}
	return true
}

// cleanJSONErr turns a decoding error into a sentence a person can act on,
// without echoing request bytes back.
func cleanJSONErr(err error) string {
	var syn *json.SyntaxError
	var typ *json.UnmarshalTypeError
	var big *http.MaxBytesError
	switch {
	case errors.Is(err, io.EOF):
		return "the request was empty"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.As(err, &syn):
		return "the request isn't valid JSON"
	case errors.As(err, &big):
		return "the request is too large"
	case errors.As(err, &typ):
		field := typ.Field
		if field == "" {
			return "the request has the wrong shape"
		}
		return fmt.Sprintf("“%s” should be %s", shortField(field), kindName(typ.Type.Kind()))
	}
	msg := err.Error()
	if f, ok := strings.CutPrefix(msg, "json: unknown field "); ok {
		return "unknown field " + shortField(strings.Trim(f, `"`))
	}
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return strings.TrimPrefix(msg, "json: ")
}

func shortField(f string) string {
	if len(f) > 60 {
		f = f[:60] + "…"
	}
	return f
}

func kindName(k reflect.Kind) string {
	switch k {
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	case reflect.Slice, reflect.Array:
		return "a list"
	case reflect.Map, reflect.Struct:
		return "an object"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number"
	case reflect.Float32, reflect.Float64:
		return "a number"
	}
	return "a different type"
}

// fail maps an error to a response. Validation messages are shown; other
// errors are logged and hidden.
func (s *Server) fail(w http.ResponseWriter, err error) {
	if store.IsValidation(err) {
		jsonErr(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if errors.Is(err, errNotFound) {
		jsonErr(w, http.StatusNotFound, "not found")
		return
	}
	s.Log.Error("request failed", "err", err)
	jsonErr(w, http.StatusInternalServerError, "operation failed; see server log")
}

var errNotFound = errors.New("not found")

func withTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
