package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// newHub is a voice hub over a project tree whose launcher, clock and tmux
// are fakes. The launcher makes the session "alpha", with claude in pane %9.
type newHub struct {
	*remoteHub
	t    *testing.T
	h    http.Handler
	ft   *fakeVoiceTmux
	fr   *fakeRemote
	root string

	mu        sync.Mutex
	now       time.Time
	start     time.Time
	launches  [][]string
	launchErr error
	onSleep   func(slept time.Duration) // called with the time since the start
	mode      string                    // pane_in_mode
	screens   map[string]string         // what capture-pane through tmuxFn shows
}

const newTestSID = "$9"

func newNewHub(t *testing.T) *newHub {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"alpha/.git", "beta", "org/twin/.git", "org2/Twin/.git"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	n := &newHub{t: t, root: root, mode: "0", now: time.Now(), screens: map[string]string{}}
	n.start = n.now
	n.remoteHub, n.h, n.ft, n.fr = tmuxHub(t)
	n.fr.nudgeOut = nudgeSent
	n.projectDirs = []string{root}
	n.nowFn = func() time.Time { n.mu.Lock(); defer n.mu.Unlock(); return n.now }
	n.sleepFn = func(d time.Duration) {
		n.mu.Lock()
		n.now = n.now.Add(d)
		slept, f := n.now.Sub(n.start), n.onSleep
		n.mu.Unlock()
		if f != nil {
			f(slept)
		}
	}
	n.launchFn = func(_ context.Context, args []string) (string, error) {
		n.launches = append(n.launches, args)
		if n.launchErr != nil {
			return "", n.launchErr
		}
		n.tmuxPane("alpha", newTestSID, "%9")
		return "alpha", nil
	}
	n.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		if err := ctx.Err(); err != nil {
			return voiceTmuxOut{}, err
		}
		switch args[0] {
		case "display-message":
			return voiceTmuxOut{Out: n.mode + "\n"}, nil
		case "list-panes":
			return voiceTmuxOut{Out: "%8\n%9\n"}, nil
		case "capture-pane":
			return voiceTmuxOut{Out: n.screens[args[len(args)-1]]}, nil
		case "send-keys":
			t.Errorf("sent %q", args)
		}
		return n.ft.call(ctx, args...)
	}
	return n
}

// tmuxPane puts a session into tmux in place of any of that name.
func (n *newHub) tmuxPane(name, sid, pane string) {
	n.ft.mu.Lock()
	defer n.ft.mu.Unlock()
	var kept []voiceTarget
	for _, p := range n.ft.panes {
		if p.session != name {
			kept = append(kept, p)
		}
	}
	if sid != "" {
		kept = append(kept, voiceTarget{session: name, sid: sid, wid: "@9", winIndex: "0", winName: "main", pane: pane, pid: "900", program: "claude"})
	}
	n.ft.panes = kept
}

// show publishes sessions as the lobby's poll would.
func (n *newHub) show(sessions ...swSession) {
	n.fleet.publish(swSnapshot{Lobby: "deck", Sessions: sessions}, RateLimits{}, false, nil, remoteT0)
}

func (n *newHub) screen(pane, raw string) {
	n.fr.mu.Lock()
	defer n.fr.mu.Unlock()
	n.fr.capture[pane], n.fr.captureE[pane] = stripLines(raw), raw
}

// ready shows the session as a fresh launch reads: Starting until its first
// prompt, with an empty prompt on screen.
func (n *newHub) ready() {
	n.screen("%9", testCapture(n.t, "prompt_empty.txt"))
	n.show(fresh("alpha", "%9"))
}

func fresh(name, pane string) swSession {
	return swSession{Name: name, ClaudePane: pane, State: "Starting", Since: remoteT0}
}

func (n *newHub) sent() []string {
	_, nudges := n.fr.sent()
	return nudges
}

func (n *newHub) brief(id string) (int, voiceRunResult) {
	rec := postVoice(n.h, "brief", map[string]string{"id": id})
	var r voiceRunResult
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return rec.Code, r
}

const testBrief = "fix the login bug."

var wantNudge = []string{"%9 " + testBrief + " Stop and ask before any merge, deploy or production write."}

