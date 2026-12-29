package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// conductorSession rests at its prompt with its watch running, as the voice
// conductor does between turns.
func conductorSession() swSession {
	s := restingSession()
	s.VoiceConductor = true
	return s
}

// Transcript lines as Claude Code writes them.
func talkSaid(text string) string {
	return fmt.Sprintf(`{"type":"user","origin":{"kind":"human"},"message":{"role":"user","content":%q}}`, text)
}

func talkReply(text string) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":%q}]}}`, text)
}

const (
	talkNotice   = `{"type":"user","origin":{"kind":"task-notification"},"message":{"role":"user","content":"<task-notification>done</task-notification>"}}`
	talkThinking = `{"type":"assistant","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"thinking","thinking":"x"}]}}`
	talkPreface  = `{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"text","text":"Let me look."}]}}`
	talkTool     = `{"type":"assistant","message":{"role":"assistant","stop_reason":"tool_use","content":[{"type":"tool_use","id":"t","name":"Bash","input":{}}]}}`
	talkResult   = `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"ok"}]}}`
)

// talkRig is a remote over one conductor and its transcript.
type talkRig struct {
	t     *testing.T
	s     swSession
	fleet *webFleet
	r     *webRemote
	ft    *fakeRemoteTmux
	h     http.Handler
	path  string
}

func newTalkRig(t *testing.T, s swSession, lines ...string) *talkRig {
	t.Helper()
	g := &talkRig{t: t, s: s, fleet: testFleet(s), path: filepath.Join(t.TempDir(), "conductor.jsonl")}
	g.r, g.ft, g.h = newTestRemote(t, g.fleet, nil)
	g.ft.screens["%1"] = idleScreen("")
	g.r.convo = newConvoStore(func(pane string) (string, bool) {
		_, err := os.Stat(g.path)
		return g.path, err == nil && pane == "%1"
	})
	if len(lines) > 0 {
		g.add(lines...)
	}
	return g
}

func (g *talkRig) add(lines ...string) { g.addRaw(strings.Join(lines, "\n") + "\n") }

func (g *talkRig) addRaw(text string) {
	g.t.Helper()
	f, err := os.OpenFile(g.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		g.t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		g.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		g.t.Fatal(err)
	}
}

func (g *talkRig) publish(s swSession) {
	g.s = s
	g.fleet.publish(swSnapshot{Sessions: []swSession{s}}, RateLimits{}, false, nil, rt0)
}

// turn is what the page is given to send back.
func (g *talkRig) turn() string {
	g.t.Helper()
	return decodeSessionView(g.t, remoteDo(g.t, g.h, "GET", "/api/remote/session?name=a", testRemoteToken, nil)).Session.Turn
}

func (g *talkRig) post(req remoteSendReq) *httptest.ResponseRecorder {
	g.t.Helper()
	return remoteDo(g.t, g.h, "POST", "/api/remote/send", testRemoteToken, req)
}

func (g *talkRig) say(turn, text string) *httptest.ResponseRecorder {
	g.t.Helper()
	return g.post(remoteSendReq{Name: "a", Episode: webRemoteEpisode(g.s), Text: text, Turn: turn, Phone: true})
}

// refused checks for a refusal that typed nothing.
func (g *talkRig) refused(what string, rec *httptest.ResponseRecorder, status int, code string) {
	g.t.Helper()
	if rec.Code != status || remoteCode(g.t, rec) != code {
		g.t.Errorf("%s: %d %s, want %d %s", what, rec.Code, rec.Body, status, code)
	}
	if got := g.ft.log(); len(got) != 0 {
		g.t.Errorf("%s: typed %q", what, got)
	}
}

func TestPhoneSendIsMarked(t *testing.T) {
	for text, want := range map[string]string{
		"what is waiting?":   "[phone] what is waiting?",
		"/clear":             "[phone] /clear",
		"!ls":                "[phone] !ls",
		"# note":             "[phone] # note",
		"one\ntwo\r\nthree":  "[phone] one two three",
		"one\u2028two\n":     "[phone] one two",
		"[phone] said twice": "[phone] [phone] said twice",
	} {
		for _, state := range []string{"Background:1", "Unsure:1", "Idle"} {
			s := conductorSession()
			s.State = state
			g := newTalkRig(t, s, talkSaid("hi"), talkReply("Hello."))
			if rec := g.say(g.turn(), text); rec.Code != http.StatusOK {
				t.Fatalf("%q in %s: %d %s", text, state, rec.Code, rec.Body)
			}
			if got := g.ft.log(); len(got) != 2 || got[0] != "type %1 "+want || got[1] != "keys %1 Enter" {
				t.Errorf("%q in %s: typed %q, want %q", text, state, got, want)
			}
		}
	}
}

