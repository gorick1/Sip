# SipDeck: the road to replacing FreePBX

Status: approach agreed 2026-12-11 ("Move first"); reviewed, written for the user's approval.
"My call" marks choices Claude made; everything else was asked for or agreed in conversation.
This builds on `2026-12-10-phone-setup-design.md` (Parts 1–6). Where the two disagree, this document wins.

## Why

The user doesn't like FreePBX and wants something that works better. Keeping FreePBX is
not an option. SipDeck must be production grade: good enough to replace FreePBX in
anyone's home, and good enough to sell as that replacement. It stays a generic system
that anyone can set up. One real house is the first to move and is used for testing,
and its details stay out of the repository.

## Goals

1. The test house runs on SipDeck and FreePBX is switched off.
2. Anyone can set SipDeck up from an empty box, with every step skippable.
3. Every outside service connects from SipDeck's own screens: phone companies (Telnyx
   by sign-in, others by form), AI assistants (ThunderPhone by API key, others by SIP
   address), Home Assistant, texting and alerts.
4. AI assistants are extensions: they have numbers and go anywhere a person can.
5. AI assistants can send texts and alerts through SipDeck.
6. It is sellable: easy to install, update and support.

## Not included yet

- Offices and businesses with call queues, agents and many sites. Homes first.
- Countries outside the US and Canada (as in the 2026-12-10 design).
- Moving old FreePBX voicemail messages (as before).

## What would make it a failure

- Everything in the earlier design's failure list (half-set-up phones, 911 without anyone told, locked-out phones, calling a model "tested" untested).
- An AI that can reach outside numbers, 911 or star codes, or that a stranger can use to ring the house or text people.
- A text or alert sent to someone who didn't agree to get them.
- A feature that only works in the test house.

## Approaches (agreed)

1. **Move first. Chosen.** Finish what moving needs, move the house, then fill the gaps
   with FreePBX, then package it to sell. The user is off FreePBX soonest, and daily
   use shows which missing features matter.
2. Match FreePBX feature for feature first. Rejected: the user stays on FreePBX longer,
   and some of it may never be used in a home.
3. The product first (installer, licensing, docs). Rejected: the longest wait, built
   before anyone has lived with it.

## How the work is done (agreed)

- Each part is built and gets one review once it's finished, not a test cycle per step.
- The program always compiles, and the tests that exist stay passing.
- New tests are written only where a mistake does real harm: 911, security, calls or
  texts ending up in the wrong place, and anything that spends money.
- When everything is built, one large test runs over all of it: Go tests, browser
  suites, the real-Asterisk test, then the phone test on real phones.
- Work runs until the credits run out, stopping at a clean point with a note on where
  to pick up. It restarts when they refresh.

## Stage 1: Move

### 1a. Always on

SipDeck runs on an always-on machine on the home network, installed with
`deploy/install.sh` (Debian 12 or Ubuntu 22.04+), not on a laptop in Docker. Which
machine the test house uses is the user's to choose.

### 1b. Phone setup, import, phone lines

Parts 3, 4 and 5 of the 2026-12-10 design, unchanged: one-screen phone setup, starting
fresh or importing a FreePBX backup, and Telnyx sign-in.

### 1c. AI assistants are extensions

This replaces Part 6's "The AI answers first" switch on incoming rules.

```
People & rooms
  201  Office            desk phone
  202  Kitchen           desk phone
  301  Receptionist      AI · ThunderPhone   If it can't answer: ring everyone, then voicemail
  302  House control     AI · ThunderPhone   Phones only
```

- An AI assistant is a kind of extension with a number. It can be an incoming rule's
  destination, a menu option, a ring group member, a phone button or a speed dial, and
  any house phone can dial it. Example: callers to the house number go to 301. A house
  phone dials 302 to reach the AI that runs the smart home.
- **Adding one:**
  - **ThunderPhone:** connect the account once with an API key, under Connections.
    **Add AI assistant** then lists its agents. Pick one and give it a number.
    SipDeck makes that agent's SIP address (named "SipDeck") and keeps the agent's
    transfer list in step.
  - **Any other AI:** paste its SIP address, user name and password.
- **When it can't answer** within 10 seconds (no answer, a refusal or no connection),
  its own "If it can't answer" step runs, as for a person. The default is "Ring
  everyone, then voicemail" (my call).
- **For 2 hours after a 911 call**, calls from outside skip every AI and go straight to
  that step. Calls from house phones still reach it (my call).
- **Who it can put callers through to:** tick people, groups and other AI assistants.
  301 can hand a caller to 302. The agent's ThunderPhone transfer list holds exactly
  these. It can never reach outside numbers, 911/933 or star codes.
- **Phones only:** an AI assistant can be limited to house phones, so outside callers
  and menus can't reach it. Another AI can hand it a caller only when that caller is on a
  house phone. An outside caller asking 301 for 302 is refused (my call: this is a
  security rule, and it is tested).
- Spam screening and the block list run before any AI, so blocked callers cost nothing.
- Part 6's rules still apply:
  - TLS, digest sign-in and G.722 where possible.
  - SipDeck names what it creates and never deploys over unpublished agent edits.
  - It sends the dialed number as `X-Original-To`.
  - The billing sentence is shown.
  - A refused transfer ends ThunderPhone's call, so the transfer list must stay in step.
- Part 2's "Let it ring people and groups" stays for plain AI lines. AI assistants
  always have it, limited to their own tick list.
- The ThunderPhone plan written on 2026-12-11 is rewritten to match this. Plain AI lines
  (Part 2) stay as they are and keep working; an AI assistant is a new kind of extension
  that uses one. Nothing needs migrating (my call).
- Spoken messages use the voice studio's text-to-speech (Piper, through Home Assistant,
  as today). Doorbell alerts come from SipDeck's existing doorbell support.

