# SipDeck roadmap

What exists today is in the README. These are ideas for what to build next,
grouped by how much they'd help a home / small-office setup. Nothing here is
committed; pick what you want.

Done: call menus with submenus, schedules with force open/closed, and the
Call flow map (see [CALLFLOW.md](CALLFLOW.md)); intercom, paging and Home
Assistant phone buttons ([INTERCOM.md](INTERCOM.md)); the bulk phone-settings
editor and pictures on phones ([PHONES.md](PHONES.md)); contacts and the phone
directory, spam screening, follow-me and iPhone QR setup ([PEOPLE.md](PEOPLE.md)); doorbells
on the phones with two-way talk, door unlock, the visitor's picture on colour screens, live
video on Yealink T58/VP59, and a visit log with live transcripts
([DOORBELL.md](DOORBELL.md)).

## Strong candidates

| Feature | Why | Size |
|---|---|---|
| **Call history (CDR) + live calls** | See who called, when, how long, which trunk; hang up or transfer a live call from the browser. Asterisk already writes CDRs (CSV or SQLite). | M |
| **Backups & restore** | One-click download of `state.json` + sounds + voicemail as an encrypted archive; nightly copy to a share or the HA box. | S |
| **Home Assistant integration (two-way)** | HA service calls to start a wake-up, page a phone, force a schedule open/closed (night mode); SipDeck sensors for missed calls and new voicemail (beyond today’s webhook). | M |

## Useful extras

| Feature | Why | Size |
|---|---|---|
| **Follow-me to your cell** | Ring the desk phone, then your mobile via Telnyx if unanswered. | S |
| **Call recording** | Per-extension or on demand (`*1`), listen in the browser, auto-delete after N days. | M |
| **Conference bridge** | `*500` meet-me room with optional PIN (ConfBridge). | S |
| **Call parking UI** | Show parked calls and which BLF key lights up. | S |
| **SMS via Telnyx** | Send/receive texts on your number from the web UI or forward to e-mail/HA. | M |
| **Voicemail to e-mail with transcript** | Already transcribed — add SMTP settings and attach audio + text. | S |
| **AI receptionist hand-off** | Route unknown callers to your AI agent first with caller context headers; the agent can transfer back to an extension. | M |

## Hardening & operations

| Feature | Why | Size |
|---|---|---|
| **Admin 2FA (TOTP / passkeys)** | Second factor for the web UI. | S |
| **Audit log page** | Who changed what, when (the log lines exist; add a viewer). | S |
| **SIP brute-force auto-block** | Watch Asterisk security events and block offending IPs (nftables), fail2ban-style. | M |
| **Let’s Encrypt / local CA** | Trusted HTTPS without the browser warning. | S |
| **Firmware management** | Serve phone firmware from the provisioning server and roll it out. | M |
| **Browser softphone (WebRTC)** | Make and take calls from the SipDeck page itself. | L |

S = a day or less, M = a few days, L = a week or more.
