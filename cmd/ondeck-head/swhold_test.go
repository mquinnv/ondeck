package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const holdTestClient = "/dev/ttys001"

var holdT0 = time.Unix(1_754_700_000, 500_000_000)

// holdSnap is snapAt read sec seconds after holdT0, with the last key pressed
// at the client keySec seconds after the whole second holdT0 is in.
func holdSnap(at string, sec, keySec int, sessions ...swSession) swSnapshot {
	s := snapAt(at, sessions...)
	s.At = holdT0.Add(time.Duration(sec) * time.Second)
	s.ClientActivity = map[string]time.Time{holdTestClient: time.Unix(holdT0.Unix()+int64(keySec), 0)}
	return s
}

func heldOnA(t *testing.T) conductor {
	t.Helper()
	c := newConductor()
	c.holdOn(holdSnap("switchboard", 0, -60, waiting("a", 100), waiting("b", 200)), holdTestClient, "a", holdT0)
	return c
}

func stateOf(name, state string) swSession {
	return swSession{Name: name, State: state, Since: time.Unix(300, 0)}
}

func TestHoldKeepsClientThroughWork(t *testing.T) {
	c := heldOnA(t)
	// Key at 0 is in the same second as the hold: it may have come before.
	for i, sess := range []swSession{waiting("a", 100), busy("a"), waiting("a", 400), busy("a")} {
		if !c.holds(holdSnap("a", 5+i, 0, sess, waiting("b", 200))) {
			t.Fatalf("snapshot %d (%s): hold ended with no key pressed", i, sess.State)
		}
	}
	// A key pressed while it works hands nothing back.
	if !c.holds(holdSnap("a", 10, 9, busy("a"), waiting("b", 200))) {
		t.Error("a key during work ended the hold")
	}
}

func TestHoldEndsOnHandBackAtKeyboard(t *testing.T) {
	c := heldOnA(t)
	if !c.holds(holdSnap("a", 5, 4, waiting("a", 100), waiting("b", 200))) {
		t.Fatal("a key alone ended the hold")
	}
	s := holdSnap("a", 6, 5, busy("a"), waiting("b", 200))
	if c.holds(s) {
		t.Fatal("handed back at the keyboard: still held")
	}
	if c.phase != swEscorting || c.escortee != "a" || c.hold != (swHold{}) {
		t.Fatalf("phase %v escortee %q hold %+v, want escorting a", c.phase, c.escortee, c.hold)
	}
	if act, ok := c.step(s, s.At); !ok || act != (swAction{Client: holdTestClient, Target: "b"}) {
		t.Errorf("step = %+v %v, want the client moved to b", act, ok)
	}
}

// Only work is a hand-back. These states are neither waiting nor working, and
// the waiting seen before them still pairs with the work after them.
func TestHoldIgnoresStatesThatAreNotWork(t *testing.T) {
	for _, state := range []string{"Starting", "Unsure:1", "Limited:1795198200", "Error", ""} {
		c := heldOnA(t)
		if !c.holds(holdSnap("a", 5, 4, stateOf("a", state))) {
			t.Errorf("%q ended the hold", state)
		}
		if c.holds(holdSnap("a", 6, 4, busy("a"))) {
			t.Errorf("work after %q did not end the hold", state)
		}
	}
}

func TestHoldEndsWhenClientMovesAway(t *testing.T) {
	for at, want := range map[string]swPhase{"b": swPaused, "switchboard": swParked} {
		c := heldOnA(t)
		c.holds(holdSnap("a", 5, 0, waiting("a", 100), waiting("b", 200)))
		s := holdSnap(at, 6, 0, waiting("a", 100), waiting("b", 200))
		if c.holds(s) {
			t.Fatalf("moved to %s: still held", at)
		}
		if act, ok := c.step(s, s.At); ok || c.phase != want {
			t.Errorf("moved to %s: act %+v phase %v, want %v and no move", at, act, c.phase, want)
		}
		if _, ok := c.snoozed["a"]; !ok {
			t.Errorf("moved to %s: a not snoozed, so the lobby would bounce him back", at)
		}
	}
}

