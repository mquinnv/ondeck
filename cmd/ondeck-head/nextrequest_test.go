package main

import (
	"testing"
	"time"
)

// next skips the session the client is on: snoozed as a walk-away, never
// the destination, and the lobby when no one else waits.
func TestConductorNext(t *testing.T) {
	now := time.Unix(1754700100, 0)
	c := newConductor()
	s := snapAt("a", waiting("a", 1754700000), waiting("b", 1754700010), busy("c"))
	act, ok := c.next(s, "/dev/ttys001", now)
	if !ok || act.Target != "b" || c.phase != swEscorting || c.escortee != "b" {
		t.Fatalf("act %+v ok %v phase %v escortee %q", act, ok, c.phase, c.escortee)
	}
	if !c.isSnoozed(s.Sessions[0], now) {
		t.Error("the session left must be snoozed")
	}
	// Alone in line: the lobby, and the session left stays snoozed.
	c = newConductor()
	s = snapAt("a", waiting("a", 1754700000), busy("c"))
	act, ok = c.next(s, "/dev/ttys001", now)
	if !ok || act.Target != "switchboard" || c.phase != swParked {
		t.Fatalf("alone: act %+v phase %v", act, c.phase)
	}
	if !c.isSnoozed(s.Sessions[0], now) {
		t.Error("alone: a release must not drop the new snooze")
	}
	// Only snoozed others: released, as the lobby's step would.
	c = newConductor()
	s = snapAt("a", waiting("a", 1754700000), waiting("b", 1754700010))
	c.snoozed["b"] = swSnooze{since: s.Sessions[1].Since, at: now}
	act, _ = c.next(s, "/dev/ttys001", now)
	if act.Target != "b" {
		t.Errorf("snoozed other: target %q, want b released", act.Target)
	}
	// An unknown client is no action.
	c = newConductor()
	if _, ok := c.next(s, "/dev/ttys999", now); ok {
		t.Error("unknown client acted")
	}
}
