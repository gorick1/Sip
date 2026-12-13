# Phone setup that works for any home

Status: approved 2026-12-10, including Part 4, whose table gets corrected once a real FreePBX backup has been seen. Part 5 (Telnyx) is approved too; its sign-in must be tried once before its screen is built.
Part 6 (ThunderPhone) is approved too; it must be tried once with a real ThunderPhone account before it is called supported.
Rewritten the same day, at the user's request, to suit anyone and not one house. "My call" marks choices Claude made; everything
else was asked for or agreed in conversation.

## Why

SipDeck is an app anyone can use to run their home's phones. It has to be good enough
to replace a system like FreePBX, and easy enough for someone who has never had one.
That needs two things: its features must work on real desk phones, and setup must be
seamless and well designed, from the first sign-in to the first call.

## Who it's for

- **Someone starting out:** a few desk phones, maybe no phone number yet.
- **Someone moving** from FreePBX who wants to keep numbers, codes and buttons.

Nothing depends on one home's rooms, numbers, codes, router, phone company or AI. Telnyx,
moving from another system, the AI and Home Assistant are all optional, and setup can be
finished without any of them. Examples below are only examples. One real house is used for
testing, and its details stay out of the repository.

**Where:** the United States and Canada first (agreed 2026-12-10). Guided setup's calling rules and
the 911 features assume it. Other countries need their own emergency numbers and dialing rules.

## Goals

1. Adding a phone takes one screen: say whose it is, press **Set up this phone**,
   and watch it finish. No pasting addresses.
2. Every model called "tested" has passed the phone test (below).
3. People who move keep their extension numbers, the codes they dial, and their buttons.
4. When something fails, the screen says which step failed and what to do.
5. A phone can be put back on the system it came from.
6. Every step can be skipped and done later.

## Not included

- Signing in to phone brands other than Yealink and Grandstream. Poly support stays as it is.
- Importing from systems other than FreePBX. Those can still start fresh and move phones.
- Phone firmware updates.
- Moving old FreePBX voicemail messages across (my call).
- Calls between phones on FreePBX and phones on SipDeck during the move (my call; see "Moving day").
- Two-way Home Assistant, family sign-ins, missed-call alerts and texting. Those come later.

## What would make it a failure

- A phone left half set up that works on neither system.
- A phone that can't call 911 without anyone being told.
- A phone locked out because SipDeck kept guessing a password.
- Calling a model "tested" when only a simulated phone was tested.

## Approaches

1. **Sign in to each phone.** SipDeck uses the phone's admin password to save its
   settings, point it at SipDeck and restart it. Visible and reversible, but needs
   the password and a working driver for each model.
2. **The router points phones at SipDeck** (DHCP option 66). No passwords or
   drivers, and good for new or reset phones. No saved copy of the old settings,
   and phones can ignore it or have it turned off.
3. **Both. Chosen**, because neither one covers every phone alone.

Both end the same way: the phone holds its own SipDeck address and fetches its
file from there, so updates work the same on every phone afterwards.

## Part 1: Fix what's broken

Found by reading the code. Each needs a failing test first, then a check on a real phone.

| Problem | Fix |
|---|---|
| Busy lights never light: no dialplan hints. | A hint for each extension. Pressing a lit button picks up *that* phone's ringing call: the pickup code followed by an extension (`*8201`) must work, as well as `*8` alone. |
| `#` on an outside call starts a transfer. | Stop Asterisk listening for transfer keys during calls. Phones use their own Transfer button; the web page's Transfer is unaffected. |
| `*76` do not disturb is ignored by ring groups. | Leave those phones out, as page groups already do. If nobody is left, go straight to the group's next step. |
| Park buttons lead nowhere. | Give SipDeck its own parking spots. Park with `*70`, pick up on 71–79, with busy lights. Not 700, which people may already use for a ring group (my call). Refuse numbers that clash. |
| `*8` pickup doesn't work for anyone added in guided setup or while adding a phone: they're in no pickup group. | Put them in group 1, like people added by hand. |
| Adding a phone as "Someone new" makes an extension that can't call outside or 911. | Allow outside calls, as guided setup does. |
| Spam screening could stop a 911 callback. | For 2 hours after anyone dials 911, outside calls skip screening and the block list (my call). Dialing 911 alerts the house through the existing alert settings and names the room. 933 does the same, marked as a test. |

## Part 2: Everyday features

- **Shared house mailbox.** A mailbox with a number (such as 300), name, PIN and optional
  e-mail that belongs to no phone. Each person or room has "Voicemail goes to":
  their own, or a shared one. That choice sets where their missed calls go, what
  the voicemail button opens and what the message light follows. Ring groups and
  incoming calls can send callers to it, and the Voicemail page can filter by it.
