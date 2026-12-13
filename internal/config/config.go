// Package config loads SipDeck's runtime settings from environment variables.
// Everything has a safe default; secrets are never given defaults.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DataDir        string // state.json, media, certs
	AsteriskDir    string // where sipdeck_*.conf are written
	SoundsDir      string // where converted audio is placed for Asterisk
	VoicemailDir   string // Asterisk voicemail spool (…/voicemail/sipdeck)
	ListenAddr     string // admin UI
	TLSCert        string
	TLSKey         string
	DisableTLS     bool // only for running behind a TLS reverse proxy on localhost
	ProvListenAddr string
	ProvAllowCIDRs []netip.Prefix
	AMIAddr        string
	AMIUser        string
	AMISecret      string
	AGIListenAddr  string
	DoorAudioAddr  string // AudioSocket server for doorbell calls (loopback)
	MusicAudioAddr string // AudioSocket server for Music Assistant speakers (loopback)
	MusicHoldAddr  string // hold-music hub moh-stream reads from (loopback)
	FFmpegPath     string
	MaxUploadBytes int64
	TimeZone       *time.Location
	PBXHost        string         // address phones should register to
	TrustedProxy   bool           // honour X-Forwarded-For from 127.0.0.1 only
	AdminAllow     []netip.Prefix // client networks allowed to reach the admin UI
	UpdateRepo     string         // GitHub owner/name with signed releases
	UpdateAPI      string         // GitHub API base (for tests or a mirror)
	UpdateMode     string         // systemd (root helper installs) | manual

	// PublicListenAddr is the public door: the only thing a Cloudflare
	// Tunnel may be pointed at. Loopback only.
	PublicListenAddr string
	// CloudflaredPath is the cloudflared program; TunnelCheckURL replaces
	// https://<hostname> when SipDeck checks its own tunnel (for tests).
	CloudflaredPath string
	TunnelCheckURL  string
	// TelnyxURL replaces https://api.telnyx.com (tests only).
	TelnyxURL string
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func Load() (*Config, error) {
	c := &Config{
		DataDir:        env("SIPDECK_DATA_DIR", "/var/lib/sipdeck"),
		AsteriskDir:    env("SIPDECK_ASTERISK_DIR", "/etc/asterisk"),
		SoundsDir:      env("SIPDECK_SOUNDS_DIR", "/var/lib/asterisk/sounds/sipdeck"),
		VoicemailDir:   env("SIPDECK_VOICEMAIL_DIR", "/var/spool/asterisk/voicemail/sipdeck"),
		ListenAddr:     env("SIPDECK_LISTEN", ":8443"),
		TLSCert:        env("SIPDECK_TLS_CERT", ""),
		TLSKey:         env("SIPDECK_TLS_KEY", ""),
		DisableTLS:     env("SIPDECK_DISABLE_TLS", "") == "1",
		ProvListenAddr: env("SIPDECK_PROV_LISTEN", ":8088"),
		AMIAddr:        env("SIPDECK_AMI_ADDR", "127.0.0.1:5038"),
		AMIUser:        env("SIPDECK_AMI_USER", "sipdeck"),
		AMISecret:      env("SIPDECK_AMI_SECRET", ""),
		AGIListenAddr:  env("SIPDECK_AGI_LISTEN", "127.0.0.1:4573"),
		DoorAudioAddr:  env("SIPDECK_DOOR_AUDIO_LISTEN", "127.0.0.1:4574"),
		MusicAudioAddr: env("SIPDECK_MUSIC_AUDIO_LISTEN", "127.0.0.1:4575"),
		MusicHoldAddr:  env("SIPDECK_MUSIC_HOLD_LISTEN", "127.0.0.1:4576"),
		FFmpegPath:     env("SIPDECK_FFMPEG", "ffmpeg"),
		PBXHost:        env("SIPDECK_PBX_HOST", ""),
		TrustedProxy:   env("SIPDECK_TRUSTED_PROXY", "") == "1",
		UpdateRepo:     env("SIPDECK_UPDATE_REPO", "gorick1/Sip"),
		UpdateAPI:      env("SIPDECK_UPDATE_API", "https://api.github.com"),
		UpdateMode:     env("SIPDECK_UPDATE_MODE", ""),
	}
	c.PublicListenAddr = env("SIPDECK_PUBLIC_LISTEN", "127.0.0.1:8099")
	c.CloudflaredPath = env("SIPDECK_CLOUDFLARED", "cloudflared")
	c.TunnelCheckURL = env("SIPDECK_TUNNEL_CHECK_URL", "")
	c.TelnyxURL = env("SIPDECK_TELNYX_URL", "")
	if sf := env("SIPDECK_AMI_SECRET_FILE", ""); sf != "" {
		b, err := os.ReadFile(filepath.Clean(sf))
		if err != nil {
			return nil, fmt.Errorf("read AMI secret file: %w", err)
		}
		c.AMISecret = strings.TrimSpace(string(b))
	}
	// Admin UI is LAN/VPN-only unless told otherwise. 100.64.0.0/10 covers
	// Tailscale; fd00::/8 and fe80::/10 are local IPv6.
	allow := env("SIPDECK_ADMIN_ALLOW", "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,fd00::/8,fe80::/10")
	for _, part := range strings.Split(allow, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "any" {
			c.AdminAllow = append(c.AdminAllow, netip.MustParsePrefix("0.0.0.0/0"), netip.MustParsePrefix("::/0"))
			continue
		}
		pfx, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("SIPDECK_ADMIN_ALLOW: bad network %q", part)
		}
		c.AdminAllow = append(c.AdminAllow, pfx.Masked())
	}
	mb, err := strconv.Atoi(env("SIPDECK_MAX_UPLOAD_MB", "50"))
	if err != nil || mb < 1 || mb > 500 {
		return nil, fmt.Errorf("SIPDECK_MAX_UPLOAD_MB must be 1..500")
	}
	c.MaxUploadBytes = int64(mb) << 20

	tz, err := time.LoadLocation(env("SIPDECK_TZ", "Local"))
	if err != nil {
		return nil, fmt.Errorf("SIPDECK_TZ: %w", err)
	}
	c.TimeZone = tz

	cidrs := env("SIPDECK_PROV_ALLOW", "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7,127.0.0.0/8,::1/128")
	for _, s := range strings.Split(cidrs, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("SIPDECK_PROV_ALLOW: %w", err)
		}
		c.ProvAllowCIDRs = append(c.ProvAllowCIDRs, p.Masked())
	}

	// AGI must never be exposed beyond loopback: it has no authentication.
	host, _, err := splitHost(c.AGIListenAddr)
	if err != nil {
		return nil, fmt.Errorf("SIPDECK_AGI_LISTEN: %w", err)
	}
	if ip, err := netip.ParseAddr(host); err != nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("SIPDECK_AGI_LISTEN must be a loopback address")
	}
	// The doorbell audio socket carries live call audio and has no
	// authentication either.
	host, _, err = splitHost(c.DoorAudioAddr)
	if err != nil {
		return nil, fmt.Errorf("SIPDECK_DOOR_AUDIO_LISTEN: %w", err)
	}
	if ip, err := netip.ParseAddr(host); err != nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("SIPDECK_DOOR_AUDIO_LISTEN must be a loopback address")
	}
	// The public door is reached only by the tunnel program on this machine.
	host, _, err = splitHost(c.PublicListenAddr)
	if err != nil {
		return nil, fmt.Errorf("SIPDECK_PUBLIC_LISTEN: %w", err)
	}
	if ip, err := netip.ParseAddr(host); err != nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("SIPDECK_PUBLIC_LISTEN must be a loopback address")
	}
	// The Telnyx address override is for tests: the API key is sent there, so
	// it must be https or on this computer.
	if c.TelnyxURL != "" {
		u, err := url.Parse(c.TelnyxURL)
		ok := err == nil && u.Host != "" && (u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "localhost" || isLoopback(u.Hostname()))))
		if !ok {
			return nil, fmt.Errorf("SIPDECK_TELNYX_URL must be an https address, or an http address on this computer")
		}
	}
	for name, addr := range map[string]string{"SIPDECK_MUSIC_AUDIO_LISTEN": c.MusicAudioAddr, "SIPDECK_MUSIC_HOLD_LISTEN": c.MusicHoldAddr} {
		host, _, err = splitHost(addr)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if ip, err := netip.ParseAddr(host); err != nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("%s must be a loopback address", name)
		}
	}
	if c.DisableTLS {
		h, _, err := splitHost(c.ListenAddr)
		if err != nil {
			return nil, err
		}
		if ip, err := netip.ParseAddr(h); err != nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("SIPDECK_DISABLE_TLS=1 requires SIPDECK_LISTEN on a loopback address (use a TLS reverse proxy)")
		}
	}
	return c, nil
}

func splitHost(addr string) (string, string, error) {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return "", "", fmt.Errorf("address %q needs host:port", addr)
	}
	return strings.Trim(addr[:i], "[]"), addr[i+1:], nil
}

func isLoopback(h string) bool {
	ip, err := netip.ParseAddr(h)
	return err == nil && ip.IsLoopback()
}
