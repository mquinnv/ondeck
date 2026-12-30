package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// wrapTmux stands in for the session web's options and the head that watches
// them. answer is that head: it is called with each request's stamp.
type wrapTmux struct {
	mu      sync.Mutex
	options map[string]string
	writes  [][]string
	reads   int
	answer  func(w *wrapTmux, stamp string)
	onRead  func(w *wrapTmux) // called before each read after the request
	readErr error
	write   func() (voiceTmuxOut, error)
}

func (w *wrapTmux) call(args []string) (voiceTmuxOut, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if args[0] == "show-options" {
		if len(w.writes) > 0 {
			if w.reads++; w.onRead != nil {
				w.onRead(w)
			}
		}
		if v := w.options[args[len(args)-1]]; v != "" && w.readErr == nil {
			return voiceTmuxOut{Out: v + "\n"}, nil
		}
		return voiceTmuxOut{}, w.readErr
	}
	w.writes = append(w.writes, args)
	if w.write != nil {
		return w.write()
	}
	delete(w.options, endResultOption)
	if w.answer != nil {
		w.answer(w, strings.Fields(args[len(args)-1])[1])
	}
	return voiceTmuxOut{}, nil
}

// wrapHub is a voice hub whose session web, with its head in %9, shows an
// empty prompt.
func wrapHub(t *testing.T) (*remoteHub, http.Handler, *wrapTmux, *fakeBox) {
	t.Helper()
	was, poll := voiceWrapWait, voiceWrapPoll
	voiceWrapWait, voiceWrapPoll = 60*time.Millisecond, time.Millisecond
	t.Cleanup(func() { voiceWrapWait, voiceWrapPoll = was, poll })
	hub, h, _, b, _ := clearHub(t, "")
	w := &wrapTmux{options: map[string]string{}}
	rest := hub.tmuxFn
	hub.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		if args[0] == "show-options" || args[0] == "set-option" {
			if len(args) < 4 || !slices.Contains(args, "%9") {
				t.Errorf("not aimed at the head: %q", args)
			}
			if err := ctx.Err(); err != nil {
				return voiceTmuxOut{}, err
			}
			return w.call(args)
		}
		return rest(ctx, args...)
	}
	showWrap(hub, wrapSess())
	return hub, h, w, b
}

func wrapSess() swSession {
	s := idle("web", "%3")
	s.HeadPane = "%9"
	return s
}

func showWrap(hub *remoteHub, sessions ...swSession) {
	hub.fleet.publish(swSnapshot{Lobby: "deck", Sessions: sessions}, RateLimits{}, false, nil, remoteT0)
}

func postWrap(t *testing.T, h http.Handler, name string) (int, voiceRunResult) {
	t.Helper()
	return postMemory(t, &proposeHub{h: h}, "wrap", map[string]string{"session": name})
}

func TestVoiceWrapRefusals(t *testing.T) {
	hub, h, w, b := wrapHub(t)
	change := func(f func(*swSession)) swSession {
		s := wrapSess()
		f(&s)
		return s
	}
	for _, c := range []struct {
		name         string
		sess         swSession
		rows, screen string
		code         int
		result, note string
	}{
		{"unknown", idle("other", "%2"), "", "", 404, "gone", ""},
		{"sleeping", change(func(s *swSession) { s.Sleeping = true }), "", "", 409, "asleep", ""},
		{"the conductor", change(func(s *swSession) { s.VoiceConductor = true }), "", "", 409, "desk", ""},
		{"no head", change(func(s *swSession) { s.HeadPane = "" }), "", "", 200, "failed", "it has no status pane to ask"},
		{"codex", change(func(s *swSession) { s.Codex = true }), "", "", 200, "failed", "Codex sessions are wrapped up at the desk"},
		{"codex with no head", change(func(s *swSession) { s.Codex, s.HeadPane = true, "" }), "", "", 200, "failed", "Codex sessions are wrapped up at the desk"},
		{"draft", wrapSess(), "half a thought", "", 409, "draft", ""},
		{"no prompt", wrapSess(), "", "$ ", 409, "unreadable", ""},
	} {
		showWrap(hub, c.sess)
		b.rows, b.screen = []string{c.rows}, c.screen
		code, r := postWrap(t, h, "web")
		if code != c.code || r.Result != c.result || r.Note != c.note {
			t.Errorf("%s: %d %+v, want %d %s %q", c.name, code, r, c.code, c.result, c.note)
		}
		if len(w.writes) != 0 || len(b.keys) != 0 {
			t.Fatalf("%s: wrote %q, pressed %q", c.name, w.writes, b.keys)
		}
	}
	b.rows, b.screen = []string{""}, ""
	showWrap(hub, wrapSess())
	if code, r := postWrap(t, h, ""); code != 400 || r.Result != "bad request" {
		t.Errorf("no name: %d %+v", code, r)
	}
	hub.claimPane(wrapSess())
	if code, r := postWrap(t, h, "web"); code != 409 || r.Result != "busy" {
		t.Errorf("while something else types there: %d %+v", code, r)
	}
	hub.releaseAnswer(wrapSess())
	w.readErr = errors.New("no server")
	if _, r := postWrap(t, h, "web"); r.Result != "failed" || len(w.writes) != 0 {
		t.Errorf("closing unknown: %+v, wrote %q", r, w.writes)
	}
}