- **Your own codes.** Someone moving keeps the codes they dial, such as `*999` to page
  or `799` for an AI. Star codes can already do this; moving a phone offers to create
  any its buttons need. None of these are added to a fresh setup.
- **The AI can ring the house.** On an AI line, a switch lets it call people and
  ring groups by number. Off by default. It never allows outside calls.

## Part 3: Setting up a phone

### What you see

```
Desk phones                                   [Look for phones]

Yealink T48S        now "Office" on another phone system
  Whose phone is it?   [Office, 201        v]
  Buttons it has now   Intercom, Wake-up call, Office lights +3
                       (x) Keep them   ( ) Start fresh
                                          [Set up this phone]

Setting up Office
  ✓ Signed in
  ✓ Saved its old settings
  ✓ Pointed it at SipDeck
  … Restarting, usually about 2 minutes
    Connected
    [Ring it to check]
```

- Guided setup and Desk phones use the same component.
- Looking for phones can cover more than one network. Many homes
  keep some devices on a separate one. Phones are tracked by MAC, because addresses change.
- The phone password is asked for once, the first time it's needed, and tried on
  the other phones. A phone that refuses it asks for its own.
- **One try per password per phone, never automatic retries.** If a phone says
  it's locked, SipDeck says so and waits.
- Progress lives on the server, so closing the page doesn't stop it.
- "Connected" means Asterisk sees the phone registered, not just that it fetched a file.
- Setup applies what that phone needs by itself. If unrelated changes are
  waiting, it says they'll go live too and asks first.
- It warns before starting if 911 isn't set up on SipDeck.

### When signing in won't work

The same screen offers **Set it up with a reset**: the steps to reset that model,
then "waiting for the phone". It appears by itself when the router points it at
SipDeck. The router step is done once, with the exact value to copy and a check
that a phone has arrived that way. For routers that can't do it, and for phones SipDeck
doesn't know, it shows the address to type into the phone instead. SipDeck doesn't change the router itself.

### How phones get their file safely

Today one shared password protects every phone's file, and it would have to go
in the router where anything on the network can read it. Instead:

- The router's value is just SipDeck's address, with no password.
- A phone that arrives without a password is listed as found and gets nothing.
- Pressing **Set up** opens a 15-minute window for that phone's MAC address. The
  request must come from the IP address the phone was found at or, if a reset changed
  it, one the network's own table (ARP) ties to that MAC. The file gives the phone its
  own username and password. The window closes as soon as the phone uses them, not at
  the first fetch, because phones often ask more than once.
- From then on only that phone's password opens its file, picture and ringtone. Phones using
  the old shared password keep working until they next update.

**Wi-Fi phones and other networks.** A Yealink on Wi-Fi shows the network its Wi-Fi
adapter's MAC, not the one its file is named after, and SipDeck can't look up MACs on
another network at all. These phones are set up by signing in, which tells SipDeck
the phone's real MAC and IP. If one has to be reset, it also forgets the Wi-Fi
password, so the steps say to plug in a cable first. If a phone's
network can't reach SipDeck, the screen says which ports to allow.

A device on the home network faking that phone's addresses in the window could get
its file. That's accepted for a home (my call).

### Putting a phone back

**Put it back the way it was** sends the saved settings and restarts the phone.
Phones often hide their SIP password when read. If the saved copy lacks it,
SipDeck uses the one from the FreePBX backup (Part 4), or asks for it *before* moving the phone, or lets you go ahead
without a way back. Phones set up by a reset have no saved copy, and the screen
says so first.

Saved settings contain passwords. They're stored readable only by SipDeck, never
shown in full, and included in encrypted backups. Phone admin passwords are kept
like SipDeck's other secrets and can be forgotten with one button.

### Parts to build

- **Drivers** (`internal/phones`): identify, sign in, read settings, point at
  SipDeck, restart, put back. One for each kind of Yealink and Grandstream web
  interface, starting with the T48S, T46U, GXP2170 and GAC2500 because those can be
  tested. A driver says which of these it can do, and the screen offers only those. A
  similar model that hasn't been tested is marked "not tested yet": its settings must be
  saved before anything is changed, and it stops at the first answer it doesn't expect.
- **Setup jobs**: one per phone, with steps, results and plain-language errors. A
  restart of SipDeck marks a running job as interrupted, with **Try again**.
- **Button import**: turns a phone's buttons into SipDeck's. Anything it can't
  carry over is listed, not silently dropped. Home Assistant buttons keep their webhook.
