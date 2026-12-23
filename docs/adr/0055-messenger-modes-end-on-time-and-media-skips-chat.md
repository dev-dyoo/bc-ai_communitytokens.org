# 0055. Media requests skip the chat box, panels work to a deadline, and every voice turn ends the same way

## Status

Accepted

## Context

Sev reported two faults in voice mode on `/messenger` on 23 December 2026 (#396). A request for an image prompted a chat box, `athena-mac-mini`, and no image came. A consensus request hung when one computer did not answer.

Three causes sat in `web/chat/messenger.js`:

- An image or video request went to a chat box first. The page looked for the request in the person's words only after the chat answer ended.
- The answer was spoken, and the microphone came back, at the end of a plain chat alone. After an image, a video, a quorum or a peer review the page stayed on "Thinking...".
- Quorum and peer review waited for every box, and the consensus went to the box with the largest context, which can be the slowest.

The measured boxes answer at 15.6 to 141.9 tokens a second (#286). A full 1,536-token reply takes about 100 s on the slowest and 11 s on the fastest.

## Decision

- **A plain request for an image or a video goes straight to the box that makes it**, typed or spoken, with no chat call first. The page reads the words itself (`detectDirectMediaIntent`). Questions, refusals and figures of speech go to chat. A request the page is unsure of also goes to chat, and counts only when the chat model offers nothing better. The person's words are the prompt.
- **A panel works to a deadline.** Once 2 replies are in, the other boxes get 8 s more. At 45 s the page goes on with any reply in hand. With none, it takes the first to come until 90 s. The page ends the calls still open and names those boxes as too slow. One reply is shown as that box's own answer.
- **The consensus goes to the box that replied first**, among those whose context holds the replies. A box that gives nothing in 45 s, or fails, passes it to the next, for 3 boxes at most. After that the page shows the replies.
- **The panel leaves full boxes out** when 3 or more others have a free slot, and asks each box for a chat model by the gateway's rule.
- **Every voice turn ends in one place** (`endVoiceTurn`). A result is spoken, then the page listens again. A failure is spoken, then the page pauses with the reason on the stage, as a failed chat already paused. When speech fails, or takes over 60 s, the page pauses and says the answer is on the page.

## Consequences

- A slow or silent chat box cannot delay an image, a video or a consensus.
- Slow boxes appear in fewer consensus answers. They still answer when the panel has nobody quicker.
- A quorum whose consensus boxes all stall ends after at most 180 s: 45 s for the replies and 135 s for the three tries. A panel with no reply ends at 90 s.
- An image prompt no longer passes through a chat model, which could add detail to it.
- An image or video that failed or was stopped leaves the history, as a failed chat does. Before, the history said it was made.
- An image or video call itself has no deadline in the page, since a long one is normal. The stage says what it is doing, and Stop ends it.

## Options turned down

- Reading the operator's unhealthy-box list for the panel: ADR 0035 keeps those timings off public pages.
- Waiting for the slowest box that is still writing: the page cannot tell it from a box that hangs, since the calls do not stream (#286).
- Listening again after a failure: the next request would likely fail the same way, with nobody at the screen.
