# AI Assistants as Extensions Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** An AI on a SIP address becomes an extension with a number (for example 301), usable anywhere a person is. ThunderPhone agents can be added from a list once the account is connected.

**Architecture:**
- A new `Assistant` collection shares the extension number space. Each assistant owns one hidden AI line (`Trunk`, kind `ai`) that holds its SIP address and sign-in.
- Calling an assistant runs a context `sipdeck-assistant-<id>`, which does three things:
  - guards "Phones only";
  - skips the AI for outside callers during the 911 window;
  - dials the AI for 10 seconds, then runs the assistant's "If it can't answer" step.
- The AI hands callers back by in-dialog REFER into its line's `sipdeck-ai-<trunk>` context. That context lists only the assistant's tick list.
- A ThunderPhone client makes each agent's SIP endpoint and keeps its transfer list in step.

**Tech Stack:** Go, generated Asterisk 20 config (AMI and AGI), vanilla ES modules in `web/static`.

**Spec:** `docs/superpowers/specs/2026-12-11-roadmap-design.md` 1c, with Part 6 of `2026-12-10-phone-setup-design.md` for the ThunderPhone rules.

## Global Constraints

- **Way of working (agreed):** build it to work, with one review at the end of the plan. New tests only for the safety items marked **(safety test)**. Everything else is proven in the large test. `go build`, `go vet`, `gofmt -l` and the existing `go test ./...` must pass after every task.
- **No assistants, no change:** every generated file must stay byte-identical; the golden tests must pass unchanged.
- **10 seconds** for the AI to answer. No answer, a refusal or no connection all run the assistant's "If it can't answer" step.
- **The 911 window:** for 2 hours after a 911 call (`State.EmergencyUntil`), callers without `SIPDECK_EXT` skip the AI and go straight to that step. House phones still reach the AI. If the AGI can't be reached, outside callers skip the AI.
- **Who an assistant can reach:** only the extensions, ring groups and assistants it ticks, each by exact number. It can never reach outside numbers, 911/933 or star codes.
- **Phones only:** an assistant marked "Phones only" answers only calls that have `SIPDECK_EXT` (a house phone's own channel, including one handed over by another AI). Every other caller gets `Congestion(5)`.
- **ThunderPhone lines:** host `sip.thunderphone.com`, port 5061, `tls`, digest, codecs `g722` then `ulaw`, no registration. The dialed number goes as `X-Original-To` when known.
- **ThunderPhone account:** SipDeck creates only an endpoint named `SipDeck` for each agent. It changes only that endpoint and the transfer entries whose number is `sip:<digits>@sipdeck.home.arpa`. It never deploys an agent with `has_draft: true`. It never changes the prompt or voice, and never buys anything.
- **Secrets:** the ThunderPhone API key is shown as `Mask` and kept when `Mask` comes back. It is hidden in version diffs, kept only in encrypted backups, and never logged or audited.
- **Billing copy:** "ThunderPhone charges for the AI's minutes on your ThunderPhone account, about 2 to 5 cents a minute."
- **No house values:** example names and numbers only.

## Review Focus

1. **The transfer list falls out of step.** When a person is renamed, renumbered or removed, ThunderPhone's list must follow. A refused transfer ends ThunderPhone's call. Sync runs after every save (Task 3).
2. **The agent has unpublished edits.** Sync must not deploy them. It says so and changes nothing **(safety test)**.
3. **An outside caller tries to reach a "Phones only" assistant.** Every path must refuse it: an incoming rule, a menu's direct dial, a time rule, or a REFER from another AI **(safety test)**. Validate also refuses rules and menus that point at one.
4. **An assistant or its line is deleted while a rule, menu, group or other assistant still points at it.** Deletion is refused, naming the user, like Part 2's mailboxes. An unknown ID in a tick list is ignored.
5. **The caller's number is withheld, or the dialed number is unknown.** The call still goes through and the header is skipped.

---

### Task 1: Assistants in state, rules and API

**Files:**
- Modify: `internal/store/models.go`, `internal/store/validate.go`, `internal/web/api.go`
- Create: `internal/store/assistant.go`, `internal/store/assistant_test.go`

**Interfaces:**
- Produces:

```go
type Assistant struct {
	ID         string   `json:"id"`
	Number     string   `json:"number"`
	Name       string   `json:"name"`
	Provider   string   `json:"provider"`            // "thunderphone" | "sip"
	TrunkID    string   `json:"trunk_id"`            // its own AI line
	Agent      string   `json:"agent"`               // SIP user to dial, e.g. agent-12-jhxmginwjx
	AgentID    int      `json:"agent_id,omitempty"`  // ThunderPhone agent
	EndpointID int      `json:"endpoint_id,omitempty"`
	PhonesOnly bool     `json:"phones_only,omitempty"`
	Reach      []string `json:"reach,omitempty"`     // extension, ring group or assistant IDs
	Then       *Dest    `json:"then,omitempty"`      // if it can't answer; nil = hang up
}
```

  - `State.Assistants []Assistant` (`json:"assistants,omitempty"`).
  - `State.ThunderPhone ThunderPhoneAccount` (`json:"thunderphone,omitempty"`), where `type ThunderPhoneAccount struct { APIKey string `json:"api_key,omitempty"` }`.
  - `Trunk.AssistantID string` (`json:"assistant_id,omitempty"`): set on an assistant's own line.
  - `"assistant"` is added to `DestTypes`; `Dest.Target` is the assistant ID.
  - `const TransferHost = "sipdeck.home.arpa"`.
  - `func (st *State) Assistant(id string) *Assistant`.
- CRUD `/api/assistants`.
  - `prepare` makes or updates the assistant's line:
    - kind `ai`, name `<assistant name> (AI)`, `CallHouse:true`, `AssistantID` set, `Enabled:true`;
    - host, port, transport, user name and password from the request fields `sip_uri`, `username` and `password`;
    - for `provider:"thunderphone"`, the ThunderPhone defaults above.
  - Deleting an assistant deletes its line.
  - `present` adds `sip_uri` built from line and agent, and masks the password.
- `GET`/`PUT /api/thunderphone`: `{api_key}`, with Mask rules.

- [ ] **Step 1: Write the safety tests.** `TestAssistantValidation` in `internal/store/assistant_test.go`, table-driven from a valid state: extension 201, ring group 700, and assistant 301 whose line is `ai1`. Each row asserts that `Validate` returns an error containing the given text:
  - Assistant number 201 (taken) → `already used`.
  - Assistant number 911 → the Part 2 `RefuseEmergencyNumber` message.
  - `Agent:"bad agent"` → `agent address`; it must match `^[A-Za-z0-9._+-]{1,64}$`.
  - `TrunkID` missing → `has no line`.
  - An incoming rule `Dest{Type:"assistant",Target:<phones-only id>}` → `"<rule> sends outside callers to <name> (<number>), which answers house phones only. Pick another place for them, or turn off "Phones only"."`. The same holds for a menu option and a time rule.
  - Removing an assistant that an incoming rule, menu, ring-group failover, star code or another assistant's `Then` uses → the Part 2 style "missing or about to be removed" message, naming the user.
  - `Reach:["nope"]` → valid.
- [ ] **Step 2: Run them and see them fail.** Run `$S/build.sh "go test ./internal/store/ -run Assistant"`.
- [ ] **Step 3: Implement** the types, Validate rules, the numbers-in-use check (add assistants wherever extension and group numbers are gathered, including `nextFreeNumber`), and the CRUD. A blank or `Mask` password keeps the old one.
- [ ] **Step 4: Run it.** Run `go test ./...`, `go vet ./...` and `gofmt -l cmd internal`. Expected: PASS, and the goldens are unchanged.
- [ ] **Step 5: Commit.** `git commit -m "AI assistants: state, rules and API"`

### Task 2: Calls to and from an assistant

**Files:**
- Modify: `internal/gen/gen.go`, `internal/screen/screen.go`, `cmd/sipdeck/main.go` (AGI case `ai-first`)
- Create: `internal/gen/assistant_test.go`

**Interfaces:**
- Consumes: Task 1 types.
- Produces:
  - the contexts `sipdeck-assistant-<id>` and `sipdeck-aihdr`;
  - the AGI `ai-first`, which sets `SIPDECK_AIFIRST=go|house`, with the pure helper `screen.AIFirst(st *store.State, now time.Time) string` (`house` while the window is open);
  - `UserEvent(SipDeckAIMissed,Assistant: <id>,Status: ${DIALSTATUS})`.

Rendered shape:

```
; sipdeck-local
exten => 301,1,Goto(sipdeck-assistant-<id>,s,1)

[sipdeck-assistant-<id>]
; Receptionist (301)
exten => s,1,GotoIf($["${SIPDECK_EXT}" != ""]?ai)
 same => n,Congestion(5)                                   ; only when PhonesOnly
 same => n,AGI(<agi>/ai-first)
 same => n,GotoIf($["${SIPDECK_AIFIRST}" != "go"]?then)
 same => n(ai),Dial(PJSIP/<agent>@<TrunkName(trunk)>,10,b(sipdeck-aihdr^s^1(${SIPDECK_DID})))
 same => n,GotoIf($["${DIALSTATUS}" = "ANSWER"]?done)
 same => n,UserEvent(SipDeckAIMissed,Assistant: <id>,Status: ${DIALSTATUS})
 same => n(then),<Then dest lines, or Hangup()>
 same => n(done),Hangup()

[sipdeck-aihdr]
exten => s,1,ExecIf($["${ARG1}" != ""]?Set(PJSIP_HEADER(add,X-Original-To)=${ARG1}))
 same => n,Return()
```

- `dest()` case `"assistant"`: an incoming rule whose dest is an assistant first does `Set(SIPDECK_DID=${EXTEN})` on DID forms (not on the `s` catch), then `Goto(sipdeck-assistant-<id>,s,1)`.
- `aiContexts`: for a line with `AssistantID`, list only the assistant's `Reach`. Extensions go to `sipdeck-dial-ext`, groups to `Set(SIPDECK_AI=1)` and `Goto`, assistants to `Goto(sipdeck-assistant-<id>,s,1)`. Lines without `AssistantID` keep Part 2's output exactly.
- AI assistants are left out of ring-group members, pickup groups, busy-light hints and page groups. Ruling: an AI in a ring group would answer first every time; use the assistant's own "If it can't answer" step instead.

- [ ] **Step 1: Write the safety tests** in `internal/gen/assistant_test.go`:
  - `TestAssistantRender`: the lines above appear in order for a non-phones-only assistant. There is no `Congestion` line and no `PhonesOnly` comment line.
  - `TestAssistantPhonesOnly`: the `Congestion(5)` line is present, right after the `SIPDECK_EXT` check.
  - `TestAssistantReachOnly`: with `Reach:[e201]`, the `sipdeck-ai-<trunk>` context has 201 and nothing else. In particular it has no `_` pattern, `include`, 911, 933 or `*`.
  - `TestAssistantDIDHeader`: a DID rule to the assistant sets `SIPDECK_DID` on the `+` and bare forms but not on `s`.
  - `TestAIFirstDecision`: the window open gives `house`, past or none gives `go`.
- [ ] **Step 2: Run them and see them fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./...` (goldens unchanged), `go vet ./...` and `gofmt -l`.
- [ ] **Step 5: Commit.** `git commit -m "Ring AI assistants by number, with phones-only, 911 skip and a backup step"`

### Task 3: ThunderPhone account, agents and transfer sync

**Files:**
- Create: `internal/thunderphone/client.go`, `internal/thunderphone/sync.go`, `internal/thunderphone/sync_test.go`, `internal/web/assistants.go`
- Modify: `internal/web/server.go`, `internal/pbx/pbx.go`

**Interfaces:**
- Produces in package `thunderphone`:
  - `Client{BaseURL, Key string; HTTP *http.Client}`. `BaseURL` defaults to `https://api.thunderphone.com/v1`, or `SIPDECK_THUNDERPHONE_URL` when set. Every request sends `Authorization: Bearer <Key>`.
  - `Agents(ctx) ([]Agent, error)` → `GET /agents`.
  - `Agent(ctx, id) (Agent, error)` → `GET /agents/{id}`. `Agent{ID int; Name string; HasDraft bool; UpdatedAt string; Transfers []json.RawMessage}`, with JSON fields `id`, `name`, `has_draft`, `updated_at` and `transfer_destinations`.
  - `Endpoints(ctx) ([]Endpoint, error)`, `CreateEndpoint(ctx, agentID) (Endpoint, error)` (name `SipDeck`), `RotatePassword(ctx, id) (Endpoint, error)`. `Endpoint{ID int; Name, SIPURI, Username, Password string; AgentID int}`, with JSON fields `id`, `name`, `sip_uri`, `username`, `password` and `agent_id`.
  - `SetTransfers(ctx, a Agent, list []json.RawMessage) error` → `PATCH /agents/{id}` with `{"transfer_destinations":…,"if_updated_at":a.UpdatedAt}`, then `POST /agents/{id}/deploy` with `{"updated_at":<from PATCH>}`.
  - `Setup(ctx, c, agentID) (Endpoint, error)`: reuse the agent's endpoint named `SipDeck` and rotate its password; otherwise create one.
  - `Want(st, a *store.Assistant) []Transfer` with `Transfer{Name, Number string}`: one per ticked item that exists, named after it (blank → `Extension 201`), number `sip:<number>@sipdeck.home.arpa`, sorted by number.
  - `Sync(ctx, c, agentID, want) (changed bool, err error)`:
    - Keep every entry whose number isn't `sip:<digits>@sipdeck.home.arpa`, byte for byte.
    - A wanted name that clashes with a kept one gets " (SipDeck)" added.
    - No write when the list is unchanged.
    - `ErrDraft` when `has_draft`.
- Produces in `pbx`: `CheckAssistant(ctx, trunkID, agent string) (answered bool, reason string, err error)`. It does a synchronous Originate of `PJSIP/<agent>@<TrunkName>` with Application `Wait`, Data `3`, Timeout 15000 and CallerID `"SipDeck check" <0>`. The reason codes map 3 → "no answer", 5 → "busy", 8 → "couldn't reach it", and anything else → "it refused the call".
- Web routes (admin, audited with the noun "AI assistant", never the key):
  - `GET /api/thunderphone/agents` → `[{id, name}]`.
  - `POST /api/assistants/thunderphone {agent_id, number, name, reach, phones_only, then}` runs `Setup`, then creates the assistant with that endpoint, then syncs.
  - `POST /api/assistants/{id}/check` → `{answered, reason}`.
  - `POST /api/assistants/{id}/sync`.
  - `GET /api/assistants` adds per item `sync:{ok, message, at}` and `addresses:[{name, address}]`.
- Sync runs after every successful save of extensions, ring groups, assistants or trunks, for every ThunderPhone assistant. It uses one background worker with a 1-slot queue and a 30 s timeout, and never blocks a save. Messages:
  - `ErrDraft` → "Your agent has changes that aren't published. Publish or discard them in ThunderPhone, then press Update."
  - other errors → "Couldn't update ThunderPhone: <short reason>. Calls still work. Press Update to try again."

- [ ] **Step 1: Write the safety tests** in `internal/thunderphone/sync_test.go`, against `httptest`:
  - `TestSyncRefusesDraft`: no PATCH, no deploy.
  - `TestSyncKeepsOtherEntries`: an entry `{"name":"Cell","number":"+14155552671","warm_only":true}` is sent back byte for byte, and an old managed entry is dropped.
  - `TestSyncNoChangeNoWrite`.
  - `TestSetupReusesSipDeckEndpoint`: only endpoint 7, named `SipDeck`, is rotated. Endpoint 8, "Main PBX", is untouched.
  - `TestKeyNeverLogged`, in `internal/web`: after a connect and a sync, the key text is absent from the audit log and the captured slog output.
- [ ] **Step 2: Run them and see them fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./...`, `go vet ./...` and `gofmt -l`.
- [ ] **Step 5: Commit.** `git commit -m "ThunderPhone: connect the account, add agents as assistants, keep transfer lists in step"`

### Task 4: Screens

**Files:**
- Create: `web/static/assistants.js`
- Modify:
  - `web/static/people.js`: the People & rooms list shows assistants with "AI · ThunderPhone" or "AI", their number and "If it can't answer: …".
  - `web/static/app.js`: the route, the search index, and a ThunderPhone card under Connections (the Phone lines page until part 5 adds Connections). Assistants' own lines are hidden from the Phone lines list.
  - `web/static/flow.js`: the destination picker offers assistants, and the map draws them.
  - `web/static/sw.js`: bump the version and add the new file.
  - `web/static/calls.js`: the Overview line "The AI couldn't answer N calls today. The house answered instead."
  - `internal/calls/history.go`: `Record.AIMissed` from the `SipDeckAIMissed` UserEvent, matched by Uniqueid. The map is bounded at 200 entries and 10 minutes. Add `Stats.AIMissed`.
  - `README.md`: an AI assistants row.

**Interfaces:**
- Consumes: Task 1 and Task 3 routes.

What the person sees:

```
Add AI assistant
  (x) ThunderPhone   [Receptionist v]    (lists your agents; "Connect ThunderPhone" first if no key)
  ( ) Another AI     SIP address [            ]  User name [      ]  Password [      ]
  Number [301]   Name [Receptionist]
  [ ] Phones only   Only house phones can call it.
  Who can it put callers through to?   [x] Office 201  [x] Kitchen 202  [x] Everyone 700  [ ] House control 302
  If it can't answer  [Ring everyone, then voicemail v]
  ThunderPhone charges for the AI's minutes on your ThunderPhone account, about 2 to 5 cents a minute.
                                                          [Add assistant]   [Ring it to check]
```

- Number suggestions start at 301, using the next free number.
- "Who can it put callers through to" starts with every person and group ticked, and no assistants.
- "If it can't answer" defaults to the first incoming rule's destination, or else "Hang up".
- Once saved, the card shows the sync line: "Transfer list up to date", or the message, with **Update**.
- For "Another AI", the card instead lists "Add these to your AI's transfer numbers:" with each name and `sip:201@sipdeck.home.arpa`. After a people change it warns: "People or groups changed. Update your AI's transfer numbers to match, or callers put through to an old number will be cut off."
- No text says "trunk" or "REFER".

- [ ] **Step 1: Build the screens** with `h()` and the `ui.js` form helpers, under the strict CSP (no inline handlers).
- [ ] **Step 2: Smoke check.** Run `$S/build.sh` and `$S/up.sh`. In the browser pane, add an "Another AI" assistant on 301, check that it shows under People & rooms, pick it as an incoming rule's destination, and see it on the map.
- [ ] **Step 3: Run the existing suites** that touch these pages: `$S/rt.sh people callflow calls`. Expected: they pass as before.
- [ ] **Step 4: Commit.** `git commit -m "AI assistant screens"`

### Task 5: Review and hand back

- [ ] **Step 1:** One review of the whole plan's diff, on the most capable model. It covers the Global Constraints, the Review Focus list, and anything that could let an outside caller ring the house, reach a phones-only assistant, or spend money.
- [ ] **Step 2:** One fix round, then one re-review of the fixes.
- [ ] **Step 3:** Write the live checks for the large test (part 9) into `docs/TESTING.md` as a to-do list:
  - the AI answers and hands over;
  - no answer within 10 s;
  - a refusal;
  - unreachable;
  - a blocked caller never reaches the AI;
  - the 911 skip;
  - a phones-only assistant refused from outside and reached from a phone;
  - a REFER to an unticked number refused.
- [ ] **Step 4:** Copy the work into `~/Sip` as uncommitted changes, as with Parts 1 and 2.
