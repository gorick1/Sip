package store

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

// State is the whole configuration. It is persisted as one JSON document.
type State struct {
	Version         int                  `json:"version"`
	Settings        Settings             `json:"settings"`
	Users           []User               `json:"users"`
	SSO             *SSO                 `json:"sso,omitempty"`
	Extensions      []Extension          `json:"extensions"`
	RingGroups      []RingGroup          `json:"ring_groups"`
	Phones          []Phone              `json:"phones"`
	Discovered      []Discovered         `json:"discovered"`
	KeyProfiles     []KeyProfile         `json:"key_profiles"`
	SettingProfiles []SettingProfile     `json:"setting_profiles"`
	Trunks          []Trunk              `json:"trunks"`
	OutboundRoutes  []OutboundRoute      `json:"outbound_routes"`
	InboundRoutes   []InboundRoute       `json:"inbound_routes"`
	IVRs            []IVR                `json:"ivrs"`
	PageGroups      []PageGroup          `json:"page_groups"`
	HAActions       []HAAction           `json:"ha_actions"`
	Pictures        []Picture            `json:"pictures"`
	Contacts        []Contact            `json:"contacts"`
	Screening       Screening            `json:"screening"`
	ScreenList      []ScreenEntry        `json:"screen_list"`
	ScreenLog       []ScreenEvent        `json:"screen_log"`
	Mailboxes       []Mailbox            `json:"mailboxes"`
	Assistants      []Assistant          `json:"assistants,omitempty"`
	ThunderPhone    *ThunderPhoneAccount `json:"thunderphone,omitempty"`
	Tunnel          *Tunnel              `json:"tunnel,omitempty"`
	Texting         *Texting             `json:"texting,omitempty"`
	Doorbells       []Doorbell           `json:"doorbells"`
	TimeRules       []TimeRule           `json:"time_rules"`
	FeatureCodes    []FeatureCode        `json:"feature_codes"`
	Media           []Media              `json:"media"`
	MOHClasses      []MOHClass           `json:"moh_classes"`
	Wakeup          Wakeup               `json:"wakeup"`
	WakeupCalls     []WakeupCall         `json:"wakeup_calls"`
	Provisioning    Provisioning         `json:"provisioning"`
	SetupWindows    []SetupWindow        `json:"setup_windows,omitempty"`
	PhoneAdmin      PhoneAdmin           `json:"phone_admin"`
	Speech          Speech               `json:"speech"`
	Backup          BackupSettings       `json:"backup"`
	Mail            MailSettings         `json:"mail"`
	Music           MusicSettings        `json:"music"`
	SIPGuard        SIPGuard             `json:"sip_guard"`
	Alerts          AlertSettings        `json:"alerts"`
	Dirty           bool                 `json:"dirty"`
	AppliedAt       *time.Time           `json:"applied_at,omitempty"`
	EmergencyUntil  *time.Time           `json:"emergency_until,omitempty"` // after a 911 call, outside calls skip screening until then
	Move            *Move                `json:"move,omitempty"`            // moving from another phone system, while it lasts
}

// Move is how far along someone is in moving from FreePBX. It holds no
// secrets: the backup itself is never saved.
type Move struct {
	From      string               `json:"from"` // freepbx
	StartedAt time.Time            `json:"started_at"`
	Done      map[string]time.Time `json:"done"`   // step key -> when it was marked done
	Hidden    bool                 `json:"hidden"` // "Stop moving": the Overview card is gone
}

// MoveSteps are the steps of a move, in order.
var MoveSteps = []string{"backup", "check", "line", "phones", "number", "finished"}

// TelnyxMatch is the list of Telnyx's signalling addresses a Telnyx line
// matches incoming calls against by default.
var TelnyxMatch = []string{"192.76.120.0/24", "64.16.250.0/24", "185.246.41.0/24", "103.115.244.0/24"}

