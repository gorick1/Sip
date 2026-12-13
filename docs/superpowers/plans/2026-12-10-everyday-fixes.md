# Everyday Fixes Implementation Plan (Part 1 of phone setup)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Busy lights, call pickup, `#`, do not disturb, call park and 911 work the way a house expects.

**Architecture:** Most fixes change the dialplan that `internal/gen` renders from SipDeck's state. 911 handling lives in Go: a watcher sees the call in Asterisk's manager events, so nothing is added to the path of the 911 call itself. A last task proves it all against a real Asterisk with simulated phones.

**Tech Stack:** Go, Asterisk 20 (PJSIP, res_parking, AMI), vanilla JS web page, Python 3 standard library for the simulated phones.

**Spec:** `docs/superpowers/specs/2026-12-10-phone-setup-design.md`, Part 1. Parts 2 and 3 get their own plans after the visit to the real phones.

## Global Constraints

- Every fix starts with a failing test.
- Park with `*70`, pick up on 71–79. "Refuse numbers that clash."
- Pickup is "the pickup code followed by an extension (`*8201`)", "as well as `*8` alone".
- "For 2 hours after anyone dials 911, outside calls skip screening and the block list." "933 does the same, marked as a test."
- The web page's Transfer keeps working.
- Values put in config files go through `strict()` or `v()` in `internal/gen`.
- Page wording follows `docs/DESIGN.md` 4b.
- **Do not commit, push or change branch unless the user asks.** The tree already holds earlier uncommitted work. Each task ends with a checkpoint instead.
- Do not touch the `sipdeck` container, the `sipdeck-*` volumes, or the images `sipdeck:test` and `sipdeck:previous`.
- Go isn't installed on this Mac. `S=/private/tmp/claude-501/s/333982531473/scratchpad`; run Go with `$S/build.sh "go test ./internal/gen/"`, browser suites with `$S/rt.sh <suite>`.

## Review Focus

1. **An updated box keeps its old call files until someone presses Apply.** SipDeck should say changes are waiting. (Task 6)
2. **A house already using 71–79 or `*70`.** The update must still load; park arrives switched off. (Task 4)
3. **A pickup code that is also another code**, such as `*80201`, which could mean intercom 201. The existing code wins. (Task 1)
4. **911 dialed when the phone line is down or the phone isn't allowed outside calls.** The house is still alerted. (Task 5)
5. **A ring group where a phone is unplugged.** The others ring. (Task 3)

## Files

| File | Change |
|---|---|
| `internal/gen/gen.go` | Hints, pickup codes, no transfer keys, ring groups, park |
| `internal/gen/house_test.go` (new) | Tests for those |
| `internal/store/{models,store,validate}.go` | Park code and spots, 911 window |
| `internal/store/park_test.go` (new) | Upgrade and clash tests |
| `internal/provision/provision.go` | Pickup code per button, Yealink park mode |
| `internal/emergency/` (new) | Spots 911 and 933, opens the window, alerts |
| `internal/screen/screen.go`, `internal/health/health.go` | Honor the window; one-off alerts |
| `internal/web/{api,wizard}.go` | New people can call out and pick up |
| `internal/pbx/pbx.go`, `cmd/sipdeck/main.go` | Notice old call files; wiring |
| `web/static/{app,people}.js`, `web/static/sw.js` | Park, 911 result label, cache version |
| `test/sip/house.py`, `test/sip/house.sh` (new) | Simulated phones against real Asterisk |

---

### Task 1: Busy lights and picking up one phone

**Files:** Modify `internal/gen/gen.go`, `internal/provision/provision.go`; create `internal/gen/house_test.go`; test also in `internal/provision/provision_test.go`.

**Interfaces:**
- Produces: test helper `dialplan(t *testing.T, st *store.State) string` (renders and returns `sipdeck_extensions.conf`) and `section(conf, name string) string` (one `[name]` block); `provision.Input.Pickup string`, the enabled pickup code or `""`.

- [ ] **Step 1: Write the failing tests**

```go
func TestBusyLightHints(t *testing.T) {
	local := section(dialplan(t, Sample()), "sipdeck-local")
	// contains "exten => 100,hint,PJSIP/100" and "exten => 101,hint,PJSIP/101"
}
func TestPickupOnePhone(t *testing.T) {
	f := section(dialplan(t, Sample()), "sipdeck-features")
	// contains "exten => *8,1,Pickup()"
	// contains "exten => *8101,1,PickupChan(PJSIP/101)"
	// contains "exten => **101,1,PickupChan(PJSIP/101)"
}
func TestPickupNeverReplacesAnotherCode(t *testing.T) {
	// Sample plus a star code "*8101" to the AI: PickupChan is not rendered for *8101, the AI line is.
	// Sample plus extension "0100": "*80100" stays intercom to 100, no PickupChan line for it.
}
func TestPickupOff(t *testing.T) { /* pickup code disabled: no "PickupChan" anywhere */ }
```

