package ami

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// After a working connection drops, the wait starts over at 1 second: calls
// (911 too) go unseen until SipDeck is connected again.
func TestReconnectDelayResets(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { // refuses the first sign-in, accepts the second, then drops it
		for _, resp := range []string{"Error", "Success"} {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			fmt.Fprint(c, "Asterisk Call Manager/9.0.0\r\n")
			r, id := bufio.NewReader(c), ""
			for {
				l, err := r.ReadString('\n')
				l = strings.TrimSpace(l)
				if err != nil || l == "" {
					break
				}
				if v, ok := strings.CutPrefix(l, "ActionID: "); ok {
					id = v
				}
			}
			fmt.Fprintf(c, "Response: %s\r\nActionID: %s\r\n\r\n", resp, id)
			time.Sleep(100 * time.Millisecond) // let the client read it
			c.Close()
		}
	}()
	waits := make(chan time.Duration, 10)
	log := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == "retry_in" {
			waits <- a.Value.Duration()
		}
		return a
	}}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go New(ln.Addr().String(), "u", "s", log).Run(ctx)
	for _, when := range []string{"refused sign-in", "dropped connection"} {
		select {
		case d := <-waits:
			if d != time.Second {
				t.Errorf("after a %s: waits %v, want 1s", when, d)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no retry after a " + when)
		}
	}
}
