# Accounts and the iPhone app

Everyone signs in with a username and password, or with your own login system
such as [Pocket ID](#sign-in-with-pocket-id). On the **Accounts** page you can:

- add the other people in your house, using one-time invite links;
- change your name and password;
- see every device that's signed in and sign any of them out;
- install SipDeck on your iPhone's Home Screen.

Everything works on your home network using SipDeck's IP address, such as
`https://192.168.1.20:8443`. You don't need a domain name, a paid account or
any cloud service.

## Adding people

1. Accounts → People → **Add person**. Enter a name and username.
2. SipDeck shows a sign-in link. Copy it, or tap **Share** on a phone, and send
   it to them.
3. They open the link, choose a password, and they're signed in.

If you've set up Pocket ID, they can press **Sign in with Pocket ID** on that
page instead of choosing a password.

The link works once and expires after 3 days. If they lose it, tap
**Reset link** next to their name to get a new one. This also signs them out
everywhere, which makes it the fix for a forgotten password too.

## Sign in with Pocket ID

SipDeck can use your own login system instead of a password: Pocket ID,
Authentik, Keycloak or anything else that speaks OpenID Connect.

**Set it up once:**

1. Sign in to SipDeck at the address you normally use, starting with
   `https://`. Open **Security → Sign in with your own login system** and copy
   the callback address.
2. In Pocket ID, add an OIDC client with that callback address. Copy its client
   ID and client secret.
3. Back in SipDeck, enter Pocket ID's address, the client ID and the secret.
   Press **Test**, then **Save**.

**Then each person connects their own login:** Accounts → Pocket ID →
**Connect**. From then on the sign-in page has a **Sign in with Pocket ID**
button.

Good to know:

- **Only connected logins get in.** Someone with a Pocket ID login but no
  connected SipDeck account is turned away. SipDeck never adds people by itself
  and never matches them by name or e-mail address.
- **Your password keeps working**, so you can still get in when Pocket ID is
  down. Someone who joined without a password can set one under Accounts.
- **Two-step sign-in** isn't asked for as well. Pocket ID's own passkey takes
  its place.
- **More than one address?** The callback has to match the address in your
  browser. If you open SipDeck by both an IP address and a name, add a callback
  address for each.
- SipDeck itself must be able to reach the login system, and the login system
  needs a normal, trusted `https://` certificate.
- **Turning it off** is refused while somebody has no password, because they
  couldn't sign in any more.
- A **Reset link** doesn't disconnect a login. To do that, the person presses
  **Disconnect** under Accounts.

## Put SipDeck on your iPhone

1. Open SipDeck's address in **Safari**. SipDeck uses its own certificate,
   so Safari shows *This Connection Is Not Private*. Tap **Show Details →
   visit this website**.
2. Tap Share, then **Add to Home Screen**.
3. Open it from the Home Screen and sign in.

It opens full-screen with a phone layout. The tab bar holds Overview,
Extensions, Phones and Voicemail; **More** has everything else.

**Optional: trust the certificate.** If you skip this, Safari may warn you
again now and then, and the app won't keep its screens offline. Everything
else still works.

1. On a computer, open Security → Other devices and scan the QR code
   with the iPhone camera (or open the profile link in Safari).
2. Install it under Settings → Profile Downloaded.
3. Turn it on under Settings → General → About → Certificate Trust Settings.

You only do this once; renewals and address changes keep working. See
[HTTPS.md](HTTPS.md).

## How it stays secure

- **No self-sign-up.** Only someone who is already signed in can add a person.
- **Confirm it's you.** Adding, resetting or removing people needs a sign-in
  or password confirmation from the last 10 minutes, so a stolen session
  cookie isn't enough.
- **Login system sign-ins** use PKCE, work once, expire after 10 minutes and
  only count in the browser that started them. SipDeck checks the signature,
  sender, audience and times of every answer.
- **Invite links** work once and expire after 3 days. Only a hash of each link
  is stored. Using a link signs out that person's old sessions.
- **Changing your password** signs out your other devices.
- **No orphaned accounts.** You can't remove your own account. Removing a
  person signs them out everywhere.
- Password rules, sign-in lockout, CSRF protection and the admin network
  allow-list apply to everyone.
- **The Home Screen app never caches live data.** Its offline cache never
  stores `/api/` responses.
