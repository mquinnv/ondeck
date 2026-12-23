package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVoiceProposalsStore(t *testing.T) {
	var ps voiceProposals
	now := time.Now()
	runs := func(word string) func(context.Context) voiceRunResult {
		return func(context.Context) voiceRunResult { return voiceRunResult{Result: word} }
	}
	p := ps.put("tmux", []string{"COMMAND x"}, runs("one"), now)
	if !regexp.MustCompile(`^[a-z0-9]{6}$`).MatchString(p.ID) || p.Kind != "tmux" || p.Lines[0] != "COMMAND x" || !p.At.Equal(now) {
		t.Fatalf("proposal %+v", p)
	}
	for _, id := range []string{"", "nope", strings.ToUpper(p.ID) + "x"} {
		if _, refused := ps.take(id, now); refused != "expired" {
			t.Errorf("take(%q) = %q, want expired", id, refused)
		}
	}
	if got, refused := ps.take(p.ID, now.Add(time.Minute)); refused != "" || got.run(context.Background()).Result != "one" {
		t.Errorf("first take refused %q", refused)
	}
	if _, refused := ps.take(p.ID, now); refused != "expired" {
		t.Errorf("second take = %q, want expired", refused)
	}

	// A new proposal takes the place of the last.
	a := ps.put("tmux", nil, runs("a"), now)
	b := ps.put("tmux", nil, runs("b"), now)
	if a.ID == b.ID {
		t.Fatal("the same ID twice")
	}
	if _, refused := ps.take(a.ID, now); refused != "expired" {
		t.Errorf("replaced proposal: %q, want expired", refused)
	}
	if _, refused := ps.take(b.ID, now); refused != "" {
		t.Errorf("the new proposal: %q", refused)
	}

	for _, c := range []struct {
		age  time.Duration
		want string
	}{{voiceProposalLife - time.Second, ""}, {voiceProposalLife, "expired"}, {-time.Minute, "expired"}} {
		p := ps.put("tmux", nil, runs("c"), now)
		if _, ok := ps.peek(p.ID, now.Add(c.age)); ok != (c.want == "") {
			t.Errorf("peek at age %v: %v", c.age, ok)
		}
		if _, refused := ps.take(p.ID, now.Add(c.age)); refused != c.want {
			t.Errorf("take at age %v: %q, want %q", c.age, refused, c.want)
		}
	}
}

// proposeHub is a voice hub with a kind "test" that counts its runs, and a
// speech check the test sets.
type proposeHub struct {
	*remoteHub
	h     http.Handler
	spoke bool
	err   error
	after time.Time
	runs  atomic.Int32
	res   voiceRunResult
}

func newProposeHub(t *testing.T) *proposeHub {
	t.Helper()
	p := &proposeHub{spoke: true, res: voiceRunResult{Result: "done", Output: "ok"}}
	p.remoteHub, p.h, _ = voiceTestHub(t, nil, newFakeRemote())
	p.spokeFn = func(after time.Time) (bool, error) { p.after = after; return p.spoke, p.err }
	voiceProposalKinds["test"] = func(h *remoteHub, ctx context.Context, args []string) (voiceDraft, string) {
		if len(args) > 0 && args[0] == "refuse" {
			return voiceDraft{}, "several"
		}
		return voiceDraft{lines: []string{"COMMAND test"}, run: func(context.Context) voiceRunResult {
			p.runs.Add(1)
			return p.res
		}}, ""
	}
	t.Cleanup(func() { delete(voiceProposalKinds, "test") })
	return p
}

func postVoice(h http.Handler, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	return serve(h, remoteReq("POST", "/remote/voice/"+path, string(b), remoteTestToken))
}

func proposeID(t *testing.T, h http.Handler, kind string, args ...string) (string, []string) {
	t.Helper()
	rec := postVoice(h, "propose", map[string]any{"kind": kind, "args": args})
	var v struct {
		ID    string   `json:"id"`
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); rec.Code != 200 || err != nil || v.ID == "" {
		t.Fatalf("propose %v: %d %s", args, rec.Code, rec.Body)
	}
	return v.ID, v.Lines
}

func runVoiceID(h http.Handler, id string) (int, voiceRunResult) {
	rec := postVoice(h, "run", map[string]string{"id": id})
	var r voiceRunResult
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return rec.Code, r
}

func TestVoiceRunOnce(t *testing.T) {
	p := newProposeHub(t)
	before := time.Now()
	id, lines := proposeID(t, p.h, "test")
	if len(lines) != 1 || lines[0] != "COMMAND test" {
		t.Errorf("lines %q", lines)
	}
	if code, r := runVoiceID(p.h, id); code != 200 || r != p.res {
		t.Errorf("run: %d %+v", code, r)
	}
	if p.after.Before(before.Round(0)) || p.after.After(time.Now()) {
		t.Errorf("speech was asked for after %v, not the proposal's time", p.after)
	}
	if code, r := runVoiceID(p.h, id); code != 409 || r.Result != "expired" {
		t.Errorf("run again: %d %+v", code, r)
	}
	if n := p.runs.Load(); n != 1 {
		t.Errorf("ran %d times", n)
	}
}

