# Doorbells on the phones

SipDeck bridges a video doorbell (built for the **Reolink Video Doorbell PoE**,
and works with other doorbells that speak RTSP/ONVIF) to your desk phones:

- **Someone presses the button** → the phones you choose ring as
  “Front Door”. A page group works too: every speaker answers at once.
- **Pick up** → you hear the doorbell's microphone, and your voice plays on the
  doorbell's speaker.
- **Press `#`** (or another key you choose) during the call → a Home Assistant
  lock, switch, script or button opens the door. Two rising beeps mean it
  worked; one low tone means Home Assistant refused.
- **Dial the doorbell's number** (e.g. `199`) from any phone → talk at the
  door without anyone pressing it.

Nothing goes through a cloud. The doorbell doesn't need SIP.

## How it works

```
 doorbell ──RTSP (mic)──────▶ SipDeck ──AudioSocket──▶ Asterisk ──SIP/RTP──▶ phone
 doorbell ◀─ONVIF backchannel─ SipDeck ◀─AudioSocket── Asterisk ◀─SIP/RTP── phone
```

1. The press reaches SipDeck from Home Assistant: SipDeck subscribes to the
   doorbell's **visitor** sensor over Home Assistant's WebSocket API. You can
   also use a **webhook** address instead.
2. SipDeck asks Asterisk to ring the phones with the doorbell's name as caller
   ID. When someone answers, Asterisk's `AudioSocket` hands the call audio to
   SipDeck on `127.0.0.1:4574`.
3. SipDeck opens one RTSP session to the doorbell. It reads the doorbell's
   microphone (G.711 directly; AAC is decoded by ffmpeg through pipes) and
   sends the phone's audio back over the **ONVIF audio backchannel** (RTSP
   `Require: www.onvif.org/ver20/backchannel`, G.711 over RTP).
4. Keys pressed on the phone are read from Asterisk manager events, so this
   works on Asterisk 20.

A second press while the phones are ringing, or during a call, is ignored.

## Set it up

1. In the Reolink app or web page, make sure **RTSP** and **ONVIF** are on
   (*Settings → Network → Advanced → Server settings*) and **Record audio** is
   on. Reserve the doorbell's IP address in your router.
2. In SipDeck, **Calls → Doorbells → Add doorbell**: its IP address, the
   username and password you use in the Reolink app, and who should ring.
3. If you use Home Assistant, pick the doorbell's **Visitor** sensor (from the
   Reolink integration) and, optionally, the lock to open. SipDeck needs the
   Home Assistant address and access token from the **Home Assistant** page.
4. Press **Apply changes**, then **⋯ → Test the connection**. The test signs in to the doorbell
   and shows a picture. It also tells you:
   - whether you'll hear the door (and in which format),
   - whether the doorbell accepts talk-back audio over RTSP.
5. Press **⋯ → Ring the phones now** to try a real call.

### Without Home Assistant's sensor

The test also shows the doorbell's webhook address, plus a ready-made
`rest_command` for Home Assistant's `configuration.yaml`. A `POST` to the
address rings the phones. Only devices on the networks allowed to fetch phone
configs (`SIPDECK_PROV_ALLOW`) can reach it. The key in the address is the
password, so keep it private. **New address** replaces it.

## The picture on the phones

**Every colour-screen Yealink** (T46U, T48U, T54W, T57W, T58 and others):
when the doorbell rings, the phone shows a picture of whoever is at the door,
full screen, while it rings. SipDeck takes a snapshot the moment the button is
pressed, and the doorbell's call tells the phone where to fetch it (a
`Call-Info: <…>;purpose=wallpaper` header, which Yealink phones download when
`account.1.picture_info_enable` is on; SipDeck's phone config turns it on).

- The address is different for every ring, works only for that ring (and a
  minute after), and is served only to devices on the phone networks
  (`SIPDECK_PROV_ALLOW`).
- The phone asks for the picture right away. SipDeck holds the request until the
  snapshot is ready (usually 1–2 seconds; up to 8).
