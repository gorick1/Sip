# Part 9: The Large Test

**Goal:** Prove every part of Stage 1 on real equipment and real accounts, the way a new customer would use SipDeck: install it on an always-on machine, set everything up inside SipDeck's own pages, and move a working FreePBX house over without losing calls or 911.

**Spec:** `docs/superpowers/specs/2026-12-11-roadmap-design.md` (Stage 1) and `2026-12-10-phone-setup-design.md` ("Moving day", "The phone test"). The detailed checks are the "Still to check in the large test" sections of `docs/TESTING.md`. This plan puts them in order and says who does each step.

## Rules for the test

- **Everything is set up inside SipDeck** by the person, as a customer would: the FreePBX backup upload, Telnyx sign-in, the Cloudflare token, the ThunderPhone key, phone passwords. Claude never handles those values. Claude installs, watches logs and Health, checks results, and fixes what breaks.
- **FreePBX keeps working until the last step.** Its number moves to SipDeck only in phase 7, and FreePBX stays installed, unused, afterwards. Every phase can stop, and the house still has working phones.
- **911 first.** No phone moves to SipDeck until SipDeck has a working outside line and a 933 test has read back the right address.
- **One fix list.** Anything that fails goes into `docs/TESTING.md` under "Found in the large test" with what happened. Small fixes are made and re-checked the same day. Bigger ones get a plan after the test.
- **Outside changes need the person's OK each time:** Telnyx (a new connection, moving a number), ThunderPhone (adding tools, publishing), Cloudflare, the router, and the toll-free number's messaging. SipDeck's screens ask before each one anyway.
- **The old Docker test server on the Mac is left alone** unless the person says otherwise.

## Phase 0: Ready the machine (Claude, with the person's OK)

1. Commit the Stage 1 work on a branch, so the box runs a known version.
2. On the always-on machine, install with `deploy/install.sh` (Debian 12 or Ubuntu 22.04+, fresh machine or VM, on the home network with a fixed address), or with Docker on host networking if the machine already runs Docker.
3. Check that SipDeck opens on `https://<address>:8443`, Health is clean apart from "no line yet", and the machine's CA certificate is trusted on the person's computer and phone (needed for the Telnyx sign-in to come back to SipDeck).

## Phase 1: First run and the FreePBX import (the person, in SipDeck)

1. Open SipDeck and choose **Move from FreePBX**.
2. In FreePBX, make a full backup (Admin → Backup & Restore) and upload it on step 1.
3. On step 2, compare each list with FreePBX: extensions, voicemail, ring groups, paging, feature codes, incoming and outgoing rules, trunks and contacts. Note anything missing, wrong or misplaced, and press **Bring these over**.
4. Claude records the FreePBX version, fixes the version lookup and field names if they differ, and adds the version to `testedVersions`.

Checks: "FreePBX import" in `docs/TESTING.md`.

## Phase 2: A phone line for SipDeck (the person, in SipDeck)

1. Step 3: **Sign in with Telnyx** from the box's https address.
2. Make a line for the house number. The number stays with FreePBX for now. If a spare number exists, make a line for it too and use it for the call tests in phases 3 to 6.
3. Apply. The line shows Working, and an outside call out from SipDeck works.

Checks: "Telnyx sign-in" (all but the move).

## Phase 3: One trial phone (the person, Claude watching)

1. Step 4: set up one desk phone from Desk phones, by signing in with its own password.
2. Run "The phone test" (spec) on it: calls both ways inside the house, intercom, paging, voicemail and its light, BLF, an outside call, `#` in a menu, **933 reads back the right address**, a button change, and Put back then set up again.
3. Repeat setup by signing in on one phone of each model (T48S, T46U, GXP2170). Try the GAC2500 through a factory reset and the router's phone-setup option, with the person's OK for the router change.

Checks: "phone setup".

## Phase 4: Reach from the internet (the person, in SipDeck)

1. Create a tunnel in Cloudflare and paste its token on Connections → Reach from the internet.
2. The pill turns Connected, and **Check it now** passes. The wrong-port checks are refused, and the admin page can't be reached from outside.
3. Turn the tunnel off and on, and pull the internet for 2 minutes.

Checks: "Connections and the internet tunnel".

## Phase 5: AI assistants and AI tools (the person, in SipDeck)

1. Add the ThunderPhone key and the assistants (receptionist and smart-home extensions).
2. Run the AI assistant checks, then add tools to the agent (with the person's OK), and run the AI tool checks by calling the assistants.

Checks: "AI assistants" and "AI tools".

## Phase 6: Texting and alerts (the person, in SipDeck)

1. Turn texting on with the person's own key, on a number they choose. The toll-free number only with their OK.
2. Run the texting checks, then set alerts for one or two people and run the alert checks, including a 933 call during quiet hours.

Checks: "texting" and "alerts".

## Phase 7: Moving day (the person, Claude watching)

1. Move the rest of the phones in one sitting.
2. Step 5: **Move my number to SipDeck**. Call the house number from a cell: SipDeck rings. Calls out and 933 work from two phones.
3. Step 6: run the checklist. Leave FreePBX installed and idle for a few days. **Move it back** stays available.
4. Claude writes the results into `docs/TESTING.md`, marks the tested phone models and FreePBX version, and lists what's left.

## Order and time

Phases 0 to 3 are the core and take one sitting of a few hours. Phases 4 to 6 can each be done separately, in any order, on later days. Phase 7 comes last, once the person trusts the trial phone.