func TestVoiceWrapAnswers(t *testing.T) {
	set := func(option, value string) func(*wrapTmux, string) {
		return func(w *wrapTmux, _ string) { w.options[option] = value }
	}
	verdict := func(kind endVerdict, reason string) func(*wrapTmux, string) {
		return func(w *wrapTmux, stamp string) {
			w.options[endResultOption] = stamp + " " + string(kind) + " " + reason
		}
	}
	const silent = "its status pane did not answer; check with list"
	for _, c := range []struct {
		name, before string
		answer       func(*wrapTmux, string)
		onRead       func(*wrapTmux)
		result, note string
	}{
		{name: "wrapup", answer: set(closingOption, "wrapup"), result: "wrapping up"},
		{name: "blocked", answer: set(closingOption, "blocked"), result: "wrapping up"},
		{name: "ready", answer: set(closingOption, "ready"), result: "wrapping up"},
		{name: "back from a gate that proved nothing", before: closingUnchecked, answer: set(closingOption, "wrapup"), result: "wrapping up"},
		{name: "back from ready", before: "ready", answer: set(closingOption, "wrapup"), result: "wrapping up"},
		{name: "later", onRead: func(w *wrapTmux) {
			if w.reads == 7 {
				w.options[closingOption] = "wrapup"
			}
		}, result: "wrapping up"},
		{name: "refused", answer: verdict(endVerdictRefused, "claude is still starting"), result: "failed", note: "claude is still starting"},
		{name: "refused while under way", before: "blocked", answer: verdict(endVerdictRefused, "a wrap-up is already under way"),
			result: "failed", note: "a wrap-up is already under way"},
		// The head takes the request, then its typing fails.
		{name: "failed while the phase moved", answer: func(w *wrapTmux, stamp string) {
			w.options[closingOption] = "wrapup"
			w.options[endResultOption] = stamp + " failed there is unsent text in its prompt"
		}, result: "failed", note: "there is unsent text in its prompt"},
		{name: "failed between the reads", onRead: func(w *wrapTmux) {
			if w.reads == 2 {
				_, stamp, _ := strings.Cut(w.writes[0][len(w.writes[0])-1], " ")
				w.options[closingOption] = "wrapup"
				w.options[endResultOption] = stamp + " failed no claude pane"
			}
		}, result: "failed", note: "no claude pane"},
		{name: "an older verdict", answer: func(w *wrapTmux, _ string) {
			w.options[endResultOption] = "1754700000000000000 refused not ready"
		}, result: "not confirmed", note: silent},
		{name: "an older verdict, then an answer", answer: func(w *wrapTmux, _ string) {
			w.options[endResultOption] = "1754700000000000000 refused not ready"
			w.options[closingOption] = "wrapup"
		}, result: "wrapping up"},
		{name: "an older head", result: "not confirmed", note: silent},
		{name: "wrapup from before", before: "wrapup", result: "not confirmed", note: silent},
		{name: "blocked from before", before: "blocked", result: "not confirmed", note: silent},
		{name: "ready from before", before: "ready", result: "not confirmed", note: silent},
		// A wrap-up that was under way moving on by itself is no answer: a
		// head that knows the verb refuses it then.
		{name: "blocked from before, then ready", before: "blocked", answer: set(closingOption, "ready"), result: "not confirmed", note: silent},
		{name: "ending", answer: set(closingOption, "exiting"), result: "not confirmed", note: silent},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, h, w, _ := wrapHub(t)
			w.options[closingOption], w.answer, w.onRead = c.before, c.answer, c.onRead
			code, r := postWrap(t, h, "web")
			if code != 200 || r.Result != c.result || r.Note != c.note {
				t.Errorf("%d %+v, want %s %q", code, r, c.result, c.note)
			}
			if len(w.writes) != 1 {
				t.Fatalf("wrote %q", w.writes)
			}
			verb, stamp, _ := strings.Cut(w.writes[0][len(w.writes[0])-1], " ")
			want := []string{"set-option", "-t", "%9", "-u", endResultOption, ";",
				"set-option", "-t", "%9", endRequestOption, "wrapclean " + stamp}
			if verb != "wrapclean" || !reflect.DeepEqual(w.writes[0], want) {
				t.Errorf("wrote %q", w.writes[0])
			}
		})
	}
}

