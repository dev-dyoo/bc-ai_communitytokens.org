# 0104. An owner signs in once, and a light beside the clock shows it

## Status

Proposed. It amends ADR 0070: the bar goes, a pass lasts 90 days from the last visit, and Offline is apart from Sign out.
Sev agreed to the 90 days on 30 December 2026.
It builds on ADR 0082 (the frame), ADR 0094 (the parts after Windows 98), ADR 0100 (the last step of joining) and ADR 0105,
whose rule for the height of the Start menu it takes over.

## Context

ADR 0070 lets a box's owner show that they are online. A white bar then stood across the top of every page, 57 px high on
a laptop and 117 px on a phone. The switch for it stood 3,350 px down the box's Hero Profile, under a paragraph and four
bullet points. After 30 days it asked for the owner key again.

Sev said on 30 December 2026: "It's not very friendly how we can get online. There is an ugly bar that it shows
everywhere, and we don't really need that. We just need a tiny, minor indicator somewhere that we're online with our
statuses." And for all new parts of the site: "Make sure that we're not overwhelming the user."

## Decision

- **A light in the tray, beside the clock.** It is a small window of our house, 24 px wide: somebody at a lime window for
  online, a blind half down before an empty room for away, the moon for offline, and a grey figure with an exclamation
  mark when something is off. So shape, colour and the words of its tip and its name tell the state. On a phone the
  taskbar takes in the light and nothing else of the tray.
- **Its window.** A press opens a small window with the status as its title, who sees what beside which box, the choices
  Online, Away and Offline, and "Add a box" and "Sign out". The bar goes from every page, with its rules in every sheet.
- **Whoever shares nothing sees one line.** "Go online yourself, for owners of a box" stands at the foot of the Start
  menu. "Yourself" tells the person from the computer, which the dashboard calls online too. The page holds nothing else
  of it. The messenger at a box's own address has another store, so it leaves the line out.
- **Signing in is a form that a password manager knows.** The box is the user's name (`autocomplete="username"`) and the
  owner key the password (`current-password`). Once the gateway took the key, the page also offers it to the browser with
  `navigator.credentials.store`, where the browser has that. The browser asks its user before it keeps anything. The form
  says "Everyone can see it" ahead of its button, and forgets the key as it closes. The name may be typed as the box's
  address or that of its Hero Profile. Its method is `dialog`: a password manager that sends the form by itself, past our
  script, closes it, and the key stays out of the address.
- **Where the page holds the key, one press goes online.** On the last step of joining, one line takes the place of the
  question "Why do you share it?" once that is answered or left out, so the step never has a third task. YourBox.exe has
  the same line. For this the page holds the key of the box up to that press, or until its owner goes on to the next
  computer. It still shows a new one there for its owner to save.
- **Offline is apart from Sign out.** Offline ends the status, and the browser stays signed in: the light stays as a dark
  window, and coming back takes two presses. Its window says "On a shared computer, sign out when you leave." Sign out
  makes the browser forget, and the light goes. It ends the status once more for an owner who is offline already, since
  the first word may not have arrived, and says when another browser still shows them.
- **One box of several.** "Add a box" keeps the status that stands. An owner who shows beside more than one box can leave
  one out: with a button in that box's YourBox.exe, where the old switch stood, and in the light's window for a box whose
  pass has ended, such as one that they gave up. Whoever has one box meets neither.
- **A pass lasts 90 days from the last visit.** `POST /api/presence` also takes a pass that still holds and gives a fresh
  one. A page asks for one when its pass is older than a day, also while its owner is offline. The pages of a browser take
  turns (`navigator.locks`), so they end with one pass between them.
- **Online again at once.** After Offline the gateway refuses the browser's word for three minutes, so a late renewal
  changes nothing. A fresh pass asked for in that time speaks for a new browser. What the old one still sends stays
  refused.
- **An older release stays quiet.** The scripts before this record share whatever they find under `ct.presence.v1`. While
  an owner is offline the passes stand under `ct.presence.kept.v1`, so after a rollback the owner stays offline and has to
  go online again with the key. After Offline, Online moves a pass back once the gateway has given a fresh one: a page of
  the older release in another tab would sign the owner out over the old pass. When such a page goes online beside one
  box, the others stay offline.
- **What is off is said in the window, and the light shows it.** The server has not taken the status. It has not confirmed
  that the owner went offline. Another browser still shows the owner. The site no longer takes a pass: the window then
  names the box and leads to the form.
- **"Everyone can see" waits for the server.** Until it has taken a status the window says "Telling the server."

The rest of ADR 0070 stands: off until the owner goes online, memory alone, no history, ten minutes and an hour, several
pages and browsers, and the owner key outside our storage, addresses and logs.

## Consequences

- The Start menu has seventeen lines, and Pause motion under them. They share the height of the screen under the one rule
  of ADR 0105, down to 28 px a line where that was 31, so a thumb still hits each. The menu is whole on a laptop's 1280 by
  600 px and a phone's 360 by 640 (`TestOwnerLightMenuFits`). On a phone of 320 by 568 it scrolls. From the button Menu in
  the head the same menu opens below the head and ends above the taskbar, where it covered the light before. It has less
  height there: it is whole on a phone of 390 by 664, and scrolls by 8 px at 360 by 640 and by 34 px at 1280 by 600.
- On a phone a premiere (ADR 0101) shows the light beside its Pause motion. Every other page of a phone shows the light
  alone in the tray.
- Every word of a page is one call of its network address (ADR 0102). An owner of three boxes with five open pages says 15
  a minute, of the 6,000 that an address has. An address that has spent them gets 429 for an Offline too, and the window
  then says that the server has not confirmed it.
- An owner whose computer joined a moment ago goes online with one press. One who comes back on the same computer within 90 days needs
  none. On a phone the form takes four presses where a password manager brings the key along, and typing where it does not.
- Whoever copies a browser's pass can show its owner as online for as long as they use it, where 30 days ended it before.
  Offline and Sign out end the status and leave such a copy good. A new owner key ends it at once. The pass opens nothing
  else.
- The browser's store holds the names of the owner's boxes until Sign out, also while offline.
- An older gateway refuses a pass on `POST`. A page of this release then goes on with the pass it has, and after Offline
  asks to sign in again within the first three minutes.
- A lost key stays a matter for the Sysop, as in ADR 0013. The form says so with a link.
- What a password manager does with the form was not tried by a test: a headless browser shows none of it.

## Options turned down

- **A smaller bar, or a line in the head.** It takes room on every page, on a phone most of all.
- **A person or a lamp as the picture.** The person came close to the mark of another messenger. The lamp's away and
  offline differed by a dark half alone.
- **The light goes with Offline.** Its owner would have to look for the way back in the Start menu.
- **The offer to go online beside the owner key and the question.** That is three tasks at once.
- **A pass without an end.** A browser that somebody gave away would stay signed in.
- **A code from the laptop to sign in on the phone.** It would spare typing the key, and needs a route of its own. It can
  come later.
