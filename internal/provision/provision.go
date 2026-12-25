// Package provision renders per-phone configuration files and serves them
// to phones over HTTP (LAN-only, Basic-auth protected).
package provision

import (
	"context"
	"crypto/subtle"
	"encoding/xml"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/discovery"
	"github.com/gorick1/Sip/internal/mobile"
	"github.com/gorick1/Sip/internal/netguard"
	"github.com/gorick1/Sip/internal/pictures"
	"github.com/gorick1/Sip/internal/store"
)

// Input collects everything needed to render one phone's file.
type Input struct {
	Phone    store.Phone
	Ext      store.Extension
	Keys     []store.Key
	Settings map[string]string
	Server   string
	Port     int
	VMCode   string
	Pickup   map[string]string // extension number -> number that picks it up (absent when pickup is off)
	Intercom string            // intercom feature code prefix, e.g. *80
	Park     string            // park star code; empty when call park is off
	Names    map[string]string // extension number -> name (for BLF labels)
	// Wallpaper, when set, is the absolute URL of the phone's picture and
	// WallpaperFile the name the phone stores it under.
	Wallpaper     string
	WallpaperFile string
	// Home Assistant: base URL and button code -> webhook id, so keys can
	// call the webhook straight from the phone.
	HABase     string
	HAWebhooks map[string]string
	// Phonebook is the base URL of the shared phone book
	// (http://host:port/pb/<key>), set when served over HTTP.
	Phonebook string
	// Doors are the doorbells, for phones with a door-phone (video)
	// feature; DoorBase is http://host:port of this server, as the phone
	// reached it.
	Doors    []DoorPhone
	DoorBase string
	// RingtoneID is a SipDeck ringtone (media id); Ringtone is its URL.
	RingtoneID string
	Ringtone   string
}

// DoorPhone is a doorbell as a Yealink "door phone": calls from Number
// show the video, and the Unlock button sends UnlockPin as DTMF.
type DoorPhone struct {
	Name, Number, UnlockPin, VideoKey string
}

// BuildInput resolves a phone's extension and profiles. ok is false when the
// phone has no extension and so cannot be provisioned.
func BuildInput(st *store.State, ph store.Phone, server string) (Input, bool) {
	in := Input{Phone: ph, Server: server, Port: st.Settings.SIPPort, Settings: map[string]string{}, Names: map[string]string{}}
	found := false
	for _, e := range st.Extensions {
		in.Names[e.Number] = e.Name
		if e.ID == ph.ExtensionID {
			in.Ext, found = e, true
		}
	}
	for _, kp := range st.KeyProfiles {
		if kp.ID == ph.KeyProfileID {
			in.Keys = kp.Keys
		}
	}
	if len(ph.KeyOverrides) > 0 {
		in.Keys = ph.KeyOverrides
	}
	for _, sp := range st.SettingProfiles {
		if sp.ID == ph.SettingProfileID {
			for k, v := range sp.Settings {
				in.Settings[k] = v
			}
		}
	}
	for k, v := range ph.Settings {
		in.Settings[k] = v
	}
	// A ringtone made in SipDeck (e.g. from Music Assistant) is a media id;
	// if it's gone, the phone keeps its own ring.
	if v := in.Settings["ringtone"]; len(v) > 1 {
		delete(in.Settings, "ringtone")
		for _, m := range st.Media {
			if m.ID == v && m.Category == "ringtone" {
				in.RingtoneID = v
			}
		}
	}
	for _, d := range st.Doorbells {
		dp := DoorPhone{Name: d.Name, Number: d.Number, VideoKey: d.VideoKey()}
		if d.UnlockEntity != "" {
			dp.UnlockPin = d.UnlockKey
		}
		in.Doors = append(in.Doors, dp)
	}
	in.HABase = haBase(st.Settings)
	in.HAWebhooks = map[string]string{}
	for _, a := range st.HAActions {
		in.HAWebhooks[a.Code] = a.WebhookID
	}
	for _, f := range st.FeatureCodes {
		if f.Action == "vm_own" && f.Enabled {
			in.VMCode = f.Code
		}
		if f.Action == "park" && f.Enabled {
			in.Park = f.Code
		}
		if f.Action == "intercom" && f.Enabled {
			in.Intercom = f.Code
		}
	}
	in.Pickup = map[string]string{}
	for _, e := range st.Extensions {
		if n := st.PickupNumbers(e.Number); len(n) > 0 {
			in.Pickup[e.Number] = n[0]
		}
	}
	return in, found
}

// WallpaperName is the file name a phone's picture is served under.
func WallpaperName(ph store.Phone) string {
	if ph.Wallpaper == "" {
		return ""
	}
	return "wp-" + ph.MAC + "-" + ph.Wallpaper + ".jpg"
}