type Settings struct {
	PBXHost         string   `json:"pbx_host"`                   // address phones register to
	SIPPort         int      `json:"sip_port"`                   // UDP/TCP listen port
	EnableTCP       bool     `json:"enable_tcp"`                 //
	ExternalAddress string   `json:"external_address"`           // public IP/host for NAT, optional
	DetectedAddress string   `json:"detected_address,omitempty"` // found by SipDeck (STUN); used when ExternalAddress is empty
	LocalNets       []string `json:"local_nets"`                 // CIDRs considered local
	RingSeconds     int      `json:"ring_seconds"`
	DefaultMOH      string   `json:"default_moh"` // MOH class id or "" for Asterisk default
	Language        string   `json:"language"`
	HAWebhookURL    string   `json:"ha_webhook_url"`     // optional Home Assistant webhook
	HAURL           string   `json:"ha_url"`             // e.g. http://homeassistant.local:8123
	HAToken         string   `json:"ha_token,omitempty"` // long-lived access token, optional
	VMFromEmail     string   `json:"vm_from_email"`
	VMMaxMessages   int      `json:"vm_max_messages"`
	VMMaxSeconds    int      `json:"vm_max_seconds"`
	// ScanNetworks are the networks Look for phones searches (many homes keep
	// some devices on a separate one).
	ScanNetworks []string `json:"scan_networks,omitempty"`
	// TelnyxOAuthClients maps each return address SipDeck has signed in to
	// Telnyx from to the public OAuth client id Telnyx gave it. Public, not secret.
	TelnyxOAuthClients map[string]string `json:"telnyx_oauth_clients,omitempty"`
}

type User struct {
	ID           string     `json:"id"`
	Username     string     `json:"username"`
	Name         string     `json:"name,omitempty"`
	PasswordHash string     `json:"password_hash,omitempty"` // empty while an invite is pending, or when they only use the login system
	CreatedAt    time.Time  `json:"created_at"`
	PasswordAt   time.Time  `json:"password_at"`
	LastLogin    *time.Time `json:"last_login,omitempty"`
	// A pending invite / sign-in link: sha256 of the token, never the token.
	InviteHash    string     `json:"invite_hash,omitempty"`
	InviteExpires *time.Time `json:"invite_expires,omitempty"`
	// Two-step sign-in: authenticator-app secret (base32), the secret being
	// set up, the last code step used (codes work once), and hashed
	// one-time recovery codes.
	TOTPSecret  string   `json:"totp_secret,omitempty"`
	TOTPPending string   `json:"totp_pending,omitempty"`
	TOTPStep    int64    `json:"totp_step,omitempty"`
	Recovery    []string `json:"recovery,omitempty"`
	// Onboarding is true for the first account until guided setup is finished
	// or dismissed, so closing the browser halfway doesn't lose the thread.
	Onboarding bool `json:"onboarding,omitempty"`
	// The login in the owner's login system this account is connected to:
	// matched by issuer and subject only. SSOName is just for showing.
	SSOIssuer  string `json:"sso_issuer,omitempty"`
	SSOSubject string `json:"sso_subject,omitempty"`
	SSOName    string `json:"sso_name,omitempty"`
}

// SSO is the owner's own login system (OpenID Connect: Pocket ID, Authentik…).
type SSO struct {
	Name         string `json:"name"`   // what the sign-in button says
	Issuer       string `json:"issuer"` // its address, exactly as it writes it
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"` // empty for a public client
}

type Extension struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Name        string   `json:"name"`
	Secret      string   `json:"secret,omitempty"`
	Codecs      []string `json:"codecs"`
	MaxContacts int      `json:"max_contacts"`
	Outbound    bool     `json:"outbound"`      // may dial outbound routes
	CallerIDNum string   `json:"caller_id_num"` // outbound CID, optional
	Voicemail   bool     `json:"voicemail"`
	VMPin       string   `json:"vm_pin,omitempty"`
	MailboxID   string   `json:"mailbox_id,omitempty"` // shared mailbox this person's calls go to; empty is their own box
	Email       string   `json:"email"`
	MOHClass    string   `json:"moh_class"` // MOH class id, optional
	PickupGroup int      `json:"pickup_group"`
	FollowMe    FollowMe `json:"follow_me"`
	// Texting: Cell is the person's own cell number (E.164 after save).
	// SipDeck texts them only after TextsAgreed (the admin ticks it); STOP
	// sets TextsStopped, START clears it.
	Cell            string     `json:"cell,omitempty"`
	TextsAgreed     bool       `json:"texts_agreed,omitempty"`
	TextsAgreedAt   *time.Time `json:"texts_agreed_at,omitempty"`
	TextsStopped    bool       `json:"texts_stopped,omitempty"`
	TextsIntroduced bool       `json:"texts_introduced,omitempty"` // the "Reply STOP to stop." line was sent
	// Alerts: which events tell this person, and how.
	Alerts PersonAlerts `json:"alerts,omitempty"`
}

