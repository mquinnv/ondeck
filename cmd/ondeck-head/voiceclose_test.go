package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const closeLine = "CLOSE their wrap-ups finished clean; this closes "

// closeFleet is a hub whose sessions web and api-2 have both finished their
// wrap-up. Each head answers an endclean by ending its session, or with the
// verdict set for it.
type closeFleet struct {
	hub  *remoteHub
	h    http.Handler
	last string // the transcript both sessions ended on

	mu      sync.Mutex
	panes   *fakeVoiceTmux
	verdict map[string]string // head -> what it answers instead of ending
	stamps  map[string]string // head -> its request's stamp
	verbs   map[string]string
	drafts  map[string]string // claude pane -> what its prompt holds
	asked   func()            // called for each endclean, outside mu
	silent  string            // a tmux command that gets no answer about web
}

var closeHeads = map[string]string{"web": "%9", "api-2": "%19"}

func newCloseFleet(t *testing.T) *closeFleet {
	t.Helper()
	wait, poll := voiceEndWait, voiceEndPoll
	voiceEndWait, voiceEndPoll = 100*time.Millisecond, time.Millisecond
	t.Cleanup(func() { voiceEndWait, voiceEndPoll = wait, poll })
	hub, h, ft, _ := tmuxHub(t)
	f := &closeFleet{hub: hub, h: h, panes: ft, verdict: map[string]string{}, stamps: map[string]string{}, verbs: map[string]string{}, drafts: map[string]string{}}
	ft.panes = append(ft.panes,
		voiceTarget{session: "web", sid: "$3", wid: "@3", winIndex: "0", winName: "main", pane: "%9", pid: "900", program: "ondeck-head"},
		voiceTarget{session: "api-2", sid: "$2", wid: "@2", winIndex: "0", winName: "main", pane: "%19", pid: "901", program: "ondeck-head"})
	f.last = filepath.Join(t.TempDir(), "s.jsonl")
	f.says(t, "All done.")
	hub.transcriptFn = func(string) (string, bool) { return f.last, true }
	hub.gather = func(s swSession) (remoteInputs, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		raw := boxScreen("❯\u00a0" + f.drafts[s.ClaudePane])
		return remoteInputs{Sess: s, Capture: stripLines(raw), CaptureE: raw, VimMode: true}, nil
	}
	hub.tmuxFn = f.tmux
	f.show(f.sess("web"), f.sess("api-2"))
	return f
}

