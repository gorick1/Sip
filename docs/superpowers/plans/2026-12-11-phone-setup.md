# One-screen phone setup: implementation plan

> **For agentic workers:** this plan runs with one builder taking the tasks in turn and one whole-part review at the end. That is the user's way of working: build it to work; write tests only for safety. Steps use checkboxes.

**Goal:** from Desk phones (and the guided setup), pick a found phone, say whose it is, and press one button. SipDeck signs in to the phone, saves its old settings, points it at SipDeck, restarts it, and shows "Connected" once Asterisk sees it registered. Phones that won't take a sign-in get a reset path. Each phone gets its own file password.

**Architecture:**
- New `internal/phones`: one driver per web interface, ported from the user's working PhoneFleet drivers.
- New `internal/phonesetup`: setup jobs that run on the server, plus saved settings and putting a phone back.
- `internal/provision`: per-phone passwords and a 15-minute setup window.
- Screens: one setup card shared by Desk phones and the guided setup.

**Tech stack:** Go 1.26 (standard library only, plus whatever is already in go.mod), vanilla ES modules in `web/static` using the `h()` helper and the strict CSP.

**Spec:** `docs/superpowers/specs/2026-12-10-phone-setup-design.md`, "Part 3: Setting up a phone". Read it whole, since it is short.

**Reference code (read-only):** `~/PhoneFleet/backend/phonefleet/drivers/*.py` and `keymaps/settings.yaml`. The memory notes on the phones' quirks are copied under Global Constraints.

## Global Constraints

**Talking to phones**
- **One try per password per phone, never automatic retries.** A locked phone is reported ("The phone says it's locked after too many tries. Wait about 10 minutes, then try again.") and the job waits for the user.
- The shared phone admin password is asked for once and tried on other phones. A phone that refuses it asks for its own. Admin passwords are kept like other secrets (`Mask`, hidden in diffs, never logged), with a **Forget phone passwords** button.
- Saved phone settings contain passwords. Store them 0600 under the data folder, never show them in full, never log them, and include them in encrypted backups only.
- A model SipDeck hasn't tested is marked "not tested yet". Its settings must be saved before anything is changed, and it stops at the first answer it doesn't expect.
- Never judge a sign-in from a Yealink `/servlet?key=` 401: that means the Action URI allow list, not the password.
- Never treat a Grandstream read whose values are all blank as data. It means the session isn't signed in (raise `ErrNotSignedIn`).
- The T46U's new web interface locks after about 3 failed sign-ins. Never try more than one payload shape per password.

**Setup jobs**
- Setup jobs run on the server. Closing the page doesn't stop them. When SipDeck restarts, a running job is marked "Interrupted" with **Try again**.
- "Connected" means Asterisk has a contact for the phone's extension, not just that the phone fetched a file.
- Setup applies only that phone's own changes. If other changes are waiting, the card says "Your other unsaved changes will go live too." and asks first.
- If 911 isn't set up (no outgoing rule that dials 911), warn before starting: "911 isn't set up yet. This phone won't be able to call 911 until it is."

**File passwords and the setup window**
- A phone that arrives without a password is listed as found and gets nothing.
- Pressing **Set up** opens a 15-minute window for that MAC. A request counts only if it comes from the IP where the phone was found, or one ARP ties to that MAC. The file gives the phone its own username and password.
- The window closes when the phone first uses its own password, not at its first fetch.
- After that, only the phone's own password opens its file, picture and ringtone. The old shared password keeps working for phones that haven't moved yet.

**Copy and scope**
- Copy is plain words in sentence case. On screen, never say "provisioning", "DSS", "P-code", "SIP" or "trunk". Say "settings file", "buttons", "phone line".
- No house-specific values in code or docs: use example names and 192.0.2.x addresses.
- Grandstream file additions (all GXP2170 line keys, time zone, volume, brightness) wait for the large test, where each code is read back from the real phone. The code table carries a `Verified` flag, and only verified codes are written.

## Review Focus

