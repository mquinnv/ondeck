package main

import (
	"slices"
	"time"
)

// A hold keeps one terminal on one session, asked for by voice (`voice screen
// NAME`): the conductor does not move it, whatever the session or the rest of
// the fleet does. It sits on top of an escort to that session, so when the
// hold ends, conducting goes on as if the conductor had brought him there.

// swHold is the terminal held, the session it is held on, and when that
// began. waiting is whether the session was waiting when last seen in a state
// that says; its change to working is what can be a hand-back.
type swHold struct {
	client, session string
	since           time.Time
	waiting         bool
}

// holdSettle is how long a hold allows for its own switch to show. A listing
// read before the switch still has the client where it was, which would
// otherwise look like him walking away.
const holdSettle = 3 * time.Second

// holdOn holds client on session from now, replacing any other hold. The
// caller switches the client there.
func (c *conductor) holdOn(s swSnapshot, client, session string, now time.Time) {
	sess, _ := s.session(session)
	c.hold = swHold{client: client, session: session, since: now, waiting: isWaiting(sess.State)}
	c.client = client
	c.escortHeld()
}

// escortHeld is the escort a hold sits on.
func (c *conductor) escortHeld() {
	c.phase, c.escortee = swEscorting, c.hold.session
	c.clearPaused()
}

// releaseHold ends the hold, if there is one. The conductor is left escorting
// the session, unless it drives another terminal by now.
func (c *conductor) releaseHold() {
	if c.hold.client != "" && c.client == c.hold.client {
		c.escortHeld()
	}
	c.hold = swHold{}
}

// standDown makes the conductor forget what it was doing, without snoozing
// the session it was escorting to.
func (c *conductor) standDown() {
	c.phase, c.escortee = swPaused, ""
	c.clearPaused()
}

// holds updates the hold from a snapshot and reports whether the terminal the
// conductor drives must be left alone. The hold ends when the client or the
// session is gone, when he takes the client elsewhere, or when he hands the
// session back at the keyboard. A session that starts working with no key
// pressed at that terminal (answered by voice, or a background task's
// result) was not handed back by him, and stays held.
func (c *conductor) holds(s swSnapshot) bool {
	h := c.hold
	if h.client == "" {
		return false
	}
	cur, attached := s.Clients[h.client]
	sess, listed := s.session(h.session)
	// A session whose head died is only missing from the fleet's list; it is
	// still there, and on his screen.
	live := listed && !sess.Sleeping || slices.Contains(s.Headless, h.session)
	settling := s.At.Before(h.since.Add(holdSettle))
	if !attached || !live || cur != h.session && !settling {
		c.releaseHold()
		return false
	}
	switch {
	case isWaiting(sess.State):
		c.hold.waiting = true
	case isWorking(sess.State):
		// tmux counts activity in whole seconds, so a key in the second the
		// hold began reads as before it and does not count.
		if h.waiting && cur == h.session && s.ClientActivity[h.client].After(h.since) {
			c.releaseHold()
			return false
		}
		c.hold.waiting = false
	}
	// He took the conductor to another terminal, by using the lobby there.
	// That one is conducted; this one is left alone by not being driven.
	if c.client != h.client {
		if _, ok := s.Clients[c.client]; ok {
			return false
		}
		c.client = h.client
	}
	// Again on every poll: standby and a transfer reset the phase meanwhile.
	c.escortHeld()
	return true
}

// isWorking reports whether a published state means Claude is on a turn. It
// is not the opposite of isWaiting: Starting, Unsure, Limited, Error and an
// unknown state are neither.
func isWorking(state string) bool {
	switch kind, _ := publishedStateKind(state); kind {
	case StateThinking, StateTool, StateBackground, StateCompacting:
		return true
	}
	return false
}
