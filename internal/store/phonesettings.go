package store

import "regexp"

// SettingDef describes one phone setting: how the UI shows it and what values
// are allowed. Every value is checked against Pattern before it can reach a
// provisioning file.
type SettingDef struct {
	Key     string         `json:"key"`
	Label   string         `json:"label"`
	Group   string         `json:"group"`
	Kind    string         `json:"kind"` // select|number|text|secret
	Options [][2]string    `json:"options,omitempty"`
	Min     int            `json:"min,omitempty"`
	Max     int            `json:"max,omitempty"`
	Hint    string         `json:"hint,omitempty"`
	Vendors []string       `json:"vendors"`           // which brands understand it
	Default string         `json:"default,omitempty"` // what SipDeck sends when it isn't set; empty = the phone decides
	Pattern *regexp.Regexp `json:"-"`
}

var (
	onOff     = [][2]string{{"1", "On"}, {"0", "Off"}}
	reBool    = regexp.MustCompile(`^(0|1)$`)
	reSecs    = regexp.MustCompile(`^[0-9]{1,5}$`)
	allBrands = []string{"yealink", "grandstream", "poly"}
)

var SettingDefs = []SettingDef{
	{Key: "timezone", Label: "Time zone", Group: "Clock", Kind: "select", Vendors: allBrands,
		Options: [][2]string{{"America/New_York", "Eastern"}, {"America/Chicago", "Central"}, {"America/Denver", "Mountain"}, {"America/Phoenix", "Arizona"},
			{"America/Los_Angeles", "Pacific"}, {"America/Anchorage", "Alaska"}, {"Pacific/Honolulu", "Hawaii"}, {"Europe/London", "London"},
			{"Europe/Berlin", "Berlin"}, {"Europe/Paris", "Paris"}, {"UTC", "UTC"}},
		Pattern: regexp.MustCompile(`^[A-Za-z_]{1,20}(/[A-Za-z_+-]{1,30}){0,2}$`)},
	{Key: "time_format", Label: "Clock style", Group: "Clock", Kind: "select", Vendors: allBrands,
		Options: [][2]string{{"12", "12-hour"}, {"24", "24-hour"}}, Pattern: regexp.MustCompile(`^(12|24)$`)},
	{Key: "ntp_server", Label: "Time server", Group: "Clock", Kind: "text", Hint: "e.g. pool.ntp.org", Vendors: allBrands, Pattern: reHost},

	{Key: "language", Label: "Language", Group: "Display", Kind: "select", Vendors: []string{"yealink"},
		Options: [][2]string{{"English", "English"}, {"French", "French"}, {"German", "German"}, {"Spanish", "Spanish"}, {"Italian", "Italian"}, {"Portuguese", "Portuguese"}},
		Pattern: regexp.MustCompile(`^(English|French|German|Spanish|Italian|Portuguese)$`)},
	{Key: "backlight_time", Label: "Screen turns off after", Group: "Display", Kind: "select", Vendors: []string{"yealink"},
		Options: [][2]string{{"0", "Never"}, {"15", "15 seconds"}, {"30", "30 seconds"}, {"60", "1 minute"}, {"120", "2 minutes"}, {"300", "5 minutes"}, {"600", "10 minutes"}, {"1800", "30 minutes"}},
		Pattern: reSecs},
	{Key: "brightness", Label: "Screen brightness", Group: "Display", Kind: "number", Min: 1, Max: 10, Hint: "1–10", Vendors: []string{"yealink"},
		Pattern: regexp.MustCompile(`^([1-9]|10)$`)},
	{Key: "screensaver_wait", Label: "Screensaver after", Group: "Display", Kind: "select", Vendors: []string{"yealink"},
		Options: [][2]string{{"15", "15 seconds"}, {"60", "1 minute"}, {"300", "5 minutes"}, {"600", "10 minutes"}, {"1800", "30 minutes"}, {"3600", "1 hour"}},
		Pattern: reSecs},

	{Key: "ringtone", Label: "Ring tone", Group: "Sound", Kind: "select", Vendors: []string{"yealink"},
		Options: [][2]string{{"1", "Ring 1"}, {"2", "Ring 2"}, {"3", "Ring 3"}, {"4", "Ring 4"}, {"5", "Ring 5"}, {"6", "Ring 6"}, {"7", "Ring 7"}, {"8", "Ring 8"}},
		Pattern: regexp.MustCompile(`^([1-8]|[a-f0-9]{16})$`)}, // or a ringtone media id
	{Key: "ring_volume", Label: "Ring volume", Group: "Sound", Kind: "number", Min: 0, Max: 15, Hint: "0–15", Vendors: []string{"yealink"},
		Pattern: regexp.MustCompile(`^([0-9]|1[0-5])$`)},

	{Key: "intercom_allow", Default: "1", Label: "Answer intercom & pages", Group: "Intercom", Kind: "select", Options: onOff, Vendors: allBrands,
		Hint: "The phone answers on its speaker by itself.", Pattern: reBool},
	{Key: "intercom_mute", Default: "0", Label: "Start intercom muted", Group: "Intercom", Kind: "select", Options: onOff, Vendors: []string{"yealink"},
		Hint: "Callers can't hear the room until someone unmutes.", Pattern: reBool},
	{Key: "intercom_barge", Default: "0", Label: "Intercom during a call", Group: "Intercom", Kind: "select", Options: onOff, Vendors: []string{"yealink"},
		Hint: "Answer an intercom even while on another call.", Pattern: reBool},
	{Key: "intercom_tone", Default: "1", Label: "Beep when intercom answers", Group: "Intercom", Kind: "select", Options: onOff, Vendors: []string{"yealink"}, Pattern: reBool},

	{Key: "call_waiting", Label: "Call waiting", Group: "Calls", Kind: "select", Options: onOff, Vendors: allBrands, Pattern: reBool},
	{Key: "auto_answer", Label: "Auto-answer every call", Group: "Calls", Kind: "select", Options: onOff, Vendors: []string{"yealink"}, Pattern: reBool},
	{Key: "dnd_button", Label: "Do-not-disturb on the phone", Group: "Calls", Kind: "select", Options: onOff, Vendors: []string{"yealink"}, Pattern: reBool},

	{Key: "web_ui", Label: "Phone's own web page", Group: "Security", Kind: "select", Options: [][2]string{{"0", "Off (recommended)"}, {"1", "On"}},
		Vendors: allBrands, Pattern: reBool},
	{Key: "admin_password", Label: "Phone admin password", Group: "Security", Kind: "secret", Hint: "8–32 characters. Factory defaults are a risk.",
		Vendors: allBrands, Pattern: regexp.MustCompile(`^[A-Za-z0-9!@%^*_+=.~-]{8,32}$`)},
}

// PhoneSettings maps each setting key to its allowed pattern.
var PhoneSettings = func() map[string]*regexp.Regexp {
	m := map[string]*regexp.Regexp{}
	for _, d := range SettingDefs {
		m[d.Key] = d.Pattern
	}
	return m
}()
