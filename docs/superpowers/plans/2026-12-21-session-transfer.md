# Session Transfer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `ondeck transfer <session> [-a account | --codex]` moves a live ondeck Claude session to another Claude account (verbatim resume) or to Codex (fresh agent reads the transcript), closing the source into the undo-close pile, with a lobby key `t` and an `ondeck-transfer` skill.

**Architecture:** A new `ondeck-head transfer` subcommand holds all logic (record lookup, account choice, transcript id rewrite, kill-and-archive, launch via the existing launcher, liveness wait, rollback, dependent relink). `bin/ondeck transfer` passes through to it. The lobby's `t` and the skill both run that subcommand.

**Tech Stack:** Go (cmd/ondeck-head, bubbletea lobby), bash launcher (bin/ondeck), tmux.

**Spec:** docs/superpowers/specs/2026-12-21-session-transfer-design.md

## Global Constraints

- Never type into the source pane; never send `teardown.command` or `/exit` to it. The source is ended only by tmux `kill-session`.
- A failed transfer always ends with the source live again (Claude→Claude: transcript restored from backup and reopened on its original account; Claude→Codex: source is never closed before the target is live).
- Never two live agents on one transcript: Claude→Claude closes the source before launching the target.
- The `-r` account guard in `resolveAccount` (accountcmd.go) is NOT loosened. Transfer gets past it because the source heartbeat is archived (closeSessionRecord) before relaunch, so `recordedAccount` finds no record. Transfer verifies no heartbeat with the session id remains before launching.
- Transcript files are private: written 0600, directories 0700, written atomically (temp file + rename in the same dir).
- Success = target's `@claudemux_state` is a published state other than `Starting`, `Error`, or `Blocked:*`, AND no pane of the target session shows the account dialog (`quietDialogOn(capture) == quietAccountDialog`), within 30s.
- Without `-a`: target = other Claude account with `acctFree`, lowest pressure; else `acctUnknown`; if only maxed accounts remain, refuse, naming them. An explicit `-a` always goes through (except == source).
- Refuse when the caller runs inside the source session (`$TMUX_PANE`'s session == source): the kill would kill the transfer mid-way.
- Codex→Claude and Codex→Codex are refused ("Codex sessions can't be transferred yet").
- `.claude.json` identity: `<config_dir>/.claude.json` → `.oauthAccount.accountUuid` / `.organizationUuid`; for an account with empty config dir (the `~/.claude` one) the file is `~/.claude.json`.
- Commit trailer on every commit:
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` and
  `Claude-Session: https://claude.ai/code/session_016sp4EKmP9PQb4EvhtUU6uT`
- No load tests; one `go test` run at a time (`go test ./cmd/ondeck-head/ -run <pattern>`). Never kill or transfer a session you did not start.

## Review Focus

1. **Transcript with a sibling `<id>/` dir of subagent transcripts** — all `.jsonl` under it are rewritten and backed up too, or a resumed subagent lookup trips the dialog. Test in Task 1 (`TestRewriteTranscriptIncludesSubagents`).
2. **A session already transferred once (multi-hop)** — the rewrite replaces whatever account/org ids the transcript carries, not only the source config's ids. Test in Task 1 (`TestRewriteReplacesAnyPriorIDs`).
3. **Dependents deferring on / parented to the source** — after transfer their `@claudemux_defer_on_created` must match the new session's creation time (Claude→Claude keeps the name but tmux creation changes; Codex changes the name), or their defer is released as "blocker closed". Test in Task 4 (`TestRelinkDependentsUpdatesCreated`).
4. **Dying head rewrites its heartbeat after archive** — close waits for the session's pane pids to exit before `closeSessionRecord`, then re-checks no heartbeat carries the id. Test in Task 3 (`TestCloseForTransferRefusesLingeringHeartbeat`).
5. **Transfer invoked from inside the source session** — refused before anything happens. Test in Task 5 (`TestTransferRefusesOwnSession`).

---

### Task 1: Transcript account-id rewrite with backup

**Files:**
- Create: `cmd/ondeck-head/transferrewrite.go`
- Test: `cmd/ondeck-head/transferrewrite_test.go`

**Interfaces:**
- Produces:
  - `type accountIdentity struct { AccountUUID, OrgUUID string }`
  - `func rewriteAccountIDs(data []byte, to accountIdentity) ([]byte, int)` — replaces the value of every `"accountUuid":"<36-char uuid>"` and `"organizationUuid":"<uuid>"` with `to`'s; returns count replaced. Regex on the key/value pair, value `[0-9a-fA-F-]{36}`.
  - `func transcriptFiles(jsonl string) []string` — `jsonl` plus every `*.jsonl` under `strings.TrimSuffix(jsonl, ".jsonl")/` (recursive), sorted.
  - `func rewriteTranscriptAccount(jsonl string, to accountIdentity, backupDir string) (restore func() error, err error)` — copies every file from `transcriptFiles` into `backupDir` (mirroring paths relative to `filepath.Dir(jsonl)`, plus a `manifest` of absolute paths), then rewrites each in place atomically. On any error mid-way it restores what it already rewrote and returns the error. `restore` copies the backups back atomically; it is idempotent. Caller deletes `backupDir` on success.
  - `func transferBackupDir(sessionID string) string` — `~/.claude/claudemux/transfer/<id>` (via `os.UserHomeDir`; var `transferBackupDirFn` for tests).

- [ ] **Step 1: Write failing tests** in `transferrewrite_test.go`:
  - `TestRewriteAccountIDs`: input with two `accountUuid` and one `organizationUuid` (old values), plus an unrelated `"sessionId":"<uuid>"`; expect 3 replaced, sessionId untouched.
  - `TestRewriteReplacesAnyPriorIDs`: records carrying two different old account uuids → both become `to.AccountUUID`.
  - `TestRewriteTranscriptIncludesSubagents`: temp dir with `<id>.jsonl` and `<id>/subagents/agent-1.jsonl` and `<id>/tool-results/x.txt`; after rewrite both `.jsonl` carry the new ids, `x.txt` unchanged; files are mode 0600.
  - `TestRewriteTranscriptRestore`: after rewrite, `restore()` returns byte-identical originals; calling it twice is fine.
- [ ] **Step 2:** Run `go test ./cmd/ondeck-head/ -run 'TestRewrite'` — expect FAIL (undefined).
- [ ] **Step 3:** Implement the interfaces above in `transferrewrite.go`.
- [ ] **Step 4:** Run the same command — expect PASS.
- [ ] **Step 5:** Commit `feat(transfer): rewrite transcript account ids with backup`.

### Task 2: Target choice and account identity

**Files:**
- Create: `cmd/ondeck-head/transfertarget.go`
- Test: `cmd/ondeck-head/transfertarget_test.go`

**Interfaces:**
- Consumes: `ClaudeConfig` (`Names`, `Lookup`, `ConfigDir`, `HomeAccount`, `Multi`), `acctMeter`, `acctFree`/`acctUnknown` (accountselect.go).
- Produces:
  - `func pickTransferTarget(cc ClaudeConfig, source, flag string, meter func(string) acctMeter) (string, error)` — flag resolved through `cc.Lookup` (unknown → error `unknown account %q`); flag == source → error `session already runs on %s`. No flag: over `cc.Names()` minus source, best `acctFree` by lowest `Pressure` (tie: sorted name), else best `acctUnknown`, else error `no other account has headroom (limited: a, b); pass -a to force`. Not `cc.Multi()` → error `only one Claude account is configured`.
  - `func readAccountIdentity(cc ClaudeConfig, name string) (accountIdentity, error)` — per Global Constraints; error if either uuid is empty (`account %s is not logged in`). Home dir via var `userHomeDirFn` (add if absent) for tests.

- [ ] **Step 1: Write failing tests:** `TestPickTransferTargetPrefersFree` (source A maxed, B free, C unknown → B), `TestPickTransferTargetFallsBackToUnknown` (B maxed, C unknown → C), `TestPickTransferTargetRefusesAllMaxed` (error mentions both names), `TestPickTransferTargetFlag` (label "b" → "bespoke"; flag == source → error; unknown → error), `TestReadAccountIdentity` (temp config dir and temp home: named account reads `<dir>/.claude.json`, home account reads `<home>/.claude.json`, missing oauthAccount → error).
- [ ] **Step 2:** `go test ./cmd/ondeck-head/ -run 'TestPickTransferTarget|TestReadAccountIdentity'` — FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Same command — PASS.
- [ ] **Step 5:** Commit `feat(transfer): choose target account and read its identity`.

### Task 3: Kill-and-archive close of the source

**Files:**
- Create: `cmd/ondeck-head/transferclose.go`
- Test: `cmd/ondeck-head/transferclose_test.go`

**Interfaces:**
- Consumes: `rescueSwitches` (teardown.go), `closeSessionRecord`, `readSessionRecords`, `sessionRecordFile` (closedrecord.go / sessionrecord.go).
- Produces:
  - `type tmuxRunner func(args ...string) (string, error)`; `var transferTmux tmuxRunner` defaulting to `exec.Command("tmux", ...)` with `tmuxCallTimeout`, returning trimmed stdout.
  - `var pidAlive = func(pid int) bool` (signal 0).
  - `func closeForTransfer(tmux tmuxRunner, hbDir, closedDir, name, sessionID string, waitPids time.Duration, sleep func(time.Duration)) error` — steps: `list-clients -t =<name>: -F '#{client_name}'` → run each `rescueSwitches(client)` arg set until one succeeds; `list-panes -s -t =<name>: -F '#{pane_pid}'` → pids; `kill-session -t =<name>`; poll `pidAlive` every 100ms up to `waitPids` (5s in production); `closeSessionRecord(hbDir, closedDir, name, now)`; then if any heartbeat in `hbDir` has `SessionID == sessionID` return `errLingeringHeartbeat`.

- [ ] **Step 1: Write failing tests** with a fake `tmuxRunner` recording calls and fake `pidAlive`: `TestCloseForTransferOrder` (calls in order: list-clients, switch-client…, list-panes, kill-session; heartbeat moved into closedDir with `ClosedAt` set), `TestCloseForTransferWaitsForPids` (pidAlive true for 3 polls then false → closeSessionRecord runs after; sleep called), `TestCloseForTransferRefusesLingeringHeartbeat` (a second heartbeat file with same SessionID under another name → `errLingeringHeartbeat`), `TestCloseForTransferNeverSendsKeys` (no `send-keys` among recorded calls).
- [ ] **Step 2:** `go test ./cmd/ondeck-head/ -run TestCloseForTransfer` — FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Same — PASS.
- [ ] **Step 5:** Commit `feat(transfer): kill and archive the source session`.

### Task 4: Liveness wait and dependent relink

**Files:**
- Create: `cmd/ondeck-head/transferwait.go`
- Test: `cmd/ondeck-head/transferwait_test.go`

**Interfaces:**
- Consumes: `tmuxRunner` (Task 3), `publishedStateKind`, `blockedPublishPrefix` (statepub.go), `quietDialogOn`, `quietAccountDialog` (blocked.go), option names `statePublishOption`, `deferOnOption`, `deferOnCreatedOption`, parent option (find its const via `@claudemux_parent` in lineage.go / swrestore.go).
- Produces:
  - `func waitTransferState(tmux tmuxRunner, name string, timeout time.Duration, now func() time.Time, sleep func(time.Duration), accept func(state string) bool) error` — the loop below with `accept` deciding which published state ends it; `waitTransferLive` is `waitTransferState` with the live predicate, and Task 5's Codex Idle wait passes `func(s string) bool { return s == "Idle" }`.
  - `func waitTransferLive(tmux tmuxRunner, name string, timeout time.Duration, now func() time.Time, sleep func(time.Duration)) error` — every 500ms: `show-options -t =<name>: -qv @claudemux_state`; and for each pane from `list-panes -s -t =<name>: -F '#{pane_id}'`, `capture-pane -p -t <id>` checked with `quietDialogOn`. Account dialog → `errTransferAccountDialog` immediately. A published state other than Starting/Error/Blocked → nil. Timeout → `errTransferNotLive` (message includes last state seen).
  - `func relinkDependents(tmux tmuxRunner, oldName, newName string) error` — `list-sessions -F '#{session_name}\t#{@claudemux_parent}\t#{@claudemux_defer_on}'`; new created from `display-message -p -t =<newName>: '#{session_created}'`; for each session whose parent == oldName set parent to newName; whose defer_on == oldName set defer_on to newName and defer_on_created to the new created. Session-scoped `set-option -t =<s>:`.

- [ ] **Step 1: Write failing tests** with fake tmux: `TestWaitTransferLiveIdle` (Starting, Starting, Idle → nil after 2 sleeps), `TestWaitTransferLiveAccountDialog` (capture returns the dialog text from blocked_test.go's fixture → `errTransferAccountDialog`), `TestWaitTransferLiveTimeout` (always Starting → `errTransferNotLive`), `TestWaitTransferLiveBlocked` (`Blocked:account` never counts as live), `TestRelinkDependentsUpdatesCreated` (s1 defers on old, s2 parented to old, s3 unrelated → expected set-option calls exactly, created value from display-message).
- [ ] **Step 2:** `go test ./cmd/ondeck-head/ -run 'TestWaitTransferLive|TestRelinkDependents'` — FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Same — PASS.
- [ ] **Step 5:** Commit `feat(transfer): wait for a live target and relink dependents`.

### Task 5: `transfer` subcommand — orchestration, rollback, CLI wiring

**Files:**
- Create: `cmd/ondeck-head/transfer.go`
- Test: `cmd/ondeck-head/transfer_test.go`
- Modify: `cmd/ondeck-head/main.go` (`knownSubcommands` + dispatch like `account`), `bin/ondeck` (usage header line, passthrough list at the `case "${1:-}"` near line 1835), launcher subcommand test (`TestLauncherReservesHeadSubcommands` stays green).

**Interfaces:**
- Consumes: Tasks 1–4; `restoreArgs`, `reopenArgs`, `codexLaunchArgs`, `runLauncher`, `transcriptPath`, `reopenRestamp`, `swReopenCmd`/`swReopenMsg`, `readSessionRecords`, `sessionRecordDir`, `closedDirFn`, `heartbeatDirFn`, `readRateLimits`, `rateLimitsPathFor`, `acctMeterOf`, `sendPromptKeys`, `loadConfig`.
- Produces:
  - `func runTransfer(args []string, stdout, stderr io.Writer) int` — usage `ondeck transfer <session> [-a account | --codex]`; `-a` and `--codex` mutually exclusive. Exit 0 success, 1 refused/failed (rolled back), 2 usage.
  - `type transferDeps struct { tmux tmuxRunner; launch func(ctx context.Context, args []string) (string, error); sendPrompt func(pane, text string) error; callerSession func() string; meter func(string) acctMeter; now func() time.Time; sleep func(time.Duration) }` and `func transfer(cfg Config, d transferDeps, name, account string, codex bool) (newName string, err error)`.
  - `const transferPromptFmt` — the spec's takeover prompt verbatim, with `%s` for the absolute transcript path and "Claude Code JSONL" as format.
- Flow (Claude→Claude): find heartbeat by `SessionName == name` (none → `no ondeck session record for %s (Codex sessions can't be transferred yet)`); refuse if `callerSession() == name`; `pickTransferTarget`; `readAccountIdentity(target)`; `closeForTransfer`; `rewriteTranscriptAccount(transcriptPath(cfg.Claude, rec.Account, cwdOrLaunch, rec.SessionID), id, transferBackupDir(id))`; `args := restoreArgs(lostSession{rec with Account=target}, …)`; `launch`; `waitTransferLive(newName, 30s)`; `reopenRestamp`; `relinkDependents(name, newName)`; delete backup dir. On any failure after close: kill target if launched (`kill-session -t =<newName>`), `restore()`, reopen source from its closed record (`swReopenCmd(loaded, cfg.Claude, live)()`; error → report both), return error prefixed `transfer failed, source restored: `.
- Flow (Claude→Codex): record + caller checks; `launch(codexLaunchArgs(cwdOrLaunch))` → newName; `waitTransferLive(newName)` (failure → kill target, return; source untouched); `closeForTransfer(source)`; find Codex pane (`list-panes -s -t =<newName>: -F '#{pane_id} #{pane_current_command}'`, the one running `codex`); `waitTransferState(..., 30s, accept Idle)` (Task 4); `sendPrompt(pane, fmt.Sprintf(transferPromptFmt, path))`; `relinkDependents(name, newName)`. A prompt-send failure after close is reported but not rolled back (target is live; message tells the user to paste the prompt, printed in full).
- Print on success: `transferred <name> → <newName> (<target account | codex>)`.

- [ ] **Step 1: Write failing tests** (all deps faked, temp heartbeat/closed/backup dirs): `TestTransferClaudeToClaude` (ordered calls: close before launch; launch args contain `-N <name> -r <id> -a <target>`; transcript rewritten; backup dir removed; stdout line), `TestTransferRollsBackOnNotLive` (wait fails → target killed, transcript byte-identical to original, reopen launched with `-a <source>`, exit 1), `TestTransferClaudeToCodex` (launch before close; close after live; prompt contains absolute transcript path; no launch with `-r`), `TestTransferCodexTargetFailsLeavesSource` (no kill-session of source), `TestTransferRefusesOwnSession`, `TestTransferRefusesMissingRecord`, `TestTransferUsage` (`-a x --codex` → 2).
- [ ] **Step 2:** `go test ./cmd/ondeck-head/ -run 'TestTransfer'` — FAIL.
- [ ] **Step 3:** Implement `transfer.go`; wire `main.go` and `bin/ondeck` (add `transfer` to the passthrough list and to the header usage comment: `ondeck transfer <session> [-a account | --codex]   (move a session to another account or to Codex)`).
- [ ] **Step 4:** `go test ./cmd/ondeck-head/ -run 'TestTransfer|TestLauncherReservesHeadSubcommands'` — PASS; then `go vet ./cmd/ondeck-head/` clean.
- [ ] **Step 5:** Commit `feat(transfer): ondeck transfer subcommand with rollback`.

### Task 6: Lobby key `t` with target picker

**Files:**
- Create: `cmd/ondeck-head/swtransfer.go`
- Test: `cmd/ondeck-head/swtransfer_test.go`
- Modify: `cmd/ondeck-head/switchboardtui.go` (key dispatch next to `u`; help/footer text), reuse rendering from `swnewpicker.go`.

**Interfaces:**
- Consumes: `swNewPickChoices` (its `""` entry dropped), `codexChoice`, `transfer` (Task 5) via a var `swTransferRun = func(name, account string, codex bool) (string, error)` that execs `ondeck-head transfer` (`os.Executable()`) so a slow transfer never blocks the TUI goroutine beyond a `tea.Cmd`.
- Produces: `t` on a selected Claude session opens a one-line picker: choices = configured accounts except the session's own, then `codex`; `tab`/`shift+tab` or `j`/`k` cycle, `enter` runs, `esc` cancels. Result shown as the lobby's existing flash/status line: success `transferred x → y`, failure the error text. `t` on a Codex session (no record) flashes `Codex sessions can't be transferred yet`.

- [ ] **Step 1: Write failing tests:** `TestSwTransferChoicesExcludeSource`, `TestSwTransferKeyOpensPicker`, `TestSwTransferEnterRunsSelected` (stubbed `swTransferRun` receives name/account/codex), `TestSwTransferEscCancels`, `TestSwTransferCodexSessionRefused`, `TestSwHelpMentionsTransfer`.
- [ ] **Step 2:** `go test ./cmd/ondeck-head/ -run 'TestSwTransfer|TestSwHelpMentionsTransfer'` — FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Same — PASS; then full `go test ./cmd/ondeck-head/` once — PASS.
- [ ] **Step 5:** Commit `feat(transfer): lobby key t with target picker`.

### Task 7: `ondeck-transfer` skill and docs

**Files:**
- Create: `cmd/ondeck-head/skills/ondeck-transfer/SKILL.md`
- Modify: `README.md` (commands section + changelog entry), skills test if one enumerates shipped skills.

**Interfaces:**
- Produces: skill `ondeck-transfer` (ondeck owns `ondeck-*` skill dirs, so not `/transfer`). Frontmatter description: use when a session is out of usage / wedged, or the user asks to move a session to another Claude account or to Codex. Body: run `ondeck transfer <session> [-a account | --codex]` via Bash from the current session (never the source), relay the printed line or error; never type into the source; list sessions with `tmux list-sessions` if the name is unclear; Codex→Claude unsupported.

- [ ] **Step 1:** Write the skill and README text.
- [ ] **Step 2:** `go test ./cmd/ondeck-head/ -run 'Skill'` — PASS (embedded FS picks it up).
- [ ] **Step 3:** Commit `docs(transfer): ondeck-transfer skill and README`.

### Task 8: End-to-end smoke (controller, not a subagent)

Run with a binary built from the branch into the scratchpad (`go build -o <scratch>/ondeck-head ./cmd/ondeck-head`, `PATH=<scratch>:$PATH`, launcher from `bin/ondeck` in the worktree); never `go install`.

- [ ] **Step 1:** Start a throwaway session `xfer-smoke` on account ameriglide in a scratch dir, prompt it once ("reply ok").
- [ ] **Step 2:** `ondeck transfer xfer-smoke -a bespoke` from this session. Expect: success line; `xfer-smoke` live on bespoke with no account dialog (capture-pane); closed pile has the source entry; no backup dir left.
- [ ] **Step 3:** Start `xfer-smoke2`, `ondeck transfer xfer-smoke2 --codex`. Expect `xfer-smoke2-codex` live, prompt typed with the transcript path, source closed.
- [ ] **Step 4:** Rollback check: transfer `xfer-smoke` with a stubbed failure is covered by unit tests; skip live.
- [ ] **Step 5:** Kill only the smoke sessions; open the draft PR (`gh pr create --draft`), noting the 4 unpushed local-main Codex commits it sits on.