func TestVoiceRunConcurrently(t *testing.T) {
	p := newProposeHub(t)
	// Both calls are past the speech check before either goes on.
	var both sync.WaitGroup
	both.Add(2)
	p.spokeFn = func(time.Time) (bool, error) { both.Done(); both.Wait(); return true, nil }
	id, _ := proposeID(t, p.h, "test")
	var wg sync.WaitGroup
	var done, expired atomic.Int32
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch _, r := runVoiceID(p.h, id); r.Result {
			case "done":
				done.Add(1)
			case "expired":
				expired.Add(1)
			}
		}()
	}
	wg.Wait()
	if p.runs.Load() != 1 || done.Load() != 1 || expired.Load() != 1 {
		t.Errorf("ran %d, done %d, expired %d, want one each", p.runs.Load(), done.Load(), expired.Load())
	}
}

func TestVoiceRunNeedsSpeech(t *testing.T) {
	p := newProposeHub(t)
	id, _ := proposeID(t, p.h, "test")
	p.spoke = false
	if code, r := runVoiceID(p.h, id); code != 409 || r.Result != "no_yes" {
		t.Errorf("silent: %d %+v", code, r)
	}
	// An error refuses even if the check also said yes.
	p.spoke, p.err = true, errors.New("unreadable")
	if code, r := runVoiceID(p.h, id); code != 409 || r.Result != "no_yes" {
		t.Errorf("unreadable: %d %+v", code, r)
	}
	if p.runs.Load() != 0 {
		t.Fatal("it ran without speech")
	}
	p.err = nil
	if code, r := runVoiceID(p.h, id); code != 200 || r.Result != "done" {
		t.Errorf("after speech: %d %+v", code, r)
	}
}

// The live check, with no session marked as the conductor and with two.
func TestVoiceRunNeedsConductor(t *testing.T) {
	marked := func(name string) swSession { return swSession{Name: name, VoiceConductor: true} }
	for _, sessions := range [][]swSession{nil, {marked("voice")}, {marked("voice"), marked("voice-2")}} {
		p := newProposeHub(t)
		p.fleet.publish(swSnapshot{Sessions: sessions}, RateLimits{}, false, nil, remoteT0)
		p.spokeFn = p.conductorSpokeAfter
		id, _ := proposeID(t, p.h, "test")
		if code, r := runVoiceID(p.h, id); code != 409 || r.Result != "no_yes" || p.runs.Load() != 0 {
			t.Errorf("%d conductors: %d %+v", len(sessions), code, r)
		}
	}
}

func TestVoiceProposeRefusals(t *testing.T) {
	p := newProposeHub(t)
	id, _ := proposeID(t, p.h, "test")
	for _, c := range []struct {
		body any
		code int
		want string
	}{
		{map[string]any{"kind": "nope", "args": []string{"x"}}, 400, "bad request"},
		{map[string]any{"kind": "test", "args": []string{"refuse"}}, 409, "several"},
		{map[string]any{"kind": "test", "args": []string{strings.Repeat("x", voiceBodyMax)}}, 413, "too large"},
	} {
		rec := postVoice(p.h, "propose", c.body)
		if got := voiceResultOf(rec.Code, rec.Body.Bytes()); rec.Code != c.code || got != c.want {
			t.Errorf("%d %q, want %d %q", rec.Code, got, c.code, c.want)
		}
	}
	// Longer than the other routes take.
	proposeID(t, p.h, "test", strings.Repeat("x", 20<<10))
	if _, r := runVoiceID(p.h, id); r.Result != "expired" {
		t.Errorf("the first proposal after a new one: %+v", r)
	}
	if rec := postVoice(p.h, "run", map[string]string{"id": ""}); rec.Code != 400 {
		t.Errorf("empty id: %d", rec.Code)
	}
	if rec := serve(p.h, remoteReq("POST", "/remote/voice/run", `{"id":"abcdef"}`, "")); rec.Code != 401 {
		t.Errorf("no token: %d", rec.Code)
	}
}

// A phone or terminal that hangs up does not cut a run short.
func TestVoiceRunOutlivesRequest(t *testing.T) {
	p := newProposeHub(t)
	var live bool
	voiceProposalKinds["test"] = func(*remoteHub, context.Context, []string) (voiceDraft, string) {
		return voiceDraft{run: func(ctx context.Context) voiceRunResult {
			_, bounded := ctx.Deadline()
			live = ctx.Err() == nil && bounded
			return voiceRunResult{Result: "done"}
		}}, ""
	}
	id, _ := proposeID(t, p.h, "test")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	serve(p.h, remoteReq("POST", "/remote/voice/run", `{"id":"`+id+`"}`, remoteTestToken).WithContext(ctx))
	if !live {
		t.Error("the run took the request's cancellation, or has no limit")
	}
}

