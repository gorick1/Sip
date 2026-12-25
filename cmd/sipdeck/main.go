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
	"github.com/gorick1/Sip/internal/aitools"
	"github.com/gorick1/Sip/internal/alerts"
	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/audit"
	"github.com/gorick1/Sip/internal/backup"
	"github.com/gorick1/Sip/internal/calls"
	"github.com/gorick1/Sip/internal/cloudflare"
	"github.com/gorick1/Sip/internal/config"
	"github.com/gorick1/Sip/internal/discovery"
	"github.com/gorick1/Sip/internal/emergency"
	"github.com/gorick1/Sip/internal/gen"
	"github.com/gorick1/Sip/internal/ha"
	"github.com/gorick1/Sip/internal/health"
	"github.com/gorick1/Sip/internal/mail"
	"github.com/gorick1/Sip/internal/media"
	"github.com/gorick1/Sip/internal/mobile"
	"github.com/gorick1/Sip/internal/music"
	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/phones"
	"github.com/gorick1/Sip/internal/phonesetup"
	"github.com/gorick1/Sip/internal/pictures"
	"github.com/gorick1/Sip/internal/provision"
	"github.com/gorick1/Sip/internal/screen"
	"github.com/gorick1/Sip/internal/sipguard"
	"github.com/gorick1/Sip/internal/speech"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/texting"
	"github.com/gorick1/Sip/internal/tlsca"
	"github.com/gorick1/Sip/internal/tunnel"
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
	// After an update the generated files may differ from what is on disk: offer an Apply.
	if err := p.MarkStale(); err != nil {
		log.Warn("couldn't check whether the phone system's files are up to date", "err", err)
	}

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
	st.AddOnChange(func() { go musicMgr.Reload() })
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

	host, _ := os.Hostname()
	auditLog := &audit.Log{Dir: filepath.Join(cfg.DataDir, "audit")}
	// Texting: one gate every text goes out through.
	texter := &texting.Sender{
		P:      texting.Live{State: st.Snapshot, BaseURL: cfg.TelnyxURL},
		Msgs:   &texting.Messages{Path: filepath.Join(cfg.DataDir, "texting", "messages.json")},
		State:  st.Snapshot,
		Update: func(f func(*store.State) error) error { return st.Update(false, f) },
		Audit: func(action, detail string) {
			auditLog.Add(audit.Entry{User: "Texting", Action: action, Target: detail, Kind: "change", OK: !strings.HasPrefix(action, "Refused") && !strings.HasPrefix(action, "Couldn't")})
		},
		Async: true,
	}

	// Per-person alerts: who is told about missed calls, voicemail, 911 and so on.
	alertRouter := &alerts.Router{
		State: st.Snapshot,
		Text: func(ctx context.Context, extID, text, reason string, urgent bool) error {
			s := st.Snapshot()
			if !s.TextingReady() || len(s.Texting.Numbers) == 0 {
				return errors.New("Texting isn't set up. Set it up under Connections.")
			}
			if urgent {
				return texter.ToPersonUrgent(ctx, extID, s.Texting.Numbers[0].Number, text, reason)
			}
			return texter.ToPerson(ctx, extID, s.Texting.Numbers[0].Number, text, reason)
		},
		Email: func(ctx context.Context, to, subject, body string) error {
			return (&mail.Sender{Settings: st.Snapshot().Mail, Hostname: host}).Send(ctx, mail.Message{To: []string{to}, Subject: subject, Text: body})
		},
		Notify: func(ctx context.Context, service, title, body, tag string) error {
			s := st.Snapshot().Settings
			return ha.Notify(ctx, ha.BaseURL(s), s.HAToken, service, title, body, tag)
		},
		Webhook: func(ctx context.Context, body map[string]any) error {
			return health.PostJSON(ctx, st.Snapshot().Settings.HAWebhookURL, body)
		},
		Audit: func(action, detail string) {
			auditLog.Add(audit.Entry{User: "Alerts", Action: action, Target: detail, Kind: "change", OK: action == "911 alert sent"})
		},
		Loc: cfg.TimeZone,
	}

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
		OnPress: func(d store.Doorbell) {
			alertRouter.Raise(context.Background(), alerts.Event{Kind: alerts.KindDoorbell, Title: d.Name + ": someone's at the door",
				Key: "door-" + d.ID + "-" + time.Now().Format(time.RFC3339)})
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
	backups := &backup.Scheduler{Store: st, Src: backup.Sources{DataDir: cfg.DataDir, SoundsDir: cfg.SoundsDir, VoicemailDir: cfg.VoicemailDir},
		TZ: cfg.TimeZone, Log: log, Host: host}
	go backups.Loop(ctx)
	// Loaded on first use; old months are pruned then and at each new month.
	history := &calls.History{Dir: filepath.Join(cfg.DataDir, "calls")}
	amiClient.Subscribe(history.OnAMI)
	history.Subscribe((&alerts.Calls{State: st.Snapshot, Raise: alertRouter.Raise}).OnRecord)
	go func() {
		route := func(ctx context.Context, a *agi.Session) error {
			switch a.Path {
			case "ha":
				return haButtons.Handle(ctx, a)
			case "screen", "screen-block", "ai-first":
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

	// First run. On the home network the first visitor just creates the
	// account; the code is only asked for from anywhere else.
	var setupToken string
	needsSetup := false
	st.Read(func(s *store.State) { needsSetup = len(s.Users) == 0 })
	if needsSetup {
		setupToken = store.RandomString(20)
		tokFile := filepath.Join(cfg.DataDir, "setup-token")
		if err := os.WriteFile(tokFile, []byte(setupToken+"\n"), 0o600); err != nil {
			return err
		}
		log.Warn("FIRST RUN: open the web page from your home network to create the first account", "code_if_asked", tokFile)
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
	// New voicemail alerts for the people who chose them, whether or not voicemail e-mail is on.
	vmAlerts := &alerts.Voicemail{State: st.Snapshot, Spool: cfg.VoicemailDir, Raise: alertRouter.Raise,
		Once:       &alerts.Once{File: filepath.Join(cfg.DataDir, "alerts-sent.json")},
		Warn:       func(msg string) { alertRouter.Audit("Voicemail alerts", msg) },
		Transcript: tr.Transcript, Transcribe: func() bool {
			on := false
			st.Read(func(s *store.State) { on = s.Speech.Transcribe && s.Speech.WhisperHost != "" })
			return on
		}}
	go vmAlerts.Run(ctx)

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

	// The internet tunnel: cloudflared carries traffic to the public door.
	tunnelRun := &tunnel.Runner{Bin: cfg.CloudflaredPath, Log: log}
	if _, port, err := net.SplitHostPort(cfg.PublicListenAddr); err == nil && port != "" {
		tunnelRun.Origin = "http://localhost:" + port // the public door
	}
	applyTunnel := func() {
		var t *store.Tunnel
		st.Read(func(s *store.State) {
			if s.Tunnel != nil {
				c := *s.Tunnel
				t = &c
			}
		})
		tunnelRun.Apply(t)
	}
	applyTunnel()
	st.AddOnChange(applyTunnel) // every save, and so every restore
	defer tunnelRun.Close()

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
		OnPersonal: func(a health.Alert) {
			if strings.HasPrefix(a.Check, "phone-") || strings.HasPrefix(a.Check, "trunk-") {
				thing := strings.TrimSuffix(strings.TrimSuffix(a.Title, " is offline"), " isn't signed in")
				alertRouter.Raise(context.Background(), alerts.Event{Kind: alerts.KindOffline, Title: thing + " is offline", Body: a.Detail,
					Key: a.Check + "-" + a.Time.Format(time.RFC3339)})
			}
		},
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
			health.TextingProbe(st, texter.Msgs.Damaged),
			health.TunnelProbe(st, func() string { return tunnelRun.Status().State }),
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
	// 911 calls: let 911 call back, and tell the house.
	sos := &emergency.Watcher{Store: st, Raise: func(ctx context.Context, a health.Alert) {
		// The people who chose 911 alerts first (it never blocks), then the house-wide alert.
		alertRouter.Raise(ctx, alerts.Event{Kind: alerts.KindEmergency, Title: a.Title, Body: a.Detail, Key: a.Check})
		monitor.Raise(ctx, a)
	}, Loc: cfg.TimeZone, Now: time.Now, Log: log}
	amiClient.Subscribe(sos.OnAMI)
	go monitor.Run(ctx)

	pbxAddr := func() string {
		h := cfg.PBXHost
		st.Read(func(s *store.State) {
			if s.Settings.PBXHost != "" {
				h = s.Settings.PBXHost
			}
		})
		return h
	}
	// Phone setup jobs: they reach phones only inside the networks that may
	// fetch settings files, and tell phones where SipDeck's settings server is.
	if len(cfg.ProvAllowCIDRs) > 0 {
		phones.Networks = cfg.ProvAllowCIDRs
	}
	phoneSetup := &phonesetup.Manager{Store: st, PBX: p, Dir: cfg.DataDir, Log: log, Server: pbxAddr, FileURL: func(vendor string) string {
		_, port, _ := net.SplitHostPort(cfg.ProvListenAddr)
		hp := net.JoinHostPort(pbxAddr(), port)
		if vendor == "grandstream" {
			return hp // the phone adds the protocol and file name itself
		}
		return "http://" + hp
	}}
	if v := os.Getenv("SIPDECK_PHONE_HTTP_PORT"); v != "" {
		fmt.Sscan(v, &phones.HTTPPort)
	}
	if v := os.Getenv("SIPDECK_PHONE_HTTPS_PORT"); v != "" {
		fmt.Sscan(v, &phones.HTTPSPort)
	}
	if err := phoneSetup.Load(); err != nil {
		log.Warn("couldn't read earlier phone setups", "err", err)
	}
	webSrv := &web.Server{Texting: texter, Alerts: alertRouter, Health: monitor, Version: version, TLS: tlsMgr, Cfg: cfg, Store: st, PBX: p, Media: conv, Wakeup: wk, Log: log, Static: webui.FS(), SetupToken: setupToken, Transcriber: tr, Mailer: vmMail, SIPGuard: guard, Audit: auditLog, HA: haButtons, Pictures: pics, Mobile: appLinks, Door: doors, Calls: history, Music: musicMgr,
		Versions: &backup.Versions{Dir: filepath.Join(cfg.DataDir, "versions")}, Backups: backups, PhoneSetup: phoneSetup, Tunnel: tunnelRun, CFLogin: &cloudflare.Login{Bin: cfg.CloudflaredPath, Log: log},
		OnRestore: func() {
			applyTunnel()
			history.Load()
			doors.Visits.Reload()
			musicMgr.Reload()
			if tlsMgr != nil {
				if err := tlsMgr.Ensure(); err != nil {
					log.Warn("reloading HTTPS certificate after restore failed", "err", err)
				}
			}
		}}
	webSrv.SyncAssistantsAfter(30 * time.Second)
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

	// The public door: loopback only, short timeouts, small bodies.
	publicDoor := web.NewPublicDoor(func() string {
		v := ""
		st.Read(func(s *store.State) {
			if s.Tunnel != nil {
				v = s.Tunnel.Check
			}
		})
		return v
	})
	publicDoor.Handle("/hooks/texts/telnyx", texter.TelnyxWebhook(func() string {
		key := ""
		st.Read(func(s *store.State) {
			if s.Texting != nil { // checked even while texting is off, so a STOP is never lost
				key = s.Texting.PublicKey
			}
		})
		return key
	}))
	toolSrv := &aitools.Server{
		State: st.Snapshot,
		Text: func(ctx context.Context, extID, text, reason string) error {
			s := st.Snapshot()
			if !s.TextingReady() || len(s.Texting.Numbers) == 0 {
				return errors.New("Texting isn't set up in SipDeck.")
			}
			return texter.ToPerson(ctx, extID, s.Texting.Numbers[0].Number, text, reason)
		},
		Alert: alertRouter.Raise,
		Ring:  spokenRinger(st, p, conv, cfg.SoundsDir),
		Calls: func(limit int) []calls.Record {
			recs, _ := history.Find(calls.Query{Direction: "in", Limit: limit}, nil)
			return recs
		},
		Texts: func(limit int) []texting.Message { return recentTexts(texter.Msgs, limit) },
		Audit: func(action, detail string) {
			auditLog.Add(audit.Entry{User: "AI tools", Action: action, Target: detail, Kind: "change", OK: action == "AI tool used"})
		},
		Loc: cfg.TimeZone,
	}
	for _, tool := range store.AssistantTools {
		publicDoor.Handle("/tools/"+tool, toolSrv.Handler(tool))
	}
	publicHTTP := &http.Server{Addr: cfg.PublicListenAddr, Handler: publicDoor, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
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
	go watchPublicAddress(ctx, st, p, log)
	go func() {
		log.Info("provisioning server listening", "addr", cfg.ProvListenAddr)
		errc <- provHTTP.ListenAndServe()
	}()
	go func() {
		log.Info("public door listening", "addr", cfg.PublicListenAddr)
		// Optional feature: a busy port must not take SipDeck down.
		if err := publicHTTP.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("public door stopped", "err", err)
		}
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
	publicHTTP.Shutdown(shCtx)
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
