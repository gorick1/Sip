package health

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Reader is read access to SipDeck's configuration (*store.Store).
type Reader interface{ Read(func(*store.State)) }

// AsteriskProbe: is SipDeck connected to Asterisk, and is config waiting?
func AsteriskProbe(st Reader, connected func() bool) Probe {
	return func(ctx context.Context) []Check {
		c := Check{ID: "asterisk", Group: "Phone system", Title: "Asterisk", Level: OK, Detail: "Connected and answering.",
			Alert: true, Grace: time.Minute}
		if !connected() {
			c.Level, c.Detail = Bad, "SipDeck can't reach Asterisk, so no calls can be made. Check that Asterisk is running and that the manager (AMI) password matches."
			c.Title = "Asterisk isn't answering"
		}
		out := []Check{c}
		var dirty bool
		var applied bool
		st.Read(func(s *store.State) { dirty, applied = s.Dirty, s.AppliedAt != nil })
		if dirty {
			out = append(out, Check{ID: "changes", Group: "Phone system", Title: "Changes waiting", Level: Info,
				Detail: "Some changes aren't live yet. Press Apply changes to make them live."})
		} else if applied {
			out = append(out, Check{ID: "changes", Group: "Phone system", Title: "Configuration", Level: OK,
				Detail: "Everything you changed is live."})
		}
		return out
	}
}

// TrunkProbe: is every registering trunk registered?
func TrunkProbe(st Reader, connected func() bool, regs func(ctx context.Context) (map[string]string, error)) Probe {
	return func(ctx context.Context) []Check {
		var trunks []store.Trunk
		st.Read(func(s *store.State) { trunks = append(trunks, s.Trunks...) })
		if len(trunks) == 0 {
			return []Check{{ID: "trunks", Group: "Connections", Title: "Outside line", Level: Off,
				Detail: "No phone line yet: you can only call between your own phones.", Fix: "trunks"}}
		}
		var r map[string]string
		var err error
		up := connected()
		if up {
			r, err = regs(ctx)
		}
		var out []Check
		for _, t := range trunks {
			c := Check{ID: "trunk-" + t.ID, Group: "Connections", Title: t.Name, Fix: "trunks", Alert: true, Grace: 2 * time.Minute}
			switch {
			case !t.Enabled:
				c.Level, c.Detail, c.Alert = Off, "Turned off.", false
			case !t.Register:
				c.Level, c.Detail, c.Alert = OK, "Ready (this trunk doesn't need to sign in).", false
			case !up || err != nil:
				c.Level, c.Detail, c.Alert = Warn, "Unknown while Asterisk isn't answering.", false
			case r["trunk-"+t.ID] == "Registered":
				c.Level, c.Detail = OK, "Signed in to "+t.Host+"."
			default:
				state := r["trunk-"+t.ID]
				if state == "" {
					state = "not signed in"
				}
				c.Level, c.Personal = Bad, true
				c.Title = t.Name + " isn't signed in"
				c.Detail = fmt.Sprintf("Asterisk reports “%s” for %s. Calls to and from this line won't work. Check the username and password, and that %s is reachable.",
					state, t.Host, t.Host)
			}
			out = append(out, c)
		}
		return out
	}
}