// The switch takes a moment to show: for 3 seconds a listing with the client
// still elsewhere is not him walking away.
func TestHoldAllowsForTheSwitch(t *testing.T) {
	c := heldOnA(t)
	for _, sec := range []int{-1, 0, 2} {
		if !c.holds(holdSnap("switchboard", sec, 0, waiting("a", 100))) {
			t.Fatalf("ended %ds after it began", sec)
		}
	}
	if c.holds(holdSnap("switchboard", 3, 0, waiting("a", 100))) {
		t.Error("still held after 3 seconds with the client elsewhere")
	}
}

func TestHoldEndsWhenSessionOrClientGone(t *testing.T) {
	c := heldOnA(t)
	if c.holds(holdSnap("b", 1, 0, waiting("b", 200))) {
		t.Error("session gone: still held")
	}
	c = heldOnA(t)
	asleep := waiting("a", 100)
	asleep.Sleeping = true
	if c.holds(holdSnap("b", 1, 0, asleep)) {
		t.Error("session asleep: still held")
	}
	c = heldOnA(t)
	s := holdSnap("a", 1, 0, waiting("a", 100))
	s.Clients = map[string]string{"/dev/ttys009": "b"}
	if c.holds(s) {
		t.Error("client gone: still held")
	}
	// A dead head takes the session out of Sessions, not off the screen.
	c = heldOnA(t)
	s = holdSnap("a", 9, 0, waiting("b", 200))
	s.Headless = []string{"a"}
	if !c.holds(s) {
		t.Error("head died: hold ended")
	}
}

func TestReleaseHoldLeavesAnEscort(t *testing.T) {
	c := heldOnA(t)
	c.releaseHold()
	if c.hold != (swHold{}) || c.phase != swEscorting || c.escortee != "a" {
		t.Fatalf("%+v", c)
	}
	s := holdSnap("a", 5, 0, waiting("a", 100), waiting("b", 200))
	if act, ok := c.step(s, s.At); ok {
		t.Errorf("moved %+v off a session that still waits", act)
	}
}

// Released while the session works: an escort whose session is busy is over,
// so the next poll moves him to whoever waits, or to the lobby.
func TestReleaseHoldWhileWorking(t *testing.T) {
	for want, others := range map[string][]swSession{"b": {waiting("b", 200)}, "switchboard": {busy("b")}} {
		c := heldOnA(t)
		s := holdSnap("a", 5, 0, append(others, busy("a"))...)
		if !c.holds(s) {
			t.Fatal("not held")
		}
		c.releaseHold()
		if act, ok := c.step(s, s.At); !ok || act != (swAction{Client: holdTestClient, Target: want}) {
			t.Errorf("step = %+v %v, want a move to %s", act, ok, want)
		}
	}
}

// Another terminal took over the conductor (he typed in the lobby there): it
// is conducted, and the held one is still not touched.
func TestHoldDoesNotStopAnotherTerminal(t *testing.T) {
	c := heldOnA(t)
	c.client, c.phase, c.escortee = "/dev/ttys002", swParked, ""
	s := holdSnap("a", 5, 0, waiting("a", 100), waiting("b", 50))
	s.Clients["/dev/ttys002"] = "switchboard"
	if c.holds(s) {
		t.Fatal("the other terminal is held")
	}
	if act, ok := c.step(s, s.At); !ok || act != (swAction{Client: "/dev/ttys002", Target: "b"}) {
		t.Errorf("step = %+v %v", act, ok)
	}
	if c.hold.session != "a" {
		t.Error("the hold was dropped")
	}
	// It closes: the conductor must not take the held one as its own.
	delete(s.Clients, "/dev/ttys002")
	if !c.holds(s) || c.client != holdTestClient {
		t.Errorf("client %q not held", c.client)
	}
}

func TestNextEndsHold(t *testing.T) {
	c := heldOnA(t)
	s := holdSnap("a", 5, 4, waiting("a", 100), waiting("b", 200))
	if act, ok := c.next(s, holdTestClient, s.At); !ok || act.Target != "b" || c.hold != (swHold{}) {
		t.Errorf("act %+v %v hold %+v", act, ok, c.hold)
	}
}

