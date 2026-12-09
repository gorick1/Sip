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
