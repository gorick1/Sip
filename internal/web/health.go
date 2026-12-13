package web

import (
	"bufio"
	"context"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorick1/Sip/internal/ami"
	"github.com/gorick1/Sip/internal/auth"
	"github.com/gorick1/Sip/internal/ha"
	"github.com/gorick1/Sip/internal/health"
	"github.com/gorick1/Sip/internal/store"
)

// Health page: what's working, what isn't, and where alerts go.
func (s *Server) healthRoutes() {
	a := s.authed
	s.mux.HandleFunc("GET /api/health", a(s.handleHealth))
	s.mux.HandleFunc("POST /api/health/check", a(s.handleHealthCheck))
	s.mux.HandleFunc("PUT /api/health/alerts", a(s.handleAlertsPut))
	s.mux.HandleFunc("POST /api/health/test", a(s.handleAlertTest))
	s.mux.HandleFunc("GET /api/health/notify-services", a(s.handleNotifyServices))
}

var started = time.Now()

func (s *Server) healthView(ctx context.Context) map[string]any {
	out := map[string]any{}
	if s.Health != nil {
		out["health"] = s.Health.Snapshot(ctx)
		out["history"] = s.Health.History(25)
	}
	var al store.AlertSettings
	var haReady, mailReady bool
	s.Store.Read(func(st *store.State) {
		al = st.Alerts
		haReady = ha.BaseURL(st.Settings) != "" && st.Settings.HAToken != ""
		mailReady = st.Mail.Host != ""
		out["webhook_set"] = st.Settings.HAWebhookURL != ""
	})
	out["alerts"] = al
	out["ha_ready"] = haReady
	out["mail_ready"] = mailReady
	out["system"] = s.systemInfo(ctx)
	return out
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	ctx, cancel := withTimeout(r, 15*time.Second)
	defer cancel()
	jsonOut(w, http.StatusOK, s.healthView(ctx))
}

func (s *Server) handleHealthCheck(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	ctx, cancel := withTimeout(r, 20*time.Second)
	defer cancel()
	if s.Health != nil {
		s.Health.Tick(ctx)
	}
	jsonOut(w, http.StatusOK, s.healthView(ctx))
}

func (s *Server) handleAlertsPut(w http.ResponseWriter, r *http.Request, sess *auth.Session) {
	var in store.AlertSettings
	if !readJSON(w, r, &in) {
		return
	}
	in.Set = true
	in.Email = strings.TrimSpace(in.Email)
	in.Notify = strings.TrimSpace(in.Notify)
	if err := s.Store.Update(false, func(st *store.State) error { st.Alerts = in; return nil }); err != nil {
		s.fail(w, err)
		return
	}
	s.Log.Info("alert settings changed", "user", sess.Username, "enabled", in.Enabled)
	ctx, cancel := withTimeout(r, 15*time.Second)
	defer cancel()
	jsonOut(w, http.StatusOK, s.healthView(ctx))
}

var alertTestMu sync.Mutex
var alertTestLast time.Time

func (s *Server) handleAlertTest(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	alertTestMu.Lock()
	if time.Since(alertTestLast) < 10*time.Second {
		alertTestMu.Unlock()
		jsonErr(w, http.StatusTooManyRequests, "Wait a few seconds before sending another test.")
		return
	}
	alertTestLast = time.Now()
	alertTestMu.Unlock()
	if s.Health == nil {
		jsonErr(w, http.StatusServiceUnavailable, "health checks are off")
		return
	}
	ctx, cancel := withTimeout(r, 30*time.Second)
	defer cancel()
	jsonOut(w, http.StatusOK, s.Health.Test(ctx))
}

func (s *Server) handleNotifyServices(w http.ResponseWriter, r *http.Request, _ *auth.Session) {
	var base, token string
	s.Store.Read(func(st *store.State) { base, token = ha.BaseURL(st.Settings), st.Settings.HAToken })
	ctx, cancel := withTimeout(r, 10*time.Second)
	defer cancel()
	list, err := ha.NotifyServices(ctx, base, token)
	if err != nil {
		jsonErr(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonOut(w, http.StatusOK, list)
}

// System is the box's vital signs.
type System struct {
	Version         string    `json:"version"`
	Started         time.Time `json:"started"`
	HostUptime      int64     `json:"host_uptime_seconds,omitempty"`
	Load            []float64 `json:"load,omitempty"`
	CPUs            int       `json:"cpus"`
	MemTotal        uint64    `json:"mem_total,omitempty"`
	MemAvailable    uint64    `json:"mem_available,omitempty"`
	Hostname        string    `json:"hostname"`
	AsteriskVersion string    `json:"asterisk_version,omitempty"`
	AsteriskStarted string    `json:"asterisk_started,omitempty"`
	GoVersion       string    `json:"go_version"`
}

func (s *Server) systemInfo(ctx context.Context) System {
	host, _ := os.Hostname()
	sys := System{Version: s.Version, Started: started, CPUs: runtime.NumCPU(), Hostname: host, GoVersion: runtime.Version()}
	if sys.Version == "" {
		sys.Version = "dev"
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			v, _ := strconv.ParseFloat(f[0], 64)
			sys.HostUptime = int64(v)
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		for _, f := range strings.Fields(string(b))[:3] {
			v, _ := strconv.ParseFloat(f, 64)
			sys.Load = append(sys.Load, v)
		}
	}
	if f, err := os.Open("/proc/meminfo"); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			k, v, ok := strings.Cut(sc.Text(), ":")
			if !ok {
				continue
			}
			n, _ := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 10, 64)
			switch k {
			case "MemTotal":
				sys.MemTotal = n << 10
			case "MemAvailable":
				sys.MemAvailable = n << 10
			}
		}
		f.Close()
	}
	if s.PBX != nil && s.PBX.AMI.Connected() {
		actx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if m, err := s.PBX.AMI.Action(actx, "CoreSettings", ami.Message{}); err == nil {
			sys.AsteriskVersion = m["AsteriskVersion"]
		}
		if m, err := s.PBX.AMI.Action(actx, "CoreStatus", ami.Message{}); err == nil && m["CoreStartupDate"] != "" {
			sys.AsteriskStarted = m["CoreStartupDate"] + " " + m["CoreStartupTime"]
		}
	}
	return sys
}

// healthy is used by the Overview: just the problem count and titles.
func (s *Server) healthSummary(ctx context.Context) map[string]any {
	if s.Health == nil {
		return nil
	}
	snap := s.Health.Snapshot(ctx)
	var items []map[string]string
	for _, c := range snap.Checks {
		if c.Level == health.Bad || c.Level == health.Warn {
			items = append(items, map[string]string{"id": c.ID, "title": c.Title, "detail": c.Detail, "level": string(c.Level), "fix": c.Fix})
		}
	}
	return map[string]any{"problems": snap.Problems, "warnings": snap.Warnings, "items": items}
}
