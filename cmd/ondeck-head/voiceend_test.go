package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	endTarget = "TARGET web (web)"
	endClean  = "END its wrap-up finished clean; this closes the session"
	endForced = "END NOW without a finished wrap-up; this closes the session"
	endBusy   = "END NOW its wrap-up has finished; this closes the session and stops anything it still runs"
	endLax    = "END NOW its wrap-up ended without a check that its work is safe; this closes the session"

	warnUnchecked = "Whether its work is committed and pushed couldn't be checked."
	warnNotReady  = "Its wrap-up has not finished."
	warnDraft     = "It has unsent text in its prompt, which will be lost."
	warnNoPrompt  = "Its prompt couldn't be read, so any unsent text in it will be lost."
)

// endTmux is the session web while something may be ending it: wrapTmux, and
// whether tmux still has the session.
type endTmux struct {
	*wrapTmux
	ft *fakeVoiceTmux
	// there answers has-session on an ID, nil for as ft has it.
	there func(n int) (voiceTmuxOut, error)
	looks int
	// transcript is that of web, "" for none, under projects (says).
	projects, transcript string
}

func (e *endTmux) drop() {
	e.ft.mu.Lock()
	defer e.ft.mu.Unlock()
	e.ft.panes = slices.DeleteFunc(e.ft.panes, func(p voiceTarget) bool { return p.session == "web" })
}

// endHub is wrapHub for a session whose wrap-up has finished.
func endHub(t *testing.T) (*remoteHub, http.Handler, *endTmux, *fakeBox) {
	t.Helper()
	was, poll, hb := voiceEndWait, voiceEndPoll, heartbeatDirFn
	records := t.TempDir()
	voiceEndWait, voiceEndPoll = 60*time.Millisecond, time.Millisecond
	heartbeatDirFn = func() string { return records }
	t.Cleanup(func() { voiceEndWait, voiceEndPoll, heartbeatDirFn = was, poll, hb })
	hub, h, w, b := wrapHub(t)
	e := &endTmux{wrapTmux: w, ft: &fakeVoiceTmux{}, projects: t.TempDir()}
	hub.transcriptFn = func(string) (string, bool) { return e.transcript, e.transcript != "" }
	e.says(t, "/p", "All done.")
	*e.ft = fakeVoiceTmux{panes: append(newFakeVoiceTmux().panes,
		voiceTarget{session: "web", sid: "$3", wid: "@3", winIndex: "0", winName: "main", pane: "%9", pid: "900", program: "ondeck-head"})}
	rest := hub.tmuxFn
	hub.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		if args[0] != "has-session" {
			return rest(ctx, args...)
		}
		if err := ctx.Err(); err != nil {
			return voiceTmuxOut{}, err
		}
		if len(args) > 3 {
			return e.ft.call(ctx, args...)
		}
		if e.looks++; e.there != nil {
			return e.there(e.looks)
		}
		for _, p := range e.ft.panes {
			if p.sid == args[2] {
				return voiceTmuxOut{}, nil
			}
		}
		return voiceTmuxOut{Exit: 1, Err: "can't find session: " + args[2] + "\n"}, nil
	}
	showWrap(hub, endSess())
	return hub, h, e, b
}

func endSess() swSession {
	s := wrapSess()
	s.Closing = "ready"
	return s
}

func endSessWith(f func(*swSession)) swSession {
	s := endSess()
	f(&s)
	return s
}

// proposeRefused is the refusal of a proposal, "" for one that was made.
func proposeRefused(t *testing.T, h http.Handler, kind string, args ...string) string {
	t.Helper()
	rec := postVoice(h, "propose", map[string]any{"kind": kind, "args": args})
	if rec.Code == 200 {
		return ""
	}
	return voiceResultOf(rec.Code, rec.Body.Bytes())
}

