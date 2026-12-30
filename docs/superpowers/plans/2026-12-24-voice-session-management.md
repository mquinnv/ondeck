# Voice session management Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let the voice conductor wrap up, end, sleep, wake, transfer, defer and prioritise sessions through ondeck's own checks, and show sessions cut off by a restart as waiting.

**Architecture:** New `ondeck-head voice` verbs post to new `/remote/voice/*` routes, or add proposal kinds to `voiceProposalKinds`. Wrap-up and end write the existing `@claudemux_end_request` option, with two new verbs, and read the head's verdict. The status fix is in `state.go` and `bgwork.go`.

**Tech Stack:** Go, bubbletea, tmux. All code is in `cmd/ondeck-head` (package main).

**Spec:** `docs/superpowers/specs/2026-12-24-voice-session-management-design.md`

## Global Constraints

- Anything that ends a session or can lose work is a proposal; `wrap`, `wake`, `defer`, `undefer` and `priority` are not.
- The voice conductor's own session (`swSession.VoiceConductor`) is never a target of any new command: refuse with `desk`.
- Report `DONE`/`ENDED`-style success only after the lobby has seen it; otherwise a `not confirmed` result.
- Every string read from tmux, git or a session passes through `stripControls` before it is printed.
- Unknown is said, never left out: a check that could not run produces a `WARN` line.
- No new dependency. Comments in the style of the surrounding file: plain, why not what.
- Never run a stress or load test, and never two `go test` runs at once, on this machine. Run focused tests (`go test ./cmd/ondeck-head -run X`) while working and the package once before the last commit.
- Tests must not touch the real tmux server, `~/.claude` or the network. Use the fakes the neighbouring tests use.
- Stay in this worktree. No push, no install, no restart of any ondeck process.

## Review Focus

- A head older than this change ignores the new verbs: the client must say it got no answer, and never that it worked. (Task 2, Task 3)
- The session is renamed, or its name reused, between proposal and run: refuse with `changed`. (Task 3, Task 4)
- `wrap` while the prompt holds a draft must not clear it. (Task 2)
- A transfer outlasting the run budget must carry on and read as still going, not as failed. (Task 4)
- A resumed session that does start a turn after the restart notice must read Thinking again. (Task 1)

---

### Task 1: A restart notice is not a turn

**Files:**
- Modify: `cmd/ondeck-head/bgwork.go`, `cmd/ondeck-head/state.go`
- Test: `cmd/ondeck-head/bgwork_test.go`, `cmd/ondeck-head/state_test.go`

**Interfaces:**
- Produces: `func bgCutOffNotice(e Event) bool`

- [ ] **Step 1: Failing tests.** The record text is exactly (one and several ids):

```
<task-notification>
<task-id>a0c391342aac851a1</task-id>
<task-id>a1fe5643644890600</task-id>
<task-id>a8a3b78192759cad9</task-id>
<status>stopped</status>
<summary>3 background agents didn't finish before the previous session ended: "Code review PR 1 round 2" (a0c391342aac851a1)</summary>
</task-notification>
```

`TestRestartNoticeReadsIdle`: events = an ended assistant turn, then this user record at T → `classifyState(events, 0, time.Time{}, 0, now)` is `StateIdle`, `Since` T, `Anchored` true. Same with an unanswered user prompt before it.
`TestTurnAfterRestartNoticeReadsThinking`: with a later user prompt → `StateThinking`.
`TestOrdinaryStoppedNoticeStillReadsThinking`: status `completed`, and status `stopped` without "before the previous session ended" in the summary → `StateThinking`.
`TestRestartNoticeQuotedInProseIsNotOne`: a prompt that quotes the notice mid-text → `StateThinking`.
`TestCompletionRetiresEveryTaskID`: `bgCompletions` returns all three ids; a tracker that had launched all three (live transcripts, as neighbouring tests set up) reports `outstanding` 0 and `unsure` 0.
Also: a task id quoted inside `<summary>` or `<result>` does not count; only the ids before the first `<status>`, `<summary>` or `<result>` tag do.

