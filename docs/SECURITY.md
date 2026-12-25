# Security page

System → **Security**.

## Blocking password guessers (SIP)

A PBX on the Internet is scanned within minutes. Scanners try account names
and passwords over and over, hoping to make paid calls. SipDeck watches for
this and blocks the address in Asterisk.

### How it works

1. Asterisk reports each failed sign-in (wrong password, unknown account) to
   SipDeck as a security event. One attempt counts once, even when Asterisk
   reports it twice.
2. When one address fails **5 times within 10 minutes** (both adjustable), it is
   blocked for **1 hour**. If it comes back within a week, the next block is
   4× longer: 4 hours, then 16 hours, up to 7 days.
3. Blocked addresses go into an Asterisk ACL, `/etc/asterisk/sipdeck_acl.conf`,
   and SipDeck reloads SIP. Asterisk then answers that address with
   `403 Forbidden` before looking up any account, even if the password is
   right. Calls and phones already registered are not affected by the reload.
4. Blocks end on their own. **Unblock** ends one early and forgets the
   address's earlier failures.

Blocks survive restarts (`/var/lib/sipdeck/sip-blocks.json`, mode 0600).
`sipdeck_pjsip.conf` includes the ACL with `#tryinclude`, so Asterisk starts
normally even before SipDeck has written it.

If a Home Assistant webhook is set (Settings), each automatic block is sent to
it as `{"event": "sip_blocked", "address": …, "failures": …, "account": …, "until": …}`.
An automation can notify your phone.

### Never blocked

- This computer (`127.0.0.1`, `::1`).
- **Your local network** (192.168.x.x, 10.x, 172.16–31.x, fe80::), when
  **Never block my local network** is on, which is the default. A desk phone
  with an old password then keeps failing on its own, instead of locking out
  every phone behind the same address. Turn it off if you don't trust your LAN.
- Addresses and networks in **Never block these addresses**. Put your SIP
  provider's servers here, and any office you connect from over the Internet.

### Blocking by hand

**Block an address** takes one address (`203.0.113.9`) or a network
(`203.0.113.0/24`), for 1 hour, a day, a week or until removed, with an
optional note. These are refused:

- this computer's address;
- the address you're using right now;
- networks larger than a /16 (IPv4) or /48 (IPv6).

### Recent failed sign-ins

The last 200 failed attempts since SipDeck started: when, from where, which
account, and whether it caused a block. Seeing your own phone here means its
password is wrong; check the extension and re-provision the phone.

### Good practice

- Keep 5060 closed on your router unless you use phones away from home. If
  you do, also add your provider to the trusted list.
- Extension passwords are 24 random characters, so guessing won't succeed.
  Blocking stops the noise and the CPU load.

### Provisioning server

Phones fetch their settings, including their SIP password, from the
provisioning server (port 8088, LAN only, provisioning password). An address
that presents more than 20 wrong secrets in 10 minutes is refused for 15
minutes. Wrong secrets are a bad provisioning password, phone book key, iPhone
setup link or doorbell webhook key. The log shows `provisioning: address
blocked`. A phone still using an old provisioning password (after *Rotate
password*) will hit this: update its provisioning URL, and it can fetch again
once the 15 minutes are up or SipDeck restarts.

The Phones page shows the provisioning URL with its password hidden. **Show**
and **Copy** reveal it. Revealing it, showing a phone's SIP password, and
rotating the provisioning password ask you to confirm it's you if you signed
in more than 10 minutes ago.

## Two-step sign-in

Accounts → **Two-step sign-in** → **Turn on**. After your password, SipDeck
then asks for a 6-digit code from an authenticator app: the iPhone's built-in
Passwords app, Google Authenticator, 1Password, Authy and so on.

1. Scan the QR code. On an iPhone, the camera offers to add it to Passwords,
   which then fills the code in for you. You can also type the key shown under
   the QR code into the app.
2. Type the code the app shows. That turns it on.
3. Save the **10 recovery codes** somewhere safe, such as your password
   manager. Each one works once instead of a code, if you lose your phone.
   They are shown only once, and stored only as hashes.

Details:

- A code works once and only for its 30 seconds, give or take 30 seconds for
  clock drift. Keep the phone's clock automatic.
- After the right password you have 5 minutes and 5 tries to enter a code, from
  the same address. Wrong codes count towards the account lockout, just like
  wrong passwords.
- **New recovery codes** and **Turn off** need a current code or a recovery
  code, and a recent sign-in.
- **Lost phone and codes?** Another administrator can press **Turn off
  two-step** next to your name in Accounts → People. You then sign in with
  your password and can turn it on again. A sign-in link from another admin
  (**Reset link**) also skips the code, because that admin could turn it off
  anyway.
- Signing in with [your own login system](ACCOUNTS.md#sign-in-with-pocket-id)
  doesn't ask for this code, because that system does its own check.
- Each person turns it on for their own account. It's recommended for
  everyone, especially if the admin page can be reached from outside your
  home.

## Activity log

System → **Activity log** lists every change made in SipDeck and every
sign-in: when, who, from which address, what (for example "Changed
extension · 101 · Kitchen"), and whether it worked. If it failed, it shows why,
such as "wrong two-step code" or the validation message.

- Search, filter by person, type (changes, sign-ins, security) or **Failed
  only**. **CSV** downloads what is shown.
- Kept for 12 months in `/var/lib/sipdeck/audit/` (one file per month, mode
  0600), and included in backups.
- What was typed is never recorded: no passwords, keys or settings values.
  Only which item changed. **Backups & history** shows what changed in the
  configuration.
- Sign-in attempts are recorded even when the user name doesn't exist, so
  password guessing on the admin page shows up here too.
