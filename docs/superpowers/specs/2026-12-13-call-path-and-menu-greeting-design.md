# Call path on the map, and menu greetings written from their keys

Approved by Garrett in chat, 2026-12-13.

## Why
Troubleshooting a call today means reading logs. Showing where a call went on
the Call flow map makes it obvious where it went wrong (for example: reached
the menu, no key ever arrived). Writing a menu's greeting by hand is tedious
and drifts out of date when keys change.

## 1. Call path
- **Recording.** The generated dialplan appends one step per hop to the CDR
  variable `sdpath`; `cdr_manager.conf` maps it to the `SipDeckPath` field of
  the Cdr AMI event; `calls.FromCdr` parses it into `Record.Path []string`.
- **Step words** (slash-separated, ids are SipDeck ids):
  `in:<routeID>` · `tr:<ruleID>:open|closed` · `ivr:<menuID>` ·
  `key:<digit>` / `key:none` / `key:bad` · `rg:<groupID>` · `noanswer` ·
  `ext:<extID>` · `vm:<extOrBoxID>` · `asst:<id>` · `trunk:<id>` ·
  `play:<mediaID>` · `moh:<id>` · `page:<id>` · `hangup`.
- **History.** Each call with a path gets **Show path**, which opens the map
  with the route lit and numbered, the rest dimmed, and a closing note where
  the call ended. The same steps also show as a plain list under the call.
  Calls recorded before this change say "path not recorded".
- Non-goals: rebuilding old calls' paths; network-level detail (audio, SIP).

## 2. Write from choices
- The menu editor gets **Write from choices**: it drafts "Press 1 for …"
  from each key's label (or the destination's name), opens the existing
  text-to-speech sheet with that text to edit, voice and save.
- A menu whose greeting was written from choices remembers the keys it was
  written for; when the keys change, the menu shows "Greeting may be out of
  date" with **Update**. Nothing re-records by itself.

## Approaches considered
- Path via CDR variable (chosen): one field on the existing call record, no
  new state in SipDeck. Tested: the variable reaches the Cdr event.
- Path via AMI UserEvents collected in memory: more moving parts, lost if
  SipDeck restarts mid-call.
- Greeting re-recorded automatically on every key change (rejected: spends
  paid voice credits and changes audio without the person hearing it).