- [ ] **Step 2:** `go test ./cmd/ondeck-head -run 'RestartNotice|CompletionRetires|StoppedNotice'` → FAIL.
- [ ] **Step 3: Implement.** `bgCutOffNotice` reports a user event for which `bgNotifications` yields a text with status `stopped` and a summary containing `before the previous session ended`. In `classifyState`'s `user` case it takes the same path as `clientOnlyCommand` (Idle through `bgOverride`). `bgCompletions` returns every id. `bgStillRunning` keeps its behaviour for one id.
- [ ] **Step 4:** the same command → PASS; then `-run 'Bg|Classify|State'` → PASS.
- [ ] **Step 5:** Commit `fix(state): show sessions a restart cut off as waiting`.

### Task 2: `voice wrap`, and progress in `list`, `show` and `next`

**Files:**
- Modify: `cmd/ondeck-head/endreq.go`, `voicecmd.go`, `remoteroutes.go`, `voiceroutes.go`, `voicespeak.go` (and the usage text)
- Create: `cmd/ondeck-head/voicewrap.go`
- Test: `cmd/ondeck-head/voicewrap_test.go`, `endreq_test.go`, `voicecmd_test.go`, `voicespeak_test.go`

**Interfaces:**
- Produces: `endVerbWrapClean endVerb = "wrapclean"`, `endVerbEndClean endVerb = "endclean"`; `func (h *remoteHub) requestEnd(ctx context.Context, headPane string, verb endVerb) (stamp string, err error)` (one tmux call through `h.tmuxFn` with `endRequestArgs`); `func (h *remoteHub) endVerdictFor(ctx context.Context, headPane, stamp string) (endVerdict, string, bool)` (reads `@claudemux_end_result` live from tmux, matches the stamp); `func voiceClosingText(closing, state string) string`; route `POST /remote/voice/wrap` with body `{"session": NAME}`, answered with a `voiceRunResult`.

- [ ] **Step 1: Failing head tests** beside the existing `handleEndRequest` tests:
  - `wrapclean` from idle: as `wrap`, and `m.teardownAuto` is true. Refusals match `wrap`'s (starting, blocked, under way).
  - `wrapclean` at `teardownReady`, not in a worktree, `teardownAuto` false: no text is typed, the phase is `teardownSent`, `teardownSubmitted` and `teardownAuto` are true. In a worktree, or already strict: refused `a wrap-up is already under way`.
  - `endclean` at `teardownReady`: commits when `teardownInWorktree || teardownAuto`, otherwise refused `its work was not checked; wrap it up first`. Every other refusal matches `end`'s.
  - `parseEndRequest` accepts both verbs.
- [ ] **Step 2: Failing route tests**, with a fake `tmuxFn`:
  - unknown name `gone`; sleeping `asleep`; `VoiceConductor` `desk`; no `HeadPane`, or `Codex`: `failed` with note `it has no status pane to ask` / `Codex sessions are wrapped up at the desk`.
  - draft in the prompt: refusal `draft`, nothing written; unreadable prompt: `unreadable`, nothing written. Use the prompt reading in `voiceclear.go`.
  - the head's closing option moves to `wrapup`, `blocked` or `ready` after the request: result `wrapping up`. A refused verdict with this stamp: `failed`, note = its reason. An older stamp's verdict is ignored.
  - neither within `voiceWrapWait` (8s; a var for tests): result `not confirmed`, note `its status pane did not answer; check with list`.
- [ ] **Step 3: Failing client and wording tests.** `voice wrap api` prints `WRAPPING UP`; a refusal goes to stderr with exit 1; `not confirmed` prints `NOT CONFIRMED: …`, exit 0. `voiceClosingText`: `""`→`""`; `wrapup`→`wrapping up`; `blocked` with state `Asking` or `Awaiting`→`its wrap-up is asking something`; `blocked` otherwise→`its wrap-up stopped, and it isn't clean`; `ready`→`wrap-up finished, ready to end`; `exiting`→`ending`; `direct`→`waiting for a second X at the desk`; anything else→`closing`. `list` appends it after the state (`SESSION api (api): waiting, wrap-up finished, ready to end`); `show` and `next` print `CLOSING <text>` after `KIND`. The JSON field is `closing`, omitted when empty, on `remoteFleetSession` and `voiceNextView`.
- [ ] **Step 4:** Run them → FAIL. Implement. → PASS.
- [ ] **Step 5:** Commit `feat(voice): wrap up a session through its own head`.

