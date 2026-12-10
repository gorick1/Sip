# Phone settings and pictures

**Phone settings** has three tabs.

## Phones — change many at once

A spreadsheet of your phones and their settings.

- Each cell shows where its value comes from: **bold** = set on that phone,
  grey = from its profile, dashed *default* = the phone's own default.
  `n/a` means that brand doesn't support the setting.
- **Tap a cell** to change that one phone.
- **Tick phones** (or *Select all*, after filtering by name or brand) and use
  the bar: **Change a setting**, **Picture**, **Profile**, **Reset** (back to
  the profile), **Re-sync**. Changes go to the phones right away when “Send to
  the phones now” is on.
- **Columns…** picks which settings are shown. A setting you change is added
  automatically.

Settings: time zone, clock style, time server, language, screen-off time,
brightness, screensaver, ring tone, ring volume, intercom (answer / start
muted / during a call / beep), call waiting, auto-answer, DND key, the phone's
own web page, and its admin password. The phone's settings override its
profile's.

## Pictures

Upload photos (JPEG or PNG; iPhone photos are converted and rotated in the
browser) and choose **Use on phones…**. Each phone gets the picture cropped
to its screen — e.g. 480×272 on a Yealink T54W, 800×480 on a T48U, 320×240
on a Poly VVX 400 — and downloads it from the provisioning server at its next
re-sync. Uploads are re-encoded, which also strips location and other
metadata.

| Brand | How |
|---|---|
| Yealink | `wallpaper_upload.url` + `phone_setting.backgrounds` |
| Grandstream | `P2916` = download, `P2917` = URL |
| Poly | `bg.color.bm.1.name` + `bg.color.selection` |

Phones without a colour screen ignore it.

## Profiles

A named set of settings shared by many phones (e.g. “Kids' rooms: ring
volume 5, web page off”). Assign a profile on the Phones tab.

## Custom ringtones

**Ring tone** also lists ringtones made in SipDeck (marked ♪): 10 seconds of a
song from Music Assistant, or an uploaded file saved as a *Ringtone*. Yealink
phones download it with their settings. See [MUSIC.md](MUSIC.md#ringtones).
