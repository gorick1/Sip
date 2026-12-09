package ha

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/gorick1/Sip/internal/agi"
	"github.com/gorick1/Sip/internal/store"
)

// Buttons fires Home Assistant webhooks for phone buttons.
type Buttons struct {
	Store *store.Store
	Log   *slog.Logger
}

// Press fires one button's webhook as if extension ext pressed it, and
// records the result so the UI can show "last pressed".
func (b *Buttons) Press(ctx context.Context, id, ext string) error {
	var act store.HAAction
	var base, extName string
	found := false
	b.Store.Read(func(st *store.State) {
		base = BaseURL(st.Settings)
		for _, a := range st.HAActions {
			if a.ID == id {
				act, found = a, true
			}
		}
		for _, e := range st.Extensions {
			if e.Number == ext {
				extName = e.Name
			}
		}
	})
	if !found {
		return errors.New("button not found")
	}
	now := time.Now()
	err := Fire(ctx, base, act.WebhookID, map[string]any{
		"event": "button", "button": act.Name, "code": act.Code,
		"extension": ext, "extension_name": extName, "time": now.Format(time.RFC3339),
	})
	msg := ""
	if err != nil {
		msg = err.Error()
		if len(msg) > 200 {
			msg = msg[:200]
		}
		b.Log.Warn("home assistant button failed", "button", act.Name, "err", err)
	}
	b.Store.Update(false, func(st *store.State) error {
		for i := range st.HAActions {
			if st.HAActions[i].ID == id {
				st.HAActions[i].LastFired = &now
				st.HAActions[i].LastError = msg
			}
		}
		return nil
	})
	return err
}

// Handle is the AGI entry point: agi://…/ha,<button id>,<extension>.
func (b *Buttons) Handle(ctx context.Context, a *agi.Session) error {
	if len(a.Args) < 2 || !store.ValidID(a.Args[0]) || !store.ValidExtNum(a.Args[1]) {
		a.SetVariable("SIPDECK_HA", "fail")
		return errors.New("ha: bad arguments")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res := "ok"
	if err := b.Press(ctx, a.Args[0], a.Args[1]); err != nil {
		res = "fail"
	}
	return a.SetVariable("SIPDECK_HA", res)
}
