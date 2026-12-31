# 0095. Questions have a page, with a picture for each

## Status

Proposed. It builds on ADR 0082 (the frame), ADR 0091 (an address for each subject), ADR 0092 (hints for a wrong
address) and ADR 0094 (the parts of the interface).

## Context

The site answered questions in one place, `/security`, which was called an FAQ and is about safety and rules alone.
Whoever wondered what a token is, whether an old laptop can help, or what to do when the command fails had to
search the landing page, the dashboard and the documents on GitHub. Sev asked for an FAQ that is cool, accessible
and illustrated, chose this drawing on 29 December 2026 and said: "publish it as is and build it."

## Decision

**`/faq` answers 29 questions in five books**, one for each kind of visitor: I am new here, Is it safe?, Share my
computer, Show what I made, Build with the API. They lie at a booth in the street. A stand opens its book, and one
book is open at a time.

- **The short answer stands here, and the long one on `/security`.** A question on safety has two or three sentences and a
  button to the full answer. `/security` keeps its five rules and five answers, with their details, and leads back.
  There each answer is short too, with the whole one folded under it. Whoever comes from another page for one question
  finds that one open, since the button promises the full answer (`TestSecurityPage`).
- **The site has one FAQ.** The page at `/security` is called Security & Privacy. Its window keeps the name
  SecurityFAQ.exe.
- **Every answer is in the page the server sends.** Without a script all books lie open under each other, and the
  search and the buttons that copy a link are out of sight. With one,
  the shut books are `hidden="until-found"`, so the browser's own search still opens them.
- **Each question has an address,** such as `/faq#stop`, and a button that copies it. The link opens the book and the
  answer.
- **The search knows the words that people use.** Each question carries a list of them, `data-words`, so "bill" finds
  the one on electricity. In a whole sentence the word that few questions share counts most. It runs in the page, and what
  somebody types there goes nowhere.
- **Each question has a picture that explains it:** a strip of 4 or 8 frames of 160 by 90 dots in lossless WebP,
  through which the style sheet steps. The first frame tells the idea, and whoever takes no motion sees that one. The 30
  pictures weigh 81 KB. The scripts in `docs/art/faq/` draw them. A page may cut 14 of the 160 dots on each side, and the
  drawings keep nothing there that matters.
- **The page's file holds no figure that a gateway sets,** since the same page stands on every gateway (ADR 0062). Each
  gateway writes the limits of its keys into the answer as it sends the page, so whoever has no script and a search
  engine read them too (`TestFAQRateLimits`). When it cannot read them, the script asks `/api/site`. The address for
  programs gets the page's own host.
- **The source of each answer stands above it** in `web/faq.html`, in a comment that the site does not send. Whoever
  changes a fact there changes the answer in the same pull request. `TestFAQMemory` holds the sizes of models to the
  catalogue.
- **Search engines read the questions as schema.org's `FAQPage`,** written as attributes on the words themselves.

The ways there: "Questions" in the Start menu, the foot of every page, "FAQ" in the head of the landing page and a line in its part
on sharing, `/security`, the reception desk, and the hint for a wrong address, where "faq" led to `/security`.

## Consequences

- The head of the landing page has eleven words on one row from 1250 px on, closer together up to 1339 px, and from
  1440 px, where the letters grow, up to 1479 px (`TestHomeMenuRow`).
- The head of the other pages is full at 1440 px, so the FAQ stands in their menu and foot.
- When the weekly refresh of the catalogue changes the memory of one of the three models named, its pull request fails
  until the answer changes too.
- The site says something on children for the first time: that it asks no age and has no filter. Sev approved the
  words.
- The answer on the network address of a new key joins `/security`, which lacked it.

## Options turned down

- **One long page of folded questions.** Everybody would scroll past most of it, and the pictures would be hidden.
- **Moving the answers of `/security` here.** Links to its parts stand in the messenger, the README and the forms.
- **Video or animated images.** They are heavier, and a pause cannot stop them.
- **A search on the server,** or an answer by a model. The first would send what people type, and the second could
  be wrong about us.
- **A script block with the structured data.** The page's policy allows no script in the page, and the words would stand
  there twice.
