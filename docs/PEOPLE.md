# People, contacts, spam screening, follow-me and the iPhone app

## One page per person or room

Press a key on the Overview, or **Open** in **People & rooms**. The page has that
person's phone (buttons, ring, screen and picture), voicemail, **Ring my cell
too** and recent calls.

## Voicemail

**Voicemail** lists everyone's messages, newest first, with a filter by person.
Which messages you've played or dismissed is remembered in that browser only. A
desk phone's message light stays on until the message is heard on a phone.

### Shared mailboxes

A shared mailbox is one box several people use, with its own number, PIN and
e-mail address. Press **Add a shared mailbox** on **Voicemail**; it suggests the
first free number from 300, and a blank PIN is made for you. Then open a person
and pick the box under **Voicemail goes to** (it shows when voicemail is on and
a shared box exists). Call flow and ring groups offer shared boxes wherever
they offer voicemail. Messages already in someone's own box stay there, and the
filter lists that box until it is empty. From a house phone, dial the box's
number (or *97) to hear its messages. To send a caller to it, use blind
transfer. A box that people or ring groups still use can't be deleted, and the
message says who uses it.
Going back to an older SipDeck needs some care: see [UPDATES.md](UPDATES.md).

## Contacts

**Phones → Contacts** keeps one address book for the whole house.

- **Import** a vCard (`.vcf`, e.g. exported from iPhone Contacts or iCloud) or a
  CSV with a header row (`name, company, mobile, home, work, other`). Duplicates
  are skipped, photos are ignored, and names are cleaned (no markup).
- **Export** as vCard or CSV. In the CSV, cells that start with `=`, `+`, `-` or
  `@` get a leading `'` so a spreadsheet won't run them as formulas.
- Star a contact as a **favorite** to put it at the top of the phone directory.

When a contact calls, SipDeck shows their name on every phone instead of the
carrier's caller name. Accents are folded for phones that can't show them
(“Zoë” becomes “Zoe”).

### The directory on the phones

Provisioned phones get the address book automatically, along with every
extension and your favorites:

| Phone | How |
|---|---|
| Yealink | Remote phonebook (`remote_phonebook.data.1.url`), refreshed every 4 hours |
| Grandstream | Phonebook XML download (P330/P331/P332), every 4 hours |
| Poly | `<mac>-directory.xml`, loaded with the config |

The Yealink and Grandstream address is
`http://<pbx>:8088/pb/<key>/…xml`. The key is derived from that phone's own
provisioning password, so it can't be guessed, and it changes if the password
changes. Poly fetches its directory with Basic auth like the rest of its config.

## Spam screening

**Calls → Spam screening** checks every outside call before it rings a phone,
in this order:

1. **Block list**: a number, or a prefix ending in `*` (e.g. `1900*`).
2. **Contacts**: always ring through.
3. **Allow list**: always ring through.
4. **Withheld numbers**: ring, ask them to press a key, or block.
5. **Everyone else**: ring, or ask them to press a key.

The **challenge** answers, plays an optional greeting, then says “press 4” (a
fixed key or a random one each time). Robocallers almost never press anything.
A caller who passes is added to the allow list when **Remember callers who
pass** is on, so they aren't asked again.

Blocked callers hear your choice of a hang-up, a busy signal, or the
“number not in service” tones (which also gets some dialers to delete you).

- Dial **`*32`** on any phone to block the last outside caller (it skips
  contacts and withheld numbers). The phone beeps and reads the number back.
- The **log** keeps the last 200 screened calls, with a one-tap **Block** or
  **Allow** on each.
- An inbound route can **Skip spam screening**, e.g. for a line only your
  family knows.
- Screening fails open: if SipDeck is stopped, calls still ring.

## Ring my cell too (follow-me)

**Calling extras → Ring my cell too** rings your cell when the desk phone isn't answered.

- Up to 3 numbers per extension, rung **after** the desk phone (for a number of
  seconds you choose) or **together** with it.
- **Press 1 to accept** (on by default) plays “call from…, press 1” on the
  cell. If your cell's voicemail picks up, nobody presses 1, so the call
  comes back to SipDeck voicemail instead of landing in your cell's.
- **Show the caller's number** passes the real caller ID to your cell. Some
  carriers (Telnyx included) only allow numbers you own unless your account
  permits it; when off, your own number is shown.
- Turn it on or off here or by dialing **`*21`** on the desk phone. Do-not-disturb
  pauses follow-me too.
- Calls to the cell go out through your **outbound routes**, so a number must
  match one. You can type it any way (`+1 555 222 3333`, `(555) 222-3333`).
  SipDeck saves it in the form your routes dial, and refuses a number no route
  can reach. If you later change routes so a saved number no longer matches,
  the page warns you.

## iPhone (and Android) as an extension

On **People & rooms**, press **⋯** on a row, then **Set up iPhone app**:

1. Check the address the app should connect to: your PBX's LAN address, or
   a VPN address (WireGuard or Tailscale) to use it away from home.
2. Press **Make QR code**.
3. In **Linphone** (free), choose *Use SIP account → Fetch remote
   configuration* or *Scan QR code*, and scan the code.

The code holds a one-time link, not the password. It works **once**, for
**15 minutes**, and only from the networks allowed to fetch phone configs
(`SIPDECK_PROV_ALLOW`). After the app has fetched it, the link is dead.
Guessing links is slowed down, and links are 192-bit random.

If the extension allows only one device, the sheet offers **Allow 2 devices**
so the app and the desk phone can both ring. Other apps (Zoiper, Groundwire,
Bria) can be set up by hand from the details under the code. The password is
only shown after you press **Show & copy**.

Push notifications aren't included: they need a paid push service. Linphone
keeps the account registered while it's open or running in the background.
