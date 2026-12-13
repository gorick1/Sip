package texting

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

const webhookSkew = 5 * time.Minute

var (
	// A message that is only one of these stops texts.
	stopWords = map[string]bool{"STOP": true, "STOPALL": true, "STOP ALL": true, "UNSUBSCRIBE": true, "CANCEL": true, "END": true, "QUIT": true, "REVOKE": true, "OPTOUT": true, "OPT OUT": true}
	// A message that starts with one of these does too ("stop texting me").
	stopFirst  = map[string]bool{"STOP": true, "STOPALL": true, "UNSUBSCRIBE": true, "REVOKE": true, "OPTOUT": true}
	startWords = map[string]bool{"START": true, "UNSTOP": true}
)

type telnyxEvent struct {
	Data struct {
		ID        string `json:"id"`
		EventType string `json:"event_type"`
		Payload   struct {
			ID        string `json:"id"`
			Direction string `json:"direction"`
			From      struct {
				Number string `json:"phone_number"`
			} `json:"from"`
			To []struct {
				Number string `json:"phone_number"`
				Status string `json:"status"`
			} `json:"to"`
			Text  string `json:"text"`
			Media []struct {
				URL string `json:"url"`
			} `json:"media"`
		} `json:"payload"`
	} `json:"data"`
}

// verify checks Telnyx's signature over timestamp + "|" + body.
func verify(r *http.Request, body []byte, publicKey string, now time.Time) bool {
	raw, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get("telnyx-signature-ed25519"))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	ts := r.Header.Get("telnyx-timestamp")
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if d := now.Sub(time.Unix(sec, 0)); d > webhookSkew || d < -webhookSkew {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(raw), []byte(ts+"|"+string(body)), sig)
}

// TelnyxWebhook receives Telnyx's events on the public door. Nothing is
// stored, forwarded or remembered until the signature checks out.
func (s *Sender) TelnyxWebhook(publicKey func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		key := publicKey()
		if key == "" || !verify(r, body, key, s.now()) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var ev telnyxEvent
		if json.Unmarshal(body, &ev) != nil || ev.Data.ID == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if !s.Msgs.Claim(ev.Data.ID) {
			w.WriteHeader(http.StatusOK) // Telnyx retries; the first one counted
			return
		}
		p := ev.Data.Payload
		switch ev.Data.EventType {
		case "message.received":
			if len(p.To) > 0 && p.Direction != "outbound" {
				house := p.To[0].Number
				st := s.State()
				for _, t := range p.To { // a group text may list other numbers first
					if houseNumber(st, t.Number) {
						house = t.Number
						break
					}
				}
				text := p.Text
				if strings.TrimSpace(text) == "" && len(p.Media) > 0 {
					text = "(picture)"
				}
				if err := s.incoming(r.Context(), p.From.Number, house, p.ID, text); err != nil {
					s.Msgs.Release(ev.Data.ID)
					http.Error(w, "try again later", http.StatusServiceUnavailable) // Telnyx retries
					return
				}
			}
		case "message.sent", "message.finalized":
			if len(p.To) > 0 {
				if st := mapStatus(p.To[0].Status); st != "" {
					s.Msgs.Update(p.ID, st)
				}
			}
		}
		if err := s.Msgs.MarkSeen(ev.Data.ID); err != nil {
			s.Msgs.Release(ev.Data.ID)
			http.Error(w, "try again later", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

func mapStatus(s string) string {
	switch s {
	case "queued", "sending":
		return "sending"
	case "sent":
		return "sent"
	case "delivered":
		return "delivered"
	case "sending_failed", "delivery_failed", "delivery_unconfirmed":
		return "failed"
	}
	return ""
}

// keyword says whether a text is STOP-like (+1), START-like (-1) or neither.
// exact is false when the text only starts with a stop word ("stop by at 5").
func keyword(text string) (kw int, exact bool) {
	t := strings.ToUpper(strings.TrimSpace(text))
	t = strings.TrimRight(t, ".!?, ")
	t = strings.Join(strings.Fields(t), " ")
	if stopWords[t] {
		return 1, true
	}
	if startWords[t] {
		return -1, true
	}
	first, _, _ := strings.Cut(t, " ")
	first = strings.Trim(first, ".!?,;:")
	if stopFirst[first] {
		return 1, false
	}
	return 0, false
}

// incoming handles one received text. STOP and START count whatever
// SipDeck's settings say (texting off, number not listed): the opt-out is
// recorded and nothing else is kept. An error means "ask again later".
func (s *Sender) incoming(ctx context.Context, other, house, providerID, text string) error {
	kw, exact := keyword(text)
	if !store.ValidE164(other) {
		return nil
	}
	if d := s.Msgs.Damaged(); d != "" {
		// Keep a STOP even now: on the saved people, and in memory until the
		// file loads again. Telnyx is asked to retry.
		if kw == 1 {
			s.Msgs.AddPending(other)
			s.markPeople(other, true)
		}
		return errors.New(d)
	}
	st := s.State()
	listed := st.TextingReady() && houseNumber(st, house)
	text = clip(text, 4000)
	person := ""
	if p := PersonByCell(st, other); p != nil {
		person = p.ID
	}
	var m Message
	again := false // a retry of a text that was stored already
	if listed {
		if s.Msgs.HasIncoming(providerID) {
			again = true
		} else {
			var err error
			m, err = s.Msgs.Add(Message{Conv: ConvID(house, other), Dir: "in", House: house, Other: other, Text: text, Status: "received", ProviderID: providerID, Person: person})
			if err != nil {
				return err
			}
		}
	}
	switch {
	case kw == 1:
		if err := s.setStopped(other, true); err != nil {
			return err
		}
		s.audit(ctx, "Texts stopped", Pretty(other)+" replied STOP")
		if exact {
			return nil
		}
		// "Stop by at five": opted out to be safe, and the text still goes on.
	case kw == -1:
		if err := s.setStopped(other, false); err != nil {
			return err
		}
		s.audit(ctx, "Texts started again", Pretty(other)+" replied START")
		return nil
	}
	if !listed {
		s.mu.Lock()
		if s.ignored == nil {
			s.ignored = map[string]bool{}
		}
		first := !s.ignored[house]
		s.ignored[house] = true
		s.mu.Unlock()
		if first {
			s.audit(ctx, "Ignored a text", "to a number that isn't set up for texting")
		}
		return nil
	}
	// A saved person's own texts aren't passed on, and neither is anything
	// from one of our own numbers: that is how forwards would bounce.
	if again || person != "" || houseNumber(st, other) {
		return nil
	}
	forward := func() { s.Forward(context.WithoutCancel(ctx), m) }
	if s.Async {
		go forward()
	} else {
		forward()
	}
	return nil
}

// markPeople sets the STOP flag on the saved people with this cell.
func (s *Sender) markPeople(number string, stopped bool) error {
	if s.Update == nil {
		return nil
	}
	return s.Update(func(st *store.State) error {
		for i := range st.Extensions {
			if st.Extensions[i].Cell == number {
				st.Extensions[i].TextsStopped = stopped
			}
		}
		return nil
	})
}

// setStopped records STOP or START for a number and for the people who own it.
func (s *Sender) setStopped(number string, stopped bool) error {
	if err := s.Msgs.SetOptOut(number, stopped); err != nil {
		return err
	}
	return s.markPeople(number, stopped)
}