func TestHoldSurvivesHandoff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "handoff.json")
	c := heldOnA(t)
	if err := writeConductHandoff(path, c, false, holdT0); err != nil {
		t.Fatal(err)
	}
	got, _, ok := readConductHandoff(path, holdT0.Add(time.Second))
	want := c.hold
	want.since = time.Unix(holdT0.Unix(), 0)
	if !ok || got.hold.client != want.client || got.hold.session != want.session || !got.hold.waiting || !got.hold.since.Equal(want.since) {
		t.Fatalf("ok %v hold %+v, want %+v", ok, got.hold, want)
	}
	if !got.holds(holdSnap("a", 5, 0, busy("a"))) {
		t.Error("the restored hold did not hold")
	}

	if err := os.WriteFile(path, []byte(`{"at":1754700000,"phase":0,"client":"c","snoozed":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, ok = readConductHandoff(path, holdT0)
	if !ok || got.hold != (swHold{}) {
		t.Errorf("old file: ok %v hold %+v, want no hold", ok, got.hold)
	}
}

func TestStatusLineShowsHold(t *testing.T) {
	c := heldOnA(t)
	s := holdSnap("a", 5, 0, waiting("a", 100), waiting("b", 200))
	if got := c.statusLine(s, s.At); !strings.Contains(got, "held by voice on a") || !strings.Contains(got, "2 waiting") {
		t.Errorf("%q", got)
	}
}

func TestSnapshotClientActivity(t *testing.T) {
	s := buildSwSnapshot("", "", "c1\ta\tb\t1754700000\nc2\ta\t\t\nc3\ta\tb\nc4\ta\n", "%9")
	if len(s.Clients) != 4 || s.ClientLast["c1"] != "b" || s.ClientLast["c3"] != "b" {
		t.Errorf("clients %v last %v", s.Clients, s.ClientLast)
	}
	if len(s.ClientActivity) != 1 || !s.ClientActivity["c1"].Equal(time.Unix(1754700000, 0)) {
		t.Errorf("activity %v", s.ClientActivity)
	}
	if !strings.HasSuffix(swClientListFormat, "\t#{client_activity}") {
		t.Errorf("format %q", swClientListFormat)
	}
}

// holdPoll feeds the lobby one snapshot; like swTransferPoll, the commands
// are not run.
func holdPoll(m swModel, s swSnapshot) swModel {
	next, _ := m.Update(swSnapshotMsg{at: s.At, snap: s})
	return next.(swModel)
}

func TestLobbyPollKeepsHold(t *testing.T) {
	for _, standby := range []bool{false, true} {
		m := swTestModel()
		m.standby = standby
		m.cond = heldOnA(t)
		m = holdPoll(m, holdSnap("a", 5, 0, waiting("a", 100), waiting("b", 200)))
		m = holdPoll(m, holdSnap("a", 6, 0, busy("a"), waiting("b", 200)))
		if m.cond.hold.session != "a" || m.cond.escortee == "b" {
			t.Fatalf("standby %v: hold %+v escortee %q", standby, m.cond.hold, m.cond.escortee)
		}
		if v := m.View(); !strings.Contains(v, "held by voice on a") {
			t.Errorf("standby %v: status line does not say so:\n%s", standby, v)
		}
		m = holdPoll(m, holdSnap("a", 7, 0, waiting("a", 400), waiting("b", 200)))
		m = holdPoll(m, holdSnap("a", 9, 8, busy("a"), waiting("b", 200)))
		if m.cond.hold != (swHold{}) {
			t.Fatalf("standby %v: hold not ended", standby)
		}
		if standby && (m.cond.phase != swPaused || m.cond.escortee != "") {
			t.Errorf("standby: left phase %v escortee %q", m.cond.phase, m.cond.escortee)
		}
		if !standby && m.cond.escortee != "b" {
			t.Errorf("conducting did not go on: phase %v escortee %q", m.cond.phase, m.cond.escortee)
		}
	}
}
