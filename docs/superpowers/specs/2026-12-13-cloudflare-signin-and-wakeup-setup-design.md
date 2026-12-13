# Cloudflare sign-in, and easier wake-up call setup

Approved by Garrett in chat, 2026-12-13.

## 1. Sign in to Cloudflare to make the tunnel
**Why:** today a person builds a tunnel by hand in Cloudflare's dashboard and
pastes its token and hostname. SipDeck is for anyone, so this should be one
sign-in.

**How it works**
- SipDeck already ships `cloudflared`. `cloudflared tunnel login` prints a
  Cloudflare link; the person opens it, signs in and picks a domain; cloudflared
  then receives `cert.pem`, whose "ARGO TUNNEL TOKEN" block holds JSON with the
  account id, zone id and an API token limited to that zone's tunnels and DNS.
- Connections → Remote access shows **Sign in to Cloudflare**. SipDeck starts
  the login in a temporary folder, shows the link (opens in a new tab), and
  waits up to 10 minutes for the certificate.
- Then it asks for the name, prefilled `sipdeck.<domain>`, and with the API
  token: creates a remotely managed tunnel (`config_src: cloudflare`), sets
  its ingress (that name → the public door, else 404), adds a proxied CNAME
  to `<tunnel id>.cfargotunnel.com`, fetches the tunnel token, and saves it in
  the existing Tunnel settings (token, hostname, on). The existing runner and
  check take over.
- The Cloudflare permission (the cert's API token, account, zone, tunnel and
  DNS record ids) is kept as a secret, masked in every answer, so
  **Disconnect** can delete the DNS record and tunnel.
- The paste-a-token form stays under "Set it up by hand".
- Non-goals: domains not on Cloudflare DNS; managing other DNS records.

## 2. Wake-up call setup
**Why:** four tabs of drop-downs is overwhelming; menus can be big.
- **Map.** The Menus tab draws the wake-up menu like Call flow: the starting
  menu, its keys, and what each leads to (character, submenu, hear my calls,
  cancel my calls, hang up). Tapping a node edits it; menus can add keys.
  The map engine (layout, wires, pan/zoom, junctions) moves out of flow.js
  into a shared module used by both pages; Call flow must look and behave the
  same afterwards.
- **Write from choices** for wake-up menus: drafts "Press 1 for Pirate Pete…"
  from the keys, editable, any voice; "Greeting may be out of date" when keys
  change (menu stores `greeting_from`).
- **Upload** next to Write on every recording slot in SipDeck: picks a file,
  uploads it as a recording in that slot's category, selects it.
- **Write all with one voice** on Settings & prompts: fills every empty general
  prompt with standard wording in one chosen voice.
- Piper stays in every voice list as today.

## Approaches considered
- Cloudflare: cloudflared login certificate (chosen; what the person used
  before, no API token to copy); asking for a pasted API token (more steps,
  easy to scope wrong); Cloudflare OAuth (not offered to third-party apps).
- Wake-up map: shared map module (chosen; one look, one set of fixes);
  a simpler indented outline only for wake-up (less work, but a second,
  different way of showing the same idea).