// tmux refusing the request is a failure; one cut off may have landed.
func TestVoiceWrapWriteFails(t *testing.T) {
	for _, c := range []struct {
		out    voiceTmuxOut
		err    error
		result string
	}{
		{voiceTmuxOut{Exit: 1, Err: "no such pane: %9"}, nil, "failed"},
		{voiceTmuxOut{}, errors.New("no tmux"), "failed"},
		{voiceTmuxOut{}, context.DeadlineExceeded, "not confirmed"},
	} {
		_, h, w, _ := wrapHub(t)
		w.write = func() (voiceTmuxOut, error) { return c.out, c.err }
		if _, r := postWrap(t, h, "web"); r.Result != c.result || r.Note == "" {
			t.Errorf("%+v %v: %+v, want %s", c.out, c.err, r, c.result)
		}
	}
}

func TestVoiceWrapEndsWithItsRequest(t *testing.T) {
	hub, h, w, _ := wrapHub(t)
	voiceWrapWait = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.onRead = func(w *wrapTmux) {
		if !hub.voiceActing() {
			t.Error("the lobby could restart meanwhile")
		}
		if w.reads == 3 {
			cancel()
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		serve(h, remoteReq("POST", "/remote/voice/wrap", `{"session":"web"}`, remoteTestToken).WithContext(ctx))
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting after the caller had gone")
	}
	if w.reads < 3 {
		t.Errorf("only %d reads: it never waited", w.reads)
	}
	if hub.voiceActing() || !hub.claimPane(wrapSess()) {
		t.Error("something is still held")
	}
}

// The server's own write timeout and the client's usual one are both shorter
// than a wrap-up's checks and wait can be.
func TestVoiceWrapOutlastsTimeouts(t *testing.T) {
	_, h, _, _ := wrapHub(t)
	voiceWrapWait = 400 * time.Millisecond
	srv := httptest.NewUnstartedServer(h)
	srv.Config.WriteTimeout = 100 * time.Millisecond
	srv.Start()
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: remoteTestToken, http: &http.Client{Timeout: 200 * time.Millisecond}}
	code, out, errs := runVoiceVerb(c, "wrap", "web")
	if want := "NOT CONFIRMED: its status pane did not answer; check with list\n"; code != 0 || out != want || errs != "" {
		t.Errorf("%d %q %q", code, out, errs)
	}
}

func TestVoiceClosingText(t *testing.T) {
	for _, c := range []struct{ closing, state, want string }{
		{"", "Idle", ""},
		{"wrapup", "Thinking", "wrapping up"},
		{"wrapup", "Asking", "its wrap-up is asking something"},
		{"wrapup", "Awaiting", "its wrap-up is asking something"},
		{"wrapup", "Tool:AskUserQuestion", "its wrap-up is asking something"},
		{"wrapup", "Tool:Bash", "wrapping up"},
		{"ready", "Asking", "wrap-up finished, ready to end"},
		{"blocked", "Tool:AskUserQuestion", "its wrap-up is asking something"},
		{"blocked", "Asking", "its wrap-up is asking something"},
		{"blocked", "Awaiting", "its wrap-up is asking something"},
		{"blocked", "Idle", "its wrap-up stopped before it was clean; show says why"},
		{"ready", "Idle", "wrap-up finished, ready to end"},
		{"exiting", "Idle", "ending"},
		{"direct", "Idle", "waiting for a second X at the desk"},
		{"someday", "Idle", "closing"},
	} {
		if got := voiceClosingText(c.closing, c.state, false); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.closing, c.state, got, c.want)
		}
	}
}