// The limit is on his words: the mark does not count.
func TestPhoneSendLength(t *testing.T) {
	g := newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn := g.turn()
	g.refused("too long", g.say(turn, strings.Repeat("é", remoteTextMaxRunes+1)), http.StatusBadRequest, "long")
	if rec := g.say(turn, strings.Repeat("é", remoteTextMaxRunes)); rec.Code != http.StatusOK {
		t.Errorf("at the limit: %d %s", rec.Code, rec.Body)
	}
}

func TestPhoneSendRefusals(t *testing.T) {
	g := newTalkRig(t, conductorSession(), talkReply("Hello."))
	ep, turn := webRemoteEpisode(g.s), g.turn()
	for _, tc := range []struct {
		what, code string
		req        remoteSendReq
	}{
		{"no turn", "turn", remoteSendReq{Episode: ep, Text: "yes"}},
		{"replace", "phone", remoteSendReq{Episode: ep, Text: "yes", Turn: turn, Replace: true}},
		{"escape", "phone", remoteSendReq{Episode: ep, Text: "yes", Turn: turn, Escape: true}},
		{"images", "phone", remoteSendReq{Episode: ep, Text: "yes", Turn: turn, Images: []string{"x"}}},
		{"no episode", "episode", remoteSendReq{Text: "yes", Turn: turn}},
		{"nothing said", "empty", remoteSendReq{Episode: ep, Text: " \n", Turn: turn}},
		{"control characters", "control", remoteSendReq{Episode: ep, Text: "yes\x1b", Turn: turn}},
	} {
		tc.req.Name, tc.req.Phone = "a", true
		g.refused(tc.what, g.post(tc.req), http.StatusBadRequest, tc.code)
	}
	g.ft.set(func(f *fakeRemoteTmux) { f.screens["%1"] = idleScreen("half a thought") })
	g.refused("a draft in the prompt", g.say(turn, "yes"), http.StatusConflict, "draft")

	// Whatever else is wrong with it, another session never takes one.
	other := restingSession()
	g = newTalkRig(t, other, talkReply("Hello."))
	g.refused("another session", g.say(g.turn(), "yes"), http.StatusBadRequest, "phone")
	g.refused("another session, stale", g.post(remoteSendReq{Name: "a", Episode: "old", Turn: "x", Text: "yes", Phone: true}), http.StatusBadRequest, "phone")
}

func TestPhoneSendNeedsThePrompt(t *testing.T) {
	for state, code := range map[string]string{
		"Thinking": "moved", "Tool:Bash": "moved", "Error": "moved", "Compacting": "moved", "Limited:1": "moved", "Starting": "moved", "": "moved",
		// These keep the answer every send gets, which says what is open.
		"Asking": "dialog", "Awaiting": "dialog", "Blocked:trust": "blocked",
	} {
		s := conductorSession()
		s.State = state
		g := newTalkRig(t, s, talkSaid("hi"), talkReply("Hello."))
		g.refused(state, g.say(g.turn(), "yes"), http.StatusConflict, code)
	}
}

// A yes goes in only while the reply it was given to is the newest thing in
// the conversation and the turn is over, whatever state is published: the
// published one lags, and a resting conductor's does not change between turns.
func TestPhoneYesIsForTheReplyShown(t *testing.T) {
	first := []string{talkSaid("clear the prompt in api"), talkReply("Done?")}
	for _, tc := range []struct {
		what string
		more []string
	}{
		{"a message from the desk", []string{talkSaid("wait")}},
		{"a watch that ended", []string{talkNotice}},
		{"a notice in the queue", []string{`{"type":"queue-operation","operation":"enqueue","content":"x"}`}},
		{"a notice being handed over", []string{`{"type":"queue-operation","operation":"enqueue"}`, `{"type":"queue-operation","operation":"dequeue"}`}},
		{"a message handed over in the middle of a turn", []string{`{"type":"attachment","attachment":{"type":"queued_command","prompt":"x"}}`}},
		{"thinking", []string{talkNotice, talkThinking}},
		{"words before a tool", []string{talkNotice, talkPreface}},
		{"a tool running", []string{talkNotice, talkPreface, talkTool}},
		{"a tool's result", []string{talkNotice, talkTool, talkResult}},
		{"the read-back", []string{talkNotice, talkReply("I will send C-u to api. Yes?")}},
		{"the same words again", []string{talkNotice, talkReply("Done?")}},
		{"the same exchange again", first},
	} {
		for _, state := range []string{"Background:1", "Idle"} {
			s := conductorSession()
			s.State = state
			g := newTalkRig(t, s, first...)
			turn := g.turn()
			g.add(tc.more...)
			g.refused(tc.what+", "+state, g.say(turn, "yes"), http.StatusConflict, "moved")
			// Nor with a turn taken while the conductor was still at it.
			if !strings.Contains(tc.more[len(tc.more)-1], `"text"`) || strings.Contains(tc.more[len(tc.more)-1], "tool_use") {
				g.refused(tc.what+", newer turn, "+state, g.say(g.turn(), "yes"), http.StatusConflict, "moved")
				g.add(talkReply("I will send C-u to api. Yes?"))
			}
			if rec := g.say(g.turn(), "yes"); rec.Code != http.StatusOK {
				t.Errorf("%s, %s: with the current turn: %d %s", tc.what, state, rec.Code, rec.Body)
			}
		}
	}
}

