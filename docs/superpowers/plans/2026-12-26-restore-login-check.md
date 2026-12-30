# Restore Login Check Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task.

**Goal:** Restore resumes a session only on the login that owns it, confirms Claude started, and keeps the rest on offer to retry.

**Architecture:** The bash launcher gains a retrying tmux wrapper and cleans up after itself. A new Go file decides which sessions to hold. The lobby's restore state machine gains a check step before launching, a confirm step after, and a retry.

**Tech Stack:** Go (bubbletea), bash 3.2-compatible launcher, tmux.

**Spec:** docs/superpowers/specs/2026-12-26-restore-login-check-design.md

## Global Constraints

- Never show or log an email address or account UUID.
- Unknown never holds: only a positive finding (signed out, expired, different owner) does.
- Retry never ends a tmux session. The launcher may end only the session it created itself in this run.
- tmux session targets in bin/ondeck use `"$name:"` or `"=$name"` forms (launchertargets_test.go enforces this).
- Tests never touch the real tmux server, `~/.claude`, or the real `claude`: use fakes on PATH, temp HOME, or function vars.
- No load or stress tests. One `go test` run at a time on this machine.
- No notes in CLAUDE.md or AGENTS.md. The repo is public: no real account names, emails or UUIDs in code, tests or commits (use work/home and made-up UUIDs).
- Commits end with `Co-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>`.

## Review Focus

- A 50 MB transcript whose last owner line is far from the end: found, without loading the file whole.
- A user message that quotes `"type":"session-owner"` text: not taken as an owner line.
- The lobby restarts with sessions held: they are offered again, and restored ones are not.
- A new session has taken a held session's name before the retry: the retry fails with the launcher's message and the new session's record is not archived or overwritten.
- `account login` fixed one of two bad accounts: retry restores that account's sessions and keeps holding the others.

---

### Task 1: Launcher retries fork failures and cleans up

**Files:** Modify `bin/ondeck`; Test `cmd/ondeck-head/launcher_fork_test.go`

**Interfaces produced:** `tmux_fork ARGS...` in bin/ondeck.

- [ ] Write failing tests that source the function(s) from the script (as launcher_account_test.go does) with a fake `tmux` on PATH that counts calls:
  - `TestTmuxForkRetriesForkFailure`: fails twice with stderr `respawn pane failed: fork failed: Device not configured`, then prints `%5`; expect exit 0, stdout exactly `%5`, 3 calls.
  - `TestTmuxForkGivesUp`: always that error; expect the fake's exit status, the error on stderr once, 5 calls.
  - `TestTmuxForkOtherErrorNotRetried`: `can't find pane: %9`; expect 1 call, error on stderr.
  - `TestLauncherEndsOnlyItsHalfBuiltSession`: exercise the cleanup function with a created id set and with none; expect exactly one `kill-session -t $7` call, and no call respectively.
- [ ] Run them, see them fail.
- [ ] Implement `tmux_fork`: run `tmux "$@"`, stdout passed through only from the final attempt, retry only when stderr contains `fork failed`, 5 attempts, `sleep 0.3` between (read the delay from a variable so tests can set 0). Must be safe under `set -euo pipefail`.
- [ ] Use it for every `new-session`, `split-window` and `respawn-pane` in bin/ondeck.
- [ ] Cleanup: `create_session` captures the new session's `#{session_id}` right after creating it into a global, an EXIT trap ends that session on a non-zero exit, and the global is cleared once the build is complete, before `attach`. Attaching to an existing session never sets it. Background `deferred_launch` must not run the trap.
- [ ] Run the new tests, `TestLauncher*` and `bash -n bin/ondeck`; commit.

### Task 2: Decide which sessions to hold

**Files:** Create `cmd/ondeck-head/restorelogin.go`, `cmd/ondeck-head/restorelogin_test.go`

