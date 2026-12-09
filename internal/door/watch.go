package door

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/gorick1/Sip/internal/ha"
	"github.com/gorick1/Sip/internal/store"
)

// Watch keeps a Home Assistant subscription to every doorbell's visitor
// sensor and rings when one turns on. It reconnects on failure and
// restarts when the doorbells or Home Assistant settings change.
func (b *Bridge) Watch(ctx context.Context) {
	type cfg struct {
		base, token string
		byEntity    map[string]string // entity -> doorbell id
		key         string
	}
	load := func() cfg {
		c := cfg{byEntity: map[string]string{}}
		b.Store.Read(func(st *store.State) {
			c.base, c.token = ha.BaseURL(st.Settings), st.Settings.HAToken
			for _, d := range st.Doorbells {
				if d.VisitorEntity != "" {
					c.byEntity[d.VisitorEntity] = d.ID
				}
			}
		})
		var ents []string
		for e := range c.byEntity {
			ents = append(ents, e)
		}
		sort.Strings(ents)
		c.key = c.base + "\x00" + c.token + "\x00" + strings.Join(ents, ",")
		return c
	}
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		c := load()
		if c.base == "" || c.token == "" || len(c.byEntity) == 0 {
			if sleep(ctx, 15*time.Second) {
				return
			}
			continue
		}
		wctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		ents := make([]string, 0, len(c.byEntity))
		for e := range c.byEntity {
			ents = append(ents, e)
		}
		started := time.Now()
		go func() {
			done <- ha.WatchOn(wctx, c.base, c.token, ents, func(entity string) {
				if id := c.byEntity[entity]; id != "" {
					go b.Ring(ctx, id, "Doorbell button ("+entity+")")
				}
			})
		}()
		var err error
	wait:
		for {
			select {
			case err = <-done:
				break wait
			case <-time.After(15 * time.Second):
				if load().key != c.key {
					cancel()
					err = <-done
					backoff = 0
					break wait
				}
			}
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil && backoff > 0 {
			b.Log.Warn("Home Assistant doorbell watch", "err", err)
		}
		if time.Since(started) > 2*time.Minute {
			backoff = 5 * time.Second
		}
		if backoff > 0 && sleep(ctx, backoff) {
			return
		}
		if backoff == 0 {
			backoff = 5 * time.Second
		} else if backoff < time.Minute {
			backoff *= 2
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}