1. A phone with an open window that is spoofed from another IP must get nothing. A phone whose IP changed during a reset is accepted only through ARP. (Task 1 safety test.)
2. After a phone has its own password, the shared password must no longer open that phone's file, picture or ringtone. Other phones' passwords must never open it. (Task 1.)
3. A wrong admin password is tried exactly once, with no retry loop anywhere: not in the driver, not in the job, not when the page reloads. (Task 2 and Task 3 safety tests.)
4. A Grandstream read where every value is blank must never be saved as the phone's old settings. Putting the phone back would then wipe it. (Task 2.)
5. **Put it back** must never send a saved copy that lacks the line password without asking. The card says so before the phone is moved, not after. (Task 3.)

---

### Task 1: File passwords and the setup window

**Files:**
- Modify: `internal/store/models.go` (Phone gains `FileUser`, `FilePass` (Masked), `FileUsed bool`; new `State.SetupWindows []SetupWindow{MAC, IP string; Until time.Time}`)
- Modify: `internal/provision/provision.go`
- Test: `internal/provision/window_test.go`

**Interfaces:**
- Produces: `provision.OpenWindow(st *store.State, mac, ip string, now time.Time)`. It opens a 15-minute window and gives the phone `FileUser`/`FilePass` if it has none (user `p` + 8 hex chars; password 24 random URL-safe chars).
- Produces: `provision.WindowOpen(st *store.State, mac string, now time.Time) bool`.

- [ ] Write `TestSetupWindow` (safety test). Table rows:
  - no password and no window → 401, file not served;
  - no password, window open, request from the found IP → file served, and it contains the phone's own `FileUser`/`FilePass` (Yealink `static.auto_provision.server.username`/`.password`; Grandstream P1360/P1361, written only if marked verified in Task 2's table, otherwise the file is served with a note);
  - same, from another IP that ARP doesn't tie to the MAC → 401;
  - another IP that a stubbed ARP lookup ties to the MAC → served;
  - expired window → 401;
  - the phone's own password → served, sets `FileUsed`, and closes the window;
  - after `FileUsed`, the shared password → 401 for that MAC's file, picture and ringtone, but still 200 for a phone without its own password;
  - phone A's password asking for phone B's file → 401, counted as a wrong password.
- [ ] Make ARP lookup injectable (`Server.LookupMAC func(ip string) string`, defaulting to `discovery.LookupMAC`).
- [ ] Implement it in `ServeHTTP`. Picture and ringtone URLs inside the file use the phone's own password once it has one. Phonebook keys are unchanged.
- [ ] `/api/phones` masks `file_pass`. Mask handling and diff hiding follow the trunk secret pattern.
- [ ] Build, vet, gofmt, `go test ./...`. Commit "Give each phone its own settings-file password, with a 15-minute setup window".

### Task 2: Phone drivers

**Files:**
- Create: `internal/phones/driver.go`, `yealink.go` (servlet web interface: T48S and similar), `yealinkrest.go` (new web interface: T46U), `grandstream.go` (GXP value API), `gac.go` (GAC2500 manager API), `codes.go` (the Grandstream code table with a Verified flag), `phones_test.go`
- Reference: the PhoneFleet drivers named above. Port the behavior, not the Python structure.

**Interfaces:**
- Produces:

```go
type Caps struct{ SignIn, Read, PointAt, Restart, PutBack, Buttons, Tested bool }
type Info struct{ Vendor, Model, Firmware, MAC string }
type Driver interface {
	Caps() Caps
	Identify(ctx context.Context) (Info, error)      // no password needed where the phone allows it
	SignIn(ctx context.Context, user, pass string) error // exactly one attempt
	Read(ctx context.Context) (map[string]string, error) // native keys, whole config
	PointAt(ctx context.Context, p Target) error     // write only what's needed, then confirm by reading back
	Restart(ctx context.Context) error
	Write(ctx context.Context, values map[string]string) error // used by put-back
	Buttons(ctx context.Context) ([]Button, error)   // the phone's current buttons, native form
}
type Target struct{ URL, User, Pass string } // settings-file address and the phone's own password
type Button struct{ Index int; Type, Value, Label, Line string }
var ErrBadPassword, ErrLocked, ErrNotSignedIn, ErrUnexpected, ErrUnreachable error
func Detect(ctx context.Context, ip string) (Driver, Info, error) // picks a driver by probing; 3 s per request
```

