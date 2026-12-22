# Palette into Switchboard Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the Cmd+S switcher popup with a type-to-search command palette built into the switchboard (lobby). Actions that take an argument morph in place, and Cmd+S switches to the lobby.

**Architecture:** The popup's matching and action model (`switcherpalette.go`, `switcherpanel.go`, `switcherevents.go`, `switcherblocker.go`) is re-homed onto the lobby's `swModel` as a `swPalette` sub-state. Popup-only plumbing that existed to cross processes (the new/back request options, the hold stamp, display-popup sizing) is deleted. Morphing reuses the lobby's existing picker and prompt state (`m.creating`, `m.reopen`, `m.deferring`), rendered on the palette's search line instead of in a separate box.

**Tech Stack:** Go, Bubble Tea, lipgloss, tmux, bash (`bin/ondeck`).

**Spec:** `docs/superpowers/specs/2026-12-21-palette-into-switchboard-design.md`

## Global Constraints

- All work in `cmd/ondeck-head/` and `bin/ondeck`, `README.md`. Tests run with `go test ./cmd/ondeck-head/...` from the repo root.
- Never run load or stress tests on this machine. Run one test invocation at a time.
- Every printable key is search text, always. No key's meaning may depend on a list of reserved letters.
- There is no Cmd+S-specific conductor hold and no idle timer. The conductor waits only while the palette query is non-empty or a morph or prompt is open.
- A single letter typed alone selects its action first (`swActionKeyScore` = 500). Case counts (`d` defers, `D` edits the blocker).
- Space completes a morph only when the text before it is the highlighted argument-taking action's key letter or the first word of its label. Otherwise it is search text.
- The web remote and the session head's status-pane keys (`tui.go`) are out of scope. Do not change them.
- Commits end with:
  ```
  Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_01LdaUrMtrbtUdBWG7Pi9sn8
  ```

## Review Focus

