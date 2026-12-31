# 0070. A box's owner can show that they are online, apart from their box

## Status

Proposed. Amended by ADR 0104: a light beside the clock in place of the bar, Offline apart from Sign out, and a pass that
lasts 90 days from the last visit.

## Context

The dashboard and the Hero Profiles say which boxes are online. A box can answer
calls all night while its owner sleeps, so the box's status says nothing of the
person. April asked for the people (#436): "Box: online. Owner: away."

When someone is at their computer is personal. The site has no personal accounts
(#4), and a box's owner key is the one proof it has of who runs a box. The issue
left four questions open. The answers below are a draft for Sev to confirm in
review.

## Decision

- **Box owners first.** The box's owner key turns sharing on, at YourBox.exe on
  the box's Hero Profile. People without a box wait for #4.
- **Two statuses, online and away.** An owner who stopped and one who never
  started look the same: blank on the pages, and `owner_status` left out of the
  card. `personStatuses` in `internal/gateway/presence.go` and `statusOf` in
  `web/presence.js` define the set once, for chat rooms (#46) to share.
- **Everyone can see it**, and the switch says so before anyone presses it. It is
  off until then, in each browser on its own. A bar at the top of every page says
  what everyone sees, with I'm away and Stop sharing.
- **Memory alone.** The gateway keeps no table row, event or log line of a status.
  Its answers give no time or history of it, the network report leaves it out of
  the file it saves, and a restart clears it.
- **It ends by itself.** Each open page of the site renews the status once a
  minute, and the gateway forgets a page it has not heard for three minutes, by
  its own clock. A page that closes says so. Its word then holds for ten more
  seconds, so a step from one page to the next leaves the owner on the list. A
  goodbye that overtakes the page's first renewal holds that renewal back.
- **Quiet.** After ten minutes without input in any page of the browser the pages
  say away. After an hour they say goodbye and wait. A laptop that wakes counts the
  sleep as quiet: within the hour its pages say away, and later they stay silent
  until someone touches one. Opening or restoring a page is no input. An owner who
  pressed I'm away stays away when they come back, until they press I'm online: the
  button follows the choice they made, so its words hold still under a press.
- **Several pages and browsers.** The pages of one browser share the last input
  and the choice of away, so the latest one to speak speaks for all. Between
  browsers, online stands over away. Stop sharing ends one browser, at once: the
  gateway refuses a renewal that browser sent before the stop. When another browser
  still shares, the page says so. So does the bar of a browser that is away or
  quiet while another shows the owner as online: it says what everyone sees. A
  renewal's answer carries that, and a quiet page reads it from the box's card
  once a minute while someone can see the page.
- **A pass in place of the owner key.** `POST /api/presence` takes the owner key
  once and gives the browser a pass. The status starts with the first `PUT`, so
  when the pass is lost on its way the owner stays blank. `PUT` renews with it and
  `DELETE` stops. The pass sets this one status, opens nothing else and lasts 30
  days. It is `cts_`, a MAC, its end, a random name for the browser and the box's
  name. The MAC's key is the stored hash of the box's owner key, so the gateway
  stores no pass and checks one with two reads by primary key and no write.
- **It goes with the box.** A status belongs to the owner key that turned it on.
  A new owner key, a released name, a disabled box and a disabled key end the
  status and the pass. The status of a disabled key can show until the next
  renewal, or for three minutes when no page renews. A pass works again when its
  key is enabled again (ADR 0047). A box switched off by the steward keeps its
  card, so its owner can still show. The public list leaves test boxes out, and
  their owners with them.
- **Where it shows.** The card, the Hero Profile and the dashboard's People online
  window, which reads the same list of cards. The status is read on every request,
  outside the two-second cache of the cards' totals, so a stop shows at the next
  refresh. The MCP tools leave it out.
- **Bounds.** 120 starts and renewals a minute for one box, then 429. A stop has no
  limit. One box holds at most 8 browsers of 32 pages, and the entry that would end
  first makes room.
- **One gateway.** A page talks to its own gateway, and each city's gateway knows
  the owners of its own boxes.

This extends two records. ADR 0041 kept `localStorage` to the messenger: from here
`web/presence.js` uses it too, for the pass and the time of the last input, and
owner keys stay out of it as before. ADR 0005's `cts_` prefix now also marks the
pass, a secret a browser holds, so the secret scanner's rule for it applies.

## Consequences

- The site says who is here while a page of it is open. An owner who works all day
  in another program shows as away, then blank.
- As with anything public, a visitor could poll the cards and write down what they
  see. `/api/boxes` also answers pages on other sites (ADR 0060).
- Whoever holds a browser's pass can show its owner as online for up to 30 days.
  A new owner key ends that.
- A script injected into the site could read the pass. The Content-Security-Policy
  is the guard, as for the messenger's session key.
- A deploy blanks every status until each open page renews, within a minute.
- In a browser that refuses storage, sharing works in the page that turned it on.
- The dashboard's one-screen layout runs about 60 px past a 1080 screen for an
  owner who shares, since the bar takes a row.

## Options turned down

- **The owner key in browser storage.** It opens a box's figures and settings. ADR
  0041 keeps it out.
- **The owner key on every renewal, from one page's memory.** The status would end
  with that page, at the first link followed.
- **Passes in the gateway's memory.** A deploy would turn everyone's sharing off.
- **A table.** Rows with times are a history of when people were at home.
- **"Last seen" for people.** It tells when someone left.
- **Status from the box's agent.** The agent runs while its owner sleeps, which is
  the confusion the issue describes.
- **The box's name in the route.** Caddy keeps no access log and does log a request
  it fails to pass on. `/api/presence` names nobody in such a line.
