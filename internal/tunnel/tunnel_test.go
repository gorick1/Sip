package tunnel

import (
	"bytes"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorick1/Sip/internal/store"
)

const testToken = "eyJhIjoiMDEyMzQ1Njc4OWFiY2RlZiIsInQiOiJ0ZXN0LXRva2VuLW5vdC1yZWFsIiwicyI6InNlY3JldCJ9"

// fake writes a stand-in for cloudflared that records how it was started.
// With stay it keeps running (like the real one); otherwise it exits at once.
func fake(t *testing.T, stay bool) (bin, dir string) {
	t.Helper()
	dir = t.TempDir()
	body := fmt.Sprintf("#!/bin/sh\necho $$ >> %[1]s/pids\necho \"$@\" > %[1]s/args\nenv > %[1]s/env\n", dir)
	if stay {
		body += "exec sleep 300\n"
	}
	bin = filepath.Join(dir, "cloudflared")
	if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, dir
}

func newRunner(bin string, log *slog.Logger) *Runner {
	// A closed loopback port: nothing is ever contacted.
	return &Runner{Bin: bin, MetricsAddr: "127.0.0.1:1", Log: log}
}

func starts(dir string) []int {
	b, _ := os.ReadFile(filepath.Join(dir, "pids"))
	var out []int
	for _, f := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(f); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTokenNotOnCommandLine(t *testing.T) {
	bin, dir := fake(t, true)
	var logs bytes.Buffer
	r := newRunner(bin, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer r.Close()
	t.Setenv("SIPDECK_UNRELATED_SECRET", "hunter2")
	t.Setenv("TUNNEL_LOGFILE", "/tmp/nope")
	r.Apply(&store.Tunnel{Enabled: true, Token: testToken})
	waitFor(t, 5*time.Second, "the program to start", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "env"))
		return len(b) > 0
	})
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if strings.Contains(string(args), testToken) {
		t.Fatalf("token is on the command line: %s", args)
	}
	if !strings.Contains(string(args), "tunnel --no-autoupdate --metrics 127.0.0.1:1 run") {
		t.Fatalf("unexpected arguments: %s", args)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	if !strings.Contains(string(env), "TUNNEL_TOKEN="+testToken+"\n") {
		t.Fatalf("token missing from the environment")
	}
	if strings.Contains(string(env), "SIPDECK_UNRELATED_SECRET") || strings.Contains(string(env), "TUNNEL_LOGFILE") {
		t.Fatalf("the parent's environment was passed on:\n%s", env)
	}
	if strings.Contains(logs.String(), testToken) {
		t.Fatalf("token was logged")
	}
}

func TestBacksOffWhenItKeepsExiting(t *testing.T) {
	bin, dir := fake(t, false)
	r := newRunner(bin, nil)
	defer r.Close()
	r.Apply(&store.Tunnel{Enabled: true, Token: testToken})
	time.Sleep(12 * time.Second)
	n := len(starts(dir))
	if n < 1 || n > 3 {
		t.Fatalf("started %d times in 12 s, want 1 to 3", n)
	}
	if st := r.Status().State; st != "not_connected" {
		t.Fatalf("state %q after the program kept stopping", st)
	}
}

func TestMissingBinary(t *testing.T) {
	r := newRunner(filepath.Join(t.TempDir(), "nothing-here"), nil)
	defer r.Close()
	r.Apply(&store.Tunnel{Enabled: true, Token: testToken})
	waitFor(t, 2*time.Second, "the missing state", func() bool { return r.Status().State == "missing" })
	time.Sleep(2 * time.Second) // no busy loop: still the one attempt
	if st := r.Status(); st.State != "missing" || st.Detail == "" {
		t.Fatalf("status %+v", st)
	}
}

func TestOffStopsIt(t *testing.T) {
	bin, dir := fake(t, true)
	r := newRunner(bin, nil)
	defer r.Close()
	r.Apply(&store.Tunnel{Enabled: true, Token: testToken})
	waitFor(t, 5*time.Second, "the program to start", func() bool { return len(starts(dir)) == 1 })
	pid := starts(dir)[0]
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("not running")
	}
	r.Apply(&store.Tunnel{Enabled: false, Token: testToken})
	waitFor(t, 11*time.Second, "the program to stop", func() bool { return syscall.Kill(pid, 0) != nil })
	if st := r.Status().State; st != "off" {
		t.Fatalf("state %q after turning off", st)
	}
	if n := len(starts(dir)); n != 1 {
		t.Fatalf("started %d times", n)
	}
}

func TestChangedTokenRestarts(t *testing.T) {
	bin, dir := fake(t, true)
	r := newRunner(bin, nil)
	defer r.Close()
	r.Apply(&store.Tunnel{Enabled: true, Token: testToken})
	r.Apply(&store.Tunnel{Enabled: true, Token: testToken}) // no change: no restart
	waitFor(t, 5*time.Second, "the first start", func() bool { return len(starts(dir)) == 1 })
	r.Apply(&store.Tunnel{Enabled: true, Token: testToken + "x"})
	waitFor(t, 12*time.Second, "the second start", func() bool { return len(starts(dir)) == 2 })
	if err := syscall.Kill(starts(dir)[0], 0); err == nil {
		t.Fatal("the old program is still running")
	}
}
