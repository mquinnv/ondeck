# Web remote: the terminal's header, answers under the conversation, several at once

Date: 2026-12-30. Status: Michael asked for it to be started overnight as draft
pull requests, from the proposal made in conversation. Items marked *(my call)*
were filled in while writing.

## Intent

Michael: "the widescreen layout doesn't work very well. at the very least we
should have the option to inline the suggestions. and there are viewport sizes
(smaller) that don't present suggestions when we have them available"; "we
should standardize the header between the terminal and the web. the meters and
topic/now/last work very well for context switching"; "i often find that
multiple of the suggestions are good and need to be done, but i don't have any
way to select multiple things"; the ✎ button "approves the action but prompts
for a note, i want that style button everywhere we have a click action".

## Approaches

- **One look from 760px up, answers docked over the message box (chosen).** The
  terminal look takes over the middle sizes, which today get the phone's narrow
  column. The right column stays as a choice.
- Keep the column and make it narrower on small windows: the answers still
  leave the place where he reads and types.
- A second layout for middle sizes: a third thing to keep right.

## Part 1: header and placement (first pull request)

**Header, wide.** The terminal head's rows (`tui.go` View), across the window:

1. name, state and elapsed, model, conducting, parent, PR, children, queue place
2. account, `ctx`, `5h`, `burn`, `wk` and per-model gauges on one line, wrapping
   in whole gauges when the window is narrow
3. `topic ❯`, `now ❯`, `last ❯`, one line each, cut with an ellipsis, whole in
   the tooltip; then `close ❯` and `defer ❯` when there is something to say

Topic is bold. A row with nothing to say is left out. With no topic, now or last
there is an `about ❯` row with the project's description. In a short window rows
go from the bottom, as in the terminal: `last` under 640px high, `now` under
520px. *(my call)*

**Header, phone.** The same rows under the name line, without the labels'
padding: gauges for context, 5h and week in one thin line, then topic, now,
last. With the keyboard up, or in a window under 430px high, only the topic, as
today. The opened header is unchanged.

**Middle sizes.** The wide view applies from 1200px, and from 760px where there
is a mouse or trackpad. A tablet used by touch keeps the phone's view, which
handles the on-screen keyboard. *(my call)*

**Answers.** They sit between the conversation and the message box, at every
wide size: suggestions in as many columns as fit, scrolling by themselves past
45% of the window. From 1200px `i`, or the palette, moves them to a column on
the right and back; the choice is remembered in the browser. The column is only
there while there is something to answer. *(my call)*

**Phone.** The answers stay the conversation's last row. While they are out of
view, a button over the message box says what is there ("✦ 3 suggestions ↓",
"Answer ↓") and goes to them.

## Part 2: several at once, and a note with any answer (second pull request)

- A suggestion has a tick box and ✎ beside it. A click on the card still sends
  it at once.
- With something ticked, a click on any suggestion or quick reply ticks it
  instead, and a bar under them offers **Send 2**, **Add a note**, **Edit text**
  and **Clear**.
- ✎ ticks its card and opens the note: "yes, and…". So one path does both.
- Keys: `Shift`+digit ticks, `Enter` sends what is ticked, `e` adds a note,
  `Esc` clears.
- One pick is sent as its own text. Several are sent as one message, a numbered
  list. A note follows after a blank line.
- A slash command is sent alone: it can't be ticked with others. Its note goes
  on the same line, as its argument. *(my call)*
- Quick replies and a prompt's choices get ✎ too. On a question Claude asks, the
  choice and note go in as the answer in your own words, so they arrive
  together. On a permission or plan prompt the choice is pressed first and the
  note follows as a message, which already waits for any prompt still open.
  Not on a question that takes several answers. *(my call)*
- On a phone, Wrap up asks with a box for a note, as Defer and Sleep do already.
  On a wide screen `x` stays immediate, as in the terminal, and ⌘K has "Wrap up
  with a note…". *(my call)*
- The old use of ✎, changing the text itself, is "Edit text" beside Send.
- Only what is still on show is sent: a pick that a new draft took away waits,
  unticked, and is back if the draft is.

What is ticked belongs to the question it answers. When that has gone, so have
the ticks, and a typed note moves to the message box, as Other… does now.

## Non-goals

The switchboard, the list sheet, the initiatives widget, and what suggestions
are drafted.
