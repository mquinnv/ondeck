# Web Defer Until Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A date/time picker in the web remote's Defer, Sleep and Edit blocker sheets.

**Architecture:** The page posts `until` (Unix seconds) beside `reason`. One server helper validates both and composes the `until <date> · <reason>` text that `untilInText`/`deferSubmit` already read, so nothing past the handlers changes. The session view gains `defer_until` so an edit starts from the current time.

**Tech Stack:** Go, vanilla JS in `cmd/ondeck-head/webremote.html`, page tests run in node by `runPageHarness`.

**Spec:** docs/superpowers/specs/2026-12-29-web-defer-until-design.md

## Global Constraints

- Limit is `untilMaxDays` (300). Error code for a refused time: `when` (HTTP 400).
- The 200-rune limit applies to the typed reason only, not the composed text.
- Chip labels: `No time`, `In 1 hour`, `Tomorrow 9 AM`, `Pick…`.
- Undefer sheets are unchanged. No new dependencies.
- Never load-test this Mac: one `go test` run at a time.

## Review Focus

- Editing a timed defer's reason only: the time survives and is not doubled in the text (Tasks 1, 2).
- No time on a timed defer or sleeper: the event really clears (Task 1).
- Composer text already reading `until 5pm · x` plus a picked time: the picked time wins, once (Task 1).
- Pick… with the field emptied: refused in the sheet, not sent as an untimed defer (Task 2).
- The time passing while the sheet is open: refused with the sheet still open, in all four sheets (Tasks 1, 2).

---

### Task 1: Server accepts and reports the time

**Files:** Modify `cmd/ondeck-head/sleepremote.go`, `cmd/ondeck-head/webremote.go`. Create `cmd/ondeck-head/webdeferuntil.go`. Test `cmd/ondeck-head/webdeferuntil_test.go`.

**Interfaces — Produces:**
- `Until int64 \`json:"until,omitempty"\`` on `remoteDeferReq` and `remoteSleepReq`; 0 means no time.
- `DeferUntil int64 \`json:"defer_until,omitempty"\`` on `remoteSession`, set in `toRemoteSession` from `untilEventTime(s.DeferEvent)` whenever `s.Deferred` (not only when listed as upcoming). `DeferReason` is unchanged.
- `func remoteBlockerText(reason string, until int64, now time.Time) (string, error)` in `webdeferuntil.go`. until 0 returns reason untouched. Otherwise truncate the moment to the minute, in `now.Location()`; error `that time has passed` if not after now, `that is more than 300 days away` if after `now.AddDate(0, 0, untilMaxDays)`; drop a time already leading reason (`untilInText`); return `joinUntil(at.Format("Mon Jan 2 3:04 PM"), reason)`.

- [ ] **Step 1: Write failing tests.** With `now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)`:
  - `TestRemoteBlockerText`: (`"on Ana"`, Jan 5 09:00) → `"until Tue Jan 5 9:00 AM · on Ana"`; empty reason → `"until Tue Jan 5 9:00 AM"`; `"until 5pm · x"` with the same time → `"until Tue Jan 5 9:00 AM · x"`; until 0 → `"until 5pm · x"` unchanged; now, now-1m and now+301 days → error; each success round-trips through `untilInText` to the same Unix time.
  - `TestRemoteDeferUntil`: POST defer with `Until` 48h ahead and a reason logs `deferEventArgs("%0", deferOnValue, untilReason(at, now, reason), untilEvent(at, now))` (compare all but the since stamp); a past `Until` → 400 `when` and no tmux call; a 200-rune reason plus a time → 200; `Until` 0 with a plain reason logs args containing `-u @claudemux_defer_event`; `On: false` ignores `Until`.
  - `TestRemoteSleepUntil`: with `installLobbyFns`, POST sleep and POST defer on the sleeper `nap` pass the composed text (edit false and true); a past `Until` → 400 `when`, no lobby call.
  - `TestLobbySleepNoTimeClearsEvent`: `Update(remoteSleepMsg{...})` on a session deferred with a time event, reason without a time, passes a zero `deferEvent` to `swSleepSessionCmd`; `rewriteSleeper` with plain text clears the record's event.
  - `TestRemoteSessionDeferUntil`: a timed deferred session has `DeferUntil`, also when `FamilyGroup` is not upcoming; untimed and undeferred ones have 0.
