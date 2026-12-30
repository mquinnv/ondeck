package main

import (
	"encoding/json"
	"errors"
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
		{"with a cry", "Really delete it?! The branch goes too.", true},
		{"with a full stop", "Delete it?. It is merged.", true},
		{"with a comma", "Delete it?, or keep it for now.", true},
		{"trailing off", "Delete it?\u2026 or keep it.", true},
		{"a dash after it", "Delete it?\u2014or keep it.", true},
		{"full width", "\u5220\u9664\u5b83\uff1f\u8bf7\u56de\u7b54\u3002", true},
		{"in an address", "See https://example.com/pr?id=3 for it.", false},
		{"an empty query", "See https://example.com/pr?.x=3 and /a?,b=1 for it.", false},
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
		{closingUnchecked, "Idle", donePlan, "its wrap-up may be asking something, and its work was not checked; show says what"},
		{closingUnchecked, "Idle", "All done.", "its wrap-up ended without a check that its work is safe; wrap it up to check"},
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
		showWrap(hub, endSessWith(func(s *swSession) { s.Closing, s.ClosingUnchecked = parseClosing(c.closing); s.State = c.state }))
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

// What the phone holds for a session goes with it: it is read out, and more of
// it since stops the run.
func TestVoiceWarnsOfWhatThePhoneHolds(t *testing.T) {
	const one, two, message = "A question it asked is set aside on the phone, still open.",
		"2 questions it asked are set aside on the phone, still open.",
		"A message from the phone is still waiting to go to it, and will be lost."
	side := func(questions, messages string) voiceSide {
		return voiceSide{strings.Fields(questions), strings.Fields(messages)}
	}
	for _, args := range [][]string{{"end", "web"}, {"end", "web", "--force"}, {"transfer", "web", "codex"}, {"transfer", "web", "work"}} {
		for _, c := range []struct {
			name      string
			was, then voiceSide
			warn      []string
			changed   bool
		}{
			{"none", side("", ""), side("", ""), nil, false},
			{"both", side("a", "m"), side("a", "m"), []string{one, message}, false},
			{"one more question", side("a", ""), side("a b", ""), []string{one}, true},
			{"another question", side("a", ""), side("b", ""), []string{one}, true},
			{"a message since", side("a b", ""), side("a b", "m"), []string{two}, true},
			{"another message", side("", "m"), side("", "n"), []string{message}, true},
			{"answered since", side("a", ""), side("", ""), []string{one}, false},
			{"one of two answered since", side("a b", "m"), side("b", "m"), []string{two, message}, false},
		} {
			hub, h, e, _, m := manageHub(t)
			showWrap(hub, endSess())
			held := c.was
			hub.sideFn = func(s swSession) voiceSide {
				if s.Name != "web" {
					t.Errorf("asked about %s", s.Name)
				}
				return held
			}
			if args[len(args)-1] == "work" { // the same Claude session goes on there
				c.warn, c.changed = nil, false
			}
			id, lines := proposeID(t, h, args[0], args[1:]...)
			got := slices.DeleteFunc(voiceWarns(lines), func(w string) bool { return w == warnUnchecked })
			if !slices.Equal(got, c.warn) {
				t.Errorf("%q, %s: warned %q, want %q", args, c.name, got, c.warn)
			}
			held = c.then
			_, r := runVoiceID(h, id)
			if acted := len(e.writes)+len(m.got()) > 0; (r.Result == "changed") != c.changed || acted == c.changed {
				t.Errorf("%q, %s: %+v, acted %v", args, c.name, r, acted)
			}
		}
	}
}

func TestSideHeld(t *testing.T) {
	r, _, _, s := sideRemote(t, "Idle", "")
	writeSidePane(t, "sid-1")
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which size?"}, {Question: "Which colour?"}}})
	r.side.wait(*s, "one more thing", nil)
	was := r.side.held(*s)
	if len(was.questions) != 2 || len(was.messages) != 1 {
		t.Errorf("%+v", was)
	}
	r.side.closeQuestion(*s, "Which size?")
	if now := r.side.held(*s); len(now.questions) != 1 || was.news(now) {
		t.Errorf("one answered: %+v, was %+v", now, was)
	}
	r.side.wait(*s, "and another", nil)
	if now := r.side.held(*s); !was.news(now) {
		t.Errorf("one more message: %+v, was %+v", now, was)
	}
	// The same Claude session under its name, as after a transfer to another
	// account.
	moved := *s
	moved.Created++
	if now := r.side.held(moved); len(now.questions) != 1 || len(now.messages) != 2 {
		t.Errorf("transferred: %+v", now)
	}
	other := *s
	other.Created += 2
	writeSidePane(t, "sid-2")
	if now := r.side.held(other); len(now.questions)+len(now.messages) != 0 {
		t.Errorf("a later session of that name: %+v", now)
	}
}

// The voice routes ask the phone remote that runs beside them.
func TestVoiceKnowsThePhone(t *testing.T) {
	var cfg Config
	cfg.Web.Listen, cfg.Web.Control, cfg.Remote.Enabled = "127.0.0.1:0", true, true
	t.Setenv("ONDECK_REMOTE_TOKEN", strings.Repeat("k", 40))
	w, err := startSwitchboardWeb(cfg, func() (string, error) { return "", errors.New("none") }, func() (webAllow, error) { return webAllow{}, nil })
	if err != nil || w == nil {
		t.Fatalf("%v %v", w, err)
	}
	defer w.stop()
	s := swSession{Name: "a", Created: 7}
	w.phone.side.wait(s, "hello", nil)
	if got := w.remote.voiceSide(s).warnings(); len(got) != 1 {
		t.Errorf("%q", got)
	}
}
