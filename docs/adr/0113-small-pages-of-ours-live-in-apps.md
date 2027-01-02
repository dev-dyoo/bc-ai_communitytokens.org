# 0113. Small pages of ours live in apps/, each on an address of its own

## Status

Proposed. It amends ADR 0077: a film of ours stands on the Showcase beside the games
and the app.

## Context

First Light is a film of one minute that a browser draws and plays: one page, one sheet
and two scripts, about 100 KB as a single file. On 1 January 2027 Sev asked for a pull request
"to show this World Engine demo", "maybe at our own
first-light.app.communitytokens.org", and for a preview "world-class like the other ones
we have". The rulings stand in the plan's ledger (`2027-01-01-first-light-demo`, R1 to R7).

The seven games and apps on the Showcase live in repositories of their own. Most of them
ask a model while they run, so they have a server with a key. First Light asks nobody while
it plays. A community computer wrote its one line before.

Two rules of this site stood in the way of a page inside the gateway. Its policy lets a
page load scripts from the site alone and show no style written in the page, and its tests
read every page as part of the site: the frame, the fonts, the sizes of the words.

## Decision

- **A page of ours that needs no server and no key may live in `apps/<name>/`** of this
  repository: the page in `web/`, its stack and its deploy script in `hosting/`, a test
  beside it, and a README. The first is `apps/first-light/`. What needs a key or a server
  keeps a repository of its own.
- **Each has its own address,** `<name>.app.communitytokens.org`, served as plain files
  from S3 through CloudFront, as the other apps are. Its policy names what the page loads
  and allows no more.
- **The gateway holds the box alone.** `web/entries.json` has the entry, as ADR 0077 says,
  and `web/img/showcase/` the pictures. The script that draws them from the film stands
  beside the film, in `apps/first-light/art/`.
- **First Light is a film on the shelf of creative media.** It is the first work of our own
  there. It stands in a box as all of ours do, says Watch, and wears the strip "Made with
  community computers", since one of them wrote its line. Where a game's page says "Thinks
  on" and "Who thinks", its page says "Made with" and "Who helped". The entry names kinds of
  computers and no volunteer's box. The film thanks the five computers of the trial by name,
  which Sev allowed on 1 January 2027.
- **First Light stands second of ours, behind Vancouver Pixels.** It first stood last, where
  the landing page left it out on most days. Sev asked for it further forward on 1 January
  2027, so that the front page shows it.
- **Its page says of the trial what we know:** five computers answered, and an AI model on
  one of them wrote the line. The entry has a heading of its own for that (`stepsTitle`),
  where an app says "One question, one answer".
- **The order of a release:** the page is deployed first, with Sev's yes. Then the pull
  request is merged, and then the gateways are deployed. So the box leads to a page that is
  there. To take an app down, the gateways go first and the page last.
- **Words about it:** "the first piece from our work on a world engine" is the most that is
  true. The film was made without a world engine.

## Consequences

- A change to the film takes two steps: the pull request, and a run of its own deploy
  script. A deploy of the gateways leaves the film as it is.
- The repository's checks cover the app: the secrets stage, the lints for its shell script
  and its Go test run with the rest.
- The film's size stands on its page and on its box. Tests hold the first to the file and
  the second to the first.
- The pictures of the box are drawn from the film's own script, so a large change to that
  script may stop `apps/first-light/art/draw.py`, which says which line it misses. It needs
  Chrome, which draws without the graphics card there, so that each run gives the same files.
- With eight entries of ours the landing page has more boxes than two full rows hold. Its
  rule of full rows (`web/home_page.go`) leaves out the last of ours: Wisdom Orb where the
  empty box stands alone, and Project Picket too beside one box of another maker. The button
  under the shelf counts them among the "more creations".
- Another stack on AWS has to be kept.

## Options turned down

- **The film as a page of the gateway.** Each change to it would wait for a deploy of three
  gateways, and the site's policy and tests would bend for one page.
- **A repository of its own.** It would hold four files, and need its own checks, licence
  and guard.
- **The box links to an artifact or to a video.** The film is drawn live by the device of
  whoever watches, and the address should be ours.
- **An entry sent through the form for makers.** It would have no page with art of its own,
  and the steward would approve our own work.
- **The category "interactive experience".** The visitor presses Play and watches.
- **A tape, as the films of other makers stand.** All of ours stand in boxes, and the lit
  front is where the art shows best.
