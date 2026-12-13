# Telnyx Sign-in and Phone Lines Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Anyone setting up SipDeck can connect their own Telnyx number by pressing **Sign in with Telnyx** (or pasting their own API key), choosing a number, and letting SipDeck make the line. People with another phone company can fill in a short form instead.

**Architecture:** A new `internal/telnyxline` package holds the OAuth sign-in (each box registers its own public OAuth client with Telnyx, PKCE, no shared secret), a small voice/numbers client against a base URL tests can replace, and an in-memory sign-in holder that nothing writes to disk. `internal/web/telnyxline.go` adds the routes. The setup wizard's line step and the Connections page's Phone lines section both use one shared front-end module, `web/static/telnyxline.js`.

**Tech Stack:** Go stdlib (`crypto/sha256`, `crypto/rand`, `net/http`), vanilla ES modules in `web/static`.

**Spec:** `docs/superpowers/specs/2026-12-10-phone-setup-design.md`, "Part 5: Connecting a phone line". It changes in one place: Telnyx offers no "enter a six-digit code" sign-in. Its discovery file (`https://api.telnyx.com/.well-known/oauth-authorization-server`) lists the authorization-code flow with PKCE, public clients (`token_endpoint_auth_method: none`) and dynamic client registration. On 2026-12-12 Telnyx accepted redirect addresses that are `https://` (including a private IP such as `https://192.168.1.50:8443/...`) or `http://` on loopback. It refused plain `http://` on a home address or a `.local` name. SipDeck's admin page is HTTPS by default, so the sign-in returns to the same address the person is using. The user decided the sign-in is tried for real as part of the large test, not beforehand.

## Global Constraints

- **Generic product:** every person brings their own Telnyx account. SipDeck ships with no API key, no OAuth client id, no secret. Each box registers its own OAuth client (`client_name: "SipDeck"`) the first time it needs one for a given return address. No house-specific values in code or docs; tests use 555 numbers and `example.invalid`.
- **Scopes requested:** exactly `voice.read voice.write numbers.read numbers.write`.
- **The sign-in is kept in memory only.** This covers the access token, the refresh token and a pasted API key. It is bound to the admin session that started it and forgotten when that session signs out, when the person presses **Sign out of Telnyx**, or one hour after sign-in, whichever comes first. It is never written to `state.json`, backups, logs, the activity log, error text or URLs. A best-effort revoke goes to `/v2/oauth/revoke` when an OAuth sign-in is forgotten. The registered OAuth client id is public and may be stored.
- **What SipDeck may change in Telnyx, and nothing else:**
  - create one credential connection;
  - update only a connection whose id SipDeck saved as its own;
  - change one number's `connection_id` (connect, move, move back).
  It never buys, releases or deletes numbers. It never edits other connections, 911 addresses, billing or messaging. The client type exposes only these write methods.
- **Before any change, SipDeck says exactly what it will create or change** and waits for a press. A number already used by another connection is **not** moved when the line is made. It moves only on **Move my number to SipDeck**, and **Move it back** restores the saved previous connection. A number with no connection may be connected straight away, after asking.
- **Retry reuses.** If a step fails partway, the answer lists what was made. Trying again reuses the connection SipDeck saved, instead of making another.
- **Calls never depend on the sign-in.** The line uses its own user name (`sipdeck` plus 10 random lowercase letters and digits; Telnyx allows 4 to 32 alphanumeric characters) and a random 32-character alphanumeric password (Telnyx allows 8 to 128), stored like any trunk secret (masked with `Mask`).
- **The return address** is built from the request the person made:
  - `https://` + `r.Host` + `/api/telnyx/callback` when SipDeck serves HTTPS itself;
  - in proxy mode (`Cfg.DisableTLS`), the scheme comes from `X-Forwarded-Proto`;
  - plain `http://` is allowed only when the host is loopback.

  If the address can't be used, **Sign in with Telnyx** is replaced by: "To sign in with Telnyx, open SipDeck by its https address. Or use an API key instead."
