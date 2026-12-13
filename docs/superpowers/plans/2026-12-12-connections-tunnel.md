# Connections page and Cloudflare Tunnel Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give SipDeck one safe way in from the internet (a Cloudflare Tunnel the user sets up with a pasted token), and gather phone lines, ThunderPhone and the tunnel on one page named "Connections".

**Architecture:** A new, separate HTTP listener (the "public door") on loopback only serves a short allow-list of paths that later parts register (text webhooks in part 6, AI tools in part 8). SipDeck runs `cloudflared` as a child process with the token passed in its environment, and watches its readiness endpoint. The admin server refuses any request that came through Cloudflare, so a tunnel pointed at the wrong port still can't reach the admin page.

**Tech Stack:** Go (stdlib net/http, os/exec), vanilla ES modules in `web/static`, `cloudflared` installed by `deploy/install.sh` and the Docker image.

**Spec:** `docs/superpowers/specs/2026-12-11-roadmap-design.md`: "Decided after review" item 1, and 1c ("connect the account once with an API key, under Connections").

## Global Constraints

- Only two kinds of path are reachable through the tunnel: text webhooks (checked by signature) and AI tool endpoints (checked by each assistant's token). This part adds neither, only the door they will use, plus one check path.
- The admin page is never reachable through the tunnel.
- Setup takes a pasted Cloudflare tunnel token and is skippable. Without it everything else works.
- The token is a secret: stored like other secrets (masked in every API answer with the existing `Mask` constant, kept on save when the masked value comes back), never logged, never on a command line (pass it as `TUNNEL_TOKEN` in the child's environment).
- SipDeck is for anyone: no house-specific values in code or docs.
- Wording follows `docs/DESIGN.md` 4b: plain words, sentence case, no jargon a homeowner wouldn't know.
- Tests only for harm areas (here: security). Keep `go build`, `go vet`, `gofmt` clean and existing tests passing.
- Never contact real network addresses in tests. Never run a real `cloudflared` in tests: the runner takes the binary path as a field so tests can use a fake script.

## Review Focus

1. A tunnel pointed at the admin port: every admin request carrying `Cf-Connecting-Ip`, `Cf-Ray` or `Cdn-Loop` containing `cloudflare` gets 403, including the login page, static files and the API. Test in Task 1.
2. The public door answers only registered paths; `/`, `/api/...`, `/index.html` and path tricks (`/hooks/../api/state`, `//api/state`, encoded slashes) give 404 with no admin content. Test in Task 1.
3. The token never comes back from the API, never appears in logs or in `cloudflared`'s arguments, and a masked value sent back on save keeps the stored one. Test in Task 2.
4. A crash-looping or missing `cloudflared` doesn't spin the CPU or take SipDeck down: restarts back off up to 5 minutes, and a missing binary shows a plain message. Test in Task 2.
5. Turning the tunnel off stops the child process within 10 seconds, and restoring a backup with a tunnel set up starts it. Covered by Task 2's runner test for off; restore is checked in the large test.

---

### Task 1: The public door, and the admin refusing tunnel traffic

**Files:**
- Create: `internal/web/public.go`
- Create: `internal/web/public_test.go`
- Modify: `internal/web/server.go` (refuse Cloudflare-carried requests in `secure`)
- Modify: `internal/config/config.go` (`PublicListenAddr`, env `SIPDECK_PUBLIC_LISTEN`, default `127.0.0.1:8099`; reject a non-loopback host at load with a clear error)
- Modify: `cmd/sipdeck/main.go` (start and shut down the third `http.Server`, `ReadHeaderTimeout` 5 s, `ReadTimeout` 15 s, `WriteTimeout` 15 s)

**Interfaces:**
- Produces: `type PublicDoor struct` with `func NewPublicDoor(checkValue func() string) *PublicDoor`, `func (d *PublicDoor) Handle(path string, h http.Handler)` (exact path match, registered at start-up; later parts call it), `func (d *PublicDoor) ServeHTTP(w, r)`.
- Produces: `func fromTunnel(r *http.Request) bool` in `server.go`.
- Check path: `GET /.well-known/sipdeck-check` answers `200 text/plain` with `checkValue()` (a random value saved in state, Task 2). It is the only path registered in this part.

- [ ] **Step 1: Write the failing tests** in `public_test.go`:
  - `TestAdminRefusesTunnelTraffic`: for each of `Cf-Connecting-Ip: 203.0.113.9`, `Cf-Ray: abc`, `Cdn-Loop: cloudflare`, requests to `/`, `/login`, `/api/state`, `/app.js` through `Server.Handler()` get 403, and the body doesn't contain `<html`.
  - `TestPublicDoorOnlyServesRegistered`: `/.well-known/sipdeck-check` → 200 with the check value; `/`, `/api/state`, `/index.html`, `/hooks/../api/state`, `//api/state`, `/hooks%2F..%2Fapi/state`, `/.well-known/sipdeck-check/extra` → 404; a non-GET to a GET-only path → 405.
  - `TestPublicDoorLimitsBody`: a 70 KB POST to a registered test path is cut off (the handler sees a read error); the door caps bodies at 64 KB with `http.MaxBytesReader`.
  - `TestPublicListenMustBeLoopback`: config with `SIPDECK_PUBLIC_LISTEN=0.0.0.0:8099` fails to load.
- [ ] **Step 2: Run** `$S/build.sh go test ./internal/web/ ./internal/config/ -run 'Tunnel|PublicDoor|PublicListen'`. Expected: FAIL (undefined).
- [ ] **Step 3: Implement.** The door matches `r.URL.EscapedPath()` exactly against registered paths (no cleaning, so tricks never match), sets `Cache-Control: no-store` and `X-Content-Type-Options: nosniff`, and has a simple per-client limit of 60 requests a minute keyed by `Cf-Connecting-Ip` (else the remote address); over it → 429. `fromTunnel` checks the three headers; `secure` returns 403 "SipDeck's admin page can't be opened from the internet." before anything else.
- [ ] **Step 4: Run** the same tests, then `go vet ./... && gofmt -l .`. Expected: PASS, no output from gofmt.
- [ ] **Step 5: Commit** `Add the public door for tunnel traffic; the admin page refuses anything that came through Cloudflare`.

### Task 2: Running cloudflared, settings and API

**Files:**
- Create: `internal/tunnel/tunnel.go`, `internal/tunnel/tunnel_test.go`
- Modify: `internal/store/models.go` (`State.Tunnel *Tunnel` with `json:"tunnel,omitempty"`), the masking and keep-on-save code that other secrets use, `validate.go`
- Create: `internal/web/tunnel.go` (API)
- Modify: `cmd/sipdeck/main.go` (start the runner; apply after every state save and after restore)
- Modify: `internal/health` (one problem when the tunnel is on but not connected for 2 minutes: "The internet connection for texts and AI tools is down." with a link to Connections)
- Modify: `deploy/install.sh` (install `cloudflared` from Cloudflare's apt repository, `pkg.cloudflare.com`, signed key in `/usr/share/keyrings/cloudflare-main.gpg`), `Dockerfile` (same, in the runtime stage)

**Interfaces:**
- Store: `type Tunnel struct { Enabled bool \`json:"enabled"\`; Token string \`json:"token"\` /* masked */; Hostname string \`json:"hostname"\` /* e.g. sipdeck.example.com, shown to the user and used by parts 6 and 8 to build their addresses */; Check string \`json:"check"\` /* random, set by SipDeck, read-only in the API */ }`. Validate: Hostname empty or a plain DNS name (no scheme, port or path); Token required when Enabled; tokens are base64 strings of 50 to 400 characters with no spaces.
- Produces: `package tunnel`: `type Runner struct { Bin string; MetricsAddr string /* default 127.0.0.1:20241 */; Log *slog.Logger }`, `func (r *Runner) Apply(t *store.Tunnel)` (start, restart on a token change, or stop; safe to call often), `func (r *Runner) Status() Status`, `type Status struct { State string /* "off", "starting", "connected", "not_connected", "missing" */; Since time.Time; Detail string }`.
- The child runs `cloudflared tunnel --no-autoupdate --metrics <MetricsAddr> run` with `TUNNEL_TOKEN=<token>` added to its environment. Connected means `GET http://<MetricsAddr>/ready` returns 200; poll every 10 s. Restart on exit with backoff 5 s doubling to 5 min, reset after 10 minutes up. Stop sends SIGTERM, then SIGKILL after 10 s.
- API (admin, authed, audited): `GET /api/tunnel` → `{enabled, token (masked), hostname, status, public_url}`; `PUT /api/tunnel` → saves; `POST /api/tunnel/check` → SipDeck fetches `https://<hostname>/.well-known/sipdeck-check` (10 s timeout, no redirects) and answers `{ok, message}`: ok when the body equals `Check`; "The tunnel reaches SipDeck's admin page instead of the internet door. In Cloudflare, point the hostname at http://localhost:8099." when the answer is 403 from the admin; otherwise the plain reason.
- The public door's `checkValue` reads `State.Tunnel.Check` (created on first save).

- [ ] **Step 1: Write the failing tests** in `tunnel_test.go` with a fake `cloudflared` shell script in `t.TempDir()` that records its arguments and environment to a file and serves nothing:
  - `TestTokenNotOnCommandLine`: after `Apply` with a token, the recorded args don't contain the token; the recorded env has `TUNNEL_TOKEN=<token>`.
  - `TestBacksOffWhenItKeepsExiting`: a fake that exits at once is started no more than 3 times in 12 s.
  - `TestMissingBinary`: `Bin` points at nothing → `Status().State == "missing"` and no busy loop (at most 1 start attempt in 2 s).
  - `TestOffStopsIt`: `Apply(&store.Tunnel{Enabled:false})` after a running fake → the process is gone within 11 s.
  - In `internal/web`: `TestTunnelTokenMasked`: `GET /api/tunnel` never contains the stored token; `PUT` with the mask keeps it; logs captured during the PUT don't contain it.
- [ ] **Step 2: Run** them. Expected: FAIL.
- [ ] **Step 3: Implement** to the interfaces above.
- [ ] **Step 4: Run** `go test ./...`, `go vet ./...`, `gofmt -l .`. Expected: all pass, gofmt silent.
- [ ] **Step 5: Commit** `Run cloudflared for the tunnel, with its settings, status and a check`.

### Task 3: The Connections page

**Files:**
- Modify: `web/static/app.js` (nav entry and page), `web/static/phonesetup.js`, `web/static/wizard.js`, `web/static/backups.js` and any other copy that says "under Phone lines" for the page (the table itself stays titled "Phone lines")
- Create: `web/static/connections.js` (the tunnel card)
- Modify: `test/` browser suite that covers the trunks page (find it by grepping for `Phone lines`); update its expectations and add the tunnel card checks
- Modify: `docs/UPDATES.md` or the existing what's-new copy if one lists page names

**Interfaces:**
- Consumes: the Task 2 API.
- Page `#/trunks` (keep the hash; add `#/connections` as an alias). Nav label "Connections", search words keep "phone lines trunks telnyx thunderphone cloudflare tunnel internet".
- Header "Connections", lede "How SipDeck reaches the outside: phone lines, AI services and the internet." Sections, in order:
  1. **Phone lines**: today's table and "Add a line" button, unchanged.
  2. **AI services**: today's ThunderPhone card, unchanged.
  3. **Reach from the internet**: the tunnel card.
- Tunnel card, off: "Texts and AI tools need a way in from the internet. SipDeck uses a Cloudflare Tunnel, so no router ports are opened, and only those two things are reachable. Your admin page never is." Button **Set up** opens a modal with three numbered steps (it is a sequence): 1. "In Cloudflare, go to Zero Trust, then Networks, then Tunnels, and create a tunnel." 2. "Add a public hostname and point it at http://localhost:8099." 3. "Paste the tunnel token and the hostname here." Fields: Token (password input), Hostname. Save turns it on and runs the check.
- Tunnel card, on: status pill ("Connected", "Connecting", "Not connected", "cloudflared isn't installed"), the hostname, buttons **Check it now**, **Edit**, **Turn off**. The check's message shows under the buttons.
- Skippable: nothing else on the page or in setup asks for it.

- [ ] **Step 1: Update the browser suite** first: nav says "Connections"; the three section headings appear in order; with the tunnel off the card shows **Set up**; saving a token and hostname shows the masked token on Edit and a status pill; **Turn off** shows **Set up** again.
- [ ] **Step 2: Run** `$S/rt.sh <that suite>`. Expected: FAIL on the new checks.
- [ ] **Step 3: Implement** the page, using the existing `h()`, `modal`, `form`, `pill`, `toast` helpers and the strict CSP (no inline handlers or styles).
- [ ] **Step 4: Run** that suite plus `people`, `callflow`, `wizard`, `phones`. Expected: all exit 0.
- [ ] **Step 5: Commit** `Connections page: phone lines, AI services and the internet tunnel in one place`.
