# 0115. A pool call waits 90 seconds in all

## Status

Proposed

## Context

A call that finds every slot of a box taken waits in that box's queue for up to 90 s, then gets 429 `box busy`. A pool
call that finds every box of its group taken joins one box's queue, and the next one's when that wait ends (ADR 0016).
Each queue started its own 90 s, so the longest wait grew with the pool: with three full boxes a caller heard
`box busy` after 4 minutes 30 seconds, where a caller of one named box heard it after 90 s. The documents promise 90 s.

## Decision

- A pool call has one allowance, `QueueWait` (90 s), for every queue it joins. The time it waits at one box comes off what
  it may wait at the next (`Hub.DoWithin`).
- When the allowance is used up, the call still asks each remaining box once and takes a free slot where there is one. It
  joins no further queue.
- A call to a named box waits as before.

## Consequences

- With every box full, a pool caller hears `box busy` after 90 s, whatever the number of boxes.
- A caller who would have had an answer after a longer wait now gets 429 and has to ask again, at the end of the line. In a
  rehearsal on loopback, 100 people asked 300 questions of 5 boxes with a slow model. Before, all 300 were answered at the
  first try and the longest wait was 7 minutes 21 seconds. With this change 200 were answered at the first try and 85 after
  another try, 15 were given up after three tries, and the longest wait of one try was 93 s.
- A call waits in one queue at a time, so it misses a slot that another box frees until its allowance ends.

## Options turned down

- **Wait in every box's queue at once.** The call would take the first free slot anywhere. It would also fill a place in
  each box's list of 20, so a pool of many boxes would hold no more waiting calls than one box.
- **Divide the 90 s among the boxes.** With ten boxes a call would leave each queue after 9 s and lose its place in each.
- **Document the longer wait.** The wait would change each time a box joins or leaves.
