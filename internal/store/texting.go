package store

import (
	"encoding/base64"
	"regexp"
	"strings"
)

// Texting is the settings for texts to and from the house numbers.
type Texting struct {
	Enabled  bool   `json:"enabled"`
	Provider string `json:"provider"` // "telnyx"
	// APIKey is the phone company's key. A secret: masked in every API
	// answer and kept only while texting is on.
	APIKey string `json:"api_key"`
	// PublicKey is Telnyx's webhook public key (base64, 32 bytes). It isn't
	// secret, but it is kept and masked like one.
	PublicKey string       `json:"public_key"`
	Numbers   []TextNumber `json:"numbers"`
}

// TextNumber is a house number that gets texts.
type TextNumber struct {
	Number  string   `json:"number"` // E.164
	Name    string   `json:"name"`
	Forward []string `json:"forward"` // extension ids who get incoming texts on their cell
}

var (
	reE164      = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
	reTextLabel = regexp.MustCompile(`^[A-Za-z0-9 ._'&-]{0,40}$`)
)

// ValidE164 reports whether n is a number in international form.
func ValidE164(n string) bool { return reE164.MatchString(n) }

// NormalizeNumber turns what a person typed into E.164. Ten digits, or
// eleven starting with 1, are North American numbers.
func NormalizeNumber(s string) (string, bool) {
	s = strings.TrimSpace(s)
	plus := strings.HasPrefix(s, "+")
	var d strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			d.WriteRune(r)
		case r == '+' || r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return "", false
		}
	}
	digits := d.String()
	var out string
	switch {
	case plus:
		out = "+" + digits
	case len(digits) == 10:
		out = "+1" + digits
	case len(digits) == 11 && digits[0] == '1':
		out = "+" + digits
	default:
		return "", false
	}
	return out, reE164.MatchString(out)
}

// TextingReady says whether texting is on.
func (s *State) TextingReady() bool { return s.Texting != nil && s.Texting.Enabled }

func (s *State) validateTexting(v *verr, ids map[string]string) {
	t := s.Texting
	if t == nil {
		return
	}
	v.check(t.Provider == "" || t.Provider == "telnyx", "texting provider %q isn't supported", t.Provider)
	v.check(t.APIKey == "" || reAPIKey.MatchString(t.APIKey), "The Telnyx key has unexpected characters. Copy the whole key, with no spaces.")
	if t.PublicKey != "" {
		b, err := base64.StdEncoding.DecodeString(t.PublicKey)
		v.check(err == nil && len(b) == 32, "The Telnyx public key doesn't look right. Copy the whole key from Keys & credentials.")
	}
	if t.Enabled {
		v.check(t.APIKey != "", "Texting needs the Telnyx API key.")
		v.check(t.PublicKey != "", "Texting needs the Telnyx public key.")
		v.check(s.Tunnel != nil && s.Tunnel.Enabled && s.Tunnel.Hostname != "", "Texting needs Reach from the internet. Set that up first, or turn texting off.")
	}
	v.check(len(t.Numbers) <= 10, "Texting takes up to 10 numbers.")
	seen := map[string]bool{}
	for _, n := range t.Numbers {
		v.check(reE164.MatchString(n.Number), "The texting number %q doesn't look right.", n.Number)
		v.check(!seen[n.Number], "The number %s is listed twice.", n.Number)
		seen[n.Number] = true
		v.check(reTextLabel.MatchString(n.Name), "The name for %s has characters that aren't allowed.", n.Number)
		for _, f := range n.Forward {
			v.check(ids[f] == "extension", "A person to forward texts to is missing or about to be removed.")
		}
	}
}