// What Claude Code notes down after a turn does not end the turn's welcome.
func TestPhoneTurnOutlastsBookkeeping(t *testing.T) {
	g := newTalkRig(t, conductorSession(), talkSaid("hi"), talkReply("Hello."))
	turn := g.turn()
	if turn == "" || turn != g.turn() {
		t.Fatalf("turn %q is not steady", turn)
	}
	g.add(`{"type":"attachment","attachment":{"type":"hook_success"}}`, `{"type":"system","subtype":"turn_duration"}`,
		`{"type":"file-history-snapshot"}`, `{"type":"pr-link"}`,
		`{"type":"queue-operation","operation":"enqueue"}`, `{"type":"queue-operation","operation":"remove"}`,
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"an agent's"}]}}`,
		`{"type":"system","subtype":"compact_boundary"}`, `{"type":"user","isCompactSummary":true,"message":{"content":"summary"}}`)
	if rec := g.say(turn, "yes"); rec.Code != http.StatusOK {
		t.Errorf("after bookkeeping: %d %s", rec.Code, rec.Body)
	}
}

// The reply can start between the checks and the typing.
func TestPhoneSendLooksAgainBeforeTyping(t *testing.T) {
	g := newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn := g.turn()
	g.r.tmux = &talkCapture{g.ft, func() { g.add(talkNotice) }}
	g.refused("moved during the screen check", g.say(turn, "yes"), http.StatusConflict, "moved")

	g = newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn = g.turn()
	ep := webRemoteEpisode(g.s)
	g.r.tmux = &talkCapture{g.ft, func() { busy := g.s; busy.State = "Thinking"; g.publish(busy) }}
	g.refused("published as busy meanwhile", g.post(remoteSendReq{Name: "a", Episode: ep, Turn: turn, Text: "yes", Phone: true}), http.StatusConflict, "moved")
}

// talkCapture does something just after each look at the screen.
type talkCapture struct {
	*fakeRemoteTmux
	then func()
}

func (c *talkCapture) capture(pane string, escapes bool, back int) (string, error) {
	defer c.then()
	return c.fakeRemoteTmux.capture(pane, escapes, back)
}

// With the transcript unreadable, missing or half written there is no telling
// what he is answering.
func TestPhoneSendFailsClosed(t *testing.T) {
	g := newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn := g.turn()
	g.addRaw(`{"type":"assistant","mess`)
	g.refused("a line half written", g.say(turn, "yes"), http.StatusConflict, "moved")
	if err := os.Remove(g.path); err != nil {
		t.Fatal(err)
	}
	g.refused("transcript gone", g.say(turn, "yes"), http.StatusConflict, "moved")
	if err := os.Mkdir(g.path, 0o700); err != nil {
		t.Fatal(err)
	}
	g.refused("transcript unreadable", g.say(turn, "yes"), http.StatusConflict, "moved")
	g.refused("and the turn it gives then", g.say("0@", "yes"), http.StatusConflict, "moved")
	g.r.convo = nil
	g.refused("no way to read one", g.say(turn, "yes"), http.StatusConflict, "moved")

	// The same place in another conversation is another turn.
	g = newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn = g.turn()
	g.path = filepath.Join(t.TempDir(), "next.jsonl")
	g.add(talkReply("Hello."))
	g.refused("another conversation", g.say(turn, "yes"), http.StatusConflict, "moved")
}

