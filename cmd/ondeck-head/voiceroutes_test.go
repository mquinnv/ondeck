package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// prioCalls records the hub's priorityFn calls as "name on".
type prioCalls struct {
	mu    sync.Mutex
	calls []string
}

func (p *prioCalls) fn(s swSession, on bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if on {
		p.calls = append(p.calls, s.Name+" on")
	} else {
		p.calls = append(p.calls, s.Name+" off")
	}
	return nil
}

func (p *prioCalls) got() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

func voiceTestHub(t *testing.T, sessions []swSession, f *fakeRemote) (*remoteHub, http.Handler, *prioCalls) {
	t.Helper()
	hub, h := remoteTestHub(t, sessions, f)
	p := &prioCalls{}
	hub.priorityFn = p.fn
	return hub, h, p
}

// commandPane makes pane show the bash permit dialog for command, and the
// empty prompt once a key lands.
func (f *fakeRemote) commandPane(t *testing.T, pane, command string) {
	t.Helper()
	f.permitPane(t, pane)
	f.capture[pane] = strings.ReplaceAll(f.capture[pane], "touch spike-marker.txt", command)
}

func getVoice(t *testing.T, h http.Handler, path string) voiceNextView {
	t.Helper()
	rec := serve(h, remoteReq("GET", path, "", remoteTestToken))
	if rec.Code != 200 {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	var v voiceNextView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%s body: %v\n%s", path, err, rec.Body)
	}
	return v
}