// A no must leave nothing that a later run could carry out.
func TestVoiceCancel(t *testing.T) {
	p := newProposeHub(t)
	cancel := func(want string) {
		t.Helper()
		rec := serve(p.h, remoteReq("POST", "/remote/voice/cancel", "", remoteTestToken))
		if got := voiceResultOf(rec.Code, rec.Body.Bytes()); rec.Code != 200 || got != want {
			t.Errorf("cancel: %d %q, want %q", rec.Code, got, want)
		}
	}
	cancel("nothing proposed")
	id, _ := proposeID(t, p.h, "test")
	if rec := serve(p.h, remoteReq("POST", "/remote/voice/cancel", "", "wrong")); rec.Code != 401 {
		t.Errorf("no token: %d", rec.Code)
	}
	p.briefs.add("used", "text", time.Now())
	p.briefs.release("used", true)
	cancel("cancelled")
	if code, r := runVoiceID(p.h, id); code != 409 || r.Result != "expired" || p.runs.Load() != 0 {
		t.Errorf("run after cancel: %d %+v, ran %d", code, r, p.runs.Load())
	}
	cancel("nothing proposed")
	if _, refused := p.briefs.claim("used", time.Now()); refused != "" {
		t.Errorf("an approved brief after cancel: %q", refused)
	}
	// One too old to run is none.
	p.proposals.put("test", nil, nil, time.Now().Add(-voiceProposalLife))
	cancel("nothing proposed")
}

// The lobby must not replace itself in the middle of a run or a brief.
func TestVoiceActingHoldsRestart(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(bin, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	stamp, _ := launchBinStampOf(bin)
	if err := os.WriteFile(bin, []byte("v2-longer"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(bin, old, old); err != nil {
		t.Fatal(err)
	}
	restarts := func(h *remoteHub) bool {
		m := newSwModel("%1")
		m.launchBin, m.launchBinOK, m.voiceActing = stamp, true, h.voiceActing
		return m.shouldAutoRestart(time.Now())
	}
	if !restarts(nil) {
		t.Fatal("no restart without a remote")
	}

	p := newProposeHub(t)
	during, hung := true, false
	limit := voiceActLimit
	t.Cleanup(func() { voiceActLimit = limit })
	voiceProposalKinds["test"] = func(*remoteHub, context.Context, []string) (voiceDraft, string) {
		return voiceDraft{run: func(context.Context) voiceRunResult {
			during = restarts(p.remoteHub)
			return voiceRunResult{Result: "done"}
		}}, ""
	}
	id, _ := proposeID(t, p.h, "test")
	if !restarts(p.remoteHub) {
		t.Error("a proposal alone holds the restart")
	}
	runVoiceID(p.h, id)
	if during || !restarts(p.remoteHub) {
		t.Errorf("restart during a run %v, once done %v", during, restarts(p.remoteHub))
	}
	runVoiceID(p.h, id) // refused
	if !restarts(p.remoteHub) {
		t.Error("a refused run holds the restart")
	}

	// One that hangs stops counting, and does not count twice when it ends.
	voiceActLimit = 10 * time.Millisecond
	voiceProposalKinds["test"] = func(*remoteHub, context.Context, []string) (voiceDraft, string) {
		return voiceDraft{run: func(context.Context) voiceRunResult {
			for end := time.Now().Add(5 * time.Second); !hung && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				hung = restarts(p.remoteHub)
			}
			return voiceRunResult{Result: "done"}
		}}, ""
	}
	id, _ = proposeID(t, p.h, "test")
	runVoiceID(p.h, id)
	if n := p.acts.Load(); !hung || n != 0 {
		t.Errorf("a run that hangs lets go: %v, %d in flight after it", hung, n)
	}
	voiceActLimit = limit

	// A run that panics lets go too.
	voiceProposalKinds["test"] = func(*remoteHub, context.Context, []string) (voiceDraft, string) {
		return voiceDraft{run: func(context.Context) voiceRunResult { panic("x") }}, ""
	}
	id, _ = proposeID(t, p.h, "test")
	func() {
		defer func() { _ = recover() }()
		runVoiceID(p.h, id)
	}()
	if !restarts(p.remoteHub) {
		t.Error("a run that panicked holds the restart")
	}

	n := newNewHub(t)
	during = true
	n.briefs.add("abc234", "text", n.nowFn()).name = "alpha"
	n.briefs.release("abc234", true)
	tmux := n.tmuxFn
	n.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		during = restarts(n.remoteHub)
		return tmux(ctx, args...)
	}
	postVoice(n.h, "brief", map[string]string{"id": "abc234"})
	if during || !restarts(n.remoteHub) {
		t.Errorf("restart during a brief: %v, after it: %v", during, restarts(n.remoteHub))
	}
}