// SetWallpaper fills in the picture URL, given the provisioning base URL
// (http://user:pass@host:port).
func (in *Input) SetWallpaper(base string) {
	name := WallpaperName(in.Phone)
	if name == "" || base == "" {
		return
	}
	in.Wallpaper, in.WallpaperFile = base+"/"+name, name
}

// RingtoneName is the file name a SipDeck ringtone is served (and stored on
// the phone) under.
func RingtoneName(id string) string { return "sipdeck-" + id + ".wav" }

// SetRingtone fills in the ringtone URL from the provisioning base URL.
func (in *Input) SetRingtone(base string) {
	if in.RingtoneID != "" && base != "" {
		in.Ringtone = base + "/" + RingtoneName(in.RingtoneID)
	}
}

// haBase mirrors ha.BaseURL (kept here to avoid an import cycle).
func haBase(s store.Settings) string {
	if s.HAURL != "" {
		return strings.TrimRight(s.HAURL, "/")
	}
	if i := strings.Index(s.HAWebhookURL, "/api/webhook/"); i > 0 {
		return s.HAWebhookURL[:i]
	}
	return ""
}

// haURL is the webhook a Home Assistant key opens from the phone itself.
// The query string tells the automation which phone pressed it.
func haURL(k store.Key, in Input) string {
	id := in.HAWebhooks[k.Value]
	if id == "" || in.HABase == "" {
		return ""
	}
	return in.HABase + "/api/webhook/" + id + "?extension=" + in.Ext.Number + "&phone=" + in.Phone.MAC
}

// dial is what a programmable key dials. Intercom, page and Home Assistant
// keys are speed dials to the matching code, so they work on every brand.
func dial(k store.Key, in Input) (typ, value string) {
	switch k.Type {
	case "intercom":
		if in.Intercom == "" {
			return "none", ""
		}
		return "speeddial", in.Intercom + k.Value
	case "page", "ha":
		return "speeddial", k.Value
	case "park": // always the current code, whatever was stored
		if in.Park == "" {
			return "none", ""
		}
		return "park", in.Park
	}
	return k.Type, k.Value
}

// Render returns the file content for a phone and its MIME type.
func Render(in Input) (string, string) {
	switch in.Phone.Vendor {
	case "yealink":
		return yealink(in), "text/plain; charset=utf-8"
	case "grandstream":
		return grandstream(in), "application/xml"
	case "poly":
		return poly(in), "application/xml"
	}
	return generic(in), "text/plain; charset=utf-8"
}

// cfgVal guards Yealink's "key = value" lines against newline injection.
var cfgSafe = regexp.MustCompile(`^[A-Za-z0-9 ._'&/:@+*#!%^~=?-]*$`)

func cfgVal(s string) string {
	if !cfgSafe.MatchString(s) {
		return ""
	}
	return s
}

func label(k store.Key, names map[string]string) string {
	if k.Label != "" {
		return k.Label
	}
	if n, ok := names[k.Value]; ok && k.Type == "blf" {
		return n
	}
	if n, ok := names[k.Value]; ok && k.Type == "intercom" {
		return "Intercom " + n
	}
	return k.Value
}

// on reads a 0/1 setting with a default.
func on(s map[string]string, key string, def bool) bool {
	v, ok := s[key]
	if !ok {
		return def
	}
	return v == "1"
}

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// ---------------- Yealink ----------------

var yealinkKeyType = map[string]int{"none": 0, "line": 15, "blf": 16, "speeddial": 13, "park": 10, "dtmf": 11, "voicemail": 12, "dnd": 5, "url": 17}

var yealinkTZ = map[string][2]string{ // IANA -> (offset, Yealink zone name)
	"America/New_York": {"-5", "United States-Eastern Time"}, "America/Chicago": {"-6", "United States-Central Time"},
	"America/Denver": {"-7", "United States-Mountain Time"}, "America/Phoenix": {"-7", "United States-MST"},
	"America/Los_Angeles": {"-8", "United States-Pacific Time"}, "America/Anchorage": {"-9", "United States-Alaska Time"},
	"Pacific/Honolulu": {"-10", "United States-Hawaii-Aleutian"}, "Europe/London": {"0", "United Kingdom(London)"},
	"Europe/Berlin": {"+1", "Germany(Berlin)"}, "Europe/Paris": {"+1", "France(Paris)"}, "UTC": {"0", "GMT"},
}

