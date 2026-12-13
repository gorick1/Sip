package main

import (
	"context"
	"log/slog"
	"net"
	"net/netip"
	"time"

	"github.com/gorick1/Sip/internal/pbx"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/stun"
)

// watchPublicAddress keeps Settings.DetectedAddress up to date, so phone
// companies are told the house's internet address for a call's sound. It only
// asks while an outside line is on and the person hasn't typed an address in.
// A change is applied at once unless the person has unapplied edits: those
// wait for their own Apply, which then picks the new address up too.
func watchPublicAddress(ctx context.Context, st *store.Store, p *pbx.PBX, log *slog.Logger) {
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		timer.Reset(10 * time.Minute)
		var need bool
		var have string
		st.Read(func(s *store.State) {
			have = s.Settings.DetectedAddress
			if s.Settings.ExternalAddress != "" {
				return
			}
			for _, t := range s.Trunks {
				if t.Enabled && outside(t.Host) {
					need = true
				}
			}
		})
		if !need {
			continue
		}
		a, err := stun.PublicAddr(ctx, stun.Servers)
		if err != nil {
			log.Debug("public address check failed", "err", err)
			continue
		}
		if a.String() == have {
			continue
		}
		dirty := false
		if err := st.Update(false, func(s *store.State) error {
			s.Settings.DetectedAddress = a.String()
			dirty = s.Dirty
			return nil
		}); err != nil {
			log.Warn("could not save the public address", "err", err)
			continue
		}
		log.Info("internet address found; phone companies will send call sound there", "address", a.String(), "was", have)
		if dirty {
			continue
		}
		actx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if _, err := p.Apply(actx); err != nil {
			log.Warn("could not apply the new public address", "err", err)
		}
		cancel()
	}
}

// outside reports whether a line's host is on the internet rather than in
// the house (a name, or an IP that isn't private).
func outside(host string) bool {
	if host == "" {
		return false
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return stun.Public(a)
	}
	return net.ParseIP(host) == nil && host != "localhost"
}
