package main

import "time"

// Upcoming: the deferred sessions that come back at a known time are listed
// under their own divider, soonest first, so the lobby shows what is coming
// back and when.
// Design: docs/superpowers/specs/2026-12-23-upcoming-section-design.md.

// swReturnAt is when a deferred session comes back, in local time, and
// whether that is known. It reads the event the defer waits on, then the
// published limit reset, and never the blocker text: the text can omit the
// date, so a time that had passed would read as tomorrow's. A closing session
// is not coming back, so it has no time (swGroupOf).
func swReturnAt(sess swSession) (time.Time, bool) {
	if swGroupOf(sess) != swGroupDeferred {
		return time.Time{}, false
	}
	// A session that is in the group only for its usage limit is not deferred,
	// and an event left over from an earlier defer says nothing about it.
	if sess.Deferred {
		if at, ok := untilEventTime(sess.DeferEvent); ok {
			return at, true
		}
	}
	if resets, ok := publishedLimit(sess.State); ok && !resets.IsZero() {
		return resets, true
	}
	return time.Time{}, false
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
