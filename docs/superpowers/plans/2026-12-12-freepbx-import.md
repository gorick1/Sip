# Start Fresh or Move from FreePBX Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** First-time setup offers **Start fresh** or **Move from FreePBX**. Moving lets the person drop their FreePBX backup file into SipDeck, see everything that will come over, and bring it over in one press. A six-step guide then walks them through the move over days.

**Architecture:**
- `internal/freepbx` reads a backup archive while it uploads, into a plain `Found` list, and knows nothing about SipDeck.
- `internal/freepbx/plan.go` turns `Found` plus SipDeck's current state into a `Plan`: what will be added, what clashes, what needs the person, and what can't come over and why.
- Applying the plan is one all-or-nothing `Store.Update`, validated once at the end.
- The move's progress is saved in state. The screens are a new module, `web/static/move.js`.

**Tech Stack:** Go stdlib (`archive/tar`, `compress/gzip`, `encoding/json`), vanilla ES modules.

**Spec:** `docs/superpowers/specs/2026-12-10-phone-setup-design.md`, "Part 4: Starting fresh or moving" and "Moving day".

**History:** a first build of this plan was reviewed, then lost when the computer restarted. Its review's findings are folded into the Global Constraints below, marked "(review)", so this build gets them right the first time.

**The backup layout**, read from FreePBX's backup module source (`FreePBX/backup` release/17.0: `Handlers/Backup/Multiple.php`, `Handlers/Backup/Common.php`, `BackupBase.php`, and each module's `Backup.php`), not yet from a real backup. The user decided the real backup is uploaded in the app during the large test.
- The archive is `<date>-<time>-<version>-<rand>.tar.gz`. It holds `metadata.json` (which has a `modules` list of `{module, version}`, plus other keys) and `modulejson/<Module>.json`, one per module. Each of those is `{"configs": …, "dirs": …, "files": …, "dependencies": …, "garbage": …}`. Files live under `files/<original path>/<name>`.
- `modulejson/Core.json` `configs`:
  - `Users.users[]`: rows of the `users` table (`extension`, `name`, `voicemail`, …);
  - `Trunks.trunks[]`: `trunkid`, `name`, `tech`, `outcid`, `channelid`, `disabled`, …;
  - `Trunks.techTables.pjsip[]`: `id` (trunk id), `keyword`, `data`. The keywords include `sip_server`, `sip_server_port`, `username`, `secret`, `transport`, `registration`, `from_domain`;
  - `Routing[]`: `name`, `patterns[]` with `match_pattern_prefix`, `match_pattern_pass`, `match_cid`, `prepend_digits`, and `trunks[]` (trunk ids);
  - `Did[]`: `extension` (the DID, may be empty for "any"), `cidnum`, `description`, `destination`;
  - `features`: core feature codes keyed by `featurename`, with `defaultcode`, `customcode`, `enabled`.
