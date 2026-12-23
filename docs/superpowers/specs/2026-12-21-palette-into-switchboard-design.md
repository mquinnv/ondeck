# The switchboard becomes the palette

Date: 2026-12-21

Revised by `2026-12-22-switchboard-filter-and-dialogs-design.md`.

## Intent

Today there are two ways to get around: the full-screen switchboard (the lobby,
driven by one-letter keys) and the Cmd+S switcher popup (a Cmd+K-style command
palette over the sessions). Michael wants one place. The popup goes away; the
lobby takes over its type-to-search model and becomes the palette. He rarely used
the lobby's one-letter keys; "first letter + Enter" is how he wants to trigger
actions.

He also wants argument-taking actions to *morph*: completing **New session** turns
the search line into the new-session picker in place, rather than opening a
separate dialog, and the same for every action that takes an argument.

## Goals

- The lobby reads every printable key as search text, from the first key, exactly
  like the popup does today (`switcherpalette.go` matching, Sessions then Actions).
- A single letter typed alone picks its action first (`swActionKeyScore`), so
  `n` + `Enter`, `d` + `Enter`, `x` + `Enter` replace the old one-key commands.
- Cmd+S (and `M-S`, and `prefix + S`) takes you to the lobby instead of opening a
  popup.
- Argument-taking actions morph into their argument list on the search line.
- Fix the ranking bug: typing `new` highlights **Next waiting session** instead of
  **New session**.

## Non-goals

- The web remote's switchboard view and the session head's status-pane keys
  (`tui.go`) are untouched.
- No new actions beyond turning the lobby's remaining keys into actions.

## Anti-goals

- A key whose meaning depends on a list the user has to remember (the rejected
  "letters that aren't lobby keys start a search" hybrid). Every printable key is
  search text, always.
- Cmd+S stalling the fleet. There is no Cmd+S-specific hold and no idle timer.

## Approaches considered

- **A. The lobby is the palette (chosen).** One model, the popup's. Cost: the
  lobby's one-key actions become letter + Enter. Michael: he hardly used them, and
  letter + Enter is great.
- **B. Lobby keeps its keys; `/` and Cmd+S open a palette mode.** Kept the fast
  keys at the price of two modes in one screen. Rejected in favour of A.
- **C. Hybrid (non-command letters start a search).** Dropped: ambiguous keys.

## Behaviour

### The list

- Empty search: the lobby exactly as today: rows, families, groups, preview,
  meters, compact/full list.
- Non-empty search: the list area shows the palette results: **Sessions**
  (fuzzy name, topic or last prompt, PR number) then **Actions** (including emit
  events), best match highlighted, as `switcherModel.items()` does now. The
  preview follows the highlighted session row. *(My call: results replace the
  list rather than dimming non-matches as `/` find mode does, because actions must
  appear in the list too.)*
- `↑`/`↓`, `Ctrl+P`/`Ctrl+N`, `Tab`/`Shift+Tab` move, `Enter` runs the highlighted row.
  `Alt+1`–`Alt+9` jump to a session row. `Esc` clears the search. On an empty
  search, `Esc` and `⌫` keep today's lobby meaning: back to your last session
  (`swSwitchLastCmd`). *(My call.)*
- The `→` per-session panel (`switcherpanel.go`) moves into the lobby unchanged:
  `→` on a session row lists that session's actions, filtered by typing; `←`/`Esc`
  returns with the search as it was.
- The deferred session's `blocked on: …` line under the list stays.

### Lobby keys become actions

Every lobby key that was not already a palette action becomes one, found by its
old letter (typed alone, then `Enter`) and by name. *(The match words are my
call.)*

