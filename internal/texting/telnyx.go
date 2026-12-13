package texting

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
	"time"

	"github.com/gorick1/Sip/internal/store"
)

const (
	telnyxBase = "https://api.telnyx.com"
	// FixURL is where to sort out a number that can't text yet.
	FixURL = "https://portal.telnyx.com/#/app/messaging"
)

// ErrOptedOut is Telnyx saying the person stopped texts at the phone company.
var ErrOptedOut = errors.New("this person opted out of texts")

// Telnyx talks to Telnyx's messaging API. BaseURL is a field so tests can
// point it at a local server.
type Telnyx struct {
	BaseURL string
	Key     string
	HTTP    *http.Client
}

func (t *Telnyx) client() *http.Client {
	if t.HTTP != nil {
		return t.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (t *Telnyx) base() string {
	if t.BaseURL != "" {
		return strings.TrimRight(t.BaseURL, "/")
	}
	return telnyxBase
}

// scrub keeps the key out of any error text.
func (t *Telnyx) scrub(s string) string {
	if t.Key != "" {
		s = strings.ReplaceAll(s, t.Key, "…")
	}
	return s
}

func (t *Telnyx) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.base()+path, rd)
	if err != nil {
		return 0, nil, errors.New("the Telnyx address isn't valid")
	}
	req.Header.Set("Authorization", "Bearer "+t.Key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := t.client().Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return 0, nil, errors.New("Telnyx didn't answer in time")
		}
		return 0, nil, errors.New("couldn't reach Telnyx")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, b, nil
}

// apiError makes plain words out of a failed answer.
func (t *Telnyx) apiError(code int, b []byte) error {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("Telnyx didn't accept the key")
	case http.StatusNotFound:
		return errors.New("Telnyx doesn't know that number")
	case http.StatusTooManyRequests:
		return errors.New("Telnyx says too many requests, try again soon")
	}
	var e struct {
		Errors []struct {
			Code   json.RawMessage `json:"code"`
			Detail string          `json:"detail"`
			Title  string          `json:"title"`
		} `json:"errors"`
	}
	if json.Unmarshal(b, &e) == nil && len(e.Errors) > 0 {
		if c := strings.Trim(string(e.Errors[0].Code), `"`); c == "40300" {
			return ErrOptedOut
		}
		d := e.Errors[0].Detail
		if d == "" {
			d = e.Errors[0].Title
		}
		if d != "" {
			return fmt.Errorf("Telnyx said: %s", t.scrub(clip(d, 200)))
		}
	}
	return fmt.Errorf("Telnyx answered with an error (%d)", code)
}

// Send posts one text and returns Telnyx's id for it.
func (t *Telnyx) Send(ctx context.Context, from, to, text string) (string, error) {
	code, b, err := t.do(ctx, http.MethodPost, "/v2/messages", map[string]string{"from": from, "to": to, "text": text})
	if err != nil {
		return "", err
	}
	if code/100 != 2 {
		return "", t.apiError(code, b)
	}
	var out struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &out) != nil || out.Data.ID == "" {
		return "", errors.New("Telnyx's answer wasn't what SipDeck expected")
	}
	return out.Data.ID, nil
}

// NumberStatus asks whether a number's messaging is set up.
func (t *Telnyx) NumberStatus(ctx context.Context, number string) (NumberStatus, error) {
	code, b, err := t.do(ctx, http.MethodGet, "/v2/phone_numbers/"+url.PathEscape(number)+"/messaging", nil)
	if err != nil {
		return NumberStatus{}, err
	}
	if code/100 != 2 {
		return NumberStatus{}, t.apiError(code, b)
	}
	var out struct {
		Data struct {
			Profile  string `json:"messaging_profile_id"`
			Type     string `json:"type"`
			Features struct {
				SMS json.RawMessage `json:"sms"`
			} `json:"features"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &out) != nil {
		return NumberStatus{}, errors.New("Telnyx's answer wasn't what SipDeck expected")
	}
	st := NumberStatus{Kind: "local", FixURL: FixURL}
	if strings.Contains(strings.ToLower(out.Data.Type), "toll") {
		st.Kind = "toll-free"
	}
	sms := strings.TrimSpace(string(out.Data.Features.SMS))
	switch {
	case out.Data.Profile != "" && sms != "" && sms != "null":
		st.CanText, st.Detail = true, "Can text"
	case out.Data.Profile == "":
		st.Detail = "This number isn't attached to a Telnyx messaging profile yet."
	case st.Kind == "toll-free":
		st.Detail = "This toll-free number needs to be verified by Telnyx before it can text."
	default:
		st.Detail = "This local number needs 10DLC registration in Telnyx before it can text."
	}
	return st, nil
}

// Live is a Provider that uses whatever key the settings hold right now.
type Live struct {
	State   func() *store.State
	BaseURL string
}

func (l Live) get() (*Telnyx, error) {
	st := l.State()
	if st.Texting == nil || st.Texting.APIKey == "" {
		return nil, refuse("There is no Telnyx key. Add it under Connections.")
	}
	return &Telnyx{BaseURL: l.BaseURL, Key: st.Texting.APIKey}, nil
}

func (l Live) Send(ctx context.Context, from, to, text string) (string, error) {
	t, err := l.get()
	if err != nil {
		return "", err
	}
	return t.Send(ctx, from, to, text)
}

func (l Live) NumberStatus(ctx context.Context, number string) (NumberStatus, error) {
	t, err := l.get()
	if err != nil {
		return NumberStatus{}, err
	}
	return t.NumberStatus(ctx, number)
}
