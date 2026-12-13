package telnyxline

import (
	"context"
	"fmt"
	"strings"
)

const (
	lower = "abcdefghijklmnopqrstuvwxyz0123456789"
	alnum = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

// NewCredentials makes the line's own user name ("sipdeck" and 10 random
// lower-case letters and digits) and a random 32-character password.
func NewCredentials() (user, password string) {
	return "sipdeck" + randString(10, lower), randString(32, alnum)
}

// PrettyNumber shows +15551234567 as "555 123 4567" (+1 dropped), or the digits
// of any other number. Names in SipDeck can't hold a "+".
func PrettyNumber(e164 string) string {
	d := strings.TrimPrefix(strings.TrimSpace(e164), "+")
	if len(d) == 11 && d[0] == '1' {
		d = d[1:]
	}
	if len(d) == 10 {
		return d[:3] + " " + d[3:6] + " " + d[6:]
	}
	return d
}

// ShowNumber is how a number reads to a person: "+1 555 123 4567".
func ShowNumber(e164 string) string {
	d := strings.TrimPrefix(strings.TrimSpace(e164), "+")
	if len(d) == 11 && d[0] == '1' {
		return "+1 " + d[1:4] + " " + d[4:7] + " " + d[7:]
	}
	return e164
}

// ConnectionName picks the name for a new connection: "SipDeck", or "SipDeck 2"
// (then 3 and so on) when a connection that isn't ours already has it.
func ConnectionName(ctx context.Context, c *Client) (string, error) {
	for i := 1; i <= 20; i++ {
		name := "SipDeck"
		if i > 1 {
			name = fmt.Sprintf("SipDeck %d", i)
		}
		taken, err := c.ConnectionNameTaken(ctx, name)
		if err != nil {
			return "", err
		}
		if !taken {
			return name, nil
		}
	}
	return "", fmt.Errorf("Telnyx already has many connections called SipDeck")
}
