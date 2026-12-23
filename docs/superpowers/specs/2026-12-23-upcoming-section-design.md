# Upcoming section in the lobby

Date: 2026-12-23

## Intent

Sessions that come back on a schedule are scattered among the deferred rows, in
tmux's session order. Group them together, soonest first, so the lobby shows
what is coming back and when.

## Goals

- An `upcoming` section between `closing` and `deferred` holds every session
  with a known return time: timed defers, timed sleepers, and usage-limited
  sessions with a known reset.
- Soonest first, with the time and a countdown on each row.
- The same section on the phone/desktop remote and the web status page.

## Non-goals

- A separate panel, agenda dialog, or new keys.
- Calendar or cron events, recurring defers, or any change to when a defer
  releases.

## Approaches

1. **A section of the existing list (chosen).** One divider line, nothing
   listed twice, and every row key works. A timed session whose family has
   active work stays with that family and is not in the section.
2. **A separate panel.** Complete, but repeats rows and takes height from the
   list, so the preview box closes sooner.
3. **An agenda dialog on a key.** Complete and free of space, but only seen
   when asked for.

## Design

    ─ upcoming ───────────────────────────────────────────────────────────
      acme-api   portal resize work     3:30 PM      2h10m  38% opus 5  SLEEP portal resize
      infra      PM deploy              9:00 PM      7h40m  22% opus 5  DEFER PM deploy
      docs-site  v2 client quickstart   Thu 9:00 AM  1d19h  54% sonnet  LIMIT usage limit
    ─ deferred ───────────────────────────────────────────────────────────

- **Membership.** New group, ordered active < closing < upcoming < deferred.
  The existing family rule applies: a family sits in the lowest group of any
  member. A wholly parked family with one timed member is in `upcoming`.
- **Order.** By the earliest time in the family; ties keep today's order.
- **Where the time comes from.** The defer's stored event (`at:<unix>`), or the
  published limit reset. Never the blocker text: it can omit the date, so
  "3:30 PM" would read as tomorrow's once passed. The snapshot and the sleeper
  rows gain the event for this. Free-text blockers stay in `deferred`.
- **Row.** Columns stay on the lobby's grid. In this section a timed row shows
  its return time in the state column and the countdown in the age column,
  in place of `Idle 9:01` / `asleep 3h10m`. A session that is still working
  keeps its state, and its time stays in the blocker. The blocker drops its
  `until <time> ·` where the columns already say it. Untimed family members
  draw as they do now.
- **Date form.** Clock only today, weekday within a week, else month and day,
  fitted to the 14-cell column.
- **Due.** A time that has passed reads `due` until the release clears it
  (20-second grace, or longer when something holds it).
- **Empty.** No timed sessions, no section.
- **Web.** Both pages take the group and the time from the server and match the
  lobby. The status line's `N deferred` count still includes these rows.

## Left to the builder

Field names, exact date abbreviations, and test layout. README's lobby and
"Deferring until a time" sections get a short update.
