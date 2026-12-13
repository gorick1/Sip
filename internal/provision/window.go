package provision

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// SetupWindowLength is how long a phone may fetch its settings file without
// a password after Set up is pressed.
const SetupWindowLength = 15 * time.Minute

// OpenWindow opens a 15-minute setup window for the phone with this MAC,
// found at ip, replacing any earlier one. The phone gets its own settings-file
// login if it has none. Call it inside Store.Update.
func OpenWindow(st *store.State, mac, ip string, now time.Time) {
	mac = store.NormalizeMAC(mac)
	if mac == "" {
		return
	}
	kept := st.SetupWindows[:0]
	for _, w := range st.SetupWindows {
		if w.MAC != mac && now.Before(w.Until) {
			kept = append(kept, w)
		}
	}
	st.SetupWindows = append(kept, store.SetupWindow{MAC: mac, IP: ip, Until: now.Add(SetupWindowLength)})
	EnsureLogin(st, mac)
}

// CloseWindow ends a phone's setup window. Call it inside Store.Update.
func CloseWindow(st *store.State, mac string) {
	kept := st.SetupWindows[:0]
	for _, w := range st.SetupWindows {
		if w.MAC != mac {
			kept = append(kept, w)
		}
	}
	st.SetupWindows = kept
}

// EnsureLogin gives the phone its own settings-file login if it has none. Call
// it inside Store.Update.
func EnsureLogin(st *store.State, mac string) {
	for i := range st.Phones {
		p := &st.Phones[i]
		if p.MAC != mac {
			continue
		}
		if p.FileUser == "" || p.FilePass == "" {
			b := make([]byte, 4)
			if _, err := rand.Read(b); err != nil {
				panic(err)
			}
			p.FileUser, p.FilePass, p.FileUsed, p.FileAuthOK = "p"+hex.EncodeToString(b), store.RandomString(24), false, false
		}
	}
}

// WindowOpen reports whether a setup window for mac is open at now.
func WindowOpen(st *store.State, mac string, now time.Time) bool {
	_, ok := window(st, mac, now)
	return ok
}

func window(st *store.State, mac string, now time.Time) (store.SetupWindow, bool) {
	for _, w := range st.SetupWindows {
		if w.MAC == mac && now.Before(w.Until) {
			return w, true
		}
	}
	return store.SetupWindow{}, false
}

// allMoved reports whether every phone has moved to its own login (and there
// is at least one), so the shared password has nothing left to open for a
// request that can't be placed.
func allMoved(st *store.State) bool {
	if len(st.Phones) == 0 {
		return false
	}
	for _, p := range st.Phones {
		if !p.FileUsed {
			return false
		}
	}
	return true
}

func ownLogin(p store.Phone, u, pw string) bool {
	if p.FileUser == "" || p.FilePass == "" {
		return false
	}
	a := subtle.ConstantTimeCompare([]byte(u), []byte(p.FileUser))
	b := subtle.ConstantTimeCompare([]byte(pw), []byte(p.FilePass))
	return a&b == 1
}

// access is how a request to the settings server was let in.
type access int

const (
	accessDenied access = iota
	accessShared
	accessOwn
	accessWindow
)

// decide judges one request. mac is the phone the request is about (from the
// path, or from the requester's address for files without one; empty when
// unknown). fileKind is true for the phone's settings file itself, the only
// thing a setup window opens. lookup maps an IP to a MAC through ARP.
func decide(st *store.State, creds store.Provisioning, u, pw string, hasAuth bool, ip, mac string, fileKind bool, now time.Time, lookup func(string) string) access {
	var ph *store.Phone
	for i := range st.Phones {
		if mac != "" && st.Phones[i].MAC == mac {
			ph = &st.Phones[i]
		}
	}
	if hasAuth {
		if ph != nil && ownLogin(*ph, u, pw) {
			return accessOwn
		}
		if creds.Username != "" && creds.Password != "" &&
			subtle.ConstantTimeCompare([]byte(u), []byte(creds.Username)) == 1 &&
			subtle.ConstantTimeCompare([]byte(pw), []byte(creds.Password)) == 1 &&
			!(ph != nil && ph.FileUsed) && !(mac == "" && allMoved(st)) {
			return accessShared
		}
	}
	// A phone that arrives without a password gets its file only inside its
	// setup window, and only from where it was found (or an address ARP ties
	// to its MAC).
	if fileKind && ph != nil && (ph.Vendor == "yealink" || ph.Vendor == "grandstream") {
		if w, ok := window(st, mac, now); ok && (w.IP == ip || store.NormalizeMAC(lookup(ip)) == mac) {
			return accessWindow
		}
	}
	return accessDenied
}
