package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	sleepLine    = "SLEEP this closes the session; it can be woken later"
	transferLine = "TRANSFER to work; this closes the session here and carries it on there"
)

// manageCalls records what the lobby and transfer were asked for.
type manageCalls struct {
	mu        sync.Mutex
	asked     []string
	err       error // the lobby's answer
	line      string
	transErr  error
	transGate chan struct{} // holds a transfer until closed
}

func (c *manageCalls) add(parts ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, strings.Join(parts, "|"))
}

func (c *manageCalls) got() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked)
}

func onOff(b bool, on string) string {
	if b {
		return on
	}
	return ""
}

// manageHub is endHub for the session web at rest on the account home, with a
// lobby and a transfer that only record.
func manageHub(t *testing.T) (*remoteHub, http.Handler, *endTmux, *fakeBox, *manageCalls) {
	t.Helper()
	hub, h, e, b := endHub(t)
	c := &manageCalls{line: "transferred web → web (work)"}
	hub.setSleepWakeFns(func(name, reason string, edit bool) error {
		c.add("sleep", name, reason, onOff(edit, "edit"))
		if c.err == nil {
			e.drop()
		}
		return c.err
	}, func(name, note string, undefer bool) error {
		c.add("wake", name, note, onOff(undefer, "undefer"))
		return c.err
	})
	hub.claude = ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{
		"home": {}, "work": {ConfigDir: "/w"}, "alt": {ConfigDir: "/a"}}}
	hub.transferFn = func(name, account string, codex bool, client string) (string, error) {
		c.add("transfer", name, account, onOff(codex, "codex"), client)
		if c.transGate != nil {
			<-c.transGate
		}
		return c.line, c.transErr
	}
	showWrap(hub, wrapSess())
	return hub, h, e, b, c
}

func wrapSessWith(f func(*swSession)) swSession {
	s := wrapSess()
	f(&s)
	return s
}

// postManage posts to a route of its own and returns how it ended.
func postManage(t *testing.T, h http.Handler, path string, body map[string]any) (int, voiceRunResult) {
	t.Helper()
	rec := postVoice(h, path, body)
	var r voiceRunResult
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("%s: %d %q", path, rec.Code, rec.Body)
	}
	return rec.Code, r
}

func TestVoiceSleepAndTransferRefusals(t *testing.T) {
	hub, h, e, _, c := manageHub(t)
	for _, tc := range []struct {
		name            string
		sess            swSession
		sleep, transfer string
	}{
		{"at rest", wrapSess(), "", ""},
		{"unknown", idle("other", "%2"), "gone", "gone"},
		{"sleeping", wrapSessWith(func(s *swSession) { s.Sleeping = true }), "asleep", "asleep"},
		{"the conductor", wrapSessWith(func(s *swSession) { s.VoiceConductor = true }), "desk", "desk"},
		{"codex", wrapSessWith(func(s *swSession) { s.Codex = true }), "", "codex"},
		{"no head", wrapSessWith(func(s *swSession) { s.HeadPane = "" }), "", ""},
		{"a head in another session", wrapSessWith(func(s *swSession) { s.HeadPane = "%2" }), "changed", "changed"},
		{"thinking", wrapSessWith(func(s *swSession) { s.State = "Thinking" }), "busy", ""},
		{"starting", wrapSessWith(func(s *swSession) { s.State = "Starting" }), "busy", ""},
		{"asking", wrapSessWith(func(s *swSession) { s.State = "Asking" }), "busy", ""},
	} {
		showWrap(hub, tc.sess)
		if got := proposeRefused(t, h, "sleep", "web"); got != tc.sleep {
			t.Errorf("%s, sleep: %q, want %q", tc.name, got, tc.sleep)
		}
		if got := proposeRefused(t, h, "transfer", "web", "work"); got != tc.transfer {
			t.Errorf("%s, transfer: %q, want %q", tc.name, got, tc.transfer)
		}
	}
	showWrap(hub, wrapSess())
	long := strings.Repeat("é", remoteDeferReasonMaxRunes)
	for _, tc := range []struct {
		want, kind string
		args       []string
	}{
		{"bad request", "sleep", nil},
		{"bad request", "sleep", []string{""}},
		{"bad request", "sleep", []string{"web", "a", "b"}},
		{"unsafe", "sleep", []string{"web", "a\x1bb"}},
		{"long", "sleep", []string{"web", long + "é"}},
		{"", "sleep", []string{"web", long}},
		{"bad request", "transfer", []string{"web"}},
		{"bad request", "transfer", []string{"", "work"}},
		{"bad request", "transfer", []string{"web", "work", "x"}},
	} {
		if got := proposeRefused(t, h, tc.kind, tc.args...); got != tc.want {
			t.Errorf("%s %q: %q, want %q", tc.kind, tc.args, got, tc.want)
		}
	}
	// ondeck transfer would read these names as flags of its own.
	for _, name := range []string{"-a", "--follow", "--codex"} {
		showWrap(hub, wrapSessWith(func(s *swSession) { s.Name = name }))
		if got := proposeRefused(t, h, "transfer", name, "work"); got != "bad request" {
			t.Errorf("a session called %s: %q", name, got)
		}
	}
	if len(c.got()) != 0 || len(e.writes) != 0 {
		t.Errorf("proposing asked %q, wrote %q", c.got(), e.writes)
	}
}