func TestVoiceEndRefusals(t *testing.T) {
	hub, h, e, _ := endHub(t)
	state := func(v string) swSession { return endSessWith(func(s *swSession) { s.State = v }) }
	closing := func(v string) swSession { return endSessWith(func(s *swSession) { s.Closing = v }) }
	for _, c := range []struct {
		name          string
		sess          swSession
		clean, forced string
	}{
		{"ready", endSess(), "", ""},
		{"unknown", idle("other", "%2"), "gone", "gone"},
		{"sleeping", endSessWith(func(s *swSession) { s.Sleeping = true }), "asleep", "asleep"},
		{"the conductor", endSessWith(func(s *swSession) { s.VoiceConductor = true }), "desk", "desk"},
		{"codex", endSessWith(func(s *swSession) { s.Codex = true }), "desk", "desk"},
		{"no head", endSessWith(func(s *swSession) { s.HeadPane = "" }), "desk", "desk"},
		{"a head in another session", endSessWith(func(s *swSession) { s.HeadPane = "%2" }), "changed", "changed"},
		{"ready, but unchecked", endSessWith(func(s *swSession) { s.ClosingUnchecked = true }), "not_ready", ""},
		{"nothing closing", closing(""), "not_ready", ""},
		{"wrapping up", closing("wrapup"), "not_ready", ""},
		{"blocked wrap-up", closing("blocked"), "not_ready", ""},
		{"X at the desk", closing("direct"), "not_ready", ""},
		{"exiting", closing("exiting"), "not_ready", "busy"},
		{"thinking", state("Thinking"), "not_ready", "busy"},
		{"a tool", state("Tool:Bash"), "not_ready", "busy"},
		{"starting", state("Starting"), "not_ready", "busy"},
		{"account dialog", state("Blocked:login"), "not_ready", "busy"},
		{"no state", state(""), "not_ready", "busy"},
		{"a state from a newer head", state("Someday"), "not_ready", "busy"},
		{"asking", state("Asking"), "not_ready", ""},
		{"an error", state("Error"), "not_ready", ""},
		{"background tasks", state("Background:2"), "not_ready", ""},
	} {
		showWrap(hub, c.sess)
		if got := proposeRefused(t, h, "end", "web"); got != c.clean {
			t.Errorf("%s: %q, want %q", c.name, got, c.clean)
		}
		if got := proposeRefused(t, h, "end", "web", "--force"); got != c.forced {
			t.Errorf("%s, forced: %q, want %q", c.name, got, c.forced)
		}
	}
	showWrap(hub, endSess())
	for _, args := range [][]string{{}, {""}, {"web", "--now"}, {"web", "--force", "x"}} {
		if got := proposeRefused(t, h, "end", args...); got != "bad request" {
			t.Errorf("%q: %q", args, got)
		}
	}
	e.drop() // before the lobby's list says so
	if got := proposeRefused(t, h, "end", "web"); got != "gone" {
		t.Errorf("tmux has no such session: %q", got)
	}
	hub.tmuxFn = func(context.Context, ...string) (voiceTmuxOut, error) { return voiceTmuxOut{}, errors.New("no tmux") }
	if got := proposeRefused(t, h, "end", "web"); got != "error" {
		t.Errorf("tmux silent: %q", got)
	}
	if len(e.writes) != 0 {
		t.Errorf("wrote %q", e.writes)
	}
}

