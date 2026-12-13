package calls

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/store"
)

// Channel is one leg of a live call.
type Channel struct {
	Channel   string `json:"channel"`
	State     string `json:"state"`
	Endpoint  string `json:"endpoint,omitempty"`
	Number    string `json:"number"`
	Name      string `json:"name,omitempty"`
	Connected string `json:"connected,omitempty"`
	ConnName  string `json:"connected_name,omitempty"`
	Exten     string `json:"exten,omitempty"`
	App       string `json:"app,omitempty"`
	Seconds   int    `json:"seconds"`
	Bridged   bool   `json:"bridged"`
	Uniqueid  string `json:"-"`
	bridge    string // who is talking to whom
}

// Call groups the channels that share a Linkedid.
type Call struct {
	ID        string    `json:"id"`
	Direction string    `json:"direction"`
	Seconds   int       `json:"seconds"`
	Channels  []Channel `json:"channels"`
}

// Lister is the AMI subset Live needs.
type Lister interface {
	List(ctx context.Context, action string, fields ami.Message) ([]ami.Message, error)
	Action(ctx context.Context, action string, fields ami.Message) (ami.Message, error)
}

// ValidChannel accepts only Asterisk channel names SipDeck creates.
var reChannel = regexp.MustCompile(`^(PJSIP/[A-Za-z0-9_.+-]{1,80}|Local/[A-Za-z0-9_.@+*#-]{1,80};[12])$`)

func ValidChannel(s string) bool { return reChannel.MatchString(s) }

// Live returns the calls in progress, longest first.
func Live(ctx context.Context, a Lister) ([]Call, error) {
	evs, err := a.List(ctx, "CoreShowChannels", nil)
	if err != nil {
		return nil, err
	}
	byID := map[string]*Call{}
	var order []string
	for _, e := range evs {
		if e["Event"] != "CoreShowChannel" {
			continue
		}
		ch := Channel{
			Channel:   clip(e["Channel"], 120),
			State:     clip(e["ChannelStateDesc"], 20),
			Number:    clip(e["CallerIDNum"], 40),
			Name:      clip(e["CallerIDName"], 60),
			Connected: clip(e["ConnectedLineNum"], 40),
			ConnName:  clip(e["ConnectedLineName"], 60),
			Exten:     clip(e["Exten"], 40),
			App:       clip(e["Application"], 40),
			Seconds:   hms(e["Duration"]),
			Bridged:   e["BridgeId"] != "",
			Uniqueid:  e["Uniqueid"],
			bridge:    e["BridgeId"],
		}
		ch.Endpoint = chanEndpoint(ch.Channel)
		for _, p := range []*string{&ch.Number, &ch.Name, &ch.Connected, &ch.ConnName} {
			if *p == "<unknown>" {
				*p = ""
			}
		}
		id := e["Linkedid"]
		if id == "" {
			id = e["Uniqueid"]
		}
		c := byID[id]
		if c == nil {
			c = &Call{ID: clip(id, 64)}
			byID[id] = c
			order = append(order, id)
		}
		c.Channels = append(c.Channels, ch)
	}
	out := make([]Call, 0, len(order))
	for _, id := range order {
		c := byID[id]
		// The channel that started the call first.
		sort.SliceStable(c.Channels, func(i, j int) bool {
			if (c.Channels[i].Uniqueid == id) != (c.Channels[j].Uniqueid == id) {
				return c.Channels[i].Uniqueid == id
			}
			return c.Channels[i].Seconds > c.Channels[j].Seconds
		})
		c.Direction = "internal"
		for _, ch := range c.Channels {
			if ch.Seconds > c.Seconds {
				c.Seconds = ch.Seconds
			}
		}
		for i, ch := range c.Channels {
			if strings.HasPrefix(ch.Endpoint, "trunk-") {
				if i == 0 {
					c.Direction = "in"
				} else if c.Direction == "internal" {
					c.Direction = "out"
				}
			}
			if i == 0 && strings.Contains(ch.Channel, "@sipdeck-door-") {
				c.Direction = "door"
			}
		}
		out = append(out, *c)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seconds > out[j].Seconds })
	return out, nil
}