func TestVoiceTransferWhichAccount(t *testing.T) {
	hub, h, _, _, _ := manageHub(t)
	for _, tc := range []struct {
		on, account string
		want        []string // nil when it is taken
	}{
		{"", "home", []string{"ACCOUNT alt", "ACCOUNT work", "ACCOUNT codex"}},
		{"", "Work", []string{"ACCOUNT alt", "ACCOUNT work", "ACCOUNT codex"}},
		{"", ":codex", []string{"ACCOUNT alt", "ACCOUNT work", "ACCOUNT codex"}},
		{"", "", []string{"ACCOUNT alt", "ACCOUNT work", "ACCOUNT codex"}},
		{"work", "work", []string{"ACCOUNT alt", "ACCOUNT home", "ACCOUNT codex"}},
		{"work", "home", nil},
		{"", "codex", nil},
	} {
		showWrap(hub, wrapSessWith(func(s *swSession) { s.Account = tc.on }))
		rec := postVoice(h, "propose", map[string]any{"kind": "transfer", "args": []string{"web", tc.account}})
		var v struct {
			Result string
			Lines  []string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		if tc.want == nil {
			if rec.Code != 200 {
				t.Errorf("%q to %q: %d %+v", tc.on, tc.account, rec.Code, v)
			}
		} else if rec.Code != 409 || v.Result != "which_account" || !slices.Equal(v.Lines, tc.want) {
			t.Errorf("%q to %q: %d %+v", tc.on, tc.account, rec.Code, v)
		}
	}
}

func TestVoiceSleepAndTransferLines(t *testing.T) {
	hub, h, _, b, _ := manageHub(t)
	hub.nowFn = func() time.Time { return grantT0 } // 4:30 PM
	check := func(want []string, kind string, args ...string) {
		t.Helper()
		if _, lines := proposeID(t, h, kind, args...); !slices.Equal(lines, want) {
			t.Errorf("%s %q: %q, want %q", kind, args, lines, want)
		}
	}
	check([]string{endTarget, sleepLine}, "sleep", "web")
	check([]string{endTarget, sleepLine, "REASON until Wed Dec 30 3:00 PM · on Ana"}, "sleep", "web", " until 3pm ·\ton Ana\n")
	check([]string{endTarget, sleepLine, "REASON until Tue Dec 29 5:00 PM"}, "sleep", "web", "until 5pm")
	check([]string{endTarget, sleepLine, "REASON until Friday", "WARN Its reason has no time that could be read, so it won't end by itself."}, "sleep", "web", "until Friday")
	check([]string{endTarget, sleepLine}, "sleep", "web", " ")
	check([]string{endTarget, transferLine}, "transfer", "web", "work")
	check([]string{endTarget, strings.Replace(transferLine, "work", "codex", 1)}, "transfer", "web", "codex")
	b.rows = []string{"half a thought"}
	check([]string{endTarget, sleepLine, "REASON x", "WARN " + warnDraft}, "sleep", "web", "x")
	check([]string{endTarget, transferLine, "WARN " + warnDraft}, "transfer", "web", "work")
	b.screen = "$ "
	check([]string{endTarget, sleepLine, "WARN " + warnNoPrompt}, "sleep", "web")
	check([]string{endTarget, transferLine, "WARN " + warnNoPrompt}, "transfer", "web", "work")
	b.rows, b.screen = []string{""}, ""
	showWrap(hub, wrapSessWith(func(s *swSession) { s.Codex = true }))
	check([]string{endTarget, sleepLine, "WARN " + warnNoPrompt}, "sleep", "web")
}

func TestVoiceSleepRuns(t *testing.T) {
	for _, tc := range []struct {
		name         string
		sess         func(*swSession)
		reason       []string
		err          error
		there        func(int) (voiceTmuxOut, error) // what tmux says of the session after it
		asked        string
		result, note string
	}{
		{name: "plain", asked: "sleep|web||", result: "asleep now"},
		{name: "with a reason", reason: []string{"until 3pm"}, asked: "sleep|web|until Wed Dec 30 3:00 PM|", result: "asleep now"},
		// As s in the lobby, which starts from the blocker there is.
		{name: "deferred already", sess: func(s *swSession) { s.Deferred, s.DeferReason = true, "on CI" }, asked: "sleep|web|on CI|", result: "asleep now"},
		{name: "deferred, a new reason", sess: func(s *swSession) { s.Deferred, s.DeferReason = true, "on CI" },
			reason: []string{"on Ana"}, asked: "sleep|web|on Ana|", result: "asleep now"},
		{name: "timeout", err: &remoteLobbyError{code: "timeout", msg: "too late"}, asked: "sleep|web||", result: "not confirmed", note: "too late"},
		{name: "refused", err: &remoteLobbyError{code: "sleep", msg: "not slept: no session record yet"}, asked: "sleep|web||",
			result: "failed", note: "not slept: no session record yet"},
		{name: "another error", err: errors.New("no disk"), asked: "sleep|web||", result: "failed", note: "no disk"},
		{name: "not killed", there: func(int) (voiceTmuxOut, error) { return voiceTmuxOut{}, nil }, asked: "sleep|web||", result: "not confirmed", note: voiceStillThere},
		{name: "tmux silent after it", there: func(int) (voiceTmuxOut, error) { return voiceTmuxOut{}, errors.New("no tmux") },
			asked: "sleep|web||", result: "not confirmed", note: voiceEndSilent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub, h, e, _, c := manageHub(t)
			clock := grantT0
			hub.nowFn = func() time.Time { return clock }
			c.err = tc.err
			s := wrapSess()
			if tc.sess != nil {
				tc.sess(&s)
			}
			showWrap(hub, s)
			e.there = tc.there
			id, _ := proposeID(t, h, "sleep", append([]string{"web"}, tc.reason...)...)
			clock = clock.Add(time.Minute)
			if code, r := runVoiceID(h, id); code != 200 || r != (voiceRunResult{Result: tc.result, Note: tc.note}) {
				t.Errorf("%d %+v, want %s %q", code, r, tc.result, tc.note)
			}
			if got := c.got(); !slices.Equal(got, []string{tc.asked}) {
				t.Errorf("asked %q", got)
			}
			if !hub.claimPane(wrapSess()) {
				t.Error("the pane is still held")
			}
		})
	}
	hub, h, _, _, _ := manageHub(t)
	hub.setSleepWakeFns(nil, nil)
	id, _ := proposeID(t, h, "sleep", "web")
	if _, r := runVoiceID(h, id); r.Result != "error" {
		t.Errorf("no lobby: %+v", r)
	}
	(*remoteHub)(nil).setSleepWakeFns(nil, nil)
}