// worksIn writes the heartbeat and the transcript of the session web, working
// in dir.
func (e *endTmux) worksIn(t *testing.T, dir string, seen int64) {
	t.Helper()
	e.says(t, dir, "All done.")
	if err := writeSessionRecord(heartbeatDirFn(), sessionRecord{SessionName: "web", SessionID: "abc", ClaudeCwd: dir, WorkDir: dir, LastSeen: seen}); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceEndLines(t *testing.T) {
	origin := t.TempDir()
	runGitTest(t, origin, "init", "-q", "-b", "main")
	runGitTest(t, origin, "commit", "-q", "--allow-empty", "-m", "c")
	clone := func() string {
		dir := t.TempDir()
		runGitTest(t, "", "clone", "-q", origin, dir)
		return dir
	}
	clean, dirty, unpushed := clone(), clone(), clone()
	if err := os.WriteFile(filepath.Join(dirty, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, unpushed, "commit", "-q", "--allow-empty", "-m", "local")
	dirtyUnpushed, dirtyAlone := clone(), t.TempDir()
	runGitTest(t, dirtyUnpushed, "commit", "-q", "--allow-empty", "-m", "local")
	runGitTest(t, dirtyAlone, "init", "-q", "-b", "main")
	runGitTest(t, dirtyAlone, "commit", "-q", "--allow-empty", "-m", "c")
	for _, dir := range []string{dirtyUnpushed, dirtyAlone} {
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A worktree that /done removed, with something left in its directory:
	// git would answer for the checkout around it.
	leftover := filepath.Join(clone(), ".claude", "worktrees", "w")
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatal(err)
	}
	pr := func(state string, known bool) func(*swSession) {
		return func(s *swSession) {
			s.PRNumber, s.PRStatus, s.PRStatusKnown = 1306, PRStatus{State: state}, known
		}
	}

	for _, c := range []struct {
		name   string
		dir    string // "" for no record
		sess   func(*swSession)
		rows   string
		screen string
		clean  []string // warnings without --force; nil when it is refused
		forced []string
	}{
		{name: "clean", dir: clean, clean: []string{}, forced: []string{}},
		{name: "dirty and pushed", dir: dirty, clean: []string{}, forced: []string{"It has uncommitted changes."}},
		{name: "dirty and unpushed", dir: dirtyUnpushed, clean: []string{}, forced: []string{"It has uncommitted changes.", "It has commits that aren't pushed."}},
		{name: "dirty with no upstream", dir: dirtyAlone, clean: []string{},
			forced: []string{"It has uncommitted changes.", "Its branch has no upstream, so whether its commits are pushed is unknown."}},
		{name: "unpushed", dir: unpushed, clean: []string{}, forced: []string{"It has commits that aren't pushed."}},
		{name: "no upstream", dir: origin, clean: []string{}, forced: []string{"Its branch has no upstream, so whether its commits are pushed is unknown."}},
		{name: "directory gone", dir: filepath.Join(origin, "gone"), clean: []string{}, forced: []string{warnUnchecked}},
		{name: "worktree gone, directory left", dir: leftover, clean: []string{}, forced: []string{warnUnchecked}},
		{name: "no record", clean: []string{}, forced: []string{warnUnchecked}},
		{name: "a record from before this session", dir: clean, sess: func(s *swSession) { s.Created = time.Now().Unix() + 60 }, clean: []string{}, forced: []string{warnUnchecked}},
		{name: "draft", dir: clean, rows: "half a thought", clean: []string{warnDraft}, forced: []string{warnDraft}},
		{name: "no prompt", dir: clean, screen: "$ ", clean: []string{warnNoPrompt}, forced: []string{warnNoPrompt}},
		{name: "open PR", dir: clean, sess: pr("OPEN", true), clean: []string{}, forced: []string{"Its pull request 1306 is still open."}},
		{name: "draft PR", dir: clean, sess: func(s *swSession) {
			pr("OPEN", true)(s)
			s.PRStatus.Draft = true
		}, clean: []string{}, forced: []string{"Its pull request 1306 is still open."}},
		{name: "merged PR", dir: clean, sess: pr("MERGED", true), clean: []string{}, forced: []string{}},
		{name: "closed PR", dir: clean, sess: pr("CLOSED", true), clean: []string{}, forced: []string{}},
		{name: "PR not known", dir: clean, sess: pr("", false), clean: []string{}, forced: []string{"Whether its pull request 1306 is merged is unknown."}},
		{name: "not finished", dir: clean, sess: func(s *swSession) { s.Closing = "" }, forced: []string{warnNotReady}},
		{name: "everything", dir: dirty, rows: "x", sess: func(s *swSession) {
			pr("OPEN", true)(s)
			s.Closing, s.State = "blocked", "Asking"
		}, forced: []string{"It is asking a question.", warnNotReady, "It has uncommitted changes.", "Its pull request 1306 is still open.", warnDraft}},
		{name: "finished unchecked", dir: clean, sess: func(s *swSession) { s.ClosingUnchecked = true },
			forced: []string{"Its wrap-up did not check that its work is safe."}},
		{name: "background tasks", dir: clean, sess: func(s *swSession) { s.State = "Background:2" },
			forced: []string{"It is idle, two background tasks running."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hub, h, e, b := endHub(t)
			if c.dir != "" {
				e.worksIn(t, c.dir, time.Now().Unix())
			}
			s := endSess()
			if c.sess != nil {
				c.sess(&s)
			}
			showWrap(hub, s)
			b.rows, b.screen = []string{c.rows}, c.screen
			check := func(head string, want []string, args ...string) {
				t.Helper()
				_, lines := proposeID(t, h, "end", args...)
				if lines[0] != endTarget || lines[1] != head {
					t.Errorf("%q: %q", args, lines)
				}
				if got := voiceWarns(lines); !slices.Equal(got, want) || len(lines) != 2+len(want) {
					t.Errorf("%q: %q, want %q", args, lines, want)
				}
			}
			if c.clean != nil {
				check(endClean, c.clean, "web")
			}
			head := endForced
			if s.ClosingUnchecked {
				head = endLax
			} else if s.Closing == "ready" {
				head = endBusy
			}
			check(head, c.forced, "web", "--force")
			if len(e.writes) != 0 || len(b.keys) != 0 {
				t.Errorf("proposing wrote %q, pressed %q", e.writes, b.keys)
			}
		})
	}
}

// Cut off by the time limit, git's failure is no answer about an upstream.
func TestVoiceEndGitOutOfTime(t *testing.T) {
	hub, _, e, _ := endHub(t)
	e.worksIn(t, t.TempDir(), time.Now().Unix())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := hub.endWarnings(ctx, endSess(), hub.readVoicePrompt(ctx, endSess())); !reflect.DeepEqual(got, []string{warnUnchecked, warnNoPrompt}) {
		t.Errorf("%q", got)
	}
}

func TestVoiceEndRuns(t *testing.T) {
	const (
		still  = "it is still there; check with list"
		silent = "tmux did not answer; check with list"
	)
	verdict := func(s string) func(*wrapTmux, string) {
		return func(w *wrapTmux, stamp string) { w.options[endResultOption] = stamp + " " + s }
	}
	there := voiceTmuxOut{}
	for _, c := range []struct {
		name         string
		answer       func(*wrapTmux, string)
		there        func(n int) (voiceTmuxOut, error)
		write        func() (voiceTmuxOut, error)
		result, note string
	}{
		{name: "gone", there: func(n int) (voiceTmuxOut, error) {
			if n < 4 {
				return there, nil
			}
			return voiceTmuxOut{Exit: 1, Err: "can't find session: $3\n"}, nil
		}, result: "ended"},
		{name: "refused", answer: verdict("refused its work was not checked; wrap it up first"),
			result: "failed", note: "its work was not checked; wrap it up first"},
		{name: "failed", answer: verdict("failed claude didn't exit"), result: "failed", note: "claude didn't exit"},
		{name: "another request's verdict", answer: func(w *wrapTmux, _ string) {
			w.options[endResultOption] = "1754700000000000000 refused not ready"
		}, result: "not confirmed", note: still},
		{name: "an older head", result: "not confirmed", note: still},
		{name: "tmux silent", there: func(int) (voiceTmuxOut, error) { return there, errors.New("no tmux") },
			result: "not confirmed", note: silent},
		{name: "no server", there: func(int) (voiceTmuxOut, error) {
			return voiceTmuxOut{Exit: 1, Err: "no server running on /tmp/x\n"}, nil
		}, result: "not confirmed", note: silent},
		{name: "tmux silent, then gone", there: func(n int) (voiceTmuxOut, error) {
			if n < 3 {
				return there, errors.New("no tmux")
			}
			return voiceTmuxOut{Exit: 1, Err: "can't find session: $3\n"}, nil
		}, result: "ended"},
		{name: "not written", write: func() (voiceTmuxOut, error) { return voiceTmuxOut{Exit: 1, Err: "no such pane"}, nil },
			result: "failed", note: "tmux did not take the request"},
		{name: "cut off while writing", write: func() (voiceTmuxOut, error) { return there, context.DeadlineExceeded },
			result: "not confirmed", note: silent},
	} {
		for _, force := range []bool{false, true} {
			t.Run(c.name, func(t *testing.T) {
				hub, h, e, _ := endHub(t)
				args, verb := []string{"web"}, "endclean"
				if force {
					args, verb = append(args, "--force"), "force"
				}
				id, _ := proposeID(t, h, "end", args...)
				e.answer, e.there, e.write = c.answer, c.there, c.write
				if code, r := runVoiceID(h, id); code != 200 || r != (voiceRunResult{Result: c.result, Note: c.note}) {
					t.Errorf("%d %+v, want %s %q", code, r, c.result, c.note)
				}
				if len(e.writes) != 1 {
					t.Fatalf("wrote %q", e.writes)
				}
				if got, _, _ := strings.Cut(e.writes[0][len(e.writes[0])-1], " "); got != verb {
					t.Errorf("sent %q, want %q", got, verb)
				}
				if !hub.claimPane(endSess()) {
					t.Error("the pane is still held")
				}
				if _, r := runVoiceID(h, id); r.Result != "expired" || len(e.writes) != 1 {
					t.Errorf("a second run: %+v", r)
				}
			})
		}
	}
}

func TestVoiceEndChanged(t *testing.T) {
	rename := func(e *endTmux, to string) {
		for i := range e.ft.panes {
			if e.ft.panes[i].session == "web" {
				e.ft.panes[i].session = to
			}
		}
	}
	reuse := voiceTarget{session: "web", sid: "$8", wid: "@8", pane: "%80", pid: "800", program: "claude"}
	for _, c := range []struct {
		name, want string
		do         func(hub *remoteHub, e *endTmux, b *fakeBox)
	}{
		{"name reused", "changed", func(_ *remoteHub, e *endTmux, _ *fakeBox) {
			e.drop()
			e.ft.panes = append(e.ft.panes, reuse)
		}},
		{"renamed", "changed", func(_ *remoteHub, e *endTmux, _ *fakeBox) { rename(e, "web-old") }},
		{"renamed and reused", "changed", func(_ *remoteHub, e *endTmux, _ *fakeBox) {
			rename(e, "web-old")
			e.ft.panes = append(e.ft.panes, reuse)
		}},
		{"gone", "gone", func(_ *remoteHub, e *endTmux, _ *fakeBox) { e.drop() }},
		{"another head", "changed", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			showWrap(hub, endSessWith(func(s *swSession) { s.HeadPane = "%6" }))
		}},
		{"head gone from the list", "changed", func(hub *remoteHub, _ *endTmux, _ *fakeBox) { showWrap(hub) }},
		{"a draft since", "changed", func(_ *remoteHub, _ *endTmux, b *fakeBox) { b.rows = []string{"wait"} }},
		{"prompt unreadable since", "changed", func(_ *remoteHub, _ *endTmux, b *fakeBox) { b.screen = "$ " }},
		{"working since", "not_ready", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			showWrap(hub, endSessWith(func(s *swSession) { s.State = "Thinking" }))
		}},
		{"answer in flight", "busy", func(hub *remoteHub, _ *endTmux, _ *fakeBox) { hub.busy["web"] = true }},
		{"tmux silent", "error", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			hub.tmuxFn = func(context.Context, ...string) (voiceTmuxOut, error) { return voiceTmuxOut{}, errors.New("no tmux") }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hub, h, e, b := endHub(t)
			id, _ := proposeID(t, h, "end", "web")
			c.do(hub, e, b)
			if _, r := runVoiceID(h, id); r.Result != c.want {
				t.Errorf("%+v, want %s", r, c.want)
			}
			if len(e.writes) != 0 {
				t.Errorf("wrote %q", e.writes)
			}
		})
	}
}