// PersonAlerts is one person's alert choices.
type PersonAlerts struct {
	Rules     []AlertRule `json:"rules,omitempty"`
	QuietOn   bool        `json:"quiet_on,omitempty"`
	QuietFrom string      `json:"quiet_from,omitempty"` // "22:00"
	QuietTo   string      `json:"quiet_to,omitempty"`   // "07:00"
	HANotify  string      `json:"ha_notify,omitempty"`  // e.g. notify.mobile_app_phone
}

// AlertRule says how one kind of event reaches a person.
type AlertRule struct {
	Kind string   `json:"kind"` // missed_call|voicemail|emergency|ai_missed|offline|doorbell|assistant
	Via  []string `json:"via"`  // text|email|ha|webhook
}

// AlertKinds and AlertChannels are the values a rule may use.
var (
	AlertKinds    = []string{"missed_call", "voicemail", "emergency", "ai_missed", "offline", "doorbell", "assistant"}
	AlertChannels = []string{"text", "email", "ha", "webhook"}
)

// FollowMe rings your cell phone(s) when the desk phone isn't answered.
// Whether it is switched on lives in Asterisk's database (like DND), so the
// *21 code and the web page change it instantly.
type FollowMe struct {
	Numbers     []string `json:"numbers"`      // up to 3 outside numbers
	Mode        string   `json:"mode"`         // after|together
	DeskSeconds int      `json:"desk_seconds"` // "after": ring the desk phone this long first
	CellSeconds int      `json:"cell_seconds"` // how long the cell phones ring
	Confirm     bool     `json:"confirm"`      // "press 1 to accept", so cell voicemail can't take the call
	ShowCaller  bool     `json:"show_caller"`  // send the caller's number (else your own)
}

func (e *Extension) GetID() string   { return e.ID }
func (e *Extension) SetID(id string) { e.ID = id }

type RingGroup struct {
	ID          string   `json:"id"`
	Number      string   `json:"number"`
	Name        string   `json:"name"`
	Members     []string `json:"members"` // extension ids
	RingSeconds int      `json:"ring_seconds"`
	Failover    *Dest    `json:"failover,omitempty"`
}

func (r *RingGroup) GetID() string   { return r.ID }
func (r *RingGroup) SetID(id string) { r.ID = id }

// Dest is a call destination used by feature codes, inbound routes and
// ring group failover.
type Dest struct {
	Type   string `json:"type"`   // extension|ringgroup|voicemail|trunk|playback|wakeup|hangup|moh|ivr|timerule|page|assistant
	Target string `json:"target"` // id of the extension (or shared mailbox, for voicemail)/ringgroup/trunk/media/moh class/assistant
	Number string `json:"number"` // number to send on a trunk
}

type Phone struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	MAC              string            `json:"mac"`
	Vendor           string            `json:"vendor"` // yealink|grandstream|poly|generic
	Model            string            `json:"model"`
	IP               string            `json:"ip"`
	ExtensionID      string            `json:"extension_id"`
	KeyProfileID     string            `json:"key_profile_id"`
	SettingProfileID string            `json:"setting_profile_id"`
	KeyOverrides     []Key             `json:"key_overrides"`       // if non-empty, replaces profile keys
	Settings         map[string]string `json:"settings,omitempty"`  // per-phone settings, override the profile
	Wallpaper        string            `json:"wallpaper,omitempty"` // picture id
	LastProvisioned  *time.Time        `json:"last_provisioned,omitempty"`
	// FileUser and FilePass are this phone's own settings-file login. They
	// are made when setup starts; FileUsed is set once the phone has fetched
	// a file with them.
	FileUser string `json:"file_user,omitempty"`
	FilePass string `json:"file_pass,omitempty"`
	FileUsed bool   `json:"file_used,omitempty"`
	// FileAuthOK is set by a setup job once a Grandstream phone has kept its
	// own login (P1360/P1361) when read back; only then does its file carry it.
	FileAuthOK bool `json:"file_auth_ok,omitempty"`
	// AdminPassword is this phone's own web password, when it differs from the
	// shared one (State.PhoneAdmin).
	AdminPassword string `json:"admin_password,omitempty"`
}

