package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func restingSession() swSession {
	s := idleSession()
	s.State, s.Prompt = "Background:1", "first prompt"
	return s
}

// A session at its prompt with background work running (the voice conductor's
// always is) gets drafted replies, one draft per turn, and stays off the queue.
func TestRemoteRestingSessionSuggests(t *testing.T) {
	for _, state := range []string{"Background:1", "Unsure:2"} {
		s := restingSession()
		s.State = state
		fleet := testFleet(s)
		gen := &fakeSuggester{out: []remoteSuggestion{{Label: "x", Text: "do x"}}}
		_, ft, h := newTestRemote(t, fleet, gen)
		ft.screens["%1"] = idleScreen("")
		view := func() remoteSessionView {
			return decodeSessionView(t, remoteDo(t, h, "GET", "/api/remote/session?name=a", testRemoteToken, nil))
		}
		waitFor(t, state+" to be drafted for", func() bool { return view().Suggestions.Status == suggestStatusReady })
		if v := view(); v.Session.Waiting || !v.Session.Resting || v.Session.Queue != 0 {
			t.Errorf("%s: session %+v, want resting and not waiting or queued", state, v.Session)
		}
		if n := gen.count(); n != 1 {
			t.Errorf("%s: %d calls for one turn, want 1", state, n)
		}
		// The next turn ends with the same work running: same state and Since.
		s.Prompt = "second prompt"
		fleet.publish(swSnapshot{Sessions: []swSession{s}}, RateLimits{}, false, nil, rt0)
		view()
		waitFor(t, state+"'s next turn to be drafted for", func() bool { return gen.count() == 2 })
	}
	if remoteResting("Thinking") || remoteResting("Idle") || remoteResting("") {
		t.Error("a working, idle or unpublished session reads as resting")
	}
	if a, b := restingTurn(restingSession(), "one"), restingTurn(restingSession(), "two"); a == b {
		t.Error("two replies to one prompt share an episode")
	}
}

// After a turn, a session with background work is back in the episode it was
// answered in; the second reply must not be refused as already answered.
func TestRemoteRestingSessionTakesASecondReply(t *testing.T) {
	for _, seen := range []bool{true, false} { // whether a queue poll caught the turn
		s := restingSession()
		fleet := testFleet(s)
		_, ft, h := newTestRemote(t, fleet, nil)
		ft.screens["%1"] = idleScreen("")
		send := func() int {
			return remoteDo(t, h, "POST", "/api/remote/send", testRemoteToken,
				remoteSendReq{Name: "a", Episode: webRemoteEpisode(s), Text: "go"}).Code
		}
		if c := send(); c != http.StatusOK {
			t.Fatalf("first send: %d", c)
		}
		if c := send(); c != http.StatusConflict {
			t.Errorf("a double send before the session moved: %d, want refused", c)
		}
		if seen {
			busy := s
			busy.State, busy.Since = "Thinking", rt0.Add(time.Minute)
			fleet.publish(swSnapshot{Sessions: []swSession{busy}}, RateLimits{}, false, nil, rt0)
			remoteDo(t, h, "GET", "/api/remote/queue", testRemoteToken, nil)
		} else {
			s.Prompt = "go"
		}
		fleet.publish(swSnapshot{Sessions: []swSession{s}}, RateLimits{}, false, nil, rt0)
		if c := send(); c != http.StatusOK {
			t.Errorf("turn seen %v: second reply: %d, want sent", seen, c)
		}
	}
}

// A prompt that is slow to come back after the dismissing Esc is waited for.
func TestRemoteSendWaitsForThePromptAfterDismiss(t *testing.T) {
	for _, tc := range []struct {
		polls int
		code  int
	}{{3, http.StatusOK}, {remoteEscapePolls + 1, http.StatusConflict}} {
		s := idleSession()
		s.State = "Asking"
		r, ft, h := newTestRemote(t, testFleet(s), nil)
		ft.screens["%1"] = readFixture(t, "dialog_v2_ask_single.txt")
		ft.escapeScreen = "  redrawing\n"
		n := 0
		r.sleep = func(d time.Duration) {
			if d == remoteEscapePoll {
				if n++; n == tc.polls {
					ft.mu.Lock()
					ft.screens["%1"] = idleScreen("")
					ft.mu.Unlock()
				}
			}
		}
		rec := remoteDo(t, h, "POST", "/api/remote/send", testRemoteToken,
			remoteSendReq{Name: "a", Episode: webRemoteEpisode(s), Text: "neither", Escape: true})
		typed := strings.Contains(strings.Join(ft.log(), "\n"), "type %1")
		if rec.Code != tc.code || typed != (tc.code == http.StatusOK) {
			t.Errorf("prompt back after %d polls: %d %s, typed %v", tc.polls, rec.Code, rec.Body, typed)
		}
	}
}

