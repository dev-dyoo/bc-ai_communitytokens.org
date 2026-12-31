# 0082. Every page stands in one frame

## Status

Proposed. It amends ADR 0077: shadows and gradients are for every page in the frame, and the
pause of motion is kept for all of them. It amends ADR 0079: on the landing page too a window
that fills the screen leaves the taskbar in sight. Every page of the site stands in the
frame, the messenger among them, and they go live together in one pull request.

## Context

The Showcase (ADR 0077) and the landing page (ADR 0079) have a look of their own: a city at night,
grey windows on lit walls, a taskbar with a Start menu, a street at the foot. The dashboard, the
badges, the leaderboard, the heroes, BrowserNode.exe, Support and Security keep the flat windows of
`style.css`, each with its own copy of the head, the menu and the footer, and the menus differ from
page to page. Sev approved drawings of all of them in the new look on 28 December 2026 and wants it
soon, so several people build pages at the same time.

The two looks had grown apart in their files as well. The parts that the Showcase and the landing
page share stood in `showcase.css` among the shelves, and each page wrote its own taskbar. In a
window that filled the screen the taskbar was out of reach, and the Showcase put a second bar over
its first one for a window that somebody closed.

## Decision

- **One frame writes every page.** `web/frame.html` has the head of the document, the head of the
  page, the Start menu, the street, the footer and the taskbar. A page says what it is in a `Frame`
  (`web/frame.go`): its path, title and line, its sheets and scripts, the parts in the taskbar, the
  wall behind it and who stands on the street. Its own file holds `<main>` and whatever stands
  beside it. A page that stays the same hands both to `stand` in a file of its own, such as
  `web/security.go`, and the site's handler adds the tags of the preview (ADR 0080). The landing
  page and the shelves, which the gateway writes for each request, use the same `Frame`.
  A page may name scripts that run ahead of its sheets, as the landing page does to take an invite
  out of the address (ADR 0086).
- **The figures come first.** A page with figures on its first screen names the one or two addresses of the API
  that they come from (`Early` in its `Frame`). The browser asks for those with a preload as soon as it has the
  page, and the page's scripts, which waited behind the sheets beside the pictures, come with the sheets. The landing
  page, the dashboard, Heroes, the messenger and BBS.EXE do so. `TestFirstVisit` holds back every script until the page has
  asked, and every picture and every other answer until the figures show, so it needs no clock. A box's own address
  has none of the site's API, so the messenger there asks for nothing early (`TestEarly`).
- **Each early answer serves one call.** The engine of Safari hands it over only to a call without CORS and without a
  cache mode, and otherwise asks the gateway a second time. So the link has no `crossorigin`, and `call` in
  `web/common.js` and `getJSON` in the messenger make the first call to such an address in that form. The gateway forbids
  a browser to keep any answer of its API, so the form brings up no old one. A tab that opened in the background throws
  its early answers away when somebody comes to it, and asks anew (`TestFirstVisitLater`).
- **A font that arrives moves no line.** Until the two pixel fonts come, a font of the visitor's own stands in for
  each, drawn as wide and as high.
- **The places are one list.** The head has seven of them, without the page one is on, and
  behind a groove the two for giving and for help (ADR 0089) on every page. Those two stay in sight
  where the others fold. Beside all the links the name of the page stands under that of the site. The
  Start menu has all sixteen (the questions joined with ADR 0095, and BBS.EXE with ADR 0105), each with its picture,
  and marks the page.
- **A window's own size waits.** A page may give a window a margin, a width or a height; the frame
  sets them aside while the window fills the screen.
- **`frame.css` draws what pages share,** and each page adds one sheet of its own. A class in it
  means one thing everywhere: the entries' `.floor` and `.facts` have become `.planks` and
  `.traits`, and the Showcase's `.led` has become `.hub`. `frame.js` has the behaviour: the pause,
  the tabs, the clock, the count of computers and which part is in front.
- **Shadows and gradients are for every page in the frame.** `style.css` still has neither, and it
  goes when the last page has left it. `TestShowcaseSheets` finds the new sheets by itself and holds
  them to the other rules: motion only for visitors who take it, and files from this site alone.
- **Text is 16 px or more, and 20 px on a screen from 1920 px on.** The sheet sets the root once,
  and sizes are in rem. The shelves of the Showcase keep 16 px there, and
  their head, menu and taskbar are drawn a quarter larger, so they stay in their places from page to page.
- **On a phone the Donate image leaves the head,** and Support Public AI in the Start menu leads there. The
  landing page still has the image in its head between 375 and 700 px.
- **The operator's line stands in the footer.** The head has the name of the page in its place. The
  licences, the line on receipts, what a token is, our official accounts, the credits for the map data and the
  Foundation's logo are on every page, and the partners (ADR 0027) on the landing page alone.
- **Windows live beside the taskbar.** A window that fills the screen ends above it. Start, the menu
  and the parts work, a part of that window scrolls inside it, and a link to any other part restores
  the page first. Escape closes an open menu before it restores the window. A closed window comes
  back from the taskbar, from its place there or from a button that stays as long as it is closed. A
  rolled-up window still stands on the page and has no button. A page without the frame has the bar
  of minimized and closed windows as before.
