# Remote: the conversation as the main view (design)

Date: 2026-12-19. Size: project. Status: approved by Michael, 2026-12-19.

Supersedes the "terminal screen is the main display" decision (7932cde) and
the narrower excerpt in `2026-12-04-remote-context-excerpt-design.md`.

## Intent

Michael reads and answers sessions from the `/remote` page, often on an
iPhone. Today its main display is a capture of the terminal. A pane is wider
than a phone, so lines wrap badly, and with the iOS keyboard up little of the
screen is left. In his words: "render the conversations natively into the web
pane to avoid all the width issues and make it generally more pleasant reading
experience." He also asked for the header to collapse to a single line and for
a better interface while the iOS keyboard is up.

## Decided by Michael

- The conversation is the main view; the terminal is one tap away.
- This applies to desktop as well as phone.
- The header can collapse to a single line.
- The page gets a layout made for when the iOS keyboard is up.

Everything else below is Claude's proposal.

## Goals

- Claude's replies read as a formatted page at any width: no sideways scroll
  except inside a code block or a wide table.
- Every decision can be made from the conversation view with the facts it
  needs in sight. Nothing is approved blind.
- With the iOS keyboard up, the latest message and the input are both visible.
- A poll of an unchanged conversation stays as cheap as it is now.

## Non-goals

- Tool output, diffs and thinking in the conversation. The terminal has them.
- Text as it streams. Claude Code writes a message to the transcript when it
  is finished; until then a "working" line stands in.
- Subagent conversations. They show as one tool line with their description.
- Search, export, or reading a session that is asleep or closed.
- Changes to the switchboard, the status page or the glasses remote.

## Anti-goals

- Raw transcript JSON or tool results sent to the browser. They can hold file
  contents and secrets. The one exception is the user's own answer to an
  AskUserQuestion.
- Conversation and terminal stacked on one another. That was tried, repeated
  the same thing twice, and was removed.
- Page HTML built from transcript text. Nodes are made with `textContent`;
  no `innerHTML`.
- Reading a whole transcript per poll. They run to hundreds of megabytes. One
  streaming read when a session is first opened is fine, as happens today.

## Approaches

1. **Conversation first, terminal behind a toggle (picked).** Best reading, and
   the terminal still covers whatever the page cannot read. Costs a second
   view to keep working.
2. Terminal first, conversation in a tab. Lower risk, but the width problem is
   there every time a session opens.
3. Conversation only. Simplest page, but a screen the page cannot read would
   leave the user stuck.

## Design

### The conversation

Oldest at the top, newest at the bottom, main chain only.

| Item | Shown as |
| --- | --- |
| Your message | A tinted block. A slash command shows as `/name args`; an attached image as "[image]". |
| Claude's reply | Formatted text |
| A run of consecutive tool calls | One folded line: `▸ 6 steps · Read, Edit, Bash`. Tapped, it lists each tool with the one-line label `remoteToolLabel` already makes. |
| AskUserQuestion | The question, then the answer once there is one |
| A plan put up for approval | The plan, formatted |
| A queued message | Like yours, marked "queued". Once Claude picks it up it becomes an ordinary message of yours at that point. |
| A brief from another session | Like yours, labelled with the session it came from |
| Compaction | A thin divider, "Conversation compacted" |

Harness traffic (task notifications, interrupt markers, meta events) is left
out, by the rules `isRealPrompt` and `remoteQueued` already apply.

A message delivered from the queue mid-turn is recorded as an attachment of
type `queued_command`, not as a user turn, and today's parser skips it. The
conversation must read it, or a message sent from the phone would vanish.

Formatting covers headings, bold, italic, inline code, fenced code, nested
lists, task lists, quotes, rules, links and tables. Links open in a new tab and
only `http` and `https` ones are links. Anything not recognised shows as plain
text, never dropped. It is a small renderer in the page's own script: the page
is one embedded file with no dependencies, and stays so.

While a session is busy, the last line says so: "Working · 2m · Bash: go test".
A message sent from the page appears at once as "sending", until it turns up in
the transcript or the queue. Some input never turns up in either (certain
local slash commands), so a send the lobby confirmed stops being marked after
30 seconds. A failed send returns the text to the composer, as it does now.

**Scrolling.** The view opens at the bottom. It follows new items only while
you are at the bottom; otherwise it holds still and shows "↓ New messages".
Polls must not move what you are reading, close an opened tool line, or clear a
text selection.

**Older messages.** The view opens with recent history reaching at least to
your last message, or as far as the tail reader holds (800 events) if that is
further back. "Load earlier" at the top fetches more, holding your place.

### Decisions

Permission prompts are not in the transcript, so the page keeps reading open
dialogs from the screen. The open question goes at the end of the conversation, followed by the
answer buttons, suggestions and quick replies that exist today. On desktop the
question and answers stay pinned above the composer, so digits 1-9 keep working
without a scroll.

The terminal no longer sits above the buttons, so the question must carry what
it is about: the dialog's whole text block from the screen (the command, the
file and change, the question), in monospace, wrapped. If the block was cut
short, the page says so beside the buttons, with a link to the terminal.