func yealink(in Input) string {
	var b strings.Builder
	w := func(k, v string) { fmt.Fprintf(&b, "%s = %s\n", k, cfgVal(v)) }
	b.WriteString("#!version:1.0.0.1\n## Generated by SipDeck\n")
	e := in.Ext
	w("account.1.enable", "1")
	w("account.1.label", e.Name)
	w("account.1.display_name", e.Name)
	w("account.1.auth_name", e.Number)
	w("account.1.user_name", e.Number)
	w("account.1.password", e.Secret)
	w("account.1.sip_server.1.address", in.Server)
	w("account.1.sip_server.1.port", strconv.Itoa(in.Port))
	w("account.1.sip_server.1.expires", "300")
	// A second server or a proxy left from the old phone system would take
	// the line back there.
	w("account.1.sip_server.2.address", "")
	w("account.1.outbound_proxy_enable", "0")
	w("account.1.subscribe_mwi", "1")
	w("account.1.subscribe_mwi_to_vm", "1")
	w("account.1.blf.blf_list_uri", "")
	if in.Phone.FilePass != "" {
		w("static.auto_provision.server.username", in.Phone.FileUser)
		w("static.auto_provision.server.password", in.Phone.FilePass)
	}
	w("account.1.codec.g722.enable", "1")
	w("account.1.codec.pcmu.enable", "1")
	if in.VMCode != "" {
		w("voice_mail.number.1", in.VMCode)
	}
	w("features.direct_ip_call_enable", "0")
	for _, k := range in.Keys {
		if k.Type == "park" && in.Park != "" {
			w("features.call_park.park_mode", "2") // transfer to the park code
			break
		}
	}
	for i, k := range in.Keys {
		n := strconv.Itoa(i + 1)
		typ, val := dial(k, in)
		if u := haURL(k, in); k.Type == "ha" && u != "" {
			typ, val = "url", u // the phone calls the webhook itself
		}
		w("linekey."+n+".type", strconv.Itoa(yealinkKeyType[typ]))
		w("linekey."+n+".line", "1")
		w("linekey."+n+".value", val)
		w("linekey."+n+".label", label(k, in.Names))
		if k.Type == "blf" {
			w("linekey."+n+".extension", in.Pickup[k.Value]) // pickup when ringing
		}
	}
	s := in.Settings
	if v, ok := s["timezone"]; ok {
		if z, ok := yealinkTZ[v]; ok {
			w("local_time.time_zone", z[0])
			w("local_time.time_zone_name", z[1])
		}
	}
	if v, ok := s["ntp_server"]; ok {
		w("local_time.ntp_server1", v)
	}
	if v, ok := s["time_format"]; ok {
		w("local_time.time_format", map[string]string{"12": "0", "24": "1"}[v])
	}
	if v, ok := s["backlight_time"]; ok {
		w("phone_setting.backlight_time", v)
	}
	if v, ok := s["ringtone"]; ok {
		w("phone_setting.ring_type", "Ring"+v+".wav")
	}
	if in.Ringtone != "" {
		w("ringtone.url", in.Ringtone)
		w("phone_setting.ring_type", "Custom:"+RingtoneName(in.RingtoneID))
	}
	if v, ok := s["language"]; ok {
		w("lang.gui", v)
		w("lang.wui", v)
	}
	if v, ok := s["screensaver_wait"]; ok {
		w("screensaver.wait_time", v)
	}
	if v, ok := s["admin_password"]; ok {
		w("static.security.user_password", "admin:"+v)
	}
	if v, ok := s["auto_answer"]; ok {
		w("account.1.auto_answer", v)
	}
	if v, ok := s["web_ui"]; ok {
		w("static.wui.http_enable", v)
		w("static.wui.https_enable", v)
	}
	if v, ok := s["brightness"]; ok {
		w("phone_setting.active_backlight_level", v)
	}
	if v, ok := s["ring_volume"]; ok {
		w("voice.ring_vol", v)
	}
	if v, ok := s["call_waiting"]; ok {
		w("call_waiting.enable", v)
	}
	if v, ok := s["dnd_button"]; ok {
		w("features.dnd.allow", v)
	}
	// Intercom & paging: answer on speaker when the PBX asks (Call-Info).
	w("features.intercom.allow", b01(on(s, "intercom_allow", true)))
	w("features.intercom.mute", b01(on(s, "intercom_mute", false)))
	w("features.intercom.tone", b01(on(s, "intercom_tone", true)))
	w("features.intercom.barge", b01(on(s, "intercom_barge", false)))
	if in.Wallpaper != "" {
		w("wallpaper_upload.url", in.Wallpaper)
		w("phone_setting.backgrounds", "Config:"+in.WallpaperFile)
	}
	// Doorbells: colour screens show the visitor's picture while ringing
	// (Call-Info purpose=wallpaper on the doorbell's call); the Android
	// video phones (T58, VP59) get each doorbell as a door phone with live
	// video and an Unlock button.
	if _, _, colour := pictures.ScreenSize("yealink", in.Phone.Model); colour {
		w("account.1.picture_info_enable", "1")
	}
	if YealinkVideo(in.Phone.Model) && in.DoorBase != "" && len(in.Doors) > 0 {
		if len(in.Doors) > 2 {
			w("features.doorphone.amount", strconv.Itoa(len(in.Doors)))
		}
		for i, d := range in.Doors {
			n := "features.doorphone." + strconv.Itoa(i+1) + "."
			w(n+"device_model", "3") // HTTP MJPEG camera
			w(n+"display_name", d.Name)
			w(n+"phone_number", d.Number)
			w(n+"unlock_pin", d.UnlockPin)
			w(n+"video.stream.httpurl", in.DoorBase+"/door/video/"+d.VideoKey+".mjpg")
			w(n+"autovideoview.enable", "1")
			w(n+"videopreview.enable", "1")
			w(n+"autopreview.enable", "1")
			w(n+"full_screen", "1")
		}
	}
	if in.Phonebook != "" {
		w("remote_phonebook.data.1.url", in.Phonebook+"/yealink.xml")
		w("remote_phonebook.data.1.name", "Contacts")
		w("features.remote_phonebook.enable", "1")
		w("features.remote_phonebook.flash_time", "3600")
		w("directory.incoming_call_match_enable", "1")
	}
	return b.String()
}