| Old key | Action | Match words |
|---|---|---|
| `Space` | Pause / Resume conducting | `conduct`, `pause`, `resume` (exists) |
| `v` | Toggle preview | `preview` |
| `c` | Compact / full list | `compact`, `list` |
| `?` | Help | `help` |
| `q` | Quit switchboard | `quit`, `exit` |
| `R` | Restart the switchboard (re-exec from disk, as the head's `R`) | `restart switchboard`, `reload` |
| `X` | Forget *sleeper* (was press-twice; now a morphing action over sleepers, `Enter` confirms) | `forget` |
| `n` `N` `u` `d` `D` `s` `S` `p` `x` `ctrl+r` | already palette actions | unchanged |

The reboot restore strip's own keys (it takes `s` while showing) become rows of the list while the strip shows, as **Restore…** actions. *(My call.)*

`j`/`k` and `/` go away: the arrows move, and typing is always find. `Ctrl+R`
keeps running at once, and `Ctrl+C` quits, since neither is text. Where a lobby key
acted on the *selected row* (`d`, `s`, `p`, …), the action acts on **the row the
cursor was on when you started typing**. Once you type, the highlight is on the
action row, so it can't be the target. After a Cmd+S arrival that row is the
origin, because the cursor is placed there. The label names the target
(`Defer remix-3…`), so it is never a guess. To act on another session, arrow to it
before typing, or use its `→` panel. *(My call.)*

`Space` is text inside a search. On an empty search it does what `Space` does in
the lobby today (toggle conducting). *(My call. The popup's "Space on empty = go
to the lobby" has no meaning once you are in the lobby.)*

### Morphing actions

An action that takes an argument does not open a separate dialog. Completing it
turns the search line into `<Action> › ` with the cursor after it. The rest of the
line filters that action's own list, and `Enter` runs it with the highlighted
choice. `⌫` on an empty argument returns to the plain search with the action's
name as the query.

You complete an action with `Tab`, with `Enter` on its row, or by typing a space
(Michael: "space is fine too"). The space completes only when the text before it
is the highlighted argument-taking action's key letter or the first word of its
label (`n `, `new `, `defer `, `emit `). Otherwise the space is search text. The
known cost: `defer until` opens Defer with "until" as its blocker, so **Defer
until…** is reached by `until`, `later` or `date` instead. `Tab`
already moves down in the popup, so `Tab` completes only when the highlighted row
is an argument-taking action, and moves otherwise. *(My call; the builder may
prefer `→`, which already means "go into" in the panel.)*

| Action | Argument list | Reuses |
|---|---|---|
| New session | projects (`Tab` cycles account, as the picker's) | `swnewpicker.go` |
| New session — choose account | accounts, then projects | `swnewpicker.go` |
| Reopen a closed session | closed sessions | `swreopenpicker.go` |
| Emit @event | known events (waited-on first); an unknown `@name` offers `(new)` | `switcherEventItems` |
| Wake *sleeper* | sleeping sessions | lobby wake prompt |
| Defer… / Defer until… | blocker text, then the time selector | lobby defer prompt, `untilPromptKey` |
| Sleep… / Sleep, edit blocker… | blocker text | lobby sleep prompt |
| Edit blocker… | blocker text, prefilled | lobby `D` |

Free-text arguments (blockers) show the prompt's existing completions (session
names, events) as the list. The prompt's current fallbacks carry over: a project
query with no match goes to the launcher as a path or zoxide query.

### Cmd+S

- `prefix + S` and `M-S` switch the client to the `switchboard` session. They
  record where you came from (tmux option, e.g. `@ondeck_summon` =
  `client<TAB>origin<TAB>unix`) so the lobby can put the cursor on the origin and
  arm `⌫`. If no lobby is running, the binding starts one, as `ondeck switch` does.
- The conductor behaves as on any arrival in the lobby. If it is conducting and
  someone is waiting, it carries you on. If it is held, you stay, and the lobby's
  existing indicator shows which. **No Cmd+S-specific hold, no idle timer.**
- The conductor does not move you while the search line is non-empty or a morphed
  action is open, as it already waits while a lobby prompt is open (`m.creating`,
  `m.deferring`, …). That keeps you from being carried off mid-word.
- `Esc`/`⌫` on an empty search after a Cmd+S arrival go back to the origin, which
  is the last session, through the same path as above. Going back is not a
  walk-away: the origin keeps its place in line and is not snoozed (today's popup
  `⌫` semantics). *(My call.)*
- Pressing Cmd+S again while in the lobby moves the highlight down, as it did in
  the popup.
- Leaving the origin for the lobby counts as skipping it (snoozed), as Cmd+S then
  `Space` does today.

### Ranking fix

`swFuzzyScore` favours word-start letters over a contiguous run, so for `new`,
**Next waiting session** (N, e, W-of-waiting) scores 39 and **New session** 37.
Add a prefix tier: a query that is a contiguous, case-insensitive prefix of a
match word (or of any word in it) ranks above every scattered match, for actions
and for session names alike. `n`/`ne`/`new` must all land on New session.
Add a test with those cases.

## What gets removed

- The popup: `switchertui.go`'s `runSwitcher`/`--open`, `switcherfit.go`'s
  `display-popup` sizing, the `@claudemux_switcher` hold (`switcher.go`,
  `lobbypoll.go`'s read of it), and the popup's request plumbing to the lobby where
  it only existed to cross processes. Matching (`switcherpalette.go`) and the panel
  (`switcherpanel.go`) move into the lobby's model.
- The lobby's `/` find mode (`swfind.go`'s mode). `swFindPRRank` and friends stay
  if the palette still uses them.
- `bin/ondeck`'s bindings for `prefix + S` and `M-S` change from the popup to the
  lobby switch. An older binding is updated as today.

## Docs

The README's switchboard, switcher and keyboard-shortcut sections are rewritten:
one palette in the lobby, the action table with old letters, morphing, Cmd+S as
"go to the switchboard". The switcher screenshots are retaken from the lobby.

## Left to the builder

- Exactly how the palette state lives in `swModel` (embed `switcherModel`, or
  fold its fields in).
- How each morphed action reuses its existing picker or prompt state.
  `m.creating`, `m.reopen` and `m.deferring` already hold the conductor and drive
  rendering, so the morph may be a different rendering of the same state rather
  than new state.
- The summon signal's transport (tmux option read on the lobby's poll, or a
  request file like `backrequest.go`).
- Test migration: the popup's tests (`switchertui_test.go`,
  `switcherpanel_test.go`, `switcherpalette_test.go`) move to lobby-model tests;
  `switchboardtui_test.go`'s one-key tests become letter + Enter.