- Caps per driver:
  - Yealink servlet: all, Tested.
  - Yealink new interface: all except Buttons; not Tested.
  - GXP: all, Tested only for codes marked Verified.
  - GAC2500: SignIn and Identify only.
- TLS to phones skips certificate checks (they ship self-signed certificates) and only reaches addresses inside the configured networks.

- [ ] Write the safety tests against `httptest` fakes:
  - `TestSignInOnce`: each driver makes exactly one sign-in request on a wrong password and returns `ErrBadPassword`. Yealink `errorno -4` and the equivalent markers give `ErrLocked`.
  - `TestGrandstreamBlankRead`: a read where every value is blank gives `ErrNotSignedIn`, never a map.
  - `TestServletKey401NotPassword`: a 401 from `/servlet?key=` never gives `ErrBadPassword`.
  - `TestSecretsNotInErrors`: no error string contains the password.
- [ ] Implement the four drivers. Yealink servlet sign-in takes its RSA key from `/servlet?m=mod_listener&p=login&q=loginForm`, and `authstatus: "done"` means success. Config export and upload are as in PhoneFleet. Point-at writes `static.auto_provision.server.url`, `.username` and `.password`, then triggers a re-fetch. GXP point-at writes P192 (verified) and auth codes only if Verified, otherwise refuses with `ErrUnexpected` "This phone needs the reset path." Fill the Verified column from `keymaps/settings.yaml`.
- [ ] Build, vet, gofmt, test. Commit "Phone drivers: sign in once, read, point at SipDeck, restart".

### Task 3: Setup jobs, saved settings, put back, button import

**Files:**
- Create: `internal/phonesetup/job.go`, `saved.go`, `buttons.go`, `phonesetup_test.go`
- Modify: `internal/store/models.go` (`State.PhoneAdmin {User, Password string}` (Masked) and per-phone `AdminPassword` (Masked)), `internal/backup/archive.go` (saved settings go into encrypted backups only), `cmd/sipdeck/main.go` (wiring)

**Interfaces:**
- Consumes: Task 1's `OpenWindow`, Task 2's `Driver` and `Detect`, and `pbx.Contacts`.
- Produces:
  - `phonesetup.Manager{Start(req Request) (jobID string, err error); Get(id) Job; List() []Job; Retry(id, password string) error; PutBack(phoneID string, linePassword string) (jobID string, err error); ForgetPasswords()}`.
  - `Request{DiscoveredID, PhoneID, ExtensionID string; KeepButtons bool; Password string /*optional: only from the user*/; ApplyOthers bool}`.
  - `Job{ID, PhoneID, MAC, Name string; Steps []Step; State string /*running|waiting|done|failed|interrupted*/; Need string /*""|password|own-password|locked|apply-others|put-back-password*/; Error string}`; `Step{Name, State string}`. The step names are the spec's: "Signed in", "Saved its old settings", "Pointed it at SipDeck", "Restarting, usually about 2 minutes", "Connected".
- Jobs persist to `<data>/phone-jobs.json` (0600). Saved settings go in `<data>/phone-saved/<mac>.json` (0600). Saved settings count as present only if Read returned at least one non-blank value.

- [ ] Write the safety tests:
  - `TestJobOneTryPerPassword`: a wrong shared password moves the job to waiting with Need=own-password after one sign-in, and a Retry with the same password is refused without calling the driver.
  - `TestRestartMarksInterrupted`.
  - `TestPutBackNeedsLinePassword`: if the saved copy has the line password blank or masked, PutBack without `linePassword` returns `ErrNeedLinePassword` and the job has not touched the phone.
  - `TestNotTestedSavesFirst`: for a not-Tested driver, PointAt is never called unless Read succeeded and was saved.
