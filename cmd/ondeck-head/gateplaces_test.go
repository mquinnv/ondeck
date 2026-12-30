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

// Git lists worktrees by their roots, and a session can sit anywhere in one.
func TestGateInASubdirectory(t *testing.T) {
	shut := func(t *testing.T, g *gate, chip string) {
		t.Helper()
		g.settle()
		g.want(teardownSent, chip)
		if got := g.ask(endVerbEndClean); got != "not ready" {
			t.Errorf("endclean: %q", got)
		}
	}
	sub := func(t *testing.T, dir string) string {
		t.Helper()
		sub := filepath.Join(dir, "cmd")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		return sub
	}
	// plain is a worktree with nothing in its path to tell it by.
	plain := func(t *testing.T, main string) string {
		tree := filepath.Join(filepath.Dir(main), "beside")
		runGitTest(t, main, "worktree", "add", "-q", "--track", "-b", "beside", tree, "origin/main")
		return tree
	}
	for _, native := range []bool{true, false} {
		for _, deleted := range []bool{false, true} {
			main, tree := gateRepo(t)
			if !native {
				tree = plain(t, main)
			}
			soil(t, tree)
			dir := sub(t, tree)
			g := newGate(t, main, dir)
			if deleted {
				if err := os.Remove(dir); err != nil {
					t.Fatal(err)
				}
			}
			g.turn(dir, "/done")
			shut(t, g, "worktree still present")
			runGitTest(t, main, "worktree", "remove", "--force", tree)
			g.settle()
			g.want(teardownReady, "press x")
			if got := g.ask(endVerbEndClean); got != "" {
				t.Errorf("native %v, deleted %v: endclean: %q", native, deleted, got)
			}
		}
	}
	t.Run("of the main checkout", func(t *testing.T) {
		main, _ := gateRepo(t)
		dir := sub(t, main)
		g := newGate(t, main, dir)
		g.turn(dir, "/done")
		g.settle()
		g.want(teardownReady, "press x")
		soil(t, dir)
		g.turn(dir, "one more thing")
		shut(t, g, "dirty tree in main")
		g.turn(main, "and in the root")
		shut(t, g, "dirty tree in main")
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		soil(t, main)
		g.turn(dir, "and gone")
		shut(t, g, "dirty tree in main")
	})
	t.Run("through a symlink", func(t *testing.T) {
		main, tree := gateRepo(t)
		soil(t, tree)
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(main, link); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(link, ".claude", "worktrees", "w", "cmd") // not there
		g := newGate(t, main, dir)
		g.turn(dir, "/done")
		shut(t, g, "worktree still present")
		runGitTest(t, main, "worktree", "remove", "--force", tree)
		g.settle()
		g.want(teardownReady, "press x")
	})
}

// Only what is known to have been a worktree can be gone. Anything else that
// git does not list is looked at.
func TestPlaceReasonGoneOnlyForAWorktree(t *testing.T) {
	main, tree := gateRepo(t)
	other, theirs := gateRepo(t)
	soil(t, theirs)
	linkedWorktreeRoots(other, time.Now())
	for dir, want := range map[string]string{
		tree:                               "",
		theirs:                             "dirty tree",
		filepath.Join(main, "never-there"): "probe failed",
		t.TempDir():                        "probe failed",
	} {
		if got := placeReason(dir); got != want {
			t.Errorf("%s: %q, want %q", dir, got, want)
		}
	}
	runGitTest(t, other, "worktree", "remove", "--force", theirs)
	if got := placeReason(theirs); got != "" {
		t.Errorf("another repository's, removed: %q", got)
	}
	soil(t, main)
	sub := filepath.Join(main, "cmd")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := placeReason(sub); got != "dirty tree" {
		t.Errorf("a subdirectory: %q", got)
	}
}

// A session that wandered into another repository and drives a worktree there
// is held to that one as well.
func TestGateChecksAWorktreeOfAnotherRepository(t *testing.T) {
	main, _ := gateRepo(t)
	other, theirs := gateRepo(t)
	soil(t, theirs)
	g := newGate(t, main, other)
	g.run(other, "git -C "+theirs+" status", "git -C "+theirs+" add f", "git -C "+theirs+" diff")
	g.turn(other, "/done")
	g.settle()
	g.want(teardownSent, "dirty tree in w")
}

