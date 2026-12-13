package telnyxline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Client talks to the parts of Telnyx's API SipDeck uses, with whatever
// sign-in the person is holding. It never stores anything.
type Client struct {
	BaseURL string
	HTTP    *http.Client
	// token gives the current bearer credential; scrub removes credentials
	// from text that might be shown or logged.
	token func(ctx context.Context) (string, error)
	scrub func(string) string
}

func (c *Client) hc() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return plain
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (c *Client) clean(s string) string {
	if c.scrub != nil {
		return c.scrub(s)
	}
	return s
}

func (c *Client) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	tok, err := c.token(ctx)
	if err != nil {
		return 0, nil, err
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseOf(c.BaseURL)+path, rd)
	if err != nil {
		return 0, nil, errors.New("the Telnyx address isn't valid")
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc().Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 0, nil, errors.New("Telnyx didn't answer in time")
		}
		return 0, nil, errors.New("couldn't reach Telnyx")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, nil
}

// ErrUnauthorized is Telnyx refusing the sign-in (it ended or was revoked).
var ErrUnauthorized = errors.New("Telnyx didn't accept the sign-in")

// apiError makes plain words out of a failed answer.
func (c *Client) apiError(code int, b []byte) error {
	switch code {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return errors.New("Telnyx says this sign-in isn't allowed to do that")
	case http.StatusNotFound:
		return errNotFound
	case http.StatusTooManyRequests:
		return errors.New("Telnyx says too many requests, try again soon")
	}
	var e struct {
		Errors []struct {
			Detail string `json:"detail"`
			Title  string `json:"title"`
		} `json:"errors"`
	}
	if json.Unmarshal(b, &e) == nil && len(e.Errors) > 0 {
		d := e.Errors[0].Detail
		if d == "" {
			d = e.Errors[0].Title
		}
		if d != "" {
			return fmt.Errorf("Telnyx said: %s", c.clean(clip(d, 200)))
		}
	}
	return fmt.Errorf("Telnyx answered with an error (%d)", code)
}

var errNotFound = errors.New("Telnyx doesn't know that")

// IsNotFound reports Telnyx saying a thing doesn't exist.
func IsNotFound(err error) bool { return errors.Is(err, errNotFound) }

// get reads JSON from a path.
func (c *Client) get(ctx context.Context, path string, out any) error {
	code, b, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if code/100 != 2 {
		return c.apiError(code, b)
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return errors.New("Telnyx's answer wasn't what SipDeck expected")
	}
	return nil
}

// check asks for one phone number, which proves the credential works.
func (c *Client) check(ctx context.Context) error {
	return c.get(ctx, "/v2/phone_numbers?page[size]=1", nil)
}

// Number is one of the person's phone numbers at Telnyx.
type Number struct {
	ID             string `json:"id"`
	E164           string `json:"e164"`
	ConnectionID   string `json:"connection_id"`
	ConnectionName string `json:"connection_name"`
	// EmergencySet is true when the number has a 911 address.
	EmergencySet bool `json:"emergency_set"`
}

// Profile is an outbound voice profile (what lets a connection call out).
type Profile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type pageMeta struct {
	Total int `json:"total_pages"`
}

// Numbers lists the account's phone numbers: pages of 250, at most 4.
func (c *Client) Numbers(ctx context.Context) ([]Number, error) {
	var out []Number
	for page := 1; page <= 4; page++ {
		var r struct {
			Data []struct {
				ID                 string  `json:"id"`
				PhoneNumber        string  `json:"phone_number"`
				ConnectionID       *string `json:"connection_id"`
				ConnectionName     string  `json:"connection_name"`
				EmergencyEnabled   bool    `json:"emergency_enabled"`
				EmergencyAddressID *string `json:"emergency_address_id"`
			} `json:"data"`
			Meta pageMeta `json:"meta"`
		}
		if err := c.get(ctx, fmt.Sprintf("/v2/phone_numbers?page[size]=250&page[number]=%d", page), &r); err != nil {
			return nil, err
		}
		for _, d := range r.Data {
			n := Number{ID: d.ID, E164: d.PhoneNumber, ConnectionName: d.ConnectionName}
			if d.ConnectionID != nil {
				n.ConnectionID = *d.ConnectionID
			}
			n.EmergencySet = d.EmergencyEnabled && d.EmergencyAddressID != nil && *d.EmergencyAddressID != ""
			out = append(out, n)
		}
		if page >= r.Meta.Total {
			break
		}
	}
	return out, nil
}