func voiceAnswerBody(session, episode, option, text string) string {
	m := map[string]string{"session": session, "episode": episode}
	if option != "" {
		m["option"] = option
	}
	if text != "" {
		m["text"] = text
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func idleSess(name, pane string, since time.Time) swSession {
	s := waitingSess(name, pane, since)
	s.State = "Idle"
	return s
}

// A session only the desk can answer must not trap voice on it: it moves to
// the front of the desk queue (priority) and voice goes on to the next one,
// reporting the move once.
func TestVoiceNextSkipsDeskAndMarksPriority(t *testing.T) {
	f := newFakeRemote()
	f.commandPane(t, "%1", "gh pr merge 1306 --squash")
	f.idlePane(t, "%2", "Done.")
	_, h, prio := voiceTestHub(t, []swSession{
		waitingSess("merge", "%1", remoteT0),
		idleSess("idle", "%2", remoteT0.Add(time.Minute)),
	}, f)

	v := getVoice(t, h, "/remote/voice/next")
	if v.Detail == nil || v.Detail.Session != "idle" || v.Detail.Kind != "idle" {
		t.Fatalf("detail %+v", v.Detail)
	}
	if len(v.DeskMoved) != 1 || v.DeskMoved[0].Session != "merge" || v.DeskMoved[0].Note != noteVoiceDesk+"a merge" || v.DeskMoved[0].Title == "" {
		t.Fatalf("desk_moved %+v", v.DeskMoved)
	}
	if got := prio.got(); !reflect.DeepEqual(got, []string{"merge on"}) {
		t.Fatalf("priority calls %v", got)
	}

	v = getVoice(t, h, "/remote/voice/next")
	if v.Detail == nil || v.Detail.Session != "idle" || len(v.DeskMoved) != 0 {
		t.Fatalf("second next: %+v", v)
	}
	if got := prio.got(); len(got) != 1 {
		t.Fatalf("priority repeated: %v", got)
	}
	rec := serve(h, remoteReq("GET", "/remote/voice/next", "", remoteTestToken))
	if strings.Contains(rec.Body.String(), "desk_moved") {
		t.Errorf("empty desk_moved should be omitted: %s", rec.Body)
	}
}

// Every desk-kind detail moves the same way, not only the policy's.
func TestVoiceNextMovesUnreadableAndAtDesk(t *testing.T) {
	f := newFakeRemote()
	f.capture["%1"] = "nothing recognisable\n"
	_, h, prio := voiceTestHub(t, []swSession{waitingSess("blind", "%1", remoteT0)}, f)
	v := getVoice(t, h, "/remote/voice/next")
	if v.Detail != nil {
		t.Fatalf("detail %+v, want none", v.Detail)
	}
	if len(v.DeskMoved) != 1 || v.DeskMoved[0].Note != noteAtDesk {
		t.Fatalf("desk_moved %+v", v.DeskMoved)
	}
	if got := prio.got(); !reflect.DeepEqual(got, []string{"blind on"}) {
		t.Errorf("priority %v", got)
	}
}

func TestVoiceNextFiltersBroadOptions(t *testing.T) {
	f := newFakeRemote()
	f.commandPane(t, "%1", "go test ./...")
	_, h, _ := voiceTestHub(t, []swSession{waitingSess("a", "%1", remoteT0)}, f)
	v := getVoice(t, h, "/remote/voice/next")
	if v.Detail == nil || v.Detail.Kind != "permit" {
		t.Fatalf("detail %+v", v.Detail)
	}
	for _, o := range v.Detail.Options {
		if o.Broad {
			t.Errorf("broad option offered: %+v", o)
		}
	}
	if len(v.Detail.Options) != 2 { // Yes, No
		t.Errorf("options %+v", v.Detail.Options)
	}
}

func TestVoiceShow(t *testing.T) {
	f := newFakeRemote()
	f.commandPane(t, "%1", "gh pr merge 1306 --squash")
	f.idlePane(t, "%2", "Done.")
	_, h, prio := voiceTestHub(t, []swSession{
		waitingSess("merge", "%1", remoteT0),
		idleSess("idle", "%2", remoteT0.Add(time.Minute)),
	}, f)
	v := getVoice(t, h, "/remote/voice/show?session=idle")
	if v.Detail == nil || v.Detail.Session != "idle" || v.Queue.Pos != 2 || v.Queue.Total != 2 {
		t.Fatalf("show idle: %+v", v)
	}
	v = getVoice(t, h, "/remote/voice/show?session=merge")
	if v.Detail == nil || v.Detail.Kind != "desk" || v.Detail.Note != noteVoiceDesk+"a merge" {
		t.Fatalf("show merge: %+v", v.Detail)
	}
	if len(prio.got()) != 0 {
		t.Errorf("show set priority: %v", prio.got())
	}
	// show does not move the cursor: next still starts at the head.
	if v := getVoice(t, h, "/remote/voice/next"); len(v.DeskMoved) != 1 || v.DeskMoved[0].Session != "merge" {
		t.Errorf("next after show: %+v", v)
	}
	for _, q := range []string{"?session=zzz", ""} {
		rec := serve(h, remoteReq("GET", "/remote/voice/show"+q, "", remoteTestToken))
		if rec.Code != 404 || resultOf(t, rec) != "gone" {
			t.Errorf("show %q: %d %s", q, rec.Code, rec.Body)
		}
	}
}

func TestVoiceAnswerChanged(t *testing.T) {
	f := newFakeRemote()
	f.commandPane(t, "%1", "go test ./...")
	_, h, _ := voiceTestHub(t, []swSession{waitingSess("a", "%1", remoteT0)}, f)
	rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", "0123456789abcdef", "key:1", ""), remoteTestToken))
	if rec.Code != 409 || resultOf(t, rec) != "changed" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if keys, nudges := f.sent(); len(keys)+len(nudges) != 0 {
		t.Errorf("sent %v %v", keys, nudges)
	}
}

func TestVoiceAnswerRefusesBroadAndPrivileged(t *testing.T) {
	t.Run("broad", func(t *testing.T) {
		f := newFakeRemote()
		f.commandPane(t, "%1", "go test ./...")
		hub, h, _ := voiceTestHub(t, []swSession{waitingSess("a", "%1", remoteT0)}, f)
		d, _, err := hub.detail(waitingSess("a", "%1", remoteT0))
		if err != nil {
			t.Fatal(err)
		}
		if d.Options[1].ID != "key:2" || !d.Options[1].Broad {
			t.Fatalf("fixture: %+v", d.Options)
		}
		rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", d.Episode, "key:2", ""), remoteTestToken))
		if rec.Code != 409 || resultOf(t, rec) != "desk" {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if keys, nudges := f.sent(); len(keys)+len(nudges) != 0 {
			t.Errorf("sent %v %v", keys, nudges)
		}
	})
	t.Run("privileged", func(t *testing.T) {
		f := newFakeRemote()
		f.commandPane(t, "%1", "gh pr merge 1306 --squash")
		sess := waitingSess("a", "%1", remoteT0)
		hub, h, _ := voiceTestHub(t, []swSession{sess}, f)
		// The glasses' episode (what an unfiltered view offered) and the
		// voice desk episode: neither lets key:1 through.
		d, _, err := hub.detail(sess)
		if err != nil {
			t.Fatal(err)
		}
		dv := getVoice(t, h, "/remote/voice/show?session=a").Detail
		for _, ep := range []string{d.Episode, dv.Episode} {
			rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", ep, "key:1", ""), remoteTestToken))
			if rec.Code != 409 || resultOf(t, rec) != "desk" {
				t.Errorf("episode %s: %d %s", ep, rec.Code, rec.Body)
			}
		}
		if keys, nudges := f.sent(); len(keys)+len(nudges) != 0 {
			t.Errorf("sent %v %v", keys, nudges)
		}
	})
}

// The dialog turns privileged between the check and the send: the sender's
// own rebuild is voice-filtered, so nothing is pressed.
func TestVoiceAnswerRecheckIsVoiceFiltered(t *testing.T) {
	f := newFakeRemote()
	f.commandPane(t, "%1", "go test ./...")
	sess := waitingSess("a", "%1", remoteT0)
	hub, h, _ := voiceTestHub(t, []swSession{sess}, f)
	v := getVoice(t, h, "/remote/voice/next")
	gathers := 0
	inner := hub.gather
	hub.gather = func(s swSession) (remoteInputs, error) {
		gathers++
		if gathers == 2 { // the sender's rebuild, after the handler's check
			f.mu.Lock()
			f.capture["%1"] = strings.ReplaceAll(f.capture["%1"], "go test ./...", "gh pr merge 1306 --squash")
			f.mu.Unlock()
		}
		return inner(s)
	}
	var senderRebuild func() (remoteDetail, error)
	hub.rio = func(pane string, rebuild func() (remoteDetail, error)) remoteIO {
		senderRebuild = rebuild
		return f.rio(pane, rebuild)
	}
	rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "key:1", ""), remoteTestToken))
	if rec.Code != 409 || resultOf(t, rec) != "changed" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if keys, _ := f.sent(); len(keys) != 0 {
		t.Errorf("keys %v", keys)
	}
	// The detail the sender checks against is the policy's, not the raw one.
	d, err := senderRebuild()
	if err != nil || d.Kind != "desk" || !strings.HasPrefix(d.Note, noteVoiceDesk) {
		t.Errorf("sender rebuild %+v %v, want the voice desk detail", d, err)
	}
}