// YealinkVideo reports Yealink's Android video phones, which can show a
// door camera (Door Phone feature).
func YealinkVideo(model string) bool {
	m := strings.ToUpper(strings.ReplaceAll(model, " ", ""))
	return strings.Contains(m, "T58") || strings.Contains(m, "VP59")
}

// ---------------- Grandstream ----------------

// Classic Grandstream P-values; MPK 1-7 use the documented P323.. ranges.
var gsKeyMode = map[string]int{"speeddial": 0, "blf": 1, "dtmf": 5, "voicemail": 6, "park": 9, "line": 11, "none": -1, "dnd": -1}

// GrandstreamLine is a Grandstream's first phone line, by P code.
func GrandstreamLine(in Input) map[string]string {
	e := in.Ext
	return map[string]string{
		"P271": "1", "P270": e.Name,
		"P47": fmt.Sprintf("%s:%d", in.Server, in.Port),
		// A second server or a proxy left from the old phone system would take
		// the line back there: outbound proxy, second server, backup proxy.
		"P48": "", "P2312": "", "P2333": "",
		"P35": e.Number, "P36": e.Number, "P34": e.Secret, "P3": e.Name,
	}
}

func grandstream(in Input) string {
	type p struct {
		XMLName xml.Name
		Value   string `xml:",chardata"`
	}
	var items []p
	set := func(n int, v string) {
		items = append(items, p{XMLName: xml.Name{Local: "P" + strconv.Itoa(n)}, Value: v})
	}
	line := GrandstreamLine(in)
	for _, n := range []int{271, 270, 47, 48, 2312, 2333, 35, 36, 34, 3} {
		set(n, line["P"+strconv.Itoa(n)])
	}
	note := ""
	if in.Phone.FilePass != "" {
		if in.Phone.FileAuthOK {
			set(1360, in.Phone.FileUser)
			set(1361, in.Phone.FilePass)
		} else {
			note = "<!-- SipDeck: this phone's own settings-file login is not written yet; the codes are still being checked -->\n"
		}
	}
	if in.VMCode != "" {
		set(33, in.VMCode)
	}
	// The conference phones share the line settings, but their pages have none of
	// these numbers for buttons, web access, auto-answer or wallpaper.
	gac := strings.HasPrefix(strings.ToUpper(in.Phone.Model), "GAC")
	for i, k := range in.Keys {
		if i >= 7 || gac {
			break
		}
		typ, val := dial(k, in)
		mode := gsKeyMode[typ]
		if mode < 0 {
			continue
		}
		set(323+i, strconv.Itoa(mode))
		set(301+3*i, "0")
		set(302+3*i, label(k, in.Names))
		set(303+3*i, val)
	}
	s := in.Settings
	if v, ok := s["ntp_server"]; ok {
		set(30, v)
	}
	if v, ok := s["admin_password"]; ok {
		set(2, v)
	}
	if v, ok := s["time_format"]; ok {
		set(122, map[string]string{"12": "0", "24": "1"}[v])
	}
	if v, ok := s["web_ui"]; ok && !gac {
		set(1650, map[string]string{"1": "0", "0": "2"}[v]) // 0 = HTTPS, 1 = HTTP, 2 = off
	}
	if v, ok := s["call_waiting"]; ok {
		set(91, map[string]string{"1": "0", "0": "1"}[v]) // 1 = disable call waiting
	}
	if !gac {
		set(298, b01(on(s, "intercom_allow", true))) // auto-answer by Call-Info / Alert-Info
	}
	if in.Wallpaper != "" && !gac {
		set(2916, "1") // wallpaper source: download
		set(2917, in.Wallpaper)
	}
	if in.Phonebook != "" {
		set(330, map[bool]string{false: "1", true: "2"}[gac]) // phone book XML download: HTTP
		set(331, strings.TrimPrefix(in.Phonebook, "http://")) // server path; the phone adds /phonebook.xml
		set(332, "240")                                       // refresh every 4 hours
	}
	type cfg struct {
		XMLName xml.Name `xml:"gs_provision"`
		Version string   `xml:"version,attr"`
		MAC     string   `xml:"mac"`
		Config  struct {
			Version string `xml:"version,attr"`
			Items   []p
		} `xml:"config"`
	}
	c := cfg{Version: "1", MAC: in.Phone.MAC}
	c.Config.Version = "1"
	c.Config.Items = items
	out, _ := xml.MarshalIndent(c, "", " ")
	return xml.Header + note + string(out) + "\n"
}

