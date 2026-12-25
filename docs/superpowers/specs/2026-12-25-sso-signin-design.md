# Sign in with your own login system (Pocket ID): design

Approved 2026-12-25.

## Why

People who run a login system at home (Pocket ID, Authentik, Keycloak…) want
one passkey for everything, SipDeck included.

## What it does

- **Set up** on the Security page: SipDeck shows its callback address; the
  admin enters the login system's address, client ID and secret, and tests it.
- **Connect** once per person, on Accounts, while signed in. Someone who isn't
  connected can't get in, and nobody is added or matched by e-mail address.
- **Sign in** with a button on the sign-in page. SipDeck's own two-step code
  isn't asked for as well.
- **"Confirm it's you"** can be answered there too. It must be a fresh sign-in.
- **Invite links** can be finished with it instead of choosing a password.
- **Passwords keep working**, so SipDeck is never locked out when the login
  system is down.

## Approaches

1. **OpenID Connect in SipDeck (picked).** Works on any address, SipDeck knows
   who signed in, and any standard login system works.
2. A login at the web proxy. Less work, but SipDeck wouldn't know who it is and
   opening its own address would skip the login.
3. Create accounts automatically from the login system. Every SipDeck account
   is a full administrator, so this could hand out admin access by accident.

## How

- `internal/oidc`: discovery, authorization code flow with PKCE (S256), state
  and nonce, and ID token checks (signature, issuer, audience, times). Standard
  library only.
- A sign-in in progress lives in memory for 10 minutes, works once, and is tied
  to the browser that started it by a short-lived cookie.
- People are matched by issuer and subject, never by name or e-mail.
- Turning it off, or changing the address, is refused while someone would be
  left with no way to sign in.
- The secret is masked in the API and must be typed again when the address
  changes, so it is never sent somewhere new.
- Rollbacks leave the settings alone; a restore brings them back only together
  with the accounts.

## Not included

Hiding password sign-in, automatic accounts, roles from groups, and signing out
of the login system when signing out of SipDeck.