// One open question is one episode from the hook's marker, through its
// tool_use reaching the transcript, to the permission probe seeing its footer.
func TestOpenQuestionStaysOneState(t *testing.T) {
	asked := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	mark := asked.Add(100 * time.Millisecond)
	events := []Event{{Type: "assistant", Timestamp: asked.Format(time.RFC3339Nano), ToolUses: []ToolUse{{ID: "q", Name: askToolName}}}}
	permit := permitMarker{At: asked.Add(30 * time.Second)}
	before := askOverride(State{Kind: StateThinking}, nil, mark)
	after := permitOverride(askOverride(classifyState(events, 0, time.Time{}, 0, time.Now()), events, mark), permit, true)
	if before != after || after.Kind != StateAsking {
		t.Errorf("the question went from %+v to %+v", before, after)
	}
	// Nor does another tool finishing beside it, or the quiet watch, move it.
	other := append(events, Event{Type: "user", Timestamp: asked.Add(9 * time.Second).Format(time.RFC3339Nano), ToolResults: []ToolResult{{ToolUseID: "other"}}})
	if s := askOverride(classifyState(other, 0, time.Time{}, 0, time.Now()), other, mark); s != before {
		t.Errorf("beside another tool: %+v, want %+v", s, before)
	}
	q := classifyState(events, 0, time.Time{}, 0, time.Now())
	if s := quietOverride(q, quietWatch{up: true, dialog: quietPermissionDialog, upSince: time.Now()}); s != q {
		t.Errorf("the quiet watch made it %+v", s)
	}
	// With no marker the tool call still stands for the question.
	if s := permitOverride(classifyState(events, 0, time.Time{}, 0, time.Now()), permit, true); s.ToolName != askToolName || s.Kind != StateTool {
		t.Errorf("without a marker: %+v", s)
	}
	// A leftover marker from an earlier question is not this one's.
	if s := askOverride(classifyState(events, 0, time.Time{}, 0, time.Now()), events, asked.Add(-time.Hour)); s.Kind != StateTool {
		t.Errorf("a stale marker applied: %+v", s)
	}
}

// A one-tap reply drafted for one turn of a resting session is refused once
// another turn has ended, though the episode is the same.
func TestRemoteRestingReplyIsForItsTurn(t *testing.T) {
	s := restingSession()
	fleet := testFleet(s)
	_, ft, h := newTestRemote(t, fleet, nil)
	ft.screens["%1"] = idleScreen("")
	turn := decodeSessionView(t, remoteDo(t, h, "GET", "/api/remote/session?name=a", testRemoteToken, nil)).Session.Turn
	if turn == "" {
		t.Fatal("a resting session's view names no turn")
	}
	tap := func() int {
		return remoteDo(t, h, "POST", "/api/remote/send", testRemoteToken,
			remoteSendReq{Name: "a", Episode: webRemoteEpisode(s), Text: "yes", Turn: turn}).Code
	}
	next := s
	next.Prompt = "from the desk"
	fleet.publish(swSnapshot{Sessions: []swSession{next}}, RateLimits{}, false, nil, rt0)
	if c := tap(); c != http.StatusConflict || len(ft.log()) != 0 {
		t.Errorf("a reply for an earlier turn: %d, calls %q", c, ft.log())
	}
	fleet.publish(swSnapshot{Sessions: []swSession{s}}, RateLimits{}, false, nil, rt0)
	if c := tap(); c != http.StatusOK {
		t.Errorf("a reply for this turn: %d", c)
	}
}