// A conductor nobody has spoken to is published as Starting, and has no
// transcript until its first prompt: his first words may come from the phone.
func TestPhoneSendToAFreshConductor(t *testing.T) {
	s := conductorSession()
	s.State = "Starting"
	g := newTalkRig(t, s)
	turn := g.turn()
	if turn == "" {
		t.Fatal("no turn for a fresh conductor")
	}
	g.ft.set(func(f *fakeRemoteTmux) { f.screens["%1"] = "  starting up\n" })
	g.refused("before its prompt is drawn", g.say(turn, "hello"), http.StatusConflict, "unrecognized")
	g.ft.set(func(f *fakeRemoteTmux) { f.screens["%1"] = idleScreen("") })
	if rec := g.say(turn, "hello"); rec.Code != http.StatusOK {
		t.Fatalf("first words: %d %s", rec.Code, rec.Body)
	}
	// Once there is a conversation, that turn is over.
	g = newTalkRig(t, s)
	turn = g.turn()
	g.add(talkSaid("from the desk"), talkReply("Hello."))
	g.refused("spoken to meanwhile", g.say(turn, "yes"), http.StatusConflict, "moved")
	// No transcript in any other state is one that was not found.
	g = newTalkRig(t, conductorSession())
	g.refused("resting without a transcript", g.say(turn, "yes"), http.StatusConflict, "moved")
}

// Sends without the phone mark are as they were, for the conductor too.
func TestConductorTurnKeepsOtherSends(t *testing.T) {
	g := newTalkRig(t, conductorSession(), talkSaid("hi"), talkReply("Hello."))
	turn := g.turn()
	g.add(talkNotice, talkReply("Hello."))
	if rec := g.post(remoteSendReq{Name: "a", Episode: webRemoteEpisode(g.s), Text: "/voice call", Turn: turn}); rec.Code != http.StatusOK {
		t.Errorf("a one-tap reply with the same last words: %d %s", rec.Code, rec.Body)
	}
	if got := g.ft.log(); len(got) == 0 || got[0] != "type %1 /voice call" {
		t.Errorf("typed %q", got)
	}
	g = newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn = g.turn()
	g.add(talkReply("Something else."))
	g.refused("a one-tap reply for an earlier turn", g.post(remoteSendReq{Name: "a", Episode: webRemoteEpisode(g.s), Text: "go", Turn: turn}), http.StatusConflict, "moved")

	idle := idleSession()
	if g = newTalkRig(t, idle, talkReply("Hello.")); g.turn() != "" {
		t.Error("a waiting session that is not the conductor was given a turn")
	}
	if g = newTalkRig(t, restingSession(), talkReply("Hello.")); strings.Contains(g.turn(), "@") {
		t.Error("a resting session that is not the conductor was given the conductor's turn")
	}
}

const (
	talkEnqueue = `{"type":"queue-operation","operation":"enqueue","content":"x"}`
	talkDequeue = `{"type":"queue-operation","operation":"dequeue"}`
	talkOnCall  = `{"type":"system","subtype":"voice_call_talk","isMeta":true,"queueTranscriptOnly":true,"origin":{"kind":"voice-call"},"content":"x"}`
	// talkFolded is call talk handed over inside a turn; it left the queue by a
	// remove, not a dequeue.
	talkFolded = `{"type":"system","subtype":"voice_call_talk","isMeta":true,"origin":{"kind":"voice-call"},"content":"x","fold":{"renderedRole":"user"}}`
	talkCaveat = `{"type":"user","isMeta":true,"message":{"role":"user","content":"<local-command-caveat>x</local-command-caveat>"}}`
	talkOutput = `{"type":"system","subtype":"local_command","content":"<local-command-stdout>x</local-command-stdout>"}`
	talkColor  = `{"type":"system","subtype":"local_command","content":"<command-name>/color</command-name><command-args>red</command-args>"}`
	talkResume = `{"type":"attachment","timestamp":"2026-12-29T10:00:05.000Z","attachment":{"type":"hook_success","hookEvent":"SessionStart","hookName":"SessionStart:resume","toolUseID":"run-2"}}`
)

// talkAt is line stamped sec seconds past 10:00; talkResume is at 5.
func talkAt(sec int, line string) string {
	return fmt.Sprintf(`{"timestamp":"2026-12-29T10:00:%02d.000Z",%s`, sec, line[1:])
}

// talkRun is a SessionStart record of a run.
func talkRun(sec int, run string) string {
	return talkAt(sec, fmt.Sprintf(`{"type":"attachment","attachment":{"type":"hook_success","hookName":"SessionStart:resume","toolUseID":%q}}`, run))
}

func talkCommand(name string) string {
	return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":"<command-name>%s</command-name><command-args>x</command-args>"}}`, name)
}

