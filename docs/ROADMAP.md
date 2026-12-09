# SipDeck roadmap

What exists today is in the README. These are ideas for what to build next,
grouped by how much they'd help a home / small-office setup. Nothing here is
committed; pick what you want.

## Strong candidates

| Feature | Why | Size |
|---|---|---|
| **Call history (CDR) + live calls** | See who called, when, how long, which trunk; hang up or transfer a live call from the browser. Asterisk already writes CDRs (CSV or SQLite). | M |
| **Time conditions / night mode** | “After 10 pm, send the main number to voicemail” or a one-tap Do-Not-Disturb-the-house toggle (also exposed to Home Assistant). | S |
| **Auto-attendant (IVR)** | The wake-up menu builder generalised: “Press 1 for the kitchen, 2 for the office, 9 for the AI assistant”, with prompts written in Voice studio. | M |
| **Spam / anonymous call blocking** | Block lists, “reject withheld numbers”, and a short challenge (“press 5 to be connected”) for unknown callers on the Telnyx line. | S |
| **Backups & restore** | One-click download of `state.json` + sounds + voicemail as an encrypted archive; nightly copy to a share or the HA box. | S |
| **Home Assistant integration (two-way)** | HA service calls to start a wake-up, page a phone, toggle DND/night mode; SipDeck sensors for missed calls and new voicemail (beyond today’s webhook). | M |

## Useful extras

| Feature | Why | Size |
|---|---|---|
| **Paging / intercom** | Dial `*80` + extension (or a group) to talk through the phone’s speaker; HA doorbell → page the house. | S |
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
