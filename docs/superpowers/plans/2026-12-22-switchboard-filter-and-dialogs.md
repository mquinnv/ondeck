# Switchboard Filter and Dialogs Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Searching limits the switchboard's own list, every follow-up opens a centered dialog, and New session cannot land on a maxed account by accident.

**Architecture:** `swModel.View` draws the lobby from a filtered copy of the session list plus an actions block. The morph state (`swmorph.go`) stays as the thing that opens and drives pickers, but is drawn by one dialog renderer over a dimmed lobby. New-picker safeguards live in `swnewpicker.go`, with the log in its own file.

**Tech Stack:** Go, Bubble Tea, lipgloss, charmbracelet/x/ansi. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-22-switchboard-filter-and-dialogs-design.md`

> Since this plan: in the New session dialog `←`/`→` switch accounts and `Tab` completes the project, so read "Tab" there as the arrows, and the log's `source=tab` as `source=arrows`.

## Global Constraints

- All paths below are in `cmd/ondeck-head/` unless they say otherwise.
- No matching or ranking changes; `switcherBest` still picks the highlight.
- Every rendered line fits `m.width`, and the view fits `m.height` (`swAssertFits`).
- Maxed means `rateLimitsMaxed`; unknown meters are never maxed.
- Tests that assert the replaced behaviour are rewritten to the spec, never just deleted; remove only tests of deleted functions.
- Run focused tests while working (`go test ./cmd/ondeck-head -run '<regex>'`); before each commit, `go vet ./cmd/ondeck-head`, `gofmt -l cmd/ondeck-head` (prints nothing) and the full `go test ./cmd/ondeck-head` once (about 85 s). One test run at a time on this machine.
- Do not run `go install`: it restarts Michael's live lobby.
- Commit messages end with the session's attribution lines.

## Review Focus

- A poll removes the highlighted or target session while filtering or in a dialog: no panic, highlight falls to the best match (Task 1, Task 2).
- A pane too small for the dialog (40x10): input and key hints stay visible, nothing overflows (Task 2).
- A transfer finishes after its dialog was hidden and another dialog opened: the new dialog is untouched, the result lands on the status line (Task 3).
- Typed input longer than the dialog, or wide (CJK) text: the end being typed stays visible (Task 2).
- Every account maxed: Tab terminates, launch still possible with two Enters (Task 4).

---

### Task 1: Search filters the lobby's own list

**Files:**
- Create: `swfilter.go`, `swfilter_test.go`
- Modify: `switchboardtui.go` (`View`, `listRows`, `listWindow`), `swpalette.go` (`palItems`), `swpaletteview.go`
- Test: also update `swpaletteview_test.go`, `swpalette_test.go`, `swpalettecover_test.go`

**Interfaces:**
- Produces:
  - `func swFilteredFleet(all []swSession, query string) []swSession`: sessions with `switcherSessionScore >= 0`, passed through `swArrangeFamilies`, with each row's original `From` restored. Input not modified.
  - `func (m swModel) searchLine(w int) string`: the `› ` line, always one line.
  - `const swActionRowsMax = 5`

- [ ] **Step 1: Write failing tests** in `swfilter_test.go`

  - `TestFilteredFleetKeepsLobbyOrder`: fleet `zeta-api`, `mid`, `api`; query `api` gives `zeta-api`, `api` in that order, while `palSelected` is `api`.
  - `TestFilteredFleetOrphanLosesTreeLines`: parent `root` with children `kid-a`, `kid-b` (matching `Created`/`ParentCreated`); query `kid` gives both with `TreePrefix == ""` and `From == ""`; query matching `root` and `kid-b` gives `kid-b` the prefix `"└ "`.
  - `TestFilterDrawsLobbyRows`: 120x40, a deferred session with a blocker, PR, model and context. The two lines of its row in `View()` with a query matching it equal the lines drawn with no query, except for the highlight (compare `ansi.Strip`). Non-matching names are absent.
  - `TestFilterActionsBelowDivider`: query `def` shows a line containing `── actions` below the last session row, and at most 5 action rows; moving down past the fifth keeps the highlighted action visible.
  - `TestFilterActionHighlightKeepsSessions`: 30 matching sessions, 120x24, highlight on an action: the first matching session and the action are both on screen, and `swAssertFits` holds.
  - `TestSearchLineOnTop`: with query `def`, the line `› def▌` comes before the first session row; with none, `› ▌` does; the status line shows the conductor's status in both.
  - `TestFilterSurvivesFleetChange`: highlighted session leaves the snapshot, `palReselect`, `View()`: no panic, `palSelected` is the best remaining match. With zero matches the list area says `no matches`.

- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'Filter|SearchLine'`. Expected: FAIL (undefined / old view).

