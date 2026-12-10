// Command sipdeck is a lightweight web manager for Asterisk.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/gorick1/Sip/internal/door"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gorick1/Sip/internal/agi"
	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/config"
	"github.com/gorick1/Sip/internal/discovery"
	"github.com/gorick1/Sip/internal/gen"
	"github.com/gorick1/Sip/internal/ha"
	"github.com/gorick1/Sip/internal/health"
	"github.com/gorick1/Sip/internal/mail"
	"github.com/gorick1/Sip/internal/media"
	"github.com/gorick1/Sip/internal/mobile"
	"github.com/gorick1/Sip/internal/music"
	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/pictures"
	"github.com/gorick1/Sip/internal/provision"
	"github.com/gorick1/Sip/internal/screen"
	"github.com/gorick1/Sip/internal/sipguard"
	"github.com/gorick1/Sip/internal/speech"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/tlsca"
	"github.com/gorick1/Sip/internal/voicemail"
	"github.com/gorick1/Sip/internal/wakeup"
	"github.com/gorick1/Sip/internal/web"
	webui "github.com/gorick1/Sip/web"
)

var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("sipdeck", version)
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "moh-stream" {
		// Run by Asterisk for Music Assistant hold music.
		if err := music.MOHStream(os.Args[2], os.Args[3], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "sipdeck moh-stream:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "selftest" || os.Args[1] == "install-update") {
		var err error
		if os.Args[1] == "selftest" {
			err = selftest()
		} else {
			err = installUpdate(log)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "sipdeck "+os.Args[1]+":", err)
			os.Exit(1)
		}
		return
	}
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	syscall.Umask(0o027)
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	amiClient := ami.New(cfg.AMIAddr, cfg.AMIUser, cfg.AMISecret, log)
	go amiClient.Run(ctx)

	conv := &media.Converter{FFmpeg: cfg.FFmpegPath, SoundsDir: cfg.SoundsDir, TmpDir: filepath.Join(cfg.DataDir, "tmp")}
	os.RemoveAll(conv.TmpDir) // stale partial uploads
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self)
	}
	if err != nil {
		self = ""
		log.Warn("can't find SipDeck's own program file: Music Assistant hold music is off", "err", err)
	}
	p := &pbx.PBX{Store: st, AMI: amiClient, Media: conv, AsteriskDir: cfg.AsteriskDir,
		Paths: gen.Paths{SoundsDir: cfg.SoundsDir, AGIAddr: cfg.AGIListenAddr, AudioAddr: cfg.DoorAudioAddr,
			SelfExe: self, HoldHub: cfg.MusicHoldAddr}}

	// Music Assistant: page groups as speakers, playlists as hold music.
	musicMgr := &music.Manager{Store: st, PBX: p, FFmpeg: cfg.FFmpegPath, SoundsDir: cfg.SoundsDir, AudioAddr: cfg.MusicAudioAddr, Log: log}
	for _, l := range []struct {
		addr  string
		serve func(net.Listener)
	}{{cfg.MusicAudioAddr, musicMgr.ServeAudio}, {cfg.MusicHoldAddr, musicMgr.ServeHold}} {
		ln, err := net.Listen("tcp", l.addr)
		if err != nil {
			log.Error("music audio server", "err", err)
			continue
		}
		go func() { <-ctx.Done(); ln.Close() }()
		go l.serve(ln)
	}
	musicMgr.Start(ctx)
	st.OnChange = func() { go musicMgr.Reload() }
	amiClient.Subscribe(musicMgr.OnAMI)
	wk := wakeup.New(st, p, cfg.SoundsDir, cfg.TimeZone, log)
	screener := &screen.Service{Store: st, SoundsDir: cfg.SoundsDir, Log: log}
	go wk.Run(ctx)

	// Devices that try to register with an unknown account are probably
	// new phones: record them (LAN addresses only).
	amiClient.Subscribe(func(m ami.Message) {
		if m["Event"] != "InvalidAccountID" {
			return
		}
		parts := strings.Split(m["RemoteAddress"], "/") // IPV4/UDP/192.168.1.5/5060
		if len(parts) < 3 {
			return
		}
		ip, err := netip.ParseAddr(parts[2])
		if err != nil || !ip.IsPrivate() {
			return
		}
		go discovery.Record(st, "security", ip.String(), discovery.LookupMAC(ip.String()), "")
	})

	// Addresses that keep failing SIP sign-in are blocked in Asterisk.
	guard := &sipguard.Guard{Store: st, File: filepath.Join(cfg.DataDir, "sip-blocks.json"),
		ACLPath: filepath.Join(cfg.AsteriskDir, "sipdeck_acl.conf"), Log: log,
		Reload: func(ctx context.Context) error {
			if !amiClient.Connected() {
				return nil // loaded when Asterisk starts (#tryinclude)
			}
			_, err := amiClient.Command(ctx, "module reload res_pjsip.so")
			return err
		},
		OnBlock: func(b sipguard.Block) {
			var url string
			st.Read(func(s *store.State) { url = s.Settings.HAWebhookURL })
			voicemail.PostWebhook(url, map[string]any{"event": "sip_blocked", "address": b.Prefix, "failures": b.Failures,
				"account": b.Account, "until": b.Until}, log)
		}}
	guard.Load()
	go guard.Run(ctx)
	amiClient.Subscribe(func(m ami.Message) { guard.OnAMI(m) })

	haButtons := &ha.Buttons{Store: st, Log: log}
	pics := &pictures.Store{Dir: filepath.Join(cfg.DataDir, "pictures")}
	appLinks := mobile.NewTokens()
	doors := &door.Bridge{Store: st, PBX: p, Log: log, FFmpeg: cfg.FFmpegPath,
		Visits: &door.Visits{Dir: filepath.Join(cfg.DataDir, "visits")},
		PicBase: func() string {
			host := cfg.PBXHost
			st.Read(func(s *store.State) {
				if s.Settings.PBXHost != "" {
					host = s.Settings.PBXHost
				}
			})
			_, port, err := net.SplitHostPort(cfg.ProvListenAddr)
			if host == "" || err != nil {
				return ""
			}
			return "http://" + net.JoinHostPort(host, port)
		},
		Transcriber: func() door.TranscribeFunc {
			var sp store.Speech
			st.Read(func(s *store.State) { sp = s.Speech })
			c := web.SpeechConfig(sp)
			if c.WhisperAddr == "" {
				return nil
			}
			w := &speech.Wyoming{Addr: c.WhisperAddr, Timeout: 40 * time.Second}
			return func(ctx context.Context, pcm []byte, rate int) (string, error) {
				return w.Transcribe(ctx, pcm, rate, c.Language)
			}
		},
		OnVisit: func(v door.Visit) {
			var url string
			st.Read(func(s *store.State) { url = s.Settings.HAWebhookURL })
			var said []string
			for _, l := range v.Lines {
				who := "Visitor"
				if l.Who == "you" {
					who = "You"
				}
				said = append(said, who+": "+l.Text)
			}
			voicemail.PostWebhook(url, map[string]any{"event": "doorbell", "doorbell": v.DoorName, "status": v.Status,
				"answered_by": v.AnsweredBy, "unlocked": v.Unlocked, "transcript": strings.Join(said, "\n"),
				"time": v.Time.Format(time.RFC3339)}, log)
		}}
	go func() {
		ln, err := net.Listen("tcp", cfg.DoorAudioAddr)
		if err != nil {
			log.Error("doorbell audio server", "err", err)
			return
		}
		log.Info("doorbell audio server listening", "addr", cfg.DoorAudioAddr)
		doors.Serve(ctx, ln)
	}()
	go doors.Watch(ctx)
	amiClient.Subscribe(func(m ami.Message) {
		if m["Event"] == "DTMFEnd" || m["Event"] == "DialEnd" {
			doors.OnAMI(m)
		}
	})
	host, _ := os.Hostname()
	backups := &backup.Scheduler{Store: st, Src: backup.Sources{DataDir: cfg.DataDir, SoundsDir: cfg.SoundsDir, VoicemailDir: cfg.VoicemailDir},
		TZ: cfg.TimeZone, Log: log, Host: host}
	go backups.Loop(ctx)
	// Loaded on first use; old months are pruned then and at each new month.
	history := &calls.History{Dir: filepath.Join(cfg.DataDir, "calls")}
	amiClient.Subscribe(history.OnAMI)
	go func() {
		route := func(ctx context.Context, a *agi.Session) error {
			switch a.Path {
			case "ha":
				return haButtons.Handle(ctx, a)
			case "screen", "screen-block":
				return screener.Handle(ctx, a)
			case "door":
				return doors.HandleAGI(ctx, a)
			}
			return wk.Handle(ctx, a)
		}
		if err := agi.Serve(ctx, cfg.AGIListenAddr, log, route); err != nil {
			log.Error("AGI server stopped", "err", err)
		}
	}()

	// First run: create a one-time setup token.
	var setupToken string
	needsSetup := false
	st.Read(func(s *store.State) { needsSetup = len(s.Users) == 0 })
	if needsSetup {
		setupToken = store.RandomString(20)
		tokFile := filepath.Join(cfg.DataDir, "setup-token")
		if err := os.WriteFile(tokFile, []byte(setupToken+"\n"), 0o600); err != nil {
			return err
		}
		log.Warn("FIRST RUN: open the web UI and enter this setup token", "token", setupToken, "file", tokFile)
	} else {
		os.Remove(filepath.Join(cfg.DataDir, "setup-token"))
	}

	tr := &voicemail.Transcriber{Store: st, Spool: cfg.VoicemailDir, Dir: filepath.Join(cfg.DataDir, "transcripts"), Log: log,
		Config: func() (speech.Config, bool) {
			var sp store.Speech
			st.Read(func(s *store.State) { sp = s.Speech })
			return web.SpeechConfig(sp), sp.Transcribe
		},
		OnNew: func(m voicemail.Message) {
			var url string
			st.Read(func(s *store.State) { url = s.Settings.HAWebhookURL })
			voicemail.PostWebhook(url, map[string]any{"event": "voicemail", "mailbox": m.Mailbox, "callerid": m.CallerID,
				"duration": m.Duration, "transcript": m.Transcript, "time": m.Time.Format(time.RFC3339)}, log)
		}}
	go tr.Run(ctx)
	vmMail := &voicemail.Mailer{Store: st, Spool: cfg.VoicemailDir, StateFile: filepath.Join(cfg.DataDir, "voicemail-mailed.json"),
		Log: log, TZ: cfg.TimeZone, Transcript: tr.Transcript,
		Transcribe: func() bool {
			on := false
			st.Read(func(s *store.State) { on = s.Speech.Transcribe && s.Speech.WhisperHost != "" })
			return on
		},
		Send: func(ctx context.Context, c store.MailSettings, m mail.Message) error {
			return (&mail.Sender{Settings: c, Hostname: host}).Send(ctx, m)
		}}
	go vmMail.Run(ctx)

	// Trusted HTTPS: SipDeck's own certificate authority, unless a
	// certificate was configured or a TLS proxy sits in front.
	var tlsMgr *tlsca.Manager
	if !cfg.DisableTLS && cfg.TLSCert == "" {
		tlsMgr = &tlsca.Manager{Dir: filepath.Join(cfg.DataDir, "tls"), Log: log, Names: func() []string {
			names := []string{cfg.PBXHost}
			st.Read(func(s *store.State) { names = append(names, s.Settings.PBXHost) })
			return names
		}}
		if err := tlsMgr.Ensure(); err != nil {
			return fmt.Errorf("setting up HTTPS: %w", err)
		}
		go tlsMgr.Run(ctx.Done())
	}

	// Health checks and alerts.
	certPath := func() string {
		if cfg.DisableTLS {
			return ""
		}
		if cfg.TLSCert != "" {
			return cfg.TLSCert
		}
		return filepath.Join(cfg.DataDir, "tls", "cert.pem")
	}
	dest := &health.Destinations{Store: st, Host: host, Notify: ha.Notify, HABase: ha.BaseURL,
		Email: func(ctx context.Context, m store.MailSettings, to, subject, body string) error {
			return (&mail.Sender{Settings: m, Hostname: host}).Send(ctx, mail.Message{To: []string{to}, Subject: subject, Text: body})
		}}
	speechAddr := func(which string) func() string {
		return func() string {
			var sp store.Speech
			st.Read(func(s *store.State) { sp = s.Speech })
			c := web.SpeechConfig(sp)
			if which == "piper" {
				return c.PiperAddr
			}
			return c.WhisperAddr
		}
	}
	monitor := &health.Monitor{Log: log, File: filepath.Join(cfg.DataDir, "alerts.jsonl"), Notify: dest.Deliver, Policy: dest.Policy,
		Probes: []health.Probe{
			health.AsteriskProbe(st, amiClient.Connected),
			health.TrunkProbe(st, amiClient.Connected, p.Registrations),
			health.PhoneProbe(st, amiClient.Connected, func(ctx context.Context) (map[string]bool, error) {
				cs, err := p.Contacts(ctx)
				if err != nil {
					return nil, err
				}
				out := map[string]bool{}
				for _, c := range cs {
					if pbx.ContactUp(c.Status) {
						out[c.Endpoint] = true
					}
				}
				return out, nil
			}, dest.PhoneAlerts),
			health.DiskProbe(map[string]string{"data": cfg.DataDir, "voicemail": cfg.VoicemailDir, "sounds": cfg.SoundsDir}),
			health.BackupProbe(st, func() *health.BackupResult {
				r := backups.Last()
				if r == nil {
					return nil
				}
				return &health.BackupResult{Time: r.Time, OK: r.OK, Error: r.Error}
			}, time.Now),
			health.CertProbe(certPath, time.Now),
			health.MusicProbe(st, func() (total, up int) {
				for _, pl := range musicMgr.Players() {
					total++
					if pl.Connected {
						up++
					}
				}
				return
			}),
			health.MailProbe(st, func() health.MailStatus {
				s := vmMail.Status()
				return health.MailStatus{LastSent: s.LastSent, LastError: s.LastError, LastErrorAt: s.LastErrorAt}
			}),
			health.ServiceProbe([]health.Service{
				{ID: "piper", Title: "Voice server (Piper)", Fix: "voice", Addr: speechAddr("piper"), Why: "New spoken prompts can't be made; existing recordings still play."},
				{ID: "whisper", Title: "Transcription (Whisper)", Fix: "voice", Addr: speechAddr("whisper"), Why: "Voicemail and doorbell visits won't be transcribed."},
				{ID: "homeassistant", Title: "Home Assistant", Fix: "homeassistant", Why: "Phone buttons, doorbell sensors and alerts through Home Assistant won't work.",
					Addr: func() string {
						var base string
						st.Read(func(s *store.State) { base = ha.BaseURL(s.Settings) })
						return hostPort(base)
					}},
			}, nil),
		}}
	go monitor.Run(ctx)

	webSrv := &web.Server{Health: monitor, Version: version, TLS: tlsMgr, Cfg: cfg, Store: st, PBX: p, Media: conv, Wakeup: wk, Log: log, Static: webui.FS(), SetupToken: setupToken, Transcriber: tr, Mailer: vmMail, SIPGuard: guard, Audit: &audit.Log{Dir: filepath.Join(cfg.DataDir, "audit")}, HA: haButtons, Pictures: pics, Mobile: appLinks, Door: doors, Calls: history, Music: musicMgr,
		Versions: &backup.Versions{Dir: filepath.Join(cfg.DataDir, "versions")}, Backups: backups,
		OnRestore: func() {
			history.Load()
			doors.Visits.Reload()
			musicMgr.Reload()
			if tlsMgr != nil {
				if err := tlsMgr.Ensure(); err != nil {
					log.Warn("reloading HTTPS certificate after restore failed", "err", err)
				}
			}
		}}
	adminHTTP := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute, // large uploads
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	provSrv := &provision.Server{Pictures: pics, Mobile: appLinks, Door: doors, Store: st, Allow: cfg.ProvAllowCIDRs, Log: log, Server: func() string {
		h := cfg.PBXHost
		st.Read(func(s *store.State) {
			if s.Settings.PBXHost != "" {
				h = s.Settings.PBXHost
			}
		})
		return h
	}}
	provSrv.Ringtone = conv.Ringtone
	if tlsMgr != nil {
		provSrv.CA = tlsMgr.CADER
		provSrv.CAProfile = func(der []byte) []byte { return tlsca.MobileConfig(der, tlsMgr.Info().CAName) }
	}
	provHTTP := &http.Server{Addr: cfg.ProvListenAddr, Handler: provSrv, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelDebug)}

	errc := make(chan error, 2)
	go func() {
		if cfg.DisableTLS {
			log.Info("admin UI listening (plain HTTP on loopback, behind a TLS proxy)", "addr", cfg.ListenAddr)
			errc <- adminHTTP.ListenAndServe()
			return
		}
		log.Info("admin UI listening", "addr", "https://"+cfg.ListenAddr)
		if tlsMgr != nil {
			adminHTTP.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: tlsMgr.GetCertificate}
			errc <- adminHTTP.ListenAndServeTLS("", "")
			return
		}
		adminHTTP.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		errc <- adminHTTP.ListenAndServeTLS(cfg.TLSCert, cfg.TLSKey)
	}()
	go reportBooted(ctx, cfg)
	go func() {
		log.Info("provisioning server listening", "addr", cfg.ProvListenAddr)
		errc <- provHTTP.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	adminHTTP.Shutdown(shCtx)
	provHTTP.Shutdown(shCtx)
	log.Info("stopped")
	return nil
}

// hostPort turns http://host:8123 into host:8123 (with the default port).
func hostPort(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	if u.Port() != "" {
		return u.Host
	}
	if u.Scheme == "https" {
		return net.JoinHostPort(u.Hostname(), "443")
	}
	return net.JoinHostPort(u.Hostname(), "80")
}