In `provision_test.go`, `TestYealinkPickup`: with `Pickup: "*8"` and keys blf `101` and blf `71`, expect `linekey.1.extension = *8101` and `linekey.2.extension = ` with no value. With `Pickup: ""`, both are empty.

- [ ] **Step 2:** Run `$S/build.sh "go test ./internal/gen/ ./internal/provision/"`. Expected: the new tests fail.
- [ ] **Step 3: Render the hints** in `[sipdeck-local]`, one per extension.
- [ ] **Step 4: Render pickup codes** in `[sipdeck-features]` as exact numbers, not a pattern, so `*80…` intercom is untouched. Add method `(r *renderer) pickupCodes(b *strings.Builder, code string)`. For each extension write `<code><number>` and `**<number>` (Grandstream's default pickup prefix). Skip a number that equals an enabled star code or Home Assistant code, or that starts with the enabled intercom code. Keep them out of `sipdeck-local`: outside callers in a menu can reach that.
- [ ] **Step 5: Fill `Input.Pickup`** where `VMCode` is filled, and replace the fixed `"*8"` on Yealink busy-light keys. Use it only when the key's value is an extension in `in.Names`.
- [ ] **Step 6:** Rerun step 2. Expected: `ok` for both packages.

### Task 2: `#` no longer starts a transfer

**Files:** Modify `internal/gen/gen.go`, `internal/gen/gen_test.go`; test in `internal/gen/house_test.go`.

- [ ] **Step 1: Write the failing test** `TestNoTransferKeys`: across the whole dialplan, for every `Dial(` line, its options (after the second comma, with every `b(…)` and `U(…)` removed) contain none of `t T k K`. Render Sample once as is and once with `FollowMe.Mode = "together"`. Also assert that the trunk line is `Dial(PJSIP/${NUM}@trunk-<id>,,${SIPDECK_DIALOPTS})`.
- [ ] **Step 2:** Run `$S/build.sh "go test ./internal/gen/ -run TestNoTransferKeys"`. Expected: FAIL.
- [ ] **Step 3:** Remove those letters from all five `Dial` lines in `gen.go` that have them, keeping `b(sipdeck-doorpic^s^1)`. Update the strings in `TestRenderSample` to match.
- [ ] **Step 4:** Run `$S/build.sh "go test ./internal/gen/"`. Expected: `ok`.

### Task 3: Ring groups respect do not disturb

**Files:** Modify `internal/gen/gen.go` (the ring group loop); test in `internal/gen/house_test.go`.

- [ ] **Step 1: Write the failing test** `TestRingGroupSkipsDND`. For group 600 the context contains, in this order:

```
exten => s,1,Set(RG=)
 same => n,Set(RC=${PJSIP_DIAL_CONTACTS(100)})
 same => n,GotoIf($["${RC}" = "" | "${DB(SIPDECK_DND/100)}" = "1"]?skip1)
 same => n,Set(RG=${RG}&${RC})
 same => n(skip1),NoOp()
 ... the same for 101 with skip2 ...
 same => n,GotoIf($["${RG}" = ""]?next)
 same => n,Dial(${RG:1},20,b(sipdeck-doorpic^s^1))
 same => n(next),NoOp()
 same => n,Answer()
 same => n,VoiceMail(100@sipdeck,u)
```

- [ ] **Step 2:** Run the gen tests. Expected: FAIL.
- [ ] **Step 3:** Render exactly that. A phone that isn't connected has an empty `RC`, so it is left out too.
- [ ] **Step 4:** Rerun. Expected: `ok`.

### Task 4: Call park

**Files:** Modify `internal/store/{models,store,validate}.go`, `internal/gen/gen.go`, `internal/provision/provision.go`, `web/static/app.js`, `web/static/sw.js`, `test/e2e/phones.js`, `docs/PHONES.md`, `README.md`; create `internal/store/park_test.go`; test in `internal/gen/house_test.go`.

**Interfaces:**
- Produces: feature action `"park"` (built in, code `*70`, name `Park a call`); `store.ParkSpots() []string` returning `"71"` to `"79"`; `(s *State) ParkCode() string`, `""` when off.

- [ ] **Step 1: Write the failing store tests**
  - `TestParkClash`: defaults plus an extension, ring group, menu, page group or star code numbered `75` fails `Validate()` with a message containing `call park`. With the park code disabled it passes.
  - `TestParkArrivesOffWhenTaken`: a state with no park code and an extension `72` gets a park code with `Enabled == false` from `fillDefaults`, and validates. The same when a Home Assistant button uses `*70`. With nothing in the way, `Enabled == true`.
- [ ] **Step 2:** Run `$S/build.sh "go test ./internal/store/"`. Expected: FAIL.
- [ ] **Step 3: Implement.** Add the action to `FeatureActions`, `Defaults()` and `ensureBuiltin`. Give `ensureBuiltin` a helper `numberTaken(st *State, n string) bool` covering every kind of number `Validate` claims. Claim the spots as owner `call park` when `ParkCode() != ""`.
- [ ] **Step 4: Write the failing gen test** `TestPark`:

```
res_parking.conf contains:
  [sipdeck]  context=sipdeck-parked  parkpos=71-79  parkingtime=180
  comebacktoorigin=yes  parkedmusicclass=<r.mohFor(nil)>
  and no parkext line
[sipdeck-features] contains:
  exten => *70,1,Park(sipdeck)
  exten => 71,1,ParkedCall(sipdeck,71)      … to 79
  exten => 71,hint,park:71@sipdeck-parked   … to 79
[sipdeck-local] contains no ParkedCall
With park off, [sipdeck-features] has no Park or ParkedCall, and res_parking.conf still renders.
```

- [ ] **Step 5: Implement.** Add `{"res_parking.conf", "module reload res_parking.so"}` to `gen.Owned`. This is the one file without the `sipdeck_` prefix: Asterisk reads only that name, and the installer has already backed up the original. A call nobody picks up rings the phone that parked it after 3 minutes.
- [ ] **Step 6: Yealink.** When a phone has a `park` key, write `features.call_park.park_mode = 2` (transfer). Test: `TestYealinkPark`. This setting still has to be confirmed on a real T48S.
- [ ] **Step 7: Web page.** Add to `STAR`: `park: (code) => `Parks your call so any phone can take it. Transfer to ${code}, then dial the spot, 71 to 79``. Choosing **Call park** for a button fills in the park code. Add a button **Call park and 3 spots** that adds the park key and busy lights 71, 72 and 73 labelled `Parked 1` to `Parked 3`; hide it when park is off. `keysField` needs `featurecodes` in its pages' lookups. Raise the service worker cache from `v21` to `v22`.
- [ ] **Step 8:** Add to `test/e2e/phones.js`: pressing **Call park and 3 spots** and saving stores those four keys. Update `docs/PHONES.md` and the README.
- [ ] **Step 9:** Run `$S/build.sh "go test ./..."`, then `$S/build.sh && $S/rt.sh phones`. Expected: all `ok`, and no failed checks.

### Task 5: 911

**Files:** Create `internal/emergency/emergency.go`, `internal/emergency/emergency_test.go`; modify `internal/store/models.go`, `internal/screen/screen.go`, `internal/health/health.go`, `cmd/sipdeck/main.go`, `web/static/people.js`, `docs/HEALTH.md`; tests beside each package.

**Interfaces:**
- Produces:
  - `State.EmergencyUntil *time.Time` (`json:"emergency_until,omitempty"`)
  - `screen.Decide(st *store.State, num string, now time.Time) Decision`
  - `(m *health.Monitor) Raise(ctx context.Context, a health.Alert)`: sends and records a one-off alert
  - `emergency.Watcher{Store *store.Store; Raise func(context.Context, health.Alert); Loc *time.Location; Now func() time.Time; Log *slog.Logger}` with `OnAMI(m ami.Message)`

**Why manager events:** an extra step in the dialplan could delay a 911 call if SipDeck hung. SipDeck already receives these events, so no new Asterisk permission is needed.

- [ ] **Step 1: Write the failing screen test** `TestDecideAfter911`, using the state from `TestDecide` with `EmergencyUntil` an hour ahead: the blocked prefix, the withheld caller and the unknown caller all return action `ok`, verdict `emergency`, empty `EntryID`. Mom stays `contact`. One second after `EmergencyUntil`, the old results return.
- [ ] **Step 2: Write the failing watcher tests.** Extension 201 is named Office.
  - `Newchannel` with `Channel: PJSIP/201-0000000a`, `Context: sipdeck-internal`, `Exten: 911` sets `EmergencyUntil` to now + 2 hours and raises one alert: level `Bad`, title `911 was dialed from Office`, detail `Office (201) dialed 911 at 3:04 PM. Until 5:04 PM, outside calls skip spam screening so 911 can call back.`
  - `933`: level `Warn`, title `911 test from Office`, detail the same with `933, the 911 address check,` in place of `911`; the window opens too.
  - `DialBegin` with the same `Linkedid`, `DialString: 911@trunk-x` raises nothing more. Alone (a dialing prefix was stripped), it raises the alert.
  - The `Newchannel` alone is enough, with no `DialBegin` after it.
  - Ignored: `Context: sipdeck-from-trunk`, `Exten: 9110`, and a channel that isn't one of the extensions.
  - A 933 never shortens a window that is already open.
- [ ] **Step 3: Write the failing health test** `TestRaise`: `Raise` calls `Notify` once and adds to the history. A new Monitor on the same file then runs `Tick` and sends no "is OK again" alert.
- [ ] **Step 4:** Run `$S/build.sh "go test ./internal/screen/ ./internal/emergency/ ./internal/health/"`. Expected: FAIL.
- [ ] **Step 5: Implement.** The alert's `Check` is `emergency-<unix time>`, so a second call doesn't replace the first on people's phones. Leave `Alert.Test` false, since that would change the title. Forget a `Linkedid` after 10 minutes. `OnAMI` must return at once: save and send in a goroutine. Alerts obey the house's alert settings; a 933 is sent even when warnings are off, because someone is testing.
- [ ] **Step 6: Wire it** in `main.go` after `monitor` is made. Add `emergency: ['After a 911 call', 'ok']` to `VERDICTS` in `people.js`. Describe both in `docs/HEALTH.md`.
- [ ] **Step 7:** Run `$S/build.sh "go vet ./... && go test ./..."`. Expected: all `ok`.

### Task 6: New people, and updated boxes

**Files:** Modify `internal/web/api.go` (`handleAdopt`), `internal/web/wizard.go` (`handleWizardPeople`), `internal/pbx/pbx.go`, `cmd/sipdeck/main.go`, `test/e2e/wizard.js`, `test/e2e/phones.js`; create `internal/pbx/stale_test.go`.

**Interfaces:**
- Produces: `newExtension(number, name string) store.Extension` in `internal/web/api.go`, used by both handlers: random secret and PIN, `g722` and `ulaw`, voicemail on, `Outbound: true`, `PickupGroup: 1`, `MaxContacts: 3`; `(p *PBX) MarkStale() error`.

- [ ] **Step 1: Write the failing tests**
  - `TestNewExtension` in `internal/web/setup_test.go` checks each value above.
  - `wizard.js`: people added there have `pickup_group === 1`. `phones.js`: a phone added as "Someone new" gets an extension with `outbound === true` and `pickup_group === 1`.
  - `TestMarkStale`: after an Apply, with `sipdeck_extensions.conf` then changed on disk, `MarkStale` sets `Dirty`. With matching files it doesn't. On a box that has never been applied it does nothing.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3: Implement.** Call `MarkStale` once at startup. It never applies anything by itself. People who already exist are not changed, because pickup group 0 can be a choice.
- [ ] **Step 4:** Run `$S/build.sh "go test ./..."`, then `$S/build.sh && $S/rt.sh wizard phones people`. Expected: all pass.

### Task 7: Prove it with a real Asterisk

**Files:** Create `test/sip/house.py`, `test/sip/house.sh`; modify `docs/TESTING.md`, `docs/ROADMAP.md`.

**Interfaces:** `house.sh` builds an image tagged `sipdeck:live`, runs it as `sipdeck-live` on its own Docker network with no published ports or named volumes, sets it up through the web API, runs `house.py` in a container beside it, and removes only what it made. `house.py` uses only the Python standard library: three phones (201, 202, 203) and one carrier, over UDP with digest sign-in. It prints `ok` or `FAIL` for each check and exits 1 if any failed.

- [ ] **Step 1: Write the checks**
  1. 203 subscribes to 201's busy light and is told `early` when it rings, `confirmed` when answered, `terminated` after.
  2. 202 rings; 203 dials `*8202` and is talking to the caller. Again with `**202`. With 201 and 202 both ringing from different callers, `*8202` gets 202's caller.
  3. On an outside call, 201 sends `#` as an RFC 4733 tone. The carrier receives it and the call stays up for 5 seconds.
  4. Ring group of 201 and 202 with 202 on `*76`: only 201 rings. Both on `*76`: the next step runs within 2 seconds. With 202 unregistered: 201 rings.
  5. 201 transfers (REFER) its caller to `*70`; the light for 71 comes on; 203 dials 71, has the caller, and the light goes off.
  6. 201 dials 911: the carrier gets it, the alert history names the room, and a blocked number then rings through. The same for 933. **The carrier is simulated; no call leaves the Docker network.**
  7. The web API's Transfer still moves a live call.
  8. `*80201` still reaches 201 as an intercom call.
- [ ] **Step 2:** Run `test/sip/house.sh`. Expected: every check `ok`. Fix a failure in the task that owns it, with a unit test.
- [ ] **Step 3: Full run.** `go vet`, `gofmt -l cmd internal` (prints nothing), `go test ./...`, and the house, people, calls, phones, callflow, wizard and health browser suites. On this Mac, health has two known failures ("and an e-mail", "system facts"); any other failure is new.
- [ ] **Step 4:** Record the results in `docs/TESTING.md` as tested with **simulated phones**, and list what still needs a real phone: the lights, pickup button and park button on the T48S and GXP2170. Mark call parking in `docs/ROADMAP.md` as done except for that.