// PhoneAdmin is the shared web login of the desk phones, asked for once and
// tried on each phone.
type PhoneAdmin struct {
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

// SetupWindow is a short time during which one phone (by MAC), found at IP,
// may fetch its settings file without a password.
type SetupWindow struct {
	MAC   string    `json:"mac"`
	IP    string    `json:"ip"`
	Until time.Time `json:"until"`
}

func (p *Phone) GetID() string   { return p.ID }
func (p *Phone) SetID(id string) { p.ID = id }

type Discovered struct {
	ID        string    `json:"id"`
	MAC       string    `json:"mac"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	Vendor    string    `json:"vendor"`
	Model     string    `json:"model"`
	Source    string    `json:"source"` // provisioning|scan|registration|security
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	Ignored   bool      `json:"ignored"`
}

type Key struct {
	Type  string `json:"type"` // none|line|blf|speeddial|park|dtmf|voicemail|dnd|intercom|page|ha
	Value string `json:"value"`
	Label string `json:"label"`
}

type KeyProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Keys []Key  `json:"keys"`
}

func (k *KeyProfile) GetID() string   { return k.ID }
func (k *KeyProfile) SetID(id string) { k.ID = id }

type SettingProfile struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Settings map[string]string `json:"settings"`
}

func (s *SettingProfile) GetID() string   { return s.ID }
func (s *SettingProfile) SetID(id string) { s.ID = id }

type Header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Trunk struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"` // telnyx|ai|homeassistant|generic
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Transport   string   `json:"transport"` // udp|tcp|tls
	Username    string   `json:"username"`
	Secret      string   `json:"secret,omitempty"`
	Register    bool     `json:"register"`
	FromDomain  string   `json:"from_domain"`
	CallerIDNum string   `json:"caller_id_num"`
	E164        bool     `json:"e164"`    // normalise NANP numbers to +1XXXXXXXXXX
	Match       []string `json:"match"`   // IPs/CIDRs/hosts that identify inbound calls
	Headers     []Header `json:"headers"` // custom SIP headers on outbound INVITE
	Codecs      []string `json:"codecs"`
	Enabled     bool     `json:"enabled"`
	CallHouse   bool     `json:"call_house,omitempty"`   // an AI line may ring the house's phones and ring groups
	AssistantID string   `json:"assistant_id,omitempty"` // set on an assistant's own line

	// Set only by "Sign in with Telnyx". None of these are secrets.
	TelnyxConnectionID     string `json:"telnyx_connection_id,omitempty"`      // the connection SipDeck made for this line
	TelnyxNumberID         string `json:"telnyx_number_id,omitempty"`          // the number's id at Telnyx
	TelnyxNumber           string `json:"telnyx_number,omitempty"`             // the number, +E.164
	TelnyxPrevConnectionID string `json:"telnyx_prev_connection_id,omitempty"` // what the number used before SipDeck moved it
	TelnyxMoved            bool   `json:"telnyx_moved,omitempty"`              // SipDeck connected or moved the number
}

func (t *Trunk) GetID() string   { return t.ID }
func (t *Trunk) SetID(id string) { t.ID = id }

type OutboundRoute struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Patterns []string `json:"patterns"`
	Strip    int      `json:"strip"`
	Prepend  string   `json:"prepend"`
	Trunks   []string `json:"trunks"` // ordered failover
}

func (o *OutboundRoute) GetID() string   { return o.ID }
func (o *OutboundRoute) SetID(id string) { o.ID = id }

type InboundRoute struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	DID           string `json:"did"` // digits with optional leading +, or "any"
	Dest          Dest   `json:"dest"`
	SkipScreening bool   `json:"skip_screening,omitempty"` // e.g. calls back from your AI agent
}

func (i *InboundRoute) GetID() string   { return i.ID }
func (i *InboundRoute) SetID(id string) { i.ID = id }

// IVR is a call menu: "press 1 for the kitchen, 2 for the office".
// Options can lead to other menus, which builds the call-flow tree.
type IVR struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Number   string `json:"number,omitempty"` // optional internal number, e.g. to test the menu
	Greeting string `json:"greeting"`         // media id; lists the options
	// GreetingFrom is the text "Write from choices" drafted from the keys when
	// the greeting was made; a different draft today means the keys changed.
	GreetingFrom string      `json:"greeting_from,omitempty"`
	Options      []IVROption `json:"options"`
	Timeout      int         `json:"timeout"`            // seconds to wait for a key after the greeting
	Repeats      int         `json:"repeats"`            // times the greeting plays before the fallback
	DirectDial   bool        `json:"direct_dial"`        // callers may dial an extension number
	Fallback     *Dest       `json:"fallback,omitempty"` // no key / wrong keys; nil = hang up
}

