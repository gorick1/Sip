package store

import (
	"regexp"
	"time"
)

// TransferHost is the host part of the addresses an AI is told to transfer
// callers to ("sip:201@sipdeck.home.arpa"). It never resolves: the AI hands
// the call back over the line it came in on.
const TransferHost = "sipdeck.home.arpa"

// Providers an assistant's AI can come from.
var AssistantProviders = []string{"thunderphone", "sip"}

var (
	reAgent = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)
	reReach = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// ValidAgent says whether s can be the SIP user an assistant's AI answers on.
func ValidAgent(s string) bool { return reAgent.MatchString(s) }

// Assistant is an AI that answers a number like a person does. It owns one
// hidden AI line (a Trunk of kind "ai" with AssistantID set) that holds its
// SIP address and sign-in.
type Assistant struct {
	ID         string   `json:"id"`
	Number     string   `json:"number"`
	Name       string   `json:"name"`
	Provider   string   `json:"provider"`           // "thunderphone" | "sip"
	TrunkID    string   `json:"trunk_id"`           // its own AI line
	Agent      string   `json:"agent"`              // SIP user to dial, e.g. agent-12-jhxmginwjx
	AgentID    int      `json:"agent_id,omitempty"` // ThunderPhone agent
	EndpointID int      `json:"endpoint_id,omitempty"`
	PhonesOnly bool     `json:"phones_only,omitempty"`
	Reach      []string `json:"reach,omitempty"` // extension, ring group or assistant IDs
	Then       *Dest    `json:"then,omitempty"`  // if it can't answer; nil = hang up
	// Tools the assistant may use in the house (see AssistantTools). All off
	// to start. The token that proves a tool call is its own is never kept,
	// only its SHA-256 hash, and the hash never goes to the browser.
	Tools         []string          `json:"tools,omitempty"`
	ToolTokenHash string            `json:"tool_token_hash,omitempty"`
	ToolTokenAt   *time.Time        `json:"tool_token_at,omitempty"`
	Integrations  map[string]string `json:"integrations,omitempty"` // tool name -> ThunderPhone integration id SipDeck made
}

// AssistantTools are the tools an AI assistant can be given.
var AssistantTools = []string{"text_person", "send_alert", "ring_room", "recent_calls", "recent_texts"}

// HasTool says whether the assistant has the tool ticked.
func (a *Assistant) HasTool(name string) bool {
	for _, t := range a.Tools {
		if t == name {
			return true
		}
	}
	return false
}

func (a *Assistant) GetID() string   { return a.ID }
func (a *Assistant) SetID(id string) { a.ID = id }

// ThunderPhoneAccount is the connection to the user's ThunderPhone account.
type ThunderPhoneAccount struct {
	APIKey string `json:"api_key,omitempty"`
	// WebhookSecret is the organisation's webhook secret, which signs tool
	// calls. A secret: masked in every API answer.
	WebhookSecret string `json:"webhook_secret,omitempty"`
}

// ThunderPhoneKey is the saved API key, or "".
func (st *State) ThunderPhoneKey() string {
	if st.ThunderPhone == nil {
		return ""
	}
	return st.ThunderPhone.APIKey
}

func (st *State) trunk(id string) *Trunk {
	for i := range st.Trunks {
		if st.Trunks[i].ID == id {
			return &st.Trunks[i]
		}
	}
	return nil
}

// Assistant finds an assistant by id, or nil.
func (st *State) Assistant(id string) *Assistant {
	for i := range st.Assistants {
		if st.Assistants[i].ID == id {
			return &st.Assistants[i]
		}
	}
	return nil
}

// Tunnel is the Cloudflare Tunnel that carries texts and AI tools in from
// the internet (the public door; never the admin page).
type Tunnel struct {
	Enabled bool `json:"enabled"`
	// Token is the tunnel token pasted from Cloudflare. A secret: masked in
	// every API answer.
	Token string `json:"token"`
	// Hostname is the public name the tunnel answers to, e.g.
	// sipdeck.example.com.
	Hostname string `json:"hostname"`
	// Check is a random value SipDeck made; the public door serves it so a
	// check can prove the tunnel reaches the door. Read-only in the API.
	Check string `json:"check"`
	// Cloudflare is set when SipDeck made the tunnel itself through the
	// Cloudflare sign-in, so Disconnect can remove what it made. Its API token
	// is a secret: never shown by the API.
	Cloudflare *CloudflareLink `json:"cloudflare,omitempty"`
}

// CloudflareLink is the permission from a Cloudflare sign-in and what
// SipDeck made with it.
type CloudflareLink struct {
	AccountID string `json:"account_id"`
	ZoneID    string `json:"zone_id"`
	APIToken  string `json:"api_token"`
	Domain    string `json:"domain,omitempty"`
	TunnelID  string `json:"tunnel_id"`
}
