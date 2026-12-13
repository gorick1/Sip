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
Asterisk versions and uptime, load and memory. The Overview lists
problems under **For you to look at**.

## When someone dials 911

- **The house is told.** As soon as a phone here dials 911, SipDeck sends
  *911 was dialed from Office*, with the time. A prefix your rules drop (9911,
  say) counts too. It's sent even if the call can't go out. The alert says so
  when that phone isn't allowed outside calls, or no outgoing rule with a line
  that's turned on covers 911. It can't tell whether 911 answered.
- **911 can call back.** For 2 hours, outside calls skip spam screening and the
  block list. Those calls show as *After a 911 call* under Calls → Spam
  screening. Another 911 call starts the 2 hours again.

Dialing **933**, the 911 address check, does the same, but the alert says *911
test from Office*. It's sent even if **Warnings too** is off.

These alerts go to the places below, and not at all if **Send alerts** is off.
The 2 hours apply either way. SipDeck only listens for the call, so it can't
delay it.

SipDeck can't notice a 911 call while it's stopped or not connected to Asterisk,
and it ignores an outside caller who is transferred to 911. After updating
from a version without this, SipDeck shows that changes are waiting. Apply them
so a 911 call that no outgoing rule covers is noticed.

While changes are waiting to be applied, the phones still follow the old
settings, so SipDeck can't be sure whether a call went out. If it looks as if it
didn't, the alert says *It may not have gone out, so check on them.* A 911 call
dialed with a prefix can also be missed if its rule was changed or deleted and
that isn't applied yet.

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
