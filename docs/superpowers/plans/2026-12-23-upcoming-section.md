# Upcoming Section Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Group every session with a known return time into an `upcoming` section of the lobby, soonest first, with its time and a countdown.

**Architecture:** The snapshot learns each session's defer event, and `swArrangeFamilies` places parked families that have a return time in a new list group. `swGroupOf` keeps its meaning (badges, counts), so only list placement, dividers and the row's columns change. Both web pages read the group and time from the server.

**Tech Stack:** Go, Bubble Tea/lipgloss, plain JS in `webremote.html` and `webpage.html`. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-23-upcoming-section-design.md`

## Global Constraints

- All paths below are in `cmd/ondeck-head/` unless they start at the repo root.
- Group order: active < closing < upcoming < deferred.
- The time comes from the stored event (`at:<unix>`) or the published limit reset, never from blocker text.
- Closing wins: a closing session is never upcoming.
- No new keys, panels or dialogs; when a defer releases does not change.
- `N deferred` counts still include upcoming rows.
- This Mac: one test run at a time, no `-race` stress loops or load tests. Do not run `go install` (a running lobby restarts on it).
- Comments follow the repo's style: say why, in full sentences.

## Review Focus

1. A time already past, such as after the machine was off overnight: the row stays in `upcoming` and reads `due`, not a negative or next-year time. (Task 2)
2. A sleeper merged after the live sessions were arranged: it still sorts among live timed rows by time. (Task 1)
3. A stale event option on a session that is no longer deferred: it stays active. (Task 1)
4. A usage limit with no known reset: it stays in `deferred`. (Task 1)
5. A blocker with a time but no reason: no empty blocker, stray ` · ` or bare `⧗`. (Task 2)

---

### Task 1: Group and order

**Files:**
- Create: `swupcoming.go`, `swupcoming_test.go`
- Modify: `switchboard.go` (`swSession`, `swGroup`), `swfamily.go` (`swArrangeFamilies`), `sleeprows.go` (`sleeperSession`), `switchboardtui.go` (`swPollCmd`, divider labels, `swDividerAt`)

**Interfaces:**
- Produces:
  - `swSession.DeferEvent string`: the event the defer waits on, `""` for none
  - `swGroupUpcoming swGroup`, declared between `swGroupClosing` and `swGroupDeferred`
  - `swReturnAt(sess swSession) (time.Time, bool)`: `false` unless `swGroupOf(sess) == swGroupDeferred`; a deferred session has only `untilEventTime(sess.DeferEvent)` (its limit resetting does not release it); one that is not deferred uses a non-zero `publishedLimit` reset; local time
  - `swListGroup(sess swSession) swGroup`: `swGroupUpcoming` when `swReturnAt` is ok, else `swGroupOf(sess)`
  - `swAttachDeferEvents(snap swSnapshot, defers []liveDefer) swSnapshot`: sets `DeferEvent` by session name and arranges the families again
  - `swUpcomingDividerLabel = "─ upcoming "`

- [ ] **Step 1: Write the failing tests** in `swupcoming_test.go`. Use a fixed `base := time.Unix(1_800_000_000, 0)` and `untilEvent(at, base).Name` for events.

| Test | Input | Assert |
|---|---|---|
| `TestReturnAt` | deferred + time event; deferred + `pr-merged` event; deferred, no event, reason `until 3:30 PM`; not deferred + time event; closing + deferred + time event; `Limited:<unix>`; `Limited:0`; deferred (no event, or `pr-merged`) + `Limited:<unix>`; not deferred + leftover time event + `Limited:<unix>` | ok only for the first, the sixth and the last, with the exact time (the last gives the reset) |
| `TestArrangeUpcomingSoonestFirst` | in order: `later` (+5h), `free` (untimed defer), `live`, `soon` (+1h), `closing` | names `live, closing, soon, later, free` |
| `TestArrangeUpcomingFamily` | deferred parent (untimed) with a child at +2h, plus a lone defer at +3h; then the same with the parent not deferred | parent, child, lone, all `swGroupUpcoming`; then parent and child `swGroupActive` |
| `TestUpcomingSleeperSortsWithLive` | live defer at +3h through `swAttachDeferEvents`, then `mergeSleepersAt` with a record whose `DeferEvent` is +1h | the sleeper is first; both `swGroupUpcoming` |
| `TestUpcomingDivider` | arranged fleets: active + upcoming + deferred; upcoming + deferred only | labels `"", "─ upcoming ", "─ deferred "`; then `"─ upcoming ", "─ deferred "` |

- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'ReturnAt|Upcoming'`. Expected: build failure on the undefined names.