// The heartbeat goes on naming the directory itself, which can be the one that
// the transcript is filed under.
func TestHeartbeatNamesASubdirectory(t *testing.T) {
	main, tree := gateRepo(t)
	sub := filepath.Join(tree, "cmd")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	g := newGate(t, main, sub)
	g.sessionID = "abc"
	for _, want := range []string{sub, tree} {
		dir := t.TempDir()
		g.heartbeatCmd(dir, time.Now())()
		if recs := readSessionRecords(dir); len(recs) != 1 || recs[0].Rec.WorkDir != want || len(recs[0].Rec.WorkAlso) != 0 {
			t.Errorf("want %s: %+v", want, recs)
		}
		os.Remove(sub)
	}
}

// A worktree that the session left before its wrap-up still has its work in it.
func TestGateChecksAWorktreeItLeft(t *testing.T) {
	main, tree := gateRepo(t)
	second := gateTree(t, main, "v")
	_, theirs := gateRepo(t)
	soil(t, tree)
	soil(t, theirs)
	g := newGate(t, main, main)
	// In and out again between two polls, and only looked at elsewhere.
	g.poll(Event{Type: "assistant", UserText: "Edited.", Cwd: tree}, Event{Type: "assistant", UserText: "Looked.", Cwd: theirs}, Event{Type: "assistant", UserText: "Back.", Cwd: main})
	g.turn(second, "now here")
	g.turn(main, "/done")
	g.settle()
	g.want(teardownSent, "dirty tree in w")
	runGitTest(t, main, "worktree", "remove", "--force", tree)
	g.settle()
	g.want(teardownReady, "press x")
	soil(t, second)
	g.settle()
	g.want(teardownSent, "dirty tree in v")

	// A cleared conversation leaves it behind just the same.
	g.switchSession(filepath.Join(t.TempDir(), "next.jsonl"), g.now)
	g.turn(main, "/done")
	g.settle()
	g.want(teardownSent, "dirty tree in v")
}

// The list of them is bounded. What is dropped from it can't be vouched for.
func TestWorktreesSeenAreBounded(t *testing.T) {
	main, _ := gateRepo(t)
	g := newGate(t, main, main)
	note := func(dirs ...string) {
		var events []Event
		for _, d := range dirs {
			events = append(events, Event{Type: "assistant", Cwd: d})
		}
		g.noteWorktrees(events)
	}
	var gone, here []string
	for i := range worktreesSeenMax + 1 {
		gone = append(gone, filepath.Join(main, ".claude", "worktrees", "gone"+string(rune('a'+i))))
	}
	note(gone...)
	if len(g.worktreesSeen) != 0 || g.worktreesDropped {
		t.Errorf("gone ones: %d, dropped %v", len(g.worktreesSeen), g.worktreesDropped)
	}
	for i := range worktreesSeenMax + 1 {
		d := filepath.Join(main, ".claude", "worktrees", "here"+string(rune('a'+i)))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		here = append(here, d)
	}
	note(here[:worktreesSeenMax]...)
	if err := os.Remove(here[3]); err != nil {
		t.Fatal(err)
	}
	note(here[worktreesSeenMax])
	if len(g.worktreesSeen) != worktreesSeenMax || g.worktreesDropped {
		t.Errorf("one was gone: %d, dropped %v", len(g.worktreesSeen), g.worktreesDropped)
	}
	if err := os.Mkdir(here[3], 0o755); err != nil {
		t.Fatal(err)
	}
	note(here[3])
	if len(g.worktreesSeen) != worktreesSeenMax || !g.worktreesDropped {
		t.Errorf("one too many: %d, dropped %v", len(g.worktreesSeen), g.worktreesDropped)
	}
	if g.captureTeardownTarget(); !g.teardownGuess {
		t.Error("vouches for all of them")
	}
}

// A turn that a notification starts right after the wrap-up's, before the head
// has seen that one end, is new work as well.
func TestNotificationRightAfterTheWrapUp(t *testing.T) {
	main, tree := gateRepo(t)
	g := newGate(t, main, tree)
	g.say(tree, "/done")
	runGitTest(t, main, "worktree", "remove", tree)
	soil(t, main)
	g.poll(Event{Type: "assistant", UserText: "Done.", Cwd: main},
		Event{Type: "user", UserText: "<task-notification>\n<task-id>b1</task-id>\n<status>completed</status>\n</task-notification>", Cwd: main},
		Event{Type: "assistant", Cwd: main, ToolUses: []ToolUse{{ID: "e", Name: "Bash", Input: map[string]any{"command": "make"}}}})
	g.poll(Event{Type: "user", Cwd: main, ToolResults: []ToolResult{{ToolUseID: "e"}}})
	g.rest(main)
	g.settle()
	g.want(teardownSent, "dirty tree in main")
}