// After any of these the conductor sits at its prompt: a turn from before is
// old, and the one the next poll gives is taken.
func TestPhoneReachesAConductorAtItsPrompt(t *testing.T) {
	for what, lines := range map[string][]string{
		"talk on a call":                      {talkEnqueue, talkDequeue, talkOnCall},
		"several, handed over together":       {talkEnqueue, talkEnqueue, talkDequeue, talkDequeue, talkOnCall, talkOnCall},
		"/voice, then talk":                   {talkCaveat, talkCommand("/voice"), talkOutput, talkEnqueue, talkDequeue, talkOnCall},
		"/voice alone":                        {talkCaveat, talkCommand("/voice"), talkOutput},
		"a command nobody listed":             {talkCaveat, talkCommand("/brand-new"), talkOutput},
		"a command that was queued":           {talkEnqueue, talkDequeue, talkColor, talkOutput},
		"a queued command, talk behind it":    {talkEnqueue, talkDequeue, talkCaveat, talkCommand("/voice"), talkOutput, talkOnCall},
		"a notice for an agent":               {talkEnqueue, `{"type":"queue-operation","operation":"remove","reason":"delivered_to_agent"}`, talkOnCall},
		"a notice lost with an earlier run":   {talkAt(1, talkEnqueue), talkResume, talkOnCall},
		"a handover lost with an earlier run": {talkAt(1, talkEnqueue), talkAt(1, talkDequeue), talkResume, talkOnCall},
	} {
		g := newTalkRig(t, conductorSession(), talkSaid("hi"), talkReply("Hello."))
		turn := g.turn()
		g.add(lines...)
		g.refused(what+", old turn", g.say(turn, "yes"), http.StatusConflict, "moved")
		if rec := g.say(g.turn(), "yes"); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", what, rec.Code, rec.Body)
		}
	}
	// A notice lost with an earlier run is no turn: the reply is still newest.
	g := newTalkRig(t, conductorSession(), talkReply("Hello."), talkAt(1, talkEnqueue))
	turn := g.turn()
	g.refused("the notice waiting", g.say(turn, "yes"), http.StatusConflict, "moved")
	g.add(talkResume)
	if rec := g.say(turn, "yes"); rec.Code != http.StatusOK {
		t.Errorf("after the resume: %d %s", rec.Code, rec.Body)
	}
}

// A prompt handed over while Claude Code starts is queued and taken out before
// the SessionStart records are written, with later stamps: only what is stamped
// before the run's oldest one went with an earlier run.
func TestPhoneQueueAcrossRuns(t *testing.T) {
	const noStamp = `{"type":"attachment","attachment":{"type":"hook_success","hookName":"SessionStart:resume","toolUseID":"run-2"}}`
	absorbed := `{"type":"queue-operation","operation":"remove","reason":"absorbed_mid_turn"}`
	for _, tc := range []struct {
		what  string
		lines []string
		rests bool
	}{
		{"an old notice", []string{talkAt(1, talkEnqueue), talkRun(5, "b"), talkRun(6, "b")}, true},
		{"an old handover", []string{talkAt(1, talkEnqueue), talkAt(1, talkDequeue), talkRun(5, "b")}, true},
		{"a turn that died unwritten", []string{talkAt(1, talkEnqueue), talkAt(2, absorbed), talkRun(5, "b")}, true},
		{"lost between two runs", []string{talkRun(5, "b"), talkAt(20, talkEnqueue), talkRun(30, "c")}, true},
		{"lost before two runs", []string{talkAt(1, talkEnqueue), talkRun(5, "b"), talkRun(30, "c")}, true},

		{"a prompt handed over at the start", []string{talkAt(7, talkEnqueue), talkAt(7, talkDequeue), talkRun(5, "b"), talkRun(8, "b")}, false},
		{"stamped with the oldest record", []string{talkAt(5, talkEnqueue), talkAt(5, talkDequeue), talkRun(5, "b")}, false},
		{"between the run's records", []string{talkRun(5, "b"), talkAt(6, talkEnqueue), talkAt(6, talkDequeue), talkRun(8, "b")}, false},
		{"an old notice, then a prompt at the start", []string{talkAt(1, talkEnqueue), talkAt(7, talkEnqueue), talkAt(7, talkDequeue), talkRun(5, "b")}, false},
		{"a queue record with no stamp", []string{talkEnqueue, talkDequeue, talkRun(5, "b")}, false},
		{"a queue record with a bad stamp", []string{`{"type":"queue-operation","operation":"dequeue","timestamp":"soon"}`, talkRun(5, "b")}, false},
		{"a run with no stamp", []string{talkAt(1, talkEnqueue), noStamp}, false},
		{"a run with one record unstamped", []string{talkAt(1, talkEnqueue), noStamp, talkRun(5, "run-2")}, false},
	} {
		at, _, rests, err := newestTurn([]byte(strings.Join(append([]string{talkReply("Hello.")}, tc.lines...), "\n")+"\n"), false)
		if err != nil || rests != tc.rests || at != 0 {
			t.Errorf("%s: at %d, resting %v, %v, want resting %v", tc.what, at, rests, err, tc.rests)
		}
	}
	// And through a send.
	g := newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn := g.turn()
	g.add(talkAt(7, talkEnqueue), talkAt(7, talkDequeue), talkResume)
	g.refused("a turn that is starting", g.say(turn, "yes"), http.StatusConflict, "moved")
}

