package phonesetup

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gorick1/Sip/internal/phones"
	"github.com/gorick1/Sip/internal/store"
)

// yealinkKey maps Yealink's linekey type numbers to SipDeck key types.
var yealinkKey = map[string]string{
	"15": "line", "16": "blf", "13": "speeddial", "10": "park", "12": "voicemail",
	"5": "dnd", "14": "intercom", "24": "page",
}

// ImportButtons turns a phone's buttons into SipDeck keys. A button that is
// not set is skipped silently; one SipDeck can't carry over is returned by
// name so the page can say so.
func ImportButtons(vendor string, buttons []phones.Button, actions []store.HAAction) (keys []store.Key, notCarried []string) {
	if vendor != "yealink" {
		return nil, nil
	}
	sorted := append([]phones.Button(nil), buttons...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Index < sorted[j].Index })
	at := map[int]store.Key{}
	max := 0
	for _, b := range sorted {
		if b.Index < 1 || b.Index > 64 || b.Type == "" || b.Type == "0" {
			continue
		}
		name := b.Label
		if name == "" {
			name = "Button " + strconv.Itoa(b.Index)
		}
		if t, ok := yealinkKey[b.Type]; ok {
			k, fits := fitKey(store.Key{Type: t, Value: b.Value, Label: b.Label})
			if !fits {
				notCarried = append(notCarried, name)
				continue
			}
			at[b.Index] = k
		} else if b.Type == "17" && strings.Contains(b.Value, "/api/webhook/") {
			// A Home Assistant webhook keeps its URL, or the code of the
			// SipDeck button that already calls it.
			v := b.Value
			for _, a := range actions {
				if a.WebhookID != "" && strings.Contains(b.Value, "/api/webhook/"+a.WebhookID) {
					v = a.Code
				}
			}
			k, fits := fitKey(store.Key{Type: "ha", Value: v, Label: b.Label})
			if !fits {
				// A webhook SipDeck has no button for can't be carried over.
				notCarried = append(notCarried, name)
				continue
			}
			at[b.Index] = k
		} else {
			notCarried = append(notCarried, name)
			continue
		}
		if b.Index > max {
			max = b.Index
		}
	}
	for i := 1; i <= max; i++ {
		k, ok := at[i]
		if !ok {
			k = store.Key{Type: "none"}
		}
		keys = append(keys, k)
	}
	return keys, notCarried
}

var (
	keyValue = regexp.MustCompile(`^[0-9*#+]{1,32}$`)
	// An extension number, with or without the usual intercom code.
	intercomValue = regexp.MustCompile(`^(?:\*80)?([0-9]{2,6})$`)
	badLabel      = regexp.MustCompile(`[^A-Za-z0-9 ._'&/-]`)
)

// fitKey makes an imported key something SipDeck accepts: the label cleaned
// and shortened, the value dropped where the type takes none. It reports false
// when the type needs a value the phone's button doesn't have in that form.
func fitKey(k store.Key) (store.Key, bool) {
	k.Label = strings.TrimSpace(badLabel.ReplaceAllString(k.Label, ""))
	if len(k.Label) > 24 {
		k.Label = strings.TrimSpace(k.Label[:24])
	}
	switch k.Type {
	case "intercom":
		// Other systems put the intercom code in front (*80203); SipDeck keeps
		// the extension and adds its own code.
		m := intercomValue.FindStringSubmatch(strings.TrimSpace(k.Value))
		if m == nil {
			return k, false
		}
		k.Value = m[1]
	case "blf", "speeddial", "dtmf", "page", "ha":
		if !keyValue.MatchString(k.Value) {
			return k, false
		}
	case "park":
		if k.Value != "" && !keyValue.MatchString(k.Value) {
			k.Value = ""
		}
	default:
		k.Value = ""
	}
	return k, true
}
