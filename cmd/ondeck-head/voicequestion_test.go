package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	warnQuestion    = "Its last message has a question in it, which may still be open."
	warnNoQuestion  = "Whether it is asking something couldn't be checked."
	closingAsks     = "its wrap-up may be asking something; show says what"
	closingReady    = "wrap-up finished, ready to end"
	closingNotClean = "its wrap-up stopped before it was clean; show says why"

	donePlan = "Here is the plan.\n\n```\nDELETE  worktree  web\nDELETE  branch    web\n\nRun it? (yes / pick subset / no)\n```"
)

func TestMayAsk(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       bool
	}{
		{"nothing", "", false},
		{"a report", "All done.", false},
		{"a question", "Shall I delete the branch?", true},
		{"/done's plan", donePlan, true},
		{"after its choices", "Which one?\n\n1. merge\n2. leave it\n3. drop it", true},
		{"a hint after it", "Proceed with the cleanup?\n\nSay yes or no.", true},
		{"square brackets", "Go on? [Y/n]", true},
		{"brackets in a choice", "Delete it? (yes / no (keeps the branch))", true},
		{"a full stop after the choices", "Delete it? (yes / no).", true},
		{"bold", "All pushed.\n\n**Remove the worktree?**", true},
		{"bold, then choices", "**Remove the worktree?** (yes / no)", true},
		{"in brackets", "Done. (Shall I push it?)", true},
		{"quoted", "> Remove it?\n", true},
		{"windows line ends", "Remove it?\r\n\r\n", true},
		{"choices in a sentence", "Run it? Answer yes, pick a subset, or no.", true},
		{"choices with a comma", "Run it? Reply yes, yes plus the ticket, or no.", true},
		{"what he can say", "Shall I run it? You can say yes, pick a subset, or no.", true},
		{"a sentence after its choices", "Run it? (yes / pick subset / no). Say \"Done\" if you want the ticket closed now instead.", true},
		{"seven lines after it", "Run it?" + strings.Repeat("\n\n- a choice", 7), true},
		{"nine lines after it", "Run it?" + strings.Repeat("\n- a choice", 9), true},
		{"ten lines after it", "Run it?" + strings.Repeat("\n- a line", 10), false},
		{"fences are not lines", "Run it?\n```sh" + strings.Repeat("\n- a choice", 9) + "\n```", true},
		{"answered, but near the end", "Was it merged? Yes, on Monday.", true},
		{"after inline code", "Run `git push`?", true},
		{"curly quotes", "It asks \u201cRun it?\u201d now.", true},
		{"in an address", "See https://example.com/pr?id=3 for it.", false},
		{"in inline code", "It now matches `a ? b` and `c?`.", false},
		{"early in a long message", "What was wrong?\n\n" + strings.Repeat("The cache was stale.\n\n", 30) + "It is fixed.", false},
	} {
		if got := mayAsk(c.text); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// says writes the transcript of the session web, working in dir, with text as
// its last message, and points the hub at it.
func (e *endTmux) says(t *testing.T, dir, text string) {
	t.Helper()
	line, err := json.Marshal(map[string]any{"type": "assistant", "timestamp": "2026-12-24T10:00:00Z", "cwd": dir,
		"message": map[string]any{"role": "assistant", "content": []map[string]string{{"type": "text", "text": text}}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.projects, claudeProjectDirName(dir), "abc.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	e.transcript = path
}

func TestVoiceEndWarnsOfAQuestion(t *testing.T) {
	for _, force := range []bool{false, true} {
		args := []string{"web"}
		if force {
			args = append(args, "--force")
		}
		for _, c := range []struct{ name, was, now, warn, want string }{
			{"none", "All done.", "All done.", "", "not confirmed"},
			{"asked", donePlan, donePlan, warnQuestion, "not confirmed"},
			{"asked since", "All done.", donePlan, "", "changed"},
			{"answered since", donePlan, "All done.", warnQuestion, "not confirmed"},
			{"unread", "", "", warnNoQuestion, "not confirmed"},
			{"unread since", "All done.", "", "", "changed"},
			{"asked, unread before", "", donePlan, warnNoQuestion, "changed"},
		} {
			hub, h, e, _ := endHub(t)
			dir := t.TempDir()
			say := func(text string) {
				if e.says(t, dir, text); text == "" {
					e.transcript = ""
				}
			}
			say(c.was)
			id, lines := proposeID(t, h, "end", args...)
			var got []string
			for _, w := range voiceWarns(lines) {
				if w != warnUnchecked {
					got = append(got, w)
				}
			}
			if strings.Join(got, "|") != c.warn {
				t.Errorf("%s, force %v: warned %q, want %q", c.name, force, got, c.warn)
			}
			say(c.now)
			if _, r := runVoiceID(h, id); r.Result != c.want {
				t.Errorf("%s, force %v: %+v, want %s", c.name, force, r, c.want)
			}
			if wrote := len(e.writes) != 0; wrote != (c.want != "changed") {
				t.Errorf("%s, force %v: wrote %q", c.name, force, e.writes)
			}
			hub.releaseAnswer(endSess())
		}
	}
}

func TestVoiceClosingSaysItAsks(t *testing.T) {
	hub, h, e, _ := endHub(t)
	for _, c := range []struct{ closing, state, text, want string }{
		{"ready", "Idle", donePlan, closingAsks},
		{"ready", "Idle", "All done.", closingReady},
		{"ready", "Idle", "", closingReady},
		{"blocked", "Idle", donePlan, closingAsks},
		{"blocked", "Background:1", donePlan, closingAsks},
		{"blocked", "Idle", "It has unpushed commits.", closingNotClean},
		{"blocked", "Idle", "", closingNotClean},
		// Answered, and at work on it: the question is still its last text.
		{"blocked", "Thinking", donePlan, closingNotClean},
		{"ready", "Tool:Bash", donePlan, closingReady},
		{"wrapup", "Thinking", donePlan, "wrapping up"},
		{"exiting", "Idle", donePlan, "ending"},
	} {
		if e.says(t, "/p", c.text); c.text == "" {
			e.transcript = ""
		}
		showWrap(hub, endSessWith(func(s *swSession) { s.Closing, s.State = c.closing, c.state }))
		if v := getVoice(t, h, "/remote/voice/show?session=web"); v.Closing != c.want {
			t.Errorf("show, %s %s %q: %q, want %q", c.closing, c.state, c.text, v.Closing, c.want)
		}
		if c.state == "Idle" {
			if v := getVoice(t, h, "/remote/voice/next"); v.Closing != c.want {
				t.Errorf("next, %s %q: %q, want %q", c.closing, c.text, v.Closing, c.want)
			}
		}
		rec := serve(h, remoteReq("GET", "/remote/fleet", "", remoteTestToken))
		if !strings.Contains(rec.Body.String(), `"closing":"`+c.want+`"`) {
			t.Errorf("list, %s %s %q: %s", c.closing, c.state, c.text, rec.Body)
		}
	}
}

// A list is asked for often, so it opens the transcripts of closing sessions only.
func TestVoiceListReadsOnlyClosingSessions(t *testing.T) {
	hub, h, _, _ := endHub(t)
	var asked []string
	hub.transcriptFn = func(pane string) (string, bool) { asked = append(asked, pane); return "", false }
	showWrap(hub, idle("api", "%1"), endSess(), idle("docs", "%5"))
	serve(h, remoteReq("GET", "/remote/fleet", "", remoteTestToken))
	if !slices.Equal(asked, []string{"%3"}) {
		t.Errorf("looked at %q, want only the closing session's", asked)
	}
}

// Voice says that the start of a long message is missing. The glasses' view of
// the same session has no word of it.
func TestVoiceSaysABodyWasCut(t *testing.T) {
	const line = "CUT the start is missing; read it all with look\n"
	long := "DELETE worktree web\n" + strings.Repeat("and some more text ", 40) + "\nRun it?"
	screen := strings.Repeat("a line on the screen\n", remoteIdleLines)
	for _, c := range []struct {
		name, last, capture string
		cut                 bool
	}{
		{"whole", "Run it?", "", false},
		{"cut", long, "", true},
		{"a short screen", "", screen, false},
		{"the end of a screen", "", "the start\n" + screen, true},
	} {
		f := newFakeRemote()
		f.idlePane(t, "%1", c.last)
		if c.capture != "" {
			f.capture["%1"] = c.capture
		}
		_, h, _ := voiceTestHub(t, []swSession{idle("web", "%1")}, f)
		for _, path := range []string{"/remote/voice/next", "/remote/voice/show?session=web"} {
			out := renderBrief(getVoice(t, h, path))
			if got := strings.Contains(out, "\n"+line); got != c.cut {
				t.Errorf("%s, %s: cut %v, want %v:\n%s", c.name, path, got, c.cut, out)
			}
		}
		if rec := serve(h, remoteReq("GET", "/remote/next", "", remoteTestToken)); strings.Contains(strings.ToLower(rec.Body.String()), `"cut"`) {
			t.Errorf("%s: the glasses' view changed: %s", c.name, rec.Body)
		}
	}
}

// Git answers for whatever checkout it is pointed at, so a worktree session
// must never be judged by the main one.
func TestVoiceEndNeverJudgesTheMainCheckout(t *testing.T) {
	origin, main := t.TempDir(), t.TempDir()
	runGitTest(t, origin, "init", "-q", "-b", "main")
	runGitTest(t, origin, "commit", "-q", "--allow-empty", "-m", "c")
	runGitTest(t, "", "clone", "-q", origin, main)
	tree := filepath.Join(main, ".claude", "worktrees", "w")
	runGitTest(t, main, "worktree", "add", "-q", "--track", "-b", "w", tree, "origin/main")
	if err := os.WriteFile(filepath.Join(tree, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Git shows .claude in the main checkout as untracked.
	if err := os.WriteFile(filepath.Join(main, ".git", "info", "exclude"), []byte(".claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const dirty = "It has uncommitted changes."
	for _, c := range []struct {
		name               string
		workDir, claudeCwd string
		transcript         string // the directory it is filed under, "" for none
		want               []string
	}{
		{"the main checkout, rightly", main, main, main, nil},
		{"the worktree", tree, tree, tree, []string{dirty}},
		{"a directory in the worktree", filepath.Join(tree, "sub"), tree, tree, []string{warnUnchecked}}, // gone
		{"entered the worktree later", tree, main, main, []string{dirty}},
		{"the launch directory for want of a better one", main, main, tree, []string{warnUnchecked}},
		{"an older head", "", main, main, []string{warnUnchecked}},
		{"no transcript", main, main, "", []string{warnUnchecked}},
	} {
		hub, h, e, _ := endHub(t)
		if e.says(t, c.transcript, "All done."); c.transcript == "" {
			// Its last message can't be read then either.
			e.transcript = ""
			c.want = append(c.want, warnNoQuestion)
		}
		if err := writeSessionRecord(heartbeatDirFn(), sessionRecord{SessionName: "web", SessionID: "abc",
			ClaudeCwd: c.claudeCwd, WorkDir: c.workDir, LastSeen: time.Now().Unix()}); err != nil {
			t.Fatal(err)
		}
		showWrap(hub, endSess())
		if _, lines := proposeID(t, h, "end", "web", "--force"); !slices.Equal(voiceWarns(lines), c.want) {
			t.Errorf("%s: %q, want %q", c.name, voiceWarns(lines), c.want)
		}
	}
}

// A head that stops writing may have gone on into a worktree: what its last
// record names is then no word on where the work is.
func TestVoiceEndDoesNotTrustAnOldRecord(t *testing.T) {
	origin, main := t.TempDir(), t.TempDir()
	runGitTest(t, origin, "init", "-q", "-b", "main")
	runGitTest(t, origin, "commit", "-q", "--allow-empty", "-m", "c")
	runGitTest(t, "", "clone", "-q", origin, main)
	tree := filepath.Join(main, ".claude", "worktrees", "w")
	runGitTest(t, main, "worktree", "add", "-q", "--track", "-b", "w", tree, "origin/main")
	if err := os.WriteFile(filepath.Join(tree, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, ".git", "info", "exclude"), []byte(".claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		age  time.Duration
		want []string
	}{
		{"fresh", 0, nil},
		{"two beats missed", 80 * time.Second, nil},
		{"old", 95 * time.Second, []string{warnUnchecked}},
	} {
		hub, h, e, _ := endHub(t)
		e.worksIn(t, main, time.Now().Add(-c.age).Unix())
		showWrap(hub, endSess())
		if _, lines := proposeID(t, h, "end", "web", "--force"); !slices.Equal(voiceWarns(lines), c.want) {
			t.Errorf("%s: %q, want %q", c.name, voiceWarns(lines), c.want)
		}
	}
}
