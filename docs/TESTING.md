# Testing & security review

SipDeck was tested end-to-end against Asterisk 20 with SIPp (simulated phones,
carrier and AI agent), real RTP, Piper and Whisper over Wyoming.

## What was verified

| Area | Result |
|---|---|
| SIP REGISTER auth (good / bad password / unknown user) | 200 / 401 / 401 |
| Extension → extension call with two-way RTP | pass |
| Echo test (`*43`) | 200/200 RTP packets echoed |
| Voicemail deposit, MWI NOTIFY to phone | pass |
| Outbound via Telnyx-style trunk, E.164 caller ID, display name stripped | pass |
| Extension without outbound permission dialling out | denied |
| Inbound DID → ring group / extension | pass |
| Unknown DID | 404, not answered |
| Unregistered stranger calling 911 / external / extensions | 401 |
| Toll fraud: calls arriving on a trunk dialling back out | blocked |
| AI trunk `X-Agent-Id` header | delivered |
| Wake-up call-out with character audio | pass |
| Phone re-sync NOTIFY | pass |
| Voicemail → Whisper transcript → HA webhook | pass |
| TLS transport | loads; transport edits trigger a graceful Asterisk restart |
| `test/security/sec.py` (48 checks: auth, CSRF, CSP, headers, lockout, IDOR, path traversal, upload validation, dialplan injection, TLS versions, file permissions) | 48/48 |
| Accounts (Go tests): invites, single-use links, confirm-it's-you gate, session revoke, self-removal guard | pass |
| Accounts in Chromium: setup, invite → password on an iPhone-sized screen, single-use link, sign out/in | pass |
| Call menus & schedules in real Asterisk (Local channels sending DTMF): number → schedule → menu → key 1 rings the phone; submenu → `*` back → `0` ring group; wrong key replays; silence → fallback; direct-dial `101`; schedule follows the real clock and the `mon&tue` day syntax; Force closed renders a fixed branch | pass |
| Call flow map in Chromium (`test/e2e/callflow.js`): search, add a key that builds a new submenu, change a schedule branch, force open, rename/remove keys, collapse dots, drag/zoom, add a catch-all number, list view, apply, iPhone layout | pass |
| Phone layout & Home Screen app: tab bar, no sideways scrolling, manifest, service worker | pass |
| `govulncheck ./...` | no vulnerabilities |
| fail2ban filter vs. attack logs | matches |

## Fixes made during the review

- **Trunks were never dialled** when the far end ignored SIP OPTIONS (common for
  AI agents / HA). Trunk qualify is now off.
- **Changing SIP ports/TLS did nothing** until a manual restart (Asterisk can't
  reload transports). SipDeck now schedules `core restart when convenient`.
- **Unknown DIDs were answered**; now rejected with 404.
- **Internal extension names leaked to the carrier** as caller name; now blanked.
- **Go stdlib CVEs** (38 reachable): toolchain pinned to a patched Go release.
- **Admin UI reachable from anywhere** if port-forwarded: now limited to private
  networks by default (`SIPDECK_ADMIN_ALLOW`).
- **No brute-force protection on SIP**: installer now sets up fail2ban
  (5 failures / 10 min → escalating bans up to a week).

## Accepted risks / deployment rules

- AMI (5038) and FastAGI (4573) listen on loopback only. Keep it that way.
- Provisioning (8088) serves phone configs containing SIP passwords. It is
  LAN-only + Basic auth; never port-forward it.
- Only forward SIP/RTP to the Internet if you need remote phones; prefer a VPN
  (WireGuard/Tailscale — `100.64.0.0/10` is allowed by default).
- Admins can point speech hosts and webhooks at any address (by design).

## Re-running the tests on your own box

```sh
# Security suite (use a TEST install: it creates/deletes items and trips the lockout)
SIPDECK_PASS='your admin password' python3 test/security/sec.py

# Accounts / invites / phone layout in a real browser (fresh test install)
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/accounts.js

# Call flow map (another fresh test install: it adds sample menus)
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_SETUP_TOKEN_FILE=/var/lib/sipdeck/setup-token node test/e2e/callflow.js

# SIP scenarios (sipp): see comments at the top of each file in test/sip/
sipp -sf test/sip/reg.xml -s 100 -au 100 -ap SECRET 127.0.0.1 -m 1
```