// Only a warning that was not read out stops a run: one that has passed does not.
func TestVoiceEndWarningGone(t *testing.T) {
	hub, h, e, b := endHub(t)
	s := endSessWith(func(s *swSession) { s.State, s.Closing = "Asking", "blocked" })
	showWrap(hub, s)
	b.rows = []string{"x"}
	id, _ := proposeID(t, h, "end", "web", "--force")
	b.rows = []string{""}
	if _, r := runVoiceID(h, id); r.Result != "not confirmed" || len(e.writes) != 1 {
		t.Errorf("a warning less: %+v", r)
	}
	b.rows = []string{"x"}
	id, _ = proposeID(t, h, "end", "web", "--force")
	s.State = "Error"
	showWrap(hub, s)
	if _, r := runVoiceID(h, id); r.Result != "changed" || len(e.writes) != 1 {
		t.Errorf("another state: %+v", r)
	}
}

// A session off the lobby's list has work that could not be looked at, even if
// it is back on it a moment later.
func TestVoiceEndForcedOffTheList(t *testing.T) {
	for _, gone := range []bool{false, true} {
		hub, h, e, _ := endHub(t)
		id, _ := proposeID(t, h, "end", "web", "--force")
		showWrap(hub)
		want := "changed"
		if gone {
			e.drop()
			want = "gone"
		}
		rest := hub.tmuxFn
		hub.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
			showWrap(hub, endSess())
			return rest(ctx, args...)
		}
		if _, r := runVoiceID(h, id); r.Result != want || len(e.writes) != 0 {
			t.Errorf("gone %v: %+v, wrote %q", gone, r, e.writes)
		}
	}
}

