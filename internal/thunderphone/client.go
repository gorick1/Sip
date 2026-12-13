// Package thunderphone talks to ThunderPhone's REST API: it makes the SIP
// endpoint SipDeck calls and keeps each agent's transfer list in step.
package thunderphone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultURL = "https://api.thunderphone.com/v1"

// EndpointName is the only endpoint SipDeck creates or changes.
const EndpointName = "SipDeck"

// Client is a ThunderPhone API client. The key is sent only as a bearer
// token and never appears in an error.
type Client struct {
	BaseURL string // default https://api.thunderphone.com/v1, or SIPDECK_THUNDERPHONE_URL
	Key     string
	HTTP    *http.Client
}

// New makes a client for key.
func New(key string) *Client {
	return &Client{Key: key}
}

type Agent struct {
	ID        int               `json:"id"`
	Name      string            `json:"name"`
	HasDraft  bool              `json:"has_draft"`
	UpdatedAt string            `json:"updated_at"`
	Transfers []json.RawMessage `json:"transfer_destinations"`
	// IntegrationIDs are the tools attached to the agent, kept as ThunderPhone
	// wrote them so SipDeck sends other people's tools back untouched.
	IntegrationIDs []json.RawMessage `json:"integration_ids"`
}

type Endpoint struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	SIPURI   string `json:"sip_uri"`
	Username string `json:"username"`
	Password string `json:"password"`
	AgentID  int    `json:"agent_id"`
	Auth     string `json:"auth"`
	Status   string `json:"status"`
}

// ErrAuth means ThunderPhone refused the key (HTTP 401 or 403).
var ErrAuth = errors.New("ThunderPhone didn't accept the key. Check it under Connections.")

// ErrNotPublished means the new transfer list was saved on the agent but not
// published, so the agent now holds SipDeck's draft.
var ErrNotPublished = errors.New("the new transfer list was saved but not published")

// APIError is any other refusal.
type APIError struct {
	Status int
	Detail string
}

func (e *APIError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("ThunderPhone answered %d: %s", e.Status, e.Detail)
	}
	return fmt.Sprintf("ThunderPhone answered %d", e.Status)
}

func (c *Client) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	if u := os.Getenv("SIPDECK_THUNDERPHONE_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return defaultURL
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base()+path, body)
	if err != nil {
		return errors.New("the ThunderPhone address is not valid")
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("ThunderPhone took too long to answer")
		}
		return errors.New("couldn't reach ThunderPhone")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return ErrAuth
	case resp.StatusCode >= 300:
		var d struct {
			Detail any `json:"detail"`
		}
		json.Unmarshal(data, &d)
		detail, _ := d.Detail.(string)
		if len(detail) > 120 {
			detail = detail[:120]
		}
		return &APIError{Status: resp.StatusCode, Detail: detail}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("ThunderPhone sent an answer SipDeck doesn't understand")
	}
	return nil
}

