// Package tunnel runs cloudflared, the program that carries Cloudflare Tunnel
// traffic to SipDeck's public door, and reports whether it is connected.
//
// The tunnel token is a secret: it is passed to the child in its environment
// (never on the command line) and is never logged.
package tunnel

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

// Status is what the page and the health check show.
type Status struct {
	// State is "off", "starting", "connected", "not_connected" or "missing".
	State  string    `json:"state"`
	Since  time.Time `json:"since"`
	Detail string    `json:"detail,omitempty"`
}

const (
	firstDelay    = 5 * time.Second
	maxDelay      = 5 * time.Minute
	stableAfter   = 10 * time.Minute // up this long: start the back-off over
	stopGrace     = 10 * time.Second // SIGTERM, then SIGKILL
	pollEvery     = 10 * time.Second
	startingLimit = 30 * time.Second // not ready by now: not connected
)

// Runner keeps one cloudflared child running while the tunnel is on.
type Runner struct {
	Bin         string // default "cloudflared"
	MetricsAddr string // default 127.0.0.1:20241
	// Origin is SipDeck's public door, e.g. http://localhost:8099. A tunnel
	// made through the Cloudflare sign-in has no settings in Cloudflare and
	// sends everything here; one set up in Cloudflare's dashboard uses the
	// dashboard's settings, which take over from this.
	Origin string
	Log    *slog.Logger

	mu     sync.Mutex
	token  string // token of the current run, "" when off
	cancel context.CancelFunc
	done   chan struct{} // closed when the latest run has fully stopped
	gen    int
	st     Status
}

func (r *Runner) bin() string {
	if r.Bin != "" {
		return r.Bin
	}
	return "cloudflared"
}

func (r *Runner) metrics() string {
	if r.MetricsAddr != "" {
		return r.MetricsAddr
	}
	return "127.0.0.1:20241"
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// Status says how the tunnel is doing.
func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.st.State == "" {
		return Status{State: "off"}
	}
	return r.st
}

// set records a new status for run generation gen (a stale run can't
// overwrite a newer one).
func (r *Runner) set(gen int, state, detail string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if gen != r.gen {
		return
	}
	r.setLocked(state, detail)
}

func (r *Runner) setLocked(state, detail string) {
	if r.st.State != state {
		r.st.Since = time.Now()
	}
	r.st.State, r.st.Detail = state, detail
}

// Apply makes the runner match the saved settings: start, restart when the
// token changed, or stop. It never blocks on the child and is safe to call
// often (it does nothing when nothing changed).
func (r *Runner) Apply(t *store.Tunnel) {
	want := ""
	if t != nil && t.Enabled {
		want = t.Token
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if want == r.token {
		return
	}
	prev := r.done
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.token = want
	r.gen++
	if want == "" {
		r.setLocked("off", "")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.cancel, r.done = cancel, done
	r.setLocked("starting", "")
	go r.supervise(ctx, r.gen, want, prev, done)
}

// Close stops the child and waits for it (up to the stop grace period).
func (r *Runner) Close() {
	r.Apply(nil)
	r.mu.Lock()
	done := r.done
	r.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(stopGrace + time.Second):
		}
	}
}

// supervise starts the child, and starts it again after it exits, waiting
// longer each time it keeps failing.
func (r *Runner) supervise(ctx context.Context, gen int, token string, prev, done chan struct{}) {
	defer close(done)
	if prev != nil { // the old child must be gone before a new one takes its port
		select {
		case <-prev:
		case <-ctx.Done():
			// Closing: still wait for the old child to finish stopping.
			select {
			case <-prev:
			case <-time.After(stopGrace + time.Second):
			}
			return
		}
	}
	delay := firstDelay
	for ctx.Err() == nil {
		began := time.Now()
		err := r.runOnce(ctx, gen, token)
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) >= stableAfter {
			delay = firstDelay
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			r.set(gen, "missing", "cloudflared isn't installed on this computer.")
		} else {
			r.set(gen, "not_connected", "cloudflared stopped. SipDeck will start it again shortly.")
		}
		r.log().Warn("the internet tunnel program stopped; trying again later", "wait", delay.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if delay *= 2; delay > maxDelay {
			delay = maxDelay
		}
		r.set(gen, "starting", "")
	}
}

// runOnce runs the child until it exits or ctx ends.
func (r *Runner) runOnce(ctx context.Context, gen int, token string) error {
	args := []string{"tunnel", "--no-autoupdate", "--metrics", r.metrics()}
	if r.Origin != "" {
		args = append(args, "--url", r.Origin)
	}
	cmd := exec.CommandContext(ctx, r.bin(), append(args, "run")...)
	cmd.Env = childEnv(token)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopGrace // then SIGKILL
	out := &lineLog{log: r.log(), token: token}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return err
	}
	r.log().Info("started the internet tunnel program")
	pollCtx, stopPoll := context.WithCancel(ctx)
	var polling sync.WaitGroup
	polling.Add(1)
	go func() { defer polling.Done(); r.poll(pollCtx, gen) }()
	err := cmd.Wait()
	stopPoll()
	polling.Wait() // a late "ready" must not outlive the child
	out.flush()
	return err
}

// childEnv is all cloudflared gets: no SipDeck settings, no stray TUNNEL_*
// variables (cloudflared reads those as its own flags).
func childEnv(token string) []string {
	env := []string{"TUNNEL_TOKEN=" + token}
	for _, k := range []string{"PATH", "HOME", "TZ", "LANG"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// poll asks cloudflared whether it is connected to Cloudflare.
func (r *Runner) poll(ctx context.Context, gen int) {
	client := &http.Client{Timeout: 3 * time.Second}
	began := time.Now()
	wait := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = pollEvery
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+r.metrics()+"/ready", nil)
		if err != nil {
			return
		}
		ready := false
		if resp, err := client.Do(req); err == nil {
			ready = resp.StatusCode == http.StatusOK
			resp.Body.Close()
		}
		switch {
		case ready:
			r.set(gen, "connected", "")
		case time.Since(began) >= startingLimit:
			r.set(gen, "not_connected", "cloudflared is running but isn't connected to Cloudflare yet.")
		}
	}
}

// lineLog sends the child's output to the log at debug level, with the
// token blanked out in case it ever appears.
type lineLog struct {
	log   *slog.Logger
	token string
	mu    sync.Mutex
	buf   []byte
}

func (l *lineLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			break
		}
		l.line(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
	}
	if len(l.buf) > 8192 {
		l.buf = l.buf[:0]
	}
	return len(p), nil
}

func (l *lineLog) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buf) > 0 {
		l.line(string(l.buf))
		l.buf = nil
	}
}

func (l *lineLog) line(s string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	if l.token != "" {
		s = strings.ReplaceAll(s, l.token, "[token]")
	}
	l.log.Debug("cloudflared", "line", s)
}
