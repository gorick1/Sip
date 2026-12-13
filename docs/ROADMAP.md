# SipDeck roadmap

What exists today is in the README. These are ideas for what to build next,
grouped by how much they'd help a home / small-office setup. Nothing here is
committed; pick what you want.

Done: call menus with submenus, schedules with force open/closed, and the
Call flow map (see [CALLFLOW.md](CALLFLOW.md)); intercom, paging and Home
Assistant phone buttons ([INTERCOM.md](INTERCOM.md)); the bulk phone-settings
editor and pictures on phones ([PHONES.md](PHONES.md)); call park with lights for the spots
(tested with simulated phones; the park button and lights still need checking on a real Yealink or
Grandstream phone, see [TESTING.md](TESTING.md)); contacts and the phone
directory, spam screening, follow-me and iPhone QR setup ([PEOPLE.md](PEOPLE.md)); doorbells
on the phones with two-way talk, door unlock, the visitor's picture on colour screens, live
video on Yealink T58/VP59, and a visit log with live transcripts
([DOORBELL.md](DOORBELL.md)); call history and live calls with transfer and hang-up
([CALLS.md](CALLS.md)); configuration history with roll-back, and encrypted nightly backups
with restore ([BACKUPS.md](BACKUPS.md)); voicemail to e-mail with transcript and recording
([EMAIL.md](EMAIL.md)); blocking SIP password guessers, two-step sign-in and the activity log ([SECURITY.md](SECURITY.md)); health checks with alerts to your phone through Home Assistant or e-mail ([HEALTH.md](HEALTH.md)); trusted HTTPS from SipDeck's own home-network-only certificate authority, with an iPhone QR code ([HTTPS.md](HTTPS.md)); a guided first-run setup ([SETUP.md](SETUP.md)); signed in-app updates with automatic roll-back ([UPDATES.md](UPDATES.md)); Music Assistant speakers, hold music from a playlist and ringtones from songs ([MUSIC.md](MUSIC.md)); a polish pass over every page on desktop and iPhone, light and dark (see the UI conventions in [DESIGN.md](DESIGN.md)).

## Strong candidates

| Feature | Why | Size |
|---|---|---|
| **Home Assistant integration (two-way)** | HA service calls to start a wake-up, page a phone, force a schedule open/closed (night mode); SipDeck sensors for missed calls and new voicemail (beyond today’s webhook). | M |

## Useful extras

| Feature | Why | Size |
|---|---|---|
| **Call recording** | Per-extension or on demand (`*1`), listen in the browser, auto-delete after N days. | M |
| **Conference bridge** | `*500` meet-me room with optional PIN (ConfBridge). | S |
| **Parked calls on the web page** | Show who is parked in which spot. Call park itself is done (see above). | S |
| **SMS via Telnyx** | Send/receive texts on your number from the web UI or forward to e-mail/HA. | M |
| **AI receptionist hand-off** | Route unknown callers to your AI agent first with caller context headers; the agent can transfer back to an extension. | M |

## Hardening & operations

| Feature | Why | Size |
|---|---|---|
| **Firmware management** | Serve phone firmware from the provisioning server and roll it out. | M |
| **Browser softphone (WebRTC)** | Make and take calls from the SipDeck page itself. | L |

S = a day or less, M = a few days, L = a week or more.
