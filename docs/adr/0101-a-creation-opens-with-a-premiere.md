# 0101. A creation opens with a premiere

## Status

Proposed. It adds to ADR 0090 what the press that puts an entry in front does, and a fourth view on the desk.

## Context

A maker's creation that the steward puts in front stands on the Showcase as the others do, a little ahead. Sev wants
each of them to get an opening in the spirit of an old movie theatre, without anybody making an animation for it
([issue #481](https://github.com/economyofwisdom/communitytokens.org/issues/481)). The landing page has to stay as fast
as it is.

## Decision

- **A premiere is a page of its own,** `/showcase/NAME/premiere`. `web.PremierePage` writes it from what the maker sent.
  A shared link has one preview for each address, and here it is the premiere's own picture
  (`internal/preview/premiere.go`).
- **It is a cinema on the street of the landing page.** The figures walk past, the board lights up with the title and
  the maker, the doors open, and the maker's cover stands on a stage between two curtains. That takes five seconds.
- **The page is written as it looks at the end.** `premiere.js` runs in the head and sets the class `play` before the
  first paint, and the style sheet moves everything by that class. So the page is whole without a script, with reduced
  motion and for whoever paused motion on the site.
- **It plays on each visit.** Skip stands in the head from the first moment, and Escape and the keyboard's focus on a
  button end it too. The opening ends with its own animation.
- **It waits for its pictures and for the first look.** The first picture stands, with its doors shut, until the doors, the
  parade and the cover have arrived, and for three seconds at the most. They count from the first picture that the visitor
  sees, so a tab opened behind another one plays when somebody turns to it (`TestPremiereBehind`, in Chrome).
- **The board is as high as its words need.** A title may have 60 letters and a maker 60 more, in a frame that the drawing
  gives one height. `web/premiere_board.go` counts the lines from the widths of the letters and names one of a few
  heights, and `TestPremiereBoard` compares it with a browser for over six hundred pairs of titles and makers.
- **Each of the nine kinds has its words and its sign.** `Kind.Billed` says "A game by", and `tools/art/premiere.py`
  draws the sign that the parade carries.
- **The page says what the maker sent.** What the maker left out leaves no line. The button names the site that it opens,
  and says when the creation costs money. "Created with", up to 60 letters, is a new line of the makers' form that they
  may leave out.
- **The steward's press starts it.** The form that puts an entry in front has a tick, "Open it with a premiere", on from the
  start. For an entry that stands in front already without one the tick is off, so that a change of the days starts none.
- **The address outlives the time in front.** `showcase_premieres` holds a name and since when. The row stays when the
  days are over, since people have shared the link by then. It goes with the entry, once the 30 minutes of Undo are over, or
  when the steward presses "End the premiere". A live entry without the row sends the visitor on to its page, and an
  entry that is not live answers 404.
- **Four ways lead to it:** a sign "Premiere" on the card of a box that stands in front, "See its premiere" on the entry's
  page as long as there is one, the same button in the maker's own list, and the link that the desk gives the steward.
- **The desk shows it before the press,** as a fourth view beside Phone, Laptop and Its page. Frames there run no script, so
  it shows the last picture of the opening.

## Consequences

- The landing page, the shelves and the page of an entry load no file of the premiere. The sign is a few rules in
  `showcase.css`.
- The first version is for makers' entries, whose cover stands on the stage. A wide picture, shared computers, our own games and
  sound have no part in it.
- The sitemap leaves the premieres out: it names each entry's own page.
- An older release leaves the table and the new column alone, so a rollback loses neither. It also leaves the row of an
  entry that it takes down for good. When its maker sends the entry again and the older release approves it, the next
  deploy shows the old premiere, until the steward ends it.
- A visitor on a very slow line sees the opening begin without the cover, which then arrives while it plays or after it.
- The page, its style and its script weigh 14 KB packed, and its own art 7 KB. The rest is on the site already, and
  the city picture is the largest part of it.
- The footer is a template of its own in `frame.html`, since this page has a street of its own and still owes the
  licences and the credits of the map.
- A title or a maker in letters that the pixel font lacks, such as Chinese ones, stands on the page in a font of the
  visitor's. On the picture of a shared link the entry's name stands in for such a title, and the kind stands alone
  for such a maker, as ADR 0081 has it for the other pictures.

## Options turned down

- **The opening on the entry's page.** That page would carry the cinema for good, each visit there would begin with it,
  and one address has one preview.
- **Starting the opening at the end of the page.** The last picture would flash up before the first one.
- **An end by a timer.** It would be a second clock that has to agree with the one of the animations.
- **A wait for every file of the page.** The city and the fonts are its largest ones, and the opening reads without them.
- **A premiere for as long as the entry stands in front.** Links that people shared would lose it after 14 days.
- **A permanent redirect where there is none.** Browsers keep it, and the steward may start a premiere later.