// PhoneProbe: are the adopted desk phones registered? A phone only alerts
// once it has been seen online, so a phone still in its box doesn't.
func PhoneProbe(st Reader, connected func() bool, registered func(ctx context.Context) (map[string]bool, error), alerts func() bool) Probe {
	var mu sync.Mutex
	seen := map[string]bool{}
	return func(ctx context.Context) []Check {
		var phones []store.Phone
		exts := map[string]store.Extension{}
		st.Read(func(s *store.State) {
			phones = append(phones, s.Phones...)
			for _, e := range s.Extensions {
				exts[e.ID] = e
			}
		})
		if len(phones) == 0 {
			return nil
		}
		var reg map[string]bool
		var err error
		up := connected()
		if up {
			reg, err = registered(ctx)
		}
		mu.Lock()
		defer mu.Unlock()
		var out []Check
		for _, p := range phones {
			e, ok := exts[p.ExtensionID]
			c := Check{ID: "phone-" + p.ID, Group: "Phones", Title: p.Name, Fix: "phones", Grace: 5 * time.Minute}
			switch {
			case !ok:
				c.Level, c.Detail = Off, "Not linked to an extension."
			case !up || err != nil:
				c.Level, c.Detail = Warn, "Unknown while Asterisk isn't answering."
			case reg[e.Number]:
				seen[p.ID] = true
				c.Level, c.Detail = OK, "Online as "+e.Number+" · "+e.Name+"."
			case seen[p.ID]:
				c.Level, c.Title = Warn, p.Name+" is offline"
				c.Detail = "It was online earlier. Check its power and network cable."
				c.Alert = alerts == nil || alerts()
				c.Personal = true
			default:
				c.Level = Warn
				c.Detail = "Hasn't signed in yet. Plug it in, or press Update now on the Desk phones page."
			}
			out = append(out, c)
		}
		return out
	}
}

// DiskProbe: free space where SipDeck keeps data, recordings and voicemail.
func DiskProbe(paths map[string]string) Probe {
	return func(ctx context.Context) []Check {
		var out []Check
		done := map[uint64]bool{}
		for label, p := range paths {
			var fs syscall.Statfs_t
			if p == "" || syscall.Statfs(p, &fs) != nil {
				continue
			}
			// One check per filesystem.
			id := uint64(fs.Fsid.X__val[0])<<32 | uint64(uint32(fs.Fsid.X__val[1]))
			if done[id] {
				continue
			}
			done[id] = true
			total := fs.Blocks * uint64(fs.Bsize)
			free := fs.Bavail * uint64(fs.Bsize)
			if total == 0 {
				continue
			}
			pct := float64(free) / float64(total) * 100
			c := Check{ID: "disk-" + label, Group: "Storage & backups", Title: "Disk space (" + label + ")", Level: OK, Alert: true,
				Detail: fmt.Sprintf("%s free of %s (%.0f%%).", Bytes(free), Bytes(total), pct)}
			switch {
			case free < 300<<20 || pct < 3:
				c.Level, c.Title = Bad, "Disk almost full ("+label+")"
				c.Detail += " Voicemail, recordings and backups will start failing. Delete old backups or media, or add space."
			case free < 2<<30 || pct < 10:
				c.Level, c.Title = Warn, "Disk getting full ("+label+")"
				c.Detail += " Consider deleting old backups or media."
			}
			out = append(out, c)
		}
		sortChecks(out)
		return out
	}
}

// BackupResult is what BackupProbe needs from the last backup run.
type BackupResult struct {
	Time  time.Time
	OK    bool
	Error string
}

// BackupProbe: did the nightly backup run, and work?
func BackupProbe(st Reader, last func() *BackupResult, now func() time.Time) Probe {
	return func(ctx context.Context) []Check {
		var on bool
		st.Read(func(s *store.State) { on = s.Backup.Enabled })
		c := Check{ID: "backup", Group: "Storage & backups", Title: "Nightly backup", Fix: "backups", Alert: true}
		r := last()
		switch {
		case !on:
			c.Level, c.Detail, c.Alert = Off, "Turned off. Turn it on so a broken disk doesn't cost you your setup.", false
		case r == nil:
			c.Level, c.Detail, c.Alert = Info, "On. The first backup runs tonight.", false
		case !r.OK:
			c.Level, c.Title = Bad, "Last backup failed"
			c.Detail = r.Error
		case now().Sub(r.Time) > 50*time.Hour:
			c.Level, c.Title = Warn, "No recent backup"
			c.Detail = "The last good backup was " + ago(now().Sub(r.Time)) + " ago."
		default:
			c.Level, c.Detail = OK, "Last backup "+ago(now().Sub(r.Time))+" ago."
		}
		return []Check{c}
	}
}

