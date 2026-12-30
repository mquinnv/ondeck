package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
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
// strict bar once armed, and from an open gate a watch under that bar instead of
// a second wrap-up. A turn in progress would leave the command waiting.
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
		{"busy", teardownIdle, State{Kind: StateThinking}, true, false, teardownIdle, "claude is busy"},
		{"in a tool", teardownIdle, State{Kind: StateTool}, true, false, teardownIdle, "claude is busy"},
		{"already wrapping", teardownSent, State{Kind: StateThinking}, false, false, teardownSent, underWay},
		{"direct", teardownDirect, State{Kind: StateIdle}, false, false, teardownDirect, underWay},
		{"exiting", teardownExiting, State{Kind: StateIdle}, false, false, teardownExiting, "already exiting"},
		{"starting", teardownIdle, State{Kind: StateWaiting}, true, false, teardownIdle, "claude is still starting"},
		{"blocked", teardownIdle, State{Kind: StateBlocked, ToolName: blockedAccount}, true, false, teardownIdle, remoteExitAccountNote},
		{"ready, in a worktree", teardownReady, State{Kind: StateIdle}, true, false, teardownSent, ""},
		{"ready, already strict", teardownReady, State{Kind: StateIdle}, false, true, teardownSent, ""},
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
			// Only an open gate counts as submitted: nothing is typed there,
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

// With no wrap-up command there is nothing to type, and from a gate that a
// plain x opened the command has run: a later abort answers no request then.
func TestWrapCleanWithNothingToType(t *testing.T) {
	start := time.Unix(1754700000, 0)
	now := start.Add(10 * time.Minute)
	raw := endRequestValue(endVerbWrapClean, now)
	for _, c := range []struct {
		name, command string
		phase         teardownPhase
	}{{"no command", "", teardownIdle}, {"an open gate", "/done", teardownReady}} {
		m := teardownTestModel()
		m.startedAt, m.teardownInWorktree = start, false
		m.teardown, m.teardownCmdText = c.phase, c.command
		m, cmd := m.handleEndRequest(raw, now)
		if m.teardown != teardownSent || !m.teardownSubmitted || !m.teardownAuto || !m.wrapCleanAt.IsZero() {
			t.Errorf("%s: phase %v submitted %v auto %v stamp %v", c.name, m.teardown, m.teardownSubmitted, m.teardownAuto, m.wrapCleanAt)
		}
		if reflect.ValueOf(cmd).Pointer() != reflect.ValueOf(endRequestClearCmd(m.selfPane, raw)).Pointer() {
			t.Errorf("%s: something besides the unset is sent", c.name)
		}
		if m = m.abortTeardown("cancelled", now); len(m.endResults) != 0 {
			t.Errorf("%s: published %q", c.name, m.endResults)
		}
	}
}