// ---------------- Poly / Polycom ----------------

func poly(in Input) string {
	attrs := map[string]string{}
	e := in.Ext
	attrs["reg.1.address"] = e.Number
	attrs["reg.1.label"] = e.Name
	attrs["reg.1.displayName"] = e.Name
	attrs["reg.1.auth.userId"] = e.Number
	attrs["reg.1.auth.password"] = e.Secret
	attrs["reg.1.server.1.address"] = in.Server
	attrs["reg.1.server.1.port"] = strconv.Itoa(in.Port)
	attrs["reg.1.server.1.expires"] = "300"
	if in.VMCode != "" {
		attrs["msg.mwi.1.callBackMode"] = "contact"
		attrs["msg.mwi.1.callBack"] = in.VMCode
	}
	n := 0
	for _, k := range in.Keys {
		if k.Type != "blf" {
			continue
		}
		n++
		attrs[fmt.Sprintf("attendant.resourceList.%d.address", n)] = k.Value
		attrs[fmt.Sprintf("attendant.resourceList.%d.label", n)] = label(k, in.Names)
		attrs[fmt.Sprintf("attendant.resourceList.%d.type", n)] = "normal"
	}
	if v, ok := in.Settings["ntp_server"]; ok {
		attrs["tcpIpApp.sntp.address"] = v
	}
	if v, ok := in.Settings["admin_password"]; ok {
		attrs["device.auth.localAdminPassword"] = v
		attrs["device.auth.localAdminPassword.set"] = "1"
	}
	if v, ok := in.Settings["call_waiting"]; ok {
		attrs["call.callWaiting.enable"] = v
	}
	if v, ok := in.Settings["time_format"]; ok {
		attrs["lcl.datetime.time.24HourClock"] = map[string]string{"12": "0", "24": "1"}[v]
	}
	if v, ok := in.Settings["web_ui"]; ok {
		attrs["httpd.cfg.enabled"] = v
	}
	if on(in.Settings, "intercom_allow", true) {
		attrs["voIpProt.SIP.alertInfo.1.value"] = "info=alert-autoanswer"
		attrs["voIpProt.SIP.alertInfo.1.class"] = "autoAnswer"
		attrs["voIpProt.SIP.intercom.alertInfo"] = "info=alert-autoanswer"
	}
	if in.WallpaperFile != "" {
		attrs["bg.color.selection"] = "2,1"
		attrs["bg.color.bm.1.name"] = in.WallpaperFile
	}
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(xml.Header + "<!-- Generated by SipDeck -->\n<polycomConfig>\n <sipdeck")
	for _, k := range keys {
		b.WriteString("\n  " + k + "=\"")
		xml.EscapeText(&b, []byte(attrs[k]))
		b.WriteString("\"")
	}
	b.WriteString("\n />\n</polycomConfig>\n")
	return b.String()
}

func polyMaster(mac string) string {
	return xml.Header + `<APPLICATION APP_FILE_PATH="" CONFIG_FILES="` + mac + `-sipdeck.cfg" MISC_FILES="" LOG_FILE_DIRECTORY="" OVERRIDES_DIRECTORY="" CONTACTS_DIRECTORY="" LICENSE_DIRECTORY=""/>` + "\n"
}

func generic(in Input) string {
	return fmt.Sprintf("# Manual setup for %s\nserver=%s\nport=%d\nusername=%s\nauth_username=%s\npassword=%s\n",
		cfgVal(in.Ext.Name), in.Server, in.Port, in.Ext.Number, in.Ext.Number, cfgVal(in.Ext.Secret))
}

// ---------------- HTTP server ----------------