func hms(s string) int {
	p := strings.Split(s, ":")
	n := 0
	for _, x := range p {
		v, err := strconv.Atoi(x)
		if err != nil {
			return 0
		}
		n = n*60 + v
	}
	return n
}

// ErrNotParkable: only a call talking to a house phone has a phone to ring
// back if nobody takes it.
var ErrNotParkable = errors.New("Only a call that's talking to a phone can be parked.")

// ErrNoChannel means the channel is not (or no longer) up.
var ErrNoChannel = errors.New("that call has ended")

// present checks that channel is up. phone is the channel of the house phone
// it is talking to, or "".
func present(ctx context.Context, a Lister, channel string) (phone string, err error) {
	if !ValidChannel(channel) {
		return "", errors.New("invalid channel")
	}
	calls, err := Live(ctx, a)
	if err != nil {
		return "", err
	}
	found, bridge := false, ""
	for _, c := range calls {
		for _, ch := range c.Channels {
			if ch.Channel == channel {
				found, bridge = true, ch.bridge
			}
		}
	}
	if !found {
		return "", ErrNoChannel
	}
	for _, c := range calls {
		for _, ch := range c.Channels {
			if phone == "" && bridge != "" && ch.bridge == bridge && ch.Channel != channel && ValidChannel(ch.Channel) && store.ValidExtNum(ch.Endpoint) {
				phone = ch.Channel
			}
		}
	}
	return phone, nil
}

// Hangup ends one channel of a live call.
func Hangup(ctx context.Context, a Lister, channel string) error {
	if _, err := present(ctx, a, channel); err != nil {
		return err
	}
	m, err := a.Action(ctx, "Hangup", ami.Message{"Channel": channel, "Cause": "16"})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return errors.New("Asterisk refused: " + clip(m["Message"], 100))
	}
	return nil
}

var reTarget = regexp.MustCompile(`^[0-9*#+]{1,20}$`)

// ValidTarget accepts an extension, feature code or phone number.
func ValidTarget(s string) bool { return reTarget.MatchString(s) }

// Transfer sends channel to number as if an extension had dialled it; the
// party it was talking to is hung up. park is the park code, or "" when call
// park is off.
func Transfer(ctx context.Context, a Lister, channel, number, park string, outside bool) error {
	if !ValidTarget(number) {
		return errors.New("enter an extension or phone number")
	}
	phone, err := present(ctx, a, channel)
	if err != nil {
		return err
	}
	parking := park != "" && number == park
	if parking && phone == "" {
		return ErrNotParkable
	}
	// Outbound routes only run for channels that carry SIPDECK_OUTBOUND. Set it
	// only for an outside number; otherwise clear it, so a flag an earlier web
	// transfer left can't let whoever takes the caller send them out through
	// the line.
	vars := [][2]string{{"SIPDECK_OUTBOUND", ""}}
	if outside {
		vars[0][1] = "1"
	}
	if parking {
		// As when the phone itself transfers: Park reads it to ring that phone
		// if nobody takes the call.
		vars = append(vars, [2]string{"BLINDTRANSFER", phone})
	}
	for _, v := range vars {
		if m, err := a.Action(ctx, "Setvar", ami.Message{"Channel": channel, "Variable": v[0], "Value": v[1]}); err != nil {
			return err
		} else if m["Response"] != "Success" {
			return ErrNoChannel
		}
	}
	m, err := a.Action(ctx, "Redirect", ami.Message{"Channel": channel, "Context": "sipdeck-internal", "Exten": number, "Priority": "1"})
	if err != nil {
		return err
	}
	if m["Response"] != "Success" {
		return errors.New("Asterisk refused: " + clip(m["Message"], 100))
	}
	return nil
}
