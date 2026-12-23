# Voice Session Never Conducted Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The conductor never takes the user to the voice session, nor out of it mid-call, and its row says VOICE.

**Architecture:** `swSession.VoiceConductor` (already parsed from `@claudemux_voice`) drives everything. The Go conductor (`swconductor.go`) and its browser port (`webconductor.js`) get the same rules; the renderers read the same flag.

**Tech Stack:** Go, plain JS in embedded HTML, node:test.

**Spec:** docs/superpowers/specs/2026-12-22-voice-session-never-conducted-design.md

## Global Constraints

- All paths are under `cmd/ondeck-head/`. No new dependencies, tmux options or keys.
- Go and JS conductors stay branch-for-branch equal.
- Badge text is exactly `VOICE`; web badge kind is `voice`.
- One test run at a time on this Mac; no stress or load tests.

## Review Focus

- Voice session idle on the phone list: still listed, under Working (Task 2).
- Voice session prioritized, closing or showing a permission prompt: still not queued (Task 1).
- `Next` pressed from the voice session: moves on, no "1 snoozed" left (Task 1).
- Voice session is the only session, or everything else is snoozed: snooze release never picks it (Task 1).
- Voice session deferred: one badge (DEFER), grid width unchanged (Task 2).

---

### Task 1: Conducting rules

**Files:**
- Modify: `swconductor.go` (`waitingQueue`, `stayingIn`, `next`), `webconductor.js` (`stayingIn`, `snooze`, header comment), `webremote.go` (`remoteSession`, `toRemoteSession`), `switchboard.go` (`VoiceConductor` comment)
- Test: `swconductor_test.go`, `webconductor_test.mjs`

**Interfaces:**
- Produces: `remoteSession.Voice bool` with tag `json:"voice,omitempty"`, set from `s.VoiceConductor`; JS reads `sess.voice`.

- [ ] **Step 1: Write failing Go tests** in `swconductor_test.go`, with helper `func voiceSess(s swSession) swSession` that sets `VoiceConductor = true`:
  - `TestWaitingQueueLeavesOutVoice`: for voice sessions with State `Idle`, `Asking`, `Awaiting`, with `Priority: true`, and with `Closing: "ready"`, `waitingQueue(nil, now)` alongside `waiting("a", 100)` is exactly `[a]`.
  - `TestConductorNeverDispatchesToVoice`: parked on the lobby with only an idle voice session, `step` returns ok=false; with `a` snoozed as well, the release dispatches `a`, never voice.
  - `TestPausedVoiceTurnIsNoHandBack`: `pauseAt` voice idle, step with voice idle and `a` waiting, then voice busy and `a` waiting for two ticks: no dispatch. Then a voice session freshly deferred dispatches to `a`.
  - `TestNextFromVoiceLeavesNoSnooze`: `next` from an idle voice session with `a` waiting targets `a`, and `len(c.snoozed) == 0`.
- [ ] **Step 2: Mirror the last three in `webconductor_test.mjs`** with `const voice = (s) => ({ ...s, voice: true })`; make the `snap` helper's queue filter also drop `s.voice`, as the server does. For the snooze case assert `WC.snooze(c, voice(waiting('v', 1)), NOW) === false`.
- [ ] **Step 3: Run** `go test ./cmd/ondeck-head -run 'Voice|WebConductorJS'`. Expected: the new tests FAIL.
- [ ] **Step 4: Implement.** `waitingQueue` also skips `sess.VoiceConductor`. `stayingIn` is true for `(Stay || VoiceConductor)` while neither waiting nor booting. `next` does not snooze a voice session it leaves. JS `stayingIn` and `snooze` get the same rule from `sess.voice`. Update the doc comments of each function touched, and the escorting status line's `(#stay)` text only when `Stay` is set (Go and JS).
- [ ] **Step 5: Run** the command from Step 3, then `go test ./cmd/ondeck-head`. Expected: PASS.
- [ ] **Step 6: Commit** `feat(conductor): never conduct to or away from the voice session`.

### Task 2: How the row looks

**Files:**
- Create: `voicebadge.go`, `voicebadge_test.go`
- Modify: `switchboardtui.go` (row badge switch, `rowTopicW`), `sleeprows.go` (`swRowState`), `webremote.go` (`swBadges`, badge-kind comments), `webremote.html`, `webfleet.go`, `webpage.html`, `../../README.md` (`### Answering by voice`)

**Interfaces:**
- Consumes: `remoteSession.Voice` / JS `s.voice` from Task 1.
- Produces: `func voiceIdle(s swSession) bool` (VoiceConductor and State `Idle`); `func swVoiceBadgeText() string` (leading space plus styled ` VOICE `, bold 232 on 141, shaped like `swPriorityBadgeText`); `webSession.Voice bool` tag `json:"voice,omitempty"`.

- [ ] **Step 1: Write failing tests** in `voicebadge_test.go`:
  - `swBadges` of an idle voice session is `[{VOICE voice}]`; of a deferred one, `[{DEFER defer}]`; of a prioritized one, `[{FIRST first} {VOICE voice}]`.
  - `lipgloss.Width(swVoiceBadgeText()) <= lipgloss.Width(swDeferBadgeText(swSession{}))`.
  - `swRowState` style for voice `Idle` is `swUnknownStyle`, for voice `Awaiting` is `swWaitStyle` (compare `GetForeground()`).
  - `rowTopicW` for a fleet with one voice session equals that for a fleet with one deferred session, and the rendered `View()` contains `VOICE`.
  - `buildWebFleetView` with an idle voice session: `Voice` true, `Waiting` false, `Counts.Waiting == 0`; with voice `Awaiting`: `Waiting` true.
- [ ] **Step 2: Add a page test** following the existing node-driven page tests (`webremotehead_page_test.go`): `statusGroups()` lists an idle voice session (`waiting: true, voice: true`, not in `S.queue`) under `Working`, exactly once.
- [ ] **Step 3: Run** `go test ./cmd/ondeck-head -run Voice`. Expected: FAIL.
- [ ] **Step 4: Implement the terminal side.** The VOICE badge is drawn only when `swGroupOf` is neither closing nor deferred, so a row still wears at most one group badge; `rowTopicW` reserves for a voice session too.
- [ ] **Step 5: Implement the web side.** In `webremote.html`: `.sw-badge.voice` filled `#af87ff` (ANSI 141); `swRowState` and `stateClass` treat a voice session with no `dialog` and no `blocked` as not "wait"; the Working group and the busy list built from `!s.waiting` include `s.voice` sessions. In `webpage.html`: a `voice` pill beside the name, built like `sleepPill`.
- [ ] **Step 6: README.** Under "Answering by voice", say the lobby, phone and glasses show the conductor with a VOICE badge, never conduct to it, and never move you out of it while you talk.
- [ ] **Step 7: Run** `go vet ./cmd/ondeck-head && go test ./cmd/ondeck-head`. Expected: PASS.
- [ ] **Step 8: Commit** `feat(switchboard): VOICE badge and quiet idle state for the voice session`.