func (m *IVR) GetID() string   { return m.ID }
func (m *IVR) SetID(id string) { m.ID = id }

type IVROption struct {
	Digit string `json:"digit"`
	Label string `json:"label"`
	Dest  Dest   `json:"dest"`
}

// TimeRule sends calls one way during its hours and another way otherwise,
// e.g. "weekdays 9-5 ring the office, otherwise voicemail". Override forces
// one branch (night mode / holidays) until it is cleared.
type TimeRule struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Ranges   []TimeRange `json:"ranges"`
	Open     Dest        `json:"open"`
	Closed   Dest        `json:"closed"`
	Override string      `json:"override"` // ""|open|closed
}

func (t *TimeRule) GetID() string   { return t.ID }
func (t *TimeRule) SetID(id string) { t.ID = id }

type TimeRange struct {
	Days  []string `json:"days"`  // mon tue wed thu fri sat sun
	Start string   `json:"start"` // HH:MM
	End   string   `json:"end"`   // HH:MM, after Start
}

// Weekdays in the order Asterisk and the UI use them.
var Weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// OpenAt reports which branch a call at t takes.
func (r *TimeRule) OpenAt(t time.Time) bool {
	switch r.Override {
	case "open":
		return true
	case "closed":
		return false
	}
	day := Weekdays[(int(t.Weekday())+6)%7]
	hm := t.Format("15:04")
	for _, rg := range r.Ranges {
		for _, d := range rg.Days {
			if d == day && hm >= rg.Start && hm <= rg.End {
				return true
			}
		}
	}
	return false
}

// PageGroup is a set of phones that answer by themselves when paged: the
// caller's voice comes out of every phone's speaker at once. Duplex groups
// are an intercom (everyone can talk back); one-way groups are announcements.
type PageGroup struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Number   string   `json:"number"`
	Members  []string `json:"members"` // extension ids
	Duplex   bool     `json:"duplex"`
	Beep     bool     `json:"beep"`      // play a tone before speaking
	SkipBusy bool     `json:"skip_busy"` // leave phones that are on a call alone
}

func (g *PageGroup) GetID() string   { return g.ID }
func (g *PageGroup) SetID(id string) { g.ID = id }