// Call talk and local commands beside a turn that is running, or about to,
// say nothing about that turn.
func TestPhoneWaitsBesideTalkAndCommands(t *testing.T) {
	for what, lines := range map[string][]string{
		"talk, then a notice handed over":      {talkEnqueue, talkDequeue, talkOnCall, talkEnqueue, talkDequeue},
		"two handed over, one of them talk":    {talkEnqueue, talkEnqueue, talkDequeue, talkDequeue, talkOnCall},
		"a notice handed over, talk folded":    {talkEnqueue, talkDequeue, talkFolded},
		"talk during a turn":                   {talkNotice, talkEnqueue, talkDequeue, talkOnCall},
		"a command during a turn":              {talkNotice, talkColor, talkOutput},
		"a command during a skill's turn":      {talkCommand("/done"), talkColor, talkOutput},
		"a skill":                              {talkCommand("/done")},
		"a command with no output yet":         {talkCaveat, talkCommand("/brand-new")},
		"output with no command":               {talkNotice, talkOutput},
		"a turn not written yet took a notice": {talkEnqueue, `{"type":"queue-operation","operation":"remove","reason":"absorbed_mid_turn"}`},
		"a notice after the resume":            {talkResume, talkEnqueue},
		"a hook that answered late":            {talkEnqueue, talkDequeue, strings.Replace(talkResume, "hook_success", "async_hook_response", 1)},
		"a compaction is not a new run":        {talkEnqueue, talkDequeue, strings.Replace(talkResume, ":resume", ":compact", 1)},
	} {
		g := newTalkRig(t, conductorSession(), talkSaid("hi"), talkReply("Hello."))
		g.add(lines...)
		g.refused(what, g.say(g.turn(), "yes"), http.StatusConflict, "moved")
	}
}

// /voice starts or ends the call and no reply follows it: what is said on the
// call comes in records of its own.
func TestVoiceCommandLeavesTheConductorIdle(t *testing.T) {
	ev, ok := parseEvent(talkCommand("/voice"))
	if !ok {
		t.Fatal("not read")
	}
	if s := classifyState([]Event{ev}, 0, time.Time{}, 0, time.Now()); s.Kind != StateIdle {
		t.Errorf("after /voice: %+v, want idle", s)
	}
	spoken, _ := parseEvent(`{"type":"user","spokenOnCall":{},"message":{"content":"hello"}}`)
	if s := classifyState([]Event{ev, spoken}, 0, time.Time{}, 0, time.Now()); s.Kind != StateThinking {
		t.Errorf("after words on the call: %+v, want thinking", s)
	}
}

func TestPhoneSendWhileLimited(t *testing.T) {
	s := conductorSession()
	s.State = "Limited:1795198200"
	g := newTalkRig(t, s, talkReply("Hello."))
	rec := g.say(g.turn(), "yes")
	g.refused("limited", rec, http.StatusConflict, "moved")
	if !strings.Contains(rec.Body.String(), "usage limit") || strings.Contains(rec.Body.String(), "working") {
		t.Errorf("limited: %s", rec.Body)
	}
}

func TestPhoneRefusalLogsNoWords(t *testing.T) {
	log := captureTeardown(t)
	g := newTalkRig(t, conductorSession(), talkReply("Hello."))
	turn := g.turn()
	g.add(talkNotice)
	g.refused("working", g.say(turn, "walnut"), http.StatusConflict, "moved")
	if got := log(); !strings.Contains(got, "still working") || strings.Contains(got, "walnut") {
		t.Errorf("log %q", got)
	}
}

