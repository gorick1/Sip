# Shared Voicemail and AI Calling Implementation Plan (Part 2 of phone setup)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** People can share a voicemail box, and an AI line can be allowed to ring people and ring groups.

**Architecture:** A shared mailbox is a new kind of thing in SipDeck's state, beside extensions. One function in `internal/store` decides which box a person's calls use, and everything else (dialplan, message light, e-mail, transcripts, page) asks it. An AI line that may call the house gets its own dialplan context, which lists exactly what it can ring.

**Tech Stack:** Go, Asterisk 20 (PJSIP, app_voicemail), vanilla JS web page, `test/sip/house.py` from Part 1.

**Spec:** `docs/superpowers/specs/2026-12-10-phone-setup-design.md`, Part 2. "Your own codes" needs nothing built here: star codes already reach an AI line or a page group, and offering to create them belongs to Parts 3 and 4.

## Global Constraints

- Builds on Part 1 (`2026-12-10-everyday-fixes.md`), finished and reviewed first.
- SipDeck is for anyone's home. No shared mailbox, AI line or code exists until someone adds it. Examples use 201, 202, 300 and 555-01xx.
- "A mailbox with a number, name, PIN and optional e-mail that belongs to no phone."
- "Each person or room has 'Voicemail goes to': their own, or a shared one. That choice sets where their missed calls go, what the voicemail button opens and what the message light follows."
- "On an AI line, a switch lets it call people and ring groups by number. Off by default. It never allows outside calls."
- Every change starts with a failing test. Config values go through `strict()` or `v()`.
- Page wording follows `docs/DESIGN.md` 4b. Bump the cache version in `web/static/sw.js` when page files change.
- A home that uses neither feature gets the same generated files as before, byte for byte.
- No commits, pushes or branch changes in the user's repository unless they ask. Leave the `sipdeck` container, `sipdeck-*` volumes and `sipdeck:test` / `sipdeck:previous` images alone.

## Review Focus

1. **Someone with saved messages switches to a shared box.** Their old messages stay visible on the Voicemail page and by phone with `*98`. (Tasks 1 and 3)
2. **The AI rings someone with "ring my cell" on.** Only house phones ring; nothing goes outside. (Task 4)
3. **The AI rings a group whose next step is the AI.** The call ends instead of looping. (Task 4)
4. **The AI and the phone line are the same company**, so calls from both arrive from the same addresses. An outside caller still follows the incoming call rules. (Task 4)
5. **A shared mailbox is deleted while in use.** SipDeck refuses and says who uses it. (Task 1)

---

### Task 1: Shared mailboxes in SipDeck's state

**Files:** Modify `internal/store/{models,validate,dialplan,park}.go`; create `internal/store/mailbox.go`, `internal/store/mailbox_test.go`.

**Interfaces, all produced here:**
- `type Mailbox struct { ID, Number, Name, PIN, Email string }`, JSON `id, number, name, pin, email`, with `GetID`/`SetID`; `State.Mailboxes []Mailbox` (`mailboxes`).
- `Extension.MailboxID string` (`mailbox_id`, omitempty). Empty means their own box. It only counts when `Voicemail` is on.
- `type Box struct { Number, Name, PIN, Email string; Shared bool }`.
- `(s *State) Boxes() []Box`: every extension with voicemail on, then every shared mailbox. An extension using a shared box keeps its own box here, so its old messages stay reachable.
- `(s *State) BoxFor(e *Extension) string`: the box number that person's calls use, or `""` with voicemail off.

- [ ] **Step 1: Write the failing tests**
  - `TestBoxFor`: own box `201`; with `MailboxID` set, `300`; voicemail off gives `""` either way.
  - `TestBoxes`: 201 (own), 202 (uses 300) and mailbox 300 give `201, 202, 300`, with only 300 `Shared`.
  - `TestMailboxValidation`: number 2–6 digits, PIN 4–10 digits, name and e-mail by the extension rules; a number already used by an extension, group, menu, page group, code, doorbell or park spot is refused; an unknown `MailboxID` is refused.
  - `TestDeleteMailboxInUse`: removing 300 while 202 uses it fails with a message containing `202`. So does removing one that a ring group or incoming rule sends callers to.
  - `TestVoicemailDestToMailbox`: a `voicemail` destination accepts an extension or a mailbox ID, and nothing else.
  - `TestWhatHappensMailbox`: dialing 300 gives kind `mailbox` and the mailbox's name.
- [ ] **Step 2:** Run `go test ./internal/store/`. Expected: FAIL to compile.
- [ ] **Step 3: Implement.** Add mailboxes to `numberTaken` and to Validate's claims. `checkDest` needs two allowed kinds for `voicemail`.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.

### Task 2: Calls, lights and message handling

**Files:** Modify `internal/gen/gen.go`, `internal/voicemail/{email,voicemail}.go`, `internal/web/{api,mail}.go`; create `internal/gen/mailbox_test.go`; extend `internal/voicemail/email_test.go`.

**Interfaces:** Consumes `Boxes` and `BoxFor`.

