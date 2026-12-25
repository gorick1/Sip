# Music Assistant

SipDeck works with [Music Assistant](https://music-assistant.io) (the Home
Assistant add-on or the standalone server):

- **Speakers.** Any page group can show up in Music Assistant as a player.
  Play a playlist, radio station or song to it from Music Assistant, Home
  Assistant or SipDeck's Music page, and it comes out of those phones'
  speakers, like a page.
- **Hold music from a playlist.** A hold-music class can play a Music
  Assistant playlist instead of uploaded files. It plays while someone is on
  hold, pauses about 20 seconds after the last caller leaves, and picks up
  where it left off for the next one.
- **Ringtones from songs.** Pick a song and a start point and SipDeck records
  10 seconds of it as a ringtone for Yealink phones.

Nothing runs in the cloud: SipDeck talks to Music Assistant on your network.

## Set it up

1. In Music Assistant, make sure the **Squeezebox (Slimproto)** player
   provider is turned on (Settings → Providers). SipDeck's players are
   virtual Squeezeboxes; they appear in Music Assistant by themselves.
2. In Music Assistant, make a **long-lived token** (Settings → Profile →
   Long-lived tokens). Music Assistant 2.7 and later need it.
3. In SipDeck, open **Audio → Music**, turn on **Use Music Assistant**, enter
   its address (for the Home Assistant add-on, `http://<home assistant
   address>:8095`) and the token, and press **Save**. **Check connection**
   says which Music Assistant version answered and whether it can see
   SipDeck's players.

If Music Assistant's Squeezebox port isn't 3483 on the same machine (it
usually is), fill in **Slimproto address** as `host:port`.

## Speakers

Press **Add speaker**, give it a name (this is what Music Assistant and Home
Assistant show) and choose a page group from **Intercom & paging**. Within a
few seconds it shows **Ready** here and appears in Music Assistant.

When music starts, SipDeck pages the group; the phones answer on speaker and
the music plays until it stops or is paused. A pause hangs up the phones;
playing again pages them again. Music is one-way: the phones' microphones
aren't heard, even if the page group is set to two-way for intercom use.
The group's settings apply: phones on a call are left alone if the group
skips busy phones, and do-not-disturb is respected. Volume follows Music
Assistant's volume slider, over a smaller range than on a hi-fi speaker so
that low settings can still be heard on a phone; 0 is silent.

**Play** on the Music page starts a playlist on a speaker (shuffled, on
repeat); **Stop** stops it. In Home Assistant the speaker is a normal
`media_player` through the Music Assistant integration, so automations can
play to it ("play the morning playlist in the kitchen at 7").

Phones play music at telephone quality (8 kHz). It's fine for background
music and radio, not for hi-fi.

## Hold music

Open **Audio → Media & hold music**, edit (or add) a hold-music playlist and
set **Plays** to **Music Assistant playlist**, then **Choose playlist**. Use
**Shuffle** as usual. Choose files under **Files** too: they play if Music
Assistant can't be reached, or while it's turned off in SipDeck.

Then choose who hears it, or it never plays: press **Use for everyone** under
**Hold music** on the Music page (the same as **Hold music** in Settings), or
pick it for one person. Press **Apply changes** afterwards.

Each such class has its own player in Music Assistant, called *SipDeck hold:
\<name\>*. Leave it alone there; SipDeck starts and pauses it. Its volume is
fixed so hold music is never silent by accident.

How it works: Asterisk plays the class by running `sipdeck moh-stream`, which
copies audio from SipDeck over a loopback socket
(`SIPDECK_MUSIC_HOLD_LISTEN`, `127.0.0.1:4576`). SipDeck watches Asterisk for
callers going on and off hold and asks Music Assistant to play or pause. If
Music Assistant hasn't sent anything 4 seconds after a caller goes on hold,
the class's own files play instead.

## Ringtones

On the Music page under **Ringtones**, press **Choose song**, search your
library, set **Start at** (most choruses start 30–60 seconds in) and press
**Make ringtone**. SipDeck plays the song to a short-lived player, skips to
that point and records 10 seconds, which takes about as long. The ringtone is
saved with your recordings (category *Ringtone*) and backed up with them.

You can also upload any audio file as a *Ringtone* on the Media page; only
its first 10 seconds are used.

To use it, open **Phones → Phone settings** and choose it (marked ♪) under
**Ring tone**, for one phone, several or a settings profile. Yealink phones
download it the next time they fetch their settings; it's sent as an 8 kHz
G.711 WAV with a fade-out, under the 100 KB Yealink allows. The file is
served by the provisioning server and needs the provisioning password, like
the rest of the phone's settings. If you delete the ringtone, phones go back
to their own ring.

## Troubleshooting

| Problem | What to check |
|---|---|
| **Not connected** next to a speaker | Music Assistant's Squeezebox provider is on, and port 3483 on its host is reachable from SipDeck. |
| Check says the token isn't accepted | Make a new long-lived token in Music Assistant and paste it again. |
| Speaker plays in Music Assistant but phones stay quiet | Asterisk must be running; the page group must have phones; phones must be set to answer intercom & pages (Phone settings). |
| Callers on hold hear the built-in music | The Music page says **Not used yet** next to the playlist: press **Use for everyone**, then **Apply changes**. A person with their own hold music keeps it. |
| Hold music plays the backup files | Music Assistant was unreachable or slow to start; see the SipDeck log (`journalctl -u sipdeck`). |
| Speaker connects but never plays; log says `refused stream from another host` | Music Assistant told the speaker to fetch audio from a different address than the one SipDeck connects to. In Music Assistant's settings, set the published IP to the address SipDeck uses for it. |
| Ringtone doesn't change on the phone | Yealink only; re-sync the phone (Desk phones) so it fetches its settings now. |

## Security

- The token is stored with SipDeck's settings (in its backups) and is never
  sent back to the browser.
- SipDeck connects out to Music Assistant; nothing new listens on the
  network. The speaker and hold-music audio sockets listen on loopback only
  (`SIPDECK_MUSIC_AUDIO_LISTEN`, `SIPDECK_MUSIC_HOLD_LISTEN`).
- Speakers only fetch audio from the Music Assistant server they are
  connected to, so a rogue server can't use them to reach other devices.
- Audio from Music Assistant is decoded by ffmpeg with an explicit format
  and no network or file access beyond the stream SipDeck fetched.
- Media URIs, playlist names and addresses are checked before they reach
  Asterisk's configuration.