// list reads either {"results":[…]} or a bare array.
func list[T any](c *Client, ctx context.Context, path string) ([]T, error) {
	var raw json.RawMessage
	if err := c.do(ctx, "GET", path, nil, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Results []T `json:"results"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Results != nil {
		return wrapped.Results, nil
	}
	var bare []T
	if json.Unmarshal(raw, &bare) == nil {
		return bare, nil
	}
	return nil, nil
}

func (c *Client) Agents(ctx context.Context) ([]Agent, error) {
	return list[Agent](c, ctx, "/agents")
}

func (c *Client) Agent(ctx context.Context, id int) (Agent, error) {
	var a Agent
	err := c.do(ctx, "GET", "/agents/"+strconv.Itoa(id), nil, &a)
	return a, err
}

// Endpoints reads every page of the endpoint list, following "next" when the
// answer has one.
func (c *Client) Endpoints(ctx context.Context) ([]Endpoint, error) {
	var all []Endpoint
	path := "/sip-endpoints"
	for page := 0; page < 20 && path != ""; page++ {
		var raw json.RawMessage
		if err := c.do(ctx, "GET", path, nil, &raw); err != nil {
			return nil, err
		}
		var wrapped struct {
			Results []Endpoint `json:"results"`
			Next    string     `json:"next"`
		}
		if json.Unmarshal(raw, &wrapped) == nil && wrapped.Results != nil {
			all = append(all, wrapped.Results...)
			path = c.nextPath(wrapped.Next)
			continue
		}
		var bare []Endpoint
		if json.Unmarshal(raw, &bare) == nil {
			all = append(all, bare...)
		}
		break
	}
	return all, nil
}

// nextPath turns a "next" link (a full address or a path) into a path under
// the API address, or "" when there is no next page.
func (c *Client) nextPath(next string) string {
	if next == "" {
		return ""
	}
	u, err := url.Parse(next)
	if err != nil {
		return ""
	}
	p := u.RequestURI()
	if u.Host != "" {
		if i := strings.Index(p, "/sip-endpoints"); i >= 0 {
			return p[i:]
		}
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/sip-endpoints" + p
	}
	return strings.TrimPrefix(p, "/v1")
}

// CreateEndpoint makes a digest endpoint named SipDeck. Its password is in
// the answer, once.
func (c *Client) CreateEndpoint(ctx context.Context, agentID int) (Endpoint, error) {
	var e Endpoint
	err := c.do(ctx, "POST", "/sip-endpoints", map[string]any{"agent_id": agentID, "name": EndpointName}, &e)
	return e, err
}

// RotatePassword issues a new password (in the answer, once).
func (c *Client) RotatePassword(ctx context.Context, id int) (Endpoint, error) {
	var e Endpoint
	err := c.do(ctx, "POST", "/sip-endpoints/"+strconv.Itoa(id)+"/rotate-password", nil, &e)
	return e, err
}

// SetTransfers replaces the agent's transfer list and deploys it. The caller
// has checked that the agent has no unpublished changes.
func (c *Client) SetTransfers(ctx context.Context, a Agent, list []json.RawMessage) error {
	if list == nil {
		list = []json.RawMessage{}
	}
	return c.patchAndDeploy(ctx, a, map[string]any{"transfer_destinations": list})
}

// patchAndDeploy changes the agent and publishes it. The caller has checked
// that the agent has no unpublished changes.
func (c *Client) patchAndDeploy(ctx context.Context, a Agent, fields map[string]any) error {
	id := strconv.Itoa(a.ID)
	fields["if_updated_at"] = a.UpdatedAt
	var patched Agent
	if err := c.do(ctx, "PATCH", "/agents/"+id, fields, &patched); err != nil {
		return err
	}
	if patched.UpdatedAt == "" {
		return ErrNotPublished
	}
	// If the deploy fails the agent is left holding SipDeck's draft, so try
	// again (twice more) with the same updated_at before giving up.
	var err error
	for try := 0; try < 3; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ErrNotPublished
			case <-time.After(DeployRetryDelay):
			}
		}
		err = c.do(ctx, "POST", "/agents/"+id+"/deploy", map[string]any{"updated_at": patched.UpdatedAt}, nil)
		if err == nil {
			return nil
		}
		// A refusal that won't change on a second try (other than a conflict or
		// "slow down") ends the retries.
		var ae *APIError
		if errors.Is(err, ErrAuth) || (errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 && ae.Status != 409 && ae.Status != 429) {
			break
		}
	}
	return ErrNotPublished
}

// rawID writes a ThunderPhone id back the way it came: digits as a number,
// anything else as a string.
func rawID(id string) json.RawMessage {
	if id != "" && strings.Trim(id, "0123456789") == "" {
		return json.RawMessage(id)
	}
	b, _ := json.Marshal(id)
	return b
}

// idText is an id as text, whether ThunderPhone sent a number or a string.
func idText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}

// SetIntegrations attaches want (SipDeck's tools) to the agent and deploys.
// Every attached id that isn't in ours (every tool SipDeck has made) stays,
// byte for byte; ours that aren't in want come off.
func (c *Client) SetIntegrations(ctx context.Context, a Agent, ours, want []string) error {
	mine := map[string]bool{}
	for _, id := range ours {
		mine[id] = true
	}
	list := []json.RawMessage{}
	have := map[string]bool{}
	for _, raw := range a.IntegrationIDs {
		id := idText(raw)
		if mine[id] {
			continue
		}
		have[id] = true
		list = append(list, raw)
	}
	for _, id := range want {
		if !have[id] {
			have[id] = true
			list = append(list, rawID(id))
		}
	}
	return c.patchAndDeploy(ctx, a, map[string]any{"integration_ids": list})
}

// Header is one header ThunderPhone sends with a tool call. A header sent
// without a value keeps the one ThunderPhone holds (values are write-only).
type Header struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

// IntegrationDef is a tool as ThunderPhone's integrations API takes it.
type IntegrationDef struct {
	DisplayName    string         `json:"display_name"`
	Spec           map[string]any `json:"spec"`
	EndpointURL    string         `json:"endpoint_url"`
	EndpointMethod string         `json:"endpoint_method"`
	Headers        []Header       `json:"headers"`
}

// CreateIntegration makes a tool and returns its id.
func (c *Client) CreateIntegration(ctx context.Context, d IntegrationDef) (string, error) {
	var out struct {
		ID json.RawMessage `json:"id"`
	}
	if err := c.do(ctx, "POST", "/integrations", d, &out); err != nil {
		return "", err
	}
	id := idText(out.ID)
	if id == "" || id == "null" {
		return "", errors.New("ThunderPhone sent an answer SipDeck doesn't understand")
	}
	return id, nil
}

// UpdateIntegration changes a tool SipDeck made.
func (c *Client) UpdateIntegration(ctx context.Context, id string, d IntegrationDef) error {
	return c.do(ctx, "PATCH", "/integrations/"+url.PathEscape(id), d, nil)
}

// SetIntegrationHeaders changes only the headers of a tool.
func (c *Client) SetIntegrationHeaders(ctx context.Context, id string, h []Header) error {
	return c.do(ctx, "PATCH", "/integrations/"+url.PathEscape(id), map[string]any{"headers": h}, nil)
}

// WebhookSecret reads the organisation's webhook secret, which signs tool calls.
func (c *Client) WebhookSecret(ctx context.Context) (string, error) {
	var out struct {
		Secret string `json:"secret"`
	}
	if err := c.do(ctx, "GET", "/webhook", nil, &out); err != nil {
		return "", err
	}
	return out.Secret, nil
}

// DeployRetryDelay is the pause between deploy attempts.
var DeployRetryDelay = 2 * time.Second
