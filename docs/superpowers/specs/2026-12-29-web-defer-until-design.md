# Defer and sleep until a date, from the web remote

Date: 2026-12-29. Status: approved by Michael.

## Intent

The web remote can defer and sleep a session, but a time has to be typed as
`until Mon Jan 5 9:00 AM · reason`. Give both a date and time picker, as the
terminal's ^T/^D prompts have. This reverses the picker non-goal of
2026-12-19-defer-until-time-design.md.

## Design

- The Defer, Sleep and Edit blocker sheets (a sleeper's Edit blocker too) get
  an Until row: No time, In 1 hour, Tomorrow 9 AM, Pick…, and the browser's own
  date/time field with how far off the time is. The Undefer sheets do not.
- Editing starts from the time already set, with the reason alone in the text
  field. No time removes it.
- The palette gains "Defer <name> until a date and time…" and "Sleep <name>
  until a date and time…" on awake sessions; they open the sheet on Pick….
- The page sends Unix seconds, so a phone in another time zone sets the moment
  it shows. The server writes it as the usual `until …` text in the Mac's zone.
- A time that has passed, or is more than 300 days off, is refused, and the
  sheet says so and stays open.

## Non-goals

Configured `^` presets on the web; any change to release, nudge, wake, sleep
records or restart; recurring defers.

## Approaches

1. **Send the moment; the server turns it into blocker text (chosen).**
   Everything after the handler is the existing path.
2. **The page writes the `until …` text.** No server change, but wrong when
   the phone's time zone is not the Mac's.
3. **A separate Snooze button.** Duplicates Defer, and leaves Sleep untimed.

## Left to the builder

Styling within the sheet's existing look.