1. **Typing while the conductor is about to move.** A key arriving in the same poll as a conductor escort must not land in another session's pane. With a non-empty query, the conductor must not move the client. Test: Task 3 `TestPaletteQueryHoldsConductor`.
2. **The fleet changes under a query.** A session ending or appearing between keystrokes must keep the highlight on the same item key, or on the best match if that item is gone. It must never point past the end of the list. Test: Task 2 `TestPaletteReselectAfterFleetChange`.
3. **Empty fleet.** With no sessions, typing still lists actions (New session, Reopen). `Enter` on an empty result does nothing, and no session-targeted action is offered. Test: Task 3 `TestPaletteEmptyFleet`.
4. **A sleeper as the target.** Defer, Priority and Stay are not offered on a sleeping target. Wake and Forget are, as the lobby's keys refused today. Test: Task 2 `TestPaletteTargetSleeper`.
5. **⌫ held down.** Holding ⌫ to clear a long query must stop at empty and must not leave the lobby. Leaving needs a fresh ⌫ press after the query was empty (the popup's `typed` rule). Test: Task 3 `TestPaletteBackspaceHeldDoesNotLeave`.

---

### Task 1: Prefix tier in palette ranking

**Files:**
- Modify: `cmd/ondeck-head/switcherpalette.go` (`switcherActionScore`, `switcherSessionScore`, new const)
- Test: `cmd/ondeck-head/switcherpalette_test.go`

**Interfaces:**
- Produces: `swPrefixScore = 200` (const), and `swPrefixMatch(query, text string) bool`. The latter is true when the trimmed, case-folded query is a prefix of `text` or of any word in `text`, where words split on space, `-`, `_`, `.`, `/` and `—`.

- [ ] **Step 1: Write the failing test** `TestActionPrefixBeatsScattered`. Build the actions the popup lists with a lobby live. For each query in `n`, `ne`, `new`, `New`, assert that the top-scoring action's `kind == swActNew`. Add `TestSessionPrefixBeatsScattered`: sessions `r-e-m` and `remix`, query `rem`, and `remix` must outrank. Keep the existing PR-number tests passing, since PR scores (900/1000) stay above the prefix tier.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'PrefixBeatsScattered' -v`. Expected: FAIL. `new` picks `swActNext`, scoring 39 against 37.
- [ ] **Step 3: Implement.** In both score functions, when `swPrefixMatch` holds for a match word (actions) or the name (sessions), return `swPrefixScore + fuzzy`. Leave the single-key rule (500) and the PR tiers untouched. A prefix match must still be a fuzzy match, so add the fuzzy score to keep longer prefixes ordered.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head -run 'Palette|Switcher|PrefixBeats' -v`. Expected: PASS, no regressions.
- [ ] **Step 5: Commit** `fix(palette): a typed prefix outranks scattered word-start matches`.

### Task 2: Palette state and listing on the lobby model

**Files:**
- Create: `cmd/ondeck-head/swpalette.go`
- Modify: `cmd/ondeck-head/switcherpalette.go`, `switcherpanel.go`, `switcherevents.go`, `switcherblocker.go`. Re-receiver the listing methods from `switcherModel` to `swModel`, reading lobby state instead of popup fields.
- Modify: `cmd/ondeck-head/switchboardtui.go` (`swModel` gains `pal swPalette`)
- Test: `cmd/ondeck-head/swpalette_test.go`. Port the listing cases from `switcherpalette_test.go` and `switcherpanel_test.go` there.

**Interfaces:**
- Produces:
  ```go
  type swPalette struct {
      query      string
      typed      bool   // typed since the query was last empty; ⌫-leaves rule
      sel        int    // index into m.palItems()
      selKey     string // switcherItem.key() of the highlight, for reselect
      target     string // session name the per-session actions act on
      panel      string // session whose → list shows, "" for main
      savedQuery string
      savedKey   string
      morph      *swMorph // Task 6; nil when no action is completed
  }
  func (p swPalette) active() bool // query != "" || panel != "" || morph != nil
  func (m swModel) palActions() []switcherAction
  func (m swModel) palItems() []switcherItem    // main list or panel list
  func (m swModel) palTarget() (swSession, bool)
  func (m *swModel) palSetQuery(q string)        // sets query, typed, re-best via switcherBest
  func (m *swModel) palReselect()                // keep selKey across a snapshot, else best
  ```
- `palActions` keeps the popup's actions and their order, with these changes:
  - **Open switchboard is gone.**
  - **Back to *X*** uses the arrival origin (Task 8) instead of `backTarget`, and is omitted when there is none.
  - **Next, Restart and Conduct** are always offered, since the lobby is live by definition.
  - **Per-session actions** (`currentActions`) are built for `palTarget()`. Their labels name the target: `"Defer " + name + "…"`, and the same pattern for the rest.
- `palTarget`: `m.pal.target` is set to `m.snap.Sessions[m.sel].Name` at the moment the query goes from empty to non-empty, and cleared when it returns to empty.
- Popup fields map to lobby data: `all` → `m.snap.Sessions` (lobby order, not MRU), `conduct` → the lobby's own mode, `events`/`stayArmed`/`sleepers`/`sleeperBlockers` → the same lobby data the lobby already polls. Add a poll field where the lobby lacks one, reading it the way `switcherFetch` does.

- [ ] **Step 1: Write failing tests.**
  - `TestPaletteItemsMatchPopup`: port the main-list ordering cases.
  - `TestPaletteTargetFrozenAtFirstKey`: `sel` on `remix-3`, type `d`. Assert the top item is `swActDefer` with `arg == "remix-3"` and label `Defer remix-3…`.
  - `TestPaletteTargetSleeper`: target is a sleeper. Assert no `swActDefer`, `swActPriority` or `swActStay`, and assert `swActWake` is present.
  - `TestPaletteReselectAfterFleetChange`: highlight `beejax-2`, then apply a snapshot without it. Assert `sel < len(items)` and that `sel` is the best match.
  - `TestPaletteEmptyQueryNoItems`: an empty query gives `palItems() == nil`. The lobby list renders as today.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'Palette' -v`. Expected: FAIL, undefined `swPalette`.
- [ ] **Step 3: Implement** as in Interfaces. Leave `switcherModel` compiling until Task 9 deletes it: where a method moves, delete the popup's copy and adjust the popup to the extent it still builds, or keep thin wrappers. Task 9 removes whatever remains.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head/...`. Expected: PASS.
- [ ] **Step 5: Commit** `refactor(palette): list sessions and actions from the lobby model`.

### Task 3: Lobby keys go to the palette; actions run in-process

**Files:**
- Create: `cmd/ondeck-head/swpalettekeys.go` (`func (m swModel) paletteKey(msg tea.KeyMsg) (swModel, tea.Cmd)`, `func (m swModel) palRun(it switcherItem) (swModel, tea.Cmd)`)
- Modify: `cmd/ondeck-head/switchboardtui.go`. The `tea.KeyMsg` branch (~1640–1880) calls `paletteKey` after the modal branches (help, creating, reopen, deferring, restore). Delete the one-letter `case`s (`/ R n N u d D s S X p v c j k q space enter`) and the `m.finding` branch. Add `m.pal.active()` to both conductor/auto-restart gates (~888 and ~3002), in place of `m.finding`.
- Delete: `cmd/ondeck-head/swfind.go`'s mode (`startFind`, `findKey`, `finding`, `findInput`, and its render hooks). Keep `swFindRank`/`swFindPRRank` if `switcherSessionScore` still uses them.
- Test: `cmd/ondeck-head/swpalettekeys_test.go`. Rewrite one-key tests in `switchboardtui_test.go` as letter + `Enter`.

**Interfaces:**
- Consumes: Task 2's `swPalette` and the `palX` methods.
- Key map in `paletteKey`:

  | Key | Does |
  |---|---|
  | printable rune (including space mid-query) | appended to `query` |
  | `↑`/`↓`, `ctrl+p`/`ctrl+n`, `tab`/`shift+tab` | move the highlight. Task 6 refines `tab`. On an empty query these move `m.sel` as `j`/`k` did. |
  | `enter` | `palRun(highlighted)`. On an empty query, `m.sel`'s session, as today's `enter`. |
  | `alt+1`…`alt+9` | the Nth session row |
  | `→` / `←` | open / close the panel, as the popup does |
  | `esc` | clear the query, or close the panel. On an empty query, Task 8's back. |
  | `backspace`/`delete` | edit the query. On an empty query with `!typed`, Task 8's back. |
  | space on an empty query | `toggleStandby` + `publishConductCmd`, as today |
  | `ctrl+r` | restart the fleet at once |
  | `ctrl+c` | quit |

- `palRun` dispatch:
  - a session row: `swSwitchCmd`
  - `swActNew`/`swActNewAccounts`: `openNewPicker` (Task 6 makes this a morph)
  - `swActReopen`: `openReopenPicker`
  - `swActConduct`: as space
  - `swActNext`: `applyLobbyRequest(lobbyRequest{kind: newRequestNext…})`, or its underlying conductor call directly
  - `swActRestart`: `restartFleet`
  - `swActEmit`: `switcherEmit` in a `tea.Cmd`
  - `swActStay`: `switcherStayArm`
  - `swActPriority`: the old `p` body
  - `swActDefer*`/`swActSleep*`/`swActWake`: the old `openDeferPrompt`, `openDeferEdit`, `openSleepPrompt` and wake calls, on the target
  - `swActWrap`/`swActEnd`: `switcherEndRequest`
  - `swActOpenPR`/`swActCopyPR`: as the popup
  - After any run, clear the palette.
  - A failed command sets `m.pal`'s error line, which is shown as the popup's `errLine` was.

- [ ] **Step 1: Write failing tests.**
  - `TestPaletteLetterEnterRunsAction`, table-driven:
    - `n`↵ opens the new picker
    - `u`↵ opens reopen
    - `d`↵ opens the defer prompt on the target
    - `p`↵ flips `Priority` on the target
    - `D`↵ opens the defer edit
    - `x`↵ issues a wrap for the target's head pane (inject an `endFn` seam on `swModel`)
  - `TestPaletteQueryHoldsConductor`: with a query `re`, a snapshot where another session starts waiting must not produce a switch. Assert the conductor gate returns false.
  - `TestPaletteEmptyFleet`
  - `TestPaletteBackspaceHeldDoesNotLeave`: type `abc`, then four ⌫. Assert no switch cmd and the query is empty. A fifth, fresh ⌫ (with `typed` reset by the empty query and a new key event) does leave.
  - `TestPaletteSpaceEmptyTogglesConduct`
  - `TestPaletteSpaceMidQueryIsText`: `later today` keeps the space.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'Palette' -v`. Expected: FAIL.
- [ ] **Step 3: Implement** per the tables. Give `swModel` function-valued seams for side effects that tests must observe (`endFn`, `emitFn`, `stayFn`, `openFn`, `copyFn`), defaulting to the popup's existing functions.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head/...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(switchboard): every key searches; actions run from the palette`.

### Task 4: Render palette results in the lobby

**Files:**
- Modify: `cmd/ondeck-head/switchboardtui.go`. In `View`, `listWindow` and `listRows`, a non-empty query or open panel replaces the list rows with the palette rows. The status line shows the query with a cursor, replacing the find-mode status line (~2348, ~2546, ~2608).
- Modify: `cmd/ondeck-head/switchertui.go` → move `renderRow`, `renderAction`, `switcherArrowHint`, `columns`, `switcherStateCell` and `switcherDeferMark` into `cmd/ondeck-head/swpaletteview.go` as `swModel` methods.
- Test: `cmd/ondeck-head/swpaletteview_test.go`, plus golden updates in `switchboardtui_test.go` where the status line changed.

**Interfaces:**
- Produces: `func (m swModel) paletteRows(w, h int) []string` and `func (m swModel) paletteStatus(w int) string`.
- Layout:
  - Rows are drawn as the popup draws them: Sessions with the PR glyph, then Actions, with hints faint.
  - The `blocked on: …` area appears under them (`blockerArea`).
  - The preview box follows the highlighted session row, and is unchanged when an action is highlighted.
  - The meters and header stay.
  - The faint `→` appears on the highlighted session row.

- [ ] **Step 1: Write failing tests.**
  - `TestPaletteViewShowsSessionsThenActions`: query `re`, width 100. The lines contain `remix` before `Reopen a closed session`.
  - `TestPaletteViewEmptyQueryIsLobby`: the output equals the pre-change lobby render for the same snapshot.
  - `TestPaletteStatusShowsQuery`
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'PaletteView|PaletteStatus' -v`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head/...`. Expected: PASS. Then check a real render with `bash scripts/demo/up.sh` followed by `node scripts/demo/shoot.mjs` (see `scripts/demo/README.md`), and look at the switchboard shot with a query typed.
- [ ] **Step 5: Commit** `feat(switchboard): draw palette results in the lobby`.

### Task 5: The remaining lobby keys become actions

**Files:**
- Modify: `cmd/ondeck-head/switcherpalette.go`. Add kinds `swActPreview`, `swActCompact`, `swActHelp`, `swActQuit`, `swActReload` and `swActForget` to `palActions`.
- Modify: `cmd/ondeck-head/swpalettekeys.go` (`palRun` cases). Modify the restore strip's key handling in `switchboardtui.go`/`swrestore.go` so it is offered as actions.
- Test: `cmd/ondeck-head/swpalettekeys_test.go`

**Interfaces** (label, keys, match words, and what `palRun` does):

| Kind | Label | Keys | Match words | Does |
|---|---|---|---|---|
| `swActPreview` | `Hide preview` / `Show preview` | `v` | `preview` | the old `v` body |
| `swActCompact` | `Compact list` / `Full list` | `c` | `compact`, `list` | the old `c` body |
| `swActHelp` | `Help` | `?` | `help`, `keys` | `helpVisible = true` |
| `swActQuit` | `Quit switchboard` | `q` | `quit`, `exit` | `tea.Quit` |
| `swActReload` | `Restart switchboard` | `R` | `restart switchboard`, `reload` | `m.restart = true; tea.Quit` |
| `swActForget` | `Forget <sleeper>…` | `X` | `forget` | one per sleeper |

- `swActForget` asks once on the status line, `forget <name>? enter`, then runs `sleepForgetKey`'s forget. This replaces the press-twice `X`.
- Restore strip: while it shows, each of its choices is an action (`Restore all`, `Restore…`, `Dismiss restore`), found by the strip's old letters and their words.
- Help text (`switchboardHelpKey`'s content) is rewritten to describe the palette: type to search, letter + `Enter`, `→`, `Esc`/`⌫`, `Space`.

- [ ] **Step 1: Write failing tests.**
  - `TestPaletteLobbyKeyActions`, table-driven over `v c ? q R`: each letter + ↵ has the old effect.
  - `TestPaletteForgetConfirms`: `X` + ↵ does not forget yet. A second ↵ does.
  - `TestPaletteRestoreActions`: while the strip shows, `s` + ↵ runs the restore the strip's `s` ran.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'LobbyKeyActions|Forget|RestoreActions' -v`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head/...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(switchboard): lobby keys live on as palette actions`.

### Task 6: Morphing: framework, New session, Reopen

**Files:**
- Create: `cmd/ondeck-head/swmorph.go`
- Modify: `cmd/ondeck-head/swnewpicker.go`, `swreopenpicker.go`. Their boxes are no longer drawn as overlays when opened by a morph. Their rows render through `paletteRows`, and their filter text is `m.pal.morph.arg`.
- Modify: `cmd/ondeck-head/swpalettekeys.go`
- Test: `cmd/ondeck-head/swmorph_test.go`

**Interfaces:**
```go
type swMorph struct {
    act switcherAction // the completed action
    arg string         // text after "<label> › "
}
func swMorphs(k switcherActionKind) bool // true for New, NewAccounts, Reopen, Emit, Wake, Defer*, Sleep*, Forget
func (m *swModel) palComplete(a switcherAction) // opens the morph: sets m.pal.morph and opens the underlying picker/prompt state
func (m *swModel) palUncomplete()               // ⌫ on empty arg: close the picker/prompt, query = first word of the label
func swSpaceCompletes(query string, a switcherAction) bool // query == one of a.keys, or == first word of a.label (case-insensitive)
```

- **Triggers:**
  - `tab` on a highlighted morphing action.
  - `enter` on a highlighted morphing action.
  - space when `swSpaceCompletes(query, highlighted.act)`.
  - `tab` on anything else moves down, as in Task 3.
- **While a morph is open**, keys are forwarded to the underlying handler:
  - `newPickKey` for New and NewAccounts, where `tab` keeps cycling the account as the picker does today.
  - `reopenKey` for Reopen.
  - The handler's filter text is mirrored into `morph.arg`.
  - The status line reads `New session › acm▏`.
  - `esc` closes the morph and the palette.
- **Fallbacks are unchanged.** For example, New with no matching project hands `arg` to the launcher.

- [ ] **Step 1: Write failing tests.**
  - `TestMorphTabCompletesNew`: `new` then `tab`. Assert `morph.act.kind == swActNew` and `m.creating`.
  - `TestMorphSpaceCompletes`, table: `n␣` completes, `new␣` completes, `defer␣` completes Defer, `ne␣` does not (query becomes `ne `), and `later today` does not complete.
  - `TestMorphArgFiltersProjects`: `new␣acm`. The picker's filter is `acm`, and `enter` launches the acme project (inject the launch seam the picker tests already use).
  - `TestMorphBackspaceUncompletes`: `new␣` then ⌫. The morph is nil and the query is `new`.
  - `TestMorphReopen`: `u␣` completes Reopen.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'Morph' -v`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head/...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(switchboard): completing New session or Reopen morphs the search line`.

### Task 7: Morphing: Defer, Sleep, Edit blocker, Wake, Emit, Forget

**Files:**
- Modify: `cmd/ondeck-head/swmorph.go`, `swpalettekeys.go`, and the defer and sleep prompt render paths in `switchboardtui.go`. They render through `paletteRows`/`paletteStatus` when opened by a morph.
- Test: `cmd/ondeck-head/swmorph_test.go`

**Interfaces:**
- Consumes: Task 6's `swMorph`, `palComplete` and `palUncomplete`.
- How each action's argument works:

  | Action | Argument list | Enter |
  |---|---|---|
  | Defer / Edit blocker / Sleep / Sleep, edit blocker | the deferring prompt's input. Its completions (session names, events) are the list rows. Edit blocker prefills `arg` with the current blocker. | runs the prompt's own `enter` path |
  | Defer until… | `untilPromptKey` stays the time selector | as the prompt does |
  | Wake | the sleepers, filtered by `arg` | the existing wake prompt for that sleeper |
  | Forget | the sleepers, filtered by `arg` | the Task 5 confirm |
  | Emit | `switcherEventItems(arg, m.events)`. An unknown `@name` offers `Emit @name (new)`. | emits |

- [ ] **Step 1: Write failing tests.**
  - `TestMorphDeferTypesBlocker`: target `remix-3`, `d␣waiting on CI`↵ defers `remix-3` with that blocker (assert through `lobbyDeferCmd`'s seam).
  - `TestMorphEditBlockerPrefills`
  - `TestMorphEmitNewEvent`: `emit␣@deploy`↵ emits `deploy`.
  - `TestMorphWakeFilters`
  - `TestMorphDeferUntilOpensSelector`: `until`↵ opens the selector.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'Morph' -v`. Expected: the new tests FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head/...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(switchboard): defer, sleep, wake, emit and forget morph in place`.

### Task 8: Cmd+S goes to the lobby; back to the origin

**Files:**
- Modify: `bin/ondeck` (`bind_switcher_keys`, rename to `bind_lobby_keys`, and its comment block)
- Modify: `cmd/ondeck-head/swconductor.go` (add `unsnooze`)
- Modify: `cmd/ondeck-head/switchboardtui.go` (arrival origin, Esc/⌫ back, Back action, Cmd+S-in-lobby moves down)
- Test: `cmd/ondeck-head/swpalettekeys_test.go`, `swconductor_test.go`

**Interfaces:**
- `func (c *conductor) unsnooze(name string)`: deletes `c.snoozed[name]`.
- The `swModel` field `arrivedFrom string` is set where `swArrivedFrom` already moves the cursor (~1389). It is cleared when the client leaves the lobby.
- `func (m swModel) backToOrigin() (swModel, tea.Cmd)`:
  - when `arrivedFrom != ""`: calls `m.cond.unsnooze(arrivedFrom)` and returns `swSwitchCmd(m.cond.client, arrivedFrom, nil)`
  - otherwise: `swSwitchLastCmd(m.cond.client)`
  - Esc on an empty query, ⌫ on an empty query with `!typed`, and the `Back to <origin>` action all use it.
- tmux bindings, with `$HEAD` the shell-quoted head path:
  ```
  bind-key S   if-shell -F '#{==:#{session_name},switchboard}' 'send-keys -t =switchboard Down' 'if-shell "tmux has-session -t =switchboard" "switch-client -t =switchboard" "new-session -d -s switchboard \"exec $HEAD switchboard\" ; switch-client -t =switchboard"'
  bind-key -n M-S  (same)
  ```
  The rebind rules stay as they are: free, already ours, or ondeck's old `switch-client -t =switchboard` line. "Ours" now also matches the old ` switcher ` line, so an upgrade replaces the popup binding.

- [ ] **Step 1: Write failing tests.**
  - `TestBackToOriginUnsnoozes`: the conductor snoozed `remix` on the walk-away. `arrivedFrom = "remix"`, then Esc on an empty query. Assert `remix` is not in `snoozed` and the cmd switches to `remix`.
  - `TestBackWithoutArrivalSwitchesLast`
  - `TestBackActionLabelNamesOrigin`
  - `TestCmdSArrivalConductsAsUsual`: conducting, a session waiting, an arrival from `remix`. The conductor moves the client on, as for any lobby arrival.
- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'Origin|BackWithout|BackAction|CmdSArrival' -v`. Expected: FAIL.
- [ ] **Step 3: Implement.** Then edit `bind_lobby_keys` in `bin/ondeck`.
- [ ] **Step 4: Run** `go test ./cmd/ondeck-head/...` and `bash -n bin/ondeck`. Expected: PASS, no syntax errors. Then check by hand in a scratch tmux server, never the user's: `tmux -L odtest -f /dev/null new -d`, source the binding with a fake `$HEAD`, and run `tmux -L odtest list-keys -T prefix S`. It should show the new line. `tmux -L odtest kill-server` afterwards.
- [ ] **Step 5: Commit** `feat(switchboard): Cmd+S goes to the lobby; Esc/⌫ return without a snooze`.

### Task 9: Delete the popup

**Files:**
- Delete: `cmd/ondeck-head/switchertui.go` (whatever Tasks 2 and 4 did not move), `switcherfit.go`, `switcherfit_test.go`, `switchertui_test.go`, `switcher_hold_test.go`, `newrequest.go`, `backrequest.go`, and their tests, once nothing else uses them.
- Modify: `cmd/ondeck-head/switcher.go`. Delete `switcherOption`, `switcherHoldTTL`, `switcherHoldValue`, `switcherHoldFresh` and `switcherHeld`. Keep `swLobbySession`. Keep `parseLastAttached` and `switcherOrder` only if still used.
- Modify: `cmd/ondeck-head/lobbypoll.go`. Drop the `lobbyTagSwitcher` read, the new and back request reads, and `m.switcherHold`.
- Modify: `cmd/ondeck-head/main.go`. Drop `"switcher"` from `knownSubcommands` and from the dispatch at ~150.
- Modify: `cmd/ondeck-head/headhelp.go`, `config.go`, `onboard.go`. Fix any text that mentions the popup.

- [ ] **Step 1:** Run `grep -rn "switcherModel\|runSwitcher\|switcherOption\|newRequestOption\|backRequestOption\|switcherHold" cmd/ondeck-head`. Make a list of every hit to remove.
- [ ] **Step 2: Delete and fix.** Then run `go build ./... && go vet ./cmd/ondeck-head`. Expected: clean.
- [ ] **Step 3: Run** `go test ./cmd/ondeck-head/...`. Expected: PASS. Rerun the grep from Step 1: it should print nothing.
- [ ] **Step 4: Commit** `refactor: remove the switcher popup`.

### Task 10: README and screenshots

**Files:**
- Modify: `README.md`:
  - the Cmd+S intro (~89–96)
  - the switchboard skip paragraph (~407)
  - the switcher section (~414–478), which becomes "The palette", inside The switchboard
  - "Reopening a closed session" (~480)
  - Keyboard shortcuts (~605–635): Cmd+S is now "go to the switchboard", and the Cmd+Shift+S paragraph says it still works as `M-S`
  - line ~192 (theme)
- Modify: `docs/screenshots/switcher*.png`. Replace them with the lobby showing a typed query and a morphed `New session ›`, produced with `scripts/demo` (`scripts/demo/README.md`). Update the README `<img>` references.

**Interfaces:**
- The action table keeps its columns (Action | Finds it | Does). Add rows for Task 5's actions, a "Morphs into" note on each argument-taking action, and the space/`Tab`/`Enter` completion rule, including that **Defer until…** is reached by `until`, `later` or `date`.

- [ ] **Step 1:** Rewrite the sections. Then run `grep -n "popup\|switcher" README.md`. Every remaining hit should refer to the arrival card or history.
- [ ] **Step 2:** Produce the screenshots with `bash scripts/demo/shoot.sh` (the demo stack, never the live fleet). Inspect each PNG.
- [ ] **Step 3: Commit** `docs: the switchboard is the palette`.