- [ ] **Step 3: Implement.** In `swArrangeFamilies`, a family's group is the minimum of `swListGroup` over its members. Roots sort stably by group, then, within `swGroupUpcoming` only, by the earliest `swReturnAt` in the subtree. `swPollCmd` calls `swAttachDeferEvents(…, p.defers)` straight after `buildSwSnapshot`. `sleeperSession` copies `r.DeferEvent`. `swDividerAt` labels upcoming at row 0 too, as it does closing. The divider uses `swDeferStyle`. Update the group comments that say "active < closing < deferred".

- [ ] **Step 4: Run** `go test ./cmd/ondeck-head`. Expected: PASS. `webGroupName` returns `"active"` for the new group until Task 3; do not change it here.

- [ ] **Step 5: Commit** `feat(lobby): group sessions with a return time under upcoming`

### Task 2: Time and countdown on the row

**Files:**
- Modify: `swupcoming.go`, `swupcoming_test.go`, `switchboardtui.go` (`sessionLines`, `swInlineReason`, `swDetailParts`)

**Interfaces:**
- Consumes: Task 1's `swReturnAt`, `swGroupUpcoming`, `DeferEvent`
- Produces:
  - `swTimedRow(sess swSession) (time.Time, bool)`: the time the row shows in its columns. Ok when `sess.FamilyGroup == swGroupUpcoming`, `swReturnAt` is ok, and the session is not working. Working means not sleeping, not usage-limited, `State != ""` and `!isWaiting(State)`.
  - `swReturnClock(at, now time.Time) string`
  - `swCountdown(at, now time.Time) string`
  - `swRowBlocker(sess swSession) string`: `blockerText(swBlocker(sess))`; when `swTimedRow` is ok, the text after the `until <time>` that `untilTextRE` matches, `""` when there is none

- [ ] **Step 1: Write the failing tests.**

`TestReturnClock`, with now = Wed Dec 23 2026 13:20 local:

| at | want |
|---|---|
| today 15:30 | `3:30 PM` |
| today 09:00 (past) | `9:00 AM` |
| Thu Dec 24 09:00 | `Thu 9:00 AM` |
| Tue Dec 29 10:00 | `Tue 10:00 AM` |
| Wed Dec 30 10:00 | `Dec 30 10:00AM` |
| Tue Dec 22 21:00 (past) | `Dec 22 9:00PM` |

Also assert every result is at most 14 cells.

`TestCountdown`: +12m30s `12:30`; +2h10m `2h10m`; +43h `1d19h`; +9d23h `9d23h`; +12d `12d`; now `due`; -8h `due`. Every result fits `swAgeColW`.

`TestRowBlocker`, on upcoming rows with a time event: `until 3:30 PM · portal resize` gives `portal resize`; `until Thu Dec 24 9:00 AM · x` gives `x`; `until 3:30 PM` gives `""`; a limited row gives `usage limit`. The first text on a working session, or with `FamilyGroup` active, gives `⧗ until 3:30 PM · portal resize`.

`TestUpcomingRowView`: render `sessionLines` at width 200 for an idle timed defer, a timed sleeper, a working timed defer and a past-due defer, with ANSI stripped. The idle row has `3:30 PM`, its countdown and `portal resize`, and neither `Idle` nor `until`. The sleeper has its time and `SLEEP`, not `asleep`. The working row has its state and `until 3:30 PM`. The past-due row has `due`. In all four the context column starts at the same cell as on an active row.

`TestUpcomingRowCount`: for each of those rows, with and without a reason, in full and compact mode, `sessionRows` matches `len(sessionLines(...))`.

- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'ReturnClock|Countdown|RowBlocker|UpcomingRow'`. Expected: build failure.

- [ ] **Step 3: Implement.**
  - `swReturnClock`: same day is the clock; a future time before the start of the day seven days on is weekday plus clock; anything else is `Jan 2 3:04PM`.
  - `swCountdown`: `due` once now reaches it; `formatDuration` under 24h; `XdYh` under 10 days; else `Xd`.
  - `sessionLines`: when `swTimedRow` is ok, the state cell is `emojiCell("") + " " + swReturnClock` in `swDeferStyle` and the age cell is `swCountdown`.
  - `swInlineReason` and `swDetailParts` take their text from `swRowBlocker`.

- [ ] **Step 4: Run** `go test ./cmd/ondeck-head`. Expected: PASS.

- [ ] **Step 5: Commit** `feat(lobby): show the return time and countdown on upcoming rows`

### Task 3: Web pages and README

**Files:**
- Modify: `webfleet.go`, `webpage.html`, `webremote.go`, `webremote.html`, `README.md` (repo root)
- Test: `webfleet_test.go`, and the existing test file covering `toRemoteSession`

**Interfaces:**
- Consumes: `swTimedRow`, `swReturnAt`, `swReturnClock`, `swGroupUpcoming`
- Produces, on both `webSession` and `remoteSession`: `ReturnsAt int64` (`json:"returns_at,omitempty"`, Unix seconds) and `Returns string` (`json:"returns,omitempty"`, `swReturnClock` text, so both pages show the lobby machine's clock). `webGroupName` returns `"upcoming"`. The countdown is computed in the page, so payloads do not change every second.

- [ ] **Step 1: Write the failing tests.**
  - `TestWebFleetUpcoming`: a timed defer has `"group":"upcoming"`, `returns_at` and `returns`; an untimed one has `"group":"deferred"` and neither field; `Counts.Deferred == 2`.
  - `TestRemoteSessionUpcoming`: a timed idle session in the upcoming group has both fields and a detail blocker without `until`. A working one has neither field and keeps `until` in its detail.
  - `TestRemotePageGroupConstants`: the embedded remote page's `SW_GROUP_CLOSING`, `SW_GROUP_UPCOMING` and `SW_GROUP_DEFERRED` equal the Go constants.

- [ ] **Step 2: Run** `go test ./cmd/ondeck-head -run 'WebFleetUpcoming|RemoteSessionUpcoming|RemotePageGroup'`. Expected: FAIL.

- [ ] **Step 3: Implement the server fields.** `buildWebFleetView` fills them from `swReturnAt` when the row's group is upcoming, using its `now`: that page has no state column in parked sections, so working rows show the time too. `toRemoteSession` fills them from `swTimedRow`.

- [ ] **Step 4: Implement the pages.**
  - `webremote.html`: add the group constant; `swDividerAt` returns `upcoming`, also at row 0; `.sw-divider.upcoming` uses `--sw-defer`; `swRow` draws `returns` in the state cell in `--sw-defer` and a JS `swCountdown` (same rules as Go's) in the age cell. Update every other use of the group constants. Views that draw `defer_reason` stay as they are.
  - `webpage.html`: an `upcoming` container before `deferred`, a `parkedSection` titled `⧗ upcoming` in the deferred colours, and rows showing `returns` with the countdown where deferred rows show age, that column headed `back`. The active filter excludes the new group.

- [ ] **Step 5: Update `README.md`.** In the switchboard section, say what `upcoming` holds and its order, and that a timed session with active family stays with its family. Add one sentence to "Deferring until a time". Leave the screenshots.

- [ ] **Step 6: Run** `go vet ./... && go test ./...`. Expected: PASS.

- [ ] **Step 7: Check both pages in a browser** against a test server with invented sessions (reuse the repo's existing preview or test handler; do not touch the live lobby on port 7474). Expect the section, order, times and countdowns to match the lobby, with no console errors.

- [ ] **Step 8: Commit** `feat(web): show upcoming sessions on the remote and status page`
