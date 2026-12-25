package provision

import (
	"encoding/xml"
	"strings"
	"testing"

	"github.com/gorick1/Sip/internal/store"
)

func input(vendor string) Input {
	return Input{
		Phone:    store.Phone{MAC: "805ec0112233", Vendor: vendor},
		Ext:      store.Extension{Number: "100", Name: "Kitchen & Co", Secret: "Abc123Abc123Abc"},
		Keys:     []store.Key{{Type: "blf", Value: "101"}, {Type: "speeddial", Value: "*200", Label: "AI"}},
		Settings: map[string]string{"timezone": "America/New_York", "admin_password": "PhoneAdmin99"},
		Server:   "192.168.1.10", Port: 5060, VMCode: "*97",
		Names: map[string]string{"101": "Bedroom"},
	}
}

func TestYealink(t *testing.T) {
	out, _ := Render(input("yealink"))
	for _, want := range []string{"account.1.user_name = 100", "account.1.password = Abc123Abc123Abc", "linekey.1.type = 16",
		"linekey.1.label = Bedroom", "linekey.2.type = 13", "local_time.time_zone = -5", "static.security.user_password = admin:PhoneAdmin99"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	in := input("yealink")
	in.Ext.Name = "x\naccount.2.enable = 1"
	out, _ = Render(in)
	if strings.Contains(out, "account.2.enable") {
		t.Error("newline injection reached Yealink config")
	}
}

func TestYealinkPickup(t *testing.T) {
	in := input("yealink")
	in.Keys = []store.Key{{Type: "blf", Value: "101"}, {Type: "blf", Value: "71"}}
	in.Pickup = map[string]string{"101": "*8101"}
	out, _ := Render(in)
	if !strings.Contains(out, "linekey.1.extension = *8101\n") || !strings.Contains(out, "linekey.2.extension = \n") {
		t.Errorf("pickup keys wrong:\n%s", out)
	}
	in.Pickup = nil
	out, _ = Render(in)
	if strings.Contains(out, "linekey.1.extension = *") || !strings.Contains(out, "linekey.1.extension = \n") || !strings.Contains(out, "linekey.2.extension = \n") {
		t.Errorf("pickup off should leave both empty:\n%s", out)
	}
}

func TestXMLVendorsAreWellFormed(t *testing.T) {
	for _, v := range []string{"grandstream", "poly"} {
		in := input(v)
		in.Ext.Name = `Evil"/><x a="`
		out, _ := Render(in)
		if err := xml.Unmarshal([]byte(out), new(any)); err != nil {
			// xml.Unmarshal into any isn't supported; walk tokens instead.
			d := xml.NewDecoder(strings.NewReader(out))
			for {
				_, err := d.Token()
				if err != nil {
					if err.Error() != "EOF" {
						t.Errorf("%s: malformed XML: %v", v, err)
					}
					break
				}
			}
		}
		if strings.Contains(out, `<x a=`) {
			t.Errorf("%s: markup injection", v)
		}
	}
}

func TestHAKeyIsYealinkURLKey(t *testing.T) {
	st := store.Defaults()
	e := store.Extension{ID: store.NewID(), Number: "101", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 1}
	st.Extensions = []store.Extension{e}
	st.Settings.HAURL = "http://homeassistant.local:8123"
	st.HAActions = []store.HAAction{{ID: store.NewID(), Name: "Goodnight", Code: "*901", WebhookID: "-MyExistingHook_1"}}
	ph := store.Phone{ID: store.NewID(), MAC: "805ec0aabbcc", Vendor: "yealink", ExtensionID: e.ID,
		KeyOverrides: []store.Key{{Type: "ha", Value: "*901", Label: "Goodnight"}}}
	st.Phones = []store.Phone{ph}
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	in, _ := BuildInput(st, ph, "192.168.1.10")
	out, _ := Render(in)
	for _, want := range []string{"linekey.1.type = 17", "linekey.1.value = http://homeassistant.local:8123/api/webhook/-MyExistingHook_1?extension=101&phone=805ec0aabbcc"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	// Grandstream has no URL key: it dials the code instead.
	ph.Vendor = "grandstream"
	in, _ = BuildInput(st, ph, "192.168.1.10")
	out, _ = Render(in)
	if !strings.Contains(out, "<P303>*901</P303>") {
		t.Errorf("grandstream should speed-dial the code:\n%s", out)
	}
}

func TestYealinkDoorbell(t *testing.T) {
	doors := []DoorPhone{{Name: "Front Door", Number: "199", UnlockPin: "#", VideoKey: strings.Repeat("a", 32)}, {Name: "Back Gate", Number: "198", VideoKey: strings.Repeat("b", 32)}}
	render := func(model string) string {
		in := input("yealink")
		in.Phone.Model = model
		in.Doors, in.DoorBase = doors, "http://192.168.1.10:8088"
		out, _ := Render(in)
		return out
	}
	// colour desk phones show the ring picture; no door-phone video
	t54 := render("SIP-T54W")
	if !strings.Contains(t54, "account.1.picture_info_enable = 1") || strings.Contains(t54, "features.doorphone") {
		t.Errorf("T54W:\n%s", t54)
	}
	// black-and-white screens get neither
	if t31 := render("SIP-T31P"); strings.Contains(t31, "picture_info_enable") || strings.Contains(t31, "doorphone") {
		t.Error("T31P got doorbell pictures")
	}
	// Android video phones: each doorbell is a door phone with live video
	t58 := render("SIP-T58W Pro")
	for _, want := range []string{"account.1.picture_info_enable = 1",
		"features.doorphone.1.device_model = 3", "features.doorphone.1.display_name = Front Door", "features.doorphone.1.phone_number = 199",
		"features.doorphone.1.unlock_pin = #", "features.doorphone.1.video.stream.httpurl = http://192.168.1.10:8088/door/video/" + strings.Repeat("a", 32) + ".mjpg",
		"features.doorphone.1.autovideoview.enable = 1", "features.doorphone.2.phone_number = 198", "features.doorphone.2.unlock_pin = \n"} {
		if !strings.Contains(t58, want) {
			t.Errorf("T58 missing %q", want)
		}
	}
	if strings.Contains(t58, "features.doorphone.amount") {
		t.Error("amount set for two doorbells (default is 2)")
	}
	// without an HTTP base (served over HTTPS), no video address
	in := input("yealink")
	in.Phone.Model, in.Doors = "VP59", doors
	if out, _ := Render(in); strings.Contains(out, "doorphone") {
		t.Error("door phone without a video address")
	}
}

func TestYealinkRingtone(t *testing.T) {
	st := store.Defaults()
	rt := store.Media{ID: store.NewID(), Name: "Bells", Category: "ringtone"}
	moh := store.Media{ID: store.NewID(), Name: "Song", Category: "moh"}
	st.Media = []store.Media{rt, moh}
	ext := store.Extension{ID: store.NewID(), Number: "100", Name: "Kitchen", Secret: "Abc123Abc123Abc"}
	st.Extensions = []store.Extension{ext}
	ph := store.Phone{MAC: "805ec0112233", Vendor: "yealink", ExtensionID: ext.ID, Settings: map[string]string{"ringtone": rt.ID}}
	in, _ := BuildInput(st, ph, "192.168.1.10")
	in.SetRingtone("http://u:p@192.168.1.10:8088")
	out, _ := Render(in)
	for _, want := range []string{"ringtone.url = http://u:p@192.168.1.10:8088/sipdeck-" + rt.ID + ".wav",
		"phone_setting.ring_type = Custom:sipdeck-" + rt.ID + ".wav"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "Ring"+rt.ID) {
		t.Error("media id used as a built-in ring")
	}
	// not a ringtone (or deleted): the phone keeps its own ring
	ph.Settings["ringtone"] = moh.ID
	in, _ = BuildInput(st, ph, "192.168.1.10")
	in.SetRingtone("http://u:p@192.168.1.10:8088")
	if out, _ := Render(in); strings.Contains(out, "ring_type") || strings.Contains(out, "ringtone.url") {
		t.Errorf("non-ringtone media used:\n%s", out)
	}
	ph.Settings["ringtone"] = "3"
	in, _ = BuildInput(st, ph, "192.168.1.10")
	if out, _ := Render(in); !strings.Contains(out, "phone_setting.ring_type = Ring3.wav") {
		t.Error("built-in ring lost")
	}
}

func TestYealinkPickupFromState(t *testing.T) {
	st := store.Defaults()
	for i := range st.FeatureCodes {
		st.FeatureCodes[i].Enabled = true
	}
	mk := func(n string) store.Extension {
		return store.Extension{ID: store.NewID(), Number: n, Name: "E" + n, Secret: "Abc123Abc123Abc"}
	}
	st.Extensions = []store.Extension{mk("100"), mk("101"), mk("0201")}
	st.FeatureCodes = append(st.FeatureCodes, store.FeatureCode{Code: "*8101", Name: "x", Action: "dest", Enabled: true})
	ph := store.Phone{MAC: "805ec0112233", Vendor: "yealink", ExtensionID: st.Extensions[0].ID}
	in, ok := BuildInput(st, ph, "192.168.1.10")
	if !ok {
		t.Fatal("no input")
	}
	in.Keys = []store.Key{{Type: "blf", Value: "0201"}, {Type: "blf", Value: "101"}, {Type: "blf", Value: "71"}}
	out, _ := Render(in)
	for _, want := range []string{"linekey.1.extension = **0201\n", "linekey.2.extension = **101\n", "linekey.3.extension = \n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestYealinkPark(t *testing.T) {
	in := input("yealink")
	in.Keys = []store.Key{{Type: "park", Label: "Park"}, {Type: "blf", Value: "71", Label: "Parked 1"}}
	in.Park = "*70"
	out, _ := Render(in)
	for _, want := range []string{"features.call_park.park_mode = 2\n", "linekey.1.type = 10\n", "linekey.1.value = *70\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	out, _ = Render(input("yealink"))
	if strings.Contains(out, "call_park") {
		t.Error("no park key, no park setting")
	}
}

func TestParkKeyUsesCurrentCode(t *testing.T) {
	build := func(code string, on bool, value string) string {
		st := store.Defaults()
		for i := range st.FeatureCodes {
			if st.FeatureCodes[i].Action == "park" {
				st.FeatureCodes[i].Code, st.FeatureCodes[i].Enabled = code, on
			}
		}
		e := store.Extension{ID: store.NewID(), Number: "101", Name: "Kitchen", Secret: "Abcdefgh1234xyz", Codecs: []string{"ulaw"}, MaxContacts: 1}
		st.Extensions = []store.Extension{e}
		ph := store.Phone{ID: store.NewID(), MAC: "805ec0aabbcc", Vendor: "yealink", ExtensionID: e.ID,
			KeyOverrides: []store.Key{{Type: "park", Value: value, Label: "Park"}}}
		st.Phones = []store.Phone{ph}
		if err := st.Validate(); err != nil {
			t.Fatal(err)
		}
		in, _ := BuildInput(st, ph, "192.168.1.10")
		out, _ := Render(in)
		return out
	}
	if out := build("*71", true, ""); !strings.Contains(out, "linekey.1.type = 10\n") || !strings.Contains(out, "linekey.1.value = *71\n") {
		t.Errorf("changed code, empty key:\n%s", out)
	}
	if out := build("*71", true, "*70"); !strings.Contains(out, "linekey.1.value = *71\n") || strings.Contains(out, "*70") {
		t.Errorf("stale stored *70 must not be used:\n%s", out)
	}
	out := build("*70", false, "*70")
	if !strings.Contains(out, "linekey.1.type = 0\n") || !strings.Contains(out, "linekey.1.value = \n") || strings.Contains(out, "call_park") {
		t.Errorf("park off should leave an empty key:\n%s", out)
	}
}

func TestOldServersAreCleared(t *testing.T) {
	out, _ := Render(input("grandstream"))
	for _, p := range []string{"P48", "P2312", "P2333"} {
		if !strings.Contains(out, "<"+p+"></"+p+">") {
			t.Errorf("grandstream: %s isn't cleared", p)
		}
	}
	in := input("grandstream")
	in.Settings = map[string]string{"web_ui": "0"}
	if out, _ = Render(in); !strings.Contains(out, "<P1650>2</P1650>") {
		t.Error("grandstream: the web page isn't turned off")
	}
	out, _ = Render(input("yealink"))
	for _, l := range []string{"account.1.sip_server.2.address = \n", "account.1.outbound_proxy_enable = 0\n"} {
		if !strings.Contains(out, l) {
			t.Errorf("yealink: missing %q", l)
		}
	}
}

// A conference phone gets its line, but none of the numbers its own pages
// don't have, and its own number for fetching the phone book by HTTP.
func TestGrandstreamConferencePhone(t *testing.T) {
	in := input("grandstream")
	in.Phone.Model = "GAC2500"
	in.Settings = map[string]string{"web_ui": "0"}
	in.Phonebook = "http://192.0.2.1:8088/book"
	in.Wallpaper = "http://192.0.2.1:8088/w.jpg"
	out, _ := Render(in)
	for _, want := range []string{"<P271>1</P271>", "<P35>" + in.Ext.Number + "</P35>", "<P330>2</P330>"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	for _, p := range []string{"<P1650>", "<P298>", "<P2916>", "<P323>", "<P302>"} {
		if strings.Contains(out, p) {
			t.Errorf("%s has no known meaning on this phone", p)
		}
	}
}
