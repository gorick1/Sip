package phones

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

var reMAC = regexp.MustCompile(`(?i)\b([0-9a-f]{2}([:-]?)){5}[0-9a-f]{2}\b`)

// macFromValues finds the phone's own MAC among its settings.
func macFromValues(v map[string]string) string {
	for _, k := range []string{"static.network.mac", "static.network.mac_address", "network.mac", "mac", "MAC"} {
		if m := reMAC.FindString(v[k]); m != "" {
			return strings.ToLower(strings.NewReplacer(":", "", "-", "").Replace(m))
		}
	}
	return ""
}

// PhoneMAC reads the phone's MAC from its settings, if it reports one.
func (d *yealinkDriver) PhoneMAC(ctx context.Context) (string, error) {
	v, err := d.Read(ctx)
	if err != nil {
		return "", err
	}
	if m := macFromValues(v); m != "" {
		return m, nil
	}
	return "", fmt.Errorf("%w: the phone doesn't say its MAC address", ErrUnexpected)
}
