package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// gateRepo is a clean, pushed main checkout with a linked worktree, clean and
// pushed as well.
func gateRepo(t *testing.T) (main, tree string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	origin := filepath.Join(root, "origin")
	main = filepath.Join(root, "main")
	if err := os.Mkdir(origin, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, origin, "init", "-q", "-b", "main")
	runGitTest(t, origin, "commit", "-q", "--allow-empty", "-m", "c")
	runGitTest(t, "", "clone", "-q", origin, main)
	// Git shows .claude in the main checkout as untracked.
	if err := os.WriteFile(filepath.Join(main, ".git", "info", "exclude"), []byte(".claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return main, gateTree(t, main, "w")
}

func gateTree(t *testing.T, main, name string) string {
	t.Helper()
	tree := filepath.Join(main, ".claude", "worktrees", name)
	runGitTest(t, main, "worktree", "add", "-q", "--track", "-b", name, tree, "origin/main")
	return tree
}

func soil(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// gate drives the real gate of one session: what it writes comes in as polls,
// and its ready probes run git.
type gate struct {
	model
	t   *testing.T
	now time.Time
}

func newGate(t *testing.T, main, cwd string) *gate {
	webTmux(t) // no command here may reach a real one
	g := &gate{t: t, now: time.Now(), model: model{selfPane: "%1", workDir: main, mainCheckout: main, teardownCmdText: "/done",
		startedAt: time.Now().Add(-time.Hour)}}
	g.turn(cwd, "start the work")
	return g
}

func (g *gate) poll(events ...Event) {
	g.t.Helper()
	g.now = g.now.Add(time.Second)
	for i := range events {
		events[i].Timestamp = g.now.Format(time.RFC3339)
	}
	g.model = step(g.model, dataMsg{time: g.now, rateLimitErr: os.ErrNotExist, newEvents: events})
}

func (g *gate) say(cwd, text string) {
	g.t.Helper()
	g.poll(Event{Type: "user", UserText: text, Cwd: cwd})
}

func (g *gate) rest(cwd string) {
	g.t.Helper()
	g.poll(Event{Type: "assistant", UserText: "Done.", Cwd: cwd})
}

// turn is a prompt and its whole answer.
func (g *gate) turn(cwd, text string) { g.t.Helper(); g.say(cwd, text); g.rest(cwd) }

func (g *gate) run(dir string, commands ...string) {
	g.t.Helper()
	for _, c := range commands {
		g.poll(Event{Type: "assistant", Cwd: dir, ToolUses: []ToolUse{{ID: c, Name: "Bash", Input: map[string]any{"command": c}}}},
			Event{Type: "user", Cwd: dir, ToolResults: []ToolResult{{ToolUseID: c}}})
	}
}

// settle ticks past every interval between probes, and runs those the ticks
// asked for.
func (g *gate) settle() {
	g.t.Helper()
	for range 2 {
		g.now = g.now.Add(teardownBlockedProbeInterval + time.Second)
		g.teardownProbing = false
		if g.model = step(g.model, tickMsg(g.now)); g.teardownProbing {
			g.feed(g.readyProbeCmd())
		}
	}
}

// feed runs cmd and gives the head what its probes found.
func (g *gate) feed(cmd tea.Cmd) {
	for _, msg := range runBatch(cmd) {
		switch msg.(type) {
		case teardownProbeMsg, endCleanProbeMsg:
			g.model = step(g.model, msg)
		}
	}
}

func (g *gate) want(phase teardownPhase, chip string) {
	g.t.Helper()
	if text := g.teardownChipText(g.now); g.teardown != phase || !strings.Contains(text, chip) {
		g.t.Fatalf("phase %v, chip %q; want %v, %q", g.teardown, text, phase, chip)
	}
}

// ask sends the head a request and returns the verdict it gave, "" for none.
func (g *gate) ask(verb endVerb) string {
	g.t.Helper()
	g.endResults = nil
	m, cmd := g.handleEndRequest(endRequestValue(verb, g.now), g.now)
	g.model = m
	if g.teardown != teardownExiting { // else it is the /exit
		g.feed(cmd)
	}
	if len(g.endResults) == 0 {
		return ""
	}
	_, _, reason, _ := parseEndResult(g.endResults[0])
	return reason
}

// Work done in the main checkout after /done removed the worktree is not
// covered by the worktree being gone.
func TestReopenedGateChecksWhereTheSessionIsNow(t *testing.T) {
	main, tree := gateRepo(t)
	g := newGate(t, main, tree)
	soil(t, main) // a stray file, from before
	g.say(tree, "/done")
	runGitTest(t, main, "worktree", "remove", tree)
	g.rest(main)
	g.settle()
	g.want(teardownReady, "press x")

	g.turn(main, "one more thing")
	g.settle()
	g.want(teardownSent, "dirty tree in main")
	if got := g.ask(endVerbEndClean); got != "not ready" {
		t.Errorf("endclean: %q", got)
	}
	if err := os.Remove(filepath.Join(main, "f")); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, main, "commit", "-q", "--allow-empty", "-m", "local")
	g.settle()
	g.want(teardownSent, "unpushed in main")
	runGitTest(t, main, "push", "-q", "origin", "HEAD:refs/heads/other")
	runGitTest(t, main, "reset", "-q", "--hard", "origin/main")
	g.settle()
	g.want(teardownReady, "press x")

	// A plain x at the desk goes on opening on the worktree alone, but that
	// is not enough for voice.
	soil(t, main)
	g.teardownAuto = false
	g.turn(main, "and another")
	g.settle()
	g.want(teardownReady, "press x")
	if got := g.ask(endVerbEndClean); !strings.Contains(got, "not checked") && !strings.Contains(got, "dirty tree") {
		t.Errorf("endclean on a plain x: %q", got)
	}
}

// The session's directory is only seen to change once its next command has run.
func TestReopenedGateFollowsTheSession(t *testing.T) {
	main, tree := gateRepo(t)
	g := newGate(t, main, tree)
	g.say(tree, "/done")
	runGitTest(t, main, "worktree", "remove", tree)
	g.rest(tree)
	g.settle()
	g.want(teardownReady, "press x")
	soil(t, main)
	g.say(tree, "one more thing")
	g.rest(main)
	g.settle()
	g.want(teardownSent, "dirty tree in main")
}

// A session that enters a worktree during or after its wrap-up is not judged by
// the main checkout it left.
func TestGateFollowsTheSessionIntoAWorktree(t *testing.T) {
	for _, during := range []bool{false, true} {
		main, tree := gateRepo(t)
		soil(t, tree)
		g := newGate(t, main, main)
		if during {
			g.say(main, "/done")
		} else {
			g.turn(main, "/done")
			g.settle()
			g.want(teardownReady, "press x")
			g.say(main, "one more thing")
		}
		g.rest(tree)
		g.settle()
		g.want(teardownSent, "dirty tree in w")
		runGitTest(t, main, "worktree", "remove", "--force", tree)
		g.settle()
		g.want(teardownReady, "press x")
	}
}

// A probe that was out when the session went to one more place says nothing of
// that place.
func TestProbeFromBeforeANewPlace(t *testing.T) {
	main, tree := gateRepo(t)
	soil(t, tree)
	g := newGate(t, main, main)
	g.turn(main, "/done")
	early := g.readyProbeCmd()
	g.rest(tree)
	g.feed(early)
	g.want(teardownSent, "")
	g.settle()
	g.want(teardownSent, "dirty tree in w")
}

// Nothing the session does while the gate is open goes unseen, whoever or
// whatever set it off.
func TestReadyGateGoesStale(t *testing.T) {
	open := func(t *testing.T) (*gate, string) {
		main, _ := gateRepo(t)
		g := newGate(t, main, main)
		g.turn(main, "/done")
		g.settle()
		g.want(teardownReady, "press x")
		return g, main
	}
	t.Run("a turn no prompt started", func(t *testing.T) {
		g, main := open(t)
		g.poll(Event{Type: "assistant", Cwd: main, ToolUses: []ToolUse{{ID: "b", Name: "Bash", Input: map[string]any{"command": "make"}}}})
		g.want(teardownSent, "")
	})
	t.Run("the same prompt again", func(t *testing.T) {
		g, main := open(t)
		g.say(main, "/done")
		g.want(teardownSent, "")
	})
	t.Run("someone else's edit", func(t *testing.T) {
		g, main := open(t)
		soil(t, main)
		g.settle()
		g.want(teardownSent, "dirty tree in main")
	})
	t.Run("an edit just before the end", func(t *testing.T) {
		g, main := open(t)
		soil(t, main)
		if got := g.ask(endVerbEndClean); !strings.Contains(got, "dirty tree in main") {
			t.Errorf("verdict %q", got)
		}
		g.want(teardownSent, "dirty tree in main")
	})
	t.Run("a turn while it is checked", func(t *testing.T) {
		g, main := open(t)
		m, cmd := g.handleEndRequest(endRequestValue(endVerbEndClean, g.now), g.now)
		g.model = m
		g.say(main, "wait")
		g.feed(cmd)
		if g.teardown == teardownExiting || len(g.endResults) != 1 {
			t.Errorf("phase %v, verdicts %q", g.teardown, g.endResults)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		g, _ := open(t)
		if got := g.ask(endVerbEndClean); got != "" || g.teardown != teardownExiting {
			t.Errorf("phase %v, verdict %q", g.teardown, got)
		}
	})
}

// A wrapclean on a finished wrap-up has it looked at again, and types nothing.
func TestWrapCleanLooksAgain(t *testing.T) {
	main, tree := gateRepo(t)
	g := newGate(t, main, tree)
	soil(t, main) // no work of this session's
	g.say(tree, "/done")
	runGitTest(t, main, "worktree", "remove", tree)
	g.rest(main)
	g.settle()
	if got := g.ask(endVerbWrapClean); got != "" {
		t.Fatalf("refused: %q", got)
	}
	g.want(teardownSent, "")
	g.settle()
	g.want(teardownReady, "press x")
	if got := g.ask(endVerbWrap); got != "the wrap-up has already finished" {
		t.Errorf("a plain wrap: %q", got)
	}
}

// A worktree that the session works in from the main checkout, by its path, is
// as much its work as the directory it sits in.
func TestGateChecksAWorktreeDrivenFromMain(t *testing.T) {
	main, tree := gateRepo(t)
	soil(t, tree)
	drive := []string{"git -C " + tree + " status", "git -C " + tree + " add f", "git -C " + tree + " diff"}
	g := newGate(t, main, main)
	g.run(main, drive...)
	g.turn(main, "/done")
	g.settle()
	g.want(teardownSent, "dirty tree in w")

	// Commands enough to forget it by do not make it clean.
	for range worktreeCmdWindow {
		g.run(main, "ls")
	}
	g.rest(main)
	g.settle()
	g.want(teardownSent, "dirty tree in w")
	runGitTest(t, main, "worktree", "remove", "--force", tree)
	g.settle()
	g.want(teardownReady, "press x")
	if got := g.ask(endVerbEndClean); got != "" {
		t.Errorf("verdict %q", got)
	}
}

// The heartbeat names it as well, for the lobby to look at.
func TestHeartbeatNamesAWorktreeDrivenFromMain(t *testing.T) {
	main, tree := gateRepo(t)
	webTmux(t)
	g := newGate(t, main, main)
	g.run(main, "git -C "+tree+" status", "git -C "+tree+" add f", "git -C "+tree+" diff")
	g.sessionID = "abc"
	dir := t.TempDir()
	g.heartbeatCmd(dir, time.Now())()
	recs := readSessionRecords(dir)
	if len(recs) != 1 || recs[0].Rec.WorkDir != main || len(recs[0].Rec.WorkAlso) != 1 || recs[0].Rec.WorkAlso[0] != tree {
		t.Errorf("%+v", recs)
	}
}

// Git failing for a moment does not mean that the session has no worktree.
func TestWorktreeRootsOutliveAGitFailure(t *testing.T) {
	main, _ := gateRepo(t)
	now := time.Now()
	if got := linkedWorktreeRoots(main, now); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if err := os.Rename(filepath.Join(main, ".git"), filepath.Join(main, "git")); err != nil {
		t.Fatal(err)
	}
	if got := linkedWorktreeRoots(main, now.Add(2*worktreeListTTL)); len(got) != 1 {
		t.Errorf("%v", got)
	}
}

// A session off in another repository is judged by its launch directory, which
// is good enough for the key at the desk. Voice can't say that it is clean.
func TestGateElsewhereIsUnchecked(t *testing.T) {
	main, _ := gateRepo(t)
	other, _ := gateRepo(t)
	g := newGate(t, main, other)
	g.turn(other, "/done")
	g.settle()
	g.want(teardownReady, "press x")
	if got := g.ask(endVerbEndClean); !strings.Contains(got, "can't be told") {
		t.Errorf("verdict %q", got)
	}
	if got := closingPublished(g.model); got != closingUnchecked {
		t.Errorf("published %q", got)
	}
}
