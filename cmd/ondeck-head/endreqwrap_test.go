package main

import (
	"reflect"
	"testing"
	"time"
)

// The switcher's wrap request is the first `x`, decided by the head: it arms
// the teardown from idle and is refused, with a verdict, wherever the key
// would do nothing useful or a blind sender could do harm.
func TestHandleEndRequestWrap(t *testing.T) {
	start := time.Unix(1754700000, 0)
	now := start.Add(10 * time.Minute)
	raw := endRequestValue(endVerbWrap, now.Add(-time.Second))
	for _, c := range []struct {
		name      string
		phase     teardownPhase
		state     State
		wantPhase teardownPhase
		refused   bool
	}{
		{"idle arms", teardownIdle, State{Kind: StateIdle}, teardownSent, false},
		{"busy arms, as x does", teardownIdle, State{Kind: StateThinking}, teardownSent, false},
		{"already wrapping", teardownSent, State{Kind: StateThinking}, teardownSent, true},
		{"ready is not re-armed", teardownReady, State{Kind: StateIdle}, teardownReady, true},
		{"starting refused", teardownIdle, State{Kind: StateWaiting}, teardownIdle, true},
		{"blocked refused", teardownIdle, State{Kind: StateBlocked, ToolName: "account"}, teardownIdle, true},
	} {
		m := teardownTestModel()
		m.startedAt = start
		m.teardown, m.state = c.phase, c.state
		// The returned cmds type into a pane on the suite's tmux server; they
		// are not run.
		got, cmd := m.handleEndRequest(raw, now)
		if got.teardown != c.wantPhase {
			t.Errorf("%s: phase %v, want %v", c.name, got.teardown, c.wantPhase)
		}
		if cmd == nil {
			t.Errorf("%s: the request must be consumed", c.name)
		}
		if refused := len(got.endResults) > 0; refused != c.refused {
			t.Errorf("%s: refused %v, want %v", c.name, refused, c.refused)
		}
		if got.endRequestSeen != raw {
			t.Errorf("%s: not marked seen", c.name)
		}
	}
}

// wrapclean is wrap held to a clean, pushed tree: the same refusals, the
// strict bar once armed, and from a gate a plain `x` opened outside a worktree
// a watch under that bar instead of a second wrap-up.
func TestHandleEndRequestWrapClean(t *testing.T) {
	start := time.Unix(1754700000, 0)
	now := start.Add(10 * time.Minute)
	at := now.Add(-time.Second)
	const underWay = "a wrap-up is already under way"
	for _, c := range []struct {
		name       string
		phase      teardownPhase
		state      State
		inWorktree bool
		auto       bool
		wantPhase  teardownPhase
		refused    string
	}{
		{"idle arms", teardownIdle, State{Kind: StateIdle}, true, false, teardownSent, ""},
		{"busy arms, as x does", teardownIdle, State{Kind: StateThinking}, true, false, teardownSent, ""},
		{"already wrapping", teardownSent, State{Kind: StateThinking}, false, false, teardownSent, underWay},
		{"direct", teardownDirect, State{Kind: StateIdle}, false, false, teardownDirect, underWay},
		{"exiting", teardownExiting, State{Kind: StateIdle}, false, false, teardownExiting, "already exiting"},
		{"starting", teardownIdle, State{Kind: StateWaiting}, true, false, teardownIdle, "claude is still starting"},
		{"blocked", teardownIdle, State{Kind: StateBlocked, ToolName: blockedAccount}, true, false, teardownIdle, remoteExitAccountNote},
		{"ready, in a worktree", teardownReady, State{Kind: StateIdle}, true, false, teardownReady, underWay},
		{"ready, already strict", teardownReady, State{Kind: StateIdle}, false, true, teardownReady, underWay},
		{"ready but blocked", teardownReady, State{Kind: StateBlocked, ToolName: blockedAccount}, false, false, teardownReady, remoteExitAccountNote},
		{"ready on a plain x", teardownReady, State{Kind: StateIdle}, false, false, teardownSent, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := teardownTestModel()
			m.startedAt = start
			m.teardown, m.state, m.teardownInWorktree, m.teardownAuto = c.phase, c.state, c.inWorktree, c.auto
			got, cmd := m.handleEndRequest(endRequestValue(endVerbWrapClean, at), now)
			if got.teardown != c.wantPhase || cmd == nil {
				t.Errorf("phase %v, cmd %v; want phase %v and the request consumed", got.teardown, cmd != nil, c.wantPhase)
			}
			var want []string
			if c.refused != "" {
				want = []string{endResultValue(at, endVerdictRefused, c.refused)}
			}
			if !reflect.DeepEqual(got.endResults, want) {
				t.Errorf("verdicts %q, want %q", got.endResults, want)
			}
			if wantAuto := c.auto || c.refused == ""; got.teardownAuto != wantAuto {
				t.Errorf("teardownAuto = %v, want %v", got.teardownAuto, wantAuto)
			}
			if c.refused == "" && got.teardownGen == m.teardownGen {
				t.Error("a probe of the earlier arm could still open the gate")
			}
			// Only the plain-x gate counts as submitted: nothing is typed there,
			// while from idle the command is still on its way.
			if c.refused == "" && got.teardownSubmitted != (c.phase == teardownReady) {
				t.Errorf("teardownSubmitted = %v", got.teardownSubmitted)
			}
		})
	}
}

