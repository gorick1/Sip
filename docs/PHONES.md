# Phone settings and pictures

**Phone settings** has a Settings tab and a Pictures tab, plus Saved sets when
you have any.

## Settings

1. On the left, pick **All phones**, one phone, or several.
2. Change what you want on the right. Everyday settings come first; the rest are
   under **More settings**.
   **Not set** means SipDeck leaves that setting as it is on the phone.
3. Save. Only the settings you changed are sent, so other differences between
   your phones are kept.

**Start over** puts the chosen phones back to their saved set, or to the
phone's own defaults. A phone's own settings override its saved set.

The same settings for one phone are on its person's page, under **Ring, screen
and picture**.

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

## Saved sets

A named set of settings shared by many phones (e.g. “Kids' rooms: ring
volume 5, web page off”). Choose one for a phone on the Settings tab.

## Custom ringtones

**Ring tone** also lists ringtones made in SipDeck (marked ♪): 10 seconds of a
song from Music Assistant, or an uploaded file saved as a *Ringtone*. Yealink
phones download it with their settings. See [MUSIC.md](MUSIC.md#ringtones).

## Call park

Park holds a call so anyone can pick it up from any phone. While on the call,
transfer the call to the park code (`*70` unless you changed it under
**Star codes**). SipDeck puts it in a free spot, 71 to 79, and that spot's
light comes on. Anyone takes the call by dialing the spot or pressing its lit
button. The caller hears hold music while they wait.

How you learn the spot depends on how you transfer:

- **Call `*70` first, then complete the transfer** (an attended transfer): a
  voice tells you the spot, for example "seven, one". Then press transfer again.
- **Send the call straight to `*70`** (a blind transfer, and what a park key
  does): look for the light that comes on. The number is also read out on your
  line, but you won't hear it if your phone has the call on hold or has already
  hung up. The call is parked either way.

If nobody takes the call within 3 minutes, the phone that parked it rings for 30
seconds (every phone on that extension, but not its cell phones). If nobody
answers there either, the caller goes to that person's voicemail. A phone on do
not disturb doesn't ring; the caller goes straight to voicemail. Without
voicemail, they hear that nobody is available, and the call ends.

**Transfer** on the web page can park a call too: send it to the park code. The
phone that was talking to the caller is the one that rings back. A call that
isn't talking to a phone (still ringing, in a menu, or on a phone line only)
can't be parked this way.

Under **Phone buttons**, **Call park and 3 spots** adds a park key and busy
lights for spots 71, 72 and 73, labelled Parked 1 to Parked 3. The lights show
when a call is waiting. The button is hidden when call park is off. Yealink
phones are set to park by transfer; this still needs checking on a real Yealink phone.

Spots 71 to 79 are fixed. If an extension, ring group, menu, page group, star
code, Home Assistant button or doorbell already uses one, call park stays off.
Change that number, then turn call park on under **Star codes**.

A park key always dials the current park code, so changing the code needs no
edits to the phone buttons. When call park is off the key stays empty.

## Setting up a phone from one screen

On **Desk phones**, press **Look for phones**. Each phone found gets a card.

1. Choose whose phone it is. **Add a new person…** makes one without leaving the card.
2. Choose **Keep them** or **Start fresh** for the buttons the phone has now.
3. Press **Set up this phone**. The card follows the steps: signed in, saved its old settings, pointed it at SipDeck, restarting (usually about 2 minutes), connected.

Things the card may ask for:

- **A password.** Type the one for the phone's own web page. SipDeck sends each password to a phone only once and tries it on your other phones too. If a phone locks itself after too many tries, the card says so and offers **Try again** once the wait is over.
- **Your other changes.** If unsaved changes are waiting, **Set up and apply everything** puts them live along with this phone.

While a phone restarts it can't dial 911 for about two minutes.

### When SipDeck can't sign in

Some phones can't be signed in to from here. Use **Set it up with a reset**: reset the phone from its own menu (the card lists the steps for its model), plug it in with a cable if it uses Wi-Fi, and let it find SipDeck. Either put the address the card shows into your router's option 66 field ("TFTP server" on some routers; SipDeck can't change your router), or type that address into the phone. The card says "Waiting for the phone…" and carries on when the phone appears.

If the phone is on a different network from SipDeck, allow the settings-file port shown on the card and ports 5060 and 5061 between them. To search more than one network, type each into **Network to search**, separated by commas.

For a phone on another network, SipDeck reads the MAC address from the certificate of the phone's own web page (Yealink and Grandstream phones have one; some older models don't) and always asks for that phone's password. If it can't read the MAC address, **Set up this phone** won't start: plug the phone into SipDeck's network with a cable, set it up, then move it back.

### Putting a phone back

In a phone's menu, **Put it back the way it was** gives the phone the settings SipDeck saved before it first changed them, then restarts it. If there is no saved copy it says so. If the saved copy lacks the phone line's password, it asks for it.

**Forget phone passwords** (in Phone settings) makes SipDeck forget the password it uses to sign in to your phones.