func TestVoiceAnswerAllowsPlainYes(t *testing.T) {
	f := newFakeRemote()
	f.commandPane(t, "%1", "go test ./...")
	_, h, _ := voiceTestHub(t, []swSession{waitingSess("a", "%1", remoteT0)}, f)
	v := getVoice(t, h, "/remote/voice/next")
	rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "key:1", ""), remoteTestToken))
	if rec.Code != 200 || resultOf(t, rec) != "sent" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if keys, _ := f.sent(); !reflect.DeepEqual(keys, []string{"%1 1"}) {
		t.Errorf("keys %v", keys)
	}
	// Answered: the same episode is not offered again, and a repeat is stale.
	if v := getVoice(t, h, "/remote/voice/next"); v.Detail == nil || v.Detail.Note != noteSent || len(v.Detail.Options) != 0 {
		t.Errorf("after answer: %+v", v.Detail)
	}
	rec = serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "key:1", ""), remoteTestToken))
	if rec.Code != 409 || resultOf(t, rec) != "changed" {
		t.Errorf("repeat: %d %s", rec.Code, rec.Body)
	}
}

func TestVoiceAnswerBadBodies(t *testing.T) {
	f := newFakeRemote()
	f.idlePane(t, "%1", "Done.")
	_, h, _ := voiceTestHub(t, []swSession{idleSess("a", "%1", remoteT0)}, f)
	for _, c := range []struct {
		body   string
		code   int
		result string
	}{
		{`{"session":"a","episode":"e"}`, 400, "bad request"},
		{`{"session":"a","episode":"e","option":"reply:0","text":"hi"}`, 400, "bad request"},
		{`{"session":"a","option":"reply:0"}`, 400, "bad request"},
		{`{"session":"a","episode":"e","text":"hi","extra":1}`, 400, "bad request"},
		{voiceAnswerBody("a", "e", "", strings.Repeat("x", 1001)), 400, "long"},
		{voiceAnswerBody("zzz", "e", "", "hi"), 404, "gone"},
	} {
		rec := serve(h, remoteReq("POST", "/remote/voice/answer", c.body, remoteTestToken))
		if rec.Code != c.code || resultOf(t, rec) != c.result {
			t.Errorf("%.60s: %d %s, want %d %s", c.body, rec.Code, rec.Body, c.code, c.result)
		}
	}
	// 1000 runes of a multi-byte letter is still within the limit.
	v := getVoice(t, h, "/remote/voice/next")
	rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "", strings.Repeat("é", 1000)), remoteTestToken))
	if rec.Code != 200 {
		t.Errorf("1000 runes: %d %s", rec.Code, rec.Body)
	}
}

