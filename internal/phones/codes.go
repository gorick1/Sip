package phones

// Code is one Grandstream setting number. Verified means it was read back
// from a real phone (PhoneFleet's keymaps/settings.yaml). Tested means the
// large test has confirmed it on this build. A code that is neither (P1360 and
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
	{"P5", "Primary DNS", false, false},
	{"P30", "NTP server", true, true},
	{"P31", "Unknown (not the second NTP server)", false, false},
	{"P33", "Voicemail number", true, true},
	{"P51", "VLAN id", true, true},
	{"P52", "VLAN on", false, false},
	{"P64", "Time zone offset", true, true},
	{"P74", "Daylight saving", false, false},
	{"P76", "Voicemail subscribe", false, false},
	{"P188", "Syslog server", false, false},
	{"P189", "Syslog level", false, false},
	{"P192", "Firmware server address", true, true},
	{"P194", "Re-check minutes", false, false},
	{"P196", "User password", true, true},
	{"P237", "Settings server address", true, true},
	{"P271", "Line active", false, false},
	{"P302", "Ring tone", false, false},
	{"P330", "Phone book download", false, false},
	{"P331", "Phone book address", true, true},
	{"P357", "Call waiting", false, false},
	{"P1345", "Ring volume", false, false},
	{"P1348", "Backlight time", false, false},
	{"P1349", "Screensaver time", false, false},
	{"P1350", "Time zone name", false, false},
	{"P1360", "Settings file user name", false, false},
	{"P1361", "Settings file password", false, false},
	{"P1362", "Language", false, false},
	{"P1415", "Check at power-on", false, false},
	{"P1650", "Web access", false, false},
	{"P2001", "Time format", false, false},
	{"P2325", "Missed call log", false, false},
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
