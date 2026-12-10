# Health and alerts

**Health** (under System) shows everything your phones depend on, checked
every 30 seconds, and SipDeck tells you when something *stays* broken, and
again when it's fixed.

## What's checked

| Area | Check | Problem when | Alerts after |
|---|---|---|---|
| Phone system | Asterisk | SipDeck can't reach Asterisk's manager interface | 1 minute |
| Phone system | Changes waiting | changes aren't applied yet (shown, never alerts) | — |
| Connections | Each trunk | a trunk that registers isn't signed in (rejected, timed out…) | 2 minutes |
| Phones | Each adopted desk phone | it was online and has gone offline (a phone still in its box never alerts) | 5 minutes |
| Storage & backups | Disk space (data, voicemail, sounds; one per disk) | warning under 10% or 2 GB free, problem under 3% or 300 MB | at once |
| Storage & backups | Nightly backup | the last backup failed (problem) or the last good one is over 2 days old (warning) | at once |
| Services | Web certificate | expires within 14 days (warning) or has expired | at once |
| Services | Voicemail e-mail | the last attempt failed | at once (warning) |
| Services | Piper, Whisper, Home Assistant | can't be reached | 3 minutes (warning) |
| Services | Music Assistant | no player connected, or only some | 3 minutes (warning) |

Each row links to the page that fixes it. **This box** shows the SipDeck and
Asterisk versions and uptime, load and memory. The Overview shows a banner
whenever something needs a look.

## Where alerts go

- **A push to your phone through Home Assistant.** With a Home Assistant
  address and access token (Home Assistant page), pick a notify service: the
  companion app on each phone shows up as *Phone: …*. *Card in Home Assistant*
  creates a persistent notification. A problem and its recovery use the same tag,
  so "OK again" replaces the warning on the lock screen.
- **The Home Assistant webhook** (Settings) gets an event for your own
  automations:
  ```json
  {"event": "health", "check": "trunk-…", "title": "Main line isn't signed in",
   "level": "bad", "detail": "…", "recovered": false, "test": false, "time": "…"}
  ```
- **E-mail**, through the mail server in Settings → E-mail.

By default only problems alert; turn on **Warnings too** for the rest.
**Desk phones going offline** can be turned off separately. **Send a test
alert** goes through every destination and says which worked.

Alerts survive restarts: a problem alerted before a restart isn't repeated,
and if it was fixed while SipDeck was stopped the recovery is still
announced. The last 200 alerts are kept in `alerts.jsonl` (0600) in the data
directory, without any tokens.
