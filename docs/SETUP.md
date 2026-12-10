# Guided setup

After you create the admin account, SipDeck opens a short guided setup at
`#/welcome`. Every step can be skipped, and you can come back any time from
**Guided setup** on the Overview's "Get set up" card.

| Step | What it does |
|---|---|
| **Address** | Lists this box's home-network addresses (192.168.x first, then 10.x, others, Tailscale) or takes a name such as `pbx.lan`. Saved as the PBX address phones register to; the HTTPS certificate is re-issued for it. A DHCP reservation in your router keeps it fixed. |
| **Secure** | The iPhone QR code and certificate download from [HTTPS.md](HTTPS.md), so the browser warning goes away. |
| **People** | One row per person or room: name, extension number (100, 101, … suggested) and an optional e-mail for voicemail. Each gets voicemail, outside calling and a random SIP password. |
| **Phones** | Scans the network you picked (or phones show up on their own when they ask the provisioning server). Pick whose extension each phone is and press Adopt; it configures itself on its next reboot. Shows the provisioning URL for DHCP option 66 if a phone doesn't appear (press **Show** or **Copy** to see its password; you may be asked to confirm it's you). |
| **Outside line** | Your Telnyx credentials SIP connection and number. Creates the trunk, outbound routes for US & Canada numbers and for 911/933, and an incoming route that rings the extensions you tick (an "Everyone" ring group for more than one) and then the first person's voicemail. Reminds you to set the emergency address on the number in the Telnyx portal. Skipped if a trunk already exists. |
| **Finish** | Shows a summary and applies everything to Asterisk. |

Each step goes through the same validation as the rest of the app (no line
breaks, safe extension numbers, valid e-mail addresses), needs the CSRF token,
and is written to the activity log ("Added extensions (guided setup)" and
so on). The line step refuses to add a second catch-all incoming route.
