# Stage 1 (Move): the order of work

**Spec:** `docs/superpowers/specs/2026-12-11-roadmap-design.md` (Stage 1), built on `2026-12-10-phone-setup-design.md`.

Each part gets its own plan, written when the part before it is finished, so it starts from the code as it really is (my call).
Each part is built, then reviewed once as a whole. New tests are written only for 911, security, calls or texts going to the
wrong place, and spending money. Everything is proven in part 9, the large test.

| # | Part | Plan | Needs from the user before it starts |
|---|---|---|---|
| 1 | AI assistants as extensions (ThunderPhone first) | `2026-12-11-ai-assistants.md` (done) | nothing |
| 2 | One-screen phone setup (Part 3) | `2026-12-11-phone-setup.md` (done) | nothing |
| 3 | Start fresh, or import a FreePBX backup (Part 4) | `2026-12-12-freepbx-import.md` (done) | nothing; a real backup is uploaded in the app in the large test |
| 4 | Phone lines: Telnyx sign-in and other companies (Part 5) | `2026-12-12-telnyx-signin.md` (done) | nothing; tried for real in the large test |
| 5 | Connections page and Cloudflare Tunnel | `2026-12-12-connections-tunnel.md` (done) | nothing; a Cloudflare account to try it |
| 6 | Texting | `2026-12-12-texting.md` (done) | nothing; the user's OK before touching the toll-free number |
| 7 | Alerts | `2026-12-12-alerts.md` (done) | nothing |
| 8 | AI tools | `2026-12-12-ai-tools.md` (done) | nothing |
| 9 | The large test | to write | an OK to update the test server, and real-account tries |
| 10 | Moving day for the test house | to write | which always-on machine; each outside change |

`2026-12-11-thunderphone-receptionist.md` is replaced by part 1 and is deleted.