// HAAction is a phone button (or dialled code) that fires a Home Assistant
// webhook, so an automation in Home Assistant can do anything with it.
type HAAction struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Code      string     `json:"code"`       // dialled by the button, e.g. *901
	WebhookID string     `json:"webhook_id"` // Home Assistant webhook id
	Service   string     `json:"service"`    // optional, for the suggested automation, e.g. light.toggle
	EntityID  string     `json:"entity_id"`  // optional, e.g. light.kitchen
	LastFired *time.Time `json:"last_fired,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

func (a *HAAction) GetID() string   { return a.ID }
func (a *HAAction) SetID(id string) { a.ID = id }

// Picture is an uploaded image shown as a phone's wallpaper.
type Picture struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	Bytes     int64     `json:"bytes"`
	CreatedAt time.Time `json:"created_at"`
}

type FeatureCode struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Action  string `json:"action"` // vm_own|vm_any|wakeup|echo|pickup|dnd|intercom|park|dest
	Dest    *Dest  `json:"dest,omitempty"`
	Enabled bool   `json:"enabled"`
	Builtin bool   `json:"builtin"`
}

func (f *FeatureCode) GetID() string   { return f.ID }
func (f *FeatureCode) SetID(id string) { f.ID = id }

type Media struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Category  string    `json:"category"` // moh|prompt|wakeup|greeting|ringtone
	Seconds   float64   `json:"seconds"`
	Bytes     int64     `json:"bytes"`
	CreatedAt time.Time `json:"created_at"`
	// Set when the file was generated from text, so it can be edited later.
	Text  string `json:"text,omitempty"`
	Voice string `json:"voice,omitempty"`
	Style string `json:"style,omitempty"`
}

type MOHClass struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Shuffle bool     `json:"shuffle"`
	Media   []string `json:"media"` // media ids, in order (used when not shuffled)
	// Source "ma" plays a Music Assistant playlist; Media is then the
	// fallback for when Music Assistant can't be reached.
	Source       string `json:"source,omitempty"`
	Playlist     string `json:"playlist,omitempty"` // MA media URI
	PlaylistName string `json:"playlist_name,omitempty"`
}

func (m *MOHClass) GetID() string   { return m.ID }
func (m *MOHClass) SetID(id string) { m.ID = id }

// Wakeup configures the wake-up call service.
type Wakeup struct {
	Enabled       bool   `json:"enabled"`
	SnoozeMinutes int    `json:"snooze_minutes"`
	MaxAttempts   int    `json:"max_attempts"`
	RetryMinutes  int    `json:"retry_minutes"`
	RingSeconds   int    `json:"ring_seconds"`
	CallerIDName  string `json:"caller_id_name"`
	// Intercom: the call comes on by itself on the phone's speaker, like an
	// intercom call, instead of ringing. Hanging up then means awake.
	Intercom   bool        `json:"intercom,omitempty"`
	RootMenu   string      `json:"root_menu"` // menu id
	Prompts    Prompts     `json:"prompts"`
	Menus      []Menu      `json:"menus"` // before steps; kept so older versions can read it
	Characters []Character `json:"characters"`
	// Start and Steps are the wake-up call path (see wakeflow.go). Until
	// they're saved, the old menus are shown laid out as steps.
	Start string     `json:"start,omitempty"`
	Steps []WakeStep `json:"steps,omitempty"`
}

// Prompts are optional uploaded recordings; empty means a built-in Asterisk sound.
type Prompts struct {
	EnterTime string `json:"enter_time"`
	AMPM      string `json:"am_pm"`
	Repeat    string `json:"repeat"`
	Confirmed string `json:"confirmed"`
	Cancelled string `json:"cancelled"`
	Invalid   string `json:"invalid"`
	NoneSet   string `json:"none_set"`
	Goodbye   string `json:"goodbye"`
	WakeMenu  string `json:"wake_menu"` // "press 1 if you're awake, 2 to snooze"
}

type Menu struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Greeting string `json:"greeting"` // media id
	// GreetingFrom is the text "Write from choices" drafted from the keys
	// when the greeting was made; a different draft today means it's stale.
	GreetingFrom string       `json:"greeting_from,omitempty"`
	Options      []MenuOption `json:"options"`
}

func (m *Menu) GetID() string   { return m.ID }
func (m *Menu) SetID(id string) { m.ID = id }

type MenuOption struct {
	Digit  string `json:"digit"`
	Action string `json:"action"` // character|menu|review|cancel_all|hangup
	Target string `json:"target"` // character or menu id
}

type Character struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Intro   string `json:"intro"`    // played when chosen
	AskTime string `json:"ask_time"` // overrides prompts.enter_time
	Confirm string `json:"confirm"`  // played after scheduling
	Wake    string `json:"wake"`     // the wake-up message itself
	Snooze  string `json:"snooze"`   // played when snoozing
	Goodbye string `json:"goodbye"`  // played once awake
	Voice   string `json:"voice"`    // default text-to-speech voice for this character
	Style   string `json:"style"`    // delivery directions, e.g. "a cheerful pirate"
	// Simple: the character is just who calls back, one recording (Wake).
	// Setting the time and the rest use the general prompts.
	Simple bool `json:"simple,omitempty"`
	// Music is a hold-music class played after the wake-up recording, for
	// MusicMinutes; 1 or 2 still answer while it plays.
	Music        string `json:"music,omitempty"`
	MusicMinutes int    `json:"music_minutes,omitempty"`
}

// Lines is the character as callers hear it: a simple one has only its
// wake-up recording, so every other line falls back to the general prompts.
func (c Character) Lines() Character {
	if c.Simple {
		c.Intro, c.AskTime, c.Confirm, c.Snooze, c.Goodbye = "", "", "", "", ""
	}
	return c
}

// MusicFor is how long a character's music plays (5 minutes unless set).
func (c Character) MusicFor() int {
	if c.MusicMinutes <= 0 {
		return 5
	}
	return c.MusicMinutes
}

// Speech configures text-to-speech and transcription engines.
type Speech struct {
	PiperHost     string `json:"piper_host"` // Home Assistant / Wyoming Piper
	PiperPort     int    `json:"piper_port"`
	WhisperHost   string `json:"whisper_host"` // Wyoming Whisper
	WhisperPort   int    `json:"whisper_port"`
	Language      string `json:"language"`
	DefaultVoice  string `json:"default_voice"`
	Transcribe    bool   `json:"transcribe"` // transcribe voicemail with Whisper
	OpenAIKey     string `json:"openai_key,omitempty"`
	ElevenLabsKey string `json:"elevenlabs_key,omitempty"`
}

func (c *Character) GetID() string   { return c.ID }
func (c *Character) SetID(id string) { c.ID = id }

type WakeupCall struct {
	ID          string    `json:"id"`
	ExtensionID string    `json:"extension_id"`
	CharacterID string    `json:"character_id"`
	Music       string    `json:"music,omitempty"`    // hold-music class played instead of a character
	Delivery    string    `json:"delivery,omitempty"` // ring|speaker; blank = the wake-up setting
	Time        string    `json:"time"`               // requested HH:MM (local time)
	At          time.Time `json:"at"`                 // next fire time
	Snoozes     int       `json:"snoozes"`
	Repeat      string    `json:"repeat"` // once|daily|weekdays
	Status      string    `json:"status"` // scheduled|calling|done|missed|cancelled
	Attempts    int       `json:"attempts"`
	Source      string    `json:"source"` // phone|web
	CreatedAt   time.Time `json:"created_at"`
	LastResult  string    `json:"last_result"`
}

func (w *WakeupCall) GetID() string   { return w.ID }
func (w *WakeupCall) SetID(id string) { w.ID = id }

type Provisioning struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Contact is a phone book entry. Contacts show on phones' directories, name
// incoming calls, and always get past spam screening.
type Contact struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Company  string          `json:"company,omitempty"`
	Numbers  []ContactNumber `json:"numbers"`
	Favorite bool            `json:"favorite,omitempty"`
}

type ContactNumber struct {
	Label  string `json:"label"`  // mobile|home|work|other
	Number string `json:"number"` // digits, optional leading +
}

func (c *Contact) GetID() string   { return c.ID }
func (c *Contact) SetID(id string) { c.ID = id }

// Screening decides what happens to calls from outside before they ring.
type Screening struct {
	Enabled        bool   `json:"enabled"`
	Anonymous      string `json:"anonymous"`       // allow|challenge|block — withheld numbers
	Unknown        string `json:"unknown"`         // allow|challenge — not a contact or allowed
	BlockAction    string `json:"block_action"`    // hangup|busy|disconnected
	ChallengeKey   string `json:"challenge_key"`   // "1"-"9", or "random"
	ChallengeMedia string `json:"challenge_media"` // optional recording that asks for the key
	RememberPassed bool   `json:"remember_passed"` // allow numbers that passed the challenge
}

// ScreenEntry is a number on the block or allow list. A number ending in
// "*" is a prefix (e.g. 1900*).
type ScreenEntry struct {
	ID        string     `json:"id"`
	Number    string     `json:"number"`
	Label     string     `json:"label,omitempty"`
	Kind      string     `json:"kind"`   // block|allow
	Source    string     `json:"source"` // manual|challenge|phone
	CreatedAt time.Time  `json:"created_at"`
	Hits      int        `json:"hits"`
	LastHit   *time.Time `json:"last_hit,omitempty"`
}

func (e *ScreenEntry) GetID() string   { return e.ID }
func (e *ScreenEntry) SetID(id string) { e.ID = id }

// ScreenEvent is one screened call (the newest 200 are kept).
type ScreenEvent struct {
	Time    time.Time `json:"time"`
	Number  string    `json:"number"`
	Name    string    `json:"name,omitempty"`
	DID     string    `json:"did,omitempty"`
	Verdict string    `json:"verdict"` // contact|allowed|passed|failed|blocked|anonymous|unknown|emergency
}

// Doorbell is a video doorbell (e.g. Reolink PoE) bridged to the phones: a
// press rings Ring, and picking up talks through the doorbell over RTSP
// (its microphone, and the ONVIF audio backchannel to its speaker). Number
// can be dialled to talk at the door without anyone pressing it.
type Doorbell struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Number        string     `json:"number"`
	Host          string     `json:"host"`
	RTSPPort      int        `json:"rtsp_port"`
	Username      string     `json:"username"`
	Password      string     `json:"password,omitempty"`
	StreamPath    string     `json:"stream_path"` // e.g. h264Preview_01_sub
	Talk          bool       `json:"talk"`        // send the phone's audio to the doorbell speaker
	Transcribe    bool       `json:"transcribe"`  // keep a transcript of each visit (needs Whisper)
	Ring          Dest       `json:"ring"`        // extension, ring group or page group
	RingSeconds   int        `json:"ring_seconds"`
	VisitorEntity string     `json:"visitor_entity"` // Home Assistant sensor that turns on when pressed
	HookKey       string     `json:"hook_key"`       // secret in the webhook URL; set by SipDeck
	UnlockEntity  string     `json:"unlock_entity"`  // optional lock/switch/script/button to open the door
	UnlockKey     string     `json:"unlock_key"`     // phone key that opens it, e.g. #
	LastRing      *time.Time `json:"last_ring,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
}