// Both close the session, so both look again right before they act.
func TestVoiceSleepAndTransferChanged(t *testing.T) {
	for _, tc := range []struct {
		name, sleep, transfer string
		do                    func(hub *remoteHub, e *endTmux, b *fakeBox)
	}{
		{"name reused", "changed", "changed", func(_ *remoteHub, e *endTmux, _ *fakeBox) {
			e.drop()
			e.ft.panes = append(e.ft.panes, voiceTarget{session: "web", sid: "$8", wid: "@8", pane: "%80", pid: "800", program: "claude"})
		}},
		{"gone", "gone", "gone", func(_ *remoteHub, e *endTmux, _ *fakeBox) { e.drop() }},
		{"another head", "changed", "changed", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			showWrap(hub, wrapSessWith(func(s *swSession) { s.HeadPane = "%6" }))
		}},
		{"off the list", "changed", "changed", func(hub *remoteHub, _ *endTmux, _ *fakeBox) { showWrap(hub) }},
		{"a question since", "busy", "changed", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			showWrap(hub, wrapSessWith(func(s *swSession) { s.State = "Asking" }))
		}},
		{"a draft since", "changed", "changed", func(_ *remoteHub, _ *endTmux, b *fakeBox) { b.rows = []string{"wait"} }},
		{"working since", "busy", "changed", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			showWrap(hub, wrapSessWith(func(s *swSession) { s.State = "Thinking" }))
		}},
		{"on that account since", "asleep now", "changed", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			showWrap(hub, wrapSessWith(func(s *swSession) { s.Account = "work" }))
		}},
		{"answer in flight", "busy", "busy", func(hub *remoteHub, _ *endTmux, _ *fakeBox) { hub.busy["web"] = true }},
		{"tmux silent", "error", "error", func(hub *remoteHub, _ *endTmux, _ *fakeBox) {
			hub.tmuxFn = func(context.Context, ...string) (voiceTmuxOut, error) { return voiceTmuxOut{}, errors.New("no tmux") }
		}},
	} {
		for kind, want := range map[string]string{"sleep": tc.sleep, "transfer": tc.transfer} {
			t.Run(tc.name+", "+kind, func(t *testing.T) {
				hub, h, e, b, c := manageHub(t)
				args := []string{"web"}
				if kind == "transfer" {
					args = append(args, "work")
				}
				id, _ := proposeID(t, h, kind, args...)
				tc.do(hub, e, b)
				if _, r := runVoiceID(h, id); r.Result != want {
					t.Errorf("%+v, want %s", r, want)
				}
				if acted := want == "asleep now" || want == "transferred"; acted != (len(c.got()) == 1) {
					t.Errorf("asked %q", c.got())
				}
			})
		}
	}
	// A warning that was read out does not stop the run.
	_, h, _, b, _ := manageHub(t)
	b.rows = []string{"x"}
	id, _ := proposeID(t, h, "sleep", "web")
	if _, r := runVoiceID(h, id); r.Result != "asleep now" {
		t.Errorf("the same draft: %+v", r)
	}
}

// A draft that was read out as there may hold more by the time of the run.
func TestVoiceCloseDraftChanged(t *testing.T) {
	for _, args := range [][]string{{"end", "web"}, {"end", "web", "--force"}, {"sleep", "web"}, {"transfer", "web", "work"}} {
		for _, after := range []string{"half a thought, and more", "something else"} {
			hub, h, e, b, c := manageHub(t)
			if args[0] == "end" {
				showWrap(hub, endSess())
			}
			b.rows = []string{"half a thought"}
			id, lines := proposeID(t, h, args[0], args[1:]...)
			if strings.Contains(strings.Join(lines, " "), "thought") {
				t.Errorf("%q reads out the draft: %q", args, lines)
			}
			b.rows = []string{after}
			if _, r := runVoiceID(h, id); r != (voiceRunResult{Result: "changed"}) || len(c.got()) != 0 || len(e.writes) != 0 {
				t.Errorf("%q, then %q: %+v, asked %q, wrote %q", args, after, r, c.got(), e.writes)
			}
		}
	}
}

// Transfer closes a session in the middle of a turn, so that is read out.
func TestVoiceTransferState(t *testing.T) {
	const thinking, bash, asking = "It is thinking.", "It is running Bash.", "It is asking a question."
	for _, tc := range []struct{ state, warn, then, want string }{
		{"Idle", "", "Idle", "transferred"},
		{"Idle", "", "Thinking", "changed"},
		{"Thinking", thinking, "Thinking", "transferred"},
		{"Thinking", thinking, "Idle", "transferred"},
		// The turn he was told of, a step further on.
		{"Thinking", thinking, "Tool:Bash", "transferred"},
		{"Tool:Bash", bash, "Compacting", "transferred"},
		{"Thinking", thinking, "Asking", "changed"},
		{"Asking", asking, "Thinking", "changed"},
		{"", "It is unknown.", "", "transferred"},
	} {
		hub, h, _, _, _ := manageHub(t)
		in := func(state string) { showWrap(hub, wrapSessWith(func(s *swSession) { s.State = state })) }
		in(tc.state)
		id, lines := proposeID(t, h, "transfer", "web", "work")
		if got := strings.Join(voiceWarns(lines), "|"); got != tc.warn {
			t.Errorf("%s: warned %q, want %q", tc.state, got, tc.warn)
		}
		in(tc.then)
		if _, r := runVoiceID(h, id); r.Result != tc.want {
			t.Errorf("%s, then %s: %+v, want %s", tc.state, tc.then, r, tc.want)
		}
	}
}