- It needs the PBX address set in Settings (a host name or IPv4 address), ffmpeg,
  and an H.264 stream (Reolink's sub stream is).
- Black-and-white screens don't show pictures.

**Yealink's Android video phones** (SIP-T58A/T58W and VP59) get live video:
SipDeck sets each doorbell up as one of the phone's *door phones*. A call from
the doorbell shows its camera as soon as the phone rings (preview) and after you
pick up, and the phone's **Unlock** button sends the doorbell's unlock key (`#`),
which opens the door through Home Assistant. These phones also list the doorbell
under door phones, so you can look at the door any time.

**In SipDeck**, **Watch** on the Doorbells page shows the live camera in the
browser.

Live video is an MJPEG stream (about 8 frames a second, at most 800 pixels wide)
that ffmpeg makes from the doorbell's H.264 stream. It starts within a couple of
seconds. Each viewer is one RTSP session on the doorbell, so at most 3 people
can watch one doorbell at a time. The phones' video address carries a secret
derived from the webhook key, so **New address** on the Test sheet changes both.
Reprovision the phones after that.

## Visits and transcripts

Every press shows up under **Visits** on the Doorbells page: when it was, how
it was rung, a snapshot from the doorbell's camera, who picked up and for how
long, and whether the door was opened. A press nobody answers is marked
**Missed**. A call a phone makes to the door (dial `199`) is listed too.

Turn on **Write down what's said** on the doorbell (it's on for new ones) and
each call gets a transcript, shown like a chat: *Visitor* on the left, *You*
on the right, each line with the time into the call. SipDeck uses the Whisper
server set up on the **Voices** page (Home Assistant's *Whisper* add-on, or any
Wyoming speech-to-text server).

- Lines appear while you're still talking: SipDeck cuts each side's audio at
  pauses and sends each phrase to Whisper on its own, and the page refreshes
  every two seconds during a call.
- The doorbell's microphone often hears your voice from its own speaker.
  When a *Visitor* line repeats what *You* said a moment before, SipDeck keeps
  only yours.
- Whisper's habit of "hearing" things in silence ("Thanks for watching!",
  "[Music]") is filtered out.
- **No audio is ever saved**, only the text and one snapshot. Visits are kept
  for 30 days (at most 1000), in `visits/` in the data folder, readable only
  by SipDeck. Delete one with its ×, or everything with **Delete all**.

When a visit ends, SipDeck also posts it to your Home Assistant webhook (if one
is set on the Home Assistant page) as `{"event": "doorbell", "doorbell",
"status": "answered" | "missed", "answered_by", "unlocked", "transcript",
"time"}`, so an automation can send you a notification with what was said.

Transcripts are only as good as the Whisper model. The *tiny* model gets most
words; *base* or *small* do noticeably better on a doorbell's microphone if your
Home Assistant box can run them.

## If something doesn't work

| Test says | Try |
|---|---|
| Couldn't connect / refused the password | Check the IP address, the RTSP port (554) and the username and password. Make sure RTSP is on. |
| The stream has no audio | Turn on *Record audio* for the doorbell. |
| Didn't offer two-way audio over RTSP | Update the doorbell's firmware and turn on ONVIF. Without it you can still listen; uncheck *Talk through the doorbell speaker*. |
| No transcript | Set up the Whisper server on the **Voices** page; the visit says so if it's missing. |
| `#` does nothing | The Asterisk manager user needs `dtmf` in its `read=` line (installs from this version have it). Check the lock entity and the Home Assistant token. |

Some Reolink firmware only allows a few RTSP sessions at once (for example
with an NVR and Home Assistant also connected). SipDeck opens a session only
during a call or a test, and closes it as soon as the call ends.

## Limits

- Desk phones without video (T4x/T5x apart from the T58) show a still
  picture at ring time, not live video. Yealink only offers its door-phone video on
  the Android models.
- Phones from other brands just ring. They may support showing a picture in the
  future, but it hasn't been tested.
- Talk-back needs the doorbell to accept the ONVIF backchannel in G.711
  (PCMU/PCMA). Doorbells that only take talk-back over Reolink's proprietary
  app protocol are listen-only.
- Echo cancellation is up to the phone. Use a handset or a desk phone with
  good full-duplex speakerphone.
