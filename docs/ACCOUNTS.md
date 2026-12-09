# Accounts and the iPhone app

Everyone signs in with a username and password. On the **Accounts** page you can:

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

The link works once and expires after 3 days. If they lose it, tap
**Reset link** next to their name to get a new one. This also signs them out
everywhere, which makes it the fix for a forgotten password too.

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

1. On a computer, open Security → Secure connection and scan the QR code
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
- **Invite links** work once and expire after 3 days. Only a hash of each link
  is stored. Using a link signs out that person's old sessions.
- **Changing your password** signs out your other devices.
- **No orphaned accounts.** You can't remove your own account. Removing a
  person signs them out everywhere.
- Password rules, sign-in lockout, CSRF protection and the admin network
  allow-list apply to everyone.
- **The Home Screen app never caches live data.** Its offline cache never
  stores `/api/` responses.