func TestVoiceTransferRuns(t *testing.T) {
	const line = "transferred web → web (work)"
	for _, tc := range []struct {
		name, account string
		line          string
		err           error
		asked         string
		result, note  string
	}{
		{"moved", "work", line, nil, "transfer|web|work||", "transferred", line},
		{"to codex", "codex", "transferred web → web-codex (codex)", nil, "transfer|web||codex|", "transferred", "transferred web → web-codex (codex)"},
		{"refused", "work", "", errors.New("a transfer of web is already running"), "transfer|web|work||", "failed", "a transfer of web is already running"},
		{"moved, but", "work", line, errors.New("relinking dependents failed"), "transfer|web|work||", "transferred", line + ", but relinking dependents failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hub, h, _, _, c := manageHub(t)
			c.line, c.transErr = tc.line, tc.err
			id, _ := proposeID(t, h, "transfer", "web", tc.account)
			if code, r := runVoiceID(h, id); code != 200 || r != (voiceRunResult{Result: tc.result, Note: tc.note}) {
				t.Errorf("%d %+v, want %s %q", code, r, tc.result, tc.note)
			}
			if got := c.got(); !slices.Equal(got, []string{tc.asked}) {
				t.Errorf("asked %q", got)
			}
			if !hub.claimPane(wrapSess()) {
				t.Error("the pane is still held")
			}
		})
	}
}

// One that outlasts the run carries on, and keeps the session to itself.
func TestVoiceTransferStillGoing(t *testing.T) {
	was := voiceTransferWait
	limit := voiceActLimit
	voiceTransferWait, voiceActLimit = 50*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { voiceTransferWait, voiceActLimit = was, limit })
	hub, h, _, _, c := manageHub(t)
	c.transGate = make(chan struct{})
	id, _ := proposeID(t, h, "transfer", "web", "work")
	if code, r := runVoiceID(h, id); code != 200 || r != (voiceRunResult{Result: "started"}) {
		t.Fatalf("%d %+v", code, r)
	}
	if !hub.voiceActing() {
		t.Error("a running transfer does not hold the restart")
	}
	for _, args := range [][]string{{"transfer", "web", "work"}, {"sleep", "web"}} {
		id, _ = proposeID(t, h, args[0], args[1:]...)
		if _, r := runVoiceID(h, id); r.Result != "busy" {
			t.Errorf("%s meanwhile: %+v", args[0], r)
		}
	}
	// Other actions stop holding the restart long before a transfer must end.
	time.Sleep(3 * voiceActLimit)
	if !hub.voiceActing() {
		t.Error("a slow transfer let go of the restart")
	}
	close(c.transGate)
	free := false
	for end := time.Now().Add(5 * time.Second); !free && time.Now().Before(end); time.Sleep(time.Millisecond) {
		free = !hub.voiceActing()
	}
	if !free || !hub.claimPane(wrapSess()) {
		t.Error("the session is still held after the transfer")
	}
	if got := c.got(); len(got) != 1 {
		t.Errorf("asked %q", got)
	}
}

func TestVoiceTransferFitsTheRun(t *testing.T) {
	if voiceTransferWait >= voiceRunBudget || voiceRunBudget >= voiceRunClientTimeout {
		t.Errorf("%v of %v", voiceTransferWait, voiceRunBudget)
	}
	if voiceRunClientTimeout <= remoteWakeWriteDeadline {
		t.Error("the client gives up before a wake can answer")
	}
	if voiceTransferActLimit <= swTransferTimeout+swLaunchWaitDelay {
		t.Errorf("the restart is held for %v, less than a transfer may take", voiceTransferActLimit)
	}
}

func TestVoiceWake(t *testing.T) {
	asleep := wrapSessWith(func(s *swSession) { s.Sleeping, s.HeadPane = true, "" })
	for _, tc := range []struct {
		name         string
		sess         swSession
		err          error
		code         int
		result, note string
		asked        []string
	}{
		{"asleep", asleep, nil, 200, "woken", "", []string{"wake|web||"}},
		{"unknown", idle("other", "%2"), nil, 404, "gone", "", nil},
		{"awake", wrapSess(), nil, 409, "awake", "", nil},
		{"the conductor", wrapSessWith(func(s *swSession) { s.VoiceConductor = true }), nil, 409, "desk", "", nil},
		{"slow", asleep, &remoteLobbyError{code: "timeout", msg: "web is still waking"}, 200, "not confirmed", "web is still waking", []string{"wake|web||"}},
		{"failed", asleep, &remoteLobbyError{code: "launch", msg: "not woken: x"}, 200, "failed", "not woken: x", []string{"wake|web||"}},
	} {
		hub, h, _, _, c := manageHub(t)
		showWrap(hub, tc.sess)
		c.err = tc.err
		code, r := postManage(t, h, "wake", map[string]any{"session": "web"})
		if code != tc.code || r != (voiceRunResult{Result: tc.result, Note: tc.note}) || !slices.Equal(c.got(), tc.asked) {
			t.Errorf("%s: %d %+v, asked %q", tc.name, code, r, c.got())
		}
	}
	hub, h, _, _, _ := manageHub(t)
	if code, r := postManage(t, h, "wake", map[string]any{"session": ""}); code != 400 || r.Result != "bad request" {
		t.Errorf("no name: %d %+v", code, r)
	}
	acting := false
	hub.setSleepWakeFns(nil, func(string, string, bool) error { acting = hub.voiceActing(); return nil })
	showWrap(hub, asleep)
	if postManage(t, h, "wake", map[string]any{"session": "web"}); !acting || hub.voiceActing() {
		t.Errorf("restart held during the wake %v, after it %v", acting, hub.voiceActing())
	}
	hub.setSleepWakeFns(nil, nil)
	if _, r := postManage(t, h, "wake", map[string]any{"session": "web"}); r.Result != "error" {
		t.Errorf("no lobby: %+v", r)
	}
}

