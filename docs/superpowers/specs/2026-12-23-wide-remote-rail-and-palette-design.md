# Web remote: a right rail, the palette, and a phone header that says what it is

Date: 2026-12-23. Status: approved by Michael in conversation. Items marked
*(my call)* were filled in while writing.

## Intent

Michael: "wide desktop interface should put the suggestions and stuff on the
right. we are wasting too much space having the output in a narrow column in the
middle"; the keyboard shortcuts should follow the lobby's new command palette;
and on the phone "it was impossible to tell what the session was", so a fixed
part of the header shows at least the short session description.

## Approaches

- **Rail, shared-model palette, second header line, on the existing page
  (chosen).** Dialogs, sheets and API calls stay as they are.
- Move only the suggestions right: the side is empty while a session works.
- A Cmd+K-only palette: leaves the switchboard on keys the lobby dropped.

## Wide session view (1200px and up)

- The pinned head is one line across the window: name, state, topic, then the
  links it has today. Banners and the next-waiting bar stay above it.
- Under it, two columns. Left: conversation or terminal, the open question or
  plan, the action chips, the message box, the key footer. Right: a rail
  `clamp(340px, 28vw, 440px)` wide, scrolling by itself.
- The rail, top to bottom: answers (dialog options and keys, or suggestions and
  quick replies), then facts (now, last prompt, close, defer), then meters. It
  always shows, so a working session's rail has facts and meters. A sleeping
  session has it too. *(my call)*
- The question or plan stays in the left column; only its answers go right.
- Prose stops at 110ch, left-aligned. Code, tables and the terminal use the
  column's whole width.
- The wide head no longer folds: what it folded is in the rail. Its stored
  choice is ignored. *(my call)*

## Palette

Matching and ranking are the lobby's (`switcherpalette.go`): sessions by fuzzy
name, PR number, topic or last prompt; actions by label, words, or their exact
key letter typed alone. Same scores, so the same query picks the same thing.

**Switchboard (wide, nothing open).** A search line sits under the meters.
Every printable key is search text. Non-matching rows drop out, the rest keep
their order and columns, the best match is highlighted, and matching actions
follow under an `actions` divider, at most 5 in view. Enter opens the session or
runs the action. The action acts on the row selected when typing began, and its
label names it.

- `↑↓`, `Ctrl+P`/`Ctrl+N`, `Tab`/`Shift+Tab` move. `Alt+1`-`Alt+9` open a visible row.
- `Space` on an empty search toggles conducting; otherwise it is text.
- `Esc` clears the search; on an empty one it goes back to the last session, as
  does `⌫`. A held `⌫` that empties the search does not go back.
- The old one-letter keys, `j`/`k` and `/` find are gone. Their letters find
  the action.
- The search line is not focused until a key is pressed, so a touch screen does
  not raise its keyboard. A tap on it focuses it. *(my call)*

**Session view.** `⌘K`/`Ctrl+K` (and `⌘F`) opens the palette as a dialog over
the session, and again closes it. With no query it lists this session's actions
with their keys, then the other sessions. The draft is untouched. Choosing a
session with a draft typed is refused with today's message. The single keys and
`1`-`9` stay as they are. On the switchboard `⌘K`/`⌘F` focuses the search line.

**Actions**, only those the web can already do. Follow-ups use the page's
existing dialogs.

| Where | Actions (key) |
|---|---|
| Both | New session (n), New session, choose account (N), Pause/Resume conducting, Defer/Undefer (d), Edit blocker (D), Sleep (s), Sleep, edit blocker (S), and on a sleeper Wake and undefer (s), Edit blocker (S), Forget (X); Colour scheme (T), Help (?) |
| Switchboard | First in the queue/Back in line (p), Toggle preview (v), Reload the page (R) |
| Session | Conversation/Terminal (v), Skip or Back to switchboard, Wrap up (x), Close (X), Restart Claude: resume, Restart Claude: fresh (c), Parent session (p), Open pull request (o) |

- An action that cannot apply is not listed.
- Forget and Close ask in the page's confirm dialog when run from a palette;
  the session view's `X` twice stays.
- The conductor does not move the view while a search has text or the palette
  is open.
- `?` as a key opens Help in the session view. On the switchboard it is `?` +
  Enter, or a click on the footer.

## Phone header

A second pinned line, always shown for an open session: the topic, else what it
is doing now, else the last prompt, else the project description; one line, cut
with an ellipsis. It stays with the keyboard up. With none of them there is no
line. The opened header still has the full text.

## Non-goals

Transfer, Emit, Reopen and Restart all heads on the web; new API endpoints; the
terminal's own keys; the glasses.

## Anti-goals

A poll that steals focus, moves the highlight, or resets a scroll position. A
suggestion the reader cannot see without scrolling past facts.