### 1d. Texting

Texting works on numbers whose phone company sends texts. Telnyx comes first, through
the same sign-in or key as its phone line.

- **Messages** in SipDeck shows texts to and from the house number(s) as conversations,
  and lets you reply.
- **Who sees incoming texts:** chosen per number. They can be forwarded to people's cell
  phones as texts, or shown only in SipDeck (my call: forwarding is off until set).
- **Who can be texted:** only people saved in SipDeck with a cell number who have agreed.
  Agreement is recorded, and "STOP" from them turns it off.
- Texts never go to arbitrary numbers from the AI. See 1f.
- US texting needs the number registered for business texting (10DLC) or a verified
  toll-free number. SipDeck shows the number's status and links to where to fix it. It
  doesn't register on the person's behalf.

### 1e. Alerts

SipDeck already alerts on health problems by Home Assistant notification, e-mail or
webhook. This adds:

- **What can alert:** a missed call, a new voicemail (with its transcript when there is
  one), a 911 call (already sent), an AI that couldn't answer, a line or phone that went
  offline (already sent), and a doorbell press.
- **Where it goes:** per person and per alert: text, e-mail, Home Assistant notification
  or webhook.
- **Quiet hours** per person. A 911 alert always goes through.

### 1f. AI tools

AI assistants can act through SipDeck, so the user can turn these on in ThunderPhone:

- **Text a person in the house** (by name, from the saved list in 1d).
- **Send an alert** to people who get alerts.
- **Ring a room or page** and play a spoken message.
- **Read** who called and recent messages, so the receptionist can answer "did my mother call?".

Rules:

- Each AI assistant gets its own token, made in SipDeck and pasted into ThunderPhone's
  tool settings. With a ThunderPhone key, SipDeck can add the tools to the agent
  itself after asking.
- Each tool is turned on per AI assistant. All are off to start.
- The recipients and wording a tool may use are limited by SipDeck, never by the
  agent's prompt. A tool can't text a number that isn't in the saved list.
- Limits: at most 20 texts and 20 alerts an hour per assistant (my call). Every use is
  in the activity log.
- **It needs a way in from the internet.** ThunderPhone's tools can only call internet
  addresses, and SipDeck sits on the home network. One way in has to be chosen. See
  "Open for the user".

### 1g. The test house moves

The earlier design's "Moving day": SipDeck's own outgoing line first, one phone moved and
checked, the rest in one sitting, the number last. Today's paths that depend on FreePBX
get new homes on SipDeck:

- dialing 799 for the Telnyx AI;
- the text-relay worker's "call a house extension";
- the toll-free number's texting.

How they work today, and where they go:

- **799** dials the Telnyx AI's SIP address. On SipDeck it becomes an AI assistant
  extension on that address (or on ThunderPhone, when the user switches).
- **The relay worker** places calls to house extensions through Telnyx. On SipDeck these
  arrive as outside calls on SipDeck's Telnyx line, matched by an incoming rule.
- **Texting** on the toll-free number runs through the relay worker, not FreePBX, so it
  keeps working through the move. It moves to SipDeck only once 1d is live. Changing the
  number's messaging profile is asked about first.

Order (my call): 1a, 1b, 1c and 1g first, then FreePBX is switched off. 1d to 1f follow and
don't block the move.

## Stage 2: Replace

What FreePBX does that SipDeck still lacks, for homes. To be checked against the user's
FreePBX backup and decided after the move:

- call recording (on demand and per rule, with the US consent announcement);
- a conference room number;
- a calendar for incoming rules (holidays);
- fax to e-mail (likely skipped);
- reports on calls and lines.

## Stage 3: Sell

- An easy install: a ready-made image for common small machines, and the installer.
- A first-run that never needs the docs.
- Licensing and a way to buy it. The model is the user's to decide later.
- Public docs and a support path.
- Signed updates (already built) with a release channel.

## The large test

When Stages 1 and 2 are built:

1. `go vet`, `gofmt`, `go test ./...`.
2. Every browser suite.
3. The real-Asterisk test with simulated phones, carrier and AI.
4. Both journeys from an empty box (start fresh, import from FreePBX).
5. The phone test on each real phone in the test house.
6. ThunderPhone, Telnyx sign-in and texting tried once with the user's real accounts.

Each step is done with the user's OK where it touches a real account.

## Decided after review

1. **Cloudflare Tunnel is the way in from the internet** (the user's choice, 2026-12-11).
   - SipDeck runs `cloudflared` and opens one outbound connection, so no router ports are opened.
   - Only two kinds of path are reachable through it:
     - the phone company's text webhooks, checked by its signature;
     - the AI tool endpoints, checked by each assistant's token.
   - The admin page is never reachable through it.
   - Setup takes a Cloudflare tunnel token pasted into SipDeck and is skippable. Without it, texting and AI tools are off and everything else works.
   - When SipDeck is sold, a hosted version of the same thing can replace the token step.
   - Today's relay worker keeps running until SipDeck texting is live.
2. **A Telnyx key is stored only when texting is turned on** (my call, the user can change it).
   - It is encrypted and hidden like other secrets, with a **Remove key** button.
   - Setting up lines still uses the sign-in held in memory, as in Part 5.
3. **Agreement to texts** (my call, the user can change it).
   - The admin ticks "agreed to texts" per person.
   - Their first text says "Reply STOP to stop".
   - The same tick covers forwarding incoming texts to their cell.
4. **Which always-on machine** the test house uses is chosen before moving day (1g), and doesn't block building.

## Left to the builder

Names of packages, routes and screens; the token format; how tools are described to
ThunderPhone; the wording of messages, within `docs/DESIGN.md` 4b.