// Git can take its time, and what happens meanwhile must be noticed before the
// request is written.
func TestVoiceEndChangedDuringGit(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	runGitTest(t, dir, "init", "-q", "-b", "main")
	runGitTest(t, dir, "commit", "-q", "--allow-empty", "-m", "c")
	for _, c := range []struct {
		name, want string
		do         func(hub *remoteHub, b *fakeBox) // done once git has run
	}{
		{"nothing", "not confirmed", func(*remoteHub, *fakeBox) {}},
		{"a draft", "changed", func(_ *remoteHub, b *fakeBox) { b.rows = []string{"wait"} }},
		{"a question", "changed", func(hub *remoteHub, _ *fakeBox) {
			showWrap(hub, endSessWith(func(s *swSession) { s.State = "Asking" }))
		}},
		{"a turn", "busy", func(hub *remoteHub, _ *fakeBox) {
			showWrap(hub, endSessWith(func(s *swSession) { s.State = "Thinking" }))
		}},
		{"a wrap-up started again", "changed", func(hub *remoteHub, _ *fakeBox) {
			showWrap(hub, endSessWith(func(s *swSession) { s.Closing = "wrapup" }))
		}},
		{"another head", "changed", func(hub *remoteHub, _ *fakeBox) {
			showWrap(hub, endSessWith(func(s *swSession) { s.HeadPane = "%6" }))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hub, h, e, b := endHub(t)
			e.worksIn(t, dir, time.Now().Unix())
			id, _ := proposeID(t, h, "end", "web", "--force")

			// A git that leaves a mark when it has run.
			bin := t.TempDir()
			mark := filepath.Join(bin, "ran")
			script := "#!/bin/sh\n: > '" + mark + "'\nexec '" + git + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			done := false
			rest := hub.tmuxFn
			hub.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
				if _, err := os.Stat(mark); err == nil && !done {
					done = true
					c.do(hub, b)
				}
				return rest(ctx, args...)
			}
			if _, r := runVoiceID(h, id); r.Result != c.want || !done {
				t.Errorf("%+v, want %s; git ran: %v", r, c.want, done)
			}
			if wrote := len(e.writes) != 0; wrote != (c.want == "not confirmed") {
				t.Errorf("wrote %q", e.writes)
			}
		})
	}
}