- [ ] Implement it.
  - A job runs in its own goroutine with a 10-minute ceiling.
  - Connected polls `pbx.Contacts` every 5 s and gives up after 4 minutes with "The phone restarted but hasn't connected. Check it's plugged into the network, then press Try again."
  - Before pointing, the job uses the Store's normal apply for the phone's own entry. If other changes are waiting and `ApplyOthers` is false, it stops with Need=apply-others.
  - Button import maps a phone's buttons to `store.Key` (line, blf, speeddial, park, intercom, voicemail, dnd, page). Home Assistant webhook buttons keep their URL as `ha`. It returns the ones it couldn't carry over, with labels. Keep or Start fresh picks whether they go into `Phone.KeyOverrides`.
  - The 911 check uses the existing outgoing rules.
- [ ] Build, vet, gofmt, test. Commit "Phone setup jobs, saved settings and put back".

### Task 4: The setup screen

**Files:**
- Create: `web/static/phonesetup.js` (the setup card: one component), `internal/web/phonesetup.go` (routes)
- Modify: `web/static/app.js` (Desk phones uses the card), `web/static/wizard.js` (the phones step uses the same card), `internal/web/server.go`, `web/static/sw.js` (cache bump), `internal/web/api.go` (scan takes a list of networks: `Settings.ScanNetworks []string`, falling back to today's single one), `README.md` row, `docs/PHONES.md` (new, short)

**Routes:**
- `POST /api/phone-setup`, `GET /api/phone-setup`, `GET /api/phone-setup/{id}`, `POST /api/phone-setup/{id}/retry`.
- `POST /api/phones/{id}/put-back`, `POST /api/phone-admin/forget`, `GET /api/phone-setup/router`. The router route returns the address to put in the router's option 66 and a `seen_via_router` flag.
- All of them are CSRF-checked and audited without secrets.

- [ ] Build the card as the spec's sketch shows:
  - the model, and "now "<name>" on another phone system" when known;
  - Whose phone is it? (person picker);
  - the buttons it has now, with Keep them / Start fresh;
  - **Set up this phone**;
  - the step list, polling every 2 s;
  - **Ring it to check** when Connected (reuse the existing ring-test call).
- [ ] Waiting states:
  - password: one field. The hint for the first phone: "SipDeck tries it on your other phones too."
  - own password: "This phone didn't take that password. Type the one for this phone."
  - locked: the message, plus **Try again** after the wait.
  - apply-others: **Set up and apply everything** / **Cancel**.
- [ ] **Set it up with a reset**:
  - the steps for that model to reset it, from a small table in phonesetup.js keyed by vendor and model family; unknown models get generic steps;
  - "Plug it in with a cable first" for Wi-Fi models;
  - the router value, with a copy button, and "SipDeck can't change your router; your router's settings page has a field called option 66 or 'TFTP server'";
  - the address to type into the phone for routers that can't do it;
  - "Waiting for the phone…", which turns into the normal step list when the phone arrives.
- [ ] **Put it back the way it was** on a set-up phone's menu. It says first when there's no saved copy, or asks for the line password when the saved copy lacks it.
- [ ] Forget phone passwords lives in Phone settings.
- [ ] The 911 warning shows before starting.
- [ ] If a phone's network can't reach SipDeck, say which ports to allow: the settings-file port and 5060/5061.
- [ ] Smoke-check with Playwright against `$S/up.sh`, using a fake phone: a small Go `httptest` program under `test/fakephone` that speaks the Yealink servlet sign-in. Take screenshots to `$S/after/phonesetup-*.png`. Run `$S/rt.sh phones wizard people`.
- [ ] Commit "Set up a desk phone from one screen".

### Task 5: Review, fixes, and the live list

- [ ] One whole-part review on the most capable model, then one fix round, then a scoped re-review.
- [ ] Add "Still to check in the large test: phone setup" to `docs/TESTING.md`:
  - each of the T48S, T46U, GXP2170 and GAC2500 is set up by sign-in against the real phone;
  - a wrong password is tried once;
  - a reset path through the router;
  - put back;
  - the Grandstream codes are read back and their Verified flags corrected.
- [ ] Copy into `~/Sip` uncommitted, after checking the files there still match their state at the base.
