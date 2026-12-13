# Trusted HTTPS

SipDeck serves its admin page over HTTPS. Instead of a self-signed
certificate that every browser warns about, it makes its **own small
certificate authority (CA)** the first time it starts. You trust that CA once
on each device, and from then on the page opens with a padlock and no warning,
even after the certificate renews or the box gets a new address.

It needs no internet access, no domain name and no paid service.

## Trusting it

Open **Security** on the device. **Trust SipDeck on this device** shows the
download and the steps for it. **Other devices** has the rest and a QR code for
iPhones; **Certificate details** has the CA's fingerprint, the names and
addresses the certificate covers, when it renews, and **Renew now**.

| Device | Steps |
|---|---|
| **iPhone / iPad** | Scan the QR code with the Camera (or open the profile link in Safari). Settings → *Profile Downloaded* → Install. Then Settings → General → About → **Certificate Trust Settings** and turn on SipDeck. |
| **Mac** | Download the certificate and open it. In Keychain Access double-click “SipDeck local CA…”, open *Trust* and choose **Always Trust**. |
| **Windows** | Open the downloaded `sipdeck-ca.crt` → Install Certificate → Local Machine → *Trusted Root Certification Authorities*. |
| **Android** | Settings → Security → Encryption & credentials → Install a certificate → **CA certificate**, and pick the download. |
| **Firefox** | Settings → Privacy & Security → Certificates → View Certificates → Authorities → Import, tick “Trust this CA to identify websites”. |
| **Linux** | Copy it to `/usr/local/share/ca-certificates/sipdeck-ca.crt` and run `sudo update-ca-certificates`. |

The QR code and the plain-HTTP links (`http://<box>:8088/sipdeck-ca.crt` and
`/sipdeck-ca.mobileconfig`) come from the provisioning server, so a new phone
can fetch them before it trusts anything. They are only served to the
addresses in `SIPDECK_PROV_ALLOW` (your LAN by default). Before you trust it,
check that the fingerprint your device shows matches the one on the Security
page.

The QR code appears once SipDeck knows the address phones use (Settings →
Network → PBX address, or `SIPDECK_PBX_HOST`).

## Why trusting it is safe

A CA you trust can normally vouch for any website, which is why SipDeck's is
locked down:

- **Name constraints.** The CA is marked (critically) as valid only for
  private addresses — `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`,
  `100.64.0.0/10` (Tailscale), `127.0.0.0/8`, link-local and IPv6 ULA — and
  for home names such as `localhost`, `*.local`, `*.lan`, `*.home.arpa` and
  `*.internal`, plus the box's own name. Browsers refuse any certificate it
  signs for `bank.com` or a public IP, even if the CA key were stolen.
- **It can't make other CAs** (path length 0).
- **The key stays on the box**, in `/var/lib/sipdeck/tls/ca-key.pem`
  (mode 0600). The API and the iPhone profile only ever hand out the public
  certificate. It is included in your *encrypted* backups, so restoring onto
  a new box keeps every device trusted.
- **Short-lived server certificates.** The certificate the page uses lasts 397
  days (the most browsers accept) and is renewed 30 days before it ends.

## Renewing and address changes

SipDeck checks every hour and re-issues the server certificate when:

- it is within 30 days of running out,
- the PBX address in Settings changes, or
- the box's LAN address changes (for example a new DHCP lease).

The CA itself lasts 10 years and doesn't change, so devices stay trusted.
**Renew now** (Security → Certificate details) re-issues the certificate on demand (it is
recorded in the activity log). Public addresses are never put in the
certificate.

If the CA files are damaged, SipDeck moves them aside (`*.bad`) and makes a
new CA; you then trust the new one on each device.

## Files

| File | What | Mode |
|---|---|---|
| `tls/ca.pem` | The CA certificate (safe to share) | 0644 |
| `tls/ca-key.pem` | The CA's private key | 0600 |
| `tls/cert.pem` | Server certificate | 0644 |
| `tls/key.pem` | Server private key | 0600 |

An older install with a self-signed `cert.pem` is upgraded automatically on
the first start.

## Using your own certificate or a proxy

- **Your own certificate:** set `SIPDECK_TLS_CERT` and `SIPDECK_TLS_KEY`.
  The local CA is then not used.
- **A TLS reverse proxy** on the same host: `SIPDECK_LISTEN=127.0.0.1:8080`,
  `SIPDECK_DISABLE_TLS=1`, `SIPDECK_TRUSTED_PROXY=1`.

The Security page says which of these is in use.
