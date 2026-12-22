# Head Transfer and Follow Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `t` in a session's head transfers it, and whoever is watching a transferred session is taken to the new one when it is ready.

**Architecture:** The `ondeck-head transfer` process owns the following: it parks the source's clients, and lands them once the target is live. An in-flight record file tells the lobby which clients to leave alone. The head starts that process through `tmux run-shell -b`, so it survives the head.

**Tech Stack:** Go, bubbletea, tmux.

**Spec:** `docs/superpowers/specs/2026-12-22-head-transfer-follow-design.md`

## Global Constraints

- All code is in `cmd/ondeck-head/`; run Go commands from there.
- Never type into the source pane.
- Session targets are exact: `=name` for `switch-client`/`has-session`/`kill-session`, `=name:` for listings.
- tmux options and state paths keep their `claudemux` names (`~/.claude/claudemux/...`).
- Tests use the existing fakes (`xferWorld`, `fakeTransferTmux`). No test touches the real tmux server or home directory: add every new directory func to the redirects in `env_test.go`.
- One `go test` run at a time on this machine; no stress or load tests.
- Commits end with the session's attribution lines.

## Review Focus

- The user walks to another session while the target boots: they stay there (Task 1).
- The transfer process is killed mid-way: the conductor resumes on the next poll (Tasks 2, 3).
- `t`, Enter pressed twice, or in the head and the lobby at once: the second is refused and the source is unharmed (Task 2).
- Account or session names with a quote, space or `#`: the head's command line passes them through unchanged (Task 4).
- Error text containing `#{...}` or `%H`: shown literally, not expanded by tmux (Task 1).

---

### Task 1: Park and land clients

**Files:**
- Create: `transferfollow.go`, `transferfollow_test.go`