func (f *closeFleet) says(t *testing.T, text string) {
	t.Helper()
	line := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	if err := os.WriteFile(f.last, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *closeFleet) sess(name string) swSession {
	s := idle(name, map[string]string{"web": "%3", "api-2": "%2"}[name])
	s.HeadPane, s.Closing = closeHeads[name], "ready"
	return s
}

func (f *closeFleet) with(name string, change func(*swSession)) swSession {
	s := f.sess(name)
	change(&s)
	return s
}

// closes has the session closed by someone else.
func (f *closeFleet) closes(name string) {
	f.panes.mu.Lock()
	defer f.panes.mu.Unlock()
	f.panes.panes = slices.DeleteFunc(f.panes.panes, func(p voiceTarget) bool { return p.session == name })
}

func (f *closeFleet) show(sessions ...swSession) { showWrap(f.hub, sessions...) }

func (f *closeFleet) tmux(ctx context.Context, args ...string) (voiceTmuxOut, error) {
	f.mu.Lock()
	silent := f.silent
	f.mu.Unlock()
	switch {
	case silent != "" && args[0] == silent && slices.ContainsFunc(args, func(a string) bool { return a == "$3" || strings.HasPrefix(a, "=web:") }):
		return voiceTmuxOut{Exit: 1, Err: "lost server\n"}, nil
	case args[0] == "set-option":
		if f.asked != nil {
			f.asked()
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for name, head := range closeHeads {
			if !slices.Contains(args, head) {
				continue
			}
			w := strings.Fields(args[len(args)-1])
			f.verbs[name], f.stamps[head] = w[0], w[1]
			if f.verdict[name] == "" {
				f.closes(name)
			}
		}
		return voiceTmuxOut{}, nil
	case args[0] == "show-options":
		f.mu.Lock()
		defer f.mu.Unlock()
		for name, head := range closeHeads {
			if slices.Contains(args, head) && strings.Contains(f.verdict[name], " ") {
				return voiceTmuxOut{Out: f.stamps[head] + " " + f.verdict[name] + "\n"}, nil
			}
		}
		return voiceTmuxOut{}, nil
	case args[0] == "display-message" && args[len(args)-1] == "#{pane_in_mode}":
		return voiceTmuxOut{Out: "0\n"}, nil
	case args[0] == "has-session" && len(args) == 3:
		f.panes.mu.Lock()
		defer f.panes.mu.Unlock()
		for _, p := range f.panes.panes {
			if p.sid == args[2] {
				return voiceTmuxOut{}, nil
			}
		}
		return voiceTmuxOut{Exit: 1, Err: "can't find session: " + args[2] + "\n"}, nil
	}
	return f.panes.call(ctx, args...)
}

// holds has the phone remote hold side for the session name.
func (f *closeFleet) holds(name string, side voiceSide) {
	f.hub.sideFn = func(s swSession) voiceSide {
		if s.Name == name {
			return side
		}
		return voiceSide{}
	}
}

func TestVoiceCloseSeveral(t *testing.T) {
	f := newCloseFleet(t)
	id, lines := proposeID(t, f.h, "close", "web", "api-2", "web")
	want := []string{"TARGET web (web)", "TARGET api-2 (api two)", closeLine + "2 sessions"}
	if !slices.Equal(lines, want) {
		t.Errorf("lines %q, want %q", lines, want)
	}
	if len(f.verbs) != 0 {
		t.Errorf("proposing asked %v", f.verbs)
	}
	if code, r := runVoiceID(f.h, id); code != 200 || r != (voiceRunResult{Result: "ended", Note: "web, api-2"}) {
		t.Errorf("%d %+v", code, r)
	}
	if f.verbs["web"] != "endclean" || f.verbs["api-2"] != "endclean" {
		t.Errorf("asked %v", f.verbs)
	}
	if _, r := runVoiceID(f.h, id); r.Result != "expired" {
		t.Errorf("a second run: %+v", r)
	}
}

func TestVoiceCloseNeedsHisYes(t *testing.T) {
	f := newCloseFleet(t)
	f.hub.spokeFn = func(time.Time) (bool, error) { return false, nil }
	if d, _ := f.hub.proposeClose(context.Background(), []string{"web"}); d.run == nil || d.standing != nil || d.unasked {
		t.Errorf("a standing permission could cover it: %+v", d)
	}
	id, _ := proposeID(t, f.h, "close", "web", "api-2")
	if _, r := runVoiceID(f.h, id); r.Result != "no_yes" || len(f.verbs) != 0 {
		t.Errorf("%+v, asked %v", r, f.verbs)
	}
}

// Whatever keeps web from being clean leaves it out, and api-2 goes on alone.
func TestVoiceCloseLeavesOut(t *testing.T) {
	for _, c := range []struct {
		name, refusal, why string
		change             func(*swSession)
		do                 func(*closeFleet)
	}{
		{name: "not wrapped up", refusal: "not_ready", why: "it has not been wrapped up", change: func(s *swSession) { s.Closing = "" }},
		{name: "wrapping up", refusal: "not_ready", why: "wrapping up", change: func(s *swSession) { s.Closing = "wrapup"; s.State = "Thinking" }},
		{name: "stopped short", refusal: "not_ready", why: "its wrap-up stopped before it was clean; show says why", change: func(s *swSession) { s.Closing = "blocked" }},
		{name: "unchecked", refusal: "not_ready", why: "its wrap-up ended without a check that its work is safe; wrap it up to check", change: func(s *swSession) { s.ClosingUnchecked = true }},
		{name: "a task still runs", refusal: "not_ready", why: "it is idle, one background task running", change: func(s *swSession) { s.State = "Background:1" }},
		{name: "asleep", refusal: "asleep", why: "it is asleep", change: func(s *swSession) { s.Sleeping = true }},
		{name: "codex", refusal: "desk", why: "it can only be closed at the desk", change: func(s *swSession) { s.Codex = true }},
		{name: "the conductor", refusal: "desk", why: "it can only be closed at the desk", change: func(s *swSession) { s.VoiceConductor = true }},
		{name: "unknown", refusal: "gone", why: "there is no session of that name", change: func(s *swSession) { s.Name = "webs" }},
		{name: "a draft", refusal: "not_ready", why: "It has unsent text in its prompt.", do: func(f *closeFleet) { f.drafts["%3"] = "half a thought" }},
		{name: "an unreadable prompt", refusal: "not_ready", why: "Its prompt couldn't be read.", do: func(f *closeFleet) {
			read := f.hub.gather
			f.hub.gather = func(s swSession) (remoteInputs, error) {
				if s.Name == "web" {
					return remoteInputs{Sess: s, Capture: "$ ", CaptureE: "$ "}, nil
				}
				return read(s)
			}
		}},
		{name: "its last message can't be read", refusal: "not_ready", why: warnNoQuestion, do: func(f *closeFleet) {
			f.hub.transcriptFn = func(pane string) (string, bool) { return f.last, pane != "%3" }
		}},
		{name: "tmux doesn't find it", refusal: "gone", why: "tmux doesn't find it; check with list", do: func(f *closeFleet) { f.closes("web") }},
		{name: "another session has its name", refusal: "changed", why: "it has changed; check with list", change: func(s *swSession) { s.HeadPane = "%2" }},
		{name: "a message on the phone", refusal: "not_ready", why: "A message from the phone is still waiting to go to it.", do: func(f *closeFleet) {
			f.holds("web", voiceSide{messages: []string{"m"}})
		}},
		{name: "set aside on the phone", refusal: "not_ready", why: "A question it asked is set aside on the phone, still open.", do: func(f *closeFleet) {
			f.holds("web", voiceSide{questions: []string{"q"}})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCloseFleet(t)
			web := f.sess("web")
			if c.change != nil {
				c.change(&web)
			}
			f.show(web, f.sess("api-2"))
			if c.do != nil {
				c.do(f)
			}
			id, lines := proposeID(t, f.h, "close", "web", "api-2")
			want := []string{"TARGET api-2 (api two)", closeLine + "1 session", "LEFT OUT web (web): " + c.why}
			if !slices.Equal(lines, want) {
				t.Errorf("lines %q, want %q", lines, want)
			}
			if _, r := runVoiceID(f.h, id); r != (voiceRunResult{Result: "ended", Note: "api-2"}) || f.verbs["web"] != "" {
				t.Errorf("%+v, asked %v", r, f.verbs)
			}
			if got := proposeRefused(t, f.h, "close", "web"); got != c.refusal {
				t.Errorf("alone: refused %q, want %q", got, c.refusal)
			}
		})
	}
}

// A question may be all that tells a finished wrap-up from one that waits.
func TestVoiceCloseQuestion(t *testing.T) {
	f := newCloseFleet(t)
	f.says(t, "Shall I delete the branch?")
	rec := postVoice(f.h, "propose", map[string]any{"kind": "close", "args": []string{"web", "api-2"}})
	if got := voiceResultOf(rec.Code, rec.Body.Bytes()); rec.Code != 409 || got != "not_ready" || strings.Count(rec.Body.String(), "LEFT OUT") != 2 {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// With every one left out, the refusal is theirs when they share one.
func TestVoiceCloseAllLeftOut(t *testing.T) {
	asleep := func(s *swSession) { s.Sleeping = true }
	codex := func(s *swSession) { s.Codex = true }
	for _, c := range []struct {
		web, api func(*swSession)
		want     string
	}{{asleep, asleep, "asleep"}, {asleep, codex, "not_ready"}, {codex, asleep, "not_ready"}} {
		f := newCloseFleet(t)
		f.show(f.with("web", c.web), f.with("api-2", c.api))
		if got := proposeRefused(t, f.h, "close", "web", "api-2"); got != c.want {
			t.Errorf("refused %q, want %q", got, c.want)
		}
	}
}

// Each may take voiceEndWait, so one must not wait for the other.
func TestVoiceCloseSideBySide(t *testing.T) {
	f := newCloseFleet(t)
	voiceEndWait = 10 * time.Second
	var both sync.WaitGroup
	both.Add(2)
	met := make(chan struct{})
	go func() { both.Wait(); close(met) }()
	f.asked = func() {
		both.Done()
		select {
		case <-met:
		case <-time.After(3 * time.Second):
			t.Error("one waited for the other")
		}
	}
	id, _ := proposeID(t, f.h, "close", "web", "api-2")
	if _, r := runVoiceID(f.h, id); r.Result != "ended" {
		t.Errorf("%+v", r)
	}
}

// The log keeps all that was read out of a close: none of it is his.
func TestVoiceCloseLogText(t *testing.T) {
	lines := []string{"TARGET web (web)", closeLine + "1 session", "LEFT OUT api-2 (api two): it is asleep"}
	if got := voiceRunLogText(voiceProposal{Kind: "close", Lines: lines}); got != strings.Join(lines, "; ") {
		t.Errorf("%q", got)
	}
}

func TestVoiceCloseBadRequest(t *testing.T) {
	f := newCloseFleet(t)
	for _, args := range [][]string{{}, {""}, {"web", ""}, {"web", "--force"}} {
		if got := proposeRefused(t, f.h, "close", args...); got != "bad request" {
			t.Errorf("%q: %q", args, got)
		}
	}
}

// Each session is looked at again by itself: one that is no longer clean stays,
// and doesn't keep the other.
func TestVoiceCloseChanged(t *testing.T) {
	for _, c := range []struct {
		name, result, note string
		do                 func(*testing.T, *closeFleet)
	}{
		{"wrapped up again", "not all ended", "ended api-2; still open: web (it is at work again, or its wrap-up is not finished and clean any more)", func(_ *testing.T, f *closeFleet) {
			f.show(f.with("web", func(s *swSession) { s.Closing = "wrapup" }), f.sess("api-2"))
		}},
		{"a draft", "not all ended", "ended api-2; still open: web (something new came up since the read-back)", func(_ *testing.T, f *closeFleet) { f.drafts["%3"] = "wait" }},
		{"its head finds unsafe work", "not all ended", "ended api-2; still open: web (its work is not safe: unpushed in web)", func(_ *testing.T, f *closeFleet) {
			f.verdict["web"] = "refused its work is not safe: unpushed in web"
		}},
		{"its head is silent", "not all ended", "ended api-2; not confirmed: web (it is still there; check with list)", func(_ *testing.T, f *closeFleet) { f.verdict["web"] = "silent" }},
		{"both ask something", "failed", "still open: web (something new came up since the read-back), api-2 (something new came up since the read-back)", func(t *testing.T, f *closeFleet) {
			f.says(t, "One more thing: shall I?")
		}},
		{"one unsafe, one silent", "not confirmed", "still open: web (its work is not safe: x); not confirmed: api-2 (it is still there; check with list)", func(_ *testing.T, f *closeFleet) {
			f.verdict["web"], f.verdict["api-2"] = "refused its work is not safe: x", "silent"
		}},
		{"a message on the phone", "not all ended", "ended api-2; still open: web (something new came up since the read-back)", func(_ *testing.T, f *closeFleet) {
			f.holds("web", voiceSide{messages: []string{"m"}})
		}},
		{"closed by someone else", "ended", "api-2; already gone: web", func(_ *testing.T, f *closeFleet) { f.closes("web") }},
		{"closed by someone else, the other unsafe", "failed", "still open: api-2 (its work is not safe: x); already gone: web", func(_ *testing.T, f *closeFleet) {
			f.closes("web")
			f.verdict["api-2"] = "refused its work is not safe: x"
		}},
		{"no word from tmux on web", "not all ended", "ended api-2; not confirmed: web (it could not be checked)", func(_ *testing.T, f *closeFleet) {
			f.closes("web") // its name is gone, as after a rename
			f.silent = "has-session"
		}},
		{"closed during the last look", "ended", "api-2; already gone: web", func(_ *testing.T, f *closeFleet) {
			read := f.hub.gather
			f.hub.gather = func(s swSession) (remoteInputs, error) {
				if s.Name == "web" {
					f.closes("web")
					return remoteInputs{Sess: s, Capture: "$ ", CaptureE: "$ "}, nil
				}
				return read(s)
			}
		}},
		{"no word from tmux at the last look", "not all ended", "ended api-2; not confirmed: web (it could not be checked)", func(_ *testing.T, f *closeFleet) {
			read := f.hub.gather
			f.hub.gather = func(s swSession) (remoteInputs, error) {
				if s.Name == "web" {
					f.mu.Lock()
					defer f.mu.Unlock()
					f.silent = "has-session"
					return remoteInputs{Sess: s, Capture: "$ ", CaptureE: "$ "}, nil
				}
				return read(s)
			}
		}},
		{"closed, and its name taken", "ended", "api-2; already gone: web", func(t *testing.T, f *closeFleet) {
			f.closes("web")
			f.panes.mu.Lock()
			defer f.panes.mu.Unlock()
			f.panes.panes = append(f.panes.panes, voiceTarget{session: "web", sid: "$9", wid: "@9", winIndex: "0", winName: "main", pane: "%29", pid: "902", program: "claude"})
			t.Cleanup(func() {
				if f.verbs["web"] != "" {
					t.Errorf("the new session was asked: %v", f.verbs)
				}
			})
		}},
		{"another answer in flight", "not all ended", "ended api-2; still open: web (something else is being sent there)", func(_ *testing.T, f *closeFleet) {
			f.hub.mu.Lock()
			defer f.hub.mu.Unlock()
			f.hub.busy["web"] = true
		}},
		{"both closed by someone else", "gone", "", func(_ *testing.T, f *closeFleet) {
			f.closes("web")
			f.closes("api-2")
		}},
		{"both silent", "not confirmed", "not confirmed: web (it is still there; check with list), api-2 (it is still there; check with list)", func(_ *testing.T, f *closeFleet) {
			f.verdict["web"], f.verdict["api-2"] = "silent", "silent"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCloseFleet(t)
			id, _ := proposeID(t, f.h, "close", "web", "api-2")
			c.do(t, f)
			if _, r := runVoiceID(f.h, id); r != (voiceRunResult{Result: c.result, Note: c.note}) {
				t.Errorf("%+v, want %s: %s", r, c.result, c.note)
			}
		})
	}
}

func TestVoiceCmdClose(t *testing.T) {
	c, _, got := voiceStub(t, 200, `{"id":"abc234","lines":["TARGET web (web)"]}`)
	if code, out, errs := runVoiceVerb(c, "propose", "close", "web", "api-2"); code != 0 || out != "PROPOSAL abc234\nTARGET web (web)\n" || errs != "" {
		t.Errorf("%d %q %q", code, out, errs)
	}
	if args, _ := got["args"].([]any); got["kind"] != "close" || len(args) != 2 {
		t.Errorf("sent %v", got)
	}
	for _, args := range [][]string{{"propose", "close"}, {"propose", "close", "web", "--force"}, {"propose", "close", "--all"}} {
		var out, errb strings.Builder
		if code := runVoice(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "propose close NAME...") {
			t.Errorf("%q: %d %q", args, code, errb.String())
		}
	}
}
