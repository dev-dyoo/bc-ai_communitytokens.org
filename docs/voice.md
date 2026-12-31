# The voice of Community Tokens

For everybody who writes words that a visitor reads, coding assistants included. Decision:
[ADR 0096](adr/0096-the-site-speaks-as-one-person-to-another.md).

## Who we talk to

Somebody who is here for the first time and is no engineer. A friend told them about public AI, they have a phone or an
old laptop, and they wonder whether this is for them. We are the neighbour who opens the door: glad that they came, clear
about what happens here, honest about what can go wrong.

## Five rules

**1. Begin with the person.** Say what they can do, then how it works.

- Before: "Anyone can test locally without a key."
- After: "You need no key to try it."

**2. Invite.** Name every way to take part: a computer, money, time, an idea.

- Before: "This is the way to give money or compute."
- After: "Help grow our shared AI network with funding or computing power."

**3. When something goes wrong, say what happened and what to do next.** The next step is a button on the page, a minute to
wait, or the Sysop.

- Before: "invalid owner key"
- After: "This owner key does not fit the box. Check the key and the name of the box, and try again."

**4. Use the everyday word, and one word for one thing.** One idea to a sentence. Read it aloud: when it is longer and no
clearer than before, put the old one back.

- Before: "Speak naturally: pauses auto-transcribe, send, and answer aloud."
- After: "Speak as you like. When you pause, your words are sent, and George reads the answer aloud."

**5. Stay true.** Promise what is built, leave out praise of ourselves, and give a limit as plainly as a feature. The page
that opens a visitor's email app is called "Message": "Messages" would promise an inbox.

**A question is one that a person would ask,** and the answer talks to them: "Is it right for my child?" When it asks two
things, the short answer has both. A bare "It is not." shuts the door: "Community Tokens is not a cryptocurrency" says
the same and goes on.

## Word list

`TestVoice` in `web/voice_test.go` fails on the words in the middle.

| Say | In place of | Note |
|---|---|---|
| message, message us | mail, write to us | "Email" where one leaves or arrives. "Write to" before a printed address |
| contribute, support, help | give money, how to give | |
| feedback; "something did not work" | fault | |
| a security problem | weakness, weak spot | |
| the owner of the computer, a volunteer | producer, compute provider | |
| you, other people | consumer | |
| a shared computer, a box | node, machine, server | "Node" stays in the names BrowserNode and Execution Node |
| join; bring back a box of yours | enroll, re-enroll | |
| the code, the command that works once | enrollment code | |
| what does not fit, and what does | invalid, malformed | |
| what happened, and the next step | failed, rejected, aborted, denied, forbidden | |
| "That did not go through. Try again in a minute." | "The server refused it." | |

Programs read the gateway's own answers, such as `invalid key`, so the API keeps them ([web-apps.md](web-apps.md)). A page
says them through `SAID` in `web/common.js`: a new answer that a visitor can meet gets its sentence there.

**These words stay:** Sysop, BBS, Messenger, box, gateway, steward, the .exe windows, Hall of Fame, Insert compute. They are
the look of the place. The words beside them explain: under "Message the Sysop" stands "Contact our human team".

## What warm words must never blur

- Whoever shares the computer that answers can read what somebody sends. The page says so before the first question.
- A key is a secret. We show it once, and whoever has it can use it.
- An error says on its first line that something went wrong.
- A figure was detected, declared or counted. One that we lack stays empty.
- We promise no speed, no hours, no reply by some time and no filter for children.
- What costs money says so where one presses.
- The Community Rules, the notice that comes with a key and the words on tax receipts are agreements: Sev decides on them.

Dashes, contrasts, spelling and the words that we leave out stand in [CLAUDE.md](../CLAUDE.md) under "House prose rules". A
button begins with a verb. A link that says "Learn more" has a name for screen readers that says about what.