- **The callback can't rely on the session cookie** (it is `SameSite=Strict`, so it isn't sent when Telnyx redirects back). `GET /api/telnyx/callback` is the only unauthenticated route added:
  - it matches the single-use `state` to a pending sign-in that is under 10 minutes old;
  - it exchanges the code with that sign-in's PKCE verifier;
  - it stores the result under the admin session id saved when the sign-in started;
  - it answers `303` to `/#/<return>?telnyx=ok`, or `?telnyx=error&why=<short-code>`, where `<return>` is `wizard` or `trunks`.

  Nothing secret goes in any URL. Tunnel traffic is already refused on the admin server by `netguard.FromTunnel`.
- **911:** each number shows "911 address: set" or "911 address: missing", from `emergency_enabled` and `emergency_address_id`. A missing address links to `https://portal.telnyx.com/#/app/numbers/my-numbers`. With no line at all, the wizard says plainly that 911 won't work.
- **Activity log:**
  - signed in with Telnyx (by sign-in or by key);
  - signed out;
  - created connection "<name>";
  - connected, moved or moved back +1 555…;
  - names and numbers only, never tokens or passwords.
- The Telnyx base URL comes from `Cfg.TelnyxURL` (already exists, tests only), used for both `api.telnyx.com/v2/...` calls and the authorize page URL.
- **Tests only for harm areas:** security (the sign-in leaking or being taken over), a number moved to the wrong place, editing something that isn't SipDeck's. The tests never contact real addresses. Go tests use `httptest`; the browser suite uses a fake Telnyx on `SIPDECK_TELNYX_URL`.
- Wording follows `docs/DESIGN.md` 4b: plain words, sentence case, buttons say what they do.

## Review Focus

1. **A forged, replayed or stale callback** must not store a sign-in. This covers:
   - an unknown `state`, a reused `state`, or one more than 10 minutes old;
   - a Telnyx `error=` reply.

   A sign-in finished by one admin session must never show up in another session. Test in Task 1.
2. **The token leaking.** After sign-in, key use, a failed request and a backup, the token and key appear nowhere in `state.json`, the backup archive, the log output or error messages. Test in Task 1.
3. **Moving the wrong number, or not undoing it.**
   - **Move it back** restores exactly the saved previous `connection_id`.
   - A move without a sign-in is refused with 401 and the message "Sign in with Telnyx again to move your number".
   - A number SipDeck didn't connect can't be "moved back".

   Test in Task 2.