func TestVoiceDeferReason(t *testing.T) {
	atCap := strings.Repeat("é", remoteDeferReasonMaxRunes)
	refused := func() (voiceTmuxOut, error) { return voiceTmuxOut{Exit: 1, Err: "no such pane"}, nil }
	cutOff := func() (voiceTmuxOut, error) { return voiceTmuxOut{}, context.DeadlineExceeded }
	plain := func(reason string) func([]string) bool {
		return func(got []string) bool { return reflect.DeepEqual(got, deferArgs("%9", true, reason)) }
	}
	mark := func(value string) func([]string) bool {
		return func(got []string) bool {
			return slices.Equal(got, []string{"set-option", "-t", "%9", deferOption, value})
		}
	}
	for _, tc := range []struct {
		name, reason string
		sess         func(*swSession)
		write        func() (voiceTmuxOut, error)
		code         int
		result, note string
		wrote        func([]string) bool // nil for nothing
	}{
		{name: "none", code: 200, result: "deferred", wrote: plain(voiceDeferReason)},
		{name: "blank", reason: " \t", code: 200, result: "deferred", wrote: plain(voiceDeferReason)},
		{name: "text", reason: "until Ana replies", code: 200, result: "deferred", note: "no time that could be read, so it won't end by itself", wrote: plain("until Ana replies")},
		{name: "a time", reason: "until 3pm · on Ana", code: 200, result: "deferred", note: "until Wed Dec 30 3:00 PM, in 22h 30m", wrote: func(got []string) bool {
			i := slices.Index(got, deferReasonOption)
			return i > 0 && strings.HasPrefix(got[i+1], "until ") && strings.HasSuffix(got[i+1], "3:00 PM · on Ana") && slices.Contains(got, deferEventOption)
		}},
		// What it was deferred on stays, and so does whose defer it is.
		{name: "deferred already", sess: func(s *swSession) { s.Deferred, s.DeferReason = true, "on CI" },
			code: 200, result: "deferred", wrote: mark(deferOnValue)},
		{name: "waiting already", reason: " ", sess: func(s *swSession) { s.Deferred, s.DeferWait = true, true },
			code: 200, result: "deferred", wrote: mark(deferWaitValue)},
		{name: "deferred already, not written", sess: func(s *swSession) { s.Deferred = true }, write: refused,
			code: 200, result: "failed", note: voiceNotAskedNote, wrote: mark(deferOnValue)},
		{name: "deferred, a new reason", reason: "on Ana", sess: func(s *swSession) { s.Deferred, s.DeferReason = true, "on CI" },
			code: 200, result: "deferred", wrote: plain("on Ana")},
		{name: "at the cap", reason: atCap, code: 200, result: "deferred", wrote: plain(atCap)},
		{name: "over it", reason: atCap + "é", code: 409, result: "long"},
		{name: "controls", reason: "x\x1b[1m", code: 400, result: "unsafe"},
		{name: "asleep", sess: func(s *swSession) { s.Sleeping = true }, code: 409, result: "asleep"},
		{name: "the conductor", sess: func(s *swSession) { s.VoiceConductor = true }, code: 409, result: "desk"},
		{name: "unknown", sess: func(s *swSession) { s.Name = "other" }, code: 404, result: "gone"},
		{name: "not written", write: refused, code: 200, result: "failed", note: voiceNotAskedNote, wrote: plain(voiceDeferReason)},
		{name: "cut off", write: cutOff, code: 200, result: "not confirmed", note: briefTmuxSilent, wrote: plain(voiceDeferReason)},
	} {
		hub, h, e, _, _ := manageHub(t)
		hub.nowFn = func() time.Time { return grantT0 }
		s := wrapSess()
		if tc.sess != nil {
			tc.sess(&s)
		}
		showWrap(hub, s)
		hub.voice.open("web")
		e.write = tc.write
		code, r := postManage(t, h, "defer", map[string]any{"session": "web", "reason": tc.reason})
		if code != tc.code || r != (voiceRunResult{Result: tc.result, Note: tc.note}) {
			t.Errorf("%s: %d %+v", tc.name, code, r)
		}
		if tc.wrote == nil && len(e.writes) != 0 || tc.wrote != nil && (len(e.writes) != 1 || !tc.wrote(e.writes[0])) {
			t.Errorf("%s: wrote %q", tc.name, e.writes)
		}
		if released := !hub.voice.opened; released != (tc.result == "deferred") {
			t.Errorf("%s: let go of it: %v", tc.name, released)
		}
	}
}

// The lobby's next poll must not show what was there before the write.
func TestVoiceMarkNotesTheWrite(t *testing.T) {
	was := lastLocalTmuxWrite.Load()
	t.Cleanup(func() { lastLocalTmuxWrite.Store(was) })
	lastLocalTmuxWrite.Store(0)
	_, h, _, _, _ := manageHub(t)
	postManage(t, h, "defer", map[string]any{"session": "web"})
	if lastLocalTmuxWrite.Load() == 0 {
		t.Error("the write was not noted")
	}
}

