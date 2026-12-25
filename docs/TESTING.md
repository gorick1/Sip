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
| `test/security/sec.py` (security checks: auth, CSRF, CSP, headers, lockout, IDOR, path traversal, upload validation incl. picture bombs/SVG, dialplan and Home Assistant YAML injection, TLS versions, file permissions, contact import sanitising, CSV formula defusing, screening/follow-me injection, one-time iPhone links and phonebook keys, doorbell injection/secrets/webhook guessing, visit log sessions/CSRF/ids, ring-picture and video addresses, call history and live-call actions, configuration history and backup restore, outgoing e-mail settings and header injection, SIP block list injection and settings, two-step tickets/CSRF/secrets, activity log queries, local CA: browser-style chain check, path length 0, critical name constraints, leaf-only server certificate ≤398 days, profile without keys, CSRF on renew, key files not served by the provisioning server, guided setup: line breaks/bad numbers/header injection/over 50 people refused, CSRF; updates: CSRF/origin on install and rollback, nothing staged, junk upload, no key material, the web service can't write its own program; provisioning: password-less challenge requests never block, wrong passwords get the address blocked, phone book refused while blocked) | all pass |
| Accounts (Go tests): invites, single-use links, confirm-it's-you gate, session revoke, self-removal guard | pass |
| Accounts in Chromium: setup, invite → password on an iPhone-sized screen, single-use link, sign out/in | pass |
| Call menus & schedules in real Asterisk (Local channels sending DTMF): number → schedule → menu → key 1 rings the phone; submenu → `*` back → `0` ring group; wrong key replays; silence → fallback; direct-dial `101`; schedule follows the real clock and the `mon&tue` day syntax; Force closed renders a fixed branch | pass |
| Call flow map in Chromium (`test/e2e/callflow.js`): search, add a key that builds a new submenu, change a schedule branch, force open, rename/remove keys, collapse dots, drag/zoom, add a catch-all number, list view, apply, iPhone layout | pass |
| Intercom & paging in real Asterisk (SIPp phones): `*80101` reaches only 101 with `Call-Info: answer-after=0` + `Alert-Info: alert-autoanswer`; page group `800` reaches every member but not the caller; a phone on DND is skipped; *Play a recording* pages the group with the file | pass |
| Spam screening in real Asterisk (SIPp carrier calls): a contact rings through showing the contact's name (accents folded); `1900*` prefix and withheld callers rejected; an unknown caller who presses nothing is hung up, one who presses the key is connected and remembered; `*32` from an extension blocks the last outside caller; blocked/failed callers never reach a phone | pass |
| Follow-me in real Asterisk: unregistered desk phone → cell leg goes out the trunk to the follow-me number (stored in the route's dialable form); cell pressing nothing → call returns; cell pressing 1 → caller connected, hang-up propagates; on/off state in AstDB via the API; a number no route can dial is refused | pass |
| Doorbell in real Asterisk with a fake ONVIF doorbell (digest auth, PCMU mic + backchannel) and a SIPp phone: webhook press rings 101 as `"Front Door" <199>`; pickup connects through AudioSocket; the doorbell's 1 kHz tone, echoed back by the phone, reaches the doorbell speaker (8.4 s, ~900 Hz); `#` on the phone calls `lock.unlock` in Home Assistant; hang-up sends RTSP TEARDOWN; dialling `199` talks at the door (~993 Hz loop) | pass |
| Doorbell visit transcript in real Asterisk with real Whisper (wyoming-faster-whisper, tiny.en): the fake doorbell speaks a Piper sentence, the SIPp phone answers and replies with another (`test/sip/phone_talk.xml`), presses `#`, hangs up. Visit log: answered by `Phone 101 (101)` (from the manager DialEnd event), door opened, `0.9s Visitor: Hi there, I have a delivery for Sam. Can somebody come and sign for it?`, `7.0s You: Thanks, please leave it on a porch. I am unlocking the side gate for you now.` (Whisper tiny heard "a porch"); the `#` tone is dropped as non-speech. Unanswered press: ringing, then missed | pass |
| Doorbell picture and video in real Asterisk (fake doorbell streaming an H.264 test pattern): the INVITE to phone 101 carries `Call-Info: <http://127.0.0.1:9088/door/pic/<one-time>.jpg>;purpose=wallpaper`; fetching it returns a 640×360 JPEG in 0.15 s; the visit gets the same snapshot. Phone video address: first frame after 1.4 s, then ~8 fps MJPEG; a 4th viewer gets 503; a wrong key gets 404 after 0.5 s. **Watch** in Chromium shows the first frame after 1.7 s, and closing it ends the doorbell's RTSP session | pass |
| Doorbell unit tests: G.711 against ITU values, AudioSocket framing, digest auth, backchannel negotiation and fallback to listen-only, audio both ways checked by frequency, AAC → ADTS, H.264 keyframe assembly, Home Assistant WebSocket (off→on only, bad token), debounce, webhook key, manager-event unlock; phrase cutting (pauses, clicks ignored, 15 s cap, silent-phone gaps timed by the clock), echo removal and line order, H.264 depacketising (STAP-A, FU-A, newer SPS), JPEG frame splitting, one-time ring pictures (wait, failed snapshot, expiry, bad tokens, IPv6 address skipped), video key lookup, Whisper filler filtering, visit files (0600, reload, 30-day prune, interrupted visits closed, bad ids), missed/answered-by, a full call with both sides transcribed | pass |
| Doorbells page in Chromium (`test/e2e/doors.js`): add with defaults, masked password, edit keeps the webhook key, bad address and number clash refused, unreachable doorbell reported, webhook (right key 204, wrong 404, GET refused), error shown on the row, delete, iPhone layout; Watch on an unreachable doorbell; visit log (who/how long/door opened, chat transcript with times, text never rendered as HTML, snapshot, missed, delete one, delete all removes files) | pass |
| Call history in real Asterisk (SIPp phones and carrier, `cdr_manager`): 101→100 answered, then **Transfer** of the caller to 101 from the API (100 dropped, caller talking to 101) and **Hang up** (a second hang-up of the same channel → 404); history shows the first leg answered by 100 and the second as "Transferred to 101"; an inbound carrier call to the DID answered by 101 (`in/answered`, trunk named); an outbound call from 100 shows `100`, not the trunk caller ID; a caller who only met the spam screener counts as missed; the empty record after a failed dial is dropped. Live calls in Chromium: the card shows both parties and a ticking clock, Transfer (dialog) and Hang up work | pass |
| Call history unit tests: every disposition and direction from real `Cdr` events, Local-channel halves skipped, door leg kept, hostile values stripped, month files (0600, reload, 13-month prune), search by digits and names, filters, paging, today's stats, same-UniqueID legs, live-call grouping (caller first, trunk direction), hang-up/transfer only for live channels, header injection refused | pass |
| House panel, person page, voicemail inbox and the simple call sentence in Chromium (`test/e2e/house.js`, 48 checks, with Asterisk's answers faked in the browser): lamps for busy, ringing, ready and not connected, a hostile caller name shown as text, play, block and dismiss, settings and buttons saved from the person page, filter and delete messages, add voicemail, iPhone layout | pass |
| Call history and Overview in Chromium (`test/e2e/calls.js`): the Overview explains an offline Asterisk, today's totals, recent calls with contact and extension names, history search by name and digits, filters by result and type, an XSS caller name shown as text, CSV export (names, row count), Delete all removes files, iPhone layout | pass |
| Two-step sign-in unit tests: RFC 6238 test vectors, ±1 step window, a code works once, old codes and malformed input refused, otpauth URI; recovery codes (format, case/space/dash tolerant, once only); web flow: setup needs a recent sign-in, wrong code doesn't enable, account endpoints never return the secret or codes, password alone gives a ticket not a session, wrong/made-up/reused ticket refused, recovery code once only, 5 wrong codes end the ticket and count towards the lockout, turning off needs a code | pass |
| Activity log unit tests: 0600 monthly files, old months pruned, control characters stripped, long details cut, filters (person, kind, failed, text), paging, reload from disk; middleware records add/remove with the item's name (including deleted items), failed changes with the reason, sign-in failures with the user name tried, skips previews; CSV | pass |
| Two-step sign-in and activity log in Chromium (`test/e2e/twostep.js`, 26 checks): QR and typeable key, wrong code refused, 10 recovery codes shown and copied, stored hashed, people list flag; password asks for a code with no access before it, wrong code, recovery code sign-in with "9 left"; activity log lists the change with its name and all sign-ins, failed-only, search, CSV follows the filters, 0600 file without secrets; new recovery codes replace old ones; turn off with a recovery code; a used code is refused and the next works; iPhone layouts and one-time-code autofill | pass |
| SIP blocking unit tests (with `-race`): an unknown account's two events count once, `ChallengeSent` ignored, blocked at the 5th failure with ACL `deny=…/32` (0640), Asterisk reloaded, list 0600, account/failures/1 hour recorded; expiry removes it from the ACL; second block 4× longer; survives restart; failures spread beyond the window never block; loopback, LAN, link-local and trusted networks never blocked; LAN blocked with "trust LAN" off; nothing blocked while off; manual blocks refuse bad input, `/8`, `::/0`, loopback, zones, line breaks and multi-line notes, accept a network (masked), IPv4-mapped and IPv6 /48; timed blocks expire, permanent ones don't; unblock twice → not found | pass |
| Security page in Chromium (`test/e2e/security.js`, 22 checks): empty ACL at start, defaults, refusals shown in the sheet (bad address, too wide, this computer), block with an HTML note shown as text, ACL and 0600 list, IPv6 network until removed, line-break injection refused, unblock removes it from the ACL, 404 on a second unblock, settings validation and save, your address shown, warning when off, iPhone layout | pass |
| SIP blocking in real Asterisk: 5 wrong-password REGISTERs from 198.51.100.5 → 401 ×5, then 403 Forbidden from Asterisk's ACL (even with the right password); extension 100 from 127.0.0.1 still registers; the Security API lists the block (automatic, 5 failures, account 100) and the failures; unblock → 401 again; a manual block → 403 | pass |
| E-mail unit tests: STARTTLS with sign-in (TLS used, sender, recipient, attachment byte-exact, encoded non-ASCII subject, a `\r\nBcc:` subject can't add a header, attachment name cleaned), implicit TLS, refusals (server without STARTTLS, password over an unencrypted connection, untrusted certificate, wrong password, addresses with line breaks/brackets/lists, not configured), dot-stuffing and no line over 998; voicemail mailer: no backlog on first run (state file 0600), only mailboxes with an address, subject/text/attachment, Old-folder move and restart don't resend, waits for the transcript, retries with back-off, urgent and too-large notes, sends without a transcript after the wait, nothing left while off or over a day old is sent, gives up after a day; `voicemail.conf` never has an address | pass |
| Voicemail e-mail in Chromium (`test/e2e/mail.js` with `test/fakesmtp`, 32 checks): address validation, defaults, validation messages, mailboxes listed, TLS fills port 465, save from the card, server without STARTTLS refused with a clear message, test rate limit, password masked and kept, password refused unencrypted, clearing the user name drops the password, test message and envelope, a message left while off never sent, turning on, missing-address warning, new message e-mailed with the exact recording and caller/mailbox/length, only for mailboxes with an address, status on the card, handled list 0600, extension form hint, iPhone layout | pass |
| Voicemail e-mail in real Asterisk: 100 calls unregistered 101, leaves a real message (G.711 audio via SIPp); Asterisk's `sipdeck_voicemail.conf` has no address; SipDeck e-mails it to 101's address within 15 s with "Voicemail from \"Phone 100\" <100> (5 s)" and the attachment identical to the spool file; the message already in the box when SipDeck started was not sent | pass |
| Health unit tests: alert only after the grace period, recovery, a blip re-arms the grace, warnings need the policy, Alert=false never alerts, a warning that becomes a problem alerts again, open problems survive a restart (no repeat; recovery announced), removed checks forgotten, test alert; probes for trunks (registered, rejected, off, no sign-in, Asterisk down → never alerts), phones (alert only after seen online; off), backups (off, first night, ok, failed, stale), one disk check per filesystem, services, voicemail e-mail; destinations: webhook body, push with tag and box name, e-mail, failures reported, nothing sent while off except tests, "no destination" | pass |
| Health page and alerts in Chromium (`test/e2e/health.js`, 38 checks, fake Home Assistant inside the test and `test/fakesmtp`): defaults, checks listed with links, validation (non-notify service, line breaks, e-mail without a mail server, unknown fields), Home Assistant reachable, notify services listed from Home Assistant, test alert to webhook + push (tagged) + e-mail, rate limit; Asterisk down for a minute raises webhook + push + e-mail once (not repeated); history with destinations, 0600 file without the token; Overview banner; alerts off; activity log; iPhone layout | pass |
| Trusted HTTPS in Chromium (`test/e2e/https.js`, 32 checks): an untrusting browser refuses the box; key files 0600; Security page shows the fingerprint and names; the downloaded certificate makes a Node TLS client trust the box (and not other names); the provisioning server serves the same file; changing the PBX address re-issues the certificate under the same CA and shows the iPhone QR and profile; iPhone steps; Renew now (fresh certificate, same CA, activity log); health check OK; iPhone layout. Go unit tests (`internal/tlsca`): constraints refuse `bank.com` and `8.8.8.8`, renewal, DHCP address change, reload without re-issue, old self-signed certificate replaced, damaged CA moved aside, iPhone profile | pass |
| Guided setup in Chromium (`test/e2e/wizard.js`, 34 checks): account created with no code; a new admin lands on it; API refusals; suggested address; people, phones, Telnyx line and apply; reopens until finished or dismissed; iPhone layout | pass |
| Signed updates in Chromium (`test/e2e/updates.js`, 24 checks, fake GitHub and a build with a test release key): running version and helper mode; install/download refused before checking; Check now finds 1.1.0 with notes; a tampered binary is refused at download; a good one is staged byte-exact and Install writes the request for the root helper; the helper's result is shown; uploads: swapped program, other key, older version (no downgrade) and junk refused, good bundle staged; bad GitHub signature reported; rollback without a previous version refused; activity log; iPhone layout. Go unit tests (`internal/update`): signature with context, tampering, other keys, path names, version order, hash check on staging, bundles, GitHub source, install → keeps `.prev` → rollback, same version refused, failed self-test changes nothing, staged binary or signature swapped after staging refused, symlinks refused, new version not starting is put back. Also run for real as root: `sipdeck install-update` re-verified, self-tested the new program as `asterisk`, swapped it in and, with no systemd to restart it, put 1.0.0 back | pass |
| Music Assistant unit tests (`internal/music`, against a fake of Music Assistant's Squeezebox server written from aioslimproto's source, and of its WebSocket API): HELO/STAT/RESP framing, WAV and raw 16 kHz PCM streams decoded and paced in 20 ms frames, volume, pause/resume/flush, reconnecting; API sign-in (wrong/missing token), partial results joined, events skipped, playlists, song search, play with shuffle/repeat, errors passed on; the manager: a speaker pages its group and the music arrives over AudioSocket, Stop hangs up; a caller on hold starts the playlist, leaving pauses it; Music Assistant gone → the class's own files; Music Assistant off → files right away; a ringtone records only after the seek; `moh-stream` sends audio, then silence, and exits when Asterisk closes the pipe; config generation and validation; Yealink ringtone provisioning | pass |
| Music Assistant in real Asterisk 20 with `test/fakema`: Asterisk runs `sipdeck moh-stream` as `asterisk` for a Music Assistant class; a call put on hold (`MusicOnHold`, recorded) hears the playlist's tone (346 Hz, full level) within a second and Music Assistant is asked to play then pause; playing to a speaker pages a registered phone (sipp) with auto-answer, and the RTP it receives decodes to the playlist's 608 Hz tone for the 10 s it played, ending on Stop; a ringtone made from a song is served to the phone as a 10 s, 80 KB 8 kHz µ-law WAV, only with the provisioning password | pass |
| Music on the phones in real Asterisk 20 with simulated phones (`test/sip/house.sh`, part `music`): in a two-way page group, music is one-way (neither phone's voice reaches the other) while dialing the group stays two-way; a pause in Music Assistant hangs up the phones at once, playing on pages them again, Stop hangs up. The code before this fails the one-way and pause checks | pass |
| An AI line reached by name, in real Asterisk 20, against a stand-in AI over TLS that answers on a second server and names it in Record-Route (by name and by address; run by hand): the ACK goes to that server, the call stays up, and the AI's transfer to `201` is accepted. With `rewrite_contact=yes`, as before, the ACK went back to the first server and was lost | pass |
| Outside lines behind a home router, in real Asterisk 20 (`test/sip/house.sh`): the simulated phone company and AI send no sound until a packet has come out to them, as a home router would have it. An outside caller sent to the AI hears it, and it hears them; without `rtp_keepalive` neither hears anything | pass |
| Music Assistant 2.11's own player ids and starting volume of 20 (`test/fakema` now behaves the same way): a call on hold in real Asterisk 20 hears the playlist at full level after **Use for everyone** and **Apply changes**; music to a speaker is loud enough to hear at volume 20. The code before this fails the same test. Not run against a real Music Assistant 2.11 | pass |
| Music in Chromium (`test/e2e/music.js`, 40 checks, `test/fakema`): menu entry, off state, API refusals (no address, bad address/token, speaker without a page group, bad URIs, unknown speaker, ringtone without a name or start out of range); save with the address tidied and the token masked; Check connection; a speaker appears in Music Assistant and turns Ready, the playlist picker lists and filters, Play sends `play_media` and the status turns Playing, Stop; hold music needs a playlist, choosing one (double-click) saves it and its player appears, switching back to files drops it; the Music page lists it; ringtone: song search, name filled in, 10 s recorded after the seek, offered in Phone settings, provisioned to a Yealink and served as µ-law under 95 KB behind the password; removing a speaker removes its player; iPhone layout | pass |
| Screenshot tour (`test/e2e/tour.js`): seeds a realistic home (5 extensions, a Telnyx trunk, routes, a ring group, contacts, two Yealink phones, a page group, call history) and opens all 27 pages on desktop and iPhone, light and dark: no page errors, no console errors, no sideways scrolling, every page under 2.5 s; screenshots reviewed by eye | pass |
| Friendly request errors (unit): empty body, broken JSON, wrong types ("“port” should be a whole number"), unknown fields and trailing data each get a plain sentence | pass |
| Backups unit tests: encryption round trip at chunk boundaries (0, 1, 64 KiB ±1, 3 chunks), wrong passphrase, flipped bit, dropped final chunk, truncation, foreign file; archive contents (no tmp, setup token or passphrase; voicemail optional), nothing readable in the file, restore to new folders; staging refuses `../`, absolute, backslash, unknown folders, symlinks, duplicates, invalid configuration and newer formats, and leaves no temp folders; versions (no duplicate on unchanged apply, account/contact changes don't count, summary, field diff with hidden secrets, roll-back keeps accounts and contacts, pruning); scheduler (no passphrase, 0600 passphrase file, missing share reported and not created, copy + same-disk warning, keep N in both folders, nightly tick once at the hour) | pass |
| Backups & history in Chromium (`test/e2e/backups.js`, 32 checks): versions per apply with summaries, none for an unchanged apply, Changes (added, renamed old → new, settings, secrets not listed), roll-back preview and apply (extensions and settings back, nothing left to apply, logged as a roll-back), passphrase (mismatch, 0600, not in state.json), nightly settings, an unmounted share reported and not created, encrypted file on disk, download, wrong passphrase, restore preview counts, restore, still signed in, random file refused, no staging left, iPhone layout | pass |
| Backups in real Asterisk: apply → version; rename + apply → "Extension 100 · Phone 100 renamed changed"; roll back with apply → Asterisk's `sipdeck_pjsip.conf` back to the old name; download with voicemail (88 KB, 21 files from the real spool and sounds folders); add an extension, restore → extension gone, voicemail message back (0640), nothing left to apply | pass |
| Contacts, screening, follow-me, iPhone QR in Chromium (`test/e2e/people.js`): vCard import incl. an XSS name, edit, search, export, screening settings and lists, follow-me setup and route check, QR sheet, one-time link fetched like Linphone, iPhone layout | pass |
| Home Assistant button in real Asterisk: dialling `*901` runs the AGI, the webhook receives `{"extension":"100",…}`, the caller hears a beep; with HA down the caller hears the error tone; automation pushed to HA's config API with the token | pass |
| Provisioning: Yealink HA key = URL key (`type 17`) with the webhook URL, Grandstream falls back to the code; wallpaper served at the phone's screen size (480×272 JPEG for a T54W), needs auth, unknown picture → 404 | pass |
| Provisioning doorbells: colour Yealinks (T54W) get `account.1.picture_info_enable = 1`, black-and-white (T31P) don't; T58/VP59 get `features.doorphone.N.*` (device model 3, name, number 199, unlock `#` only when a lock is set, MJPEG address, auto video), nothing without an HTTP address | pass |
| Phone settings, pictures, intercom and HA pages in Chromium (`test/e2e/phones.js`, 28 checks): bulk change, per-cell edit, reset to profile, brand warnings, picture upload/assign, profile editor, page group, intercom key, HA button with an existing webhook URL, call flow page node, iPhone layout | pass |
| Phone layout & Home Screen app: tab bar, no sideways scrolling, manifest, service worker | pass |
| Everyday features in real Asterisk 20.6 with **simulated phones** (`test/sip/house.sh`): busy light early/confirmed/terminated, also after another Apply; pick up one phone with `*8`+number and `**`+number, the right caller when two phones ring, and `*8201` never takes 2010's call; `#` reaches the other side during an outside call; ring groups skip phones on `*76` or unplugged; intercom; Transfer on the web page, including to an outside number, and a caller moved to a phone without outside calls can't be transferred out by it; a voicemail box two people share (message left for either, light on at both, `*97` with the PIN, both lights off, a blind-transferred caller leaves a message, dialing the box asks for the PIN); an AI line on its own address that may ring the house (calls and transfers reach only people and groups, nothing it dials goes out, no 911 alert, a group can't send its call back, ring-my-cell stays off, incoming rules apply again when the switch is off) | pass |
| Call park, same test: straight transfer and calling `*70` first, spot light right after the first Apply without restarting Asterisk, taking the call from another phone, changes applied while a call is parked, ring-back after the real 3 minutes; a ring-back nobody answers stops after 30 seconds and leaves a message in that person's voicemail, or says nobody is available; with that phone on do not disturb it doesn't ring and the caller goes straight to voicemail; Transfer on the web page parks a call and its phone rings back, refuses a call that is still ringing, and the parked caller can't then be transferred out by a phone without outside calls | pass |
| 911 and 933, same test (the phone company is simulated and the network has no way out; no real 911 call was made): the number arrives unchanged within half a second; exactly one alert with the right sentence when it goes out, is refused, the line is dead or turned off, changes are waiting, the phone isn't allowed outside, with a `9911` prefix rule, and with no rule (the phone hears that the number isn't in service, and the call is never answered); a blocked number then gets through; the "not in service" fallback never answers when a rule covers 911 | pass |
| `govulncheck ./...` | no vulnerabilities |
| fail2ban filter vs. attack logs | matches |

## Fixes made during the review

- Page groups that weren't two-way rendered `sipeck-autoanswer` (a letter
  removed from the context name while dropping the duplex flag), so
  recorded announcements would have failed. Found in real Asterisk, fixed and
  covered by a generator test.
- The mobile table layout printed `[object HTMLInputElement]` for columns
  whose header is a checkbox (also on the Phones page).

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

### Hardening pass (December 2026)

- **Music Assistant could make a phone speaker connect anywhere.** A Slimproto
  `strm` names the address to fetch audio from, so a rogue or compromised
  server could use SipDeck to reach other hosts and ports on the LAN. Streams
  now only come from the Music Assistant server the player is connected to
  (Go test `TestStreamOnlyFromServerHost`).
- **Provisioning guessing was only slowed, never stopped.** An address that
  sends more than 20 wrong secrets in 10 minutes is blocked for 15 minutes.
  Wrong secrets are a bad provisioning password, phone book key, iPhone setup
  link or doorbell key. A phone's first request without a password (to get
  the challenge) never counts. Empty stored credentials are never accepted.
- **Revealing a phone's SIP password and rotating the provisioning password**
  now need a recent sign-in (the same *confirm it's you* step as adding users).
  A stolen browser session can no longer copy phone credentials to make
  calls.
- **Update downloads** refuse redirects from HTTPS to plain HTTP. They
  already refused unsigned files.
- The loopback music listeners accept at most 128 connections each.
- Fixed a data race between the Music Assistant control connection and the
  audio decoder (format update).
- The Phones page and guided setup show the provisioning URL with its
  password hidden. **Show** and **Copy** reveal it, after a recent sign-in.
- Health now checks Music Assistant (players connected).

### UI polish (December 2026)

- Segmented tabs scroll sideways on iPhone instead of wrapping onto two
  lines (Wake-up calls).
- Row buttons on iPhone cards share the width evenly, with no stray button
  left alone on a line.
- Empty lists show the page's own icon instead of a generic list.
- Music has its own speaker icon. The hold-music source picker on Music uses
  the shared segmented style; its separate CSS had restyled the call flow
  inspector's controls.
- Add buttons use the same plus icon everywhere ("+ Telnyx", "+ Schedule",
  "+ Weekends" …). *Play a recording* is no longer a loud primary button in
  every page-group row.
- The screenshot tour (`test/e2e/tour.js`) now covers the Music page, with
  the fake Music Assistant when `SIPDECK_FAKEMA` is set.

### Everyday features on a real Asterisk (December 2026)

`test/sip/house.sh` found one fault, now fixed: a caller parked with
**Transfer** on the web page and not taken for 3 minutes was sent to the phone
company instead of ringing the phone that had the call. Two changes followed:
a ring-back nobody answers now goes to voicemail instead of ending the call,
and the web page only parks a call that is talking to a phone.

How it was run: `house.sh` with `SIPDECK_LIVE_IMAGE` set to a thin image
(this version's program and Asterisk files on top of an existing local SipDeck
image) and `SIPDECK_LIVE_PYTHON=golang:1.26-bookworm` for the simulated phones.
The default path, where `house.sh` builds the full image itself and uses
`python:3.13-alpine`, was run for the shared-mailbox work below.

Seen but not yet decided: a phone that may call outside can't transfer an
outside caller to an outside number either. The line isn't used.

**Still to check on real phones** (Yealink T48S and Grandstream GXP2170):

- the busy lights and the lights for spots 71 to 73
- the pickup button: pressing a blinking busy light
- the park button, and whether the phone lets you hear the spot number

### Shared mailboxes and the AI line on a real Asterisk (December 2026)

`test/sip/house.sh` has a third part, `shared`, with a simulated AI line on its
own address beside the simulated phone company. Tested with simulated phones;
the default path (full image build, `python:3.13-alpine`) ran every part and
every check was ok.

- 201 and 202 share box 300. A missed call to 202 leaves a message in 300, not
  in 202's own box; the message light comes on at both phones; `*97` from
  either one asks for the PIN, plays the message, and then both lights go off.
  Done once from each side.
- A caller blind-transferred to 300 is asked to leave a message, not for a
  PIN. A house phone dialing 300 is asked for the PIN and isn't invited to
  leave a message.
- The AI line calls 201 and they talk. An outside call sent to the AI line
  by an incoming rule is transferred by the AI (REFER) to 201: 201 rings and
  talks to the caller, and the AI's call is over. A REFER inside that call to
  300, to an outside number the house can dial (12025550150) or to 911 gets
  "202 Accepted" and then a 404 from Asterisk; the phone company gets nothing,
  no 911 alert is sent and the AI's call goes on.
- The AI line dialing 12025550150, `911`, `*97`, `*80201` or `71` gets 404 at
  once: no phone rings, the phone company gets nothing and there is no 911
  alert. Each of these checks has a control in the same run: a house phone
  that may call outside dials 12025550150 and the phone company gets it, and
  the phones that must not ring do ring when another phone dials them.
- A group whose next step is the AI line: an outside call to it does reach the
  AI line when nobody answers, but a call the AI line placed to the group
  ends there and the AI line isn't called back.
- With ring-my-cell on for 201 and its cell number set, an outside call to 201
  rings the desk phone and the cell phone, but the AI line's call rings only
  the desk phone.
- With the switch off, the AI line dialing 201 follows the incoming rules
  again (a rule for 201 sent it to 203); a number no rule has doesn't ring.

Results of the final checks (December 2026, Mac binary and Docker, simulated
phones):

- `go vet ./...` clean, `gofmt -l cmd internal` empty, `go test ./...` all ok.
- Browser suites, each on a fresh install: accounts 9, backups 32,
  callflow 36, calls 22, doors 30, house 48, mail 32, music 40, people 57,
  phones 31, security 22, twostep 26, wizard 35: all pass.
- health: 37 pass, 1 fail, "system facts" (known from the first run of
  this work, not looked into here).
- https: the check "renew issued a fresh certificate" is a timing flake. It
  compares the certificates' start times to the second, so a renewal that
  lands in the same second fails it. The program from before shared voicemail
  passed 32 of 32; this version failed once in three runs and passed 32 of 32
  the other two times. The test is not fixed yet.
- updates can't run on a Mac: it expects a Linux program (platform
  `linux-arm64`) and a Mac one reports `darwin-arm64`.

**Still to check on real phones:** the message light and the voicemail button
working with a shared box.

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
SIPDECK_PASS='your admin password' SIPDECK_CA=/var/lib/sipdeck/tls/ca.pem SIPDECK_PROV=http://127.0.0.1:8088 python3 test/security/sec.py

# Accounts / invites / phone layout in a real browser (fresh test install)
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/accounts.js

# Call flow map (another fresh test install: it adds sample menus)
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/callflow.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/phones.js

# Contacts, spam screening, follow-me, iPhone QR (fresh test install)
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/people.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/doors.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/calls.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_VM_DIR=/var/spool/asterisk/voicemail/sipdeck node test/e2e/house.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/backups.js
go run ./test/fakesmtp -addr 127.0.0.1:2526 -dir /tmp/mails &   # for mail.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_SMTP_PORT=2526 SIPDECK_SMTP_DIR=/tmp/mails SIPDECK_VM_DIR=/var/spool/asterisk/voicemail/sipdeck node test/e2e/mail.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_ASTERISK_DIR=/etc/asterisk node test/e2e/security.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck node test/e2e/twostep.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_SMTP_PORT=2526 SIPDECK_SMTP_DIR=/tmp/mails node test/e2e/health.js   # Asterisk stopped
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/https.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_PROV=http://127.0.0.1:8088 node test/e2e/wizard.js
go build -o /tmp/fakema ./test/fakema   # fake Music Assistant, for music.js
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_PROV=http://127.0.0.1:8088 SIPDECK_FAKEMA=/tmp/fakema node test/e2e/music.js
# updates.js needs a build with a test key: see the comment at the top of test/e2e/updates.js
# screenshot tour on a FRESH install (seeds demo data); pictures land in SIPDECK_SHOTS, TOUR_ONLY=calls,settings limits the pages
SIPDECK_URL=https://127.0.0.1:8443 SIPDECK_DATA=/var/lib/sipdeck SIPDECK_SHOTS=/tmp/tour node test/e2e/tour.js

# Everyday features with simulated phones on a real Asterisk. Needs only Docker, builds its own
# containers and removes them; a SipDeck running on the same computer is left alone.
# SIPDECK_LIVE_PARTS="shared" runs only the shared mailbox and AI line checks.
test/sip/house.sh
# with music on the phones as well:
#   CGO_ENABLED=0 GOOS=linux go build -o /tmp/fakema ./test/fakema && SIPDECK_LIVE_FAKEMA=/tmp/fakema test/sip/house.sh

# SIP scenarios (sipp): see comments at the top of each file in test/sip/
sipp -sf test/sip/reg.xml -s 100 -au 100 -ap SECRET 127.0.0.1 -m 1
sipp -sf test/sip/carrier_followme.xml -i 127.0.0.2 -p 5070 -m 1   # follow-me cell that presses 1

# Doorbell bridge with a fake ONVIF doorbell (add a doorbell at 127.0.0.3:8554, admin / door-pass!123, ringing 101)
go run ./test/fakedoor -l 127.0.0.3:8554 &
sipp 127.0.0.1:5060 -sf test/sip/reg_5201.xml -m 1 -p 5201
sipp 127.0.0.1:5060 -sf test/sip/phone_door.xml -p 5201 -rtp_echo -min_rtp_port 16600 -max_rtp_port 16700 &
curl -X POST http://127.0.0.1:8088/hooks/door/<key from the Test sheet>

# Transcripts: the doorbell and the phone speak (8 kHz mono WAVs, e.g. from Piper + ffmpeg -ar 8000 -ac 1)
go run ./test/fakedoor -l 127.0.0.3:8554 -say visitor.wav &
python3 test/sip/wav2pcap.py phone.wav phone_talk.pcap      # phone_talk.xml plays ./phone_talk.pcap
sipp 127.0.0.1:5060 -sf test/sip/phone_talk.xml -p 5201 -m 6 -min_rtp_port 16600 -max_rtp_port 16700 &
```

## Still to check in the large test: AI assistants

Built and reviewed 2026-12-11. Unit tests cover the safety rules only. The live checks below still have to be written and run:

- An outside call to an assistant: the AI answers, gets `X-Original-To`, hands over to a ticked person, and that phone shows the caller.
- No answer within 10 s, a refusal, and an AI that can't be reached: each runs the "If it can't answer" step.
- A blocked caller never reaches the AI.
- After a 911 call, an outside call reaches a person, not the AI and not a hang-up.
- A phones-only assistant refuses outside callers by every route and answers a house phone.
- A hand-over to an unticked number is refused.
- With a real ThunderPhone account (with the user's OK): a call connects over TLS with G.722, the transfer list syncs, and a failed publish followed by publishing in ThunderPhone recovers.

## Still to check in the large test: phone setup

Built and reviewed 2026-12-12. The drivers have run only against stand-in phones. Unit tests cover the safety rules only.

- T48S, T46U, GXP2170: set each one up by signing in. Check that a wrong password is tried exactly once and that Try again doesn't resend it.
- T48S export: check whether `account.N.password` and the Wi-Fi password come out as absent, blank or `********`. Check whether an upload restarts the phone by itself, and whether an Action URI 401 counts toward the web lockout. Confirm the key name the phone uses to report its own MAC.
- T46U: check whether http redirects to https, the exact refusal text for a wrong password, whether `readconfig`/`writeconfig` work, and how it behaves after a lock.
- GXP2170: read back P1360/P1361 and check whether P1361 is hidden. Check the value of P212, and whether P237 accepts host:port. Check whether writing a blank P2/P196 clears them. Then correct the Verified flags in `internal/phones/codes.go`. Put back stays hidden for Grandstream until then.
- GAC2500: set it up by signing in. The requests come from the phone's own pages and have run only against a stand-in. Check that the settings address is kept without `http://`, that the restart is taken, and that its line works from SipDeck's settings file.
- Any phone without its password: factory reset it, let it arrive at a new address through the router's option 66, and check that it reaches Connected through the ARP check, inside the Docker networking SipDeck runs in.
- From a second computer on the network, request `/<phone-mac>.cfg` with no password. Set up, Try again and Put back must never contact that computer, and it must get 401 during the window.
- With the mobile app registered on the same extension and the desk phone's 5060 blocked, the phone must not show Connected.
- After a phone moves to its own password, the shared password gets 401 for its file, picture and ringtone.
- Make PointAt fail on purpose on a phone that had a settings-file login for FreePBX. The login must still be there afterwards.
- Setup by signing in to a phone on another network is expected to stop at "can't confirm this is the phone" until the MAC readers are confirmed.

## Still to check in the large test: Connections and the internet tunnel

- With a real Cloudflare tunnel token: SipDeck starts `cloudflared`, the pill turns "Connected", and **Check it now** says it reaches SipDeck's door.
- Point the hostname at the admin port (8443) and at the phone setup port (8088) on purpose: both refuse with 403, and the check names the wrong port.
- From outside the house, `https://<hostname>/` and `/api/state` give 404, and nothing of the admin page shows.
- Build the Docker image and run `deploy/install.sh` on Debian 12 / Ubuntu: `cloudflared` is installed from Cloudflare's repository.
- Turn the tunnel off: `cloudflared` stops within 10 seconds. Restore a backup with the tunnel on: it starts, and the restore dialog warns to turn it off on the old box.
- Unplug the internet for 2 minutes with the tunnel on: Health shows the problem, and it clears when the internet is back.

## Still to check in the large test: texting

Built 2026-12-12. Unit tests cover the safety rules (the send gate, the hourly limits, the signed webhook, STOP and START). The browser suite `test/e2e/texting.js` runs against a fake Telnyx on this computer. The checks below need a real Telnyx account (with the user's OK) and the internet tunnel working:

- A text in: send a text to the house number from a cell. It shows in Messages within a few seconds, unread, and the webhook address from the Texting card is accepted by Telnyx (the messaging profile's webhook shows no failures).
- A reply out: reply from Messages. The cell gets it, from the house number, and the thread moves from Sent to Delivered.
- STOP and START: reply STOP from a cell. Telnyx answers it by itself, the thread says replies are off, and a reply from Messages is refused. Reply START: replies work again, and the person's "They replied STOP" line is gone.
- Number status: add a toll-free number and a local number. Each shows "Can text", or the plain reason with a Fix this in Telnyx link that opens the right page (toll-free verification, 10DLC).
- A forward to a cell: tick a person who agreed on the number. A text from an outside cell reaches their cell as "Text from ...", and their first text from the house ends with "Reply STOP to stop." A text from that person's own cell is not forwarded back to them.
- The limits: more than 10 texts an hour from one outside sender are not forwarded after the tenth, and the activity log says why.

## Still to check in the large test: Telnyx sign-in

Built 2026-12-12. The Go tests and `test/e2e/lines.js` run against a fake Telnyx on this computer. They check the sign-in handling (single-use state, one session only, nothing saved), what SipDeck may write at Telnyx, retries and moving a number back. The checks below need a real Telnyx account (with the user's OK) and have not been tried:

- **Sign in with Telnyx** from `https://<the box's address>:8443`: Telnyx accepts the return address (a home IP over https), shows its own page, and sends the person back to SipDeck's setup or Connections. If Telnyx refuses the address or the registration, note what it said.
- Press **Sign in with Telnyx** twice from the same address: the second time SipDeck reuses its saved OAuth client. Delete the client at Telnyx, press it again: SipDeck registers a new one.
- With the sign-in done, the numbers list matches the portal, with the right 911 address state for each number.
- Make a line for a number that is not in use. Telnyx shows one new credential connection called "SipDeck" with the right outbound voice profile and the number on it. The line shows **Working** under Connections after Apply, and a call out and a call in both work.
- Make a line for a number that another connection uses. The number stays where it was. **Move my number to SipDeck**, then call it: SipDeck rings. **Move it back**: the old system rings, and the connection in Telnyx is exactly the one it had before.
- Press **Sign out of Telnyx**, and wait an hour after a sign-in: in both cases Telnyx's list of authorized apps no longer shows SipDeck's access.
- No Telnyx connection, number, 911 address or billing setting other than the one new connection and the one number moved was changed.

## Still to check in the large test: alerts

Built 2026-12-12. Unit tests cover the safety rules (911 through quiet hours and the hourly limit, a text without agreement, missed calls once per call, voicemail once per message). The browser suite `test/e2e/alerts.js` checks the person page against a test install with no real channels. The checks below need real phones, a real mail server and Home Assistant:

- A call that Asterisk answers first (a call menu, spam screening or an AI) and that then rings the house phones with nobody answering: the missed-call alert must still arrive once. Check the call history for this call: if Asterisk writes the menu part and the ring part as two records, the alert is decided by the ring part. Also hang up inside the menu: no alert.
- A missed call: ring a house number from an outside phone and let it go unanswered. Everyone with "Missed calls" ticked is told once, even if the number rings a group of phones. Answer the call on one phone of a group: nobody is told.
- Voicemail with a transcript: leave a message with Whisper on. The alert arrives with the transcript in it, within about 2 minutes, and not again after restarting SipDeck. With voicemail e-mail turned off the alert still arrives.
- The doorbell: press it. Everyone with "Doorbell" ticked is told "<door name>: someone's at the door" as the ring starts, not when the visit ends.
- A line or phone offline: unplug a desk phone, or the line's registration, for more than 5 minutes. Everyone with "A line or phone goes offline" ticked is told. This works even when the house-wide alerts are off; the phone must have been online since SipDeck started.
- A test 933 call during quiet hours: set quiet hours around the current time, then dial 933 from a house phone. The 911 alert arrives on every channel chosen, and again for someone who chose nothing but has a cell (with agreement), an e-mail address or a Home Assistant notification name saved. A missed call in the same hour is skipped.
- Texts go through the texting rules: someone who ticked Text but hasn't agreed gets no text, their e-mail still arrives, and the activity log says why.
- A 911 alert whose chosen channel can't deliver (someone who ticked only Text and replied STOP): their e-mail or Home Assistant notification still gets it, and the activity log says which went. Two alerts in a row on one phone show as two notifications, and the 911 one is not replaced.
- More than 30 alerts to one person in an hour: the extra ones are dropped, the activity log says so once, and a 911 call still goes through.
- Send a test alert on a person with a real cell, e-mail address and notification name: each channel says "sent" and the message arrives.

## Still to check in the large test: AI tools

Built 2026-12-12. Unit tests cover the safety rules (tokens, signatures, who can be texted, which rooms can be rung, the hourly limits) and that adding tools in ThunderPhone keeps the agent's other tools. The browser suite `test/e2e/aitools.js` checks the Tools section of the assistant sheet. The checks below need a real ThunderPhone account, texting, a voice for the voice studio and the tunnel:

- With a ThunderPhone key and the tunnel on, tick two tools, press **Add these tools in ThunderPhone** and confirm. The agent in ThunderPhone has "SipDeck: <tool>" integrations with the `X-SipDeck-Token` header, any tool it already had is still there, and the agent is published. With unpublished edits on the agent, SipDeck refuses and says so, and changes nothing.
- Untick a tool and add again: only that SipDeck tool comes off the agent. Make a new token and add again: the tools carry the new token and calls with the old one are refused.
- Check whether ThunderPhone needs the agent published again after a tool's header changes (making a new token while the tools are already added).
- Call the assistant and ask it to text a person by name. The person gets "<assistant name>: <message>" from the first texting number, and the activity log shows the assistant, the person and "AI tool used", never the text. Ask it to text a phone number, and to text someone who hasn't agreed: it says plainly that it can't, and nothing is sent.
- Ask it to ring a room (an extension) and a paging group with a short spoken message. The phone rings, the message plays once when answered, and a message to an extension or group that doesn't exist, or to 911, rings nothing. With no voice chosen in the voice studio it says "Spoken messages aren't set up in SipDeck."
- Ask "did anyone call today?" and "any new texts?": the answers match the Calls and Messages pages, with times in the house's time zone.
- Ask it to send an alert: everyone with "Messages from AI assistants" ticked is told.
- The 21st text or alert in an hour from one assistant is refused with "I've sent too many texts this hour. Try again later." while a second assistant still works.
- From outside the house, through the tunnel: `curl -X POST https://<hostname>/tools/text_person -d '{}'` with no token, and again with a wrong `X-SipDeck-Token`, answers 401 and does nothing. A tool that is off for the assistant answers 403.
- With the signing secret saved (after adding tools), a request with the right token but a missing or wrong `X-ThunderPhone-Signature-V2` answers 401.

## Still to check in the large test: FreePBX import

The reader was written from FreePBX's documented backup layout and a made-up fixture (`go run ./test/fakefreepbx out.tar.gz`), not from a real backup. Nothing below has been confirmed:

- Upload a real FreePBX 16 or 17 backup (.tar.gz) from Admin, Backup & Restore. Note its version, then check the version SipDeck shows on the Check screen. SipDeck looks for it in `metadata.json` under `pbx_version`, then `freepbx_version`, then the framework module's version, then `version`. Fix the order in `internal/freepbx/read.go`, then add the version to `testedVersions` in `internal/freepbx/found.go` so the warning goes away.
- Check each list against FreePBX itself: extensions and voicemail PINs, ring groups (members, ring time, the destination when nobody answers), paging groups, feature codes, incoming routes, outgoing routes (strip and prepend), trunks, Contact Manager contacts. Field names and shapes in `Core.json`, `Voicemail.json`, `Ringgroups.json`, `Paging.json`, `Contactmanager.json` and `Featurecodeadmin.json` are assumptions. Record any that differ.
- Check that FreePBX's feature code names map to the right SipDeck star codes (myvoicemail, dialvoicemail, dnd_toggle, pickupexten, echotest, intercom-prefix, fmf_toggle, wakeup).
- Try an older backup (FreePBX 13 or 14, a .tgz of SQL dumps). Check which tables are read and that voicemail PINs are noted as missing.
- Try a large backup (a gigabyte or more with recordings): the upload should finish without the box running short of memory, and the file should not be written anywhere.
- Bring a backup over, then confirm the phone line comes over switched off and the rules appear after the existing ones. Turn the line on, move one phone, then move the number.
