# SipDeck

A small, fast, modern web manager for **Asterisk** — a replacement for FreePBX
that keeps only what a home or small office actually uses.

* One 12 MB Go binary with the web UI built in. No PHP, no database server, no Node at runtime.
* Drives a **stock Asterisk 20+** (PJSIP). SipDeck writes its own `sipdeck_*.conf`
  files and reloads only what changed.
* Every input is validated against strict allow-lists before it can reach an
  Asterisk config, a dialplan argument, a phone config or an AMI command.

See [`docs/DESIGN.md`](docs/DESIGN.md) for the full plan and security design.

## What it does

| Area | Features |
|---|---|
| **People & rooms** | Generated 24-char SIP secrets, voicemail on/off + PIN + e-mail, codecs, outbound permission, caller ID, pickup groups, per-extension hold music. |
| **Desk phones** | Finds phones three ways: SIP `OPTIONS` sweep of a LAN subnet (MAC from ARP), phones requesting a config from the provisioning server, and unknown devices trying to register. Adopt a phone in one click (optionally creating its extension). |
| **Set up a desk phone from one screen** | Pick a found phone, say whose it is, and press **Set up this phone**. SipDeck signs in to the phone once (never guessing a password twice), saves its old settings and buttons, points it at SipDeck, restarts it and checks it connects. Phones SipDeck can't sign in to get a short reset guide and router help. **Put it back the way it was** returns a phone to its saved settings. See [docs/PHONES.md](docs/PHONES.md). |
| **Phone settings (bulk)** | Pick all phones, one or several, change a setting in a short form, and it's sent to them at once (SIP NOTIFY check-sync). Shows which values are set on the phone, inherited from its profile, or the phone's default; tap a cell to change one phone. Profiles for shared settings, key layouts (BLF, speed dial, intercom, page, Home Assistant, park…), per-phone key overrides. See [docs/PHONES.md](docs/PHONES.md). |
| **Call park** | Transfer a call to `*70`; it waits in a free spot (71 to 79) and that spot's light comes on. Call `*70` first, then transfer, to be told the spot. Anyone takes it by dialing the spot or pressing its lit button. After 3 minutes an unclaimed call rings the phone that parked it for 30 seconds, then goes to that person's voicemail. Phone buttons can show the spots as busy lights. See [docs/PHONES.md](docs/PHONES.md). |
| **Pictures on phones** | Upload photos and put them on phone screens as wallpaper, cropped to each model's screen (Yealink, Grandstream, Poly). |
| **Intercom & paging** | `*80` + extension to talk through a phone's speaker; page groups (`800` = whole house), two-way or announce-only, with beep; play a saved recording through a group; page groups as call destinations (doorbell → page the house). Phones are provisioned to auto-answer. See [docs/INTERCOM.md](docs/INTERCOM.md). |
| **Contacts & phone directory** | One address book: import from iPhone/iCloud (vCard) or CSV, export, favorites. Contacts' names show on every phone when they call, and the directory (extensions, favorites, contacts) appears on Yealink, Grandstream and Poly phones automatically. See [docs/PEOPLE.md](docs/PEOPLE.md). |
| **Spam screening** | Block lists with prefixes (`1900*`), allow list, withheld-number rule, and a "press 4 to be connected" challenge robocallers fail. Callers who pass are remembered; `*32` blocks the last caller from any phone; a log with one-tap block/allow. |
| **Ring my cell too** (follow-me) | Ring your cell after (or with) the desk phone, up to 3 numbers, with "press 1 to accept" so your cell's voicemail can't take SipDeck calls. `*21` toggles it from the desk phone. |
| **iPhone as an extension** | Scan a QR code in Linphone and the phone is set up. The code is a one-time, 15-minute link, not the password. |
| **Doorbells** | Press the Reolink (or other RTSP/ONVIF) doorbell and the phones ring as “Front Door”; pick up to talk through it (its mic to the phone, your voice to its speaker over ONVIF two-way audio), press `#` to open a Home Assistant lock, or dial `199` to talk at the door anytime. Colour-screen Yealinks show a fresh picture of the visitor while ringing, T58/VP59 get live video with an Unlock button, and **Watch** shows the camera in the browser. A visit log keeps a snapshot, who answered, and a live Visitor/You transcript (Whisper; text only, no audio kept). Triggered by the Home Assistant visitor sensor or a webhook; no cloud. See [docs/DOORBELL.md](docs/DOORBELL.md). |
| **Backups & undo** | Every Apply is saved: see exactly what changed and roll back in one click. Encrypted backups (AES-256-GCM, scrypt passphrase) of everything — configuration, recordings, voicemail, call history, certificates — nightly to the box and a mounted share (e.g. Home Assistant's Samba), downloadable, and restorable with a preview first. See [docs/BACKUPS.md](docs/BACKUPS.md). |
| **Call history & live calls** | Every call with who answered, result (answered, missed, voicemail…), talk time and line; search, filters and CSV export. The Overview shows calls in progress with a running clock and **Transfer** / **Hang up** buttons, plus today's totals. Contact and extension names everywhere. See [docs/CALLS.md](docs/CALLS.md). |
| **Home Assistant buttons** | Turn a phone key into the trigger for a Home Assistant automation via its webhook. On Yealink phones the key opens the webhook URL itself (no call); other phones dial a code and SipDeck calls the webhook. Use existing webhook IDs, import webhook automations from HA, or have SipDeck write/create the automation. |
| **Provisioning** | Yealink (`<mac>.cfg`), Grandstream (`cfg<mac>.xml`), Poly/Polycom (`<mac>.cfg` + `<mac>-sipdeck.cfg`). HTTP Basic-auth, LAN-only, adopted phones only. |
| **Phone lines** (trunks) | Presets for **Telnyx** (credential connection, registration, E.164 normalisation, Telnyx signalling ranges), **AI agent** (any SIP URI, optional auth, custom `X-` headers such as an agent ID; a switch lets it ring people and groups, by calling in or by transferring its call, never outside numbers. Turn this on only if that address is used by your AI alone. Anything that calls from it can ring the house phones. With it on, calls arriving on that line can only reach people and groups, and it needs an address no other line uses. If any of the AI line's addresses is a host name, it can then only hand back calls SipDeck sent it, not place new ones), **Home Assistant** (VoIP / Assist on port 5060), and generic SIP. TLS + SRTP option. |
| **Connections** | One page for how SipDeck reaches the outside: phone lines, AI services (ThunderPhone) and an optional Cloudflare Tunnel for texts and AI tools. The tunnel uses a pasted token, opens no router ports and reaches only a small "public door"; the admin page refuses anything that came through Cloudflare. |
| **AI assistants** | An AI that answers a number like a person does (for example 301). Add a ThunderPhone agent from a list, or any AI at a SIP address. Choose which people and groups it can put callers through to, whether only house phones can call it, and what happens if it can't answer. SipDeck keeps a ThunderPhone agent's transfer list in step by itself; for another AI it shows the numbers to copy. Send incoming calls to it from Where calls go. The Overview says how many calls the AI couldn't answer today. |
| **Where calls go: Going out / Coming in** | Outbound routes with patterns, strip/prepend and ordered trunk failover. Inbound routes from each DID (or “any”) to an extension, ring group, call menu, schedule, voicemail, AI agent, Home Assistant, recording or hold music. |
| **Where calls go: the map** | A zoomable map of where every call goes, drawn top-down like a network diagram: each phone number → schedules → call menus → submenus → phones, groups, voicemail or your AI agent. Tap anything to see it and send its calls somewhere else. **Call menus** (“press 1 for the kitchen”, with submenus, a back key, dial-an-extension and a no-key fallback) and **schedules** (open hours vs. after hours, with one-tap *Force open / Force closed* for holidays or night mode). Pinch or drag on phones; a list view is one tap away. See [docs/CALLFLOW.md](docs/CALLFLOW.md). |
| **Star codes** | Built-ins (`*97` my voicemail, `*98` any voicemail, `*62` wake-up, `*43` echo test, `*8` pickup, `*76` DND toggle, `*21` follow-me toggle, `*32` block the last caller) — renumber or disable them — plus your own codes, e.g. `*200` → AI agent, `*300` → Home Assistant. Collisions with extensions are rejected. |
| **Media** | Drag-and-drop upload (MP3, WAV, OGG/Opus, FLAC, M4A, WebM) or record in the browser. Converted to 8 kHz and 16 kHz WAV by ffmpeg. Hold-music **playlists with shuffle** or fixed order. |
| **Music Assistant** | Page groups show up in Music Assistant (and Home Assistant) as speakers: play a playlist or radio to the kitchen phones. Hold music can be a Music Assistant playlist that plays while someone's on hold and pauses after, with your own files as a fallback. Turn 10 seconds of any song into a Yealink ringtone. See [docs/MUSIC.md](docs/MUSIC.md). |
| **Voice studio (text-to-speech)** | Type a prompt, pick a voice, hear it in about a second, save it. Every sound picker (wake-up characters, menus, prompts) has a **✦ Write** button, and saved prompts can be rewritten in place without breaking anything that uses them. Runs locally on **Piper** (Home Assistant add-on, Wyoming protocol); optional **OpenAI** voices (follow style directions such as “a cheerful pirate”) and **ElevenLabs** voices (including clones). Characters can have their own default voice and style. |
| **Voicemail** | Each person's box and shared ones; listen to and delete messages in the browser; MWI on phones. Optional **Whisper** transcription shown next to each message and sent to Home Assistant. **E-mail** each new message to its owner with the transcript and the recording attached, through Gmail, iCloud, Outlook or any SMTP server; no mail server on the box. To send a caller to a shared mailbox, use blind transfer; an attended transfer connects them to the mailbox's PIN prompt instead. See [docs/EMAIL.md](docs/EMAIL.md). |
| **Wake-up calls** | Callers dial `*62`, pick a **character** from your **menus**, key in the time (HHMM; optional AM/PM and repeat prompts), and hear the character confirm. At wake time SipDeck calls the extension, plays that character’s wake-up recording, and offers “1 = I’m up, 2 = snooze”. Retries if unanswered, daily/weekday repeats, schedule from the web too, and optional **Home Assistant webhook** events (scheduled / done / missed) for automations. |
| **Health and alerts** | One page that checks Asterisk, every trunk's registration, adopted desk phones, disk space, nightly backups, the web certificate, voicemail e-mail and the Piper/Whisper/Home Assistant servers every 30 seconds. When something stays broken you get a push on your phone through the Home Assistant app, a webhook event and/or an e-mail, and another when it's fixed. See [docs/HEALTH.md](docs/HEALTH.md). |
| **Trusted HTTPS** | SipDeck makes its own certificate authority, locked to home-network addresses, so the admin page opens with a padlock once you trust it — scan a QR code on an iPhone, or download the certificate on a computer. It renews by itself and follows address changes. See [docs/HTTPS.md](docs/HTTPS.md). |
| **Guided setup** | Right after you create the admin account: add the people in the house, set up the desk phones it finds, and connect your Telnyx number (outbound, 911 and incoming calls ringing everyone, then voicemail) — then apply. See [docs/SETUP.md](docs/SETUP.md). |
| **Move from FreePBX** | Upload a FreePBX backup (.tar.gz) and SipDeck lists what can come over: people and voicemail, ring groups, paging, star codes, incoming numbers, outgoing rules, phone lines and contacts. Tick what you want, resolve clashes, bring it over in one all-or-nothing step, then follow a six-step guide for your phone line, phones and number. The backup is read in memory and never kept. |
| **Signed updates** | System → Updates checks GitHub for a newer release, verifies its ed25519 signature and hash, and installs it through a small root helper that self-tests the new program and rolls back by itself if it doesn't start. Upload a release file for boxes without internet, or go back to the previous version. See [docs/UPDATES.md](docs/UPDATES.md). |

## Install

**Step-by-step instructions, from choosing a computer to your first call: [docs/INSTALL.md](docs/INSTALL.md).** The short versions follow.

## Try it first with Docker (any Linux box, leaves FreePBX alone)

```sh
git clone https://github.com/gorick1/Sip && cd Sip
docker compose up -d --build
docker compose logs sipdeck | grep -A3 "test server"   # the address to open
```

The container runs Asterisk and SipDeck together with host networking (SIP and
RTP need it). The host must not already use 5060/udp, 8443, 8088 or
10000-20000/udp; on a machine that does, change the SIP port in Settings first.
Data lives in Docker volumes; `docker compose down -v` wipes the test install.
Run the test suites from `docs/TESTING.md` against it.

## Install (Debian 12 / Ubuntu 22.04+)

```bash
git clone https://github.com/gorick1/Sip.git && cd Sip
sudo env PATH="$PATH" ./deploy/install.sh
```

The installer builds SipDeck, so it needs Go 1.26+ from [go.dev](https://go.dev/dl/) first
(Debian's own Go is too old). [docs/INSTALL.md](docs/INSTALL.md) has the commands.

The installer installs Asterisk + ffmpeg, **backs up `/etc/asterisk`**, writes
SipDeck’s minimal base configs, creates a loopback-only AMI user with a random
secret, builds SipDeck and starts it under a hardened systemd unit. Then
open `https://<server>:8443/` from your home network and create your admin
account (12+ character password). No code is needed at home, so do it right
after installing: the first person to open the page becomes the admin. From any
other network, SipDeck asks for the code in `/var/lib/sipdeck/setup-token`.
Guided setup then walks you through the rest ([docs/SETUP.md](docs/SETUP.md)).

The very first visit shows a certificate warning. SipDeck makes its own
small certificate authority that can only vouch for home-network addresses;
trust it once on each device (Security → Other devices has a QR code for
iPhones) and the warning is gone for good — see [docs/HTTPS.md](docs/HTTPS.md).
To use your own certificate instead, set `SIPDECK_TLS_CERT` and
`SIPDECK_TLS_KEY`, or put SipDeck behind a TLS reverse proxy on the same host
(`SIPDECK_LISTEN=127.0.0.1:8080`, `SIPDECK_DISABLE_TLS=1`, `SIPDECK_TRUSTED_PROXY=1`).

### Recommended layout: SipDeck on a thin client, voices on Home Assistant

SipDeck and Asterisk are light — an old Dell Wyse / thin client (2 GB RAM is
plenty) runs them comfortably. Speech models are the heavy part, so run them on
the Home Assistant machine instead:

```
 phones ──SIP──▶  Wyse: Asterisk + SipDeck  ──Wyoming (TCP)──▶  HA box: Piper :10200
                                                              └─▶       Whisper :10300
```

1. In Home Assistant: **Settings → Add-ons → Add-on store**, install **Piper**
   and **Whisper**, start both. (They also power HA’s own voice assistant.)
2. In SipDeck: **Voice studio → Voice servers**, enter the HA box’s IP with ports
   10200 and 10300, press **Test connection**, then pick a default voice.
3. Optional: turn on **Transcribe voicemail**. Larger Whisper models (set in the
   add-on) transcribe phone audio more accurately; `base` or `small` is a good
   balance on a mini PC.

Only SipDeck talks to the Wyoming ports, so keep 10200/10300 reachable on the
LAN only. Nothing leaves your network unless you add an OpenAI or ElevenLabs key.

### Moving from FreePBX

Run SipDeck on a fresh machine or VM (the installer replaces Asterisk’s base
configs). Re-create extensions with the same numbers, point phones at the new
provisioning URL (Phones page), move your Telnyx connection to the new server’s IP,
and upload your hold music.

## Quick start

1. Create your account. Guided setup adds people, phones and your Telnyx number.
2. **Connections** → add your **AI agent** or **Home Assistant** if you use them.
3. **Where calls go** → *Coming in* for what rings when someone calls you, *Going out* for what your phones can dial.
4. **Desk phones** → find more phones. If one doesn't appear, put the provisioning URL into it (or DHCP option 66).
5. **Phone settings** → volume, screen, time zone and pictures. **Phone buttons** → what the side keys do.
6. **Media** → upload hold music → create a playlist with Shuffle → choose it as the default in Settings.
7. **Voice studio** → connect Piper (see above), then in **Wake-up calls** create characters and press **✦ Write** next to each line to type it and hear it — or record lines on the Media page. Add a menu and enable the service.
8. Press **Apply changes** (top bar) whenever it is highlighted.

## Accounts and the iPhone app

Accounts supports several people with passwords, one-time invite links and a
list of signed-in devices. People can also sign in with your own login system
(Pocket ID, Authentik or anything else that speaks OpenID Connect). SipDeck also installs on the iPhone Home Screen as a
full-screen app with a phone layout, using its LAN address. You don't need a
domain. See [docs/ACCOUNTS.md](docs/ACCOUNTS.md).

## Configuration (`/etc/sipdeck/sipdeck.env`)

| Variable | Default | Meaning |
|---|---|---|
| `SIPDECK_LISTEN` | `:8443` | Admin UI (HTTPS). |
| `SIPDECK_TLS_CERT` / `SIPDECK_TLS_KEY` | SipDeck's local CA | Certificate files. |
| `SIPDECK_DISABLE_TLS` | — | `1` only behind a TLS proxy; requires a loopback `SIPDECK_LISTEN`. |
| `SIPDECK_TRUSTED_PROXY` | — | `1` to read the client IP from `X-Forwarded-For` (loopback proxy only). |
| `SIPDECK_UPDATE_REPO` / `SIPDECK_UPDATE_MODE` | `gorick1/Sip` / auto | Where signed releases come from, and whether the root helper installs them. See [docs/UPDATES.md](docs/UPDATES.md). |
| `SIPDECK_ADMIN_ALLOW` | LAN + Tailscale | Comma-separated networks allowed to open the admin UI (default: loopback, 10/8, 172.16/12, 192.168/16, 100.64/10, fd00::/8, fe80::/10). `any` disables the check — don't. |
| `SIPDECK_PROV_LISTEN` | `:8088` | Phone provisioning server (HTTP). |
| `SIPDECK_PROV_ALLOW` | private ranges | CIDRs allowed to fetch configs. |
| `SIPDECK_PBX_HOST` | — | Address phones register to (can be changed in Settings). |
| `SIPDECK_AMI_ADDR` | `127.0.0.1:5038` | Asterisk Manager Interface. |
| `SIPDECK_AMI_USER` | `sipdeck` | AMI user. |
| `SIPDECK_AMI_SECRET_FILE` | — | File holding the AMI secret (or `SIPDECK_AMI_SECRET`). |
| `SIPDECK_AGI_LISTEN` | `127.0.0.1:4573` | FastAGI for wake-up calls (must be loopback). |
| `SIPDECK_DOOR_AUDIO_LISTEN` | `127.0.0.1:4574` | AudioSocket server for doorbell calls (must be loopback). |
| `SIPDECK_MUSIC_AUDIO_LISTEN` / `SIPDECK_MUSIC_HOLD_LISTEN` | `127.0.0.1:4575` / `:4576` | Music Assistant speakers and hold music (must be loopback). See [docs/MUSIC.md](docs/MUSIC.md). |
| `SIPDECK_TZ` | system | Time zone for wake-up calls. |
| `SIPDECK_MAX_UPLOAD_MB` | `50` | Upload size limit. |
| `SIPDECK_DATA_DIR` | `/var/lib/sipdeck` | State, certificate, temporary uploads. |
| `SIPDECK_ASTERISK_DIR` | `/etc/asterisk` | Where generated configs go. |
| `SIPDECK_SOUNDS_DIR` | `/var/lib/asterisk/sounds/sipdeck` | Converted audio. |
| `SIPDECK_VOICEMAIL_DIR` | `/var/spool/asterisk/voicemail/sipdeck` | Voicemail spool. |

## Security notes

* **Login**: Argon2id hashes, per-IP and per-user lockout with exponential
  back-off, no default password (the first account is created from the home network, or with a one-time code from elsewhere), sessions stored as
  hashes server side, `__Host-` cookies with `HttpOnly; Secure; SameSite=Strict`,
  30-minute idle and 12-hour absolute expiry, all sessions revoked on password change.
* **Requests**: CSRF token + same-origin checks on every change, strict CSP with
  no inline script or style, `X-Frame-Options: DENY`, HSTS, bounded JSON bodies
  with unknown fields rejected.
* **Asterisk**: values are validated twice (store and renderer) so nothing can
  inject config sections, options or dialplan; dialled numbers pass through
  `FILTER()`; `app_system`, `func_shell`, ARI and legacy channel drivers are
  not loaded; there is no anonymous SIP endpoint; AMI and AGI are loopback-only
  and AMI uses a least-privilege account.
* **Phones**: the provisioning server answers only LAN ranges, needs Basic auth,
  and only serves adopted phones. Phone configs carry SIP secrets over plain HTTP
  on your LAN — keep port 8088 off the Internet and rotate the provisioning
  password from the Phones page if it leaks. Set a phone admin password and
  disable the phone web UI in a settings profile.
* **Uploads**: size-capped, magic-byte checked, stored under random IDs, decoded
  by ffmpeg with a forced demuxer, `file`-only protocol whitelist and a timeout,
  never through a shell.
* **Secrets at rest**: `state.json` is mode 0600; Asterisk files 0640. SIP and
  trunk secrets are masked in the UI (trunk secrets are write-only; extension
  secrets can be revealed, which is logged).
* **Speech**: prompt text is length-capped and stripped of control characters;
  voice IDs match a strict pattern; Wyoming replies are size-limited (headers,
  data, audio) and time-limited; cloud APIs are called without following
  redirects and responses are size-capped. API keys are write-only in the UI.
  Generated previews live in a private temp folder and expire after 30 minutes.
* **Two-step sign-in and activity log**: optional authenticator-app codes after
  the password (codes work once, 10 hashed recovery codes), and a year-long log
  of every change and sign-in with who, where and the result.
* **Password guessers**: addresses that keep failing SIP sign-in are blocked in
  Asterisk (5 in 10 minutes → 1 hour, 4× longer for repeat offenders, up to 7 days);
  your LAN and chosen addresses are never blocked. See [docs/SECURITY.md](docs/SECURITY.md).
* **Firewall**: expose only SIP (5060/udp) and RTP (10000–20000/udp) to the
  networks that need them. Keep 8443, 8088 and 5038 on the LAN.

## Development

```bash
go test ./...                      # unit tests incl. injection tests
go build ./cmd/sipdeck
SIPDECK_DATA_DIR=./data SIPDECK_LISTEN=127.0.0.1:8443 SIPDECK_PROV_LISTEN=127.0.0.1:8088 ./sipdeck
```

Layout: `cmd/sipdeck` (main), `internal/store` (model + validation), `internal/gen`
(Asterisk config renderer), `internal/ami`, `internal/agi`, `internal/pbx` (apply,
status), `internal/wakeup`, `internal/provision`, `internal/discovery`,
`internal/media`, `internal/auth`, `internal/web` (API), `web/static` (UI).