type Server struct {
	Pictures *pictures.Store
	Store    *store.Store
	Allow    []netip.Prefix
	Server   func() string // PBX address phones should use
	Log      *slog.Logger
	Mobile   *mobile.Tokens
	// Door rings a doorbell from its webhook URL (POST /hooks/door/<key>).
	Door interface {
		RingByKey(ctx context.Context, key string) bool
		RingPicture(ctx context.Context, token string) ([]byte, bool)
		ServeVideoByKey(w http.ResponseWriter, r *http.Request, key string) bool
	}
	// CA is SipDeck's local certificate authority (DER), offered at
	// /sipdeck-ca.crt and /sipdeck-ca.mobileconfig so a phone can trust
	// SipDeck before it can open the HTTPS page without a warning. Nil = off.
	CA func() []byte
	// CAProfile wraps the CA in an iOS configuration profile.
	CAProfile func(der []byte) []byte
	// Ringtone returns a ringtone's phone-ready WAV (nil = none).
	Ringtone func(ctx context.Context, id string) ([]byte, error)
	// LookupMAC maps an address to a MAC through the ARP table; nil uses
	// discovery.LookupMAC.
	LookupMAC func(ip string) string

	guard guard
}

// denied records a wrong secret from ip and answers after a short delay.
func (s *Server) denied(ip netip.Addr) {
	if s.guard.fail(ip) && s.Log != nil {
		s.Log.Warn("provisioning: address blocked after repeated wrong secrets", "ip", ip.String(), "minutes", int(guardBlock.Minutes()))
	}
	time.Sleep(500 * time.Millisecond)
}