func TestConductorPlaceReadsBack(t *testing.T) {
	// The newest turn is further up than the first read goes.
	pad := `{"type":"file-history-snapshot","x":"` + strings.Repeat("x", talkTailMin) + `"}`
	g := newTalkRig(t, conductorSession(), talkSaid("hi"), talkReply("Hello."), pad, pad)
	if p, err := readConductorPlace(g.path); err != nil || !p.resting || p.name == "" {
		t.Errorf("far up: %+v, %v", p, err)
	}
	for what, line := range map[string]string{
		"interrupted":     `{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
		"a local command": `{"type":"user","message":{"content":"<local-command-stdout>ok</local-command-stdout>"}}`,
	} {
		g := newTalkRig(t, conductorSession(), talkSaid("hi"), line)
		if p, err := readConductorPlace(g.path); err != nil || !p.resting {
			t.Errorf("%s: %+v, %v, want at its prompt", what, p, err)
		}
	}
	g = newTalkRig(t, conductorSession(), `not json`)
	if _, err := readConductorPlace(g.path); err == nil {
		t.Error("a line that is not JSON is not known to be bookkeeping")
	}
}

func TestConvoPhonePrompt(t *testing.T) {
	item := func(line string) convoItem {
		t.Helper()
		rec, ok := parseConvoLine([]byte(line), 0)
		if !ok || len(rec.Items) != 1 {
			t.Fatalf("%s: %+v, %v", line, rec, ok)
		}
		return rec.Items[0]
	}
	if it := item(talkSaid("[phone] yes")); it.Text != "yes" || !it.Phone || it.Kind != "prompt" {
		t.Errorf("from the phone: %+v", it)
	}
	if it := item(`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"[phone] yes"}}`); it.Text != "yes" || !it.Phone {
		t.Errorf("queued: %+v", it)
	}
	for _, line := range []string{
		talkSaid("yes"), talkSaid("he said [phone] yes"), talkSaid("[phone]yes"),
		`{"type":"user","isMeta":true,"origin":{"kind":"peer","fromMode":"prompting","body":"[phone] yes"},"message":{"content":"x"}}`,
		`{"type":"user","origin":{"kind":"peer"},"message":{"content":"[phone] yes"}}`,
		talkReply("[phone] yes"),
	} {
		if it := item(line); it.Phone || it.Kind == "prompt" && it.Text == "yes" && line != talkSaid("yes") {
			t.Errorf("%s: read as his phone: %+v", line, it)
		}
	}
	// The same word from the desk and the phone is two messages.
	a, _ := parseConvoLine([]byte(`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"yes"}}`), 0)
	b, _ := parseConvoLine([]byte(talkSaid("[phone] yes")), 200)
	if got := convoItems([]convoRec{a, b}); len(got) != 2 {
		t.Errorf("merged into %+v", got)
	}
}

// The lobby's own check of a yes takes one from the phone, after the proposal
// only.
func TestPhoneYesCountsAfterTheProposal(t *testing.T) {
	for d, want := range map[time.Duration]bool{-time.Second: false, 0: false, time.Second: true} {
		line := fmt.Sprintf(`{"type":"user","promptSource":"typed","origin":{"kind":"human"},"timestamp":%q,"message":{"role":"user","content":"[phone] yes"}}`, yesStamp(d))
		if got, err := voiceSpokeAfter(yesFile(t, line), yesAt); err != nil || got != want {
			t.Errorf("said %s from the proposal: %v, %v, want %v", d, got, err, want)
		}
	}
}

const talkStartPath = "/api/remote/conductor/start"

func TestConductorStart(t *testing.T) {
	start := func(h http.Handler) *httptest.ResponseRecorder {
		return remoteDoRaw(t, h, "POST", talkStartPath, "Bearer "+testRemoteToken, "{}")
	}
	calls := fakeVoiceStart(t, nil)
	r, ft, h := newTestRemote(t, testFleet(idleSession()), nil)
	if rec := start(h); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true}` || *calls != 1 {
		t.Errorf("start: %d %s, %d calls", rec.Code, rec.Body, *calls)
	}
	if got := ft.log(); len(got) != 0 {
		t.Errorf("the lobby's terminal was touched: %q", got)
	}
	r.launchMu.Lock()
	if rec := start(h); rec.Code != http.StatusConflict || remoteCode(t, rec) != "busy" || *calls != 1 {
		t.Errorf("while one starts: %d %s, %d calls", rec.Code, rec.Body, *calls)
	}
	r.launchMu.Unlock()
	if rec := remoteDoRaw(t, h, "POST", talkStartPath, "Bearer "+testRemoteToken, `{"dir":"/x"}`); rec.Code != http.StatusBadRequest || *calls != 1 {
		t.Errorf("with a field: %d %s, %d calls", rec.Code, rec.Body, *calls)
	}

	_, _, h = newTestRemote(t, testFleet(conductorSession()), nil)
	if rec := start(h); rec.Code != http.StatusConflict || remoteCode(t, rec) != "running" || *calls != 1 {
		t.Errorf("with one listed: %d %s, %d calls", rec.Code, rec.Body, *calls)
	}

	fakeVoiceStart(t, errors.New("a session named voice already exists"))
	_, _, h = newTestRemote(t, testFleet(), nil)
	for range 2 { // a failure leaves the way free
		if rec := start(h); rec.Code != http.StatusBadGateway || remoteCode(t, rec) != "launch" || !strings.Contains(rec.Body.String(), "a session named voice already exists") {
			t.Errorf("failed: %d %s", rec.Code, rec.Body)
		}
	}
}

