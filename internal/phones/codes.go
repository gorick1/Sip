package phones

// Code is one Grandstream setting number. Verified means it was read back
// from a real phone (PhoneFleet's keymaps/settings.yaml). Tested means the
// large test has confirmed it on this build. The names come from the settings
// pages of a GXP2170 (1.0.8.53). A code that is neither (P212, P1360 and
// P1361) is only written after the job has saved the phone's old settings, and
// is read back before it is trusted.
type Code struct {
	Code     string
	Name     string
	Verified bool
	Tested   bool
}

var codeTable = []Code{
	{"P2", "Admin password", true, true},
	{"P3", "Display name", false, false},
	{"P5", "Primary DNS", false, false},
	{"P30", "NTP server", true, true},
	{"P31", "Register the line", false, false},
	{"P34", "Line password", false, false},
	{"P35", "Line user", false, false},
	{"P36", "Line sign-in name", false, false},
	{"P47", "Phone server", false, false},
	{"P48", "Outbound proxy", false, false},
	{"P33", "Voicemail number", true, true},
	{"P51", "VLAN id", true, true},
	{"P52", "NAT traversal", false, false},
	{"P64", "Time zone offset", true, true},
	{"P74", "Daylight saving", false, false},
	{"P76", "STUN server", false, false},
	{"P188", "Publish presence", false, false},
	{"P189", "Syslog level", false, false},
	{"P192", "Firmware server address", true, true},
	{"P194", "Automatic upgrade", false, false},
	{"P212", "How settings are fetched", false, false},
	{"P196", "User password", true, true},
	{"P237", "Settings server address", true, true},
	{"P270", "Line name", false, false},
	{"P271", "Line active", false, false},
	{"P302", "Ring tone", false, false},
	{"P330", "Phone book download", false, false},
	{"P331", "Phone book address", true, true},
	{"P357", "Call waiting", false, false},
	{"P1345", "Public mode", false, false},
	{"P1348", "PC port mode", false, false},
	{"P1349", "Screensaver time", false, false},
	{"P1350", "Time zone name", false, false},
	{"P1360", "Settings file user name", false, false},
	{"P1361", "Settings file password", false, false},
	{"P1362", "Language", false, false},
	{"P1415", "Internet protocol", false, false},
	{"P1650", "Web access", false, false},
	{"P2001", "Time format", false, false},
	{"P2312", "Second phone server", false, false},
	{"P2325", "Feature key sync", false, false},
	{"P2333", "Backup outbound proxy", false, false},
}

func lookupCode(code string) (Code, bool) {
	for _, c := range codeTable {
		if c.Code == code {
			return c, true
		}
	}
	return Code{}, false
}

// GrandstreamCodeVerified reports whether code is in the table and verified.
func GrandstreamCodeVerified(code string) bool {
	c, ok := lookupCode(code)
	return ok && c.Verified
}