- [ ] **Step 2:** `go test ./cmd/ondeck-head -run 'RemoteBlockerText|DeferUntil|SleepUntil|NoTimeClears'` → fails to compile.
- [ ] **Step 3: Implement.** In `handleDefer`, `handleSleep` and (through `handleDefer`) `deferSleeper`, compose after the control and length checks and before `writeMu`; on error `remoteError(w, 400, "when", err.Error())`. In `handleDefer` only when `body.On`.
- [ ] **Step 4:** the same command passes, then `go test ./cmd/ondeck-head` and `go vet ./cmd/ondeck-head`.
- [ ] **Step 5:** Commit `feat(remote): take a time with a defer or sleep`.

### Task 2: The Until row in the sheets

**Files:** Modify `cmd/ondeck-head/webremote.html` (`reasonSheet`, `deferSession`, `editBlocker`, `sleepSession`, `editSleeperBlocker`, CSS by `.reason-meta`), `cmd/ondeck-head/sleepremote_test.go` (signature assertion). Test `cmd/ondeck-head/webdeferuntil_page_test.go`.

**Interfaces**
- Consumes: `until` on both POSTs, `defer_until`, code `when`.
- Produces: `reasonSheet({ title, body, goLabel, until }, prefill, onGo)`. `until` undefined: no row and `onGo(reason, showErr)` as today. Otherwise `until` is `{ at, pick }` (`at` Unix seconds or 0; `pick` opens on Pick…) and it calls `onGo(reason, showErr, at)`. `deferSession(name, opts)`, `editBlocker(name, opts)` and `sleepSession(name, withBlocker, opts)` take `opts.pick`. `blockerParts(s)` returns `{ at, reason }`: `defer_until || 0`, and `defer_reason` without its leading `until … · ` when there is a time.

- [ ] **Step 1: Write failing page tests** with `runPageHarness` and `boardSource` as `TestWebReasonSheetIgnoresHeldEnter` does:
  - no `until` option: no chips rendered.
  - `until: { at: 0 }`: four chips with the exact labels, No time selected, submit passes 0.
  - In 1 hour passes now+3600 rounded up to the minute; Tomorrow 9 AM passes local 09:00 tomorrow.
  - `until: { at: X }`: the field shows X in local time and submit passes X; then No time passes 0.
  - `pick: true` with at 0 starts on tomorrow 9 AM; an emptied field refuses with `Pick a date and time, or No time.` and does not call onGo; a past field value refuses with `That time has passed.`.
  - `blockerParts` on `until Tue Jan 5 9:00 AM · on Ana` → reason `on Ana`; on a bare time → `''`; on an untimed reason → unchanged.
  - each of the four callers posts `until`, and on code `when` shows the message and keeps the sheet open.
- [ ] **Step 2:** `go test ./cmd/ondeck-head -run 'WebUntil'` (name the tests `TestWebUntil…`) → FAIL.
- [ ] **Step 3: Implement.** The field is `<input type="datetime-local">`, hidden while No time is selected, 16px type so iOS does not zoom, chips at least 44px tall with `aria-pressed`. Pick… calls `showPicker()` when it exists, inside try/catch. Beside the field: `in ` + `swCountdown(at, Date.now())`. Enter and Escape in the field do what they do in the text box. Prefills use `blockerParts`; composer text still wins as the reason. Toasts keep their current words.
- [ ] **Step 4:** the tests pass, then `go test ./cmd/ondeck-head`.
- [ ] **Step 5:** Commit `feat(remote): pick a date and time when deferring or sleeping`.

### Task 3: Palette actions and docs

**Files:** Modify `cmd/ondeck-head/webremote.html` (`paletteActions`), `cmd/ondeck-head/webremotepalette_page_test.go` (`TestWebPaletteActions`), `README.md` (the time section near line 877, the Defer/Sleep bullets and the API list near 1574-1592).

**Interfaces — Consumes:** `opts.pick` from Task 2.

- [ ] **Step 1: Update the test.** Awake ids become `defer defer-until sleep sleep-until …`, deferred `defer blocker defer-until sleep sleep-blocker sleep-until …`; sleeping unchanged. Labels: `Defer remix-3 until a date and time…`, `Sleep remix-3 until a date and time…`, no key. `defer-until` calls `editBlocker(name, { pick: true })` and `sleep-until` calls `sleepSession(name, true, { pick: true })`; the harness stubs note `pick`.
- [ ] **Step 2:** `go test ./cmd/ondeck-head -run WebPalette` → FAIL.
- [ ] **Step 3: Implement** both actions with match words `until`, `date`, `time`, `schedule`, `snooze`; document the row, the time zone rule and `until` in the API list.
- [ ] **Step 4:** `go test ./cmd/ondeck-head` passes.
- [ ] **Step 5:** Commit `feat(remote): defer or sleep until a date from the palette`.