// CertProbe: the web certificate's expiry. SipDeck renews its own
// certificate; this catches one you supplied running out.
func CertProbe(path func() string, now func() time.Time) Probe {
	return func(ctx context.Context) []Check {
		p := path()
		if p == "" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil
		}
		crt, err := x509.ParseCertificate(blk.Bytes)
		if err != nil {
			return nil
		}
		left := crt.NotAfter.Sub(now())
		c := Check{ID: "cert", Group: "Services", Title: "Web certificate", Level: OK, Alert: true,
			Detail: "Valid for " + ago(left) + "."}
		switch {
		case left <= 0:
			c.Level, c.Title, c.Detail = Bad, "Web certificate expired", "Browsers will refuse to open SipDeck. Replace the certificate."
		case left < 14*24*time.Hour:
			c.Level, c.Title = Warn, "Web certificate expires soon"
			c.Detail = "It expires in " + ago(left) + "."
		}
		return []Check{c}
	}
}

// MailStatus is what MailProbe needs from the voicemail mailer.
type MailStatus struct {
	LastSent    *time.Time
	LastError   string
	LastErrorAt *time.Time
}

// MailProbe: is voicemail e-mail working?
func MailProbe(st Reader, status func() MailStatus) Probe {
	return func(ctx context.Context) []Check {
		var m store.MailSettings
		st.Read(func(s *store.State) { m = s.Mail })
		if !m.Enabled {
			return nil
		}
		s := status()
		c := Check{ID: "mail", Group: "Services", Title: "Voicemail e-mail", Level: OK, Fix: "settings", Alert: true,
			Detail: "Ready."}
		if s.LastSent != nil {
			c.Detail = "Last message sent " + ago(time.Since(*s.LastSent)) + " ago."
		}
		if s.LastError != "" && s.LastErrorAt != nil && (s.LastSent == nil || s.LastErrorAt.After(*s.LastSent)) {
			c.Level, c.Title, c.Detail = Warn, "Voicemail e-mail is failing", s.LastError
		}
		return []Check{c}
	}
}

// Service is a server SipDeck talks to over TCP.
type Service struct {
	ID, Title, Fix string
	Addr           func() string // host:port, "" = not set up
	Why            string        // what stops working when it's down
}

// ServiceProbe: can SipDeck reach each server?
func ServiceProbe(svcs []Service, dial func(ctx context.Context, addr string) error) Probe {
	if dial == nil {
		dial = func(ctx context.Context, addr string) error {
			c, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp", addr)
			if err == nil {
				c.Close()
			}
			return err
		}
	}
	return func(ctx context.Context) []Check {
		out := make([]Check, len(svcs))
		var wg sync.WaitGroup
		for i, s := range svcs {
			addr := s.Addr()
			if addr == "" {
				out[i] = Check{ID: s.ID, Group: "Services", Title: s.Title, Level: Off, Detail: "Not set up.", Fix: s.Fix}
				continue
			}
			wg.Add(1)
			go func(i int, s Service, addr string) {
				defer wg.Done()
				c := Check{ID: s.ID, Group: "Services", Title: s.Title, Level: OK, Detail: "Reachable at " + addr + ".", Fix: s.Fix,
					Alert: true, Grace: 3 * time.Minute}
				if err := dial(ctx, addr); err != nil {
					c.Level, c.Title = Warn, s.Title+" is unreachable"
					c.Detail = "Can't reach " + addr + ". " + s.Why
				}
				out[i] = c
			}(i, s, addr)
		}
		wg.Wait()
		var keep []Check
		for _, c := range out {
			if c.ID != "" {
				keep = append(keep, c)
			}
		}
		return keep
	}
}

