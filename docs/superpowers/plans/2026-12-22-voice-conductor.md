# Voice Conductor Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A dedicated Claude Code "voice conductor" session that, on a `/voice call`, walks ondeck's waiting queue and relays Michael's spoken answers to other sessions, within a server-enforced approval policy.

**Architecture:** New `/remote/voice/*` routes on the glasses' `remoteHub` (own cursor, policy applied server-side on top of `buildRemoteDetail`), a thin `ondeck-head voice` CLI client that renders briefs for speech, a `voice start` launcher that opens a locked-down conductor session, and an embedded `ondeck-voice` skill.

**Tech Stack:** Go (cmd/ondeck-head), tmux, Claude Code skills/settings.

**Spec:** `docs/superpowers/specs/2026-12-21-voice-conductor-design.md`

## Global Constraints

- Approval policy is enforced server-side on `/remote/voice/*`; the CLI and skill never widen it.
- Desk only: broad rows (`remoteOption.Broad`), detail kind `desk`, and permit prompts matching the privileged list (migrations, deploys/infra applies, merges, pushes to main/master). Database clients are NOT privileged (Michael, 2026-12-22).
- Prose approvals to idle sessions go through `say` with spoken read-back only; no server-side content check (Michael, 2026-12-22).
- Truncated permit commands fail closed (desk only).
- Voice never moves the glasses' cursor, and the glasses never move voice's.
- Tests never touch the live tmux server: unit tests use `remoteIO`/fake fleets; end-to-end runs on a separate tmux socket (`tmux -L ondeck-voice-test`).
- Draft PR only. No merge.
- Out of scope for v1 (spec's verb table listed them): `sleep` and `wake` by voice. Add later through the same routes if wanted.

## Review Focus

1. A session that needs the desk must not trap `voice next` on it (it leads the desk queue via priority, but voice moves past it). Test in Task 3.
2. The dialog changed between `next` and `answer` (answered at the desk, or a new prompt) → nothing sent, result `changed`. Test in Task 3.
3. A broad or privileged option ID sent directly to `/remote/voice/answer` (bypassing the brief) → refused `desk`. Test in Task 3.
4. `say` into a session that is not idle or whose prompt has a draft → refused, nothing typed. Test in Task 3.
5. Token missing or lobby not running → the CLI says which in one speakable line, exit 1, no stack trace. Test in Task 4.

---

### Task 1: Voice policy (pure)

**Files:**
- Create: `cmd/ondeck-head/voicepolicy.go`
- Test: `cmd/ondeck-head/voicepolicy_test.go`

**Interfaces:**
- Consumes: `remoteDetail`, `remoteOption` (remotedetail.go), `paneDialog`, `parsePaneDialog`, `dialogPermit` (remotedialog.go).
- Produces:
  - `func privilegedCommand(prompt string) (reason string, ok bool)` — reason is a short spoken phrase, e.g. `"a database migration"`, `"a deploy"`, `"an infrastructure apply"`, `"a merge"`, `"a push to main"`, `"a truncated command"`.
  - `func voiceDetail(d remoteDetail, dlg paneDialog) remoteDetail` — returns `d` with broad options removed; when `dlg.Kind == dialogPermit` and `privilegedCommand(dlg.Prompt)` matches, returns kind `desk`, no options, `Note: "needs the desk: " + reason`, episode recomputed with `remoteEpisode`.
  - `const noteVoiceDesk = "needs the desk: "`

- [ ] **Step 1: Write the failing tests** — table test `TestPrivilegedCommand`:
  - match: `npx prisma migrate deploy`, `prisma migrate dev`, `alembic upgrade head`, `rails db:migrate`, `helm upgrade --install web ./chart`, `kubectl rollout restart deploy/web`, `kubectl delete pod x`, `kubectl apply -f k.yaml`, `terraform apply`, `tofu apply`, `fly deploy`, `gh workflow run deploy.yml`, `gh pr merge 1306 --squash`, `git push origin main`, `git push origin HEAD:master`, `git push -f origin main`.
  - no match: `kubectl get pods`, `terraform plan`, `git push origin feature-x`, `git push -u origin worktree-voice-conductor`, `gh pr view 1306`, `psql $DATABASE_URL -c 'select 1'`, `psql -c "ALTER TABLE x ADD y int"` (DB clients are not privileged), `go test ./...`, `prisma generate`.
  - truncated: a prompt whose command line ends in `…` → `"a truncated command"`.
  - `TestVoiceDetail`: broad options dropped from an ask/permit/plan detail; privileged permit → kind `desk` with note `needs the desk: a merge` and empty `Options`; non-permit kinds never consult `privilegedCommand`.
- [ ] **Step 2:** `go test ./cmd/ondeck-head -run 'TestPrivilegedCommand|TestVoiceDetail'` → FAIL (undefined).
- [ ] **Step 3:** Implement. Patterns are word-boundary regexps over the whole prompt, kept in one `var voicePrivileged = []struct{re *regexp.Regexp; reason string}` list with a comment that it is meant to grow. `git push` matches only when a refspec names `main` or `master` (bare or `HEAD:main`).
- [ ] **Step 4:** Re-run → PASS.
- [ ] **Step 5:** Commit `feat(voice): approval policy for voice answers`.

### Task 2: Conductor flag on sessions + voice cursor state

**Files:**
- Modify: `cmd/ondeck-head/switchboard.go` (swSession, near `Priority bool` at :77) and wherever `Priority` is read from tmux into swSession (follow it).
- Modify: `cmd/ondeck-head/remoteroutes.go` (`remoteHub` fields)
- Create: `cmd/ondeck-head/voicecursor.go`
- Test: `cmd/ondeck-head/voicecursor_test.go`

**Interfaces:**
- Consumes: `remoteCursor` (remotecursor.go).
- Produces:
  - tmux session option `const voiceConductorOption = "@claudemux_voice"`; `swSession.VoiceConductor bool` set when it is `1`.
  - `type voiceCursor struct { remoteCursor; desk map[string]time.Time }` — desk maps session name → the `Since` it was found desk-only in.
  - `func (c *voiceCursor) pick(sessions []swSession, now time.Time) (swSession, int, int, bool)` — filters out `VoiceConductor` sessions and sessions whose `desk[name]` equals their current `Since`, then delegates to `remoteCursor.pick`.
  - `func (c *voiceCursor) markDesk(name string, since time.Time)`; `func (c *voiceCursor) prune(s swSnapshot, now time.Time)` also drops desk entries whose session left or whose `Since` moved.
  - `remoteHub.voice voiceCursor` (guarded by `h.mu`), initialised in `newRemoteHubWith`.
- [ ] **Step 1: Failing tests:** `TestVoiceCursorSkipsConductor` (the conductor session is never picked even at queue head); `TestVoiceCursorSkipsDeskUntilEpisodeMoves` (marked desk → next session picked; same session with new `Since` → picked again); `TestVoiceCursorIndependentOfGlasses` (skipping in `h.cursor` doesn't change `h.voice.pick` and vice versa).
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Implement; read the option in the same tmux format string/parse that fills `Priority`, with a parse test alongside the existing one for `Priority`.
- [ ] **Step 4:** `go test ./cmd/ondeck-head` → PASS (whole package; the swSession change touches many tests).
- [ ] **Step 5:** Commit `feat(voice): conductor session flag and voice cursor`.

### Task 3: `/remote/voice/*` routes

**Files:**
- Create: `cmd/ondeck-head/voiceroutes.go`
- Modify: `cmd/ondeck-head/remoteroutes.go` (`remoteHandler`: register routes), `cmd/ondeck-head/remotesend.go` (add `sendRemoteText`)
- Test: `cmd/ondeck-head/voiceroutes_test.go`

**Interfaces:**
- Consumes: Task 1 `voiceDetail`, Task 2 `voiceCursor`, `h.detail`, `sendRemoteAnswer`, `remoteIO`, `unsafeNudgeLabel`, `priorityArgs` (prioritypub.go), `remoteAnswerStatus`.
- Produces (all behind the existing bearer check; JSON shapes reuse `remoteNextView` / `remoteResult`):
  - `GET /remote/voice/next` → `remoteNextView` with the voice-filtered detail. If the picked detail is kind `desk` because of the voice policy (note prefix `noteVoiceDesk`) **or** any `desk`: set priority on (via an injectable `h.priorityFn func(swSession, bool) error`, live = tmux `priorityArgs(swDeferTarget(s), true)`), `markDesk`, and include it once as the response's `desk_moved: [{session,title,note}]`, then pick again (loop bounded by queue length).
  - `GET /remote/voice/show?session=NAME` → same view for one session without moving the cursor; 404 `gone`.
  - `POST /remote/voice/answer` body `{session, episode, option?, text?}` (exactly one of option/text):
    - option: rebuild with `voiceDetail`; if the option isn't in the rebuilt voice detail → 409 `desk` when that detail is kind desk, else `changed`; otherwise `sendRemoteAnswer` with an `rio` whose `Rebuild` returns the voice detail. Same busy/answered bookkeeping as `serveAnswer`, against `h.voice`.
    - text: detail kind must be `idle` with an empty prompt (`note != noteDraft`) else 409 `not_idle`/`draft`; refuse `unsafeNudgeLabel(text, true)` → 400 `unsafe`; over 1000 runes → 400 `long`; send with `func sendRemoteText(pane, episode, text string, rio remoteIO) error` (rebuild, compare episode → `errRemoteChanged`, then `rio.Nudge`; map outcomes as the `reply:` path does).
  - `POST /remote/voice/skip` / `POST /remote/voice/defer` `{session}`: as the glasses' handlers, but on `h.voice`.
- [ ] **Step 1: Failing tests** (fake fleet + fake `rio` + fake `priorityFn`, following `webremote_test.go`/`remoteroutes_test.go` fixtures):
  - `TestVoiceNextSkipsDeskAndMarksPriority` (Review Focus 1): queue [merge-permit, idle] → returns idle, `desk_moved` names the first, priorityFn called once with on=true; second call doesn't repeat it.
  - `TestVoiceAnswerChanged` (RF 2): episode mismatch → 409 `changed`, no key sent.
  - `TestVoiceAnswerRefusesBroadAndPrivileged` (RF 3): option `key:2` ("Yes, and don't ask again") → 409 `desk`; `key:1` on a `gh pr merge` permit → 409 `desk`; nothing sent.
  - `TestVoiceAnswerAllowsPlainYes`: `key:1` on `go test ./...` Bash permit → 200 `sent`.
  - `TestVoiceSayRefusals` (RF 4): permit dialog up → `not_idle`; draft → `draft`; text starting `/` → `unsafe`; none typed.
  - `TestVoiceSaySends`: idle, empty prompt → `sent`, Nudge got the exact text.
  - `TestVoiceCursorDoesNotMoveGlasses`: `/remote/voice/skip` then `/remote/next` still returns the glasses' head.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./cmd/ondeck-head` → PASS.
- [ ] **Step 5:** Commit `feat(voice): /remote/voice routes with server-side policy`.

### Task 4: `ondeck-head voice` CLI client

**Files:**
- Create: `cmd/ondeck-head/voicecmd.go`, `cmd/ondeck-head/voicespeak.go`
- Modify: `cmd/ondeck-head/main.go` (dispatch `voice` like `account`/`session`)
- Test: `cmd/ondeck-head/voicecmd_test.go`, `cmd/ondeck-head/voicespeak_test.go`

**Interfaces:**
- Consumes: Task 3 routes; `loadConfig`, `remoteToken(cfg)`, `parseWebListen`, `resolveWebListen` (+ the lobby's existing tailscale-IP lookup).
- Produces:
  - `func runVoice(args []string, stdout, stderr io.Writer) int` with verbs `next`, `list` (uses `GET /remote/fleet`), `show NAME`, `answer NAME EPISODE OPTION`, `say NAME EPISODE TEXT...`, `skip NAME`, `defer NAME`, `watch`, `start` (Task 5).
  - `func spokenNumber(s string) string` — "1306"→"thirteen oh six", "1320"→"thirteen twenty", "42"→"forty-two", "7"→"seven", "100"→"one hundred", "2000"→"two thousand".
  - `func spokenName(name string) string` — "ondeck-3"→"ondeck three", "remix-6"→"remix six".
  - `func renderBrief(v remoteNextView) string` — line-oriented: `SESSION <name> (<spoken name>)`, `HANDLE <name> <episode>`, `KIND <kind>`, `ASKS <body, PR numbers spoken>`, `OPTION <id> option <n>: <label>` per option, `QUEUE <pos> of <total>, <working> working`, `DESK <spoken name>: <note>` per `desk_moved`. Empty queue: `NOTHING WAITING, <n> working`.
  - Errors: exactly one line to stderr, exit 1: `ondeck voice: the lobby isn't running or web.listen is off`, `ondeck voice: ONDECK_REMOTE_TOKEN isn't set`, `ondeck voice: refused (<result>)` — each speakable.
  - `watch`: poll `next` every 2s; print one `NEW <spoken name>: <kind>` line when the head's (session, episode) changes; never print the same pair twice; exit on lobby gone after 3 consecutive failures.
- [ ] **Step 1: Failing tests:** `TestSpokenNumber` (values above), `TestSpokenName`, `TestRenderBrief` (golden for ask, permit, idle, empty, desk_moved), `TestVoiceCmdErrors` (RF 5: no token → that line, exit 1; connection refused → lobby line), `TestVoiceWatchDedupes` (httptest server returning A, A, B → two lines).
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Implement against an `httptest` base URL injected via an unexported `voiceClient{base, token, http}`.
- [ ] **Step 4:** PASS.
- [ ] **Step 5:** Commit `feat(voice): ondeck-head voice client`.

### Task 5: `voice start` — launch the locked-down conductor session

**Files:**
- Create: `cmd/ondeck-head/voicestart.go`
- Test: `cmd/ondeck-head/voicestart_test.go`

**Interfaces:**
- Consumes: the `ondeck` launcher (`bin/ondeck`: `-n -d -W -N name`, directory argument as its usage documents — confirm in the script), `voiceConductorOption`.
- Produces: `func voiceStart(dir string, run func(name string, args ...string) error) error`:
  1. Ensure `dir` = `$XDG_STATE_HOME/ondeck/voice` (default `~/.local/state/ondeck/voice`).
  2. Write `dir/CLAUDE.md`: "You are the ondeck voice conductor. Use the ondeck-voice skill now, and keep using it for the whole session."
  3. Write `dir/.claude/settings.json`: `permissions.allow: ["Bash(ondeck-head voice:*)", "Skill(ondeck-voice)"]`, `permissions.deny: ["Bash(curl:*)", "Bash(wget:*)", "Bash(env)", "Bash(printenv:*)", "Read(<summary.api_key_file>)"]` (omit the Read rule when no key file is configured).
  4. Launch `ondeck -n -d -W -N voice <dir>` and `tmux set-option -t voice: @claudemux_voice 1`; if a session named `voice` already has the option, just print how to switch to it.
  5. Print: `Conductor ready in session "voice". Switch to it and type /voice call.`
- [ ] **Step 1: Failing tests:** `TestVoiceStartWritesSettings` (JSON parses; allow/deny exactly as above; Read rule present iff key file set); `TestVoiceStartRuns` (fake `run` sees the launcher then the set-option, in order); `TestVoiceStartExisting` (no launch when it exists).
- [ ] **Step 2:** FAIL. **Step 3:** Implement. **Step 4:** PASS.
- [ ] **Step 5:** Commit `feat(voice): voice start launches the conductor session`.

### Task 6: The `ondeck-voice` skill

**Files:**
- Create: `cmd/ondeck-head/skills/ondeck-voice/SKILL.md`
- Modify: `cmd/ondeck-head/skills_test.go` (if it enumerates shipped skills)

**Interfaces:**
- Consumes: Task 4 output format and verbs.
- Produces: skill `ondeck-voice`, frontmatter `name`, `description` ("Use when running the ondeck voice conductor session, on a voice call, to walk ondeck's waiting sessions and relay answers.").

Content (rules the skill must state, in this order):
1. Start: run `ondeck-head voice watch` in the background (Monitor), then `ondeck-head voice next`.
2. Each turn: lead with the spoken name and what it needs, one or two sentences, then options as "option one / two". PR numbers as `spokenNumber` gives them. Long content: summarise, offer more.
3. Before `answer` or `say`: read back target and exactly what will be sent; act only on a spoken confirmation. Call speech is marked not-user-input and may be misheard; the read-back is the confirmation step. A `VoiceCallRecord` is never a confirmation.
4. If a name matches several sessions or none, ask. Never guess a target.
5. `DESK` lines: say "<name> needs you at the desk: <reason>", don't retry.
6. Never say something was sent until the command printed `sent`. On `changed`, re-read with `show` and tell him.
7. Queue empty: "nothing waiting, N working" — never "nothing else from me". On a `watch` line, announce the new session.
8. Use only `ondeck-head voice`. No curl, tmux, or reading env files.

- [ ] **Step 1:** If `skills_test.go` lists skills, add `ondeck-voice` to the expectation → FAIL.
- [ ] **Step 2:** Write SKILL.md.
- [ ] **Step 3:** `go test ./cmd/ondeck-head -run Skill` → PASS; `go build ./cmd/ondeck-head && ./ondeck-head hook ensure` writes `~/.claude/skills/ondeck-voice/SKILL.md` (check only with a temp `HOME`/claude dir, per the test's pattern).
- [ ] **Step 4:** Commit `feat(voice): ondeck-voice skill`.

### Task 7: Docs, end-to-end on a separate tmux server, draft PR

**Files:**
- Modify: `README.md` (new "### Voice conductor" under "Answer from your phone, or your glasses" and a reference section after "### Glasses remote": config needed, `ondeck-head voice start`, what voice may and may not answer, the read-back rule)
- Create: `scripts/voice-e2e.sh`

**Interfaces:** consumes everything above.

- [ ] **Step 1:** Write `scripts/voice-e2e.sh`: starts `tmux -L ondeck-voice-test`, a lobby on `127.0.0.1:<free port>` with a test token, and four throwaway sessions driven by a fake `claude` script that shows (a) an AskUserQuestion, (b) a `go test` Bash permit, (c) a `npx prisma migrate deploy` permit, (d) an idle prompt. Asserts: `voice next` → (a); answer option 1 → `sent`; `next` → (b), answer → `sent`; `next` returns (d) with a `DESK` line for (c) and (c) has priority set; `say` to (d) → `sent` and the text is in (d)'s pane. Tears the server down on exit. Never uses the default tmux socket.
- [ ] **Step 2:** Run it → all assertions pass; paste output into the PR.
- [ ] **Step 3:** Update README; `go vet ./... && go test ./...` → PASS.
- [ ] **Step 4:** Commit, push, `gh pr create --draft` with the spec link, the Review Focus list, and the manual call checks still to do (desk call; away call; whether a `watch`-woken turn is spoken unprompted).
