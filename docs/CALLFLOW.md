# Call flow: menus, submenus and schedules

**Where calls go** has three tabs: **Coming in** (people calling you), **Going
out** (you calling them) and **Star codes**.

## Going out

You don't enter a number to call out. Someone picks up a phone and dials;
SipDeck looks at what was dialed and sends it out on a phone line (a trunk).
Each rule reads *Someone dials → Goes out on → They see*. **What happens if I
dial…** checks any number without placing a call, and **Who can call out?**
picks the phones allowed to.

## Coming in

A simple setup reads as a sentence: *Calls ring the whole house, then hang up*,
with **Change who rings** and **Add voicemail**. **Show this as a map** switches
to the map. Once you use a menu, a schedule or more than three numbers, you
always get the map.

The map can be panned and zoomed. To send every call to the same place, choose
**Every incoming call**; you only enter a number if you have more than one and
want them to ring differently.

```
 +1 555 123 4567 (Main line)
        │
   Open hours ── Closed ──▶ Kitchen voicemail
        │ Open
    Main menu
   ┌────┼──────────┬────────────┐
 1 Kitchen  2 Family   0 Whole house   No key ▶ …
          ┌──┴──┐
       1 Office  * Back ↩ Main menu
```

- **Lines** show the path calls take. The branch a schedule is using right now
  is solid and green. The branch it isn't using is dashed.
- **↩ nodes** mean "this goes back to a menu shown above", for example a
  submenu's `*` key that returns to the main menu. Tap one to jump there.
- **Dots** where lines split hide or show everything below them. The number
  on a closed dot is how many branches are hidden.
- **Toolbar**: switch to a list, fit everything on screen, find a menu or
  phone, zoom, and collapse or expand all.
- **Moving around**: drag to pan. Pinch, or Ctrl/⌘ + scroll, to zoom. With the
  keyboard: arrow keys, `+`, `-`, and `0` to fit.

## Changing where calls go

Tap any node to open its details:

- **Any node**: **Change** sends the branch that leads to it somewhere else.
  You can pick a phone, ring group, call menu, schedule, voicemail, outside
  line, AI agent, Home Assistant, recording, hold music, or hang up. Choosing
  *+ New call menu…* builds a submenu right there.
- **Call menu**: its greeting (with a play button), every key and where it
  goes, **Add a key**, and **No key, or a wrong key**. Use **Edit menu** to set
  the greeting, how long it waits, how many times it repeats, whether callers
  can dial an extension number, and an optional internal number such as `700`
  so you can try the menu from any phone.
- **Schedule**: whether it's open now, its hours, and where calls go while
  open or closed. **Force open** and **Force closed** are for holidays or night
  mode. If no other changes are waiting, they take effect right away.
  Otherwise press **Apply changes**.
- **Ring group**: who it rings and where calls go if nobody answers.
- **AI assistant**: the number it answers on, who it can put callers through
  to, and where calls go if it can't answer. An assistant set to *Phones only*
  refuses outside callers sent straight to it, but a person in the house can
  still do an attended transfer of an outside caller to it. An assistant that
  takes anyone must always have a place to send callers (a person, group or
  voicemail), so a call-back after 911 reaches someone.

Use the **+** button to add a phone number, a call menu or a schedule. A menu
or schedule that nothing points at yet is listed under *Not connected*.

## How it behaves on a call

- A **call menu** answers the call, plays its greeting (callers can press a key
  during it), then waits. If nobody presses a key, or they press one that
  isn't set up, the greeting plays again, up to the number of repeats. After
  that the call follows **No key** (hang up if that isn't set).
- **Dial an extension**: if this is on, callers can type `101` to reach that
  phone. Keys that are also the first digit of an extension wait 3 seconds
  for more digits.
- **Schedules** use the server's clock and time zone. An end time is included
  (17:00 means through 17:00). For hours past midnight, add two rows, for
  example Fri 22:00–23:59 and Sat 00:00–02:00.
- A call can pass through at most 40 menus and schedules, so a menu that
  falls back to itself can't keep a silent call up forever. SipDeck refuses
  to save schedules that point at each other in a loop.
- You can't delete a menu or schedule while something still sends calls to
  it. SipDeck tells you what to change first.

## Recordings for greetings

Every greeting picker has **✦ Write**: type the text, pick a voice, and save
it. For example: *"Thanks for calling. Press 1 for the kitchen, 2 for the
family, or 0 for everyone."* You can also upload or record one on the Media
page.
