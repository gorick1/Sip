package store

import "fmt"

// A wake-up call path is a set of steps, laid out on the map: each plays its
// recording and then goes to the next step, or, for the kinds with keys, to
// the step its key leads to. Start is the first step after the wake-up code.
type WakeStep struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Prompt string `json:"prompt,omitempty"` // media id; blank = the general prompt or a built-in sound
	// GreetingFrom is the text "Write from choices" drafted for a step with
	// keys; a different draft today means the recording is out of date.
	GreetingFrom string       `json:"greeting_from,omitempty"`
	Next         string       `json:"next,omitempty"` // step id; blank = hang up
	Options      []StepOption `json:"options,omitempty"`
}

// StepOption is one key of a step with keys. Next is where it goes (blank =
// the step's own Next). Sound steps set Character or Music; ring-or-speaker
// steps set Delivery.
type StepOption struct {
	Digit     string `json:"digit"`
	Next      string `json:"next,omitempty"`
	Character string `json:"character,omitempty"`
	Music     string `json:"music,omitempty"`
	Delivery  string `json:"delivery,omitempty"` // ring|speaker
}

// The kinds of step.
const (
	StepPlay     = "play"     // play a recording
	StepMenu     = "menu"     // keys lead to different steps
	StepTime     = "time"     // enter the time as four digits
	StepAMPM     = "ampm"     // 1 = AM, 2 = PM (skipped for 13:00-23:59 and 00:xx)
	StepRepeat   = "repeat"   // 1 once, 2 daily, 3 weekdays
	StepConfirm  = "confirm"  // save the call, play the prompt, read the time
	StepSound    = "sound"    // keys choose who calls back, or music only
	StepDelivery = "delivery" // keys choose ring or come on by speaker
	StepReview   = "review"   // read back the calls already set
	StepCancel   = "cancel"   // cancel this phone's calls
	StepGoodbye  = "goodbye"  // play goodbye and hang up
)

var StepKinds = []string{StepPlay, StepMenu, StepTime, StepAMPM, StepRepeat, StepConfirm, StepSound, StepDelivery, StepReview, StepCancel, StepGoodbye}

// HasKeys says whether a kind of step branches by key.
func HasKeys(kind string) bool { return kind == StepMenu || kind == StepSound || kind == StepDelivery }

// WakeFlow is the wake-up call path: the saved one, or, before one has been
// saved, the old menus and prompts laid out as steps.
func (w Wakeup) WakeFlow() (start string, steps []WakeStep) {
	if len(w.Steps) > 0 {
		return w.Start, w.Steps
	}
	return DefaultWakeFlow(w)
}

// DefaultWakeFlow lays out the standard path, reusing the recordings and
// characters already set up:
//
//	Greeting → Main menu: 1 set a call → time → AM/PM → confirm → who calls
//	back → ring or speaker → goodbye; 2 hear my calls; 3 cancel my calls.
func DefaultWakeFlow(w Wakeup) (string, []WakeStep) {
	// Fixed ids, so the layout is the same each time it's shown before saving.
	names := map[string]int{"grt": 1, "main": 2, "time": 3, "ampm": 4, "conf": 5, "snd": 6, "dlv": 7, "rev": 8, "can": 9, "bye": 10}
	id := func(n string) string { return fmt.Sprintf("00000000000ffe%02x", names[n]) }
	p := w.Prompts
	// The old starting menu's recording goes where its keys fit: a menu
	// of characters becomes "Who calls back?", anything else the main menu.
	greeting, soundGreeting := "", ""
	if m := w.findMenu(w.RootMenu); m != nil {
		chars := len(m.Options) > 0
		for _, o := range m.Options {
			chars = chars && o.Action == "character"
		}
		if chars {
			soundGreeting = m.Greeting
		} else {
			greeting = m.Greeting
		}
	}
	sound := WakeStep{ID: id("snd"), Kind: StepSound, Name: "Who calls back?", Prompt: soundGreeting, Next: id("dlv")}
	for i, c := range w.Characters {
		if i >= 9 {
			break
		}
		sound.Options = append(sound.Options, StepOption{Digit: fmt.Sprint(i + 1), Character: c.ID})
	}
	steps := []WakeStep{
		{ID: id("grt"), Kind: StepPlay, Name: "Greeting", Next: id("main")},
		{ID: id("main"), Kind: StepMenu, Name: "Main menu", Prompt: greeting, Next: id("bye"), Options: []StepOption{
			{Digit: "1", Next: id("time")}, {Digit: "2", Next: id("rev")}, {Digit: "3", Next: id("can")}}},
		{ID: id("time"), Kind: StepTime, Name: "Enter the time", Prompt: p.EnterTime, Next: id("ampm")},
		{ID: id("ampm"), Kind: StepAMPM, Name: "AM or PM?", Prompt: p.AMPM, Next: id("conf")},
		{ID: id("conf"), Kind: StepConfirm, Name: "Confirm", Prompt: p.Confirmed, Next: id("snd")},
		sound,
		{ID: id("dlv"), Kind: StepDelivery, Name: "Ring or speaker?", Next: id("bye"), Options: []StepOption{
			{Digit: "1", Delivery: "ring"}, {Digit: "2", Delivery: "speaker"}}},
		{ID: id("rev"), Kind: StepReview, Name: "Hear my calls", Prompt: p.NoneSet, Next: id("bye")},
		{ID: id("can"), Kind: StepCancel, Name: "Cancel my calls", Prompt: p.Cancelled, Next: id("bye")},
		{ID: id("bye"), Kind: StepGoodbye, Name: "Goodbye", Prompt: p.Goodbye},
	}
	if len(sound.Options) == 0 { // no characters yet: skip that step
		steps[4].Next = id("dlv")
		steps = append(steps[:5], steps[6:]...)
	}
	return id("grt"), steps
}

func (w Wakeup) findMenu(id string) *Menu {
	for i := range w.Menus {
		if w.Menus[i].ID == id {
			return &w.Menus[i]
		}
	}
	return nil
}