- **Config files**: the Yealink format stays. Grandstream gains all the GXP2170's
  line keys, time zone, volume and brightness. Every Grandstream code must be read
  back from the real phone first; several published ones were wrong for this model.

## Part 4: Starting fresh or moving

Asked for on 2026-12-10: first-time setup offers to set things up for the first
time or to move from an old system. FreePBX is the only old system covered.

### What you see

```
Let's get your phones ringing

  [ Start fresh ]          Add people, phones and your number
  [ Move from FreePBX ]    Bring your setup with you

  I'll look around first
```

**Start fresh** is today's guided setup, with Part 3's phone screen and Part 5's phone
line step. Someone who starts fresh can still import later, from Settings. **Move from
FreePBX** has these steps, always visible, each marked done, next or waiting:

1. **Get your backup.** Short instructions for making a backup in FreePBX, then drop the file in.
2. **Check what comes over.** Grouped lists, everything ticked:

```
   People and rooms   [x] 201 Office   [x] 202 Master Bedroom ...
   Voicemail          [x] 300 House (shared)
   Ring groups        [x] 700 Everyone
   Paging             [x] *999 House
   Codes              [x] *55 Wake-up call   [x] 799 AI
   Needs you          Phone line "Telnyx": enter its password
   Can't come over    2 things   [See what and why]
```

3. **Connect your phone line** (Part 5), so a moved phone can call out and reach 911.
4. **Move your phones**, using Part 3's screen: one trial phone, then the rest.
5. **Move your number.** One button for Telnyx (Part 5), or what to change at another phone company. Then a test call in and out.
6. **Finished.** What to check before turning FreePBX off.

Moving takes days, not minutes. Until it's finished, Overview shows a "Moving from
FreePBX" card with the next step. **Stop moving** hides it and keeps what's been added.

### What comes over

| From FreePBX | Becomes |
|---|---|
| Extensions | People and rooms: same number and name, voicemail on or off, PIN, e-mail. New SIP passwords. |
| Mailboxes with no phone, or shared ones | Shared mailboxes (Part 2) |
| Ring groups, page groups | The same, with the same numbers |
| Feature codes and misc. destinations in use | Star codes, when SipDeck has that feature |
| Incoming and outgoing call rules | The same, when their destination came over |
| Phone lines | Name, address and user name. The password too if the backup has it. |
| Phone book | Contacts |

**Not brought over** (my call): old voicemail messages, recordings and greetings, call
history, FreePBX accounts, and custom Asterisk config. Menus and schedules are listed
as "can't come over" until SipDeck has matching features.

### Rules

- **Nothing is saved until you press Bring these over**, and then it's all or
  nothing. Phones aren't affected until you move them.
- **Nothing disappears quietly.** Every item in the parts SipDeck reads is ticked,
  under "Needs you", or under "Can't come over" with a reason. Parts of the backup it
  doesn't read are named.
- **Clashes are shown, not guessed.** If a number is already used in SipDeck, you
  choose: skip it or change the number.
- Doing it again with a newer backup offers only what's new or different.
- Reading the file never changes FreePBX. SipDeck never asks for a FreePBX sign-in.
- If FreePBX stored something in a way SipDeck can't read, that part says so and the
  rest still works.

### Keeping it safe

A backup holds passwords, and an uploaded archive can't be trusted. Admins only.
SipDeck reads only the files it needs, inside the archive: nothing is unpacked to disk,
links and odd paths are ignored, and sizes are limited. Database dumps are parsed as
text and never run. The upload is deleted once the import finishes or is dropped, or
after 24 hours. Old SIP passwords are kept only for **Put it back the way it was**, and
erased when the move is marked finished.

### Open until a real backup is seen

What a FreePBX backup holds, and its layout, couldn't be confirmed from its
documentation, and it varies by version. So the first step is to look inside a real
backup, then correct the table above. The reader checks the version and what's inside
rather than assuming one home's layout. The screen names the versions that have been tested, and
warns about others instead of refusing them. If it lacks something important, the
fallback is FreePBX's Bulk Handler CSV for extensions, with the rest added by hand.
Tests use a made-up backup of the same shape. The real one never goes in the repository.

### Parts to build

- `internal/freepbx`: reads a backup into a plain list of what was found. Knows nothing about SipDeck.
- A planner that turns that list and SipDeck's current setup into what will be added,
  what clashes, and what can't come over.
- The move's progress, saved with SipDeck's settings, and the screens above.

## Part 5: Connecting a phone line