// Profiles lists the outbound voice profiles.
func (c *Client) Profiles(ctx context.Context) ([]Profile, error) {
	var r struct {
		Data []Profile `json:"data"`
	}
	if err := c.get(ctx, "/v2/outbound_voice_profiles?page[size]=100", &r); err != nil {
		return nil, err
	}
	return r.Data, nil
}

// ConnectionProfile reads which outbound voice profile a connection uses
// ("" if none, or if Telnyx doesn't know the connection).
func (c *Client) ConnectionProfile(ctx context.Context, connectionID string) (string, error) {
	if !safeID(connectionID) {
		return "", nil
	}
	for _, p := range []string{"/v2/connections/", "/v2/credential_connections/"} {
		var r struct {
			Data struct {
				Outbound struct {
					Profile string `json:"outbound_voice_profile_id"`
				} `json:"outbound"`
			} `json:"data"`
		}
		err := c.get(ctx, p+connectionID, &r)
		if IsNotFound(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		return r.Data.Outbound.Profile, nil
	}
	return "", nil
}

// ConnectionExists asks whether a credential connection is still there.
func (c *Client) ConnectionExists(ctx context.Context, id string) (bool, error) {
	if !safeID(id) {
		return false, nil
	}
	err := c.get(ctx, "/v2/credential_connections/"+id, nil)
	if IsNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

// ConnectionNameTaken asks whether a credential connection already has this name.
func (c *Client) ConnectionNameTaken(ctx context.Context, name string) (bool, error) {
	var r struct {
		Data []struct {
			Name string `json:"connection_name"`
		} `json:"data"`
	}
	if err := c.get(ctx, "/v2/credential_connections?page[size]=250&filter[connection_name][contains]="+url.QueryEscape(name), &r); err != nil {
		return false, err
	}
	for _, d := range r.Data {
		if strings.EqualFold(strings.TrimSpace(d.Name), name) {
			return true, nil
		}
	}
	return false, nil
}

// safeID keeps anything but a plain id out of a request path.
func safeID(id string) bool {
	if id == "" || len(id) > 100 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// The only two things SipDeck ever writes at Telnyx. write refuses the rest.
func (c *Client) write(ctx context.Context, method, path string, body any) ([]byte, error) {
	ok := (method == http.MethodPost && path == "/v2/credential_connections") ||
		(method == http.MethodPatch && strings.HasPrefix(path, "/v2/phone_numbers/") && safeID(strings.TrimPrefix(path, "/v2/phone_numbers/")))
	if !ok {
		return nil, errors.New("SipDeck won't change that in Telnyx")
	}
	code, b, err := c.do(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if code/100 != 2 {
		return nil, c.apiError(code, b)
	}
	return b, nil
}

// CreateConnection makes one credential connection with its own user name and
// password, and says which outbound voice profile it uses.
func (c *Client) CreateConnection(ctx context.Context, name, user, password, profileID string) (string, error) {
	b, err := c.write(ctx, http.MethodPost, "/v2/credential_connections", map[string]any{
		"connection_name": name, "user_name": user, "password": password, "active": true,
		"outbound": map[string]string{"outbound_voice_profile_id": profileID},
	})
	if err != nil {
		return "", err
	}
	var r struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil || !safeID(r.Data.ID) {
		return "", errors.New("Telnyx's answer wasn't what SipDeck expected")
	}
	return r.Data.ID, nil
}

// SetNumberConnection changes which connection one number uses.
func (c *Client) SetNumberConnection(ctx context.Context, numberID, connectionID string) error {
	if !safeID(numberID) || !safeID(connectionID) {
		return errors.New("SipDeck won't change that in Telnyx")
	}
	_, err := c.write(ctx, http.MethodPatch, "/v2/phone_numbers/"+numberID, map[string]string{"connection_id": connectionID})
	return err
}
