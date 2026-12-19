# Defer until a time

Date: 2026-12-19

## Intent

Some waits end at a known time. A session should be deferrable until later
today, or until a date and time, and come back by itself on schedule with the
same "continue" nudge a finished blocker or an `@event` gives.

## Goals

- Two separate choices: later today (a time selector) and a date and time.
- On schedule the defer clears and Claude is nudged; a sleeper is woken first.
- The time survives head and lobby restarts, sleep, wake and reboot restore. A
  time that passed while the machine was off releases on the next look.

## Non-goals

- Recurring defers, time zones other than the machine's, a time selector in
  the phone remote (typed `until ...` text works there).

## Approaches

1. **A time is an event whose name is `at:<unix seconds>` (chosen).** The
   event options, the sleep and heartbeat records, wake, restore and the
   grace machine carry it unchanged; only `judgeEvent` learns the clock. `:`
   is not legal in an event name, so no emit can collide with one.
2. **New options and record fields.** Clearer on the wire, but every path that
   copies a defer mark needs a third case.
3. **One timer process that emits an ordinary event.** Needs something
   running, and loses times when it is not.

## Design

- The blocker text is canonical: `until 3:30 PM · <reason>`, with the date when
  it is not today. `deferSubmit` parses it back, so every prompt that edits a
  blocker can set, keep or change the time. Text that is not exactly a time
  stays free text.
- `^T` (later today) and `^D` (date and time) in the blocker and sleep prompts
  open a selector that only rewrites the prompt's input. The switcher popup
  offers both as actions, through the lobby's prompt.
- Agents use `ondeck-head defer --until "<time>" [--reason ...]`.
- Release follows the existing rules: 20-second grace, no nudge mid-turn, over
  a draft, or with `defer.auto_nudge` off.
