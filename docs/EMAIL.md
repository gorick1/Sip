# Voicemail to e-mail

SipDeck can e-mail each new voicemail to the person whose mailbox it is. The
message holds the caller, the time, the length and, when transcription is on,
what was said. The recording is attached as a `.wav` file.

SipDeck sends the mail itself through an outgoing (SMTP) mail server you already
have, so there is no mail server to install on the box. Asterisk is never given
the addresses and never runs `sendmail`.

## Set it up

1. **Settings → E-mail.** Fill in your provider's outgoing server:

   | Provider | Server | Security | User name | Password |
   |---|---|---|---|---|
   | Gmail | `smtp.gmail.com` | STARTTLS (587) | your address | an **app password** (Google account → Security → App passwords; needs 2-Step Verification) |
   | iCloud | `smtp.mail.me.com` | STARTTLS (587) | your iCloud address | an **app-specific password** from account.apple.com |
   | Outlook.com / Microsoft 365 | `smtp.office365.com` | STARTTLS (587) | your address | your password, with SMTP AUTH turned on for the mailbox |
   | Your ISP | as they publish it | usually STARTTLS | | |
   | A relay on your network | its address | None (port 25) | leave blank | leave blank |

   **Send from** is the sender address. Most providers require it to be your own
   address (or an alias of it).
2. Press **Save**, then **Send test** to any address. A failure shows the mail
   server's reason, such as a wrong password or a refused sender.
3. Give each extension an address: Extensions → edit → **E-mail voicemail to**.
   Voicemail must be on for that extension. Mailboxes without an address are
   listed on the card and are not e-mailed.
4. Turn on **E-mail voicemail** and Save.

E-mail settings take effect at once; there's nothing to apply.

## What gets sent, and when

- A new message is picked up within about 15 seconds.
- If voicemail transcription is on, SipDeck waits up to 3 minutes for the
  transcript, then sends with or without it.
- Recordings over **Largest recording to attach** (default 10 MB, about 10
  minutes) aren't attached. The e-mail says so; listen to them on a phone.
  Turn off **Attach the recording** to never attach.
- Each message is sent once, even when it is later moved from New to Old.
  The list of handled messages is kept in `/var/lib/sipdeck/voicemail-mailed.json`.
- Turning e-mail on never sends old messages. Messages left while it was off
  aren't sent later, and nor is anything more than a day old (after a restore,
  for example).
- If sending fails, SipDeck retries after 2, 4, 8 … up to 64 minutes, and gives
  up after a day. The latest result and error are shown on the card and logged.

New voicemail still goes to the Home Assistant webhook as before, if one is set.

## Security

- **STARTTLS** and **TLS** check the server's certificate against the system's
  trusted roots. A self-signed or wrong-name certificate is refused.
- With **STARTTLS**, a server that doesn't offer encryption is refused rather
  than used unencrypted.
- A password is never sent without encryption. **None** is only for a relay that
  needs no sign-in.
- The password is stored in `state.json` (mode 0600). It is shown only as
  `••••••••` and is never sent back to the browser. It is part of encrypted
  backups. A configuration roll-back doesn't change e-mail settings.
- Messages are built by SipDeck. Caller IDs and names go into an encoded subject
  and the text body, never into headers. Addresses with line breaks, angle
  brackets or lists are refused. Attachment names are reduced to letters,
  digits, `.`, `-` and `_`.
- **Send test** needs the CSRF token and can be used once every 10 seconds.
