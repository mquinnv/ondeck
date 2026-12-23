package main

import (
	"fmt"
	"strings"
	"time"
)

// Upcoming: the deferred sessions that come back at a known time are listed
// under their own divider, soonest first, so the lobby shows what is coming
// back and when.
// Design: docs/superpowers/specs/2026-12-23-upcoming-section-design.md.

// swReturnAt is when a session in the deferred group comes back, in local time,
// and whether that is known. A deferred session has only the time event its
// defer waits on: its usage limit resetting does not release it. One that is
// there only for the limit has the published reset, and an event left over from
// an earlier defer says nothing about it. The blocker text is never read: it
// can omit the date, so a time that had passed would read as tomorrow's. A
// closing session is not coming back, so it has no time (swGroupOf).
func swReturnAt(sess swSession) (time.Time, bool) {
	if swGroupOf(sess) != swGroupDeferred {
		return time.Time{}, false
	}
	if sess.Deferred {
		return untilEventTime(sess.DeferEvent)
	}
	resets, ok := publishedLimit(sess.State)
	return resets, ok && !resets.IsZero()
}

// swListGroup is the group a session is listed in: swGroupOf's, except that a
// deferred one with a return time is upcoming. It is separate because badges
// and counts still call such a session deferred.
func swListGroup(sess swSession) swGroup {
	if _, ok := swReturnAt(sess); ok {
		return swGroupUpcoming
	}
	return swGroupOf(sess)
}

// swTimedRow is the return time a row shows in its own columns, in place of
// how long it has been idle or asleep. Only a row listed in upcoming does: one
// that stayed with an active family draws as before. A session still working
// keeps its state and age, which say more than when its defer releases.
func swTimedRow(sess swSession) (time.Time, bool) {
	if sess.FamilyGroup != swGroupUpcoming {
		return time.Time{}, false
	}
	_, limited := publishedLimit(sess.State)
	if !sess.Sleeping && !limited && sess.State != "" && !isWaiting(sess.State) {
		return time.Time{}, false
	}
	return swReturnAt(sess)
}

// swReturnClock is at as the state column says it, short enough for the column
// beside its emoji cell. A weekday names a day only within the week ahead, so
// anything further off, or already past, carries its date.
func swReturnClock(at, now time.Time) string {
	y, m, d := now.Date()
	switch {
	case sameDay(at, now):
		return at.Format("3:04 PM")
	case at.After(now) && at.Before(time.Date(y, m, d+7, 0, 0, 0, 0, now.Location())):
		return at.Format("Mon 3:04 PM")
	}
	return at.Format("Jan 2 3:04PM")
}

// swCountdown is how far off at is, fitted to the age column: days past a
// day, and "due" once it has passed and the release has not yet cleared it.
func swCountdown(at, now time.Time) string {
	const day = 24 * time.Hour
	switch d := at.Sub(now); {
	case d <= 0:
		return "due"
	case d < day:
		return formatDuration(d)
	case d < 10*day:
		return fmt.Sprintf("%dd%dh", d/day, d%day/time.Hour)
	default:
		return fmt.Sprintf("%dd", d/day)
	}
}

// swRowBlocker is the blocker text a row draws. Where the columns already say
// the time (swTimedRow), the "until <time> ·" that leads the stored text is
// dropped; text that does not lead with one is kept whole.
func swRowBlocker(sess swSession) string {
	if _, ok := swTimedRow(sess); ok {
		reason := sanitizeDeferReason(swBlocker(sess))
		if until := untilTextRE.FindString(reason); until != "" {
			return strings.TrimSpace(strings.TrimPrefix(reason, until))
		}
	}
	return blockerText(swBlocker(sess))
}

// swAttachDeferEvents gives each live session the event its defer waits on,
// which the session listing does not carry, and arranges the families again
// because a time event moves a row. snap is not modified.
func swAttachDeferEvents(snap swSnapshot, defers []liveDefer) swSnapshot {
	events := make(map[string]string, len(defers))
	for _, d := range defers {
		events[d.name] = d.event
	}
	sessions := append([]swSession(nil), snap.Sessions...)
	for i := range sessions {
		sessions[i].DeferEvent = events[sessions[i].Name]
	}
	snap.Sessions = swArrangeFamilies(sessions)
	return snap
}