// A git that used up its time leaves the last look its own.
func TestVoiceEndSlowGit(t *testing.T) {
	hub, _, e, _ := endHub(t)
	e.worksIn(t, t.TempDir(), time.Now().Unix())
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	was := voiceEndCheckBudget
	voiceEndCheckBudget = 50 * time.Millisecond
	t.Cleanup(func() { voiceEndCheckBudget = was })
	if got := hub.checkVoiceEnd(context.Background(), endSess(), "$3", voicePrompt{}, []string{warnUnchecked}, voiceSide{}, true); got != "" {
		t.Errorf("refused %q", got)
	}
}

func TestVoiceEndPushOutOfTime(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	const unknown = "Whether its commits are pushed couldn't be checked."
	if got := voicePushWarnings(ctx, "no upstream", voicePushUnknown, voiceItself); !slices.Equal(got, []string{unknown}) {
		t.Errorf("%q", got)
	}
}

func TestVoiceEndStopsWithItsContext(t *testing.T) {
	hub, _, e, _ := endHub(t)
	voiceEndWait = time.Minute
	d, refused := hub.proposeEnd(context.Background(), []string{"web"})
	if refused != "" {
		t.Fatal(refused)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.there = func(n int) (voiceTmuxOut, error) {
		if n == 3 {
			cancel()
		}
		return voiceTmuxOut{}, nil
	}
	done := make(chan voiceRunResult, 1)
	go func() { done <- d.run(ctx) }()
	select {
	case r := <-done:
		if r.Result != "not confirmed" || e.looks < 3 {
			t.Errorf("%+v after %d looks", r, e.looks)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting")
	}
}

// The wait must leave room for the checks before it.
func TestVoiceEndFitsTheRun(t *testing.T) {
	const captures = 10 * time.Second // they have limits of their own
	// The last is runVoiceClose's look at whether the session has gone.
	if spent := voiceEndCheckBudget + gitWaitDelay + voiceEndRecheckBudget + captures + voiceEndWait + realTmuxTimeouts[1]; spent >= voiceRunBudget {
		t.Errorf("a run may take %v of %v", spent, voiceRunBudget)
	}
}

func TestVoiceEndLogText(t *testing.T) {
	p := voiceProposal{Kind: "end", Lines: []string{endTarget, endForced, "WARN It is running secret."}}
	if got, want := voiceRunLogText(p), endTarget+"; "+endForced; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestVoiceSessionID(t *testing.T) {
	hub, _, e, _ := endHub(t)
	ctx := context.Background()
	if id, ok := hub.sessionID(ctx, "web"); id != "$3" || !ok {
		t.Errorf("web: %q %v", id, ok)
	}
	for _, name := range []string{"api", "we", "", "$3", "%3", "web:0"} { // api-2 is there
		if id, ok := hub.sessionID(ctx, name); ok || id != "" {
			t.Errorf("%q: %q", name, id)
		}
	}
	e.drop()
	if _, ok := hub.sessionID(ctx, "web"); ok {
		t.Error("found after it had gone")
	}
}

// What "gone" rests on, in tmux's own words.
func TestVoiceSessionGoneAgainstRealTmux(t *testing.T) {
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	t.Setenv("TMUX", "")
	sock := filepath.Join(t.TempDir(), "s")
	hub, _, _ := voiceTestHub(t, nil, newFakeRemote())
	hub.tmuxFn = voiceTmuxOn("-S", sock)
	ctx := context.Background()
	tm := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(bin, append([]string{"-S", sock, "-f", "/dev/null"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%q: %v: %s", args, err, out)
		}
	}
	tm("new-session", "-d", "-s", "alpha", "sleep 600")
	t.Cleanup(func() { exec.Command(bin, "-S", sock, "kill-server").Run() })
	tm("new-session", "-d", "-s", "beta", "sleep 600")
	id, ok := hub.sessionID(ctx, "alpha")
	if !ok || !voiceSessionID.MatchString(id) {
		t.Fatalf("alpha: %q %v", id, ok)
	}
	is := func(when string, wantGone, wantKnown bool) {
		t.Helper()
		if gone, known := hub.sessionGone(ctx, id); gone != wantGone || known != wantKnown {
			t.Errorf("%s: gone %v, known %v", when, gone, known)
		}
	}
	is("there", false, true)
	tm("rename-session", "-t", "=alpha", "gamma")
	is("renamed", false, true)
	if got := hub.sessionChanged(ctx, "alpha", id); got != "changed" {
		t.Errorf("renamed: %q", got)
	}
	tm("new-session", "-d", "-s", "alpha", "sleep 600")
	if got := hub.sessionChanged(ctx, "alpha", id); got != "changed" {
		t.Errorf("reused: %q", got)
	}
	tm("kill-session", "-t", id)
	is("killed", true, true)
	tm("kill-server")
	is("no server", false, false)
	if got := hub.sessionChanged(ctx, "alpha", id); got != "error" {
		t.Errorf("no server: %q", got)
	}
}

// A worktree that the session drives from elsewhere is part of its work.
func TestVoiceEndLooksAtTheOtherCheckouts(t *testing.T) {
	main, tree := gateRepo(t)
	soil(t, tree)
	runGitTest(t, tree, "commit", "-q", "--allow-empty", "-m", "local")
	left := filepath.Join(main, ".claude", "worktrees", "left") // of one removed
	if err := os.MkdirAll(left, 0o755); err != nil {
		t.Fatal(err)
	}
	hub, h, e, _ := endHub(t)
	e.says(t, main, "All done.")
	if err := writeSessionRecord(heartbeatDirFn(), sessionRecord{SessionName: "web", SessionID: "abc", ClaudeCwd: main,
		WorkDir: main, WorkAlso: []string{filepath.Join(main, ".claude", "worktrees", "gone"), tree, left}, LastSeen: time.Now().Unix()}); err != nil {
		t.Fatal(err)
	}
	showWrap(hub, endSess())
	_, lines := proposeID(t, h, "end", "web", "--force")
	if got, want := voiceWarns(lines), []string{
		"The other checkout it works in, w, has uncommitted changes.",
		"The other checkout it works in, w, has commits that aren't pushed.",
		"Whether the work in left is committed and pushed couldn't be checked.",
	}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// The head gets what was read out, to compare with what is there when it types.
func TestVoiceEndSaysWhatWasReadOut(t *testing.T) {
	for _, c := range []struct {
		name, rows, screen, state string
		force                     bool
		want                      endSeen
	}{
		{name: "nothing", want: endSeen{known: true, prompt: "-"}},
		{name: "a draft", rows: "half a thought", want: endSeen{known: true, prompt: endSeenHash("half a thought")}},
		{name: "unread", screen: "$ ", want: endSeen{known: true, prompt: "?"}},
		{name: "asking", state: "Asking", force: true, want: endSeen{known: true, prompt: "-", dialog: true}},
	} {
		hub, h, e, b := endHub(t)
		b.rows, b.screen = []string{c.rows}, c.screen
		args := []string{"web"}
		if c.force {
			args = append(args, "--force")
		}
		if c.state != "" {
			showWrap(hub, endSessWith(func(s *swSession) { s.State = c.state }))
		}
		id, _ := proposeID(t, h, "end", args...)
		runVoiceID(h, id)
		if len(e.writes) != 1 {
			t.Fatalf("%s: wrote %q", c.name, e.writes)
		}
		raw := e.writes[0][len(e.writes[0])-1]
		if _, _, ok := parseEndRequest(raw); !ok || endRequestSeen(raw) != c.want {
			t.Errorf("%s: %q", c.name, raw)
		}
	}
}
