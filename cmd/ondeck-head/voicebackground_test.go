package main

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func backgroundSess(state string) swSession {
	s := idleSess("a", "%1", remoteT0)
	s.State = state
	return s
}

func TestVoiceSayWithBackgroundWork(t *testing.T) {
	say := func(state, note string, show func(f *fakeRemote)) (int, string, []string) {
		t.Helper()
		f := newFakeRemote()
		f.idlePane(t, "%1", "Watching for it.")
		if show != nil {
			show(f)
		}
		_, h, _ := voiceTestHub(t, []swSession{backgroundSess(state)}, f)
		d := getVoice(t, h, "/remote/voice/show?session=a").Detail
		if d.Note != note {
			t.Errorf("%s: note %q, want %q", state, d.Note, note)
		}
		rec := serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", d.Episode, "", "carry on"), remoteTestToken))
		_, nudges := f.sent()
		return rec.Code, resultOf(t, rec), nudges
	}
	for state, note := range map[string]string{
		"Background:1": "idle, one background task running",
		"Background:3": "idle, three background tasks running",
		"Unsure:1":     "probably idle, one background task may be running",
	} {
		if code, res, nudges := say(state, note, nil); code != 200 || res != "sent" || len(nudges) != 1 {
			t.Errorf("%s: %d %s, typed %q", state, code, res, nudges)
		}
	}
	for _, c := range []struct {
		name, state, note, want string
		show                    func(f *fakeRemote)
	}{
		{"a running turn", "Thinking", noteWorking, "not_idle", nil},
		{"a running tool", "Tool:Bash", noteWorking, "not_idle", nil},
		{"compacting", "Compacting", noteWorking, "not_idle", nil},
		{"a turn the state has not caught up with", "Background:1", noteWorking, "not_idle", func(f *fakeRemote) {
			raw := "✻ Cogitating… (3s · esc to interrupt)\n" + f.captureE["%1"]
			f.captureE["%1"], f.capture["%1"] = raw, ansi.Strip(raw)
		}},
		{"unsent text", "Background:1", noteDraft, "draft", func(f *fakeRemote) {
			raw := boxScreen("❯\u00a0wait, before that")
			f.captureE["%1"], f.capture["%1"] = raw, ansi.Strip(raw)
		}},
		{"a permission prompt", "Background:1", "", "not_idle", func(f *fakeRemote) { f.commandPane(t, "%1", "go test ./...") }},
	} {
		if code, res, nudges := say(c.state, c.note, c.show); code != 409 || res != c.want || len(nudges) != 0 {
			t.Errorf("%s: %d %s, typed %q", c.name, code, res, nudges)
		}
	}
}

// Since is when the oldest task began, so it stays the same over many turns:
// it must not make every message after the first one too many.
func TestVoiceSayTwiceWithBackgroundWork(t *testing.T) {
	f := newFakeRemote()
	f.idlePane(t, "%1", "Watching for it.")
	hub, h, _ := voiceTestHub(t, []swSession{backgroundSess("Background:1")}, f)
	now := grantT0
	hub.nowFn = func() time.Time { return now }
	show := func() *remoteDetail { return getVoice(t, h, "/remote/voice/show?session=a").Detail }
	say := func(episode string) string {
		return resultOf(t, serve(h, remoteReq("POST", "/remote/voice/answer", voiceAnswerBody("a", episode, "", "carry on"), remoteTestToken)))
	}
	first := show().Episode
	if res := say(first); res != "sent" {
		t.Fatal(res)
	}
	if res := say(first); res != "changed" {
		t.Errorf("the same again at once: %s", res)
	}
	if d := show(); d.Note != noteSent {
		t.Errorf("right after: %+v", d)
	}
	f.lastText["%1"] = "Carrying on."
	if res := say(show().Episode); res != "sent" {
		t.Errorf("after its next turn: %s", res)
	}
	now = now.Add(voiceBackgroundSettle)
	if res := say(show().Episode); res != "sent" {
		t.Errorf("once the lobby has had time: %s", res)
	}
}

// Only voice sees such a session as free. It still waits on nobody.
func TestBackgroundStaysWorkingElsewhere(t *testing.T) {
	f := newFakeRemote()
	f.idlePane(t, "%1", "Watching for it.")
	hub, h, _ := voiceTestHub(t, []swSession{backgroundSess("Background:1")}, f)
	if d, _, err := hub.detail(backgroundSess("Background:1")); err != nil || d.Note != noteWorking {
		t.Errorf("the glasses: %+v %v", d, err)
	}
	if v := getVoice(t, h, "/remote/voice/next"); v.Detail != nil || v.Working != 1 {
		t.Errorf("the queue: %+v", v)
	}
	if !strings.Contains(renderBrief(getVoice(t, h, "/remote/voice/show?session=a")), "NOTE idle, one background task running\n") {
		t.Error("the brief does not say what runs")
	}
}
