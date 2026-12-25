# Intercom, paging and Home Assistant buttons

## Intercom (one phone)

Dial `*80` and the extension, e.g. `*80101`. That phone answers by itself on
speaker and you can both talk. It respects do-not-disturb, and you can't
intercom yourself. Change or turn off the code in **Star codes**.

To make it one touch, put an **Intercom** key on phones:
**Intercom & paging → Intercom keys → pick the extension → choose the key
number and the phones**. In **Phone buttons** there's also an *Intercom (ext)*
key type and a **+ Intercom for every extension** button.

## Page groups

**Intercom & paging → New page group**: a name, a number (e.g. `800`) and the
phones in it. Dial the number and your voice comes out of every phone at once.

- The intercom code followed by the group's number (`*80800`) pages the group
  too, so an intercom button carried over from another system still works.
- **Two-way**: everyone can talk back (a house intercom). Off = announce only.
- **Beep first**: a short tone before you speak.
- **Skip phones on a call**: otherwise phones that support it break in.
- Phones on do-not-disturb, and the phone you page from, are left out.
  If that leaves nobody, you hear *Nobody is available* and the call ends.
- **Play a recording…** plays a saved recording through the group — make one
  in Voice studio (“Dinner’s ready!”).
- A page group is also a call destination, so an inbound route or a call-menu
  key can page the house (e.g. a SIP doorbell).

### How phones know to answer

SipDeck adds `Call-Info: <uri>;answer-after=0` and
`Alert-Info: info=alert-autoanswer;delay=0` to intercom and page calls, and
provisions each phone to honour them:

| Brand | What SipDeck sets |
|---|---|
| Yealink | `features.intercom.allow`, `.mute`, `.tone`, `.barge` (from Phone settings → Intercom) |
| Grandstream | `P298` (auto-answer by Call-Info) |
| Poly | `voIpProt.SIP.alertInfo.1.*` with the `autoAnswer` ring class |

Turn it off per phone or per profile with **Answer intercom & pages = Off**.

A page group can also be a **Music Assistant speaker**: music played to it in
Music Assistant comes out of the group's phones. See [MUSIC.md](MUSIC.md).

## Home Assistant buttons

A Home Assistant button turns a phone key into the trigger for an automation
in Home Assistant, using that automation's **webhook trigger**.

1. **Home Assistant → Connection**: your HA address,
   e.g. `http://homeassistant.local:8123`. An access token is optional — it
   lets SipDeck import your automations and create new ones for you.
2. **New button** (or **Import from Home Assistant**). If the automation
   already exists, paste its webhook ID — or the whole webhook URL — into
   *Webhook ID*. Leave it blank and SipDeck makes a new ID and shows the
   automation YAML to paste (or creates it, with a token).
3. **Add to phones…**: choose the key number and the phones. Re-sync.

### What the key does

- **Yealink**: the key is a **URL key** (`linekey.N.type = 17`). Pressing it
  makes the phone open
  `http://<HA>/api/webhook/<id>?extension=101&phone=<mac>` itself. No call is
  made. The webhook trigger must allow **GET** (in HA, open the trigger's ⋮
  menu → allowed methods). Read `{{ trigger.query.extension }}` in the
  automation to know which phone pressed it.
- **Grandstream / Poly** have no URL key, so the key dials the button's code
  (`*901`, `*902`…). SipDeck then POSTs to the webhook with
  `{"extension": "101", "extension_name": "Kitchen", "button": …}` and plays a
  beep, or an error tone if Home Assistant didn't answer. Dialling the code
  works from any phone, too.

Example automation using a phone key:

```yaml
alias: "Phone button: Goodnight"
triggers:
  - trigger: webhook
    webhook_id: -my_existing_hook
    allowed_methods: [POST, GET]
    local_only: true
actions:
  - action: light.turn_off
    target: { entity_id: all }
  - if: "{{ trigger.query.extension == '104' }}"
    then:
      - action: media_player.volume_set
        target: { entity_id: media_player.bedroom }
        data: { volume_level: 0.1 }
```
