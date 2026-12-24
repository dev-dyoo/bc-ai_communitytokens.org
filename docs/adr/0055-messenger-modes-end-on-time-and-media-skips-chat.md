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

- **A plain request for an image or a video goes straight to the box that makes it**, typed or spoken, with no chat call first. The page reads the words itself (`detectDirectMediaIntent`). Questions, refusals and figures of speech go to chat. The person's words are the prompt.
- **A request with any doubt goes to chat first, with the history.** The chat model's own request for an image is carried out. What happens to an answer in words depends on the doubt:
  - The doubt is where the subject comes from: "the second one", "his house", "a more detailed version", or, once a conversation has turns, "the", a name, or a subject with no article ("draw rex"). The person wants an image all the same, so the page makes one from their words after the answer, whatever the answer says.
  - The words can mean text, a choice or a second task: "draw a winner", "draw me a schedule", "help me draw a cat", "tell me about the harbour, then draw a boat". The answer stays. The page makes the image only when the answer is a refusal or is empty.
- **A panel works to a deadline.** Once 2 replies are in, the other boxes get 8 s more. At 45 s the page goes on with any reply in hand. With none, it takes the first to come until 150 s, past the 100 s of the slowest full reply. A panel of one box gets the same 150 s. The page ends the calls still open and names those boxes as too slow. One reply is shown as that box's own answer.
- **The consensus goes to the box that replied first**, among those whose context holds the replies. A box that gives nothing in 45 s, or fails, passes it to the next, for 3 boxes at most. After that the page shows the replies.
- **The gateway draws the order the boxes are asked in** (ADR 0058), better boxes first more often. Without its answer in 2 seconds the page uses its own order, as before.
- **The panel leaves full boxes out** when 3 or more others have a free slot, and asks each box for a chat model by the gateway's rule.
- **Every voice turn ends in one place** (`endVoiceTurn`). A result is spoken, then the page listens again. A failure is spoken, then the page pauses with the reason on the stage, as a failed chat already paused. When speech fails, does not play, or takes over 60 s, the page pauses and says the answer is on the page.
- **A hands-free call that gives no sign of life ends**, is spoken as a failure, and offers Try again. Typed calls keep the gateway's limits.

  | Call | Limit | Where the figure comes from |
  |---|---|---|
  | Chat, to the first token | 120 s | The gateway holds a call up to 90 s in a full box's queue, and the one measured first token after 18 idle hours took 32.0 s (#286) |
  | Transcription | 120 s | The same 90 s queue. The repo records no transcription time, so the rest is a margin for a clip of 45 s at most |
  | Image, from the start or the last progress event | 300 s | The gateway's own limit to the first byte of a stream, 5 minutes. The repo records no image time |
  | Video | none | The repo records no time for one, and the gateway allows 30 minutes |

- **A hands-free turn holds one microphone and one clip.** Starting to listen stops any clip. A second start while the microphone opens does nothing, and one that opens after the turn has ended is closed. Changing conversation while the page speaks stops the clip, pauses, and says where the answer is.

## Consequences

- A slow or silent chat box cannot delay an image, a video or a consensus.
- Slow boxes appear in fewer consensus answers. They still answer when the panel has nobody quicker.
- A quorum whose consensus boxes all stall ends after at most 180 s: 45 s for the replies and 135 s for the three tries. A panel with no reply ends at 150 s.
- An image prompt no longer passes through a chat model, which could add detail to it.
- An image or video that failed or was stopped leaves the history, as a failed chat does. Before, the history said it was made.
- An image or video asked for with Try again enters the history once it is made, as a first try does.
- A request sent to chat for doubt costs one chat round. A wrong direct route would give a picture in place of words, so the page leans to chat.
- A request that can mean text, answered in words, leaves the person without an image. They can ask again in plain words.
- A follow-up the chat model answers in words gets an image from the person's own words, such as "the second one", which may miss the subject. The answer in words gives way to it.
- A chat with a cold load or a long prompt can pass 120 s to its first token (#282). In voice it then ends as a failure with Try again.
- A spoken video request that hangs lasts up to the gateway's 30 minutes. The stage says what it is doing, and Stop ends it.
- A request for two or more images makes one, since the page asks for one at a time.

## Options turned down

- Reading the operator's unhealthy-box list for the panel: ADR 0035 keeps those timings off public pages.
- Waiting for the slowest box that is still writing: the page cannot tell it from a box that hangs, since the calls do not stream (#286).
- Listening again after a failure: the next request would likely fail the same way, with nobody at the screen.
