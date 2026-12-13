// Package netguard holds checks shared by SipDeck's listeners.
package netguard

import (
	"net/http"
	"strings"
)

// FromTunnel reports whether a request came through Cloudflare. The admin
// page and the phone setup server refuse these, so a tunnel pointed at the
// wrong port still can't open them. Cloudflare and cloudflared always add
// several of these headers, so any one is enough.
func FromTunnel(r *http.Request) bool {
	h := r.Header
	if h.Get("Cf-Connecting-Ip") != "" || h.Get("Cf-Ray") != "" || h.Get("Cf-Warp-Tag-Id") != "" || h.Get("Cf-Visitor") != "" {
		return true
	}
	for _, v := range h.Values("Cdn-Loop") {
		if strings.Contains(strings.ToLower(v), "cloudflare") {
			return true
		}
	}
	return false
}
