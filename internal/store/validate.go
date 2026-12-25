package store

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Every value that can end up in an Asterisk config file, a dialplan
// application argument, a provisioning file or an AMI header is checked
// against one of these allow-lists. None of them admit CR, LF, ';', ',',
// '[', ']', '"', '$', '{', '}', '(', ')' or '\' unless explicitly noted.
var (
	reID        = regexp.MustCompile(`^[a-f0-9]{16}$`)
	reExtNum    = regexp.MustCompile(`^[0-9]{2,6}$`)
	reName      = regexp.MustCompile(`^[A-Za-z0-9 ._'&-]{1,40}$`)
	reLabel     = regexp.MustCompile(`^[A-Za-z0-9 ._'&/-]{0,24}$`)
	reSecret    = regexp.MustCompile(`^[A-Za-z0-9!@%^*_+=.~-]{12,64}$`)
	reUser      = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)
	reHost      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	rePattern   = regexp.MustCompile(`^[0-9XNZxnz.!*#+\-\[\]]{1,32}$`)
	reFeature   = regexp.MustCompile(`^[*#]?[0-9*#]{1,7}$`)
	reWord      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`) // star code actions and verdicts, a newer version's too
	reCID       = regexp.MustCompile(`^\+?[0-9]{2,20}$`)
	reDialNum   = regexp.MustCompile(`^\+?[0-9*#]{1,32}$`)
	rePIN       = regexp.MustCompile(`^[0-9]{4,10}$`)
	reEmail     = regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,190}\.[A-Za-z]{2,24}$`)
	reHAService = regexp.MustCompile(`^(notify\.[a-z0-9_]{1,80}|persistent_notification\.create)$`)
	reMAC       = regexp.MustCompile(`^[0-9a-f]{12}$`)
	reHdrName   = regexp.MustCompile(`^X-[A-Za-z0-9-]{1,40}$`)
	reHdrValue  = regexp.MustCompile(`^[A-Za-z0-9 ._:@=+/-]{0,128}$`)
	reModel     = regexp.MustCompile(`^[A-Za-z0-9 ._/-]{0,40}$`)
	reUA        = regexp.MustCompile(`^[\x20-\x7e]{0,160}$`)
	reLanguage  = regexp.MustCompile(`^[a-z]{2}(_[A-Z]{2})?$`)
	reDigit     = regexp.MustCompile(`^[0-9*#]$`)
	reProvUser  = regexp.MustCompile(`^[a-z0-9]{6,32}$`)
	reProvPass  = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)
	reVoice     = regexp.MustCompile(`^(piper|openai|elevenlabs):[A-Za-z0-9_.\-]{1,64}(#[A-Za-z0-9_.\-]{1,64})?$`)
	reAPIKey    = regexp.MustCompile(`^[A-Za-z0-9_\-.:]{10,256}$`)
	reTunnelTok = regexp.MustCompile(`^[A-Za-z0-9+/_=-]{50,400}$`)
	reCFID      = regexp.MustCompile(`^[0-9a-f]{32}$`)
	reCFTunnel  = regexp.MustCompile(`^[0-9a-f-]{36}$`)
	reDNSName   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	reCheck     = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)
	reHHMM      = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	reKeyValue  = regexp.MustCompile(`^[0-9*#+]{0,32}$`)
	reHACode    = regexp.MustCompile(`^\*[0-9]{2,6}$`)
	reIntercom  = regexp.MustCompile(`^\*[0-9]{1,4}$`)
	reWebhook   = regexp.MustCompile(`^[A-Za-z0-9_-]{3,100}$`)
	reService   = regexp.MustCompile(`^[a-z0-9_]{1,40}\.[a-z0-9_]{1,60}$`)
	reEntity    = regexp.MustCompile(`^[a-z0-9_]{1,40}\.[a-z0-9_]{1,80}$`)
	reHAToken   = regexp.MustCompile(`^[A-Za-z0-9._-]{20,1000}$`)
	reMAURI     = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,64}://[A-Za-z0-9_.:/%?=&+~@!$,;'()*-]{1,400}$`)
	reMAURL     = regexp.MustCompile(`^https?://[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]{0,100})?$`)
	reHostPort  = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}:[0-9]{1,5}$`)
	reScreenNo  = regexp.MustCompile(`^\+?[0-9]{2,20}\*?$`)
	reLogNo     = regexp.MustCompile(`^(\+?[0-9]{0,20}|anonymous)$`)
	reKey19     = regexp.MustCompile(`^([1-9]|random)$`)
	reDoorUser  = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,32}$`)
	reDoorPass  = regexp.MustCompile(`^[\x21-\x7e]{1,64}$`)
	reRTSPPath  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./=&?-]{0,119}$`)
	reHookKey   = regexp.MustCompile(`^[A-Za-z0-9_-]{32}$`)
	reUnlockOK  = regexp.MustCompile(`^(lock|switch|script|button|input_boolean)\.[a-z0-9_]{1,80}$`)
)

var (
	ContactLabels = []string{"mobile", "home", "work", "other"}
	Verdicts      = []string{"contact", "allowed", "passed", "failed", "blocked", "anonymous", "unknown", "emergency"}
)

// ValidContactName allows letters in any language plus common punctuation;
// names are XML-escaped on output and never reach a config file.
func ValidContactName(s string) bool {
	if s == "" || !validFreeText(s, 60) || strings.ContainsAny(s, "<>\"\\;$") {
		return false
	}
	return strings.TrimSpace(s) == s
}

// ValidScreenNumber: digits (optional +), optionally ending in * for a prefix.
func ValidScreenNumber(n string) bool { return reScreenNo.MatchString(n) }

var (
	AllowedCodecs  = []string{"ulaw", "alaw", "g722", "opus", "g729", "gsm"}
	TrunkKinds     = []string{"telnyx", "ai", "homeassistant", "generic"}
	Transports     = []string{"udp", "tcp", "tls"}
	Vendors        = []string{"yealink", "grandstream", "poly", "generic"}
	KeyTypes       = []string{"none", "line", "blf", "speeddial", "park", "dtmf", "voicemail", "dnd", "intercom", "page", "ha"}
	DestTypes      = []string{"extension", "ringgroup", "voicemail", "trunk", "playback", "wakeup", "hangup", "moh", "ivr", "timerule", "page", "assistant", "feature"}
	FeatureActions = []string{"vm_own", "vm_any", "wakeup", "echo", "pickup", "dnd", "intercom", "followme", "block_last", "park", "dest"}
	MediaCats      = []string{"moh", "prompt", "wakeup", "greeting", "ringtone"}
	MenuActions    = []string{"character", "menu", "review", "cancel_all", "hangup"}
	Repeats        = []string{"once", "daily", "weekdays"}
	CallStatuses   = []string{"scheduled", "calling", "done", "missed", "cancelled"}
)

func in(v string, list []string) bool {
	for _, s := range list {
		if v == s {
			return true
		}
	}
	return false
}

type verr struct{ errs []string }

func (v *verr) add(format string, a ...any) { v.errs = append(v.errs, fmt.Sprintf(format, a...)) }
func (v *verr) check(ok bool, format string, a ...any) {
	if !ok {
		v.add(format, a...)
	}
}
func (v *verr) err() error {
	if len(v.errs) == 0 {
		return nil
	}
	if len(v.errs) > 8 {
		v.errs = append(v.errs[:8], fmt.Sprintf("…and %d more", len(v.errs)-8))
	}
	return &ValidationError{Msg: strings.Join(v.errs, "; ")}
}

// ValidationError is returned for bad input; its message is safe to show users.
type ValidationError struct{ Msg string }

// EmergencyNumber reports numbers kept for emergency calls (911, and 933 for
// testing). House numbers are matched before the outbound rules, so a box,
// extension or group on one of these would catch every phone's emergency call.
func EmergencyNumber(n string) bool { return n == "911" || n == "933" }

// RefuseEmergencyNumber is the plain refusal for those numbers, or nil.
func RefuseEmergencyNumber(n string) error {
	if EmergencyNumber(n) {
		return &ValidationError{Msg: n + " can't be used here: 911 and 933 are kept for emergency calls."}
	}
	return nil
}

func (e *ValidationError) Error() string { return e.Msg }

func IsValidation(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

func ValidHost(h string) bool {
	if a, err := netip.ParseAddr(h); err == nil {
		return a.IsValid() && a.Zone() == ""
	}
	return reHost.MatchString(h) && !strings.Contains(h, "..")
}

// Checks other packages use to predict what Validate would refuse.
func ValidName(n string) bool        { return reName.MatchString(n) }
func ValidEmail(e string) bool       { return reEmail.MatchString(e) }
func ValidPIN(p string) bool         { return rePIN.MatchString(p) }
func ValidSecret(s string) bool      { return reSecret.MatchString(s) }
func ValidUsername(u string) bool    { return reUser.MatchString(u) }
func ValidFeatureCode(c string) bool { return reFeature.MatchString(c) }
func ValidCallerID(c string) bool    { return reCID.MatchString(c) }

// ValidRoutePattern says whether an outgoing call rule may use this pattern.
func ValidRoutePattern(p string) bool {
	return rePattern.MatchString(p) && strings.Count(p, "[") == strings.Count(p, "]")
}

// ValidPrepend says whether digits to put in front of a dialled number are allowed.
func ValidPrepend(p string) bool { return reKeyValue.MatchString(p) }

func ValidMAC(m string) bool     { return reMAC.MatchString(m) }
func ValidExtNum(n string) bool  { return reExtNum.MatchString(n) }
func ValidDialNum(n string) bool { return reDialNum.MatchString(n) }
func ValidID(id string) bool     { return reID.MatchString(id) }

// NormalizeMAC lower-cases and strips separators. Returns "" if invalid.
func NormalizeMAC(m string) string {
	m = strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(m)))
	if !reMAC.MatchString(m) {
		return ""
	}
	return m
}

func validMatch(m string) bool {
	if _, err := netip.ParsePrefix(m); err == nil {
		return true
	}
	return ValidHost(m)
}

// addresses are what identifies a line's incoming calls: its match list, or
// its server address when that is blank.
func addresses(t *Trunk) []string {
	if len(t.Match) == 0 {
		return []string{t.Host}
	}
	return t.Match
}

// sharesAddress reports whether two lines can be told apart by address: the
// same host name, the same IP, or ranges that intersect.
func sharesAddress(a, b *Trunk) bool {
	for _, x := range addresses(a) {
		for _, y := range addresses(b) {
			if sameAddress(x, y) {
				return true
			}
		}
	}
	return false
}

// nameAddress is the first address of a line that is a host name, not an IP
// or a range; "" when there is none.
func (t *Trunk) nameAddress() string {
	for _, x := range addresses(t) {
		if _, ok := asPrefix(x); !ok {
			return x
		}
	}
	return ""
}

// FoundByName says whether Asterisk must look up one of the line's addresses.
func (t *Trunk) FoundByName() bool { return t.nameAddress() != "" }

func asPrefix(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}

func sameAddress(x, y string) bool {
	px, okx := asPrefix(x)
	py, oky := asPrefix(y)
	if okx && oky {
		return px.Overlaps(py)
	}
	return !okx && !oky && strings.EqualFold(x, y)
}

// Validate checks the complete state for internal consistency and safety.
func (s *State) Validate() error {
	v := &verr{}
	ids := map[string]string{} // id -> kind, to catch duplicates and resolve refs
	addID := func(kind, id string) {
		if !reID.MatchString(id) {
			v.add("%s has invalid id", kind)
			return
		}
		if _, dup := ids[id]; dup {
			v.add("duplicate id %s", id)
		}
		ids[id] = kind
	}
	// Star codes are registered first: menus and other places can send
	// callers to one, and those are checked before the codes themselves.
	for _, f := range s.FeatureCodes {
		addID("feature", f.ID)
	}
	numbers := map[string]string{} // dialable numbers/codes -> owner name, for collisions
	claim := func(num, owner string) {
		if prev, ok := numbers[num]; ok {
			v.add("%s %q is already used by %s", owner, num, prev)
			return
		}
		numbers[num] = owner
	}

	if s.ParkCode() != "" {
		for _, n := range ParkSpots() {
			claim(n, "call park")
		}
	}

	st := s.Settings
	v.check(st.PBXHost == "" || ValidHost(st.PBXHost), "PBX host is not a valid host name or IP")
	v.check(st.ExternalAddress == "" || ValidHost(st.ExternalAddress), "external address is not a valid host name or IP")
	if st.DetectedAddress != "" {
		_, err := netip.ParseAddr(st.DetectedAddress)
		v.check(err == nil, "detected address is not an IP address")
	}
	v.check(st.SIPPort >= 1024 && st.SIPPort <= 65535, "SIP port must be 1024-65535")
	v.check(st.RingSeconds >= 5 && st.RingSeconds <= 300, "ring time must be 5-300 seconds")
	v.check(reLanguage.MatchString(st.Language), "language must look like en or en_US")
	v.check(st.VMMaxMessages >= 1 && st.VMMaxMessages <= 9999, "voicemail max messages must be 1-9999")
	v.check(st.VMMaxSeconds >= 10 && st.VMMaxSeconds <= 3600, "voicemail max length must be 10-3600 seconds")
	v.check(st.VMFromEmail == "" || reEmail.MatchString(st.VMFromEmail), "voicemail from address is not a valid e-mail")
	for _, n := range st.LocalNets {
		_, err := netip.ParsePrefix(n)
		v.check(err == nil, "local network %q is not a CIDR", n)
	}
	v.check(len(st.ScanNetworks) <= 8, "search at most 8 networks")
	v.check(len(st.TelnyxOAuthClients) <= 20, "too many saved Telnyx sign-in clients")
	for k, c := range st.TelnyxOAuthClients {
		v.check(len(k) <= 300 && len(c) <= 200, "a saved Telnyx sign-in client is too long")
	}
	for _, n := range st.ScanNetworks {
		_, err := netip.ParsePrefix(n)
		v.check(err == nil, "search network %q is not a CIDR", n)
	}
	if st.HAWebhookURL != "" {
		u, err := url.Parse(st.HAWebhookURL)
		v.check(err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && ValidHost(u.Hostname()) &&
			strings.HasPrefix(u.Path, "/api/webhook/") && len(st.HAWebhookURL) < 300,
			"Home Assistant webhook must be http(s)://host[:port]/api/webhook/<id>")
	}

	if st.HAURL != "" {
		u, err := url.Parse(st.HAURL)
		v.check(err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && ValidHost(u.Hostname()) &&
			(u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" && len(st.HAURL) < 200,
			"Home Assistant address must look like http://homeassistant.local:8123")
	}
	v.check(st.HAToken == "" || reHAToken.MatchString(st.HAToken), "Home Assistant token looks wrong (paste the long-lived access token)")

	validateAuth(v, s, addID)

	for _, p := range s.Pictures {
		addID("picture", p.ID)
		v.check(len(p.Name) > 0 && len(p.Name) <= 80 && reUA.MatchString(p.Name), "picture name invalid")
		v.check(p.Width > 0 && p.Width <= 4096 && p.Height > 0 && p.Height <= 4096, "picture size invalid")
	}

	// Media and MOH first so references can be resolved.
	for _, m := range s.Media {
		addID("media", m.ID)
		v.check(len(m.Name) > 0 && len(m.Name) <= 80 && reUA.MatchString(m.Name), "media name invalid")
		v.check(in(m.Category, MediaCats), "media category invalid")
		v.check(validFreeText(m.Text, 1500) && validFreeText(m.Style, 500), "media text invalid")
		v.check(m.Voice == "" || reVoice.MatchString(m.Voice), "media voice invalid")
	}
	for _, c := range s.MOHClasses {
		addID("moh", c.ID)
		v.check(reName.MatchString(c.Name), "hold music name %q invalid (letters, numbers, space . _ ' & -)", c.Name)
		for _, mid := range c.Media {
			v.check(ids[mid] == "media", "hold music %q references unknown file", c.Name)
		}
		v.check(c.Source == "" || c.Source == "ma", "hold music %q source invalid", c.Name)
		if c.Source == "ma" {
			v.check(reMAURI.MatchString(c.Playlist), "hold music %q needs a Music Assistant playlist", c.Name)
			v.check(len(c.PlaylistName) <= 120 && reUA.MatchString(c.PlaylistName), "hold music %q playlist name invalid", c.Name)
		} else {
			v.check(c.Playlist == "" && c.PlaylistName == "", "hold music %q has a playlist but plays files", c.Name)
		}
	}
	v.check(st.DefaultMOH == "" || ids[st.DefaultMOH] == "moh", "default hold music class not found")

	for _, b := range s.Mailboxes {
		addID("mailbox", b.ID)
		v.check(reExtNum.MatchString(b.Number), "shared mailbox number %q must be 2-6 digits", b.Number)
		v.check(!EmergencyNumber(b.Number), "shared mailbox number %s can't be used: 911 and 933 are kept for emergency calls", b.Number)
		claim(b.Number, "shared mailbox "+b.Name)
		v.check(reName.MatchString(b.Name), "shared mailbox %s name invalid (letters, numbers, space . _ ' & -)", b.Number)
		v.check(rePIN.MatchString(b.PIN), "shared mailbox %s PIN must be 4-10 digits", b.Number)
		v.check(b.Email == "" || reEmail.MatchString(b.Email), "shared mailbox %s e-mail invalid", b.Number)
	}
	for _, e := range s.Extensions {
		addID("extension", e.ID)
		v.check(reExtNum.MatchString(e.Number), "extension number %q must be 2-6 digits", e.Number)
		claim(e.Number, "extension "+e.Name)
		v.check(reName.MatchString(e.Name), "extension %s name invalid (letters, numbers, space . _ ' & -)", e.Number)
		v.check(reSecret.MatchString(e.Secret), "extension %s SIP secret must be 12-64 chars of A-Z a-z 0-9 !@%%^*_+=.~-", e.Number)
		v.check(len(e.Codecs) > 0, "extension %s needs at least one codec", e.Number)
		for _, c := range e.Codecs {
			v.check(in(c, AllowedCodecs), "extension %s codec %q not allowed", e.Number, c)
		}
		v.check(e.MaxContacts >= 1 && e.MaxContacts <= 10, "extension %s max contacts must be 1-10", e.Number)
		v.check(e.CallerIDNum == "" || reCID.MatchString(e.CallerIDNum), "extension %s caller ID must be digits", e.Number)
		if e.Voicemail {
			v.check(rePIN.MatchString(e.VMPin), "extension %s voicemail PIN must be 4-10 digits", e.Number)
		}
		if e.MailboxID != "" && ids[e.MailboxID] != "mailbox" {
			who, label := e.Name+" ("+e.Number+")", e.Name
			if e.Name == "" {
				who, label = "Extension "+e.Number, "Extension "+e.Number
			}
			v.add("%s is set to use a shared mailbox that is missing or about to be removed. Pick a different mailbox for %s first.", who, label)
		}
		v.check(e.Email == "" || reEmail.MatchString(e.Email), "extension %s e-mail invalid", e.Number)
		v.check(e.MOHClass == "" || ids[e.MOHClass] == "moh", "extension %s hold music not found", e.Number)
		v.check(e.PickupGroup >= 0 && e.PickupGroup <= 63, "extension %s pickup group must be 0-63", e.Number)
		v.check(e.Cell == "" || reE164.MatchString(e.Cell), "extension %s cell number doesn't look right", e.Number)
		v.check(!e.TextsAgreed || e.Cell != "", "extension %s can't agree to texts without a cell number", e.Number)
		validatePersonAlerts(v, e)
		fm := e.FollowMe
		v.check(len(fm.Numbers) <= 3, "extension %s ring-my-cell takes up to 3 numbers", e.Number)
		for _, n := range fm.Numbers {
			v.check(reCID.MatchString(n), "extension %s ring-my-cell number %q must be digits", e.Number, n)
		}
		if len(fm.Numbers) > 0 {
			v.check(fm.Mode == "after" || fm.Mode == "together", "extension %s ring-my-cell mode invalid", e.Number)
			v.check(fm.DeskSeconds >= 5 && fm.DeskSeconds <= 120, "extension %s ring-my-cell desk ring time must be 5-120 seconds", e.Number)
			v.check(fm.CellSeconds >= 10 && fm.CellSeconds <= 120, "extension %s ring-my-cell cell ring time must be 10-120 seconds", e.Number)
		}
	}
	extByID := map[string]bool{}
	for _, e := range s.Extensions {
		extByID[e.ID] = true
	}

	v.check(len(s.Contacts) <= 5000, "too many contacts (5000 max)")
	for _, c := range s.Contacts {
		addID("contact", c.ID)
		v.check(ValidContactName(c.Name), "contact name %q invalid", c.Name)
		v.check(c.Company == "" || ValidContactName(c.Company), "contact %s company invalid", c.Name)
		v.check(len(c.Numbers) >= 1 && len(c.Numbers) <= 8, "contact %s needs 1-8 numbers", c.Name)
		for _, n := range c.Numbers {
			v.check(in(n.Label, ContactLabels), "contact %s number label invalid", c.Name)
			v.check(reCID.MatchString(n.Number), "contact %s number %q must be digits", c.Name, n.Number)
		}
	}
	sc := s.Screening
	v.check(in(sc.Anonymous, []string{"allow", "challenge", "block"}), "screening: withheld numbers setting invalid")
	v.check(in(sc.Unknown, []string{"allow", "challenge"}), "screening: unknown callers setting invalid")
	v.check(in(sc.BlockAction, []string{"hangup", "busy", "disconnected"}), "screening: block action invalid")
	v.check(reKey19.MatchString(sc.ChallengeKey), "screening: challenge key must be 1-9 or random")
	v.check(sc.ChallengeMedia == "" || ids[sc.ChallengeMedia] == "media", "screening: challenge recording not found")
	v.check(len(s.ScreenList) <= 5000, "too many blocked/allowed numbers (5000 max)")
	listed := map[string]bool{}
	for _, e := range s.ScreenList {
		addID("screen", e.ID)
		v.check(reScreenNo.MatchString(e.Number), "number %q must be digits (end with * for a prefix)", e.Number)
		v.check(e.Kind == "block" || e.Kind == "allow", "list entry %s kind invalid", e.Number)
		v.check(in(e.Source, []string{"manual", "challenge", "phone"}), "list entry %s source invalid", e.Number)
		v.check(validFreeText(e.Label, 40) && !strings.ContainsAny(e.Label, "<>"), "list entry %s label invalid", e.Number)
		v.check(e.Hits >= 0, "list entry hits invalid")
		v.check(!listed[e.Number], "number %s is listed twice", e.Number)
		listed[e.Number] = true
	}
	v.check(len(s.ScreenLog) <= 200, "screening log too long")
	for _, e := range s.ScreenLog {
		v.check(reLogNo.MatchString(e.Number) && reWord.MatchString(e.Verdict) && validFreeText(e.Name, 60) && (e.DID == "" || reCID.MatchString(e.DID)),
			"screening log entry invalid")
	}

	for _, g := range s.PageGroups {
		addID("page", g.ID)
		v.check(reExtNum.MatchString(g.Number), "page group number %q must be 2-6 digits", g.Number)
		claim(g.Number, "page group "+g.Name)
		v.check(reName.MatchString(g.Name), "page group name %q invalid", g.Name)
		v.check(len(g.Members) >= 1 && len(g.Members) <= 64, "page group %s needs 1-64 phones", g.Name)
		seen := map[string]bool{}
		for _, m := range g.Members {
			v.check(extByID[m] && !seen[m], "page group %s has a missing or repeated member", g.Name)
			seen[m] = true
		}
	}
	for _, a := range s.HAActions {
		addID("haaction", a.ID)
		v.check(reName.MatchString(a.Name), "Home Assistant button name %q invalid", a.Name)
		v.check(reHACode.MatchString(a.Code), "Home Assistant button %s code must be * then 2-6 digits", a.Name)
		claim(a.Code, "Home Assistant button "+a.Name)
		v.check(reWebhook.MatchString(a.WebhookID), "Home Assistant button %s webhook id must be 3-100 of A-Z a-z 0-9 _ -", a.Name)
		v.check(a.Service == "" || reService.MatchString(a.Service), "Home Assistant button %s action must look like light.toggle", a.Name)
		v.check(a.EntityID == "" || validEntities(a.EntityID), "Home Assistant button %s entity must look like light.kitchen", a.Name)
		v.check(validFreeText(a.LastError, 200), "Home Assistant button %s error text invalid", a.Name)
	}

	for _, t := range s.Trunks {
		addID("trunk", t.ID)
		if t.AssistantID != "" {
			// An assistant's own line is named "<assistant> (AI)".
			v.check(reName.MatchString(strings.TrimSuffix(t.Name, " (AI)")), "trunk name %q invalid", t.Name)
			v.check(t.Kind == "ai" && t.CallHouse, "the line of an assistant must stay an AI line that can ring the house")
		} else {
			v.check(reName.MatchString(t.Name), "trunk name %q invalid", t.Name)
		}
		v.check(in(t.Kind, TrunkKinds), "trunk %s kind invalid", t.Name)
		v.check(ValidHost(t.Host), "trunk %s host invalid", t.Name)
		v.check(t.Port >= 1 && t.Port <= 65535, "trunk %s port invalid", t.Name)
		v.check(in(t.Transport, Transports), "trunk %s transport invalid", t.Name)
		v.check(t.Username == "" || reUser.MatchString(t.Username), "trunk %s username invalid", t.Name)
		v.check(t.Secret == "" || reSecret.MatchString(t.Secret), "trunk %s secret must be 12-64 chars of A-Z a-z 0-9 !@%%^*_+=.~-", t.Name)
		v.check(!t.Register || (t.Username != "" && t.Secret != ""), "trunk %s needs a username and secret to register", t.Name)
		v.check(t.FromDomain == "" || ValidHost(t.FromDomain), "trunk %s from-domain invalid", t.Name)
		v.check(t.CallerIDNum == "" || reCID.MatchString(t.CallerIDNum), "trunk %s caller ID invalid", t.Name)
		v.check(!t.CallHouse || t.Kind == "ai", "trunk %s: only an AI line can ring the house", t.Name)
		// Asterisk looks host names up itself, SipDeck doesn't, so a line found
		// by name can't be compared. An AI line found by name gets no way in
		// from outside (see gen), so it needs no check.
		if t.CallHouse && t.Kind == "ai" && t.Enabled && !t.FoundByName() {
			for _, o := range s.Trunks {
				if o.ID == t.ID || !o.Enabled {
					continue
				}
				if sharesAddress(&t, &o) {
					v.add("%s shares an address with %s, so SipDeck can't tell their calls apart. Turn off \"Let it ring people and groups\", or give the AI line its own address.", t.Name, o.Name)
				} else if n := o.nameAddress(); n != "" {
					v.add("%s is found by name (%s), so SipDeck can't tell whether it shares an address with %s. Enter its IP addresses under \"Calls come from\", or let the AI line only hand back calls.", o.Name, n, t.Name)
				}
			}
		}
		v.check(len(t.Match) <= 16, "trunk %s has too many match entries", t.Name)
		for _, m := range t.Match {
			v.check(validMatch(m), "trunk %s match %q is not an IP, CIDR or host", t.Name, m)
		}
		v.check(len(t.Headers) <= 8, "trunk %s has too many headers", t.Name)
		for _, h := range t.Headers {
			v.check(reHdrName.MatchString(h.Name), "trunk %s header name must start with X- (%q)", t.Name, h.Name)
			v.check(reHdrValue.MatchString(h.Value), "trunk %s header %s value has unsupported characters", t.Name, h.Name)
		}
		v.check(len(t.Codecs) > 0, "trunk %s needs at least one codec", t.Name)
		for _, c := range t.Codecs {
			v.check(in(c, AllowedCodecs), "trunk %s codec %q not allowed", t.Name, c)
		}
	}

	// Menus and schedules can point at each other, so register ids first.
	for _, m := range s.IVRs {
		addID("ivr", m.ID)
	}
	for _, t := range s.TimeRules {
		addID("timerule", t.ID)
	}
	for _, a := range s.Assistants {
		addID("assistant", a.ID)
	}

	checkDest := func(where string, d *Dest) {
		if d == nil {
			v.add("%s needs a destination", where)
			return
		}
		if !in(d.Type, DestTypes) {
			v.add("%s destination type invalid", where)
			return
		}
		want := map[string]string{"extension": "extension", "voicemail": "extension", "ringgroup": "ringgroup",
			"trunk": "trunk", "playback": "media", "moh": "moh", "ivr": "ivr", "timerule": "timerule", "page": "page", "assistant": "assistant", "feature": "feature"}[d.Type]
		if want != "" {
			noun := map[string]string{"ivr": "call menu", "timerule": "schedule", "ringgroup": "ring group", "playback": "recording",
				"moh": "hold music class", "voicemail": "voicemail box", "page": "page group", "feature": "star code"}[d.Type]
			if noun == "" {
				noun = d.Type
			}
			ok := ids[d.Target] == want || (d.Type == "voicemail" && ids[d.Target] == "mailbox")
			if d.Type == "voicemail" {
				v.check(ok, "%s sends callers to a voicemail box that is missing or about to be removed. Pick another place for them first.", where)
			} else if d.Type == "assistant" {
				v.check(ok, "%s sends callers to an assistant that is missing or about to be removed. Pick another place for them first.", where)
			} else {
				v.check(ok, "%s goes to a %s that doesn't exist (was it deleted?)", where, noun)
			}
		} else {
			v.check(d.Target == "", "%s destination target must be empty", where)
		}
		if d.Type == "feature" {
			for _, f := range s.FeatureCodes {
				if f.ID == d.Target && f.Action == "intercom" {
					v.add("%s can't use the intercom code: it needs an extension dialled after it", where)
				}
			}
		}
		if d.Type == "trunk" {
			if l := s.trunk(d.Target); l != nil {
				v.check(l.AssistantID == "", "%s can't use the line of an assistant", where)
			}
			v.check(reDialNum.MatchString(d.Number), "%s needs a number to dial on the trunk", where)
		} else {
			v.check(d.Number == "", "%s destination number must be empty", where)
		}
	}

	// checkOutside is checkDest for places outside callers can reach: they may
	// not lead to an assistant that answers house phones only.
	checkOutside := func(where string, d *Dest) {
		checkDest(where, d)
		if d != nil && d.Type == "assistant" {
			if a := s.Assistant(d.Target); a != nil && a.PhonesOnly {
				v.add("%s sends outside callers to %s (%s), which answers house phones only. Pick another place for them, or turn off \"Phones only\".", where, a.Name, a.Number)
			}
		}
	}

	for _, r := range s.RingGroups {
		addID("ringgroup", r.ID)
		v.check(reExtNum.MatchString(r.Number), "ring group number %q must be 2-6 digits", r.Number)
		claim(r.Number, "ring group "+r.Name)
		v.check(reName.MatchString(r.Name), "ring group name %q invalid", r.Name)
		v.check(len(r.Members) >= 1 && len(r.Members) <= 64, "ring group %s needs 1-64 members", r.Name)
		for _, m := range r.Members {
			v.check(extByID[m], "ring group %s member not found", r.Name)
		}
		v.check(r.RingSeconds >= 5 && r.RingSeconds <= 300, "ring group %s ring time must be 5-300", r.Name)
	}
	for _, r := range s.RingGroups {
		if r.Failover != nil {
			checkDest("ring group "+r.Name, r.Failover)
		}
	}

	for _, m := range s.IVRs {
		v.check(reName.MatchString(m.Name), "menu name %q invalid", m.Name)
		if m.Number != "" {
			v.check(reExtNum.MatchString(m.Number), "menu %s number must be 2-6 digits", m.Name)
			claim(m.Number, "menu "+m.Name)
		}
		v.check(m.Greeting == "" || ids[m.Greeting] == "media", "menu %s greeting not found", m.Name)
		v.check(len(m.GreetingFrom) <= 4000, "menu %s greeting text is too long", m.Name)
		v.check(m.Timeout >= 1 && m.Timeout <= 30, "menu %s wait time must be 1-30 seconds", m.Name)
		v.check(m.Repeats >= 1 && m.Repeats <= 5, "menu %s repeats must be 1-5", m.Name)
		v.check(len(m.Options) <= 12, "menu %s has too many options", m.Name)
		digits := map[string]bool{}
		for _, o := range m.Options {
			v.check(reDigit.MatchString(o.Digit), "menu %s option key invalid", m.Name)
			v.check(!digits[o.Digit], "menu %s uses key %s twice", m.Name, o.Digit)
			digits[o.Digit] = true
			v.check(reLabel.MatchString(o.Label), "menu %s option %s label invalid (max 24 chars)", m.Name, o.Digit)
			d := o.Dest
			checkOutside("menu "+m.Name+" key "+o.Digit, &d)
			v.check(d.Type != "wakeup", "menu %s cannot go to wake-up (internal only)", m.Name)
		}
		if m.Fallback != nil {
			checkOutside("menu "+m.Name+" fallback", m.Fallback)
			v.check(m.Fallback.Type != "wakeup", "menu %s cannot go to wake-up (internal only)", m.Name)
		}
	}
	for _, t := range s.TimeRules {
		v.check(reName.MatchString(t.Name), "schedule name %q invalid", t.Name)
		v.check(len(t.Ranges) <= 14, "schedule %s has too many time ranges", t.Name)
		for _, rg := range t.Ranges {
			v.check(len(rg.Days) >= 1 && len(rg.Days) <= 7, "schedule %s: pick at least one day", t.Name)
			seen := map[string]bool{}
			for _, d := range rg.Days {
				v.check(in(d, Weekdays) && !seen[d], "schedule %s day %q invalid", t.Name, d)
				seen[d] = true
			}
			v.check(reHHMM.MatchString(rg.Start) && reHHMM.MatchString(rg.End) && rg.Start < rg.End,
				"schedule %s: times must be HH:MM with the end after the start", t.Name)
		}
		v.check(t.Override == "" || t.Override == "open" || t.Override == "closed", "schedule %s override invalid", t.Name)
		open, closed := t.Open, t.Closed
		checkOutside("schedule "+t.Name+" open", &open)
		checkOutside("schedule "+t.Name+" closed", &closed)
		v.check(open.Type != "wakeup" && closed.Type != "wakeup", "schedule %s cannot go to wake-up (internal only)", t.Name)
	}
	// Schedules decide instantly, so a loop made only of schedules would spin.
	next := map[string][]string{}
	for _, t := range s.TimeRules {
		for _, d := range []Dest{t.Open, t.Closed} {
			if d.Type == "timerule" {
				next[t.ID] = append(next[t.ID], d.Target)
			}
		}
	}
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(id string) bool
	visit = func(id string) bool {
		if state[id] == 1 {
			return true
		}
		if state[id] == 2 {
			return false
		}
		state[id] = 1
		for _, n := range next[id] {
			if visit(n) {
				return true
			}
		}
		state[id] = 2
		return false
	}
	for _, t := range s.TimeRules {
		if visit(t.ID) {
			v.add("schedule %s leads back to itself through other schedules", t.Name)
			break
		}
	}

	for _, a := range s.Assistants {
		who := "assistant " + a.Name
		v.check(reExtNum.MatchString(a.Number), "assistant number %q must be 2-6 digits", a.Number)
		if err := RefuseEmergencyNumber(a.Number); err != nil {
			v.add("%s", err.Error())
		}
		claim(a.Number, who)
		v.check(reName.MatchString(a.Name), "assistant %s name invalid (letters, numbers, space . _ ' & -)", a.Number)
		v.check(in(a.Provider, AssistantProviders), "%s provider invalid", who)
		v.check(reAgent.MatchString(a.Agent), "%s agent address must be 1-64 of A-Z a-z 0-9 . _ + -", who)
		v.check(a.AgentID >= 0 && a.EndpointID >= 0, "%s ThunderPhone numbers invalid", who)
		var line *Trunk
		for i := range s.Trunks {
			if s.Trunks[i].ID == a.TrunkID {
				line = &s.Trunks[i]
			}
		}
		if line == nil || line.AssistantID != a.ID {
			v.add("assistant %s (%s) has no line. Remove it and add it again.", a.Name, a.Number)
		}
		v.check(len(a.Tools) <= len(AssistantTools), "%s has too many tools", who)
		for _, t := range a.Tools {
			v.check(in(t, AssistantTools), "%s has a tool SipDeck doesn't know (%q)", who, t)
		}
		v.check(a.ToolTokenHash == "" || reHexHash.MatchString(a.ToolTokenHash), "%s tool token is invalid. Make a new one.", who)
		v.check(len(a.Integrations) <= len(AssistantTools), "%s has too many ThunderPhone tools", who)
		for k, id := range a.Integrations {
			v.check(in(k, AssistantTools) && reIntegrationID.MatchString(id), "%s has an invalid ThunderPhone tool entry", who)
		}
		v.check(len(a.Reach) <= 500, "%s can reach too many people and groups", who)
		for _, id := range a.Reach { // an unknown id is ignored, so a deleted person never blocks a save
			v.check(reReach.MatchString(id), "%s has an invalid entry in the list it can reach", who)
		}
		if a.Then != nil {
			then := *a.Then
			if a.PhonesOnly {
				checkDest(who+" if it can't answer", &then)
			} else {
				checkOutside(who+" if it can't answer", &then)
			}
			v.check(then.Type != "wakeup", "%s can't hand over to wake-up (internal only)", who)
		}
		// Outside callers get this step during the 911 window, so a dispatcher's
		// call-back must never be hung up on.
		if !a.PhonesOnly {
			v.check(a.Then != nil && a.Then.Type != "hangup", "%s (%s) needs somewhere to send callers when it can't answer, so a call-back after 911 reaches someone. Pick a person, group or voicemail.", a.Name, a.Number)
		}
	}
	for _, a := range s.Assistants { // a chain of "if it can't answer" must end
		seen := map[string]bool{a.ID: true}
		for cur := &a; cur.Then != nil && cur.Then.Type == "assistant"; {
			next := s.Assistant(cur.Then.Target)
			if next == nil {
				break
			}
			if seen[next.ID] {
				v.add("assistant %s leads back to itself through \"If it can't answer\"", a.Name)
				break
			}
			seen[next.ID] = true
			cur = next
		}
	}
	for _, t := range s.Trunks {
		if t.AssistantID != "" {
			a := s.Assistant(t.AssistantID)
			v.check(a != nil && a.TrunkID == t.ID, "the line %s belongs to an assistant that is missing or about to be removed", t.Name)
		}
	}
	if t := s.Tunnel; t != nil {
		v.check(!t.Enabled || t.Token != "", "The tunnel needs its token from Cloudflare.")
		v.check(t.Token == "" || reTunnelTok.MatchString(t.Token), "The tunnel token doesn't look right. Copy the whole token from Cloudflare, with no spaces.")
		v.check(t.Hostname == "" || (len(t.Hostname) <= 253 && reDNSName.MatchString(t.Hostname)), "The hostname should be just a name like sipdeck.example.com, without https:// or a path.")
		v.check(t.Check == "" || reCheck.MatchString(t.Check), "tunnel check value invalid")
		if c := t.Cloudflare; c != nil {
			v.check(reCFID.MatchString(c.AccountID) && reCFID.MatchString(c.ZoneID), "Cloudflare account details invalid")
			v.check(c.APIToken != "" && len(c.APIToken) <= 512 && !strings.ContainsAny(c.APIToken, " \r\n"), "Cloudflare permission invalid")
			v.check(reCFTunnel.MatchString(c.TunnelID), "Cloudflare tunnel id invalid")
		}
	}
	s.validateTexting(v, ids)
	v.check(s.ThunderPhone == nil || s.ThunderPhone.APIKey == "" || reAPIKey.MatchString(s.ThunderPhone.APIKey), "ThunderPhone API key has unexpected characters")
	v.check(s.ThunderPhone == nil || s.ThunderPhone.WebhookSecret == "" || reAPIKey.MatchString(s.ThunderPhone.WebhookSecret), "ThunderPhone webhook secret has unexpected characters")

	for _, r := range s.OutboundRoutes {
		addID("outbound", r.ID)
		v.check(reName.MatchString(r.Name), "outgoing call rule name %q invalid", r.Name)
		v.check(len(r.Patterns) >= 1 && len(r.Patterns) <= 32, "outgoing call rule %s needs 1-32 patterns", r.Name)
		for _, p := range r.Patterns {
			v.check(rePattern.MatchString(p) && strings.Count(p, "[") == strings.Count(p, "]"), "outgoing call rule %s pattern %q invalid", r.Name, p)
		}
		v.check(r.Strip >= 0 && r.Strip <= 10, "outgoing call rule %s strip must be 0-10", r.Name)
		v.check(r.Prepend == "" || reKeyValue.MatchString(r.Prepend), "outgoing call rule %s prepend must be digits/+", r.Name)
		v.check(len(r.Trunks) >= 1 && len(r.Trunks) <= 8, "outgoing call rule %s needs 1-8 trunks", r.Name)
		for _, t := range r.Trunks {
			v.check(ids[t] == "trunk", "outgoing call rule %s trunk not found", r.Name)
			if l := s.trunk(t); l != nil {
				v.check(l.AssistantID == "", "outgoing call rule %s can't use the line of an assistant", r.Name)
			}
		}
	}
	dids := map[string]string{}
	for _, r := range s.InboundRoutes {
		addID("inbound", r.ID)
		v.check(reName.MatchString(r.Name), "incoming call rule name %q invalid", r.Name)
		v.check(r.DID == "any" || reCID.MatchString(r.DID), "incoming call rule %s DID must be digits or 'any'", r.Name)
		v.check(dids[r.DID] == "", "inbound DID %s used twice", r.DID)
		dids[r.DID] = r.Name
		d := r.Dest
		checkOutside("incoming call rule "+r.Name, &d)
		v.check(d.Type != "wakeup", "incoming call rule %s cannot go to wake-up (internal only)", r.Name)
	}

	for _, f := range s.FeatureCodes {
		v.check(reFeature.MatchString(f.Code), "star code %q must be 1-8 of 0-9 * #", f.Code)
		v.check(reName.MatchString(f.Name), "star code name %q invalid", f.Name)
		v.check(reWord.MatchString(f.Action), "star code %s action invalid", f.Code)
		if f.Enabled {
			claim(f.Code, "star code "+f.Name)
		}
		if f.Action == "intercom" {
			v.check(reIntercom.MatchString(f.Code), "intercom code must be * then 1-4 digits (you dial it, then the extension)")
		}
		if f.Action == "dest" {
			checkDest("star code "+f.Code, f.Dest)
			v.check(f.Dest == nil || f.Dest.Type != "feature" || f.Dest.Target != f.ID, "star code %s can't send callers to itself", f.Code)
		} else if KnownFeature(f.Action) { // a newer version's code is kept as it is
			v.check(f.Dest == nil, "star code %s must not have a destination", f.Code)
		}
	}
	// A feature code must not be a prefix-collision with extensions either
	// (Asterisk would wait for more digits). Only exact collisions are errors.

	for _, kp := range s.KeyProfiles {
		addID("keyprofile", kp.ID)
		v.check(reName.MatchString(kp.Name), "key profile name %q invalid", kp.Name)
		checkKeys(v, "key profile "+kp.Name, kp.Keys)
	}
	for _, sp := range s.SettingProfiles {
		addID("settingprofile", sp.ID)
		v.check(reName.MatchString(sp.Name), "setting profile name %q invalid", sp.Name)
		for k, val := range sp.Settings {
			re, ok := PhoneSettings[k]
			if !ok {
				v.add("setting profile %s: unknown setting %q", sp.Name, k)
				continue
			}
			v.check(re.MatchString(val), "setting profile %s: %s value invalid", sp.Name, k)
		}
	}
	macs := map[string]bool{}
	for _, p := range s.Phones {
		addID("phone", p.ID)
		v.check(p.Name == "" || reName.MatchString(p.Name), "phone name %q invalid", p.Name)
		v.check(reMAC.MatchString(p.MAC), "phone MAC %q invalid", p.MAC)
		v.check(!macs[p.MAC], "phone MAC %s added twice", p.MAC)
		macs[p.MAC] = true
		v.check(in(p.Vendor, Vendors), "phone %s vendor invalid", p.MAC)
		v.check(reModel.MatchString(p.Model), "phone %s model invalid", p.MAC)
		if p.IP != "" {
			_, err := netip.ParseAddr(p.IP)
			v.check(err == nil, "phone %s IP invalid", p.MAC)
		}
		v.check(p.ExtensionID == "" || extByID[p.ExtensionID], "phone %s extension not found", p.MAC)
		v.check(p.KeyProfileID == "" || ids[p.KeyProfileID] == "keyprofile", "phone %s key profile not found", p.MAC)
		v.check(p.SettingProfileID == "" || ids[p.SettingProfileID] == "settingprofile", "phone %s setting profile not found", p.MAC)
		checkKeys(v, "phone "+p.MAC, p.KeyOverrides)
		v.check(len(p.Settings) <= len(SettingDefs), "phone %s has too many settings", p.MAC)
		for k, val := range p.Settings {
			re, ok := PhoneSettings[k]
			v.check(ok && re.MatchString(val), "phone %s: setting %q value invalid", p.MAC, k)
		}
		v.check(p.Wallpaper == "" || ids[p.Wallpaper] == "picture", "phone %s picture not found", p.MAC)
	}
	for _, d := range s.Discovered {
		addID("discovered", d.ID)
		v.check(d.MAC == "" || reMAC.MatchString(d.MAC), "discovered MAC invalid")
		v.check(reUA.MatchString(d.UserAgent) && reModel.MatchString(d.Model), "discovered device text invalid")
	}

	w := s.Wakeup
	v.check(w.SnoozeMinutes >= 1 && w.SnoozeMinutes <= 60, "wake-up snooze must be 1-60 minutes")
	v.check(w.MaxAttempts >= 1 && w.MaxAttempts <= 10, "wake-up attempts must be 1-10")
	v.check(w.RetryMinutes >= 1 && w.RetryMinutes <= 60, "wake-up retry interval must be 1-60 minutes")
	v.check(w.RingSeconds >= 10 && w.RingSeconds <= 120, "wake-up ring time must be 10-120 seconds")
	v.check(w.CallerIDName == "" || reName.MatchString(w.CallerIDName), "wake-up caller name invalid")
	mediaRef := func(where, id string) {
		v.check(id == "" || ids[id] == "media", "%s recording not found", where)
	}
	p := w.Prompts
	for name, id := range map[string]string{"enter time": p.EnterTime, "am/pm": p.AMPM, "repeat": p.Repeat,
		"confirmed": p.Confirmed, "cancelled": p.Cancelled, "invalid": p.Invalid, "none set": p.NoneSet,
		"goodbye": p.Goodbye, "wake menu": p.WakeMenu} {
		mediaRef("wake-up prompt "+name, id)
	}
	for _, c := range w.Characters {
		addID("character", c.ID)
		v.check(reName.MatchString(c.Name), "character name %q invalid", c.Name)
		v.check(c.Voice == "" || reVoice.MatchString(c.Voice), "character %s voice invalid", c.Name)
		v.check(validFreeText(c.Style, 500), "character %s style is too long", c.Name)
		for name, id := range map[string]string{"intro": c.Intro, "ask time": c.AskTime, "confirm": c.Confirm,
			"wake": c.Wake, "snooze": c.Snooze, "goodbye": c.Goodbye} {
			mediaRef("character "+c.Name+" "+name, id)
		}
		v.check(c.Music == "" || ids[c.Music] == "moh", "character %s music not found", c.Name)
		v.check(c.MusicMinutes >= 0 && c.MusicMinutes <= 60, "character %s music minutes must be 0-60", c.Name)
	}
	for _, m := range w.Menus {
		addID("menu", m.ID)
	}
	for _, m := range w.Menus {
		v.check(reName.MatchString(m.Name), "menu name %q invalid", m.Name)
		mediaRef("menu "+m.Name+" greeting", m.Greeting)
		v.check(len(m.GreetingFrom) <= 4000, "menu %s greeting text is too long", m.Name)
		v.check(len(m.Options) <= 12, "menu %s has too many options", m.Name)
		digits := map[string]bool{}
		for _, o := range m.Options {
			v.check(reDigit.MatchString(o.Digit), "menu %s option digit invalid", m.Name)
			v.check(!digits[o.Digit], "menu %s uses digit %s twice", m.Name, o.Digit)
			digits[o.Digit] = true
			v.check(in(o.Action, MenuActions), "menu %s option action invalid", m.Name)
			switch o.Action {
			case "character":
				v.check(ids[o.Target] == "character", "menu %s option %s character not found", m.Name, o.Digit)
			case "menu":
				v.check(ids[o.Target] == "menu", "menu %s option %s submenu not found", m.Name, o.Digit)
			default:
				v.check(o.Target == "", "menu %s option %s must not have a target", m.Name, o.Digit)
			}
		}
	}
	v.check(w.RootMenu == "" || ids[w.RootMenu] == "menu", "wake-up root menu not found")
	// The wake-up call path.
	v.check(len(w.Steps) <= 60, "at most 60 wake-up steps")
	for _, st := range w.Steps {
		addID("wake-up step", st.ID)
	}
	stepRef := func(where, id string) {
		v.check(id == "" || ids[id] == "wake-up step", "%s goes to a step that doesn't exist", where)
	}
	v.check((w.Start == "") == (len(w.Steps) == 0), "the wake-up path needs a first step")
	stepRef("the wake-up code", w.Start)
	for _, st := range w.Steps {
		where := "wake-up step " + st.Name
		v.check(in(st.Kind, StepKinds), "%s has an unknown kind", where)
		v.check(validFreeText(st.Name, 60) && !strings.ContainsAny(st.Name, "\n\r"), "%s name invalid", where)
		mediaRef(where, st.Prompt)
		v.check(len(st.GreetingFrom) <= 4000, "%s greeting text is too long", where)
		stepRef(where, st.Next)
		v.check(st.Next != st.ID, "%s goes to itself", where)
		if !HasKeys(st.Kind) {
			v.check(len(st.Options) == 0, "%s has no keys", where)
			continue
		}
		v.check(len(st.Options) <= 12, "%s has too many keys", where)
		digits := map[string]bool{}
		for _, o := range st.Options {
			v.check(reDigit.MatchString(o.Digit), "%s key invalid", where)
			v.check(!digits[o.Digit], "%s uses key %s twice", where, o.Digit)
			digits[o.Digit] = true
			stepRef(where+" key "+o.Digit, o.Next)
			switch st.Kind {
			case StepSound:
				v.check((o.Character == "") != (o.Music == ""), "%s key %s needs a character or music", where, o.Digit)
				v.check(o.Character == "" || ids[o.Character] == "character", "%s key %s character not found", where, o.Digit)
				v.check(o.Music == "" || ids[o.Music] == "moh", "%s key %s music not found", where, o.Digit)
				v.check(o.Delivery == "", "%s key %s can't set ring or speaker", where, o.Digit)
			case StepDelivery:
				v.check(o.Delivery == "ring" || o.Delivery == "speaker", "%s key %s must be ring or speaker", where, o.Digit)
				v.check(o.Character == "" && o.Music == "", "%s key %s can't choose a sound", where, o.Digit)
			default:
				v.check(o.Next != "", "%s key %s needs a step to go to", where, o.Digit)
				v.check(o.Character == "" && o.Music == "" && o.Delivery == "", "%s key %s only goes to a step", where, o.Digit)
			}
		}
	}
	for _, c := range s.WakeupCalls {
		addID("wakeupcall", c.ID)
		v.check(extByID[c.ExtensionID], "wake-up call extension not found")
		v.check(c.CharacterID == "" || ids[c.CharacterID] == "character", "wake-up call character not found")
		v.check(c.Music == "" || ids[c.Music] == "moh", "wake-up call music not found")
		v.check(c.Delivery == "" || c.Delivery == "ring" || c.Delivery == "speaker", "wake-up call delivery invalid")
		v.check(in(c.Repeat, Repeats), "wake-up call repeat invalid")
		v.check(in(c.Status, CallStatuses), "wake-up call status invalid")
		v.check(!c.At.IsZero(), "wake-up call needs a time")
		v.check(reHHMM.MatchString(c.Time), "wake-up call time must be HH:MM")
	}

	v.check(len(s.Doorbells) <= 16, "at most 16 doorbells")
	for _, d := range s.Doorbells {
		addID("doorbell", d.ID)
		v.check(reName.MatchString(d.Name), "doorbell name %q invalid", d.Name)
		v.check(reExtNum.MatchString(d.Number), "doorbell %s number must be 2-6 digits", d.Name)
		claim(d.Number, "doorbell "+d.Name)
		v.check(ValidHost(d.Host), "doorbell %s address must be a host name or IP", d.Name)
		v.check(d.RTSPPort >= 1 && d.RTSPPort <= 65535, "doorbell %s RTSP port invalid", d.Name)
		v.check(reDoorUser.MatchString(d.Username), "doorbell %s username invalid", d.Name)
		v.check(d.Password == "" || reDoorPass.MatchString(d.Password), "doorbell %s password must be 1-64 printable characters without spaces", d.Name)
		v.check(reRTSPPath.MatchString(d.StreamPath) && !strings.Contains(d.StreamPath, ".."), "doorbell %s stream path invalid", d.Name)
		v.check(in(d.Ring.Type, []string{"extension", "ringgroup", "page"}), "doorbell %s must ring a phone, ring group or page group", d.Name)
		checkDest("doorbell "+d.Name, &d.Ring)
		v.check(d.RingSeconds >= 5 && d.RingSeconds <= 120, "doorbell %s ring time must be 5-120 seconds", d.Name)
		v.check(d.VisitorEntity == "" || reEntity.MatchString(d.VisitorEntity), "doorbell %s sensor must look like binary_sensor.front_door_visitor", d.Name)
		v.check(reHookKey.MatchString(d.HookKey), "doorbell %s webhook key invalid", d.Name)
		v.check(d.UnlockEntity == "" || reUnlockOK.MatchString(d.UnlockEntity), "doorbell %s unlock must be a lock, switch, script, button or input_boolean", d.Name)
		v.check(reDigit.MatchString(d.UnlockKey), "doorbell %s unlock key must be 0-9, * or #", d.Name)
		v.check(validFreeText(d.LastError, 200), "doorbell %s error text invalid", d.Name)
	}

	sp := s.Speech
	v.check(sp.PiperHost == "" || ValidHost(sp.PiperHost), "Piper host is not a valid host name or IP")
	v.check(sp.WhisperHost == "" || ValidHost(sp.WhisperHost), "Whisper host is not a valid host name or IP")
	v.check(sp.PiperPort >= 1 && sp.PiperPort <= 65535 && sp.WhisperPort >= 1 && sp.WhisperPort <= 65535, "voice server ports must be 1-65535")
	v.check(reLanguage.MatchString(sp.Language), "speech language must look like en or en_US")
	v.check(sp.DefaultVoice == "" || reVoice.MatchString(sp.DefaultVoice), "default voice invalid")
	v.check(sp.OpenAIKey == "" || reAPIKey.MatchString(sp.OpenAIKey), "OpenAI key has unexpected characters")
	v.check(sp.ElevenLabsKey == "" || reAPIKey.MatchString(sp.ElevenLabsKey), "ElevenLabs key has unexpected characters")
	v.check(!sp.Transcribe || sp.WhisperHost != "", "set a Whisper address to transcribe voicemail")

	v.check(reProvUser.MatchString(s.Provisioning.Username) && reProvPass.MatchString(s.Provisioning.Password),
		"provisioning credentials invalid")
	if b := s.Backup; b.Hour < 0 || b.Hour > 23 || b.Keep < 1 || b.Keep > 60 {
		v.add("backup time must be 0-23 and copies kept 1-60")
	}
	if d := s.Backup.CopyDir; d != "" && (!strings.HasPrefix(d, "/") || len(d) > 200 || filepath.Clean(d) != d || strings.ContainsAny(d, "\x00\r\n")) {
		v.add("backup copy folder must be a full path like /mnt/backups")
	}
	g := s.SIPGuard
	v.check(g.MaxFailures >= 2 && g.MaxFailures <= 100, "failures before blocking must be 2-100")
	v.check(g.WindowMinutes >= 1 && g.WindowMinutes <= 1440, "failure window must be 1-1440 minutes")
	v.check(g.BlockMinutes >= 1 && g.BlockMinutes <= 10080, "block time must be 1-10080 minutes")
	v.check(len(g.Trusted) <= 50, "at most 50 trusted addresses")
	for _, t := range g.Trusted {
		if _, err := netip.ParsePrefix(t); err != nil {
			if _, err := netip.ParseAddr(t); err != nil {
				v.add("trusted address %q isn't an address or network like 203.0.113.0/24", t[:min(len(t), 40)])
			}
		}
	}
	a := s.Alerts
	v.check(a.Notify == "" || reHAService.MatchString(a.Notify), "alert service must look like notify.mobile_app_phone or persistent_notification.create")
	v.check(a.Email == "" || reEmail.MatchString(a.Email), "alert e-mail address is not valid")
	v.check(a.Email == "" || s.Mail.Host != "", "set up the mail server (Settings → E-mail) to e-mail alerts")
	m := s.Mail
	v.check(m.Host == "" || ValidHost(m.Host), "mail server name invalid")
	v.check(m.Port >= 1 && m.Port <= 65535, "mail server port must be 1-65535")
	v.check(m.Security == "starttls" || m.Security == "tls" || m.Security == "none", "mail security must be starttls, tls or none")
	v.check(len(m.Username) <= 200 && !strings.ContainsAny(m.Username, "\x00\r\n"), "mail user name invalid")
	v.check(len(m.Password) <= 200 && !strings.ContainsAny(m.Password, "\x00\r\n"), "mail password invalid")
	v.check(m.From == "" || reEmail.MatchString(m.From), "mail sender is not a valid e-mail address")
	v.check(m.MaxAttachMB >= 1 && m.MaxAttachMB <= 25, "largest attachment must be 1-25 MB")
	v.check(!m.Enabled || (m.Host != "" && m.From != ""), "set the mail server and sender address to send e-mail")
	validateMusic(v, s, ids)
	if m := s.Move; m != nil {
		v.check(m.From == "freepbx", "move source invalid")
		v.check(len(m.Done) <= len(MoveSteps), "move progress invalid")
		for k := range m.Done {
			v.check(in(k, MoveSteps), "move step %q invalid", k)
		}
	}
	return v.err()
}

var (
	reHexHash       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reIntegrationID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

// ValidMAURI says whether u looks like a Music Assistant media URI.
func ValidMAURI(u string) bool { return reMAURI.MatchString(u) }

func validateMusic(v *verr, s *State, ids map[string]string) {
	mu := s.Music
	v.check(mu.URL == "" || reMAURL.MatchString(mu.URL), "Music Assistant address must look like http://192.168.1.20:8095")
	v.check(mu.Token == "" || reHAToken.MatchString(mu.Token), "Music Assistant token looks wrong (paste a long-lived token)")
	v.check(mu.Server == "" || reHostPort.MatchString(mu.Server), "Music Assistant's Slimproto address must be host:port")
	v.check(!mu.Enabled || mu.URL != "", "set Music Assistant's address to turn it on")
	v.check(len(mu.Speakers) <= 32, "at most 32 speakers")
	seen := map[string]bool{}
	for _, sp := range mu.Speakers {
		v.check(ValidID(sp.ID) && !seen[sp.ID], "speaker id invalid")
		seen[sp.ID] = true
		v.check(reName.MatchString(sp.Name), "speaker name %q invalid (letters, numbers, space . _ ' & -)", sp.Name)
		v.check(ids[sp.PageGroup] == "page", "speaker %q needs a page group", sp.Name)
	}
}

// validFreeText accepts UTF-8 text without control characters (metadata only:
// never written to Asterisk or phone configs).
func validFreeText(s string, max int) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func checkKeys(v *verr, where string, keys []Key) {
	v.check(len(keys) <= 64, "%s has too many keys", where)
	for i, k := range keys {
		v.check(in(k.Type, KeyTypes), "%s key %d type invalid", where, i+1)
		v.check(reLabel.MatchString(k.Label), "%s key %d label invalid (max 24 chars)", where, i+1)
		switch k.Type {
		case "park": // the number comes from the star code; an old stored one must still be valid
			v.check(k.Value == "" || reKeyValue.MatchString(k.Value), "%s key %d value must be digits * # +", where, i+1)
		case "blf", "speeddial", "dtmf", "page", "ha":
			v.check(k.Value != "" && reKeyValue.MatchString(k.Value), "%s key %d value must be digits * # +", where, i+1)
		case "intercom":
			v.check(reExtNum.MatchString(k.Value), "%s key %d intercom needs an extension number", where, i+1)
		default:
			v.check(k.Value == "", "%s key %d must not have a value", where, i+1)
		}
	}
}

var (
	reUsername = regexp.MustCompile(`^[a-z0-9._-]{3,32}$`)
	reHex64    = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func validateAuth(v *verr, s *State, addID func(kind, id string)) {
	if c := s.SSO; c != nil {
		u, err := url.Parse(c.Issuer)
		v.check(err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil && len(c.Issuer) <= 500, "login system address invalid")
		v.check(c.Name != "" && len(c.Name) <= 40 && reUA.MatchString(c.Name), "login system name must be 1–40 characters")
		v.check(c.ClientID != "" && len(c.ClientID) <= 300 && len(c.ClientSecret) <= 1000 && !strings.ContainsAny(c.ClientID+c.ClientSecret, "\r\n\x00"), "login system client ID or secret invalid")
	}
	logins := map[string]bool{}
	names := map[string]bool{}
	for _, u := range s.Users {
		addID("user", u.ID)
		v.check(reUsername.MatchString(u.Username), "username %q invalid", u.Username)
		v.check(!names[u.Username], "username %q is taken", u.Username)
		names[u.Username] = true
		v.check(len(u.Name) <= 60 && reUA.MatchString(u.Name), "name invalid")
		v.check(u.PasswordHash == "" || strings.HasPrefix(u.PasswordHash, "$argon2id$"), "user %q has an invalid password hash", u.Username)
		v.check(u.InviteHash == "" || (reHex64.MatchString(u.InviteHash) && u.InviteExpires != nil), "invite invalid")
		v.check(u.PasswordHash != "" || u.InviteHash != "" || u.SSOSubject != "", "user %q needs a password or a pending invite", u.Username)
		v.check((u.SSOIssuer == "") == (u.SSOSubject == "") && len(u.SSOIssuer) <= 500 && len(u.SSOSubject) <= 255 && len(u.SSOName) <= 100, "user %q has an invalid login", u.Username)
		if u.SSOSubject != "" {
			k := u.SSOIssuer + "\x00" + u.SSOSubject
			v.check(!logins[k], "two accounts are connected to the same login")
			logins[k] = true
		}
	}
}

// validEntities accepts one Home Assistant entity id, or up to 20 joined by commas.
func validEntities(s string) bool {
	parts := strings.Split(s, ",")
	if len(parts) > 20 {
		return false
	}
	for _, p := range parts {
		if !reEntity.MatchString(p) {
			return false
		}
	}
	return true
}

// KnownFeature reports whether this version knows what a star code action
// does. Codes with other actions come from a newer version: they are kept, but
// never dialled or offered.
func KnownFeature(action string) bool { return in(action, FeatureActions) }

var reHANotify = regexp.MustCompile(`^notify\.[a-z0-9_]+$`)

func validatePersonAlerts(v *verr, e Extension) {
	a := e.Alerts
	v.check(a.HANotify == "" || reHANotify.MatchString(a.HANotify), "extension %s Home Assistant notification must look like notify.mobile_app_phone", e.Number)
	if a.QuietOn || a.QuietFrom != "" || a.QuietTo != "" {
		v.check(reHHMM.MatchString(a.QuietFrom) && reHHMM.MatchString(a.QuietTo), "extension %s quiet hours must be times like 22:00", e.Number)
	}
	v.check(len(a.Rules) <= len(AlertKinds), "extension %s has too many alert rules", e.Number)
	seen := map[string]bool{}
	for _, r := range a.Rules {
		v.check(in(r.Kind, AlertKinds), "extension %s alert %q isn't one SipDeck knows", e.Number, r.Kind)
		v.check(!seen[r.Kind], "extension %s has two rules for the same alert", e.Number)
		seen[r.Kind] = true
		chans := map[string]bool{}
		for _, c := range r.Via {
			v.check(in(c, AlertChannels), "extension %s alert channel %q isn't one SipDeck knows", e.Number, c)
			v.check(!chans[c], "extension %s lists the same alert channel twice", e.Number)
			chans[c] = true
			switch c {
			case "email":
				v.check(e.Email != "", "extension %s needs an e-mail address for e-mail alerts", e.Number)
			case "ha":
				v.check(a.HANotify != "", "extension %s needs a Home Assistant notification name for Home Assistant alerts", e.Number)
			case "text":
				v.check(e.Cell != "", "extension %s needs a cell number for text alerts", e.Number)
			}
		}
	}
}

// DIDKey is the form of an incoming number that is the same for every way a
// carrier may send it: no +, and no leading 1 on a US or Canada number.
func DIDKey(did string) string {
	d := strings.TrimPrefix(did, "+")
	if len(d) == 11 && d[0] == '1' && d[1] >= '2' && d[1] <= '9' && d[4] >= '2' && d[4] <= '9' {
		return d[1:]
	}
	return d
}

// DIDSpellingClash names another incoming rule whose number is the same as
// r's under a different spelling (+1NXXNXXXXXX, 1NXXNXXXXXX, NXXNXXXXXX are
// one number: the dialplan matches all three). It is checked when a rule is
// created or changed, not on every save, so a state that already holds such a
// pair still loads and saves.
func (s *State) DIDSpellingClash(r InboundRoute) string {
	k := DIDKey(r.DID)
	for _, o := range s.InboundRoutes {
		if o.ID != r.ID && DIDKey(o.DID) == k {
			return o.Name
		}
	}
	return ""
}