Asked for on 2026-12-10: sign in to Telnyx and have SipDeck add the phone line
settings that way. Used in both kinds of first-time setup, and under Phone lines later.

The step first asks who your phone company is: **Telnyx**, **Another company** (a short form
for its address, user name and password), or **I don't have one yet**, which skips it. With
no line, phones can still call each other, and SipDeck says plainly that 911 won't work.
The rest of this part is about Telnyx.

### What you see

```
Connect your phone number

  Your Telnyx e-mail  [                    ]   [Sign in with Telnyx]

  Enter this code on the Telnyx page:   0 1 2 3 4 5   [Open Telnyx]
  … Waiting for you to approve

Signed in. Which number?
  (x) +1 555 123 4567    now used by "FreePBX"    911 address: set
  ( ) +1 555 987 6543    not used                 911 address: missing

                                              [Set up this line]
```

You type your Telnyx password only on Telnyx's own page. "Use an API key instead" and
"Type the settings in myself" (today's form) stay underneath. Each person signs in to their
own Telnyx account. SipDeck ships with no shared key.

### What SipDeck does

1. Makes a **new** connection in Telnyx named "SipDeck", with its own user name and a
   random password. Connections you already have are never changed, so an old system keeps working.
2. Gives it the outgoing-call profile your number's current connection uses. If the number
   isn't in use it picks the only profile, asks if there are several, and says what to add in
   Telnyx if there are none. With no numbers yet, it links to where to get one.
3. Adds the line, 911 and outgoing call rules in SipDeck, then waits until the line shows as connected.
4. Shows whether the number has a 911 address. If not, it links to where to add it.

**A number already in use doesn't move yet.** It stays with the old system until you press
**Move my number to SipDeck** (Part 4, step 5). That changes one thing in Telnyx: which
connection the number uses. SipDeck remembers the old one, so **Move it back** undoes
it. A number that isn't in use can be connected straight away, after asking.

### Rules

- SipDeck says exactly what it will create or change in Telnyx before doing it.
- It never buys, releases or deletes numbers, edits connections it didn't make, or
  changes 911 addresses, billing or messaging.
- If a step fails partway, it says what was made. Trying again reuses the "SipDeck"
  connection instead of making another.
- The sign-in is kept in memory only and forgotten when setup is done, or after an hour
  (my call). Moving the number later asks you to sign in again. A pasted API key is
  treated the same way. Neither is written to disk, logs or backups.
- Calls never depend on this sign-in. The line uses its own user name and password.

### What's known

From Telnyx's public documentation, not yet tried: an app can show a six-digit code
that you enter on Telnyx's site, where you choose what to allow. It needs no address
Telnyx can reach, which suits a box on a home network. Access lasts 30 minutes at a
time. SipDeck needs the permissions for voice and numbers.

Telnyx describes this sign-in as being for AI agents. Before building the screen, try it
once with the user's approval to confirm it accepts SipDeck and that those permissions
cover connections and outgoing-call profiles. If not, the API key becomes the main way
and everything else here stays the same.

## Part 6: An AI receptionist (ThunderPhone)

Asked for on 2026-12-10: try ThunderPhone as the AI that answers, so calls go from the
phone number to ThunderPhone to the right phone. Optional, like every other part.

### Approaches

1. **SipDeck keeps the number and hands each call to ThunderPhone. Chosen.** ThunderPhone
   gives an agent a private SIP address with its own password. When the agent transfers
   a caller, it sends the call back to SipDeck, which rings that phone.
2. **ThunderPhone takes over the number.** Rejected. Its Telnyx setup moves the number
   onto its own connection, and its documentation says transfers to your own phone system
   are refused on those calls, so reaching a desk phone would mean calling out again.

### What happens to a call

**The AI answers every outside call, and the house is the backup** (the user's choice).
1. Spam screening and the block list run first, as today, so blocked callers never cost AI time (my call).
2. SipDeck sends the call to ThunderPhone, with the caller's number and the number they dialed.
3. The agent talks, and can transfer by name: "put them through to the office". SipDeck rings
   that person or group the usual way, so do not disturb, ring-my-cell and voicemail all work.
4. **If ThunderPhone doesn't answer within 10 seconds, refuses the call or can't be reached**,
   the call goes to the backup the person chose, such as ringing everyone, then voicemail.
5. **For 2 hours after a 911 call, outside calls skip the AI** and ring the house straight
   away, so a callback reaches a person (my call, following Part 1's 911 window).

The agent can only reach what Part 2's "Let it ring people and groups" allows, which this
setup switches on. It can never call outside or reach codes. Announcing a caller before
connecting isn't possible: ThunderPhone doesn't offer it on calls that come from a phone system.

### What you see

Under Phone lines, **+ AI receptionist** offers ThunderPhone, then:

```
Connect ThunderPhone

  (x) Let SipDeck set it up     Paste a ThunderPhone API key. SipDeck makes the
                                agent's SIP address and tells it who it can transfer to.
  ( ) I'll set it up myself     Paste the agent's SIP address, user name and password.

  Who can it put callers through to?
    [x] Office 201   [x] Kitchen 202   [x] Everyone (ring group)

  When someone calls your number
    (x) The AI answers first. If it can't, [Ring everyone, then voicemail v]
    ( ) Ring the house first, as now
                                                        [Connect]   [Ring it to check]
```

- Setting it up "myself" shows each person's transfer address to copy into ThunderPhone.
- With a key, adding, renaming or removing someone updates the agent's transfer list.
  Removing the key stops that and keeps everything else. The key is kept like SipDeck's
  other secrets, never shown again, and left out of unencrypted exports (my call).
- **Ring it to check** places a test call to the agent from the web page.
- The Overview shows when the AI couldn't be reached and the backup answered instead.

### Rules

- SipDeck creates only things in ThunderPhone it names as SipDeck's, and changes only those.
  It never buys numbers, changes the agent's prompt or voice, or spends credit itself.
- Calls to ThunderPhone use TLS, its password sign-in and HD voice (G.722) when possible.
- A transfer to a number SipDeck doesn't know is refused, and the agent is told it failed.
- ThunderPhone bills its own minutes (about 2 to 5 cents a minute, from its pricing page).
  SipDeck says so when connecting and shows nothing about billing.

### Not included

- Home Assistant from the agent. ThunderPhone's tools can only reach addresses on the internet,
  so that needs Home Assistant reachable from outside, a separate decision.
- Warm transfers, and other AI services as presets. Any AI with a SIP address still works
  as a plain AI line.

### What's known

From ThunderPhone's public documentation, not yet tried: SIP addresses with password sign-in
over TLS, G.711 and G.722, cold transfers by SIP REFER to a SIP address on calls that came from
your own system, and an API to create addresses and transfer numbers. To prove with a simulated
agent: the backup when it's unreachable, REFER to each kind of number, and the 911 skip. Then
once with the user's own ThunderPhone account, with their OK, before calling it supported.

## Moving day

For people moving from another system. Phones on the two systems can't call each other, and outside calls reach only one
system. So (my call):

1. SipDeck gets its own outgoing connection first, so a moved phone can call 911.
2. One phone moves and is checked: calls, voicemail, and 933 for the 911 address. It can be put back.
3. The rest move in one sitting.
4. The phone number moves to SipDeck last. The old system stays installed, unused, until
   everyone is happy.

## The phone test

Run on real phones and recorded by model and firmware in `docs/TESTING.md`.
A model is "tested" only after passing. SipDeck shows that label when it finds a phone.

1. Set up from the Desk phones page with no other steps.
2. Calls another room, and is called.
3. Intercom: answers by itself, and both sides hear each other.
4. Paging: a page comes out of it, and it can page.
5. Its AI code reaches the AI, and the AI can ring it.
6. Voicemail: leave one, the light comes on, the button plays it, the light goes off.
7. Busy light follows another room, and picks up its ringing call.
8. An outside call works, and `#` works in a phone menu. Incoming calls are checked
   on every phone once the number has moved.
9. 933 reads back the right address.
10. Change a button in SipDeck and it shows up on the phone.
11. Put back on the old system, then set up again (phones with a saved copy).

If a phone has no programmable buttons (likely the GAC2500), skip 7 and use another
setting for 10.

## Order of work

1. **Part 1**, tested with simulated phones.
2. **Real phones**: in the test house, prove each driver's unproven steps on one phone at
   a time, saving its settings first, and try option 66 with the owner's OK.
3. **Part 2.**
4. **Part 3**: first-file window and per-phone passwords, jobs, drivers, then the screen.
5. **Part 4.** Looking inside a real backup can happen as soon as there is one.
6. **Part 5.** Before anyone moves a number with it.
   **Part 6** right after Part 2, which it builds on.
7. **Both journeys from an empty box**: start fresh with no line, start fresh with a line, and
   move from FreePBX, each with made-up homes of different sizes and numbering.
8. **The test house moves**, with the phone test on each phone.

If step 2 shows a phone can't be set up either way, stop and say so before building around it.

## Left to the builder

Names of packages and API routes, the parking and hint syntax, how steps reach
the page, and the wording of errors, within the rules in `docs/DESIGN.md` 4b.