- [ ] **Step 3: Implement.** Extract the per-session body of `View`'s row loop into a method that takes the session slice and selected index, and use it for both lists. While `pal.query != ""`, the slice is `swFilteredFleet(...)` and the selected index is the highlighted session's, or -1 for an action. `topicW`, `prW`, `acctW` still come from the full fleet. `palItems` takes its session rows from `swFilteredFleet` too, so indexes, Alt+digits and the screen agree. The search line replaces the blank line `View` writes after meters/strip, so `swChromeRows` is unchanged. `listRows`/`listWindow` budget the filtered rows, then 1 divider and `min(5, actions)`; when short, sessions window above and the actions block stays. Give sessions at least 3 lines before the actions block shrinks below 5, and actions always at least the highlighted one. `paletteStatus`'s query part goes; `pal.err` keeps the status line.

- [ ] **Step 4:** Delete what nothing calls any more (`renderRow`, `palRenderRow`, `palColumns`, `switcherArrowHint`, the blocker area) with their tests. The `→` panel and morph rows still draw in the list area until Task 2.

- [ ] **Step 5: Run** the focused tests, then the pre-commit checks. Expected: PASS.

- [ ] **Step 6: Commit** `feat(switchboard): search filters the lobby's own list`

### Task 2: One dialog renderer for every follow-up

**Files:**
- Create: `swdialog.go`, `swdialog_test.go`
- Modify: `swmorph.go`, `switchboardtui.go` (`View`, footer and status cases for prompts, key routing), `swpalettekeys.go`, `swnewpicker.go` and `swreopenpicker.go` (box functions), `sleepwakelobby.go` (forget)
- Test: update `swmorph_test.go`, `swpalettekeys_test.go`, `swnewpicker_test.go`, reopen and sleep/wake key tests

**Interfaces:**
- Consumes: `searchLine`, `swFilteredFleet` (Task 1).
- Produces:
  - `type swDialog struct { title string; input string; hasInput bool; note string; rows []string; footer string }`; `note` is a warning or error line drawn in `swWaitStyle`.
  - `func (m swModel) dialog(inner, maxRows int) (swDialog, bool)`: from the model's state (`pal.morph`, `creating`, `reopen`, `deferring`, `pal.panel`; innermost first), so a prompt opened without a morph draws the same.
  - `func swDialogBox(d swDialog, maxW, maxH int) []string` and `func swDimmed(view string) string` (`ansi.Strip` then faint, per line).
  - `func (m swModel) underDialog() swModel`: the lobby below, with the search as it was.
  - `swMorphOps` for `swActForget` with an `arg` (the confirmation) and for `swActWake` with an `arg` (its wake prompt).

- [ ] **Step 1: Write failing tests** in `swdialog_test.go`

  - `TestDialogForEveryFollowUp`: table over New, New (accounts), Reopen, Defer, Defer until, Edit blocker, Undefer, Sleep, Wake (bare and named), Emit, Forget (bare and named), and `→`. Each: `View()` has a `┌ <title>` line containing the expected title (`New session`, `Defer work`, `Forget nap`, ...), its footer inside the box, and the under-view's search line still showing the typed query.
  - `TestDialogUnderIsDimmed`: a coloured session name outside the box carries no colour escape.
  - `TestDialogEscReturnsToSearch`: type `def`, Enter, type `x`, Esc: no dialog, `pal.query == "def"`, highlight on the same row as before Enter. Same from `→`: Esc in Defer returns to the panel, Esc again to the search.
  - `TestDialogCtrlCClosesAll`: `pal.active()` false and no picker open.
  - `TestDialogForgetConfirm`: `X`, Enter opens `Forget nap`; Enter removes the sleep record; Esc does not; the sleeper waking while it is open makes Enter report `nap is no longer asleep`. No expiry.
  - `TestDialogSmallPane`: 40x10 for every kind above: `swAssertFits`, input line and footer present.
  - `TestDialogLongInputKeepsEnd`: 200 ASCII characters then `END`, and the same with CJK: `END▌` visible, box border intact.
  - `TestDialogSessionGone`: the target or panel session leaves the snapshot: no panic; the panel closes to the search.
  - `TestDialogRefusedSleepShown`: a refused sleep's reason is inside the box.

- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run Dialog`. Expected: FAIL.

- [ ] **Step 3: Implement.** Box: `swBoxFrame`, inner width `min(72, maxW - swDialogFrameW)` with `swDialogFrameW = 4`, title cut with `ansi.Truncate`; when height is short, list rows give way first, then note, never input or footer. List area is a fixed 10 rows (padded) for New, Reopen, the Wake, Forget and Emit session lists and `→` (11 when the session has a blocker), and 2 for Forget's confirmation; `deferArea` is 7 rows (2 hint rows plus 5 completions), 1 for Undefer and a sleeper's Wake, so the box holds still while typing. Each kind's `rows` function supplies the rows; its `status` text splits into input and a hint row (`ansi.Wrap` to the inner width). `palComplete` keeps query, highlight, target and panel instead of clearing them, and Esc and `⌫`-on-empty both take back one step (`palUncomplete` without retyping `typed`). `palRun`'s named Wake and Forget go through `palComplete`, so `palMorphable` is true for them. Remove `forgetAsk`, `forgetAt`, `forgetLive`, `sleepForgetWindow`, the prompts' status-line and footer cases, `newPickBox` and `swReopenBox`.

- [ ] **Step 4: Run** the focused tests, then the pre-commit checks. Expected: PASS.

- [ ] **Step 5: Commit** `feat(switchboard): follow-ups open a centered dialog`

### Task 3: Transfer in a dialog

**Files:**
- Modify: `swtransfer.go`, `swmorph.go`, `swdialog.go`, `swpalettekeys.go`, `switchboardtui.go`
- Test: `swtransfer_test.go`

**Interfaces:**
- Consumes: `swDialog`, `dialog`, the morph table (Task 2); `accountUsage` (`swnewpicker.go`).
- Produces: `swTransferPicker` gains `running bool` and `result string` (failure text; non-empty means finished badly). `swActTransfer` is a `swMorphTable` kind.

- [ ] **Step 1: Write failing tests**

  - `TestSwTransferDialog`: `t`, Enter shows `┌ Transfer api`, `Move this session to:`, one row per choice with the account's usage text, and `Codex`. The status line has no `transfer api →`.
  - `TestSwTransferRunning`: Enter keeps the dialog with `transferring…`; a second Enter launches nothing (`calls` length 1).
  - `TestSwTransferSuccessCloses`: dialog and search gone, status shows `transferred api → api-2 (work)`.
  - `TestSwTransferFailureInDialog`: the box contains `transfer failed, source untouched: boom`; Enter closes it, and so does Esc. Partial success shows `api → api-2 live; ` and the error.
  - `TestSwTransferHiddenResult`: Esc while running returns to the search with `createBusy` still true; then open Defer and deliver the result: Defer's dialog is still open and its input unchanged, and after it closes the status line shows the result.

- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run SwTransfer`. Expected: FAIL.

- [ ] **Step 3: Implement.** `transferDone` writes to the dialog only when `m.transfer` is open, running and its name matches; otherwise the existing status-line path. Remove `transferStatus`. Arrows, Tab and `j`/`k` move as now. Keep the Codex-source and sleeper refusals and the one-launch-at-a-time error.

- [ ] **Step 4: Run** the focused tests, then the pre-commit checks. Expected: PASS.

- [ ] **Step 5: Commit** `feat(switchboard): transfer picks, runs and reports in a dialog`

### Task 4: New session never launches on a maxed account by accident

**Files:**
- Create: `launchlog.go`, `launchlog_test.go`
- Modify: `swnewpicker.go`
- Test: `swnewpicker_test.go`

**Interfaces:**
- Consumes: `swDialog.note` (Task 2), `leastUsedAccount`, `projectAccountFor(cfg, dir, io.Discard)`, `acctMeterOf`, `warnLogPath`.
- Produces:
  - `swNewPicker` gains `preselected string`, `source string` (`"preselect"`, `"tab"`, `"list"`), `maxedAsk bool`, `openMeters string`.
  - `func (m swModel) resolvePick(choice, dir string, now time.Time) (account string, maxed bool)`: a named account is itself; `""` is `leastUsedAccount` in least_used mode, else the project's account for `dir` (when `dir != ""`), else the default; `codexChoice` is never maxed.
  - `func (m swModel) meterSummary(now time.Time) string`: `ameriglide:free 5h=5 wk=5, bespoke:maxed 5h=12 wk=100`; unknown is `name:unknown`.
  - `func launchLogf(format string, args ...any)`: appends `<RFC3339> pid=<n> <line>` to `launches.log` in `warnLogPath`'s directory; 0600, over 1 MiB renamed to `.1`; line breaks flattened with `warnLogFlatten`; failures go to `teardownLogf`.