func TestVoiceSayRefusals(t *testing.T) {
	t.Run("not idle", func(t *testing.T) {
		f := newFakeRemote()
		f.commandPane(t, "%1", "go test ./...")
		_, h, _ := voiceTestHub(t, []swSession{waitingSess("a", "%1", remoteT0)}, f)
		v := getVoice(t, h, "/remote/voice/next")
		rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "", "yes go ahead"), remoteTestToken))
		if rec.Code != 409 || resultOf(t, rec) != "not_idle" {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
		if keys, nudges := f.sent(); len(keys)+len(nudges) != 0 {
			t.Errorf("sent %v %v", keys, nudges)
		}
	})
	t.Run("draft", func(t *testing.T) {
		f := newFakeRemote()
		draft := readFixture(t, "prompt_draft.txt")
		f.capture["%1"], f.captureE["%1"], f.lastText["%1"] = ansi.Strip(draft), draft, "Done."
		_, h, _ := voiceTestHub(t, []swSession{idleSess("a", "%1", remoteT0)}, f)
		v := getVoice(t, h, "/remote/voice/next")
		if v.Detail == nil || v.Detail.Note != noteDraft {
			t.Fatalf("fixture: %+v", v.Detail)
		}
		rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "", "carry on"), remoteTestToken))
		if rec.Code != 409 || resultOf(t, rec) != "draft" {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
		if _, nudges := f.sent(); len(nudges) != 0 {
			t.Errorf("nudged %v", nudges)
		}
	})
	t.Run("unsafe", func(t *testing.T) {
		f := newFakeRemote()
		f.idlePane(t, "%1", "Done.")
		_, h, _ := voiceTestHub(t, []swSession{idleSess("a", "%1", remoteT0)}, f)
		v := getVoice(t, h, "/remote/voice/next")
		for _, text := range []string{"/clear", " /clear", "\u00a0/compact", " !rm x", "# remember this", "!rm -rf /", "line one\nline two", "go\x1b[2J"} {
			rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "", text), remoteTestToken))
			if rec.Code != 400 || resultOf(t, rec) != "unsafe" {
				t.Errorf("%q: %d %s", text, rec.Code, rec.Body)
			}
		}
		if _, nudges := f.sent(); len(nudges) != 0 {
			t.Errorf("nudged %v", nudges)
		}
	})
	t.Run("stale episode", func(t *testing.T) {
		f := newFakeRemote()
		f.idlePane(t, "%1", "Done.")
		_, h, _ := voiceTestHub(t, []swSession{idleSess("a", "%1", remoteT0)}, f)
		rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", "0123456789abcdef", "", "carry on"), remoteTestToken))
		if rec.Code != 409 || resultOf(t, rec) != "changed" {
			t.Errorf("%d %s", rec.Code, rec.Body)
		}
	})
}

func TestVoiceSaySends(t *testing.T) {
	f := newFakeRemote()
	f.idlePane(t, "%1", "Done.")
	_, h, _ := voiceTestHub(t, []swSession{idleSess("a", "%1", remoteT0)}, f)
	v := getVoice(t, h, "/remote/voice/next")
	const text = "Open the PR and tag me — thanks"
	rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "", text), remoteTestToken))
	if rec.Code != 200 || resultOf(t, rec) != "sent" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if _, nudges := f.sent(); !reflect.DeepEqual(nudges, []string{"%1 " + text}) {
		t.Errorf("nudges %q", nudges)
	}
}