func TestVoiceUndefer(t *testing.T) {
	deferred := wrapSessWith(func(s *swSession) { s.Deferred = true })
	for _, tc := range []struct {
		name         string
		sess         swSession
		write        func() (voiceTmuxOut, error)
		code         int
		result, note string
		writes       int
		asked        []string
	}{
		{"deferred", deferred, nil, 200, "undeferred", "", 1, nil},
		{"not deferred", wrapSess(), nil, 409, "not_deferred", "", 0, nil},
		{"asleep", wrapSessWith(func(s *swSession) { s.Sleeping, s.Deferred = true, true }), nil, 200, "woken", "its defer clears in a moment", 0, []string{"wake|web||undefer"}},
		{"the conductor", wrapSessWith(func(s *swSession) { s.VoiceConductor, s.Deferred = true, true }), nil, 409, "desk", "", 0, nil},
		{"unknown", idle("other", "%2"), nil, 404, "gone", "", 0, nil},
		{"not written", deferred, func() (voiceTmuxOut, error) { return voiceTmuxOut{Exit: 1, Err: "no such pane"}, nil }, 200, "failed", voiceNotAskedNote, 1, nil},
		{"cut off", deferred, func() (voiceTmuxOut, error) { return voiceTmuxOut{}, context.DeadlineExceeded }, 200, "not confirmed", briefTmuxSilent, 1, nil},
	} {
		hub, h, e, _, c := manageHub(t)
		showWrap(hub, tc.sess)
		e.write = tc.write
		code, r := postManage(t, h, "undefer", map[string]any{"session": "web"})
		if code != tc.code || r != (voiceRunResult{Result: tc.result, Note: tc.note}) || len(e.writes) != tc.writes || !slices.Equal(c.got(), tc.asked) {
			t.Errorf("%s: %d %+v, wrote %q, asked %q", tc.name, code, r, e.writes, c.got())
		}
		if tc.writes == 1 && !reflect.DeepEqual(e.writes[0], deferArgs("%9", false, "")) {
			t.Errorf("%s: wrote %q", tc.name, e.writes)
		}
	}
}

func TestVoicePriority(t *testing.T) {
	for _, tc := range []struct {
		name         string
		sess         swSession
		off          bool
		write        func() (voiceTmuxOut, error)
		code         int
		result, note string
		writes       int
	}{
		{"on", wrapSess(), false, nil, 200, "first in line", "", 1},
		{"off", wrapSess(), true, nil, 200, "not first in line", "", 1},
		{"asleep", wrapSessWith(func(s *swSession) { s.Sleeping = true }), false, nil, 409, "asleep", "", 0},
		{"the conductor", wrapSessWith(func(s *swSession) { s.VoiceConductor = true }), false, nil, 409, "desk", "", 0},
		{"unknown", idle("other", "%2"), false, nil, 404, "gone", "", 0},
		{"not written", wrapSess(), false, func() (voiceTmuxOut, error) { return voiceTmuxOut{Exit: 1}, nil }, 200, "failed", voiceNotAskedNote, 1},
	} {
		hub, h, e, _, _ := manageHub(t)
		showWrap(hub, tc.sess)
		e.write = tc.write
		code, r := postManage(t, h, "priority", map[string]any{"session": "web", "off": tc.off})
		if code != tc.code || r != (voiceRunResult{Result: tc.result, Note: tc.note}) || len(e.writes) != tc.writes {
			t.Errorf("%s: %d %+v, wrote %q", tc.name, code, r, e.writes)
		}
		want := append(priorityArgs("%9", !tc.off), ";", "set-option", "-t", "%9", "-u", voiceDeskOption)
		if tc.writes == 1 && !reflect.DeepEqual(e.writes[0], want) {
			t.Errorf("%s: wrote %q", tc.name, e.writes)
		}
	}
}

// Until the next poll the lobby's list still has voice's mark on the session,
// and voice must not take back or cover what he has made his own.
func TestVoicePriorityStays(t *testing.T) {
	hub, h, e, _, _ := manageHub(t)
	var marks []string
	hub.voiceDeskFn = func(s swSession, on bool) error {
		marks = append(marks, s.Name+onOff(on, " on"))
		return nil
	}
	stale := wrapSessWith(func(s *swSession) { s.Priority, s.VoiceDesk = true, remoteT0.Add(-time.Hour).Format(time.RFC3339Nano) })
	showWrap(hub, stale)
	postManage(t, h, "priority", map[string]any{"session": "web"})
	if got := hub.clearVoiceDesk([]swSession{stale}); !got[0].Priority {
		t.Error("his mark does not count in the queue")
	}
	hub.moveToDesk(wrapSess(), remoteDetail{Session: "web", Kind: "desk"})
	if len(marks) != 0 {
		t.Errorf("voice wrote %q over his mark", marks)
	}
	postManage(t, h, "priority", map[string]any{"session": "web", "off": true})
	hub.clearVoiceDesk([]swSession{stale})
	if !slices.Equal(marks, []string{"web"}) {
		t.Errorf("after --off voice wrote %q", marks)
	}
	e.write = func() (voiceTmuxOut, error) { return voiceTmuxOut{Exit: 1}, nil }
	postManage(t, h, "priority", map[string]any{"session": "web"})
	if hub.voicePriorityHis("web") {
		t.Error("a mark that was not written counts as his")
	}
}

// Voice's own mark must not land after his: a check that found none goes on to
// its write before he can have his.
func TestVoicePriorityWaitsForVoicesMark(t *testing.T) {
	for _, tc := range []struct {
		name string
		mark func(hub *remoteHub)
	}{
		{"set", func(hub *remoteHub) { hub.moveToDesk(wrapSess(), remoteDetail{Session: "web", Kind: "desk"}) }},
		{"cleared", func(hub *remoteHub) {
			hub.clearVoiceDesk([]swSession{wrapSessWith(func(s *swSession) { s.Priority, s.VoiceDesk = true, "old" })})
		}},
	} {
		hub, h, e, _, _ := manageHub(t)
		var mu sync.Mutex
		var order []string
		add := func(s string) { mu.Lock(); order = append(order, s); mu.Unlock() }
		in, his := make(chan struct{}), make(chan struct{})
		hub.voiceDeskFn = func(swSession, bool) error {
			close(in)
			time.Sleep(50 * time.Millisecond)
			hub.mu.Lock() // free while tmux is at work
			hub.mu.Unlock()
			add("voice")
			return nil
		}
		e.write = func() (voiceTmuxOut, error) { add("his"); return voiceTmuxOut{}, nil }
		go func() {
			defer close(his)
			<-in
			postVoice(h, "priority", map[string]any{"session": "web"})
		}()
		tc.mark(hub)
		<-his
		if !slices.Equal(order, []string{"voice", "his"}) {
			t.Errorf("%s: %q", tc.name, order)
		}
	}
}