// Going back to watching types nothing: the only command is the unset of the
// request, where an arm from idle also sends the wrap-up.
func TestWrapCleanFromReadyTypesNothing(t *testing.T) {
	start := time.Unix(1754700000, 0)
	now := start.Add(10 * time.Minute)
	raw := endRequestValue(endVerbWrapClean, now)
	m := teardownTestModel()
	m.startedAt, m.teardownInWorktree = start, false
	batched := func(phase teardownPhase) bool {
		m.teardown = phase
		_, cmd := m.handleEndRequest(raw, now)
		// Two commands make a batch, which is a function of its own; one comes
		// back as itself. Neither is run: they call tmux.
		only := endRequestClearCmd(m.selfPane, raw)
		return reflect.ValueOf(cmd).Pointer() != reflect.ValueOf(only).Pointer()
	}
	if batched(teardownReady) {
		t.Error("something besides the unset is sent from an open gate")
	}
	if !batched(teardownIdle) {
		t.Error("nothing besides the unset is sent from idle, so this test shows nothing")
	}
}

// After wrapclean a dirty tree holds the gate shut and only a clean one opens
// it, whichever way it was armed; the chip does not call it the user's own.
func TestWrapCleanStrictBar(t *testing.T) {
	start := time.Unix(1754700000, 0)
	now := start.Add(10 * time.Minute)
	for _, phase := range []teardownPhase{teardownIdle, teardownReady} {
		m := teardownTestModel()
		m.startedAt = start
		m.sessionCwd, m.teardownWorkDir, m.teardownInWorktree = "/tmp/repo", "/tmp/repo", false
		m.teardown = phase
		m, _ = m.handleEndRequest(endRequestValue(endVerbWrapClean, now), now)
		if got, want := m.teardownChipText(now), "⏻ wrapping up…"+teardownEscHint; got != want {
			t.Errorf("from %v: chip %q, want %q", phase, got, want)
		}
		m.teardownSubmitted = true
		probe := func(msg teardownProbeMsg) {
			msg.gen = m.teardownGen
			next, _ := m.Update(msg)
			m = next.(model)
		}
		probe(teardownProbeMsg{}) // the lax bar's probe
		if m.teardown != teardownSent {
			t.Fatalf("from %v: a probe that did not look at the tree opened the gate", phase)
		}
		probe(teardownProbeMsg{checkedClean: true, cleanReason: "dirty tree"})
		if m.teardown != teardownSent || !m.teardownBlocked {
			t.Fatalf("from %v: phase %v blocked %v on a dirty tree", phase, m.teardown, m.teardownBlocked)
		}
		if got, want := m.teardownChipText(now), "⏻ blocked (dirty tree in repo)"+teardownEscHint; got != want {
			t.Errorf("from %v: chip %q, want %q", phase, got, want)
		}
		probe(teardownProbeMsg{checkedClean: true})
		if m.teardown != teardownReady || !m.teardownAuto {
			t.Errorf("from %v: phase %v auto %v on a clean tree", phase, m.teardown, m.teardownAuto)
		}
		// Cancelled, then /done typed by hand: that one is his.
		m = m.abortTeardown("", now)
		m, _ = pollPrompt(m, "/done", now.Add(time.Second))
		if got, want := m.teardownChipText(now), "⏻ watching your wrap-up…"+teardownEscHint; got != want {
			t.Errorf("from %v: chip after a typed wrap-up %q, want %q", phase, got, want)
		}
	}
}

// endclean is end with one more demand: that the open gate was earned by a
// clean tree or by the worktree being gone.
func TestHandleEndRequestEndClean(t *testing.T) {
	start := time.Unix(1754700000, 0)
	now := start.Add(10 * time.Minute)
	const unchecked = "its work was not checked; wrap it up first"
	ask := func(verb endVerb, phase teardownPhase, st State, inWorktree, auto bool) model {
		m := teardownTestModel()
		m.startedAt = start
		m.teardown, m.state, m.teardownInWorktree, m.teardownAuto = phase, st, inWorktree, auto
		got, _ := m.handleEndRequest(endRequestValue(verb, now), now)
		return got
	}
	idle := State{Kind: StateIdle}
	for _, c := range []struct {
		inWorktree, auto, ends bool
	}{{true, false, true}, {false, true, true}, {true, true, true}, {false, false, false}} {
		got := ask(endVerbEndClean, teardownReady, idle, c.inWorktree, c.auto)
		if ended := got.teardown == teardownExiting; ended != c.ends {
			t.Errorf("worktree %v auto %v: phase %v", c.inWorktree, c.auto, got.teardown)
		}
		if c.ends {
			if !got.endRemoteAt.Equal(now) || len(got.endResults) != 0 {
				t.Errorf("commit: at %v, verdicts %q", got.endRemoteAt, got.endResults)
			}
		} else if want := []string{endResultValue(now, endVerdictRefused, unchecked)}; !reflect.DeepEqual(got.endResults, want) {
			t.Errorf("verdicts %q, want %q", got.endResults, want)
		}
	}
	for phase := teardownIdle; phase <= teardownDirect; phase++ {
		for kind := StateIdle; kind <= StateLimited; kind++ {
			st := State{Kind: kind}
			end, clean := ask(endVerbEnd, phase, st, true, false), ask(endVerbEndClean, phase, st, true, false)
			if end.teardown != clean.teardown || !reflect.DeepEqual(end.endResults, clean.endResults) {
				t.Errorf("phase %v state %v: end %v %q, endclean %v %q", phase, kind,
					end.teardown, end.endResults, clean.teardown, clean.endResults)
			}
		}
	}
}