4. **A second try making a second connection.** Creating the line twice (after a failure following the connection's creation) makes one connection. If SipDeck's saved connection id no longer exists at Telnyx, a new one is made, named "SipDeck". If "SipDeck" is already taken by a connection that isn't ours, the new one is named "SipDeck 2" (then 3…). Test in Task 2.
5. **A plain-http home address.** `POST /api/telnyx/signin` from `http://192.168.1.50:8080` (not proxy mode) answers 422 with the https message. In proxy mode, `X-Forwarded-Proto: http` on a non-loopback host also refuses. Test in Task 1.

---

### Task 1: Sign-in (OAuth with PKCE, API key, in-memory holder) and routes

**Files:**
- Create: `internal/telnyxline/oauth.go`, `internal/telnyxline/signin.go`, `internal/telnyxline/signin_test.go`
- Create: `internal/web/telnyxline.go`, `internal/web/telnyxline_test.go`
- Modify: `internal/store/models.go` (`Settings.TelnyxOAuthClients map[string]string`: return address → client id), `internal/web/server.go` (register routes; wire the holder), `cmd/sipdeck/main.go` (construct with `cfg.TelnyxURL`)

**Interfaces:**
- Produces:
  - `type Holder struct` with:
    - `Start(sessionID, redirect, clientID, ret string) (authURL string, err error)`;
    - `Finish(ctx, state, code string) (ret string, err error)`;
    - `UseKey(ctx, sessionID, key string) error`, which checks the key with `GET /v2/phone_numbers?page[size]=1`;
    - `Client(sessionID string) (*Client, time.Time, bool)`, which returns the client and when it expires;
    - `Forget(sessionID string)`.
  - `Holder.BaseURL string`, `Holder.Now func() time.Time` (for tests).
  - `Register(ctx, baseURL, redirect string) (clientID string, err error)` calls `POST /v2/oauth/register` with `{client_name:"SipDeck", redirect_uris:[redirect], grant_types:["authorization_code","refresh_token"], response_types:["code"], token_endpoint_auth_method:"none", scope:<scopes>}`.
  - `*Client` is defined in Task 2. Task 1 creates it with a bearer credential and a base URL.
- Routes, all JSON, all `authed` except the callback:
  - `POST /api/telnyx/signin {return:"wizard"|"trunks"}` → `{url}`. The page then sets `location.href = url`.
  - `GET /api/telnyx/callback` (unauthenticated, rules in Global Constraints).
  - `POST /api/telnyx/key {key}` → `{ok}`.
  - `GET /api/telnyx/status` → `{signed_in, by:"signin"|"key", expires_at, can_signin, signin_problem}`.
  - `POST /api/telnyx/signout`.

- [ ] **Step 1: Write the failing tests.** Use an `httptest` fake Telnyx that implements register, authorize (redirects to `redirect_uri?code=c1&state=<state>`), token (checks the PKCE `code_verifier` against the `S256` challenge) and revoke.
  - `TestCallbackStateSingleUse`: the first `Finish` works; a second with the same state errors; nothing is stored the second time.
  - `TestCallbackStaleState`: `Now` advanced 11 minutes → error.
  - `TestCallbackBoundToSession`: started by session A → `Client("B")` is not ok, `Client("A")` is ok.
  - `TestTelnyxErrorReply`: callback with `error=access_denied` → 303 to `/#/trunks?telnyx=error&why=denied`, nothing stored.
  - `TestSignInExpiresAfterHour`: `Now` +61 minutes → `Client` not ok, and a revoke request was sent.
  - `TestTokenNeverPersisted`: after sign-in and `UseKey`, run a full save plus a backup archive. Then grep `state.json`, the archive bytes and a captured `slog` buffer for the token and key strings: none found.
  - `TestSigninRefusesPlainHTTP`: `POST /api/telnyx/signin` with Host `192.168.1.50:8080` on a server in plain-HTTP proxy mode with `X-Forwarded-Proto: http` → 422 with the https message. Host `127.0.0.1:8080` → 200.
  - `TestOAuthClientReused`: two sign-ins with the same return address register once. If Telnyx then answers the authorize step with 404 "client not found", the next `signin` registers again.
- [ ] **Step 2:** Run `go test ./internal/telnyxline/ ./internal/web/ -run 'Callback|SignIn|Token|Signin|OAuthClient|TelnyxError'` and confirm it fails.
- [ ] **Step 3: Implement.**
  - Pending sign-ins live in a map keyed by state. Cap them at 5 per session, oldest dropped. Sweep anything older than 10 minutes on each call.
  - The PKCE verifier is 64 random URL-safe characters.
  - Exchange the token with a form POST to `/v2/oauth/token` (`grant_type=authorization_code, code, redirect_uri, client_id, code_verifier`).
  - The expiry is the sooner of one hour from sign-in and the token's own expiry. Refresh it with `grant_type=refresh_token` while the hour lasts.
  - Hook `Forget` into the admin session's sign-out and expiry, using the existing session store's hook or a check on each `Client` call.
  - Error text passes through a scrub that replaces the token and key.
- [ ] **Step 4:** Run the same tests and confirm they pass. Then run `go vet ./... && gofmt -l .` (no output) and `go test ./...`.
- [ ] **Step 5:** Commit: "Add Telnyx sign-in: per-box OAuth client, PKCE, in-memory only".

### Task 2: Telnyx client, making the line, moving the number

**Files:**
- Create: `internal/telnyxline/client.go`, `internal/telnyxline/line.go`, `internal/telnyxline/line_test.go`
- Modify: `internal/store/models.go`
  - `Trunk.TelnyxConnectionID string`: the connection SipDeck made;
  - `Trunk.TelnyxNumberID string`, `Trunk.TelnyxNumber string`: E.164;
  - `Trunk.TelnyxPrevConnectionID string`: set only when SipDeck moved the number;
  - `Trunk.TelnyxMoved bool`.

  None of these are secrets. Rollback and restore treat them like the rest of the trunk.
- Modify: `internal/web/telnyxline.go`, `internal/web/wizard.go` (move the body of `handleWizardLine`'s store update into `addLine(st *store.State, t store.Trunk, ring []string) error`, which both callers use)
- Test: `internal/telnyxline/line_test.go`, `internal/web/telnyxline_test.go`

**Interfaces:**
- Consumes: `Holder.Client(sessionID)` from Task 1.
- Produces, on `*Client`:
  - `Numbers(ctx) ([]Number, error)`, with `Number{ID, E164, ConnectionID, ConnectionName string; EmergencySet bool}`. Paged, `page[size]=250`, at most 4 pages. `EmergencySet` is `emergency_enabled && emergency_address_id != ""`.
  - `Profiles(ctx) ([]Profile, error)`, with `Profile{ID, Name string}`, from `GET /v2/outbound_voice_profiles`.
  - `ConnectionProfile(ctx, connectionID) (string, error)`, which reads `outbound.outbound_voice_profile_id` via `GET /v2/connections/{id}`, falling back to `/v2/credential_connections/{id}`.
  - `ConnectionExists(ctx, id) (bool, error)`.
  - `ConnectionNameTaken(ctx, name) (bool, error)`.
  - `CreateConnection(ctx, name, user, password, profileID) (id string, err error)`, which calls `POST /v2/credential_connections` with `{connection_name, user_name, password, active:true, outbound:{outbound_voice_profile_id}}`.
  - `SetNumberConnection(ctx, numberID, connectionID string) error`, which calls `PATCH /v2/phone_numbers/{id}` `{connection_id}`.

  There are no other write methods.
- Routes (authed; each needs a sign-in, otherwise 401 "Sign in with Telnyx again to …"):
  - `GET /api/telnyx/numbers` → `{numbers:[...{used_by_sipdeck bool}], profiles:[...]}`.
  - `POST /api/telnyx/line {number_id, profile_id, ring?:[ext ids], confirm:true}` → `{made:[strings], trunk_id, moved:false|true}`.
    - The profile choice: use the profile of the number's current connection. If the number has none and there is exactly one profile, use it. If there are several, the request must carry `profile_id`; otherwise 422 with `{need:"profile", profiles}`. If there are none, 422 with "Add an outbound voice profile in Telnyx first" and the link `https://portal.telnyx.com/#/app/outbound-profiles`.
    - Without `confirm`, it answers `{plan:[strings]}`, what it would create or change, and changes nothing.
    - With `ring` (wizard), call `addLine`. Otherwise (Connections), add the trunk. If no route already holds 911, also add the 911/933 and US & Canada outbound routes. Don't touch existing incoming rules.
    - A number with no connection is connected straight away (`moved:true`, `TelnyxPrevConnectionID` stays empty and `TelnyxMoved` true).
  - `POST /api/trunks/{id}/telnyx/move` and `POST /api/trunks/{id}/telnyx/move-back`.
    - Without `confirm`, each answers `{plan}`.
    - Move-back is refused (409) unless `TelnyxMoved` and `TelnyxPrevConnectionID != ""`.
- The trunk made: `Kind:"telnyx", Host:"sip.telnyx.com", Port:5060, Transport:"udp", Register:true, E164:true, Codecs:["ulaw","g722"], CallerIDNum` from the number without `+`, `Name:"Telnyx " + pretty number`.

- [ ] **Step 1: Write the failing tests** against a fake Telnyx that records every request.
  - `TestRetryReusesConnection`: the first `line` call creates the connection, then the store update is made to fail. The second call → exactly one `POST /v2/credential_connections` in total.
  - `TestSavedConnectionGoneMakesNew`: the saved id answers 404 → a new connection is created.
  - `TestNameTakenUsesNextName`: "SipDeck" exists and isn't ours → it creates "SipDeck 2".
  - `TestUsedNumberNotMoved`: a number on another connection → no PATCH; `moved:false`.
  - `TestMoveAndMoveBack`: move PATCHes to ours and saves the previous id; move-back PATCHes exactly the previous id and clears `TelnyxMoved`.
  - `TestMoveBackRefusedWhenNotMoved` → 409.
  - `TestMoveNeedsSignIn` → 401 with the message.
  - `TestPlanChangesNothing`: no `confirm` → zero write requests at the fake.
  - `TestNoForeignWrites`: across all of the above, every PATCH/POST path at the fake is one of: `/v2/credential_connections`, `/v2/phone_numbers/{a number id}`, `/v2/oauth/*`.
- [ ] **Step 2:** Run the tests and confirm they fail.
- [ ] **Step 3: Implement.**
  - Order inside `line`:
    1. find or create the connection;
    2. save the trunk with `TelnyxConnectionID` straight away (so a retry reuses it);
    3. add the routes;
    4. connect an unused number;
    5. audit each step.
  - On failure, answer 502 with `{error, made}`.
- [ ] **Step 4:** Run the tests and confirm they pass. Then run vet, gofmt and `go test ./...`.
- [ ] **Step 5:** Commit: "Make a Telnyx line from a sign-in; move a number and move it back".

### Task 3: Screens: wizard line step and Connections → Phone lines

**Files:**
- Create: `web/static/telnyxline.js` (exports `telnyxFlow(container, {ret:'wizard'|'trunks', ring?:() => [ids], done})` and `telnyxTrunkExtras(trunk)`)
- Modify: `web/static/wizard.js` (`line()`), the Phone lines section in the Connections page (the Phone lines list in `web/static/app.js` or wherever `#/trunks` draws it), `web/static/app.css` only if needed
- Create: `test/e2e/lines.js` (browser suite with a fake Telnyx on `SIPDECK_TELNYX_URL`; the fake's authorize page immediately redirects back with a code)
- Modify: `docs/TESTING.md` (add "Telnyx sign-in" to "Still to check in the large test")

**What it looks like (wizard, first step of `line()`):**

```
Who is your phone company?
  ( ) Telnyx            ( ) Another company          ( ) I don't have one yet

Telnyx chosen:
  [Sign in with Telnyx]            ← or the https message when can_signin is false
  Use an API key instead ▸          (field + [Use this key])
  Type the settings in myself ▸     (today's user name / password form, unchanged)

After sign-in (?telnyx=ok in the hash):
  Signed in to Telnyx. Which number?
  (x) +1 555 123 4567   now used by "Old system"   911 address: set
  ( ) +1 555 987 6543   not used                   911 address: missing  [Add it in Telnyx]
  [profile picker only when asked for]
  SipDeck will: create a connection "SipDeck" in Telnyx … (the plan lines from the server)
                                                       [Set up this line]
  Then: waiting for the line to connect… → Connected.  (use the trunk status the Phone lines list already shows; give up waiting after 60 s with "Not connected yet. It can take a minute; check Connections later.")
  A number used by another system: "Your number stays with "<name>" for now. When you're ready, press Move my number to SipDeck under Connections."
```

- **Another company:** a short form (address, port, user name, password, your phone number). It makes a `Kind:"generic"` trunk through `addLine` (via the existing `POST /api/wizard/line`, extended with `kind`, `host` and `port`; Telnyx stays the default).
- **I don't have one yet:** skip, with "Phones in the house can still call each other. 911 won't work until a phone line is connected."
- **Connections → Phone lines:**
  - an **Add a Telnyx line** button that opens the same flow in a dialog;
  - each trunk with `TelnyxNumber` shows the number, its 911 state, and either **Move my number to SipDeck** or **Move it back**;
  - each button first shows the server's `{plan}` in a confirm dialog, then sends `confirm:true`.
  - When not signed in, these buttons start the sign-in with `return:'trunks'` and pick up after `?telnyx=ok`.
- **Errors:** `?telnyx=error&why=denied` → "Telnyx sign-in was cancelled." Any other `why` → "Telnyx sign-in didn't finish. Try again, or use an API key." Remove the `telnyx=` parameter from the hash after reading it.

- [ ] **Step 1: Write `test/e2e/lines.js`.**
  - Wizard: Telnyx → Sign in → pick the unused number → plan shown → Set up → Connections lists "Telnyx +1 555…".
  - Retry after a fake 500 on the PATCH → still one connection at the fake.
  - Move → Move it back on a used number → the fake records the original connection again.
  - Another company form → a generic trunk.
  - "I don't have one yet" → the 911 sentence shows.
- [ ] **Step 2:** Build the screens (strict CSP: no inline handlers or styles; the existing `h()` helper).
- [ ] **Step 3:** Run `node test/e2e/lines.js` plus the `wizard`, `calls` and `tour` suites. All pass.
- [ ] **Step 4:** Commit: "Telnyx sign-in in setup and Connections; another company; no line yet".