// The log says that a prompt closed the gate, never what he typed.
func TestReopenGateLogsNoPrompt(t *testing.T) {
	teardownLogf("") // opens the log, if there is one, before it is swapped
	f, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	was := teardownLogFile
	teardownLogFile = f
	t.Cleanup(func() { teardownLogFile = was; f.Close() })
	m := teardownTestModel()
	m.teardown, m.lastTyped = teardownReady, "my sécret plan"
	m.reopenTeardownGate(time.Now())
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if log := string(b); strings.Contains(log, "plan") || !strings.Contains(log, "prompt_len=14 ") {
		t.Errorf("logged %q", log)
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
		m.sessionCwd, m.teardownWorkDir, m.teardownInWorktree = "/gone/repo", "/gone/repo", false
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
		// The probe it waits for finds nothing wrong.
		got, _ = got.endAfterProbe(endCleanProbeMsg{teardownProbeMsg{worktreeGone: true, checkedClean: true, gen: m.teardownGen}, now}, now)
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

// wrapCleanArmed is a head outside a worktree that has just taken a wrapclean
// stamped now, and the commands that came with it.
func wrapCleanArmed(t *testing.T, now time.Time, verb endVerb) (model, tea.Cmd) {
	t.Helper()
	m := teardownTestModel()
	m.paneDir = t.TempDir()
	m.startedAt = now.Add(-time.Minute)
	m.sessionCwd, m.teardownInWorktree = "/gone/repo", false
	m, cmd := m.handleEndRequest(endRequestValue(verb, now), now)
	if m.teardown != teardownSent || m.teardownSubmitted {
		t.Fatalf("phase %v submitted %v, want a wrap-up on its way", m.teardown, m.teardownSubmitted)
	}
	return m, cmd
}

// step is one update without Update's flush, so queued verdicts can be read.
func step(m model, msg tea.Msg) model {
	next, _ := m.update(msg)
	return next.(model)
}

// The head has taken the request by the time its send fails, so the failure
// is published under the request's stamp. Once the command is submitted, or
// for anyone else's wrap-up, an abort is no answer to it.
func TestWrapCleanPublishesFailure(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name   string
		verb   endVerb
		do     func(m model) model
		reason string // "" for no verdict
	}{
		{"send refused", endVerbWrapClean, func(m model) model {
			return step(m, teardownSentMsg{note: "no claude pane", gen: m.teardownGen})
		}, "no claude pane"},
		{"never submitted", endVerbWrapClean, func(m model) model {
			m = step(m, teardownSentMsg{pane: "%2", sent: "/done", gen: m.teardownGen})
			return step(m, tickMsg(time.Now().Add(teardownSubmitTimeout+time.Second)))
		}, "wrap-up didn't submit"},
		{"esc", endVerbWrapClean, func(m model) model {
			return step(m, tea.KeyMsg{Type: tea.KeyEsc})
		}, "cancelled at the status pane"},
		{"esc once submitted", endVerbWrapClean, func(m model) model {
			m.lastTyped = "/done"
			m = step(m, tickMsg(now))
			if !m.teardownSubmitted {
				t.Error("not submitted")
			}
			return step(m, tea.KeyMsg{Type: tea.KeyEsc})
		}, ""},
		{"session rotated", endVerbWrapClean, func(m model) model {
			next := filepath.Join(t.TempDir(), "next.jsonl")
			if err := os.WriteFile(next, []byte("\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m.switchSession(next, now)
			return m
		}, "session rotated"},
		{"a stale answer", endVerbWrapClean, func(m model) model {
			return step(m, teardownSentMsg{note: "no claude pane", gen: m.teardownGen - 1})
		}, ""},
		{"the phone's wrap", endVerbWrap, func(m model) model {
			return step(m, teardownSentMsg{note: "no claude pane", gen: m.teardownGen})
		}, ""},
	} {
		m, _ := wrapCleanArmed(t, now, c.verb)
		m = c.do(m)
		var want []string
		if c.reason != "" {
			want = []string{endResultValue(now, endVerdictFailed, c.reason)}
		}
		if !reflect.DeepEqual(m.endResults, want) {
			t.Errorf("%s: verdicts %q, want %q", c.name, m.endResults, want)
		}
		// Whatever is armed next is not that request's.
		m.endResults = nil
		m = m.abortTeardown("", now)
		m, _ = m.teardownKey()
		if m = m.abortTeardown("no claude pane", now); c.name != "a stale answer" && len(m.endResults) != 0 {
			t.Errorf("%s: a later abort published %q", c.name, m.endResults)
		}
	}
}

// runBatch runs a command and those of a batch, and returns their messages.
func runBatch(cmd tea.Cmd) (out []tea.Msg) {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		return []tea.Msg{msg}
	}
	for _, c := range batch {
		out = append(out, runBatch(c)...)
	}
	return out
}

// Nobody at the desk asked for a wrapclean, so it types only into a prompt it
// can read and finds empty. Every other wrap-up clears the prompt as before.
func TestWrapCleanKeepsADraft(t *testing.T) {
	const draft, unread = "there is unsent text in its prompt", "its prompt couldn't be read"
	normalDraft := strings.Replace(boxScreen("❯\u00a0half a thought"), "-- INSERT --", "", 1)
	for _, c := range []struct {
		name, screen string
		vim          bool
		reason       string // "" when it types
	}{
		{"bare", testCapture(t, "prompt_bare.txt"), false, ""},
		{"placeholder", testCapture(t, "prompt_empty.txt"), false, ""},
		{"suggestion", testCapture(t, "prompt_suggestion.txt"), false, ""},
		{"grey suggestion", testCapture(t, "prompt_suggestion_grey.txt"), false, ""},
		{"draft", testCapture(t, "prompt_draft.txt"), false, draft},
		{"draft like the placeholder", testCapture(t, "prompt_trydraft.txt"), false, draft},
		{"two rows", boxScreen("❯\u00a0one", "  two"), false, draft},
		{"draft in vim normal mode", normalDraft, true, draft},
		{"tall draft", testCapture(t, "prompt_tall_mid.txt"), false, unread},
		{"question", testCapture(t, "prompt_asking.txt"), false, unread},
		{"no box", "$ \n", false, unread},
	} {
		t.Run(c.name, func(t *testing.T) {
			was := remoteExitVimMode
			remoteExitVimMode = func() (bool, bool, error) { return c.vim, false, nil }
			t.Cleanup(func() { remoteExitVimMode = was })
			file := filepath.Join(t.TempDir(), "screen")
			if err := os.WriteFile(file, []byte(c.screen), 0o600); err != nil {
				t.Fatal(err)
			}
			calls := fakeWrapUpTmux(t, file)
			now := time.Now()
			m, cmd := wrapCleanArmed(t, now, endVerbWrapClean)
			for _, msg := range runBatch(cmd) {
				if msg, ok := msg.(teardownSentMsg); ok {
					m = step(m, msg)
				}
			}
			typed := strings.Contains(calls(), "send-keys")
			if c.reason == "" {
				if !typed || m.teardown != teardownSent || len(m.endResults) != 0 {
					t.Errorf("typed %v, phase %v, verdicts %q; want the wrap-up typed", typed, m.teardown, m.endResults)
				}
				return
			}
			want := []string{endResultValue(now, endVerdictFailed, c.reason)}
			if typed || m.teardown != teardownIdle || !reflect.DeepEqual(m.endResults, want) {
				t.Errorf("typed %v, phase %v, verdicts %q; want nothing typed and %q", typed, m.teardown, m.endResults, want)
			}
		})
	}
	t.Run("the phone's wrap", func(t *testing.T) {
		calls := fakeWrapUpTmux(t, "prompt_draft.txt")
		_, cmd := wrapCleanArmed(t, time.Now(), endVerbWrap)
		runBatch(cmd)
		if log := calls(); !strings.Contains(log, "C-u") || !strings.Contains(log, "/done") || strings.Contains(log, "capture-pane -e") {
			t.Errorf("it no longer does as x does:\n%s", log)
		}
	})
}