func TestVoiceSayOutcomes(t *testing.T) {
	for _, c := range []struct {
		out    nudgeOutcome
		code   int
		result string
	}{
		{nudgeTyped, 409, "typed"},
		{nudgeRefused, 409, "draft"},
	} {
		f := newFakeRemote()
		f.idlePane(t, "%1", "Done.")
		f.nudgeOut = c.out
		_, h, _ := voiceTestHub(t, []swSession{idleSess("a", "%1", remoteT0)}, f)
		v := getVoice(t, h, "/remote/voice/next")
		rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", v.Detail.Episode, "", "carry on"), remoteTestToken))
		if rec.Code != c.code || resultOf(t, rec) != c.result {
			t.Errorf("%v: %d %s, want %d %s", c.out, rec.Code, rec.Body, c.code, c.result)
		}
	}
}

func TestVoiceCursorDoesNotMoveGlasses(t *testing.T) {
	f := newFakeRemote()
	f.commandPane(t, "%1", "go test ./...")
	f.commandPane(t, "%2", "go vet ./...")
	_, h, _ := voiceTestHub(t, []swSession{
		waitingSess("first", "%1", remoteT0),
		waitingSess("second", "%2", remoteT0.Add(time.Minute)),
	}, f)
	if v := getVoice(t, h, "/remote/voice/next"); v.Detail == nil || v.Detail.Session != "first" {
		t.Fatalf("voice next: %+v", v.Detail)
	}
	if rec := serve(h, remoteReq("POST", "/remote/voice/skip", `{"session":"first"}`, remoteTestToken)); rec.Code != 200 || resultOf(t, rec) != "skipped" {
		t.Fatalf("skip %d %s", rec.Code, rec.Body)
	}
	if v := getVoice(t, h, "/remote/voice/next"); v.Detail == nil || v.Detail.Session != "second" {
		t.Errorf("voice after skip: %+v", v.Detail)
	}
	if v := getNext(t, h, ""); v.Detail == nil || v.Detail.Session != "first" {
		t.Errorf("glasses moved: %+v", v.Detail)
	}
}

func TestVoiceDefer(t *testing.T) {
	f := newFakeRemote()
	_, h, _ := voiceTestHub(t, []swSession{waitingSess("a", "%1", remoteT0)}, f)
	if rec := serve(h, remoteReq("POST", "/remote/voice/defer", `{"session":"a"}`, remoteTestToken)); rec.Code != 200 || resultOf(t, rec) != "deferred" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if !reflect.DeepEqual(f.defers, []string{"a|" + voiceDeferReason}) {
		t.Errorf("defers %v", f.defers)
	}
	if rec := serve(h, remoteReq("POST", "/remote/voice/defer", `{"session":"zzz"}`, remoteTestToken)); rec.Code != 404 {
		t.Errorf("unknown: %d", rec.Code)
	}
}

func TestVoiceRoutesNeedToken(t *testing.T) {
	f := newFakeRemote()
	_, h, _ := voiceTestHub(t, []swSession{waitingSess("a", "%1", remoteT0)}, f)
	for _, rt := range []struct{ method, path, body string }{
		{"GET", "/remote/voice/next", ""},
		{"GET", "/remote/voice/show?session=a", ""},
		{"POST", "/remote/voice/answer", voiceAnswerBody("a", "e", "", "hi")},
		{"POST", "/remote/voice/skip", `{"session":"a"}`},
		{"POST", "/remote/voice/defer", `{"session":"a"}`},
	} {
		if rec := serve(h, remoteReq(rt.method, rt.path, rt.body, "wrong")); rec.Code != 401 {
			t.Errorf("%s %s: %d", rt.method, rt.path, rec.Code)
		}
	}
	if keys, nudges := f.sent(); len(keys)+len(nudges) != 0 || len(f.defers) != 0 {
		t.Errorf("acted without a token: %v %v %v", keys, nudges, f.defers)
	}
}
