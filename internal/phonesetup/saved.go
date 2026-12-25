package phonesetup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Saved is a phone's settings as they were before SipDeck changed anything.
// It holds passwords, so it is kept 0600, never shown in full, never logged,
// and goes into encrypted backups only.
type Saved struct {
	MAC     string            `json:"mac"`
	Vendor  string            `json:"vendor"`
	Model   string            `json:"model,omitempty"`
	SavedAt time.Time         `json:"saved_at"`
	Values  map[string]string `json:"values"`
}

// SavedPath is where a phone's saved settings live under the data folder.
func SavedPath(dir, mac string) string { return filepath.Join(dir, "phone-saved", mac+".json") }

// hasData reports whether a read returned at least one non-blank value. A
// phone that isn't really signed in answers with blanks, and that must never
// be kept as "the phone's old settings".
func hasData(values map[string]string) bool {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// saveOriginal keeps the first copy of a phone's settings. A later setup of
// the same phone must not overwrite it, because by then the phone may already
// point at SipDeck.
func saveOriginal(dir string, s Saved) error {
	if old, err := loadSaved(dir, s.MAC); err == nil && hasData(old.Values) {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(dir, "phone-saved"), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(SavedPath(dir, s.MAC), b, 0o600)
}

// ErrNoSavedCopy means nothing was saved for this phone.
var ErrNoSavedCopy = errors.New("SipDeck doesn't have a saved copy of this phone's settings")

func loadSaved(dir, mac string) (Saved, error) {
	b, err := os.ReadFile(SavedPath(dir, mac))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Saved{}, ErrNoSavedCopy
		}
		return Saved{}, err
	}
	var s Saved
	if err := json.Unmarshal(b, &s); err != nil || !hasData(s.Values) {
		return Saved{}, ErrNoSavedCopy
	}
	return s, nil
}

// linePasswordKey is the phone's own name for the password of its first phone line.
func linePasswordKey(vendor string) string {
	switch vendor {
	case "yealink":
		return "account.1.password"
	case "grandstream":
		return "P34"
	case "poly":
		return "reg.1.auth.password"
	}
	return ""
}

// maskedValue is blank or only stars or bullets: a phone that hides its
// passwords in what it gives back.
func maskedValue(v string) bool { return strings.Trim(strings.TrimSpace(v), "*•") == "" }

// HasLinePassword reports whether the saved copy can restore the phone line
// by itself. Phones leave their line password out of what they export.
func (s Saved) HasLinePassword() bool {
	k := linePasswordKey(s.Vendor)
	// A Grandstream that says its line has no user has no line to restore, as
	// after a factory reset.
	if user, ok := s.Values["P35"]; ok && s.Vendor == "grandstream" && strings.TrimSpace(user) == "" {
		return true
	}
	return k == "" || !maskedValue(s.Values[k])
}

// saveLinePassword puts the phone line's password into the saved copy.
func saveLinePassword(dir, mac, pw string) error {
	s, err := loadSaved(dir, mac)
	if err != nil {
		return err
	}
	k := linePasswordKey(s.Vendor)
	if k == "" {
		return nil
	}
	s.Values[k] = pw
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return store.WriteFileAtomic(SavedPath(dir, mac), b, 0o600)
}
