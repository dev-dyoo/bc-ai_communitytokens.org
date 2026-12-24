# Badges and icons: design

Date: 2026-12-11. Status: approved approach (Sev, 2026-12-11); design awaiting Sev's review.

Update 2026-12-11: Sev moved the Genesis Member deadline to the end of 31 December 2026, Vancouver time. The text below keeps the earlier 16 December date as history.

Update 2026-12-23: eleven more rule badges and new art for the modality stickers (#407), after April's badge sheets (#148). See "The first set from April's sheets" below. Later that day three badges for speed, calls without a failure and time online joined them (#392). See "Performance badges" below.
## Intent

Sev wants a standard library of pixel icons and 88×31 badges in Ryan's late-1990s look, reusable across the project, and badges awarded to producers on their cards. Ryan's two mock-ups ("Community Membership Badges" and "Pixel Icon Library") set the look. The badges recognise what a producer has contributed, from data the site records, and the room sees them at the Vancouver AI Meetup on Wednesday 16 December 2026. Badges for every person, consumers included, need a person record first and are issue #27.

## Goals

- An icon library that extends the site's existing pixel set (logo, bunny, bear, critter, the four step icons, the Economy of Wisdom logo), textless, consistent, listed in one manifest.
- A badge library: 88×31 badges composed in code from a manifest, so every label is spelled right, every badge matches, and a new badge is one manifest entry.
- Awards on producers' boxes: rule badges the gateway computes from what it records, and admin badges Sev grants over SSH. Every award is logged.
- Badges on producers' cards, a /badges page that lists the library and how each badge is earned, and an embeddable image per badge for a producer's own site.

## Non-goals

- Badges for consumers or any person without a box (#27).
- Badges or icons for features the site does not have: Wisdom Wallet User, Community Token Holder, Liquidity Provider, Validator, wallet, coin and token icons, chain and block icons. They return with #1, #6 and #27.
- Badges named for a person (the mock-up's "April" and "Sev"). The bunny and bear stay in the icon library as mascots.
- Any monetary value, ranking or leaderboard.

## Anti-goals

- A badge that claims something untrue: a rule badge means its rule was met, so an admin cannot grant a rule badge by hand.
- A misspelled or blurred label.
- A badge that reveals anything about prompts, answers, keys or addresses.
- Third-party code, an HTML sink, an inline script, or a page that loads slower in a way a phone notices.
- Anything that puts Wednesday's demo at risk: the feature ships behind the same gates and reviews as the rest, or it waits.

## Constraints

- House prose rules on every visible word, Canadian spelling.
- No outside company is named, and no outside mark is drawn. The mock-ups' green invader is Taito's character: our critter takes its place. No Microsoft marks (ruling T7c).
- CSP `script-src 'self'`; createElement and textContent only; web/sinks_test.go and `ourScripts` stay in force.
- Fonts are the self-hosted OFL fonts the site already ships (Pixelify Sans, VT323).
- Icon art is generated with gpt-image-2 the way the site's existing art was: the key is read in-process from the Economy of Wisdom repo's .env and never printed; art is drawn on white and the white cut with the border flood fill (alpha2).
- The demo plan's Global Constraints and the gates hold: ./check.sh, lint at zero, the coverage floor, browser tests.

## Approaches

1. **Composed in code (chosen by Sev).** The image model draws textless icons once; a program composes each badge from a manifest: bevelled frame, theme colour, icon, label in the site's pixel font. Labels are always right, every badge matches, regeneration is byte-for-byte.
2. Drawn whole by the image model, as in the mock-ups. Fastest to start; the model misspells small labels and each badge differs.
3. Built in the page with CSS. Crisp at any size; nothing a producer can embed elsewhere as an 88×31 image.

## Design

### Icons

- Each icon has a large cleaned source (for display at 64 to 256 px, like the existing mascots) and a true pixel master at 24×24 for badges, made by sampling the generated art on its pixel grid and reducing it to the site palette. The masters must read clearly at 1× and 2×; a reviewer looks at every one.
- The existing icons gain 24×24 masters the same way.
- Manifest `web/img/icons/icons.json`: id, group, alt text, file names and sizes, and the hash of the prompt that drew the source.
- Groups and icons for v1 (Ryan's sheet, less the exclusions above): mascots (bunny, bear, critter, cat, husky, robot, smiling computer); compute (GPU card, stacked GPU cards, GPU chip, AI chip); servers (server stack, server tower, rack row, data centre hall); network (globe, linked computers, antenna, cloud upload, cloud download); contribution (hand with seedling, gift, star, trophy, medal); status (online, busy, offline, idle, verified); people (group, person, person joining, community, chat); data (database, database with shield, document); tools (code window, tools, flask); marks (Community Tokens logo, Economy of Wisdom logo). Plus one wide Vancouver skyline banner (Harbour Centre, the Science World dome, the North Shore mountains) for the /badges page.

### Badges

- Manifest `internal/badges/badges.json`, embedded in the gateway: id, label (one or two lines), icon id, theme (cobalt, purple, teal, gold, black, from the mock-up frames), kind (`rule` or `admin`), the sentence that says how it is earned, and the rule's parameters.
- A Go program in tools/ composes `web/img/badges/<id>.png` at 88×31, plus `@2x` and `@4x` by nearest neighbour. The outputs are committed; a test regenerates them and compares bytes.
- The v1 set:

| id | Label | Kind | How it is earned |
|---|---|---|---|
| compute-provider | Compute Provider | rule | The box answered its first call (a 2xx ledger row). |
| genesis-member | Genesis Member | rule | The box was enrolled by the end of 16 December 2026, Vancouver time. |
| gpu-contributor | GPU Contributor | rule | The box's card reports a GPU. |
| network-node | Network Node | rule | The box has been online for 24 hours in total. |
| public-ai-supporter | Public AI Supporter | rule | The box has answered 100 calls. |
| eow-founder | EoW Founder | admin | Granted by the Foundation. |
| community-builder | Community Builder | admin | Granted by the Foundation. |

### Awards

- Table `badge_awards (box, badge, awarded_at, source, note)`, one row per box and badge. `release-name` deletes a box's awards with the box; re-enrolling the same box keeps them.
- Rule badges are checked in one place in the gateway: after a ledger row is written (first call, 100 calls), when a card arrives (GPU), when a connection closes and on a 10-minute sweep (online hours), when enrollment is confirmed (Genesis), and once at start for every box. Awards are idempotent. An earned rule badge stays earned.
- Admin: `ct-gateway admin award BOX BADGE [NOTE]` grants an admin badge; `revoke BOX BADGE` removes any badge; `badges BOX` lists a box's awards. A rule badge cannot be granted by hand.
- Each award writes a `badge_awarded` event to the journal, and Recent Activity shows "sev earned Compute Provider" under the same rules as box events (test and disabled boxes hidden; the same age window).

### Display

- `/api/boxes` and `/api/boxes/{name}` gain `badges`: id, label, how it is earned, awarded_at, in award order. `/api/badges` lists the library.
- Cards on the landing page and the dashboard show a row of earned badges at 88×31 (2× on dense screens). Each badge is a link to `/badges#<id>` whose accessible name says the label, how it is earned and the date.
- `/badges` is a page in the site's window style (with the window buttons): every badge with its image, label, kind and how it is earned; the embed snippet per badge with a Copy button; the icon library by group; the skyline banner. The site nav and the dashboard link to it.
- Embed snippet: an `<a>` to the producer's card wrapping an `<img>` of the badge with width, height and alt. The image is served from `https://communitytokens.org/img/badges/` with long caching.

## Answers to the builder check

- **What ships for Wednesday.** The seven badges, the icons they use, the awards, the badge row on dashboard cards, and /badges with the seven badges and the icons made so far. The rest of the icon library follows the demo if it does not fit before the Tuesday 15 December 18:00 freeze. Every part that ships passes the gates.
- **The look.** Ryan's two mock-ups are kept beside the site's art sources in the demo plan's workspace (`art/mockups/`), outside the repo, because one draws an outside mark. The badge frames take their colours from the mock-up frames; the new theme colours join the palette in web/style.css.
- **Cards.** Badges show on the dashboard's cards. The landing page has no producer cards and gains none.
- **Calls that count.** Rule badges count calls answered with keys other than the box's own owner key, and leave test rows out, so a producer cannot earn a badge by calling its own box.
- **GPU Contributor.** The card reports a GPU the engine uses. Apple Silicon's GPU runs the model in Ollama, so every Mac producer earns it.
- **Revoking.** A revoke sticks: `badge_awards` keeps a revoked row, and the rules skip it. `award` on an admin badge restores it.
- **Award dates.** An award carries the time its rule was first met, as far as the records show it (the first counted 2xx row, the 100th, the box's enrollment, the card that first reported the GPU, the moment the online total passed 24 hours); otherwise the time the gateway found it. Awards found on the first start write their journal events with those times, so Recent Activity's window shows only the recent ones.
- **Art sources.** The generator and the flood-fill cut used for the existing art are in the demo plan's workspace (`art/pixel/gen_pixel.py`, `art/pixel/alpha2.py`); new icons follow the same prompts' style.
- **Review of the icons.** A reviewer checks every 24×24 master and every badge at 1× and 2×; Sev sees /badges in screenshots before the deploy.

## Left to the builder

The grid-sampling method for the 24×24 masters; how the pixel font is rasterized for crisp 1× labels; exact colours within the site palette; layout details inside the look; where in the gateway the rule hooks sit, as long as they share one function.

Chosen for the composer (plan Task 2, 11 December 2026):

- **Labels.** Pixelify Sans at its own pixel size. The font draws each glyph as squares about 92 units wide; `tools/cmd/badges` reads each outline from the font file and takes one pixel per square, sampled at its centre, so a label has no antialiasing. Capitals are seven pixels tall, letters stand one pixel apart and words three. VT323 at that size is ten pixels a letter, too wide for the badge.
- **Frame and face.** The Windows 98 raised bevel in the site's colours (white over black outside, light over shade inside) around a face in the theme colour. The gold theme follows the mock-up's EoW Founder: a black face, with gold in place of light and shade on the inner ring. Cobalt and black come from the palette; purple `#5a1fa8`, teal `#006e6e` and gold `#f0c000` join `web/style.css`. The gold pixels of the mock-up's EoW Founder frame average hue 45 degrees and lightness 50 per cent, and `TestSheet` holds gold within 10 degrees and 10 points of that. White labels reach 4.5:1 on each face, gold reaches 12:1 on black, and every icon master shows on each face, a tenth of its pixels at 3:1 or more.
- **Themes.** As in the mock-ups: Compute Provider and GPU Contributor teal, Genesis Member black, Network Node and Community Builder purple, Public AI Supporter cobalt, EoW Founder a black face in a gold frame. The composer leaves out the mock-up's gold laurels on EoW Founder and Genesis Member.
- **Caching.** Badge images are served with `Cache-Control: public, max-age=604800`, a week. Their addresses carry no version, so a corrected badge reaches every embedding page within the week.

Chosen for the awards (plan Task 3, 11 December 2026):

- **Where the rules run.** `Gateway.checkBadges` decides every rule badge for one box and skips a badge the box has a row for, revoked rows included. The proxy calls it after a served call outside the tests, the hub after it saves a card and after a connection closes, enrollment after Confirm, and the sweep for every box: once in the background when `serve` starts, then every 10 minutes on the hub's clock. `Hub.Close` stops the sweep and waits for a pass under way.
- **Calls.** A call counts toward Compute Provider and Public AI Supporter when its row is 2xx, not a test row, made with a key other than the box's owner key, and made since the box was created, so a box that takes a released name starts at none. Calls are ordered by when they finished, the call's own time in the journal: its start plus its duration, to the millisecond. The ledger keeps a call's start in whole seconds, so the rules read the journal's time; calls from before the journal began carry the whole-second start plus the duration. Each badge dates from the moment its first or 100th counted call finished.
- **Genesis Member.** Enrolled means the box's row was created (the first Confirm; a re-enrollment keeps it). It counts when that time is before the start of the day after 16 December 2026 in the embedded Vancouver zone.
- **GPU Contributor.** The card reports a GPU when it names one or counts its cores. The award dates from the Confirm of the first enrollment since the box was created whose card reported a GPU. Confirm sets a confirmed enrollment's expiry to its own time plus the 10-minute token window, so that time is the expiry less 10 minutes. Without such an enrollment the award dates from the moment the card that reports the GPU arrived.
- **Network Node.** Connection durations are summed as the card's hours online sums them: two connections that overlap while an agent reconnects both count. The award dates from the moment the sum reached 24 hours.
- **Revoke and release.** A revoke sets the row's revoked time and deletes the award's `badge_awarded` event, so Recent Activity never reports a badge the box no longer holds. An admin `award` of a revoked admin badge restores it with a new time and a new event. `release-name` deletes the box's award rows, revoked ones included, and their events.
- **The journal.** The events table's CHECK gains `badge_awarded`. SQLite changes a CHECK only by making the table again, so the first start rebuilds it with every row and id and keeps the highest id ever given. A second index, on box, kind and time, finds a box's calls in the order they finished. Award times are stored in milliseconds, as event times are. Activity leaves `badge_awarded` events out; the activity line, its age window and the badge id it needs belong to plan Task 4.
- **Admin.** `badges NAME` lists every row in award order, as `id (rule|admin) awarded <UTC time>`, then `, revoked <UTC time>` and `: <note>` where they apply.

Chosen for the display (plan Task 4, 11 December 2026):

- **Cards.** `/api/boxes` and `/api/boxes/{name}` carry `badges`: id, label, how_earned, awarded_at, image and image_2x, in award order, revoked ones left out. They are read with the card's other whole-table figures, at most once every 2 seconds. A test box's card carries none, though the rules award test boxes as any other, and an award of a badge the manifest no longer lists is left out. The dashboard sets the row as the card's first fact at 88×31, the 2x file on dense screens, and hides it when the box holds none. Each badge links to `/badges?box=<name>#<id>`; its accessible name and tooltip read "Compute Provider. The box answered its first call (a 2xx ledger row). Awarded 11 December 2026."
- **Recent Activity.** A `badge_awarded` event carries the box, the badge's id and its label; the note, the source and the location stay out. Its line reads "sevslaptop received the Compute Provider badge". The site's wording rules keep the word "earn" out of every file in web/ (`TestPageCopy`), so the line says received. Badge events keep the 24-hour window of box events and hide test and disabled boxes.
- **`/api/badges`.** The library in manifest order: id, label, kind, how_earned, image, image_2x and image_4x. It names no box.
- **`/badges`.** Two windows. Badges: each entry has its image at 176×62 (the 4x file on dense screens), its label, a "Rule badge" or "Foundation badge" tag, the how-earned sentence, and the embed code with Copy. Icon library: read from `icons.json`, grouped in this design's order, each master at 96 px with its alt text and id. Task 1 drew no skyline banner, so the page has none.
- **Embed code.** `<a href="<site>/dashboard#<name>"><img src="<site>/img/badges/<id>.png" width="88" height="31" alt="<label>"></a>`, where `<site>` is the page's own origin: `https://communitytokens.org` in production, where www redirects. The link is `/dashboard#<name>`, the card address the agent prints and the dashboard scrolls to. The plan's `#box-<name>` is the card element's own id, which `scrollToCard` leaves to the browser, and the browser looks for it before the cards arrive, so that link opens the dashboard at the top. Without `?box=`, or with a value that is no box name, the code holds YOUR-BOX in its place.
- **Nav.** The landing page's menu bar and the dashboard's buttons link to `/badges`.

## The first set from April's sheets

Added 23 December 2026 (#407). April designed the sheets, and Sev approved this set and its artwork on 23 December 2026; April's own review is still to come. Each icon is redrawn by hand (`tools/art/README.md`). The nine earlier badges keep their images, labels, ids and rules.

| id | Rule | Reads | On record since |
|---|---|---|---|
| ai-worker | 1,000 counted calls | the ledger and the journal | the first call |
| image-generator, video-generator, voice-generator, transcribe-bot | a counted call of that kind | `usage.media_kind`, which the gateway sets from the answer it relayed | the release that brought media units (13 December 2026); a recording of unknown length, this release (ADR 0014) |
| cuda-runner | an NVIDIA GPU, and a counted call | the card: `gpu_vendor`; on a card from an older agent, a GPU named on Linux or Windows, where nvidia-smi was the one source | the first enrollment |
| multi-gpu-operator | two or more GPUs, and a counted call | the card's count, read as the shared totals read it | the first enrollment |
| memory-contributor | 64 GB of memory or more, and a counted call | the card's figure: 64, or 62 on Linux | the first enrollment |
| seed-recruiter, network-weaver, growth-ambassador | 3, 10 and 15 activated referrals | `boxes.referred_by`, counted as Friend Bringer counts it | the invite link (13 December 2026) |

- **Dates.** Each badge dates from the moment its rule was first met. A hardware badge needs two facts, so it dates from the later: the Confirm of the first enrollment whose card shows the hardware, or the first counted call. Hardware that arrived with a later card dates from the check that found it. The start sweep awards what the records already show.
- **Memory.** The Linux kernel keeps some memory back and reports the rest, so a Linux computer with 64 GB fitted shows 62 or 63 GB on its card. It counts from 62; macOS and Windows count from 64.
- **GPU errors.** nvidia-smi can print an error in place of a list, and agents up to 0.1.21 sent that text as a GPU. CUDA Runner and Multi-GPU Operator count the GPUs left once those texts are out (`proto.NVIDIAError`). From 0.1.22 the agent drops them, and all output of an nvidia-smi that exits with an error. GPU Contributor's rule stays as it was.
- **Words.** A counted call is one made with a key other than the box's own, the owner key its producer got at enrollment. The sentences say that and no more: a producer who calls their own box with a second key counts too, and the gateway cannot tell.
- **Recordings.** A transcription counts once the gateway sees a transcript, with or without a length. Two kinds stay off the record: streamed transcripts and JSON answers over 1 MiB, which the gateway cannot check. Rows from before this release with no length carry no kind, and what they were cannot be recovered.
- **Left out.** Compute Novice has Compute Provider's rule, the first counted call. Compute Pooler needs a record of which calls the pool sent, and the ledger row is the same for a pool call and a direct one. RDNA Runner and Xe Runner need an AMD or Intel GPU the agent detected, and the agent looks for NVIDIA's on Linux and Windows and reads a Mac's by name alone. The performance badges came next (#392), in the section after this one.
- **Media badges and stickers.** A sticker says what a box can do now and goes when the box stops offering it. A media badge says the box did it, with the day, and stays. Stickers have cut corners, a dithered ground and a bold label, and stand under "Can do"; badges are square and stand under "Badges".
- **Stickers.** Chat Buddy, Pixel Creator, Sound Crafter and Film Maker replace the four 98 designs. Ids, file names, sizes, labels and meaning stay, so cards, the README and embedded images show the new art.
- **Reads.** The rules run after every served call on the store's one connection, so the gateway keeps a tally of each box's counted calls in memory (`internal/gateway/tallies.go`): when the earliest 1,000 finished, and the first of each media kind. It walks a box's calls once after it starts, 5,000 at a time, and then reads only the journal rows written since the last check. A check after a call reads one page at most, about 4 ms. The start sweep reads on to the end, and the 10-minute sweep picks up whatever a check missed. The recruiting rules read each friend's tally, and wait while one is still being read, so their dates are right.
- **Transcribe Bot's B.** The label font's B reads as a G in "Bot". That label sets a B with square corners. The nine earlier badges keep the font's.
- **Many badges.** A card shows 8 badges and a leaderboard row 6 icons. A box that holds more shows the first by `show_order`, still in award order, then a link, "+4 more", to its hero profile, which shows every badge. The order puts the Foundation's badges first, then Genesis Member, then the hardest to come by; a badge that another on the same count goes beyond comes after it. A player's class on the leaderboard comes from the same badges as before.

## Performance badges

Added 23 December 2026 (#392). Sev approved the three rules and the plan (`docs/superpowers/plans/2026-12-23-performance-badges.md`); April's review of the artwork is still to come. ADR 0059 records what they tell the public: the badge and when it was awarded, with no figure. The page shows the day beside the badge; the API and Recent Activity show the moment.

| id | Label | Rule | Reads |
|---|---|---|---|
| speed-tuner | Speed Tuner | Of the box's last 100 served chats that report their tokens, at least 90 took 10 seconds or less for a standard answer of 300 tokens | the ledger, through the score's reader |
| clean-streak | Clean Streak | 100 calls in a row served, with no failure of the box between them | the same |
| uptime-hero | Uptime Hero | Connected for at least 95% of the time over 7 days in a row | `connections` |

- **Fairness.** The 100 calls of the first two come from at least 3 keys. The box's own calls and test calls are left out. An image, speech or video box can hold Clean Streak and Uptime Hero.
- **A standard answer** weighs a call's time by its length, as ADR 0058 does. The time runs from the box's slot, so the queue is outside it.
- **A streak** ends at a failure through the box, one the pool covered included, and at a row from before failures were recorded. A cancelled or abandoned chat, a 429 and a caller's bad request leave it as it is.
- **Seven days** all lie after the box was enrolled, and overlapping connections count once.
- **Dates.** Each badge dates from the end of the call, or of the 7 days, that first met its rule. The rules follow the score's last read of the ledger, and the 10-minute sweep picks up what a check after a call missed.
- **Order.** On a full card the three stand after AI Worker and ahead of the hardware badges.
- **Artwork.** The speed gauge, the shield and the heartbeat monitor, drawn by hand (`tools/art/README.md`). The faces are teal, cobalt and purple.
- **Left out.** Good Handoff needs a record the ledger lacks. Back Online would tell the public that a box had done badly.

## Calls made for Sev to check

- The seven badges, the 100-call and 24-hour thresholds, and the Genesis deadline at the end of demo night.
- Rule badges stay earned once earned; admins grant only admin badges.
- A revoke takes the award's event out of the journal, so Recent Activity drops the line.
- Recent Activity says "received the Compute Provider badge" where this design said "earned", under the rule that keeps "earn" off the site.
- The embed code links to `/dashboard#<name>`, the address that reaches the card, where the plan wrote `#box-<name>`.
- Wallet, coin and chain icons and the personal name badges wait for #1, #6 and #27.
- GPU Contributor's layout. "Contributor" is 63 pixels wide in the label font, and the column beside the 24-pixel icon holds 57. The composer sets that line across the badge under the graphics card and lifts the card to the top of the face; the other six badges set both lines beside the icon. A label whose lines fit the column would match the rest.