// The lobby's own start may be making the session at that moment, not marked
// yet: that is a conductor, not a stranger in its place.
func TestConductorStartBesideTheLobbys(t *testing.T) {
	fakeVoiceStart(t, errors.New("a session named voice already exists that isn't the conductor; rename or close it"))
	fleet := testFleet()
	r, _, h := newTestRemote(t, fleet, nil)
	start := func() *httptest.ResponseRecorder {
		return remoteDoRaw(t, h, "POST", talkStartPath, "Bearer "+testRemoteToken, "{}")
	}
	if rec := start(); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "check the list") {
		t.Errorf("a stranger: %d %s", rec.Code, rec.Body)
	}
	looks := 0
	r.sleep = func(time.Duration) {
		if looks++; looks == 2 {
			fleet.publish(swSnapshot{Sessions: []swSession{conductorSession()}}, RateLimits{}, false, nil, rt0)
		}
	}
	if rec := start(); rec.Code != http.StatusConflict || remoteCode(t, rec) != "running" {
		t.Errorf("marked meanwhile: %d %s", rec.Code, rec.Body)
	}
}

// deadlineRecorder is a response that takes a write deadline.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	by time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(by time.Time) error { d.by = by; return nil }

func TestConductorStartOutlastsTheLaunch(t *testing.T) {
	fakeVoiceStart(t, nil)
	r, _, _ := newTestRemote(t, testFleet(), nil)
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	r.handleConductorStart(rec, httptest.NewRequest("POST", talkStartPath, strings.NewReader("{}")))
	if left := time.Until(rec.by); left < swLaunchTimeout+swLaunchWaitDelay {
		t.Errorf("the answer may take %s, less than a launch", left)
	}
}

func TestConductorStartAccess(t *testing.T) {
	calls := fakeVoiceStart(t, nil)
	_, _, h := newTestRemote(t, testFleet(), nil)
	for _, auth := range []string{"", "Bearer wrong-token-wrong-token", testRemoteToken} {
		if rec := remoteDoRaw(t, h, "POST", talkStartPath, auth, "{}"); rec.Code != http.StatusUnauthorized {
			t.Errorf("with %q: %d, want 401", auth, rec.Code)
		}
	}
	do := func(change func(*http.Request)) int {
		req := httptest.NewRequest("POST", talkStartPath, strings.NewReader("{}"))
		req.RemoteAddr, req.Host = "127.0.0.1:5555", "localhost:7474"
		req.Header.Set("Authorization", "Bearer "+testRemoteToken)
		req.Header.Set("Content-Type", "application/json")
		change(req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := do(func(r *http.Request) { r.RemoteAddr = "203.0.113.9:4444" }); c != http.StatusForbidden {
		t.Errorf("off the tailnet: %d, want 403", c)
	}
	if c := do(func(r *http.Request) { r.Host = "example.com" }); c != http.StatusForbidden {
		t.Errorf("another host: %d, want 403", c)
	}
	if c := do(func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); c != http.StatusUnsupportedMediaType {
		t.Errorf("a form post: %d, want 415", c)
	}
	if c := do(func(r *http.Request) { r.Method = "GET" }); c == http.StatusOK {
		t.Errorf("a GET: %d", c)
	}
	_, _, off := newTestRemoteWith(t, testFleet(), nil, "", errors.New("no token set"))
	if rec := remoteDoRaw(t, off, "POST", talkStartPath, "Bearer "+testRemoteToken, "{}"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("with no token set up: %d, want 503", rec.Code)
	}
	if *calls != 0 {
		t.Errorf("%d starts got through", *calls)
	}
}
