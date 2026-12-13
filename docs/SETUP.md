# Guided setup

The first time you open SipDeck from your home network, it asks you to create
an account. No code is needed. Do this right after installing, because the
first person to open the page becomes the admin. From any other network it asks
for the one-time code in `setup-token` in the data folder.

Guided setup opens next, and again at each sign-in until you finish it or press
**Finish later**. Every step can be skipped.

| Step | What it does |
|---|---|
| **People** | One row per person or room, with the short number to dial (100, 101, … suggested). Each gets voicemail, outside calling and a random SIP password. |
| **Phones** | Looks for desk phones on your network. Say whose each one is and press **Add**; it sets itself up at its next restart. The address phones connect to is worked out for you; press **Change** if it's wrong. Running in Docker, check it: it must be the host computer's address, not the container's. |
| **Phone number** | Your Telnyx number, user name and password. This one connection carries calls both ways: outgoing US, Canada and 911 calls, and incoming calls that ring whoever you tick, then go to voicemail. Set the emergency address for the number in the Telnyx portal. |
| **Turn it on** | Shows a summary, applies everything, and points out where to find things later. |

Each step uses the same validation as the rest of the app, needs the CSRF token
and is written to the activity log. The phone number step refuses to add a
second rule for every incoming call.