A dialog whose layout the page does not recognise is handled the same way: its
text block, then the bare 1-4 and arrow keys it gets today. Only three kinds of
permission prompt are recognised, so switching to the terminal for the rest
would bring the width problem straight back.

AskUserQuestion and plans are in the transcript as well as on screen. Each
shows once: while the dialog is open its transcript item is held back, and it
takes its place in the conversation when the dialog closes. An open plan shows
its full text from the transcript, formatted, or the screen's text block when
the transcript has none.

The guards against answering a question that has changed are untouched. They
compare `focus.text`, which is capped at 700 characters, so the full block
travels in a field of its own.

### The terminal

A `>_` button switches between conversation and terminal; on desktop a key does
too (`v`). The terminal view is today's screen card, unchanged.

The page switches to the terminal by itself, and says why in one line, when:

- the session is blocked (its arrow and Enter keys need the screen to show
  which row is selected);
- a dialog is open and no text can be read from it;
- there is no transcript to show.

It goes back when the cause clears. You can switch by hand at any time, and
that choice holds until you leave the session or one of these newly happens.

### Header

**Phone.** One pinned line replaces the top bar and the session card:

    ● 🚃 ondeck-web · waiting        3 ☰  >_  ⌄

Connection dot, session name (cut with an ellipsis), state, waiting count, list
button, terminal toggle, expander. Expanded, it shows the rest of what those
two blocks hold today: topic, current activity, description, related sessions,
PR, facts, usage meters, and the Conduct, New and colour scheme buttons. It
starts collapsed, and the choice is remembered on that device. With no session
open, the same line shows "ondeck" in place of the name and state, and no
terminal toggle.

**Desktop.** The session head gets the same expander, folding to its first
line. It starts expanded, as now, and is remembered separately.

Error banners and the next-waiting bar are never folded away.

### iOS keyboard

The phone's session view fills exactly the visible part of the window: header
line, conversation, composer. Only the conversation scrolls. When the keyboard
opens, the conversation shrinks and the composer sits on the keyboard:

    ● ondeck-web · waiting     3 ☰ >_ ⌄
    Header folds to one line.
    Want me to merge it?
    ────────────────────────────────────
    Message…                       Esc ↑
    [ iOS keyboard ]

- The header folds while the keyboard is up, whatever its remembered state.
- The action row (Skip, Defer, Sleep, wrap-up, End) hides.
- Suggestions and quick replies hide: you are writing your own. An open
  question and its answer buttons stay.
- Esc or Interrupt, when it applies, moves beside Send.
- The "to <session>" line hides, since the header names the session. Its
  warnings ("question open: sending will offer to dismiss it", "busy: your
  message queues behind the turn") still show.
- If you were at the bottom before the keyboard opened, you still are.

Closing the keyboard puts everything back.

### Desktop

The terminal-style chrome stays: head, pinned answers, composer, key footer.
The conversation takes the place of the screen card, in a centred column about
80 characters wide. Prose uses the system font and code uses monospace. The
terminal view still gets the full window width.

### Server

- The session payload drops `context` and gains a short stamp that changes when
  the conversation does. The page fetches the conversation separately, and only
  when the stamp moves, so long histories are not resent every poll.
- The new endpoint sits behind the same access check as the session endpoint.
  It returns built items with stable ids, and can return the page of items
  before a given id.
- A different transcript in the same session (after `/clear`, say) is a new
  conversation: the page starts over instead of joining the two.
- Recent items come from a tail kept per transcript, as
  `remoteTranscriptTails` does: one streaming read on first open, then only
  what was appended. Older pages read a bounded stretch of the file.
- The conversation gets its own parser. The shared one in `events.go` drops
  what it needs (AskUserQuestion's questions and answers, long plans, later
  text blocks, images, record ids), and every session head runs that one, so it
  stays as it is.
- The focus payload carries the dialog's full text block and whether it was cut.
- Claude's replies are sent whole up to a generous cap, and say when cut.

## Constraints

- No new dependencies; Go standard library and one embedded HTML file.
- Existing content security policy, tokens, viewer rules and privacy filters
  apply unchanged.
- Light and dark schemes both work.
- No load tests on this Mac; one test run at a time.

## Left to the builder

- Endpoint name, page sizes, caps, the form of ids and stamps.
- Exact styles, within the sketches above.
- Splitting the renderer into its own embedded script, as
  `webconductor.js` is, so that it can be unit tested.

## Verification

- Go tests: each item kind; what is left out (tool results, sidechains,
  harness traffic); a queued message through delivery; a question and a plan
  shown once; paging back in bounded reads; a poll reading only what was
  appended; a changed transcript; the dialog block and its cut flag.
- Script tests for the renderer, including hostile input: HTML tags,
  `javascript:` links, unclosed fences, very long lines.
- Screenshots from the preview server at 390x844 and 1440x900, light and dark:
  reading, busy, a permission prompt, a question, a plan, terminal fallback,
  header folded and open.
- The keyboard layout on a real iPhone. Desktop browsers do not reproduce the
  iOS visual viewport, so this is not done until Michael has tried it.
- README text and screenshots updated for the new view.