func TestVoiceViewsSayClosing(t *testing.T) {
	hub, h, _, _ := wrapHub(t)
	s := wrapSess()
	s.Closing = "ready"
	showWrap(hub, s)
	const text = "wrap-up finished, ready to end"
	for _, path := range []string{"/remote/voice/next", "/remote/voice/show?session=web"} {
		if v := getVoice(t, h, path); v.Detail == nil || v.Closing != text {
			t.Errorf("%s: %+v", path, v)
		}
	}
	rec := serve(h, remoteReq("GET", "/remote/fleet", "", remoteTestToken))
	if !strings.Contains(rec.Body.String(), `"closing":"`+text+`"`) {
		t.Errorf("fleet: %s", rec.Body)
	}
	showWrap(hub, wrapSess())
	for _, path := range []string{"/remote/voice/next", "/remote/voice/show?session=web", "/remote/fleet"} {
		if rec := serve(h, remoteReq("GET", path, "", remoteTestToken)); strings.Contains(rec.Body.String(), "closing") {
			t.Errorf("%s with nothing closing: %s", path, rec.Body)
		}
	}
}

// The request and the two reads against a private tmux server: a session
// option is read back through the head's pane, and one that is unset is "".
func TestVoiceEndRequestAgainstRealTmux(t *testing.T) {
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	t.Setenv("TMUX", "")
	sock := filepath.Join(t.TempDir(), "s")
	hub, _, _ := voiceTestHub(t, nil, newFakeRemote())
	hub.tmuxFn = voiceTmuxOn("-S", sock)
	ctx := context.Background()
	if out, err := exec.Command(bin, "-S", sock, "-f", "/dev/null", "new-session", "-d", "-s", "alpha", "sleep 600").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Cleanup(func() { exec.Command(bin, "-S", sock, "kill-server").Run() })
	must := func(args ...string) string {
		t.Helper()
		out, err := hub.tmuxFn(ctx, args...)
		if err != nil || out.Exit != 0 {
			t.Fatalf("%q: %v %+v", args, err, out)
		}
		return strings.TrimSpace(out.Out)
	}
	pane := must("display-message", "-p", "-t", "alpha:", "#{pane_id}")

	if v, err := hub.headOption(ctx, pane, closingOption); v != "" || err != nil {
		t.Errorf("unset: %q %v", v, err)
	}
	must("set-option", "-t", pane, closingOption, "blocked")
	if v, err := hub.headOption(ctx, pane, closingOption); v != "blocked" || err != nil {
		t.Errorf("set: %q %v", v, err)
	}
	must("set-option", "-t", pane, endResultOption, "1754700000000000000 refused not ready")
	stamp, err := hub.requestEnd(ctx, pane, endVerbWrapClean, endSeen{})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := hub.headOption(ctx, pane, endRequestOption); v != "wrapclean "+stamp {
		t.Errorf("request %q, stamp %s", v, stamp)
	}
	if v, _ := hub.headOption(ctx, pane, endResultOption); v != "" {
		t.Errorf("the old verdict stayed: %q", v)
	}
	must("set-option", "-t", pane, endResultOption, stamp+` refused it's "busy" $now`)
	if verdict, reason, ok := hub.endVerdictFor(ctx, pane, stamp); !ok || verdict != endVerdictRefused || reason != `it's "busy" $now` {
		t.Errorf("verdict %q %q %v", verdict, reason, ok)
	}
	if _, _, ok := hub.endVerdictFor(ctx, pane, "1754700000000000001"); ok {
		t.Error("took another request's verdict")
	}
	if _, err := hub.requestEnd(ctx, "%99", endVerbWrapClean, endSeen{}); err == nil {
		t.Error("a request to a pane that is gone went through")
	}
	if _, err := hub.requestEnd(ctx, "", endVerbWrapClean, endSeen{}); err == nil {
		t.Error("a request to no pane went through")
	}
}