- [ ] **Step 1: Write the failing tests** for a home where 201 has its own box, and 202 (with ring-my-cell numbers) uses 300:
  - `sipdeck_voicemail.conf` has boxes 201, 202 and 300.
  - Endpoint 202 has `mailboxes=300@sipdeck` and `set_var=SIPDECK_BOX=300`. Endpoint 201 has `mailboxes=201@sipdeck` and no `SIPDECK_BOX`.
  - A missed call to 202 runs `VoiceMail(300@sipdeck,…)` on all three paths: busy, unanswered, and after ring-my-cell.
  - `*97` opens `${IF($["${SIPDECK_BOX}" != ""]?${SIPDECK_BOX}:${SIPDECK_EXT})}@sipdeck`, written this way only when some shared mailbox exists.
  - Dialing 300 from a house phone opens the box and asks for its PIN. A caller blind-transferred to 300 (`BLINDTRANSFER` is set) leaves a message instead.
  - A `voicemail` destination aimed at 202 uses 300; aimed at the mailbox, 300.
  - `TestNoMailboxesNoChange`: with no shared mailboxes, all rendered files equal those from before this task (keep a golden copy in `testdata`).
  - Mailer: a message in 300 is e-mailed once, to the mailbox's address, however many people use it.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3: Implement.** `sipdeck-dial-ext` takes the box as an optional fourth argument, passed only when it differs from the extension. `vmBox`, the inbox list, the mail page's list, the mailer and the transcriber all loop over `Boxes()` instead of extensions.
- [ ] **Step 4:** Run `go test ./...`. Expected: PASS.

### Task 3: Shared mailboxes on the page

**Files:** Modify `internal/web/{api,audit}.go`, `web/static/{app,person,voicemail,flow,mail,sw}.js`, `docs/PEOPLE.md`, `README.md`, `internal/backup/{archive,diff}.go`; test `test/e2e/people.js`, `test/e2e/callflow.js`.

**Interfaces:** Produces the `/api/mailboxes` collection through `crud`. A blank PIN gets six random digits; the audit name is "shared mailbox".

- [ ] **Step 1: Write the failing browser checks**
  - On Voicemail, **Add a shared mailbox** asks for a name, number, PIN and e-mail. It suggests the first free number from 300.
  - A person's form shows **Voicemail goes to** with "Their own" and each shared box. It is shown only when voicemail is on and a shared box exists.
  - After switching someone with saved messages, the Voicemail filter still lists their own box. Once it has no messages, the box is hidden.
  - Call flow and ring groups offer shared boxes wherever they offer voicemail, and name them in "what happens" text.
  - Deleting a box in use shows the server's message saying who uses it.
- [ ] **Step 2:** Run `people callflow`. Expected: the new checks FAIL.
- [ ] **Step 3: Implement.** The backup summary counts shared mailboxes, and version comparison names them.
- [ ] **Step 4:** Run `go test ./...` and the people, callflow, house and calls suites. Expected: PASS.

### Task 4: An AI line that can ring the house

**Files:** Modify `internal/store/{models,validate}.go`, `internal/gen/gen.go`, `web/static/{app,sw}.js`, `README.md`; create `internal/gen/ai_test.go`; test `test/e2e/calls.js`.

**Interfaces:** Produces `Trunk.CallHouse bool` (`call_house`, omitempty). Validate refuses it unless `Kind` is `ai`.

- [ ] **Step 1: Write the failing tests**
  - Switch off: the AI line's endpoint keeps `context=sipdeck-from-trunk`, and nothing else is rendered.
  - Switch on: the endpoint uses `context=sipdeck-ai-<id>`. That context lists each extension and ring group as an exact number, then includes `sipdeck-from-trunk` and nothing else. It has no pattern, star code, `sipdeck-local`, `sipdeck-internal` or `sipdeck-outbound`.
  - An extension entry calls `sipdeck-dial-ext` directly, never `sipdeck-fm-…`, so cells don't ring. Voicemail still follows `BoxFor`.
  - A group entry sets `__SIPDECK_AI=1` first. When that is set, the group's next step runs only if it is voicemail; otherwise the call hangs up. Groups render this check only when some AI line has the switch on.
  - A phone line (`telnyx`) from the same address as the AI keeps `sipdeck-from-trunk`, and its number still follows the incoming rules from either context.
  - Page: the switch **Let it ring people and groups**, with the hint "It can call phones in the house by number. It can't call outside." It appears only on AI lines, off.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3: Implement.** The endpoint's context covers both ways an AI reaches the house: a new call, and transferring the call it is on.
- [ ] **Step 4:** Run `go test ./...` and the calls suite. Expected: PASS.

### Task 5: Prove it with a real Asterisk

**Files:** Modify `test/sip/house.py`, `test/sip/house.sh`, `docs/TESTING.md`.

- [ ] **Step 1: Add the checks**, with a simulated AI line beside the simulated phone company:
  1. 201 and 202 share 300. A missed call to 202 leaves a message; the light comes on at both, `*97` from either plays it, and then both lights go off.
  2. A caller blind-transferred to 300 can leave a message. A house phone dialing 300 is asked for the PIN.
  3. The AI calls 201 and talks. It transfers a call it is on to 201.
  4. The AI rings a group whose next step is the AI: the call ends, with no second call to the AI.
  5. The AI dials `5550100`, `911`, `*97`, `*80201` and `71`: no phone rings, the phone company gets nothing, and no 911 alert is sent.
  6. With ring-my-cell on for 201, the AI's call rings only the desk phone.
  7. With the switch off, the AI dialing 201 follows the incoming rules, as today.
- [ ] **Step 2:** Run `test/sip/house.sh`. Expected: every check `ok`, including all of Part 1's.
- [ ] **Step 3:** Run `go vet`, `gofmt -l cmd internal`, `go test ./...` and every browser suite. Record the results in `docs/TESTING.md` as tested with simulated phones. Real phones still need to show the message light and voicemail button working with a shared box.