func TestVoiceManageLogText(t *testing.T) {
	for kind, second := range map[string]string{"sleep": sleepLine, "transfer": transferLine} {
		p := voiceProposal{Kind: kind, Lines: []string{endTarget, second, "REASON secret", "WARN x"}}
		if got, want := voiceRunLogText(p), endTarget+"; "+second; got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestVoiceManageWiring(t *testing.T) {
	t.Setenv("CLAUDEMUX_ENV", "")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv(remoteTokenKey, remoteTestToken)
	cfg := defaultConfig()
	cfg.Web.Listen = "127.0.0.1:0"
	cfg.Remote.Enabled = true
	cfg.Summary.Enabled = false
	cfg.Summary.APIKeyFile = filepath.Join(t.TempDir(), "env")
	cfg.Claude = ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{"home": {}, "work": {ConfigDir: "/w"}}}
	w, err := startSwitchboardWeb(cfg, func() (string, error) { return "", errors.New("unused") }, func() (webAllow, error) { return webAllow{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer w.stop()
	if !reflect.DeepEqual(w.remote.claude, cfg.Claude) || w.remote.transferFn == nil {
		t.Errorf("accounts %+v, transfer set %v", w.remote.claude, w.remote.transferFn != nil)
	}
}

func TestVoiceCmdManage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		path string
		body map[string]any
	}{
		{[]string{"wake", "api"}, "wake", map[string]any{"session": "api"}},
		{[]string{"defer", "api"}, "defer", map[string]any{"session": "api"}},
		{[]string{"defer", "api", "until 3pm"}, "defer", map[string]any{"session": "api", "reason": "until 3pm"}},
		{[]string{"undefer", "api"}, "undefer", map[string]any{"session": "api"}},
		{[]string{"priority", "api"}, "priority", map[string]any{"session": "api", "off": false}},
		{[]string{"priority", "api", "--off"}, "priority", map[string]any{"session": "api", "off": true}},
		{[]string{"propose", "sleep", "api", "on CI"}, "propose", map[string]any{"kind": "sleep", "args": []any{"api", "on CI"}}},
		{[]string{"propose", "transfer", "api", "work"}, "propose", map[string]any{"kind": "transfer", "args": []any{"api", "work"}}},
	} {
		vc, path, got := voiceStub(t, 200, `{"result":"ok","id":"abc234"}`)
		if code, _, errs := runVoiceVerb(vc, tc.args[0], tc.args[1:]...); code != 0 || errs != "" {
			t.Errorf("%q: %d %q", tc.args, code, errs)
		}
		if *path != "/remote/voice/"+tc.path || !reflect.DeepEqual(got, tc.body) {
			t.Errorf("%q sent %s %v", tc.args, *path, got)
		}
	}
	for _, tc := range []struct {
		verb      string
		code      int
		body      string
		exit      int
		out, errs string
	}{
		{"wake", 200, `{"result":"woken"}`, 0, "WOKEN\n", ""},
		{"wake", 200, `{"result":"failed","note":"not woken: x"}`, 1, "FAILED: not woken: x\n", ""},
		{"wake", 200, `{"result":"not confirmed","note":"api is still waking"}`, 0, "NOT CONFIRMED: api is still waking\n", ""},
		{"wake", 409, `{"result":"awake"}`, 1, "", "ondeck voice: refused (awake)\n"},
		{"undefer", 200, `{"result":"undeferred"}`, 0, "UNDEFERRED\n", ""},
		{"undefer", 200, `{"result":"woken","note":"its defer clears in a moment"}`, 0, "WOKEN: its defer clears in a moment\n", ""},
		{"defer", 200, `{"result":"failed","note":"tmux did not take the request"}`, 1, "FAILED: tmux did not take the request\n", ""},
		{"defer", 200, `{"result":"not confirmed","note":"tmux did not answer"}`, 0, "NOT CONFIRMED: tmux did not answer\n", ""},
		{"undefer", 409, `{"result":"not_deferred"}`, 1, "", "ondeck voice: refused (not_deferred)\n"},
		{"priority", 200, `{"result":"first in line"}`, 0, "FIRST IN LINE\n", ""},
		{"priority", 200, `{"result":"not first in line"}`, 0, "NOT FIRST IN LINE\n", ""},
		{"defer", 200, `{"result":"deferred"}`, 0, "DEFERRED\n", ""},
		{"defer", 200, `{"result":"deferred","note":"until 3:00 PM, in 2h 0m"}`, 0, "DEFERRED: until 3:00 PM, in 2h 0m\n", ""},
		{"defer", 409, `{"result":"long"}`, 1, "", "ondeck voice: refused (long)\n"},
		{"run", 200, `{"result":"asleep now"}`, 0, "ASLEEP NOW\n", ""},
		{"run", 200, `{"result":"transferred","note":"transferred a → a (work)"}`, 0, "TRANSFERRED: transferred a → a (work)\n", ""},
		{"run", 200, `{"result":"started"}`, 0, "STARTED, NOT FINISHED\n", ""},
	} {
		vc, _, _ := voiceStub(t, tc.code, tc.body)
		if code, out, errs := runVoiceVerb(vc, tc.verb, "api"); code != tc.exit || out != tc.out || errs != tc.errs {
			t.Errorf("%s %s: %d %q %q", tc.verb, tc.body, code, out, errs)
		}
	}
	vc, _, _ := voiceStub(t, 409, `{"result":"which_account","lines":["ACCOUNT work","ACCOUNT codex"]}`)
	if code, out, errs := runVoiceVerb(vc, "propose", "transfer", "api", "x"); code != 1 || out != "ACCOUNT work\nACCOUNT codex\n" || errs != "ondeck voice: refused (which_account)\n" {
		t.Errorf("which account: %d %q %q", code, out, errs)
	}
	// No answer: it may have been done.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer srv.Close()
	for _, verb := range []string{"wake", "defer", "undefer", "priority"} {
		c := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
		if code, out, errs := runVoiceVerb(c, verb, "api"); code != 1 || out != "" || errs != voiceErrActNoAnswer+"\n" {
			t.Errorf("%s dropped: %d %q %q", verb, code, out, errs)
		}
	}
}

func TestVoiceCmdManageUsage(t *testing.T) {
	for _, args := range [][]string{
		{"wake"}, {"wake", "a", "b"}, {"undefer"}, {"undefer", "a", "b"}, {"defer"}, {"defer", "a", "b", "c"},
		{"priority"}, {"priority", "--off"}, {"priority", "--off", "a"}, {"priority", "a", "--on"}, {"priority", "a", "--off", "b"},
		{"propose", "sleep"}, {"propose", "sleep", "-a"}, {"propose", "sleep", "a", "b", "c"},
		{"propose", "transfer", "a"}, {"propose", "transfer", "-a", "work"}, {"propose", "transfer", "a", "--codex"}, {"propose", "transfer", "a", "b", "c"},
	} {
		var out, errb strings.Builder
		if code := runVoice(args, &out, &errb); code != 2 || out.Len() != 0 || errb.String() != voiceUsage+"\n" {
			t.Errorf("%q: %d %q", args, code, errb.String())
		}
	}
	for _, use := range []string{"defer NAME ['REASON']", "undefer NAME", "wake NAME", "priority NAME [--off]",
		"propose sleep NAME ['REASON']", "propose transfer NAME ACCOUNT"} {
		if !strings.Contains(voiceUsage, " | "+use+" | ") {
			t.Errorf("the usage text leaves out %q", use)
		}
	}
}

// A permission does not outlive the session it was given for.
func TestVoiceClosingEndsThePermission(t *testing.T) {
	for _, args := range [][]string{{"end", "web"}, {"sleep", "web"}, {"transfer", "web", "work"}} {
		hub, h, e, _, _ := manageHub(t)
		if args[0] == "end" {
			showWrap(hub, endSess())
			e.answer = func(*wrapTmux, string) { e.drop() }
		}
		now := hub.nowFn()
		hub.grants.put(voiceGrant{session: "web", at: now.Round(0), until: now.Round(0).Add(time.Hour), began: now}, hub.grants.mark())
		id, _ := proposeID(t, h, args[0], args[1:]...)
		if _, ok := hub.grants.live("web", now.Add(time.Second)); !ok {
			t.Fatalf("%q: withdrawn by the proposal", args)
		}
		_, r := runVoiceID(h, id)
		if _, ok := hub.grants.live("web", now.Add(time.Second)); ok {
			t.Errorf("%q: %+v, and it still stands", args, r)
		}
	}
}

// A sleep that the lobby is late with may still happen, so the session stays
// held until it has answered, or for voiceSleepActLimit.
func TestVoiceSleepLate(t *testing.T) {
	wait, limit := voiceSleepWait, voiceSleepActLimit
	t.Cleanup(func() { voiceSleepWait, voiceSleepActLimit = wait, limit })
	for _, answers := range []bool{true, false} {
		voiceSleepWait, voiceSleepActLimit = 10*time.Millisecond, time.Minute
		if !answers {
			voiceSleepActLimit = 200 * time.Millisecond
		}
		hub, h, _, _, _ := manageHub(t)
		gate := make(chan struct{})
		hub.setSleepWakeFns(func(string, string, bool) error { <-gate; return nil }, nil)
		id, _ := proposeID(t, h, "sleep", "web")
		if _, r := runVoiceID(h, id); r != (voiceRunResult{Result: "not confirmed", Note: voiceSleepLate}) {
			t.Fatalf("%+v", r)
		}
		if hub.claimPane(wrapSess()) || !hub.voiceActing() {
			t.Error("the session was let go while the sleep may still come")
		}
		if answers {
			close(gate)
		}
		free := false
		for end := time.Now().Add(5 * time.Second); !free && time.Now().Before(end); time.Sleep(time.Millisecond) {
			free = !hub.voiceActing()
		}
		// The two limits may run out a moment apart.
		time.Sleep(20 * time.Millisecond)
		if !free || !hub.claimPane(wrapSess()) {
			t.Errorf("answers %v: the session is still held", answers)
		}
		if !answers {
			close(gate)
		}
	}
}

// What the lobby gives the remotes reaches its Update.
func TestSetSleepWakeReachesTheLobby(t *testing.T) {
	hub, _, _, _, _ := manageHub(t)
	var asked []string
	var mu sync.Mutex
	w := &swWeb{remote: hub}
	w.setSleepWake(func(msg tea.Msg) {
		mu.Lock()
		defer mu.Unlock()
		switch msg := msg.(type) {
		case remoteSleepMsg:
			asked = append(asked, "sleep "+msg.name+" "+msg.reason)
			msg.done <- nil
		case remoteWakeMsg:
			asked = append(asked, "wake "+msg.name)
			msg.done <- nil
		}
	})
	if err := hub.sleepSessionFn("web", "x", false); err != nil {
		t.Error(err)
	}
	if err := hub.wakeSessionFn("web", "", true); err != nil {
		t.Error(err)
	}
	if !slices.Equal(asked, []string{"sleep web x", "wake web"}) {
		t.Errorf("asked %q", asked)
	}
}
