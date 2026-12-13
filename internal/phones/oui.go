package phones

import "strings"

// vendorOUI is a short list of the first three bytes of the MAC addresses
// Yealink and Grandstream phones use.
var vendorOUI = map[string]string{
	"001565": "yealink", "805ec0": "yealink", "805e0c": "yealink", "249ad8": "yealink", "44dbd2": "yealink", "c4fc22": "yealink",
	"000b82": "grandstream", "c074ad": "grandstream", "ec74d7": "grandstream",
}

// MACMatchesVendor reports whether mac (12 hex digits) starts with a prefix
// that belongs to vendor. An unknown prefix doesn't match.
func MACMatchesVendor(mac, vendor string) bool {
	mac = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(mac, ":", ""), "-", ""))
	return len(mac) == 12 && vendorOUI[mac[:6]] == vendor && vendor != ""
}
