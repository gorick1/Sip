package phones

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Grandstream GAC2500 and similar: the /manager API. Signing in and
// identifying work. Reading and writing settings is not solved, so everything
// else refuses rather than guess at setting numbers.
type gacDriver struct{ w *web }

func newGAC(base string) *gacDriver { return &gacDriver{w: newWeb(base, driverTimeout)} }

func (d *gacDriver) Caps() Caps { return Caps{SignIn: true} }

func parseManager(s string) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}

func (d *gacDriver) Identify(ctx context.Context) (Info, error) {
	r, err := d.w.get(ctx, "/manager?action=product")
	if err != nil {
		return Info{}, err
	}
	p := parseManager(r.body)["Product"]
	if r.status != 200 || p == "" {
		return Info{}, fmt.Errorf("%w: not a Grandstream conference phone", ErrUnexpected)
	}
	return Info{Vendor: "grandstream", Model: p}, nil
}

func nowMS() string { return strconv.FormatInt(time.Now().UnixMilli(), 10) }

// SignIn gets a fresh nonce (not a sign-in attempt) and then makes one login.
func (d *gacDriver) SignIn(ctx context.Context, user, pass string) error {
	r, err := d.w.get(ctx, "/manager?action=loginrealm&time="+nowMS())
	if err != nil {
		return err
	}
	realm := strings.TrimSpace(r.body)
	if r.status != 200 || realm == "" || strings.Contains(realm, "=") || len(realm) > 128 {
		return fmt.Errorf("%w: the phone gave no sign-in challenge", ErrUnexpected)
	}
	sum := sha256.Sum256([]byte(user + ":" + realm + ":" + pass))
	q := url.Values{"action": {"login"}, "Username": {user}, "Secret": {hex.EncodeToString(sum[:])}, "t": {"sha"}, "time": {nowMS()}}
	// The one and only sign-in request.
	lr, err := d.w.get(ctx, "/manager?"+q.Encode())
	if err != nil {
		return err
	}
	p := parseManager(lr.body)
	if strings.EqualFold(p["Response"], "success") {
		return nil
	}
	if strings.Contains(strings.ToLower(p["Message"]), "lock") {
		return ErrLocked
	}
	if strings.EqualFold(p["Response"], "error") {
		return ErrBadPassword
	}
	return fmt.Errorf("%w: the sign-in answer wasn't recognised", ErrUnexpected)
}

func (d *gacDriver) Read(context.Context) (map[string]string, error) { return nil, errNotSupported }
func (d *gacDriver) PointAt(context.Context, Target) error           { return errNotSupported }
func (d *gacDriver) Restart(context.Context) error                   { return errNotSupported }
func (d *gacDriver) Write(context.Context, map[string]string) error  { return errNotSupported }
func (d *gacDriver) Buttons(context.Context) ([]Button, error)       { return nil, errNotSupported }