func (n *newHub) wantResult(what string, r voiceRunResult, result, session, note string) {
	n.t.Helper()
	if r.Result != result || r.Session != session || !strings.Contains(r.Note, note) || note == "" && r.Note != "" {
		n.t.Errorf("%s: %+v, want %q of %q with a note about %q", what, r, result, session, note)
	}
}

func TestVoiceNewPropose(t *testing.T) {
	n := newNewHub(t)
	alpha := filepath.Join(n.root, "alpha")
	for _, project := range []string{"alpha", "ALPHA", alpha} {
		_, lines := proposeID(t, n.h, "new", project, "  "+testBrief+" ")
		want := []string{"PROJECT alpha " + alpha, "BRIEF " + testBrief + " Stop and ask before any merge, deploy or production write."}
		if !reflect.DeepEqual(lines, want) {
			t.Errorf("%s: %q, want %q", project, lines, want)
		}
	}
	proposeID(t, n.h, "new", filepath.Join(n.root, "org2/Twin"), testBrief) // one of two, by its path
	proposeID(t, n.h, "new", "alpha", strings.Repeat("é", voiceBriefMax))

	for _, c := range []struct {
		args  []string
		code  int
		want  string
		lines []string
	}{
		{[]string{"alph", testBrief}, 409, "no_project", nil},
		{[]string{strings.ToUpper(alpha), testBrief}, 409, "no_project", nil},
		{[]string{"/etc", testBrief}, 409, "no_project", nil},
		{[]string{"twin", testBrief}, 409, "which_project", []string{
			"PROJECT twin " + filepath.Join(n.root, "org/twin"), "PROJECT Twin " + filepath.Join(n.root, "org2/Twin")}},
		{[]string{"alpha"}, 400, "bad request", nil},
		{[]string{"alpha", "a", "b"}, 400, "bad request", nil},
		{[]string{"", testBrief}, 400, "bad request", nil},
		{[]string{"alpha", ""}, 400, "bad request", nil},
		{[]string{"alpha", " \u00a0"}, 400, "bad request", nil},
		{[]string{"alpha", "one\ntwo"}, 400, "bad request", nil},
		{[]string{"alpha", "one\n"}, 400, "bad request", nil},
		{[]string{"alpha", "one\u2028two"}, 400, "bad request", nil},
		{[]string{"alpha", "one\u202etwo"}, 400, "bad request", nil},
		{[]string{"alpha", " /exit"}, 400, "bad request", nil},
		{[]string{"alpha", "!ls"}, 400, "bad request", nil},
		{[]string{"alpha", "# note"}, 400, "bad request", nil},
		{[]string{"alpha", strings.Repeat("é", voiceBriefMax+1)}, 400, "bad request", nil},
	} {
		rec := postVoice(n.h, "propose", map[string]any{"kind": "new", "args": c.args})
		var v struct {
			Result string   `json:"result"`
			Lines  []string `json:"lines"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &v)
		if rec.Code != c.code || v.Result != c.want || !reflect.DeepEqual(v.Lines, c.lines) {
			t.Errorf("%.40q: %d %+v, want %d %s %q", c.args, rec.Code, v, c.code, c.want, c.lines)
		}
	}
	if len(n.launches) != 0 {
		t.Errorf("proposing launched %q", n.launches)
	}
}

func TestVoiceNewSends(t *testing.T) {
	for _, c := range []struct {
		project string
		want    []string
	}{{"alpha", []string{"-n", "-d", "-w", "--"}}, {"beta", []string{"-n", "-d", "--"}}} {
		n := newNewHub(t)
		n.ready()
		id, _ := proposeID(t, n.h, "new", c.project, testBrief)
		code, r := runVoiceID(n.h, id)
		if code != 200 {
			t.Errorf("%s: %d", c.project, code)
		}
		n.wantResult(c.project, r, "brief sent", "alpha", "")
		if want := [][]string{append(c.want, filepath.Join(n.root, c.project))}; !reflect.DeepEqual(n.launches, want) {
			t.Errorf("launched %q, want %q", n.launches, want)
		}
		if got := n.sent(); !reflect.DeepEqual(got, wantNudge) {
			t.Errorf("typed %q", got)
		}
		if code, r := n.brief(id); code != 409 || r.Result != "expired" {
			t.Errorf("brief after it was sent: %d %+v", code, r)
		}
	}
}

// The wait looks once a second, and takes the prompt when it comes.
func TestVoiceNewWaits(t *testing.T) {
	n := newNewHub(t)
	n.onSleep = func(slept time.Duration) {
		switch slept {
		case time.Second: // the head has not published yet
			n.show(swSession{Name: "alpha", ClaudePane: "%9"})
			n.screen("%9", testCapture(t, "prompt_empty.txt"))
		case 5 * time.Second:
			n.ready()
		}
	}
	id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
	_, r := runVoiceID(n.h, id)
	n.wantResult("slow", r, "brief sent", "alpha", "")
	if waited := n.now.Sub(n.start); waited != 5*time.Second {
		t.Errorf("waited %v", waited)
	}
}

// What is in the way is said, nothing is typed, and the brief stays for
// `voice brief`, also when something else is proposed meanwhile.
func TestVoiceNewNotReady(t *testing.T) {
	working := testCapture(t, "prompt_empty.txt")
	for _, c := range []struct {
		name, screen, state string
		pane                string
		now                 bool // said at once, without the wait
		note                string
	}{
		{"trust", trustDialogCapture, "Awaiting", "%9", true, "trust"},
		{"trust, not published yet", trustDialogCapture, "", "%9", true, "trust"},
		{"permission", testCapture(t, "dialog_permit_bash_ansi.txt"), "Awaiting", "%9", true, "question or permission"},
		{"account", testCapture(t, "dialog_account.txt"), "Blocked:account", "%9", true, "another account"},
		{"login", "Select login method:\n\n ❯ 1. Claude account\n   2. Console account\n", "Starting", "%9", true, "log in"},
		{"draft", testCapture(t, "prompt_draft.txt"), "Starting", "%9", false, "unsent text"},
		{"vim normal", testCapture(t, "prompt_normal.txt"), "Starting", "%9", false, "normal mode"},
		{"no box yet", "$ claude\n", "Starting", "%9", false, "no empty prompt"},
		{"working", working, "Thinking", "%9", false, "working"},
		{"no claude yet", "", "Starting", "", false, "still starting"},
		{"another pane of that name", working, "Starting", "%2", false, "still starting"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := newNewHub(t)
			n.screen("%9", c.screen)
			n.screen("%2", c.screen)
			n.show(swSession{Name: "alpha", ClaudePane: c.pane, State: c.state, Since: remoteT0})
			id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
			code, r := runVoiceID(n.h, id)
			if code != 200 {
				t.Errorf("code %d", code)
			}
			n.wantResult("run", r, "brief not sent", "alpha", c.note)
			waited := n.now.Sub(n.start)
			if want := map[bool]time.Duration{true: 0, false: voiceBriefWait}[c.now]; waited != want {
				t.Errorf("waited %v, want %v", waited, want)
			}
			if strings.Contains(r.Note, "60 seconds") == c.now {
				t.Errorf("note %q", r.Note)
			}
			if got := n.sent(); len(got) != 0 {
				t.Fatalf("typed %q", got)
			}
			if code, r := runVoiceID(n.h, id); code != 409 || r.Result != "expired" {
				t.Errorf("a second run: %d %+v", code, r)
			}

			proposeID(t, n.h, "new", "beta", "something else")
			// The session's own text is not asked for again, nor is speech.
			n.spokeFn = func(time.Time) (bool, error) { t.Error("brief asked for speech"); return false, nil }
			n.ready()
			_, r = n.brief(id)
			n.wantResult("brief", r, "brief sent", "", "")
			if got := n.sent(); !reflect.DeepEqual(got, wantNudge) || len(n.launches) != 1 {
				t.Errorf("typed %q, launches %d", got, len(n.launches))
			}
			if code, r := n.brief(id); code != 409 || r.Result != "expired" {
				t.Errorf("a second brief: %d %+v", code, r)
			}
		})
	}
}

func TestVoiceNewWaitsForOnePassword(t *testing.T) {
	n := newNewHub(t)
	n.show(fresh("alpha", ""))
	n.screens["%9"] = "\n  alpha\n\n  ⠋  " + bootOpLabel + "\n  0:41\n"
	id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
	_, r := runVoiceID(n.h, id)
	n.wantResult("run", r, "brief not sent", "alpha", "1Password")
	src, err := os.ReadFile("../../bin/ondeck")
	if err != nil || !strings.Contains(string(src), "--label '"+bootOpLabel+"'") {
		t.Errorf("the launcher does not say %q (%v)", bootOpLabel, err)
	}
}

// A pane being scrolled gives its keys to tmux, not to claude.
func TestVoiceNewCopyMode(t *testing.T) {
	n := newNewHub(t)
	n.ready()
	n.mode = "1"
	id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
	_, r := runVoiceID(n.h, id)
	n.wantResult("run", r, "brief not sent", "alpha", "scrolled")
	if got := n.sent(); len(got) != 0 {
		t.Errorf("typed %q", got)
	}
}

// Text that was typed is never typed again, submitted or not.
func TestVoiceNewTyped(t *testing.T) {
	n := newNewHub(t)
	n.ready()
	n.fr.nudgeOut = nudgeTyped
	id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
	_, r := runVoiceID(n.h, id)
	n.wantResult("run", r, "brief typed, not submitted", "alpha", "")
	if code, r := n.brief(id); code != 409 || r.Result != "expired" {
		t.Errorf("brief: %d %+v", code, r)
	}
	if got := n.sent(); len(got) != 1 {
		t.Errorf("typed %q", got)
	}
}

// Another session under the name, another pane in it, or none at all.
func TestVoiceBriefOnlyToItsSession(t *testing.T) {
	for _, c := range []struct {
		name string
		do   func(n *newHub)
	}{
		{"gone", func(n *newHub) { n.tmuxPane("alpha", "", ""); n.show() }},
		{"gone, still listed", func(n *newHub) { n.tmuxPane("alpha", "", ""); n.ready() }},
		{"another session", func(n *newHub) { n.tmuxPane("alpha", "$10", "%9"); n.ready() }},
		{"another pane", func(n *newHub) {
			n.tmuxPane("alpha", newTestSID, "%12")
			n.screen("%12", testCapture(t, "prompt_empty.txt"))
			n.show(fresh("alpha", "%12"))
		}},
	} {
		n := newNewHub(t)
		n.screen("%9", trustDialogCapture)
		n.show(fresh("alpha", "%9"))
		id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
		runVoiceID(n.h, id)
		c.do(n)
		_, r := n.brief(id)
		n.wantResult(c.name, r, "brief not sent", "", "gone")
		if got := n.sent(); len(got) != 0 {
			t.Errorf("%s: typed %q", c.name, got)
		}
		n.tmuxPane("alpha", newTestSID, "%9")
		n.ready()
		if code, r := n.brief(id); code != 409 || r.Result != "expired" {
			t.Errorf("%s, then back: %d %+v", c.name, code, r)
		}
	}
}

func TestVoiceBriefExpires(t *testing.T) {
	n := newNewHub(t)
	n.screen("%9", trustDialogCapture)
	n.show(fresh("alpha", "%9"))
	id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
	runVoiceID(n.h, id)
	n.ready()
	n.now = n.start.Add(voiceProposalLife)
	if code, r := n.brief(id); code != 409 || r.Result != "expired" {
		t.Errorf("after ten minutes: %d %+v", code, r)
	}
	for _, id := range []string{"nope22", ""} {
		if code, _ := n.brief(id); code != map[bool]int{true: 400, false: 409}[id == ""] {
			t.Errorf("brief %q: %d", id, code)
		}
	}
	if got := n.sent(); len(got) != 0 {
		t.Errorf("typed %q", got)
	}
	if rec := serve(n.h, remoteReq("POST", "/remote/voice/brief", `{"id":"abcdef"}`, "")); rec.Code != 401 {
		t.Errorf("no token: %d", rec.Code)
	}
}

// While one call launches, waits or types, another gets busy.
func TestVoiceBriefConcurrently(t *testing.T) {
	n := newNewHub(t)
	var id string
	tried := map[string]string{}
	try := func(when string) {
		_, r := n.brief(id)
		tried[when] = r.Result
	}
	launch := n.launchFn
	n.launchFn = func(ctx context.Context, args []string) (string, error) { try("launch"); return launch(ctx, args) }
	n.onSleep = func(slept time.Duration) {
		if try("wait"); slept == 3*time.Second {
			n.ready()
		}
	}
	rio := n.rio
	n.rio = func(pane string, rebuild func() (remoteDetail, error)) remoteIO {
		io := rio(pane, rebuild)
		nudge := io.Nudge
		io.Nudge = func(p, text string) nudgeOutcome { try("nudge"); return nudge(p, text) }
		return io
	}
	id, _ = proposeID(t, n.h, "new", "alpha", testBrief)
	_, r := runVoiceID(n.h, id)
	n.wantResult("run", r, "brief sent", "alpha", "")
	if want := map[string]string{"launch": "busy", "wait": "busy", "nudge": "busy"}; !reflect.DeepEqual(tried, want) {
		t.Errorf("brief meanwhile: %v", tried)
	}

	// Two retries at once.
	n = newNewHub(t)
	n.screen("%9", trustDialogCapture)
	n.show(fresh("alpha", "%9"))
	id, _ = proposeID(t, n.h, "new", "alpha", testBrief)
	runVoiceID(n.h, id)
	n.ready()
	results := make(chan string, 2)
	for range 2 {
		go func() { _, r := n.brief(id); results <- r.Result }()
	}
	sent := 0
	for range 2 {
		switch r := <-results; r {
		case "brief sent":
			sent++
		case "busy", "expired":
		default:
			t.Errorf("brief: %q", r)
		}
	}
	if got := n.sent(); sent != 1 || len(got) != 1 {
		t.Errorf("sent %d times: %q", sent, got)
	}
}

// While claude boots, the lobby can take a shell pane running node for
// claude's. That pane must not become the brief's.
func TestVoiceNewShellRunsNode(t *testing.T) {
	for name, shell := range map[string]string{
		"server":            "$ npm run dev\n  ready on http://localhost:5173\n",
		"its own question":  "? Pick a template\n  > vue\n\n  Enter to select · Esc to cancel\n",
		"words like claude": "select a port, then log in\n",
	} {
		n := newNewHub(t)
		n.screen("%8", shell)
		n.show(fresh("alpha", "%8"))
		launch := n.launchFn
		n.launchFn = func(ctx context.Context, args []string) (string, error) {
			name, err := launch(ctx, args)
			n.ft.panes = append(n.ft.panes, voiceTarget{session: "alpha", sid: newTestSID, wid: "@9", winIndex: "0", pane: "%8", pid: "800", program: "node"})
			return name, err
		}
		n.onSleep = func(slept time.Duration) {
			if slept == 2*time.Second {
				n.ready()
			}
		}
		id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
		_, r := runVoiceID(n.h, id)
		n.wantResult(name, r, "brief sent", "alpha", "")
		if got := n.sent(); !reflect.DeepEqual(got, wantNudge) {
			t.Errorf("%s: typed %q", name, got)
		}
	}
}

// Ten minutes are ten minutes, also for a brief claimed just before.
func TestVoiceBriefExpiresWhileWaiting(t *testing.T) {
	for _, reading := range []bool{false, true} { // during the wait, or during the last look
		n := newNewHub(t)
		n.screen("%9", trustDialogCapture)
		n.show(fresh("alpha", "%9"))
		id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
		runVoiceID(n.h, id)
		n.now = n.start.Add(voiceProposalLife - time.Second)
		if reading {
			n.ready()
			gather := n.gather
			n.gather = func(s swSession) (remoteInputs, error) {
				n.now = n.now.Add(2 * time.Second)
				return gather(s)
			}
		} else {
			n.screen("%9", "$ claude\n")
			n.onSleep = func(time.Duration) { n.ready() }
		}
		_, r := n.brief(id)
		n.wantResult("brief", r, "brief not sent", "", "expired")
		if got := n.sent(); len(got) != 0 {
			t.Errorf("typed %q", got)
		}
		n.now = n.start
		if _, r := n.brief(id); r.Result != "expired" {
			t.Errorf("it was kept: %+v", r)
		}
	}
}

// Running out of time says what was in the way, not that tmux was cut off.
func TestVoiceBriefOutOfTime(t *testing.T) {
	for _, c := range []struct{ pane, screen, note string }{
		{"%9", "prompt_draft.txt", "unsent text"},
		{"", "", "1Password"},
	} {
		n := newNewHub(t)
		n.tmuxPane("alpha", newTestSID, "%9")
		if c.screen != "" {
			n.screen("%9", testCapture(t, c.screen))
		} else {
			n.screens["%9"] = bootOpLabel
		}
		n.show(fresh("alpha", c.pane))
		ctx, cancel := context.WithCancel(context.Background())
		n.onSleep = func(slept time.Duration) {
			if slept == 5*time.Second {
				cancel()
			}
		}
		b := n.briefs.add("abc234", testBrief, n.now)
		b.name, b.sid = "alpha", newTestSID
		res, keep := n.deliverBrief(ctx, b)
		n.wantResult("cut short", res, "brief not sent", "", c.note)
		if !keep || !strings.Contains(res.Note, "in 5 seconds") {
			t.Errorf("keep %v, %+v", keep, res)
		}
	}
}

// tmux failing to answer once or twice after the launch does not lose the
// brief.
func TestVoiceNewIdentifyRetries(t *testing.T) {
	for fails, want := range map[int]string{2: "brief sent", 3: "brief not sent"} {
		n := newNewHub(t)
		n.ready()
		call, left := n.tmuxFn, fails
		n.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
			if args[0] == "has-session" && left > 0 {
				left--
				return voiceTmuxOut{}, errors.New("timed out")
			}
			return call(ctx, args...)
		}
		id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
		if _, r := runVoiceID(n.h, id); r.Result != want || r.Session != "alpha" {
			t.Errorf("%d failures: %+v", fails, r)
		}
	}
}

func TestVoiceNewLaunchFails(t *testing.T) {
	for _, c := range []struct {
		err       error
		note, not string
	}{
		{fmt.Errorf("ondeck -d timed out: %w", context.DeadlineExceeded), "a session may still have started", ""},
		{fmt.Errorf("%w: not found", errLauncherNotRun), "can't run ondeck", "session may"},
		{errors.New("no such account"), "no such account; a session may still have started", ""},
	} {
		n := newNewHub(t)
		n.launchErr = c.err
		n.ready()
		id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
		code, r := runVoiceID(n.h, id)
		n.wantResult(c.note, r, "failed", "", c.note)
		if code != 200 || c.not != "" && strings.Contains(r.Note, c.not) {
			t.Errorf("%d %+v", code, r)
		}
		if _, r := n.brief(id); r.Result != "expired" || len(n.sent()) != 0 {
			t.Errorf("brief after a failed launch: %+v, typed %q", r, n.sent())
		}
	}
}

// A session that is not there right after the launch cannot be told from one
// that takes its name later.
func TestVoiceNewUnidentified(t *testing.T) {
	n := newNewHub(t)
	n.launchFn = func(context.Context, []string) (string, error) { return "alpha", nil }
	n.ready()
	id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
	_, r := runVoiceID(n.h, id)
	n.wantResult("run", r, "brief not sent", "alpha", "could not be found")
	n.tmuxPane("alpha", newTestSID, "%9")
	if _, r := n.brief(id); r.Result != "expired" || len(n.sent()) != 0 {
		t.Errorf("brief: %+v, typed %q", r, n.sent())
	}
}

func TestVoiceNewChanged(t *testing.T) {
	for name, change := range map[string]func(alpha string) error{
		"removed":       os.RemoveAll,
		"not a git one": func(alpha string) error { return os.Remove(filepath.Join(alpha, ".git")) },
	} {
		n := newNewHub(t)
		id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
		if err := change(filepath.Join(n.root, "alpha")); err != nil {
			t.Fatal(err)
		}
		if code, r := runVoiceID(n.h, id); code != 409 || r.Result != "changed" || len(n.launches) != 0 {
			t.Errorf("%s: %d %+v, launches %q", name, code, r, n.launches)
		}
	}
}

// The phone's New button and voice never launch together, either way round.
func TestVoiceNewAndPhoneLaunchOneAtATime(t *testing.T) {
	n := newNewHub(t)
	phone, h, launched := newSessionRemoteAt(t, n.root)
	n.launchMu = &phone.launchMu

	phone.launchMu.Lock()
	id, _ := proposeID(t, n.h, "new", "alpha", testBrief)
	if code, r := runVoiceID(n.h, id); code != 409 || r.Result != "busy" || len(n.launches) != 0 {
		t.Errorf("voice while the phone launches: %d %+v", code, r)
	}
	phone.launchMu.Unlock()

	newOnPhone := func() int {
		return remoteDo(t, h, http.MethodPost, "/api/remote/new", testRemoteToken, map[string]string{"query": "beta"}).Code
	}
	launch := n.launchFn
	n.launchFn = func(ctx context.Context, args []string) (string, error) {
		if code := newOnPhone(); code != http.StatusConflict || len(*launched) != 0 {
			t.Errorf("phone while voice launches: %d", code)
		}
		return launch(ctx, args)
	}
	// Only the launch is exclusive, not the wait after it.
	n.onSleep = func(slept time.Duration) {
		if slept == time.Second {
			if code := newOnPhone(); code != http.StatusOK {
				t.Errorf("phone while voice waits: %d", code)
			}
		}
		n.ready()
	}
	id, _ = proposeID(t, n.h, "new", "alpha", testBrief)
	_, r := runVoiceID(n.h, id)
	n.wantResult("voice", r, "brief sent", "alpha", "")
}

func TestVoiceNewWiring(t *testing.T) {
	t.Setenv("CLAUDEMUX_ENV", "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv(remoteTokenKey, remoteTestToken)
	cfg := defaultConfig()
	cfg.Web.Listen = "127.0.0.1:0"
	cfg.Web.Control = true
	cfg.Remote.Enabled = true
	cfg.Summary.Enabled = false
	cfg.Summary.APIKeyFile = filepath.Join(t.TempDir(), "env")
	cfg.Launch.ProjectDirs = []string{"/p"}
	w, err := startSwitchboardWeb(cfg, func() (string, error) { return "", errors.New("unused") }, func() (webAllow, error) { return webAllow{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.stop()
	if w.remote.launchMu != &w.phone.launchMu || !reflect.DeepEqual(w.remote.projectDirs, []string{"/p"}) {
		t.Errorf("launch lock shared: %v, dirs %q", w.remote.launchMu == &w.phone.launchMu, w.remote.projectDirs)
	}
}

func TestVoiceNewLogLeavesBriefOut(t *testing.T) {
	got := voiceRunLogText(voiceProposal{Kind: "new", Lines: []string{"PROJECT alpha /p/alpha", "BRIEF secret"}})
	if got != "PROJECT alpha /p/alpha" {
		t.Errorf("logged %q", got)
	}
}

func TestVoiceCmdNew(t *testing.T) {
	for _, c := range []struct {
		verb      string
		args      []string
		code      int
		body      string
		exit      int
		out, errs string
	}{
		{"propose", []string{"new", "twin", "b"}, 409, `{"result":"which_project","lines":["PROJECT twin /p/a\u001b/twin","PROJECT Twin /p/b/Twin"]}`, 1,
			"PROJECT twin /p/a/twin\nPROJECT Twin /p/b/Twin\n", "ondeck voice: refused (which_project)\n"},
		{"run", []string{"abc234"}, 200, `{"result":"brief sent","session":"alpha-2"}`, 0, "STARTED alpha-2, BRIEF SENT\n", ""},
		{"run", []string{"abc234"}, 200, `{"result":"brief not sent","session":"alpha","note":"it asks\nX"}`, 0, "STARTED alpha, BRIEF NOT SENT: it asksX\n", ""},
		{"run", []string{"abc234"}, 200, `{"result":"brief typed, not submitted","session":"alpha"}`, 0, "STARTED alpha, BRIEF TYPED, NOT SUBMITTED\n", ""},
		{"brief", []string{"abc234"}, 200, `{"result":"brief sent"}`, 0, "BRIEF SENT\n", ""},
		{"brief", []string{"abc234"}, 200, `{"result":"brief not sent","note":"why"}`, 0, "BRIEF NOT SENT: why\n", ""},
		{"brief", []string{"abc234"}, 409, `{"result":"expired"}`, 1, "", "ondeck voice: refused (expired)\n"},
	} {
		vc, path, got := voiceStub(t, c.code, c.body)
		code, out, errs := runVoiceVerb(vc, c.verb, c.args...)
		if code != c.exit || out != c.out || errs != c.errs {
			t.Errorf("%s %s: code %d out %q err %q", c.verb, c.body, code, out, errs)
		}
		if *path != "/remote/voice/"+c.verb || c.verb == "brief" && got["id"] != "abc234" {
			t.Errorf("%s sent %s %v", c.verb, *path, got)
		}
	}
	for _, args := range [][]string{{"brief"}, {"brief", "a", "b"}, {"propose", "new"}, {"propose", "new", "alpha"}, {"propose", "new", "alpha", "fix", "it"}} {
		var out, errb strings.Builder
		if code := runVoice(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "propose new PROJECT 'BRIEF' | run ID | brief ID") {
			t.Errorf("%q: %d %q", args, code, errb.String())
		}
	}
}