### Task 3: `voice propose end`

**Files:**
- Create: `cmd/ondeck-head/voiceend.go`, `voiceend_test.go`
- Modify: `voicepropose.go` (kind `end`, refusals `not_ready`, `desk`), `voicecmd.go`, `voicetmux.go` (`voiceEndWarnings`)
- Test: also `voicetmux_test.go`, `voicecmd_test.go`

**Interfaces:**
- Consumes: Task 2's `requestEnd`, `endVerdictFor`, `endVerbEndClean`, and `endVerbForce`.
- Produces: `func (h *remoteHub) proposeEnd(ctx context.Context, args []string) (voiceDraft, string)`, args `[NAME]` or `[NAME, "--force"]`; `func (h *remoteHub) endWarnings(ctx context.Context, s swSession) []string`; `func (h *remoteHub) sessionID(ctx context.Context, name string) (string, bool)`, the tmux session ID (`$3`) of exactly that name, which Task 4 uses to tell a reused name.

- [ ] **Step 1: Failing tests.**
  - Without `--force`: refused `not_ready` unless `Closing == "ready"` and `remoteEndAllowed` holds for the published state. Refusals `gone`, `asleep`, `desk` as in Task 2.
  - With it: refused `busy` unless `remoteForceAllowed`; `StateBlocked` and `exiting` are `busy` too.
  - Lines: `TARGET <name> (<spoken name>)`, then `END its wrap-up finished clean; this closes the session` or `END NOW without a finished wrap-up; this closes the session`, then `WARN` lines.
  - `endWarnings`, checked for `--force`: state in words when it is not idle; `Its wrap-up has not finished.` unless ready; from `gitCleanReason` on the session record's `ClaudeCwd`: `dirty tree`→`It has uncommitted changes.`, `unpushed`→`It has commits that aren't pushed.`, `no upstream`→`Its branch has no upstream, so whether its commits are pushed is unknown.`, `probe failed` or no record→`Whether its work is committed and pushed couldn't be checked.`; `PRNumber > 0` and not known merged or closed→`Its pull request <n> is still open.` (known open) or `Whether its pull request <n> is merged is unknown.`; a draft→`It has unsent text in its prompt, which will be lost.`; unreadable prompt→`Its prompt couldn't be read, so any unsent text in it will be lost.` Without `--force` only the last two are checked.
  - `run`: refused `changed` when the tmux session ID or head pane differs from the proposal, or a warning now exists that was not read out. Otherwise writes `endclean` (or `force`) and waits up to `voiceEndWait` (45s; a var): session gone→`ended`; a verdict with this stamp→`failed`, note = its reason; neither→`not confirmed`, note `it is still there; check with list`. "Gone" is by session ID, and tmux failing to answer is not gone.
  - `propose tmux kill-session -t NAME` for a session with a head adds `WARN End session is the ordinary way to close this. kill-session skips its checks.`
  - Client: `propose end` takes one name and optionally `--force`; anything else is the usage error, exit 2.
- [ ] **Step 2:** Run → FAIL. Implement. → PASS. A run is logged with its `TARGET` and `END` lines only (`voiceRunLogText`).
- [ ] **Step 3:** Commit `feat(voice): end a session through End session, after his yes`.

### Task 4: Sleep, wake, transfer, defer, undefer, priority

**Files:**
- Create: `cmd/ondeck-head/voicemanage.go`, `voicemanage_test.go`
- Modify: `voicepropose.go` (kinds `sleep`, `transfer`; refusal `which_account`), `voicecmd.go`, `voiceroutes.go`, `remoteroutes.go`, `switchboardtui.go` (wiring), `webserver.go` (accounts)
- Test: also `voicecmd_test.go`

**Interfaces:**
- Consumes: Task 3's `sessionID` and the refusal `desk`.
- Produces: `func (h *remoteHub) setSleepWakeFns(sleep func(name, reason string, edit bool) error, wake func(name, note string, undefer bool) error)`, nil-safe, set next to `setDeferFn` from the same `remoteSleepVia`/`remoteWakeVia`; `remoteHub.claude ClaudeConfig`; `remoteHub.transferFn func(name, account string, codex bool, client string) (string, error)`, default `swTransferRun`.

- [ ] **Step 1: Failing tests.**
  - `propose sleep NAME ['REASON']`: refused `busy` when `sleepRefusal` is non-empty. Lines `TARGET …`, `SLEEP this closes the session; it can be woken later`, `REASON <text>` when given, and the draft warnings of Task 3. Run: `changed` as in Task 3, then the lobby's sleep → `asleep now`; a `remoteLobbyError` with code `timeout` → `not confirmed`; others → `failed` with its text.
  - `propose transfer NAME ACCOUNT`: ACCOUNT must be in `swTransferChoices(h.claude, h.claude.SessionAccount(s.Account))`, else refused `which_account` with one `ACCOUNT <name>` line each. Sleeping `asleep`; Codex source `failed`-style refusal `bad request`. Lines `TARGET …`, `TRANSFER to <account>; this closes the session here and carries it on there`, draft warnings. Run: `transferFn` in a goroutine; its success line → `transferred` with the line as note; an error → `failed`; both → `transferred` with note `<line>, but <error>`; still going 80s in (`voiceTransferWait`, a var) → `started`, and the transfer is not cancelled.
  - `wake NAME`: awake → refusal `awake`; result word `woken`; runs with `remoteWakeTimeout` on the server and a client timeout that outlasts it.
  - `defer NAME ['REASON']`: no reason keeps `voiceDeferReason`. A reason is interpreted as the phone's defer interprets it (`until <time>` included): reuse that code, and pass `remoteDeferReasonMaxRunes` and `hasControlRunes` (refusals `long`, `unsafe`). On a sleeper: `asleep`.
  - `undefer NAME`: awake and deferred → mark cleared, `undeferred`; not deferred → refusal `not_deferred`; a sleeper → `wake(name, "", true)`, `woken`.
  - `priority NAME [--off]`: `priorityArgs` plus unsetting `voiceDeskOption`, so voice never takes back a mark he asked for; `first in line` / `not first in line`; sleeping → `asleep`.
  - The conductor's own session is refused `desk` for sleep, transfer, defer, undefer and priority.
- [ ] **Step 2:** Run → FAIL. Implement. → PASS. Refused and failed runs never print a success word. `voiceRunLogText` leaves REASON out.
- [ ] **Step 3:** Commit `feat(voice): sleep, wake, transfer, defer and prioritise by voice`.

### Task 5: The skill and the README

**Files:**
- Modify: `cmd/ondeck-head/skills/ondeck-voice/SKILL.md`, `README.md` (the voice section), `docs/superpowers/specs/2026-12-23-voice-conductor-actions-design.md` (one line pointing at the new spec)
- Test: whatever test pins the skill's text or its command list (`grep -rn ondeck-voice cmd/ondeck-head/*_test.go`)

- [ ] **Step 1:** Add the commands, the `CLOSING` line, the outputs and the refusals to the skill's tables, exactly as Tasks 2-4 print them. Check each against the code, not this plan.
- [ ] **Step 2:** Add a section `### Finishing a session`:
  1. `wrap NAME` when he asks to wrap up or `/done` a session. No yes needed: his request is the go-ahead.
  2. `/done` asks a question. Bring it up with `show NAME` and relay it. An answer that deletes, pushes or merges is read back first (rule 4).
  3. Check `list` or `show`: only `ready to end` means finished and clean.
  4. `propose end NAME`, read back, his yes, `run`. The yes to `/done`'s question is not a yes to end the session.
  5. Not clean: say what is in the way. With an open PR the worktree stays, so it never becomes ready; offer to leave it or `propose end NAME --force`, reading every `WARN`.
  6. `kill-session` only when he asks for it by name, or `end --force` has failed on a stuck session. Still a proposal.
- [ ] **Step 3:** Replace the `kill-session` read-back example with a `propose end --force` one, and change the intro lines and the "Any tmux command" section so tmux is for what no command covers.
- [ ] **Step 4:** Update the README's voice section to match. Run `go vet ./...` and `go test ./...` once.
- [ ] **Step 5:** Commit `docs(voice): finish sessions through ondeck, not tmux`.