- **The pause of all motion is one setting for all these pages,** under the name it had
  (`ct.showcase.paused.v1`), so whoever paused the Showcase finds them still. The security page says
  so in words that hold while pages move over.
- **A page is found by its frame.** The tests take the framed pages from the site itself and check
  each one: ids, headings, links of the taskbar, widths from 320 to 2560 px, contrast, weight, windows,
  the menu, the pause, and an owner's status in the head. `web/pages_test.go` has what the tests know of each
  page in lines of its own, and `web/web.go` embeds each page on a line of its own, so work on two
  pages meets in no line.
- **Security is the first page to move.** Its words are the ones it had, less the colon after each
  bold lead that has become a heading, and with a new sentence on the pause.
- **The messenger is a house at night.** Each assistant is at home behind a lit window, and the one that somebody
  picked has a lime line to the chat. Until a visitor has a key the start has the whole screen of a phone, with its
  button in sight at 360 by 640, 375 by 553 and 320 by 568 px without a swipe (`TestMessengerPageStart`). It names the
  computer that somebody chose, or says that none is online. After it a phone shows the conversation and the composer;
  the box, the model and the key lie on a sheet above the taskbar, with the page's answer to a wrong key, and Options
  and About are windows over the page. The conversation lives in the tab, so while there is one the head and the menu
  open their pages in another tab.
- **On a low screen the messenger keeps every control.** At a height of 500 px or less, as on a phone held sideways or
  a laptop at 200 % zoom, the names of the assistants stand beside the chat and the same sheet has the box, the model
  and the key. The taskbar goes away for the keyboard of a phone alone (`TestMessengerReachLowScreen`). An open room
  takes one line on a phone (`TestMessengerReachRoom`).
- **A room of the messenger goes on to the right.** Its picture is 360 pixels wide and stands three or four times as
  large behind an empty conversation. On a screen from 1101 px on its wall and its floor go on in a second picture
  that repeats, drawn with the paper, the boards and the light of the first. A maximized chat needs it
  from 1103 px on, and any other from 1467 px (`TestMessengerRoomFills`, 1024 to 2560 px).
- **A chat begins without a key.** Chat on a card of the dashboard and on a Hero Profile leads to
  `/messenger?box=NAME`, where a visitor starts with a session key for 24 hours (ADR 0041) and that computer is chosen.
  A computer's own address takes an API key, and its lime button leads to the same place. For a computer that takes
  vouched keys only, or that does not chat, both say so ahead of the start, and another computer answers
  (`TestMessengerReachPromises`).
- **Whoever writes before the start is led to its card.** The focus goes to the card and leaves its button alone, since
  the Enter that sent the message, held a little longer, would accept a notice that nobody has read.
- **Whoever takes no motion gets no button to pause it.**
- **On Support a computer has as much room as money.** Two halves of one size stand side by side, each
  with its billboard, its window and its big button, and the lime button of the page is the one that
  begins sharing. Time has a window of its own, with three ways to begin. One line tells whoever looks
  for help where to write.

## Consequences

- A change to the head, the menu or the footer is one edit, and shows on every page in the frame. A
  fault in it does too.
- Every page has moved, so no page loads `style.css`. The file stays for one more change, since the badge composer,
  the art tools and the test of the icons read its palette.
- The Start menu has the same sixteen places on every page. On the landing page the button that stands for the row of
  links on a narrow screen opens that menu too, so the site has one menu. `showcase.css` still sets back a few values
  of the frame for the shelves.
- The messenger is served on box addresses as well, where `/` and `/_/` are the messenger's and every other path is
  the API's. `web/messenger.go` writes the page once for the site and once for a box: there it takes each file of the
  frame from `/_/`, and its links lead to the site. `TestChatOnABox` asks for every address that the page and its
  sheets name.
- In the local gate `TestSheetsContrast` checks each rule of the loaded sheets that names both its ground and the
  colour of its words. Words on a ground from another rule, or on a picture, are measured against the pixels behind
  them by the browser tests, which run by hand: no workflow on GitHub runs that stage. `TestContrast` still reads
  `style.css`.
- A page has dozens of small pictures, so a browser keeps those under `/img/` for a day (`TestBadgeImages`). A picture
  that is drawn anew reaches a returning visitor within the day. The pages themselves go out packed
  (`TestFilesPacked`), and a browser asks for each again on every load.
- On 29 December 2026, with an empty cache, Chrome's Slow 4G and a gateway that took 200 ms for each answer, the
  figures of the landing page showed after 2.2 seconds on a phone, and after 4.3 before the page asked early. The
  scripts now share the line with the sheets, so the first paint came after 2.0 seconds, and after 1.5 before.
  `/api/boxes` still goes out as it is (#288).
- A page in the frame downloads `frame.css` whole, tables and fields too: about 10 KB packed.

## Options turned down

- **A script that writes the frame,** as in the drawings. Without a script, and for the sites that
  read previews, the page would be empty.
- **Two sheets, one for the frame and one for what stands in windows.** Each page needs both, and a
  builder would have to know which one has a rule.
- **All pages built on one branch.** The work could not be shared out, and nobody could review it. Each page has a
  branch and a review of its own, and the branches meet on `feat/shared-frame`: Sev wants one look on the whole
  site on the same day.
- **A length for the chains of every sign,** or a script that measures them, as in the drawings. The
  chains are longer than any band is high, and the ceiling cuts them.