func (d *Doorbell) GetID() string   { return d.ID }
func (d *Doorbell) SetID(id string) { d.ID = id }

// VideoKey is the secret part of the doorbell's live-video address for
// phones. It is derived from the webhook key, so making a new webhook
// address also changes it.
func (d Doorbell) VideoKey() string {
	if d.HookKey == "" {
		return ""
	}
	h := sha256.Sum256([]byte("sipdeck-door-video|" + d.HookKey))
	return hex.EncodeToString(h[:16])
}

// BackupSettings controls the nightly encrypted backup. The passphrase is
// kept outside state.json (DataDir/backup-passphrase).
type BackupSettings struct {
	Enabled   bool   `json:"enabled"`
	Hour      int    `json:"hour"`      // local hour of day, 0-23
	Keep      int    `json:"keep"`      // backups kept in each folder, 1-60
	CopyDir   string `json:"copy_dir"`  // optional second folder, e.g. a mounted share
	Voicemail bool   `json:"voicemail"` // include voicemail messages
}

// MailSettings is the outgoing (SMTP) mail server SipDeck uses to e-mail
// voicemail and alerts. SipDeck sends the mail itself: no local mail server
// is needed.
type MailSettings struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Security    string `json:"security"` // starttls|tls|none
	Username    string `json:"username"`
	Password    string `json:"password,omitempty"`
	From        string `json:"from"`
	Attach      bool   `json:"attach"`        // attach the recording
	MaxAttachMB int    `json:"max_attach_mb"` // bigger recordings are not attached
}

