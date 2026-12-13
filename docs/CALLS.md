# Call history and live calls

## What you get

- **Overview** (the home page) is the house's phone panel: a key for each person
  or room, with a lamp. Green is ready, red is on a call, blinking amber is
  ringing, and hollow is not connected. A key opens that person's page. Calls in
  progress have a running clock, **Transfer** and **Hang up**.
- **For you to look at**, below the panel, lists what needs you: new voicemail
  (play it there), missed calls (**Block** or **Dismiss**), desk phones that
  aren't connected, and problems from Health. Blocking a number turns on spam
  screening if it's off, with everyone else still let through.
- **Call history** (Calls → Call history) lists every finished call: when, type
  (incoming, outgoing, internal, doorbell), who called, who answered, the result
  (answered, missed, voicemail, busy, failed), talk time and the line (trunk).
  Search by number, contact name or extension name; filter by person, type, result
  and period; **Export CSV**; **Delete all**.

Numbers are shown with names SipDeck knows: extension names, and contact names
for outside numbers (matched on the last 10 digits). Otherwise the caller ID
name the carrier sent is shown.

## How it works

Asterisk's `cdr_manager` module sends one `Cdr` event per finished call over the
manager connection SipDeck already holds; SipDeck stores it. Nothing is read from
Asterisk's CSV files and no database is needed.

- Records are kept in `/var/lib/sipdeck/calls/calls-YYYY-MM.jsonl` (mode 0600),
  one file per month. Files older than 13 months are deleted.
- The time of a record is when SipDeck received it minus the call's length, so
  the clock on the SipDeck box decides, not Asterisk's local-time stamps.
- Some calls produce several Asterisk records. SipDeck keeps the useful ones:
  - it skips the bookkeeping halves of Local channels (follow-me legs, the
    doorbell's audio leg);
  - it skips the empty record Asterisk writes after a failed dial;
  - after a transfer the second leg is shown as "Transferred to …".
- An incoming call that only reached a menu or the spam screener (Asterisk
  answered it, but no phone was dialled) counts as **missed**; one that ended in
  a voicemail box counts as **voicemail**.

Live calls come from `CoreShowChannels`, refreshed every 2 seconds while the page
is open (every 10 seconds in a background tab). The calls are grouped by
Asterisk's linked ID.

- **Hang up** ends the call for everyone. It hangs up the channel that started
  the call.
- **Transfer** is a blind transfer. Pick who to move (by default, the caller)
  and a destination: an extension, ring group, feature code or outside number.
  Everyone else on the call is hung up. The destination is dialled as if a
  phone had dialled it, and outside numbers are allowed because an admin asked
  for it. Sending a call to the park code parks it, but only a call that's
  talking to a phone; that phone rings if nobody takes it (see
  [PHONES.md](PHONES.md#call-park)).

Both actions only accept a channel that is in the current live list, and only
names SipDeck creates (`PJSIP/…`, `Local/…;1|2`). Destinations are digits, `*`,
`#` and `+` only. Each action is logged with the admin's name.

## Setup

New installs get it from `install.sh`. It writes:

- `cdr.conf`, which records unanswered and congested calls too;
- `cdr_manager.conf`, with `enabled = yes`;
- the manager user, which now also reads the `cdr` class.

**Existing installs:** run `install.sh` again. Or make the three changes by
hand:

1. Copy `deploy/asterisk/cdr.conf` and `deploy/asterisk/cdr_manager.conf` to
   `/etc/asterisk/`.
2. Add `,cdr` to the `read=` line in `/etc/asterisk/sipdeck_manager.conf`.
3. Run `asterisk -rx "module reload cdr_manager.so"` and
   `asterisk -rx "manager reload"`.
4. Restart SipDeck so it logs in with the new event class.

Check it with `asterisk -rx "cdr show status"`: `cdr_manager` must be listed
under "Registered Backends".

## Privacy

The history holds numbers, caller ID names and durations, never audio. Delete
all removes the files. CSV exports prefix cells that a spreadsheet would treat
as a formula with `'`.
