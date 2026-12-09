# Accounts, Face ID, Google & Apple sign-in, iPhone app

Open **Accounts** (sidebar → System, or tap your avatar). From there you can:

- add **passkeys**, which let you sign in with Face ID, Touch ID or a device PIN;
- link a **Google** or **Apple** account;
- set, change or remove your password;
- see every signed-in device and sign any of them out;
- add people with a one-time **sign-in link**, or remove them;
- configure sign-in settings.

Everyone listed is an administrator.

## 1. Give SipDeck a real web address (required for passkeys and Google/Apple)

Browsers only allow passkeys, and Google/Apple only allow sign-in redirects, on an
**https host name with a trusted certificate**. `https://192.168.1.50:8443` is
not enough. Pick one of these:

**Tailscale (easiest, nothing exposed to the Internet).**
1. Install Tailscale on the Wyse and on your iPhones.
2. Run:
   ```sh
   sudo tailscale cert wyse.your-tailnet.ts.net        # writes .crt and .key
   sudo install -o root -g asterisk -m 0640 wyse.your-tailnet.ts.net.* /etc/sipdeck/
   ```
3. Add to `/etc/sipdeck/sipdeck.env`, then run `sudo systemctl restart sipdeck`:
   ```
   SIPDECK_TLS_CERT=/etc/sipdeck/wyse.your-tailnet.ts.net.crt
   SIPDECK_TLS_KEY=/etc/sipdeck/wyse.your-tailnet.ts.net.key
   ```
4. Re-run `tailscale cert` every ~60 days (a cron job works). The certificate
   is only read at startup, so restart SipDeck after renewing.

**Your own domain.**
1. Point e.g. `sipdeck.example.com` at the Wyse's LAN IP. A private IP in
   public DNS is fine.
2. Get a Let's Encrypt certificate with a DNS challenge (e.g. certbot with your
   DNS provider's plugin).
3. Set the same two variables as above.

**Reverse proxy.** Caddy, nginx or the Home Assistant NGINX add-on can
terminate TLS in front of SipDeck. Run SipDeck with
`SIPDECK_LISTEN=127.0.0.1:8443`, `SIPDECK_DISABLE_TLS=1` and
`SIPDECK_TRUSTED_PROXY=1`.

Then open SipDeck **at that address**, go to Accounts → Sign-in settings, press
**Use this address** and Save.

## 2. Passkeys (Face ID)

1. Accounts → Passkeys → **Add**. Your iPhone asks for Face ID and saves the
   passkey to iCloud Keychain, which syncs it to your other Apple devices.
2. Next time, tap **Sign in with passkey**, or tap the username field and pick
   the passkey above the keyboard.

Passkeys are phishing-proof (bound to SipDeck's address) and always require
Face ID, Touch ID or a PIN.

## 3. Google sign-in

1. Go to <https://console.cloud.google.com/> and create (or pick) a project.
2. Go to APIs & Services → OAuth consent screen. Choose External and fill in
   the app name. Add your family's Google accounts as test users, or publish
   the app.
3. Go to Credentials → Create credentials → OAuth client ID:
   - Type: **Web application**.
   - Authorized redirect URI: the one shown in SipDeck's Sign-in settings,
     `https://<your address>/api/oauth/google/callback`.
4. Paste the client ID and secret into SipDeck and Save.
5. Each person links their Google account under Accounts → Google → **Link**.

## 4. Sign in with Apple

You need an Apple Developer account ($99/year).

1. Go to Certificates, Identifiers & Profiles → Identifiers. Create an
   **App ID** with *Sign in with Apple* enabled.
2. Create a **Services ID** (e.g. `com.yourname.sipdeck`) and enable *Sign in
   with Apple*. Under Configure:
   - Domain: your SipDeck host name.
   - Return URL: `https://<your address>/api/oauth/apple/callback`.
3. Go to Keys and create a key with *Sign in with Apple*. Download the `.p8`
   file; Apple only lets you download it once.
4. In SipDeck enter the Services ID, your 10-character Team ID, the Key ID, and
   paste the contents of the `.p8` file.
5. Each person links their Apple ID under Accounts → Apple → **Link**.

## 5. Put SipDeck on your iPhone

1. Open SipDeck's address in **Safari**.
2. Tap Share, then **Add to Home Screen**.
3. Open it from the home screen and sign in with Face ID.

It runs full-screen with a phone layout: a tab bar for Overview, Extensions,
Phones and Voicemail, and More for everything else.

## How it stays secure

- **No self-sign-up.** A Google/Apple account only works after someone already
  signed in links it. Accounts are matched by the provider's permanent account
  ID, never by email address.
- **Confirm it's you.** Adding or removing passkeys, linking accounts, changing
  people or sign-in settings needs a sign-in or confirmation within the last
  10 minutes. A stolen session cookie can't add an attacker's passkey.
- **Google/Apple sign-in is locked down.**
  - Each sign-in request (`state`) is single-use and tied to your browser by a
    short-lived cookie.
  - A nonce ties the ID token to the request; Google also uses PKCE.
  - ID tokens are checked for signature, issuer, audience and expiry.
  - Sign-in can only start from SipDeck's own pages.
- **Invite and sign-in links** work once and expire after 3 days. Only a hash
  of the link is stored. Using a link signs out that person's old sessions.
- **No duplicate or orphaned accounts.** You can't remove your own account or
  your last way to sign in. Removing a person signs them out everywhere.
- **Secrets stay hidden.** The Google secret and Apple key are never shown back
  in the browser.
- **The Home Screen app never caches live data.** Its offline cache never
  stores `/api/` responses.