**Interfaces produced:**
```go
// transcriptOwner is the accountUuid of the last session-owner line, "" when unknown.
func transcriptOwner(path string) string
type accountAuth struct{ SignedOut, Expired bool }
// accountAuthFn runs `claude auth status`; ok false means unknown. A var for tests.
var accountAuthFn = func(ctx context.Context, claudeBin, configDir string) (accountAuth, bool)
func parseAuthStatus(out []byte, now time.Time) (accountAuth, bool)
type heldSession struct { lost lostSession; account, why string }
// checkRestoreLogins splits sel, keeping order.
func checkRestoreLogins(ctx context.Context, sel []lostSession, cfg ClaudeConfig) (ready []lostSession, held []heldSession)
```
- [ ] Failing tests: `TestTranscriptOwner` (last of two owners wins; owner followed by >8 MB of other lines; quoted owner text inside a user message ignored; missing file and no owner give ""; unfinished last line ignored); `TestParseAuthStatus` (`loggedIn:false` → SignedOut; `loginExpiresAt` in the past → Expired; future, absent or unparsable date → neither; bad JSON → ok false); `TestCheckRestoreLogins` (matching owner ready; different owner held; unknown owner ready; folder naming no login ready unless auth says signed out; expired held; auth unknown ready; auth called once per account; a record with no account in multi mode uses HomeAccount; an unknown account name or bad record is left in ready for restoreArgs to report).
- [ ] Implement. `transcriptOwner` reads backwards in 1 MB blocks, joins lines across block edges, and JSON-decodes candidate lines, requiring top-level type `session-owner`. Path from `transcriptPath` using ClaudeCwd, or LaunchDir when ClaudeCwd is empty. Folder login from `accountLoginID`. `accountAuthFn` uses `usageClaudeBin()` with the env handling fetchPlanUsage uses, `auth status`, 10s timeout, and reads stdout even on a non-zero exit. Accounts are queried in parallel.
- [ ] `why` values, exact: `is not signed in`, `needs signing in again`, `is signed in to a different Claude login`.
- [ ] Run tests; commit.

### Task 3: Hold, confirm and retry in the lobby

**Files:** Modify `cmd/ondeck-head/swrestore.go`, `switchboardtui.go`, `swpalette.go`, `swpalettekeys.go`, `README.md` ("After a reboot" and the palette row text); Test `cmd/ondeck-head/swrestore_test.go`, new `cmd/ondeck-head/swrestoreretry_test.go`

**Interfaces consumed:** Task 2's `checkRestoreLogins`, `heldSession`.

- [ ] Failing tests for, with fakes for check, launch and pane listing:
  - start → check → launches only ready sessions; with none ready, no launch and the strip shows held.
  - archiving: unselected, duplicate and already-live records are archived when the restore starts; each ready record is archived just before its launch and put back if the launch fails, unless a file with that name now exists; held records stay in place.
  - confirm: `restoreStarted(panes, id)` true only for a live pane whose start command contains the id; dead, empty and head panes do not count. Unconfirmed sessions move to failed with `claude did not start`.
  - retry: checks held + failed again, keeps earlier restored sessions, and for a failed session with a dead pane started with its id runs `respawn-pane -t <pane>` with no `-k` instead of the launcher.
  - relinking on retry: only newly restored children are restamped, and their parent or blocker may have been restored in an earlier pass.
  - strip text, exactly as in the spec for one held account; several accounts are joined with `; `; failed adds ` · failed: name: reason`; busy phases read `⏻ checking logins…`, `⏻ restoring 3/32…`, `⏻ checking they started…`.
  - palette: after a finished restore with something left, `Retry restore` (key `r`) and `Dismiss restore` (key `x`). Dismiss archives what is left. Nothing left: the strip goes away.
- [ ] Implement. All tmux, file and process work runs in tea.Cmds, never in Update. The confirm wait is a 3s var so tests can zero it. A session with a dead pane is "live" to the scan, so a restarted lobby does not offer it; that is accepted, since its error is on screen in that session.
- [ ] Update README: the held example, `r` retry, what is checked.
- [ ] `gofmt -l cmd`, `go vet ./...`, full `go test ./...`; commit.
