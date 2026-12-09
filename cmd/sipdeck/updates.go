package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/gorick1/Sip/internal/config"
	"github.com/gorick1/Sip/internal/store"
	"github.com/gorick1/Sip/internal/update"
	webui "github.com/gorick1/Sip/web"
)

// selftest is run by the updater on a new program before it goes live: it
// must start, find its web page and build a valid default configuration.
func selftest() error {
	if _, err := fs.Stat(webui.FS(), "index.html"); err != nil {
		return fmt.Errorf("web page missing: %w", err)
	}
	if _, err := fs.Stat(webui.FS(), "app.js"); err != nil {
		return fmt.Errorf("web page missing: %w", err)
	}
	if err := store.Defaults().Validate(); err != nil {
		return fmt.Errorf("default configuration invalid: %w", err)
	}
	if _, err := config.Load(); err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	fmt.Println("sipdeck selftest ok", version)
	return nil
}

// installUpdate is run as root by sipdeck-update.service when the web
// service asks for an install or roll-back.
func installUpdate(log *slog.Logger) error {
	if os.Geteuid() != 0 {
		return errors.New("install-update must run as root (it is started by sipdeck-update.service)")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	svcUser := os.Getenv("SIPDECK_SERVICE_USER")
	if svcUser == "" {
		svcUser = "asterisk"
	}
	unit := os.Getenv("SIPDECK_SERVICE_UNIT")
	if unit == "" {
		unit = "sipdeck.service"
	}
	in := &update.Installer{
		Dir: filepath.Join(cfg.DataDir, "updates"), Exe: exe, Current: version,
		SelfTest: func(ctx context.Context, bin string) (string, error) {
			return update.SelfTestCmd(ctx, bin, func(c *exec.Cmd) {
				u, err := user.Lookup(svcUser)
				if err != nil {
					return
				}
				uid, _ := strconv.Atoi(u.Uid)
				gid, _ := strconv.Atoi(u.Gid)
				c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
				c.Env = append(c.Env, os.Environ()...) // the service's settings, for config checks
			})
		},
		Restart: func(ctx context.Context) error {
			out, err := exec.CommandContext(ctx, "systemctl", "restart", unit).CombinedOutput()
			if err != nil {
				return fmt.Errorf("systemctl restart: %v %s", err, out)
			}
			return nil
		},
		Log: func(f string, a ...any) { log.Info(fmt.Sprintf(f, a...)) },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return in.Run(ctx)
}

// reportBooted tells a waiting updater this version is up and serving.
func reportBooted(ctx context.Context, cfg *config.Config) {
	addr := cfg.ListenAddr
	if h, p, err := net.SplitHostPort(addr); err == nil && (h == "" || h == "0.0.0.0" || h == "::") {
		addr = net.JoinHostPort("127.0.0.1", p)
	}
	for i := 0; i < 80; i++ {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			c.Close()
			update.Booted(filepath.Join(cfg.DataDir, "updates"), version)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
}