// Bytes formats a size the way people read it.
func Bytes(n uint64) string {
	const u = 1024
	switch {
	case n >= u*u*u*u:
		return fmt.Sprintf("%.1f TB", float64(n)/(u*u*u*u))
	case n >= u*u*u:
		return fmt.Sprintf("%.1f GB", float64(n)/(u*u*u))
	case n >= u*u:
		return fmt.Sprintf("%.0f MB", float64(n)/(u*u))
	}
	return fmt.Sprintf("%d KB", n/u)
}

func ago(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < 2*time.Minute:
		return "a minute"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// MusicProbe: are SipDeck's Music Assistant players connected?
// players returns how many players run and how many are connected.
func MusicProbe(st Reader, players func() (total, connected int)) Probe {
	return func(ctx context.Context) []Check {
		var m store.MusicSettings
		st.Read(func(s *store.State) { m = s.Music })
		c := Check{ID: "music", Group: "Services", Title: "Music Assistant", Fix: "music"}
		if !m.Enabled {
			c.Level, c.Detail = Off, "Not set up."
			return []Check{c}
		}
		total, up := players()
		c.Alert, c.Grace = true, 3*time.Minute
		switch {
		case total == 0:
			c.Level, c.Detail = OK, "On. Add a speaker or a Music Assistant hold-music playlist to use it."
		case up == 0:
			c.Level, c.Title = Warn, "Music Assistant is unreachable"
			c.Detail = "No player is connected, so speakers stay quiet and hold music uses the backup files."
		case up < total:
			c.Level, c.Detail = Warn, fmt.Sprintf("%d of %d players connected.", up, total)
		default:
			c.Level, c.Detail = OK, fmt.Sprintf("%d player%s connected.", total, map[bool]string{true: "", false: "s"}[total == 1])
		}
		return []Check{c}
	}
}

// TunnelProbe: is the internet tunnel (for texts and AI tools) connected?
// state is the runner's state: "connected", "starting", "not_connected",
// "missing" or "off". Nothing is shown unless the tunnel is turned on.
func TunnelProbe(st Reader, state func() string) Probe {
	return func(ctx context.Context) []Check {
		var on bool
		st.Read(func(s *store.State) { on = s.Tunnel != nil && s.Tunnel.Enabled })
		if !on {
			return nil
		}
		c := Check{ID: "tunnel", Group: "Connections", Title: "Internet connection for texts and AI tools", Fix: "connections",
			Alert: true, Grace: 2 * time.Minute}
		switch state() {
		case "connected":
			c.Level, c.Detail = OK, "Connected through your Cloudflare Tunnel."
		case "starting":
			c.Level, c.Detail, c.Alert = Info, "Connecting.", false
		case "missing":
			c.Level, c.Title = Warn, "The internet connection for texts and AI tools is down."
			c.Detail = "cloudflared isn't installed on this computer, so texts and AI tools can't reach SipDeck."
		default:
			c.Level, c.Title = Warn, "The internet connection for texts and AI tools is down."
			c.Detail = "SipDeck can't reach Cloudflare through the tunnel, so texts and AI tools can't reach SipDeck. Calls are not affected."
		}
		return []Check{c}
	}
}

// TextingProbe: can SipDeck read its saved texts? If not, texting is paused
// (nothing is sent) so nobody who said STOP gets a text by mistake.
func TextingProbe(st Reader, damaged func() string) Probe {
	return func(ctx context.Context) []Check {
		var on, enabled bool
		st.Read(func(s *store.State) {
			on = s.Texting != nil && (s.Texting.Enabled || s.Texting.PublicKey != "")
			enabled = s.Texting != nil && s.Texting.Enabled
		})
		if !on {
			return nil
		}
		if d := damaged(); d != "" {
			return []Check{{ID: "texting", Group: "Connections", Title: "Texting is paused", Level: Bad, Detail: d, Fix: "connections", Alert: true}}
		}
		if !enabled {
			return nil
		}
		return []Check{{ID: "texting", Group: "Connections", Title: "Texting", Level: OK, Detail: "Saved texts are readable."}}
	}
}