- Devices are not in the JSON. `Core` dumps the `devices`, `sip`, `dahdi` and `iax` tables with `mysqldump` into an SQL file stored as `files/<tmp>/Devices_dump/Devices.sql` (find it by the base name `Devices.sql`). The `sip` table is `id, keyword, data, flags` (`keyword='secret'` is the extension's SIP password, which is **not** brought over).
- `modulejson/Voicemail.json` `configs`:
  - `mailboxData`: keyed by extension, with bulk-handler keys `voicemail_enable`, `voicemail_vmpwd`, `voicemail_email`, …;
  - `voicemailConf`: contexts, then mailbox, then fields; boxes here with no user are shared mailboxes.
- `modulejson/Ringgroups.json` `configs.groups[]`: `grpnum`, `description`, `grplist` (extensions joined by `-`, an entry may end in `#` for an outside number), `strategy`, `grptime`, `postdest`.
- `modulejson/Paging.json` `configs.data[]`: `page_group`, `description`, `plist[]`.
- `modulejson/Contactmanager.json` `configs.data`: bulk-handler contacts (`displayname`, `fname`, `lname`, `company`, phone numbers with `number` and `type`).
- Other modules (`Ivr`, `Timeconditions`, `Miscdests`, `Findmefollow`, `Queues`, `Announcement`, `Recordings`, …) are listed by name and item count where their JSON is a list, under "Can't come over".
- **Older backups** (FreePBX 13 and 14, `.tgz` with no `metadata.json`) hold a full SQL dump, `mysql-*.sql`. The same SQL reader takes `users`, `devices`, `sip`, `ringgroups`, `paging_groups`/`paging_config`, `incoming`, `trunks`, `pjsip`, `outbound_routes`, `outbound_route_patterns` and `outbound_route_trunks` from it, when present.
- **FreePBX destinations** are strings `context,exten,priority`:
  - `from-did-direct,N,1` and `ext-local,N,1` → extension N;
  - `ext-local,vmuN,1`, `vmbN`, `vmsN`, `vmiN` → N's voicemail;
  - `ext-group,N,1` → ring group N;
  - `ext-paging,N,1` → page group N;
  - `app-blackhole,hangup,1` → hang up.

  Anything else is unresolved.

## Global Constraints

- **Generic:** any FreePBX user's backup. No house-specific names, numbers or addresses in code, tests or docs. Tests use 555 numbers, `example.invalid`, and a made-up backup built by a test helper. No real backup goes in the repository.
- **Admins only.** SipDeck has no roles: "admin" means an authenticated session from an allowed network (`s.adminAllowed`).
- **The upload limit is 2 GiB, streamed.** The read deadline is extended for this route only (`http.ResponseController`) so a slow network isn't cut off by the server's 10-minute read timeout (review).
- **Nothing from the archive is written to disk:** the reader parses while the upload streams in.
  - It reads only the entries it needs: `metadata.json`, `modulejson/*.json` (each at most 32 MiB) and `Devices.sql`/`mysql-*.sql` (each at most 256 MiB).
  - Other entries are skipped. Symlinks, hard links, absolute paths and paths with `..` are skipped.
  - The whole read stops after 4 GiB decompressed.
  - SQL is parsed as text (`INSERT INTO \`t\` VALUES (...),(...);` and the column list from `CREATE TABLE`), never run.
  - The SQL reader keeps only rows of the tables it uses, without making repeated copies of each statement, and caps rows per table at the list caps below (review).
  - The column list on an `INSERT ... (cols) VALUES` applies only to that statement's rows, and never re-maps rows already read (review).
- **Size caps (review):** extensions 1000, mailboxes 1000, ring groups 500, page groups 200, DIDs 1000, routes 200, trunks 50, contacts 5000, features 200. Over a cap, the extras go under "Can't come over" ("too many in one backup").
- **The parsed result (which holds trunk passwords and voicemail PINs) is held in memory only**, per admin session.
  - It is forgotten on apply, on **Drop this backup**, on sign-out, or after 24 hours.
  - The 24-hour expiry is swept on a timer, not only when it is next looked up (review).
  - It never goes into `state.json`, logs, the activity log or backups. API answers mask secrets with `store.Mask`.
- **Nothing is saved until Bring these over is pressed, and then it's all or nothing:** one `Store.Update`, validated once at the end, not per item (review). Phones aren't touched.
- **The plan matches what the store accepts (review).** An item the store would refuse (say, a route with more lines than it allows, or a duplicate incoming number, including duplicates inside the backup) is not shown as "add". It goes under "Needs you" with the reason.
- **Nothing disappears quietly.** Every item in the parts SipDeck reads ends up in exactly one place:
  - ticked to come over;
  - "Already here";
  - "Needs you", with what to do;
  - "Can't come over", with a reason.

  This includes duplicate extension rows, unnamed trunks and the routes that reference them, groups with no number, and malformed contacts (review). Parts of the backup it doesn't read are named, as module names with item counts.
- **Clashes are shown, not guessed.** If an incoming item's number is already used in SipDeck (an extension, ring group, page group, mailbox or feature code), the person picks **Skip** or **Use another number** (prefilled with the next free number).
  - Feature codes offer only **Skip**, unless renumbering them is fully supported (review).
  - Incoming numbers compare after normalising `+1NXXNXXXXXX`, `1NXXNXXXXXX` and `NXXNXXXXXX` to one form, so `+X` and `X` clash (review).
- **Calls must never go somewhere new by accident (review):**
  - **Never import FreePBX outgoing routes that match 911 or 933.** List them under "Can't come over": "SipDeck makes its own 911 rule when you connect a line."
  - **Imported outgoing routes are appended after SipDeck's existing ones**, never before.
  - **A route pattern with a caller filter (`match_cid`) is not ticked.** It goes under "Needs you": "Only some callers used this in FreePBX; SipDeck can't limit a rule by caller yet." If every pattern of a route has a caller filter, the whole route goes there.
  - **Imported trunks come over switched off** (`Enabled:false`). The list says "Comes over switched off, so FreePBX keeps your calls until you move your number."
  - Imported Telnyx trunks get the same defaults (including the Telnyx address list for matching incoming calls) that the normal add path sets. `from_domain` is read.
  - "Telnyx" means a host that is exactly `telnyx.com` or ends in `.telnyx.com`.
  - Digits to strip are computed from the dial-pattern length (`[2-9]` counts as one digit, `X`/`N`/`Z` as one), not the prefix's character count.
- **Importing again with a newer backup** offers only what's new or different. Something identical to what's already there (same number and same fields) is listed as "Already here" and not ticked.
- **What comes over and what it becomes:**
  - **Extensions** become people and rooms. Their number, name, voicemail on or off, voicemail PIN and e-mail come over. They get new SIP passwords, generated the way SipDeck already does.
  - **Shared mailboxes** become shared mailboxes.
  - **Ring groups** keep their number, name, members, ring time and the failover destination when it resolves. An outside-number member goes under "Needs you".
  - **Page groups** keep their number, name and members.
  - **Feature codes** become SipDeck's matching feature code when one exists, with the same code.
  - **Incoming rules**: a DID with a resolved destination becomes an incoming rule (an empty DID becomes `any`).
  - **Outgoing rules** follow the rules above.
  - **Trunks** keep their name, host, port, transport, user name and password when present, otherwise the password goes under "Needs you". A Telnyx host becomes `Kind:"telnyx"`, otherwise `generic`.
  - **Contacts** become contacts.
  - Anything whose destination or member didn't come over goes under "Needs you" or "Can't come over" with the reason.
- **Not brought over:** old voicemail messages, recordings and greetings, call history, FreePBX accounts, custom Asterisk config, call menus (IVR), time conditions, misc destinations, follow-me and queues. These are listed under "Can't come over" with a reason and, where SipDeck has the feature, "Add it under <page>".
- **Version:** the screen shows the FreePBX version from `metadata.json`, trimmed to 32 characters of `[0-9A-Za-z.+-]` (review). It says "SipDeck hasn't been checked against a real FreePBX <version> backup yet. Check the list carefully." for every version, until a version is added to `testedVersions` (an empty list).
- **Old SIP passwords are not kept.** Putting a phone back already uses the copy of its settings that phone setup (Part 3) saves.
- **Reading the file never changes FreePBX.** SipDeck never asks for a FreePBX sign-in.
- **Move step states:**
  - `line` is done only when an **enabled** trunk with a password exists (review);
  - `number` is done when a trunk has `TelnyxMoved` or the person presses **Done**;
  - for a non-Telnyx line, step 5 also offers **Turn on <line>** (review).
- **Activity log:** "Read a FreePBX <version> backup (N items)"; "Brought over N items from FreePBX"; "Dropped a FreePBX backup"; move steps done; "Stopped moving".
- Wording follows `docs/DESIGN.md` 4b.
- **Tests only for harm areas:** security (a hostile archive), calls going to the wrong place, nothing lost quietly, all-or-nothing.

## Review Focus

1. **A hostile archive:**
   - `../` and absolute names, symlinks, a 5 GiB gzip bomb, a 40 MiB `modulejson` file, a truncated gzip, a `.zip` renamed `.tar.gz`, JSON with wrong types, and a backup at every list cap plus one.
   - Each gives a clear error or a partial result, never a panic, never a write outside memory, and the upload is always drained or closed.
   - Planning and applying a backup at the caps takes under 5 s in the test.

   Test in Task 1 (reader) and Task 2 (caps timing).
2. **A destination pointing somewhere else**, including 911.
   - A skipped or unticked target never silently points at what SipDeck already has.
   - An imported 911 route is never added.
   - Imported routes come after existing ones.
   - Imported trunks arrive switched off.
   - Caller-filtered patterns aren't ticked.

   Test in Task 2.
3. **Things lost quietly.** Every user, ring group, page group, DID, route, trunk and contact in the fixture appears in exactly one place. Test in Task 2.
4. **Partial apply.** A validation failure means nothing is saved, and the answer names the item. Test in Task 2.
5. **Secrets leaking.** After upload, apply and drop, the fixture's trunk password and a voicemail PIN appear in neither the log buffer, the activity log, a state backup archive nor any API answer of this feature. Test in Task 2. (Existing behaviour: `/api/extensions` shows voicemail PINs to admins. That predates this work and is left as is.)

---

### Task 1: The reader (`internal/freepbx`)

**Files:**
- Create:
  - `internal/freepbx/read.go`;
  - `internal/freepbx/sql.go`;
  - `internal/freepbx/found.go`;
  - `internal/freepbx/fixture.go` (`BuildFixture(opts FixtureOpts) []byte`, a made-up modern backup including an Emergency 911 route, a caller-filtered route, a pjsip Telnyx trunk and an IVR, plus `BuildLegacyFixture() []byte`);
  - `internal/freepbx/read_test.go`;
  - `test/fakefreepbx/main.go` (writes the fixture to a path given as its argument, for the browser suite).

**Interfaces:**
- Produces `Read(r io.Reader) (*Found, error)`. It detects gzip by its magic bytes and returns "This isn't a FreePBX backup (.tar.gz or .tgz)" otherwise.
- `Found`:
  - `Version string`; `Legacy bool`;
  - `Users []User{Number, Name string; Voicemail bool; PIN, Email string}`;
  - `SharedBoxes []Box{Number, Name, PIN, Email string}`;
  - `RingGroups []RingGroup{Number, Name string; Members []string; RingSeconds int; Failover string}`;
  - `PageGroups []PageGroup{Number, Name string; Members []string}`;
  - `Features []Feature{Name, Code string; Enabled bool}`;
  - `DIDs []DID{Number, CIDNum, Name, Dest string}`;
  - `Routes []Route{Name string; Patterns []Pattern{Prepend, Prefix, Pass, CID string}; Trunks []string}`;
  - `Trunks []Trunk{Name, Host string; Port int; Transport, User, Secret, CallerID, FromDomain string; Disabled bool}`;
  - `Contacts []Contact{Name, Company string; Numbers []Number{Number, Type string}}`;
  - `Other []Part{Module string; Count int}`;
  - `Problems []string`;
  - `Dropped []Item` (items the reader couldn't use, with why, such as duplicate or unnamed rows).
- `ParseDest(s string) Dest{Kind, Target string}`.

- [ ] **Step 1: Write the failing tests.**
  - `TestReadModernFixture` and `TestReadLegacyFixture`.
  - `TestHostileArchives`, table-driven over these cases:
    - `../evil` and `/etc/x` names;
    - a symlink named `modulejson/Core.json`;
    - a 40 MiB `Core.json`;
    - a gzip bomb, generated as a stream;
    - a truncated gzip;
    - a zip;
    - `"Users": 5`.
  - `TestParseDest`.
  - `TestSQLParser`: escapes, `NULL`, multi-row INSERTs, a semicolon in a string, and two INSERTs to the same table with different column lists, checked **by column name**.
  - `TestSQLKeepsOnlyUsedTables`: a dump with a big unrelated table doesn't keep its rows.
- [ ] **Step 2:** Run the tests and confirm they fail.
- [ ] **Step 3: Implement**, in one tar pass with the limits above.
- [ ] **Step 4:** Run the tests and confirm they pass. Run vet and gofmt.
- [ ] **Step 5:** Commit: "Read FreePBX backups (modern and legacy) safely into a plain list".

### Task 2: The planner, apply, and routes

**Files:**
- Create: `internal/freepbx/plan.go`, `internal/freepbx/plan_test.go`, `internal/web/freepbx.go`, `internal/web/freepbx_test.go`
- Modify: `internal/store/models.go` (`State.Move *Move`, with `Move{From string; StartedAt time.Time; Done map[string]time.Time; Hidden bool}` and step keys `backup`, `check`, `line`, `phones`, `number`, `finished`), `internal/web/server.go`

**Interfaces:**
- `BuildPlan(f *Found, st *store.State, ch Choices) *Plan`, where `Plan{Groups []Group{Key, Title string; Items []Item}; NeedsYou []Item; CantComeOver []Item; Already []Item; Unread []Part; Version string; Tested bool}`.
- `Item{ID, Kind, Number, Name, Detail string; State string /* add|same|clash|needs|cant */; Why string; Suggest string}`. Ids are stable, for example `user:201`.
- `Apply(st *store.State, f *Found, ch Choices) (added int, err error)`.
- `Choices{Untick []string; Renumber map[string]string; Skip []string; TrunkSecrets map[string]string}`.
- The planner computes the next free number itself, because `package web` imports `freepbx`.
- Routes (authed, `adminAllowed`):
  - `POST /api/move/freepbx/upload` (raw body);
  - `GET /api/move/freepbx/plan`;
  - `POST /api/move/freepbx/plan {choices}`, which re-plans after Skip, Renumber or an untick;
  - `POST /api/move/freepbx/apply {choices}`;
  - `POST /api/move/freepbx/drop`;
  - `GET /api/move`;
  - `POST /api/move {action:"start"|"step-done"|"stop"|"turn-on-line", step?, trunk_id?}`.

- [ ] **Step 1: Write the failing tests.**
  - `TestNothingLostQuietly`.
  - `TestClashSkipMovesDependentsToNeedsYou`.
  - `TestClashRenumberFollows`.
  - `TestUntickedTargetNotLinked`.
  - `TestApplyAllOrNothing`.
  - `TestReimportOffersOnlyNew`.
  - `TestSecretsNotLeaked`.
  - `TestPlanExpiresOnTimer`.
  - `TestUploadOutsideAllowedRefused`.
  - The review ones:
    - `TestEmergencyRouteNeverImported`;
    - `TestImportedRoutesAfterExisting`;
    - `TestImportedTrunksSwitchedOff` (and step `line` not done by them);
    - `TestCallerFilteredPatternNotTicked`;
    - `TestPlusNumbersClash`;
    - `TestStoreRefusalShownAsNeedsYou`;
    - `TestStripFromPatternLength`;
    - `TestCapsAndSpeed` (every list at cap+1; extras listed; plan and apply under 5 s).
- [ ] **Step 2:** Run the tests and confirm they fail.
- [ ] **Step 3: Implement.**
- [ ] **Step 4:** Run the tests and confirm they pass. Run vet, gofmt and `go test ./...`.
- [ ] **Step 5:** Commit: "Plan and bring over a FreePBX backup; track the move".

### Task 3: Screens

**Files:**
- Create: `web/static/move.js`, `test/e2e/move.js`
- Modify:
  - `web/static/wizard.js` (welcome);
  - the Overview page (the "Moving from FreePBX" card);
  - Settings or Backups (an **Import from FreePBX** entry);
  - the router in `web/static/app.js` (`#/move`);
  - `docs/TESTING.md` ("Still to check in the large test: FreePBX import", covering uploading a real backup, recording its version, checking the field names, and correcting the layout notes);
  - `README.md` (one line).

**What it looks like:**

```
Welcome:   Let's get your phones ringing
           [ Start fresh ]          Add people, phones and your number
           [ Move from FreePBX ]    Bring your setup with you
           I'll look around first

#/move:    Moving from FreePBX                                   [Stop moving]
  1 Get your backup        ✓ / next / waiting
      In FreePBX: Admin → Backup & Restore → Add Backup, tick all modules, Save and Run,
      then download the .tar.gz.        [Choose the backup file]  (or drop it here)
  2 Check what comes over  grouped ticked lists; Already here; Needs you; Can't come over (N) [See what and why];
      Parts SipDeck doesn't read; version warning; clash rows with (•) Skip ( ) Use another number [250]
      [Bring these over]   [Drop this backup]
  3 Connect your phone line   → telnyxFlow from web/static/telnyxline.js, or note that an imported line is switched off
  4 Move your phones          → link to Desk phones setup; "Move one phone first and check it." [Done]
  5 Move your number          Telnyx line: Move my number to SipDeck. Other line: [Turn on <line>] +
                              "Point your number at SipDeck in your phone company's portal." [Done]
  6 Finished                  Checklist: calls in and out, voicemail, 933, every phone.  [We're finished]

Overview card (while moving and not hidden): "Moving from FreePBX: next, <step>"  [Continue]
```

- Upload with `fetch` and a raw body.
- Errors show the server's message.
- A trunk name with special characters must not break the password field: use ids, not names, in element ids and selectors.

- [ ] **Step 1:** Write `test/e2e/move.js`:
  1. Generate the fixture.
  2. Welcome → Move from FreePBX → upload. The lists show counts; Can't come over shows the IVR and the 911 route; the caller-filtered route is under Needs you.
  3. Pick a clash → Use another number → Bring these over → People lists the renumbered person; Connections shows the imported line switched off; Overview shows the card with "next: Connect your phone line".
  4. Upload a junk file → the error.
  5. Stop moving → the card is gone.
- [ ] **Step 2:** Build the screens (strict CSP, the `h()` helper).
- [ ] **Step 3:** Run `rt.sh move wizard tour backups`; all pass.
- [ ] **Step 4:** Commit: "Start fresh or move from FreePBX: upload, check, bring over, six-step guide".
