# Switchboard: filter the list, dialogs for follow-ups

Date: 2026-12-22. Revises `2026-12-21-palette-into-switchboard-design.md`: its
"results replace the list" and "arguments morph on the search line" are gone.
Status: approved by Michael in conversation. Items marked *(my call)* were filled
in while writing.

## Intent

Michael: "I'd rather the search limited the actual switchboard list instead of
switching views", and an action that needs a follow-up, such as Transfer, "was not
obvious. It is light gray at the bottom of the list. Most command palettes have a
dialog." Also, a New session must not start on a maxed account by accident: on
2026-12-22 the lobby launched one on an account at 100% weekly while another was
at 5%. The cause is unproven; a stray Tab in the picker is the leading suspect.

## Approaches

- **Reuse the lobby's row renderer and one floating dialog (chosen).** The
  existing pickers and prompts keep their state and keys; only drawing changes.
- Restyle the results view to resemble the lobby: two renderers that drift.
- Dim non-matches: does not limit the list.

## The filtered list

- The search line sits under the title and meters, in place of today's blank row,
  always visible: `› def▌`; empty, `› ▌` and a faint hint.
- Typing drops non-matching sessions. The rest are the lobby's own rows: columns,
  colours, badges, detail lines, group dividers, lobby order. Column widths come
  from the whole fleet, so nothing shifts while typing. The best match is
  highlighted wherever it falls in that order.
- Tree lines are recomputed over the visible rows; a child whose parent is hidden
  is drawn as a top-level row, under the divider of its own group.
- Matching actions follow under an `actions` divider. At most 5 show at once,
  scrolling with the highlight, and they stay on screen below the sessions, which
  scroll in the space above. *(my call: `n` + Enter must not scroll the fleet away)*
- `Alt+1`-`Alt+9` count visible session rows. The status line goes back to
  the conductor's status and errors.

## Dialogs

- Centered, titled box over the lobby, whose text is stripped of colour and
  dimmed. One renderer for: New session (both), Reopen, Transfer, Defer and its
  variants, Edit blocker, Undefer, Sleep, Wake, Emit, Forget.
- The `→` per-session action list is a dialog too: it also replaced the list.
  *(my call)*
- Enter, Tab and Space open them as now. The title names action and target
  (`Transfer api`). Key hints are the box's last line.
- `Esc`, and `⌫` on an empty input, go back one step: to the search as it was, or
  to the `→` dialog it was opened from. `Ctrl+C` closes everything.
- **Transfer:** a list of targets with each account's usage. Enter keeps the dialog
  open on `transferring…`. Success closes it and leaves the note on the status line.
  Failure, or a partial success, is shown in the dialog until Enter or Esc. Esc
  while it runs hides the dialog; the result then goes to the status line.
- **Forget:** one confirmation dialog, `Enter` forgets. The 5-second expiry goes:
  it guarded a question that was easy to miss, which a modal is not. *(my call)*
- Refusals and errors raised by an open dialog show inside it.
- In Forget, Transfer and the maxed-account warning, an `Enter` within 600 ms of
  the last one confirms nothing, so a held or double-tapped `Enter` cannot.
- The reboot restore checklist and Help keep their full screens.

## New session: maxed accounts

"Maxed" is `rateLimitsMaxed`: 5h or weekly window at 100% and not reset. Unknown
meters are not maxed.

- `←`/`→` skip maxed accounts (`Tab` completes the project). The project-default / auto choice is
  skipped when it resolves to a maxed account. ChatGPT is never skipped. With one
  account they still alternate Claude and ChatGPT.
- A maxed account can be chosen from the account list (`N`).
- Launching on one takes two Enters: the first shows
  `⚠ <label> is maxed. Enter again to launch`; any other key withdraws it. This
  holds however the account was reached, all accounts being maxed and an account
  maxing out while the dialog is open included. In project mode the project's own
  `claude_account` is resolved at Enter, so a maxed pinned account warns too.
  Exception: typed text that is neither a listed project nor a directory is
  resolved by the launcher after Enter, so the lobby cannot check that project's
  own account and does not warn about it (the log records `(launcher)`).
- The `(least used)` / `(default maxed)` note shows only beside the preselected
  account.
- Every launch from the picker appends one line to `launches.log`, beside
  `warnings.log`, 0600, rotated at 1 MiB: account as chosen and as resolved,
  source (`preselect`, `arrows`, `list`), whether a maxed warning was confirmed,
  target, and each account's state, 5h % and weekly % at open and at launch.

## Non-goals

The web remote, the session head's own prompts, the conductor's rules, and
matching or ranking.