**Interfaces:**
- Consumes: `tmuxRunner`, `swLobbySession`, `clientsOnSession`, `warnLogf`.
- Produces:
  - `type transferFollow struct` with unexported fields, including `onPark func(clients []string)` (nil allowed)
  - `func newTransferFollow(tmux tmuxRunner, source string, extra []string) *transferFollow`: `extra` are clients that follow without being on the source (the lobby's)
  - `func (f *transferFollow) park()`
  - `func (f *transferFollow) land(dest string, err error)`
  - `func tmuxLiteral(s string) string`: doubles `#` and `%`

Behavior:
- `newTransferFollow` records each extra's current session as the place it waits.
- `park` lists the clients on the source, calls `onPark` with them plus the extras **before** moving anyone, then switches each to `=switchboard`. If there is no lobby session, it first creates `ondeck-moving-<pid>` with `new-session -d -s <name> "printf 'Moving this session. You will be switched when it is ready.\n'; exec sleep 600"` and uses that. If the lobby switch or creation fails, fall back to `switch-client -c <client> -l`. It then records where each client really is, from `list-clients -F "#{client_name}\t#{client_session}"`.
- `land(dest, nil)` switches every follower whose current session is still its recorded one.
- `land(dest, err)` with `dest` a new target (partial success) does the same, and shows each follower the error.
- Failure is `land` after `f.failed = true` (set by the caller, Task 2): only clients `park` moved are switched to `dest`, extras stay put, and the error is shown to the moved clients plus any client still on the source. With `dest == ""` nobody is switched, and the message is still shown.
- The error is shown with `display-message -c <client> -d 10000 <text>`, where text is `tmuxLiteral` of the first line of the error. The full error goes to `warnLogf`.
- Last, the temporary session is killed, but only if no client is on it.

- [ ] **Step 1: Write the failing tests** using a small fake whose state is `clients map[string]string` and `sessions map[string]bool`, and which applies `switch-client`, `new-session` and `kill-session` to them:

```go
func TestFollowParksInLobbyThenLands(t *testing.T)      // c1 on src → switchboard after park → dst after land("dst", nil)
func TestFollowLeavesClientThatMovedOn(t *testing.T)     // after park, clients["c1"]="other"; land → still "other"
func TestFollowTakesExtraFromLobby(t *testing.T)         // extra c2 on switchboard → dst on success
func TestFollowFailureLeavesExtra(t *testing.T)          // failed: c1 → src, c2 stays switchboard
func TestFollowNoLobbyUsesTemporarySession(t *testing.T) // parked on ondeck-moving-<pid>; killed after land
func TestFollowKeepsTemporarySessionWithClients(t *testing.T) // failed, dest "": not killed, message shown
func TestFollowOnParkRunsBeforeAnySwitch(t *testing.T)
func TestTmuxLiteral(t *testing.T) {
	if got := tmuxLiteral("a #{b} %H"); got != "a ##{b} %%H" { t.Errorf("got %q", got) }
}
```

- [ ] **Step 2: Run** `go test -run 'TestFollow|TestTmuxLiteral' .` Expected: FAIL, undefined names.
- [ ] **Step 3: Implement** `transferfollow.go` as specified above.
- [ ] **Step 4: Run** the same command. Expected: PASS.
- [ ] **Step 5: Commit** `feat(transfer): park and land the clients of a transferred session`

### Task 2: In-flight record, and following in every transfer

**Files:**
- Create: `transferinflight.go`, `transferinflight_test.go`
- Modify: `transfer.go`, `transferclose.go`, `transfer_test.go`, `transferclose_test.go`, `env_test.go`, `skills/ondeck-transfer/SKILL.md`, `README.md` (section "Moving a session to another account or to Codex")

**Interfaces:**
- Consumes: Task 1.
- Produces:
  - `type inFlightTransfer struct { Source, Target string; Clients []string; PID int; StartedAt int64 }` (JSON; `Target` is the account name or `codex`)
  - `var transferInFlightDirFn = func() string` → `~/.claude/claudemux/transferring`
  - `func beginInFlight(dir, sessionID string, t inFlightTransfer, now time.Time) (*inFlightHandle, error)`; methods `setClients([]string)` and `end()`
  - `func readInFlight(dir string, now time.Time) []inFlightTransfer`: live ones only
  - CLI flag `--follow <client>` on `ondeck-head transfer`, repeatable
  - `type transferArgs struct { name, account string; codex bool; follow []string }`, returned by `parseTransferArgs(args []string) (transferArgs, bool)`
  - `transferTo` gains a final `follow []string` parameter
  - `closeForTransfer` gains a `park func()` parameter in place of its own client loop

Behavior:
- One file per session id, created with `O_EXCL`. A record is live while `pidAlive(PID)` and it is under 10 minutes old. If the existing one is live, `beginInFlight` returns `a transfer of <source> is already running`; otherwise it is replaced. Rewrites use `atomicWrite`.
- Begin after all refusals: just before `closeForTransfer` for Claude, just before launching for Codex. `onPark` is the handle's `setClients`.
- **Order matters:** `land` first, then `end()`. The lobby reads records before it lists clients, so a missing record means the switch already happened.
- Success lands on the new name after `waitTransferLive` (Claude) or after the prompt step (Codex). Partial success lands there too, with the error.
- Failure sets `failed` and lands on the session `rollbackTransfer` reopened, else on the source's name if it is alive, else on `""`. Every refusal goes through this as well, so a detached caller's user sees it. `rollbackTransfer` must report the reopened name (add a return value).

- [ ] **Step 1: Extend `xferWorld`** with `clients map[string]string`, answering `list-clients` and `switch-client`, and treat `switchboard` as alive.
- [ ] **Step 2: Write the failing tests**

```go
func TestTransferFollowsToClaude(t *testing.T)   // c1 on src ends on the new session; its switch comes after the launch event
func TestTransferFollowsToCodexAfterPrompt(t *testing.T) // the switch to src-codex comes after the prompt's Enter
func TestTransferRollbackReturnsClients(t *testing.T)    // target never live: c1 is back on the reopened source and got a display-message
func TestTransferRefusalTellsWatchers(t *testing.T)      // unshared projects: c1 still on src, display-message sent
func TestTransferFollowFlag(t *testing.T)                // --follow c2 (on switchboard) → new session
func TestTransferCallerStaysPut(t *testing.T)            // c3 on "other" (the caller) never moves
func TestTransferSecondIsRefused(t *testing.T)           // live record: "already running"; no kill-session, no launch
func TestInFlightDeadPidIgnored(t *testing.T)
func TestInFlightExpiresAfterTenMinutes(t *testing.T)
func TestInFlightRemovedAfterLanding(t *testing.T)       // the record exists at the time of the landing switch, and is gone after
```

- [ ] **Step 3: Run** `go test -run 'TestTransfer|TestInFlight|TestCloseForTransfer' .` Expected: the new tests FAIL.
- [ ] **Step 4: Implement**, updating existing call sites and the usage string to `usage: ondeck transfer <session> [-a account | --codex]` (unchanged: `--follow` is internal and undocumented there).
- [ ] **Step 5: Run** the same command. Expected: PASS.
- [ ] **Step 6: Document.** README and the skill each get one paragraph: anyone watching the session waits in the lobby and is switched when the new one is ready; anyone who moves on is left alone; on failure they go back to the source; the session that ran the command stays where it is.
- [ ] **Step 7: Commit** `feat(transfer): take whoever is watching to the new session`

### Task 3: The lobby holds the conductor and follows its own transfers

**Files:**
- Modify: `swtransfer.go`, `switchboardtui.go`, `swtransfer_test.go`, `README.md` (lobby transfer paragraph)

**Interfaces:**
- Consumes: `readInFlight`, `transferInFlightDirFn`, `inFlightTransfer`, `--follow` (Task 2).
- Produces:
  - `swSnapshotMsg.transfers []inFlightTransfer` and `swModel.transfers` with the same type
  - `func (m swModel) transferHolds() bool`: `m.cond.client` is in the `Clients` of a live transfer
  - `swTransferRun` and `swTransferCmd` gain a `client string` parameter

Behavior:
- `swPollCmd` reads the records next to the sleep records, before `lobbyPollArgs` runs. They are kept on a listing error too.
- `m.cond.step` is skipped while `transferHolds()`. `applyNextRequest` is not: that one is the user's own request.
- The lobby passes `--follow <m.cond.client>` when that client is on the lobby.
- While any transfer is live the status row reads `transferring <source> → <target>…` (joined with ` · ` for several), below prompts, pickers and errors in precedence, and in place of `transferring session…`.
- `shouldAutoRestart` is unaffected by a head-started transfer: the record outlives the lobby's restart.

- [ ] **Step 1: Write the failing tests**

```go
func TestSwTransferHoldsConductor(t *testing.T)       // another session is waiting, client on the lobby and in the record: no switch
func TestSwTransferHoldEndsWithRecord(t *testing.T)   // next poll without the record: the conductor dispatches
func TestSwTransferHoldOnlyForItsClients(t *testing.T) // record names another client: the conductor dispatches
func TestSwTransferNextStillWorks(t *testing.T)
func TestSwTransferPassesFollow(t *testing.T)         // child args contain --follow <client>
func TestSwTransferStatusNamesBoth(t *testing.T)      // "transferring x → b…"
```

- [ ] **Step 2: Run** `go test -run TestSwTransfer .` Expected: the new tests FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same command. Expected: PASS.
- [ ] **Step 5: Update** the README's lobby paragraph: Enter also takes you to the new session.
- [ ] **Step 6: Commit** `feat(switchboard): leave clients alone while their session is moving`

### Task 4: `t` transfers and `!` opens a shell in the head

**Files:**
- Create: `headtransfer.go`, `headtransfer_test.go`
- Modify: `tui.go` (keys near 2177, chips in `statusChip`, model fields, `newModel`), `swtransfer.go`, `headhelp.go`, `codex.go`, `shellsplit.go` and `clauderecreate.go` (comments naming `t`), `shellsplit_test.go`, `README.md` ("Opening a shell" and the head's key docs)

**Interfaces:**
- Consumes: `swTransferPicker`, `swTransferChoices`, `codexChoice`, `shQuote`, `swTransferCodexRefusal`.
- Produces:
  - `func (p *swTransferPicker) key(k string) (choice string, closed bool)`: moved out of `swModel.transferKey`; choice is `""` unless Enter
  - `func (p swTransferPicker) line() string`: moved out of `transferStatus`
  - `func headTransferArgs(exe, session, choice string) []string`: the `run-shell` argv
  - `type headTransferMsg struct { err error }`

Behavior:
- `t` opens the picker, with choices from the head's config and own account. It does nothing outside tmux or while a teardown is in progress. While the picker is open it takes every key, as the defer prompt does.
- The picker shows in the defer chip's slot (`deferChipText`), in both status bar layouts.
- Enter reads `#{session_name}` from the head's own pane, then runs `tmux run-shell -b "env -u TMUX_PANE <exe> transfer <name> -a <acct> >/dev/null 2>&1 || true"`, or with `--codex`. Exe, name and account each go through `shQuote`, and the finished line has `#` doubled, because `run-shell` expands formats. `env -u TMUX_PANE` is required: the job inherits whatever `TMUX_PANE` the tmux server was started with, and `callerSession` refuses on a stale one (checked on tmux 3.8a, 2026-12-22).
- The chip then reads `⇄ transferring → <acct>…`. It clears on any key or after `teardownNoteTTL`, since a refused transfer leaves this head running. A failed start shows `transfer failed: <err>`.
- `!` does exactly what `t` did.
- In a Codex head, `t` shows `swTransferCodexRefusal` on the status row until the next key.
- Help: `t Transfer to another account or Codex`, `! Open shell`.

- [ ] **Step 1: Write the failing tests**

```go
func TestHeadTOpensTransferPicker(t *testing.T)    // choices exclude the own account and end with Codex
func TestHeadBangOpensShell(t *testing.T)          // the old t test, on "!"
func TestHeadTransferEscCancels(t *testing.T)
func TestHeadTransferPickerSwallowsKeys(t *testing.T) // "x" and "q" while open: no teardown, no quit
func TestHeadTransferIgnoredDuringTeardown(t *testing.T)
func TestHeadTransferArgs(t *testing.T) {
	got := headTransferArgs("/b in/ondeck-head", "it's #1", "acct")
	want := []string{"run-shell", "-b", `env -u TMUX_PANE '/b in/ondeck-head' transfer 'it'\''s ##1' -a 'acct' >/dev/null 2>&1 || true`}
	if !slices.Equal(got, want) { t.Errorf("got %q", got) }
}
func TestHeadTransferArgsCodex(t *testing.T)       // --codex and no -a
func TestHeadHelpListsTransferAndShell(t *testing.T)
```

- [ ] **Step 2: Run** `go test -run 'TestHeadT|TestHeadBang|TestHeadHelp|ShellSplit' .` Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same command, then `go vet ./... && go test ./...`. Expected: PASS.
- [ ] **Step 5: Update the README** for both keys, noting that the shell moved from `t` to `!`.
- [ ] **Step 6: Commit** `feat(head): t transfers the session, ! opens a shell`

### Task 5: A transferred session does not inherit LIMIT

Cause: a head reads LIMIT from the transcript's last turn, Claude Code's `usage_limit_reached` record. A Claude transfer carries that record along, and nothing in it says which account it was about, so the target reads as limited until the *source's* reset. That also keeps the conductor out of it.

**Files:**
- Modify: `transferrewrite.go`, `events.go` (`parseEvent`), `state.go` (comment on `StateLimited`)
- Test: `transferrewrite_test.go`, `limited_test.go`

**Interfaces:**
- Produces: `func markLimitsLifted(data []byte) []byte`, applied with `rewriteAccountIDs` in `rewriteTranscriptAccount`

Behavior:
- `markLimitsLifted` turns every `"apiError":"usage_limit_reached"` into `"apiError":"usage_limit_reached","ondeckTransferred":true`, once only: a second transfer adds nothing. Text quoted inside a message has escaped quotes and does not match.
- `parseEvent` leaves `UsageLimited` false when `ondeckTransferred` is true. The notice's text stays, so the state is Idle.
- A limit hit later on the new account is a new, unmarked record and reads as LIMIT. A rollback restores the original bytes from the backup.

- [ ] **Step 1: Write the failing tests**

```go
func TestTransferredLimitIsIdle(t *testing.T)          // limitRecord through markLimitsLifted, before its reset → StateIdle
func TestTransferredThenLimitedAgain(t *testing.T)     // marked record, then a fresh limitRecord → StateLimited
func TestMarkLimitsLiftedOnce(t *testing.T)            // applying twice equals applying once; every line is still valid JSON
func TestMarkLimitsLiftedSkipsQuotedText(t *testing.T) // `\"apiError\":\"usage_limit_reached\"` in a string is unchanged
func TestRewriteMarksLimitsAndRestores(t *testing.T)   // rewritten file is marked; restore() gives the original bytes
```

- [ ] **Step 2: Run** `go test -run 'Transferred|MarkLimits|RewriteMarks' .` Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** the same command, then `go vet ./... && go test ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `fix(transfer): don't carry the old account's usage limit to the new session`

### Task 6: Live check (session owner, not a subagent)

- [x] A `run-shell -b` job outlives `kill-session` of the session that started it (checked on a separate server, tmux 3.8a, 2026-12-22).
- [ ] After install, Michael transfers one throwaway session from its head, once with the lobby conducting and once to Codex. If the source is out of usage, also check that the new session shows no LIMIT badge.