// AlertSettings says where health alerts go when something stays broken
// (and when it recovers).
type AlertSettings struct {
	Set           bool   `json:"set"`            // defaults applied
	Enabled       bool   `json:"enabled"`        //
	Warnings      bool   `json:"warnings"`       // also alert on warnings, not only problems
	PhonesOffline bool   `json:"phones_offline"` // alert when an adopted desk phone goes offline
	Webhook       bool   `json:"webhook"`        // post "health" events to the Home Assistant webhook
	Notify        string `json:"notify"`         // Home Assistant service, e.g. notify.mobile_app_iphone
	Email         string `json:"email"`          // e-mail alerts here (uses the mail server)
}

// SIPGuard blocks addresses that keep failing SIP sign-in (password
// guessing). Blocks themselves live in DataDir/sip-blocks.json.
type SIPGuard struct {
	Enabled       bool     `json:"enabled"`
	MaxFailures   int      `json:"max_failures"`   // failures within the window that trigger a block
	WindowMinutes int      `json:"window_minutes"` //
	BlockMinutes  int      `json:"block_minutes"`  // first block; repeat offenders get 4× longer each time (max 7 days)
	TrustLAN      bool     `json:"trust_lan"`      // never block private (LAN) addresses
	Trusted       []string `json:"trusted"`        // addresses or networks never blocked
}

// MusicSettings connects SipDeck to Music Assistant: page groups become
// speakers Music Assistant can play to, and hold music can come from a
// Music Assistant playlist.
type MusicSettings struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`             // http://host:8095
	Token   string `json:"token,omitempty"` // long-lived token
	// Server is Music Assistant's Slimproto address (host:port); empty means
	// the URL's host on port 3483.
	Server   string    `json:"server,omitempty"`
	Speakers []Speaker `json:"speakers"`
}

// Speaker is a page group that shows up in Music Assistant as a player.
type Speaker struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	PageGroup string `json:"page_group"`
}