- [ ] **Step 1: Write failing tests**

  - `TestNewPickTabSkipsMaxed`: least_used, accounts `ameriglide` 5%, `bespoke` weekly 100%: from the `ameriglide` preselect, a full cycle of Tab and one of Shift+Tab never has `account == "bespoke"`. With bespoke's meters unknown it is reached.
  - `TestNewPickTabSkipsMaxedDefault`: project mode, default maxed: Tab never lands on `""`.
  - `TestNewPickTabAllMaxed`: Tab terminates and lands on `codexChoice`. Single account, maxed: Tab alternates `""` and `codexChoice`.
  - `TestNewPickMaxedNeedsSecondEnter`: choose bespoke through `N`; Enter on a project returns a nil cmd with `⚠ bespoke is maxed. Enter again to launch` in the box; Enter launches on `bespoke`. After the first Enter, any of Down, a letter or Tab withdraws the warning, and the next Enter on a maxed account asks again.
  - `TestNewPickMaxesOutWhileOpen`: free at open, maxed before Enter: asks. The reverse launches on the first Enter.
  - `TestNewPickPinnedAccountMaxed`: project mode, choice `""`, project file pins a maxed account: asks, naming that account.
  - `TestNewPickPreselectSkipsMaxed`: least_used with the default maxed preselects the other.
  - `TestNewPickNoteOnlyOnPreselected`: `(least used)` disappears after Tab and returns when the choice does.
  - `TestNewPickLogsLaunch`: with `ONDECK_WARN_LOG_DIR` at a temp dir, three launches log `source=preselect`, `source=tab`, `source=list confirmed=true`, each with `account=`, `resolved=`, `target=`, `open=[...]` and `launch=[...]`. File mode is 0600. Esc logs nothing.
  - `TestLaunchLogRotates` in `launchlog_test.go`.

- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'NewPick|LaunchLog'`. Expected: FAIL.

- [ ] **Step 3: Implement** in `openNewPicker`, `cycleAccount`, `newPickKey` and `newPickAccountLine`. The warning uses `m.claude.Label(account)`. Single-account mode never skips `""`. `cycleAccount` tries at most `len(choices)` steps. Log at the Enter that launches, Codex launches included. Accepting the preselection from the `N` list counts as `list`.

- [ ] **Step 4: Run** the focused tests, then the pre-commit checks. Expected: PASS.

- [ ] **Step 5: Commit** `fix(new-session): skip and confirm maxed accounts, log every launch`

### Task 5: Help, README and demo shots

**Files:**
- Modify: `headhelp.go`, `README.md` (the palette, new session, transfer and forget passages, and the screenshot alt texts near lines 121-134), `scripts/demo/shoot.mjs`, `scripts/demo/README.md`
- Images: `docs/screenshots/lobby-search.png`, `lobby-new-session.png` and their `-light` versions, plus a new `lobby-transfer.png`

- [ ] **Step 1:** Rewrite those passages to the spec: search filters the list, "Morphs" becomes "Dialogs", Esc goes back a step, Transfer's dialog, Forget without `enter` on the status line, maxed accounts and `~/.claude/claudemux/launches.log`. Remove every "morphs into", "turns into `New session ›`" and "opens on the status line". Update `switchboardShortcuts` the same way.
- [ ] **Step 2:** In `shoot.mjs`, wait for `┌ New session` in place of `New session ›`, and add a transfer shot (`t`, Enter, wait for `┌ Transfer`).
- [ ] **Step 3:** Retake the shots as `scripts/demo/README.md` describes, and look at each image. If the demo cannot run here, leave the old images and report that; never hand-make one.
- [ ] **Step 4: Run** `grep -n 'morph' README.md` (no output) and the pre-commit checks.
- [ ] **Step 5: Commit** `docs: switchboard filtering, dialogs and maxed-account guard`