var (
	reYealink  = regexp.MustCompile(`^/([0-9a-fA-F]{12})\.cfg$`)
	reGS       = regexp.MustCompile(`^/cfg([0-9a-fA-F]{12})(\.xml)?$`)
	rePolyM    = regexp.MustCompile(`^/([0-9a-fA-F]{12})\.cfg$`)
	rePolyC    = regexp.MustCompile(`^/([0-9a-fA-F]{12})-sipdeck\.cfg$`)
	reCommon   = regexp.MustCompile(`^/(y0000000000[0-9a-f]{2}\.cfg|000000000000\.cfg|cfg\.xml)$`)
	reWall     = regexp.MustCompile(`^/wp-([0-9a-f]{12})-([0-9a-f]{16})\.jpg$`)
	reMobile   = regexp.MustCompile(`^/m/([A-Za-z0-9_-]{32})$`)
	reDoorHook = regexp.MustCompile(`^/hooks/door/([A-Za-z0-9_-]{32})$`)
	reDoorPic  = regexp.MustCompile(`^/door/pic/([a-f0-9]{32})\.jpg$`)
	reRingtone = regexp.MustCompile(`^/sipdeck-([a-f0-9]{16})\.wav$`)
	reDoorVid  = regexp.MustCompile(`^/door/video/([a-f0-9]{32})\.mjpg$`)
	rePB       = regexp.MustCompile(`^/pb/([0-9a-f]{24})/(phonebook|yealink)\.xml$`)
	rePolyDir  = regexp.MustCompile(`^/([0-9a-fA-F]{12})-directory\.xml$`)
	reHostHdr  = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}(:[0-9]{1,5})?$|^\[[0-9a-fA-F:.]{2,45}\](:[0-9]{1,5})?$`)
)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Never through the internet tunnel, whatever the allow list says
	// (cloudflared connects from loopback). Before anything is counted.
	if netguard.FromTunnel(r) {
		http.Error(w, "SipDeck's phone setup port can't be opened from the internet.", http.StatusForbidden)
		return
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !s.allowed(ip.Unmap()) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ip = ip.Unmap()
	if s.guard.blocked(ip) {
		http.Error(w, "too many wrong passwords; try again later", http.StatusTooManyRequests)
		return
	}
	// A doorbell press from Home Assistant (rest_command) or anything else
	// on the LAN. The key in the URL is the doorbell's secret.
	if m := reDoorHook.FindStringSubmatch(r.URL.Path); m != nil && r.Method == http.MethodPost {
		if s.Door == nil || !s.Door.RingByKey(r.Context(), m[1]) {
			s.denied(ip)
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Doorbell picture for a ringing phone, and live video for door phones.
	if m := reDoorPic.FindStringSubmatch(r.URL.Path); m != nil && s.Door != nil {
		jpg, ok := s.Door.RingPicture(r.Context(), m[1])
		if !ok {
			s.denied(ip)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(jpg)
		return
	}
	if m := reDoorVid.FindStringSubmatch(r.URL.Path); m != nil && s.Door != nil {
		if !s.Door.ServeVideoByKey(w, r, m[1]) {
			s.denied(ip)
			http.NotFound(w, r)
		}
		return
	}
	if s.CA != nil && (r.URL.Path == "/sipdeck-ca.crt" || r.URL.Path == "/sipdeck-ca.mobileconfig") {
		der := s.CA()
		if der == nil {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/sipdeck-ca.crt" {
			w.Header().Set("Content-Type", "application/x-x509-ca-cert")
			w.Header().Set("Content-Disposition", `attachment; filename="sipdeck-ca.crt"`)
			w.Write(der)
			return
		}
		w.Header().Set("Content-Type", "application/x-apple-aspen-config")
		w.Header().Set("Content-Disposition", `attachment; filename="sipdeck.mobileconfig"`)
		w.Write(s.CAProfile(der))
		return
	}
	path := r.URL.Path
	if len(path) > 64 {
		http.NotFound(w, r)
		return
	}
	ua := r.UserAgent()

	// One-time app setup links and the phone book carry their own secret
	// in the URL (apps and some phones can't send a password).
	if m := reMobile.FindStringSubmatch(path); m != nil {
		if !s.serveMobile(w, m[1]) {
			s.denied(ip)
			http.Error(w, "This setup link was already used or has expired. Make a new QR code in SipDeck.", http.StatusNotFound)
		}
		return
	}
	if m := rePB.FindStringSubmatch(path); m != nil {
		if !s.servePhonebook(w, m[1], m[2]) {
			s.denied(ip)
			http.NotFound(w, r)
		}
		return
	}

	var mac, kind string
	if m := rePolyC.FindStringSubmatch(path); m != nil {
		mac, kind = m[1], "poly-config"
	} else if m := reYealink.FindStringSubmatch(path); m != nil {
		mac, kind = m[1], "mac-cfg"
	} else if m := reGS.FindStringSubmatch(path); m != nil {
		mac, kind = m[1], "grandstream"
	} else if m := reWall.FindStringSubmatch(path); m != nil {
		mac, kind = m[1], "wallpaper"
	} else if m := rePolyDir.FindStringSubmatch(path); m != nil {
		mac, kind = m[1], "poly-directory"
	} else if reRingtone.MatchString(path) {
		kind = "ringtone"
	} else if reCommon.MatchString(path) {
		kind = "common"
	} else {
		http.NotFound(w, r)
		return
	}
	mac = store.NormalizeMAC(mac)
	if mac == "" && kind != "common" && kind != "ringtone" {
		http.NotFound(w, r)
		return
	}
	if mac == "" {
		mac = s.lookupMAC(ip.String())
	}
	// Discovery happens before auth: knowing a phone exists is not secret,
	// and lets an un-configured phone show up in the UI.
	discovery.Record(s.Store, "provisioning", ip.String(), mac, ua)

	// Files with no MAC in their name belong to whichever phone is asking.
	subject := mac
	if subject == "" {
		s.Store.Read(func(st *store.State) {
			for _, p := range st.Phones {
				if p.IP == ip.String() {
					subject = p.MAC
				}
			}
		})
	}
	u, pw, hasAuth := r.BasicAuth()
	var creds store.Provisioning
	var how access
	now := time.Now()
	s.Store.Read(func(st *store.State) {
		creds = st.Provisioning
		how = decide(st, creds, u, pw, hasAuth, ip.String(), subject, kind == "mac-cfg" || kind == "grandstream" || kind == "poly-config", now, s.lookupMAC)
	})
	if how == accessDenied {
		// Phones ask once without a password to get the challenge; only
		// a wrong password counts towards blocking.
		if hasAuth {
			s.denied(ip)
		} else {
			time.Sleep(100 * time.Millisecond)
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="SipDeck provisioning"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if how == accessOwn && subject != "" {
		// The phone has moved to its own password: the window is done.
		s.Store.Update(false, func(st *store.State) error {
			for i := range st.Phones {
				if st.Phones[i].MAC == subject && st.Phones[i].FilePass != "" {
					st.Phones[i].FileUsed = true
				}
			}
			kept := st.SetupWindows[:0]
			for _, sw := range st.SetupWindows {
				if sw.MAC != subject {
					kept = append(kept, sw)
				}
			}
			st.SetupWindows = kept
			return nil
		})
	}
	if how != accessWindow {
		s.guard.ok(ip)
	}
	if kind == "common" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("#!version:1.0.0.1\n## SipDeck: per-phone settings are in <mac>.cfg\n"))
		return
	}
	if kind == "wallpaper" {
		s.serveWallpaper(w, r, mac, reWall.FindStringSubmatch(path)[2])
		return
	}
	if kind == "ringtone" {
		s.serveRingtone(w, r, reRingtone.FindStringSubmatch(path)[1])
		return
	}
	if kind == "poly-directory" {
		var body string
		s.Store.Read(func(st *store.State) { body = PolyDirectory(Phonebook(st)) })
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(body))
		return
	}

	var in Input
	var found, hasExt bool
	s.Store.Read(func(st *store.State) {
		for _, ph := range st.Phones {
			if ph.MAC == mac {
				found = true
				in, hasExt = BuildInput(st, ph, s.Server())
			}
		}
	})
	if !found || !hasExt {
		http.NotFound(w, r)
		return
	}
	if reHostHdr.MatchString(r.Host) {
		// Pictures and ringtones are fetched with the phone's own login once
		// it has one, so the shared password can stop working for it.
		login := creds.Username + ":" + creds.Password
		if in.Phone.FilePass != "" {
			login = in.Phone.FileUser + ":" + in.Phone.FilePass
		}
		in.SetWallpaper("http://" + login + "@" + r.Host)
		in.SetRingtone("http://" + login + "@" + r.Host)
		in.Phonebook = "http://" + r.Host + "/pb/" + PhonebookKey(creds)
		in.DoorBase = "http://" + r.Host
	}
	var body, ctype string
	switch {
	case in.Phone.Vendor == "poly" && kind == "mac-cfg":
		body, ctype = polyMaster(mac), "application/xml"
	case in.Phone.Vendor == "poly" && kind == "poly-config":
		body, ctype = Render(in)
	case in.Phone.Vendor == "grandstream" && kind == "grandstream":
		body, ctype = Render(in)
	case in.Phone.Vendor == "yealink" && kind == "mac-cfg":
		body, ctype = Render(in)
	default:
		http.NotFound(w, r)
		return
	}
	now = time.Now()
	s.Store.Update(false, func(st *store.State) error {
		for i := range st.Phones {
			if st.Phones[i].MAC == mac {
				st.Phones[i].LastProvisioned = &now
				st.Phones[i].IP = ip.String()
			}
		}
		return nil
	})
	s.Log.Info("phone provisioned", "mac", mac, "ip", ip.String())
	w.Header().Set("Content-Type", ctype)
	w.Write([]byte(body))
}

func (s *Server) lookupMAC(ip string) string {
	if s.LookupMAC != nil {
		return s.LookupMAC(ip)
	}
	return discovery.LookupMAC(ip)
}

func (s *Server) allowed(ip netip.Addr) bool {
	for _, p := range s.Allow {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) serveWallpaper(w http.ResponseWriter, r *http.Request, mac, pic string) {
	var ph store.Phone
	found := false
	s.Store.Read(func(st *store.State) {
		for _, p := range st.Phones {
			if p.MAC == mac && p.Wallpaper == pic {
				ph, found = p, true
			}
		}
	})
	if !found || s.Pictures == nil {
		http.NotFound(w, r)
		return
	}
	pw, ph2, ok := pictures.ScreenSize(ph.Vendor, ph.Model)
	if !ok {
		pw, ph2 = 480, 272
	}
	b, err := s.Pictures.Render(pic, pw, ph2)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Write(b)
}

func (s *Server) serveRingtone(w http.ResponseWriter, r *http.Request, id string) {
	ok := false
	s.Store.Read(func(st *store.State) {
		for _, m := range st.Media {
			if m.ID == id && m.Category == "ringtone" {
				ok = true
			}
		}
	})
	if !ok || s.Ringtone == nil {
		http.NotFound(w, r)
		return
	}
	b, err := s.Ringtone(r.Context(), id)
	if err != nil {
		s.Log.Warn("ringtone for a phone failed", "err", err)
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Write(b)
}

func (s *Server) servePhonebook(w http.ResponseWriter, key, kind string) bool {
	var body string
	ok := false
	s.Store.Read(func(st *store.State) {
		if subtle.ConstantTimeCompare([]byte(key), []byte(PhonebookKey(st.Provisioning))) != 1 {
			return
		}
		ok = true
		es := Phonebook(st)
		if kind == "yealink" {
			body = YealinkPhonebook(es)
		} else {
			body = GrandstreamPhonebook(es)
		}
	})
	if !ok {
		return false
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Write([]byte(body))
	return true
}

func (s *Server) serveMobile(w http.ResponseWriter, tok string) bool {
	if s.Mobile == nil {
		return false
	}
	extID, host, transport, ok := s.Mobile.Take(tok)
	var body string
	if ok {
		ok = false
		s.Store.Read(func(st *store.State) {
			for _, e := range st.Extensions {
				if e.ID == extID {
					body, ok = mobile.LinphoneXML(e, host, st.Settings.SIPPort, transport), true
				}
			}
		})
	}
	if !ok {
		return false
	}
	s.Log.Info("phone app set up by QR", "extension_id", extID)
	w.Header().Set("Content-Type", "application/xml")
	w.Write([]byte(body))
	return true
}
