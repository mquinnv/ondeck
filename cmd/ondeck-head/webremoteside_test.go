package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLastQuestion(t *testing.T) {
	for reply, want := range map[string]string{
		"Done.":                            "",
		"":                                 "",
		"Built it. Want me to publish it?": "Want me to publish it?",
		"All green.\n\n**Should I merge `main` first?**":         "Should I merge main first?",
		"1. Which size?\n2. Which shape?":                        "Which shape?",
		"- Keep v1? It is older.":                                "Keep v1?",
		"Why did it fail? A race.\n\nFixed.\n\nTests pass.":      "",
		"See http://x.test/?a=1 for more.":                       "",
		"Run this:\n```\nls foo?\n```":                           "",
		"Use v1.2 or v1.3?":                                      "Use v1.2 or v1.3?",
		"Shall I go on?\n\nThe rest can wait until you're back.": "Shall I go on?",
		// It is typed back in the answer, where this would end a paste.
		"Ship \x1b[201~it?": "Ship [201~it?",
	} {
		if got := lastQuestion(reply); got != want {
			t.Errorf("lastQuestion(%q) = %q, want %q", reply, got, want)
		}
	}
}

// sideRemote is a session on screen whose hooks recorded what it asks.
func sideRemote(t *testing.T, state, screen string, qs ...askQuestion) (*webRemote, *fakeRemoteTmux, http.Handler, *swSession) {
	t.Helper()
	s := &swSession{Name: "a", State: state, Since: rt0, ClaudePane: "%1", Created: 7}
	r, ft, h := newTestRemote(t, testFleet(*s), nil)
	ft.screens["%1"] = screen
	writeSidePane(t, "sid-1")
	if len(qs) > 0 {
		blob, _ := json.Marshal(askMarker{SessionID: "sid-1", Questions: qs})
		os.MkdirAll(askMarkerDir(), 0o700)
		if err := os.WriteFile(filepath.Join(askMarkerDir(), "sid-1.json"), blob, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return r, ft, h, s
}

// writeSidePane records sid as the pane's claude, as the hook does; source is
// how it started, "clear" for /clear.
func writeSidePane(t *testing.T, sid string, source ...string) {
	t.Helper()
	rec := map[string]string{"session_id": sid}
	if len(source) > 0 && source[0] != "" {
		rec["source"] = source[0]
	}
	blob, _ := json.Marshal(rec)
	os.MkdirAll(paneMapDir(), 0o700)
	if err := os.WriteFile(filepath.Join(paneMapDir(), "1.json"), blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if id := remoteClaudeID(swSession{ClaudePane: "%1"}); id != sid {
		t.Fatalf("pane's session = %q, want %q", id, sid)
	}
}

func (r *webRemote) sideMove(s *swSession, state string) {
	s.State, s.Since = state, s.Since.Add(time.Minute)
	r.fleet.publish(swSnapshot{Sessions: []swSession{*s}}, RateLimits{}, false, nil, rt0)
}

// sideKept checks how many questions and waiting messages are kept for s, in
// memory and in the file.
func (r *webRemote) sideKept(t *testing.T, what string, s swSession, asks, waiting int) {
	t.Helper()
	for where, d := range map[string]*remoteSide{"memory": &r.side, "the file": {path: r.side.path}} {
		v := d.view(s)
		if v == nil {
			v = &remoteSideView{}
		}
		if len(v.Asks) != asks || len(v.Waiting) != waiting {
			t.Errorf("%s, in %s: %+v, want %d questions and %d messages", what, where, v, asks, waiting)
		}
	}
}

func sidePost(t *testing.T, h http.Handler, path string, body map[string]any, want int) map[string]any {
	t.Helper()
	rec := remoteDo(t, h, "POST", "/api/remote/"+path, testRemoteToken, body)
	if rec.Code != want {
		t.Fatalf("%s %v = %d %s, want %d", path, body, rec.Code, rec.Body, want)
	}
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func sideOf(t *testing.T, h http.Handler) *remoteSideView {
	t.Helper()
	var v remoteSessionView
	rec := remoteDo(t, h, "GET", "/api/remote/session?name=a", testRemoteToken, nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v.Side
}

// sideGet is what the page reads, by its own names.
func sideGet(t *testing.T, h http.Handler, path string) map[string]any {
	t.Helper()
	rec := remoteDo(t, h, "GET", "/api/remote/"+path, testRemoteToken, nil)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
		t.Fatalf("%s = %d %s (%v)", path, rec.Code, rec.Body, err)
	}
	return out
}

// sideRaw is the first of the asks or waiting in v's side, by its JSON names.
func sideRaw(t *testing.T, v map[string]any, list string) map[string]any {
	t.Helper()
	side, _ := v["side"].(map[string]any)
	all, _ := side[list].([]any)
	if len(all) == 0 {
		t.Fatalf("no side.%s in %v", list, v)
	}
	first, _ := all[0].(map[string]any)
	return first
}

// sideReply makes reply the session's last one.
func sideReply(t *testing.T, r *webRemote, reply string) {
	t.Helper()
	path := writeTranscriptLines(t, userLine("go"), assistantLine(reply))
	r.convo = newConvoStore(func(string) (string, bool) { return path, true })
}

// moveMarker moves a dialog's marker from one row to another.
func moveMarker(screen, from, to string) string {
	return strings.Replace(strings.Replace(screen, "❯ "+from, "  "+from, 1), "  "+to, "❯ "+to, 1)
}

const waitingGone = "that message is no longer waiting: it was sent, or its session ended"

var sideTwo = []askQuestion{
	{Question: "Which size do you want?", Options: []askOption{{Label: "Small"}, {Label: "Large"}}},
	{Question: "Which shape do you want?", Options: []askOption{{Label: "Round"}, {Label: "Square"}}},
}

// A message beside a two-question ask closes the dialog, says both are open
// once, keeps them with the answer already given, and the late answer names
// each.
func TestSideMessageKeepsTheAsk(t *testing.T) {
	two := slices.Clone(sideTwo)
	two[1].MultiSelect = true
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_two_questions.txt"), two...)
	ep := webRemoteEpisode(*s)
	sidePost(t, h, "key", map[string]any{"name": "a", "episode": ep, "key": "2", "label": "Large", "question": "Which size do you want?"}, 200)
	ft.calls = nil
	out := sidePost(t, h, "send", map[string]any{"name": "a", "episode": ep, "text": "how big is large?", "side": true}, 200)
	want := `how big is large? (Your questions "Which size do you want?" and "Which shape do you want?" are still open. I'll answer them separately, so don't assume answers.)`
	if got := ft.log(); !reflect.DeepEqual(got, []string{"keys %1 Escape", "type %1 " + want, "keys %1 Enter"}) || out["text"] != want {
		t.Fatalf("calls %q, reply %v", got, out)
	}
	r.sideMove(s, "Idle")
	v := sideOf(t, h)
	if v == nil || len(v.Asks) != 1 || len(v.Asks[0].Questions) != 2 || v.Asks[0].Questions[0].Answer != "Large" || !v.Asks[0].Dialog {
		t.Fatalf("held %+v", v)
	}
	// By the names the page reads.
	label := func(l string) any { return map[string]any{"label": l} }
	questions := []any{
		map[string]any{"question": "Which size do you want?", "options": []any{label("Small"), label("Large")}, "answer": "Large"},
		map[string]any{"question": "Which shape do you want?", "options": []any{label("Round"), label("Square")}, "multi": true},
	}
	for what, got := range map[string]map[string]any{"send reply": out, "session": sideGet(t, h, "session?name=a")} {
		ask := sideRaw(t, got, "asks")
		if ask["id"] != v.Asks[0].ID || ask["dialog"] != true || !reflect.DeepEqual(ask["questions"], questions) {
			t.Errorf("%s: %v", what, ask)
		}
	}
	// A second message, even in the same episode, goes in as it is.
	ft.calls = nil
	for range 2 {
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "thanks", "side": true}, 200)
	}
	if got := ft.log(); got[0] != "type %1 thanks" || got[2] != "type %1 thanks" {
		t.Errorf("second message: %q", got)
	}
	// It outlives the lobby.
	r2 := &remoteSide{path: r.side.path}
	if ask := r2.find(*s, v.Asks[0].ID); ask == nil || !ask.Told {
		t.Errorf("reloaded %+v", ask)
	}
	sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Asks[0].ID, "answers": []string{"Large", ""}}, 400)
	sidePost(t, h, "late", map[string]any{"name": "a", "id": "other", "answers": []string{"Large", "Round"}}, 409)
	ft.calls = nil
	sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Asks[0].ID, "answers": []string{"Large", "Round"}}, 200)
	if got := ft.log()[0]; got != "type %1 Answering your earlier questions:\n- \"Which size do you want?\": Large\n- \"Which shape do you want?\": Round" {
		t.Errorf("late answer: %q", got)
	}
	if v := sideOf(t, h); v != nil {
		t.Errorf("still held: %+v", v)
	}
}

// Esc leaves an answer typed in the dialog in the prompt: that one is
// cleared; anything else there is a draft to ask about, and the question
// stays held.
func TestSideMessageLeftoverText(t *testing.T) {
	for _, mine := range []bool{true, false} {
		r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_two_questions.txt"), sideTwo...)
		ft.escapeScreen = idleScreen("extra large")
		if mine {
			r.side.answered(*s, sideTwo[0].Question, "extra large", true)
		}
		body := map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}
		if mine {
			sidePost(t, h, "send", body, 200)
			if got := ft.log(); got[1] != "keys %1 C-u" || !strings.HasPrefix(got[2], "type %1 hm (Your") {
				t.Errorf("calls %q", got)
			}
		} else if out := sidePost(t, h, "send", body, 409); out["code"] != "dismissed_draft" {
			t.Errorf("reply %v", out)
		}
		if ask := r.side.open(*s); len(ask) != 1 || mine != (ask[0].Questions[0].Answer == "extra large") {
			t.Errorf("mine=%v: held %+v", mine, ask)
		}
	}
}

// An approval is never closed for a message: it waits, can be taken back, and
// goes in once the dialog is gone.
func TestSideMessageWaitsForApproval(t *testing.T) {
	for _, fixture := range []string{"dialog_permit_bash.txt", "dialog_plan.txt"} {
		r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, fixture))
		send := func(text string) {
			if out := sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": text, "side": true}, 200); out["waiting"] != true {
				t.Fatalf("%s: %v", fixture, out)
			}
		}
		send("first")
		send("second")
		r.deliverWaiting(rt0)
		if got := ft.log(); len(got) != 0 {
			t.Fatalf("%s: pressed %q", fixture, got)
		}
		v := sideOf(t, h)
		for range 2 { // the page asks again when it can't tell that it was
			sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[0].ID}, 200)
		}
		if out := sidePost(t, h, "waiting", map[string]any{"name": "a", "id": "other"}, 409); out["code"] != "moved" || out["message"] != waitingGone {
			t.Errorf("%s: an unknown id: %v", fixture, out)
		}
		r.sideMove(s, "Thinking")
		r.deliverWaiting(rt0) // the dialog is still drawn
		if got := ft.log(); len(got) != 0 {
			t.Fatalf("%s: typed over the dialog: %q", fixture, got)
		}
		ft.screens["%1"] = idleScreen("")
		r.deliverWaiting(rt0)
		r.deliverWaiting(rt0)
		if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 second", "keys %1 Enter"}) {
			t.Errorf("%s: %q", fixture, got)
		}
		if v := sideOf(t, h); v != nil {
			t.Errorf("%s: left %+v", fixture, v)
		}
		if out := sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[1].ID}, 409); out["message"] != waitingGone {
			t.Errorf("%s: taking back one that was sent: %v", fixture, out)
		}
	}
}

// One that can't be typed says why, and is tried again only when asked.
func TestWaitingMessageError(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, 200)
	r.sideMove(s, "Idle")
	ft.screens["%1"] = idleScreen("someone's draft")
	r.deliverWaiting(rt0)
	v := sideOf(t, h)
	if v == nil || !strings.Contains(v.Waiting[0].Error, "draft") {
		t.Fatalf("side %+v", v)
	}
	// By the name the page reads.
	if m := sideRaw(t, sideGet(t, h, "session?name=a"), "waiting"); m["error"] != v.Waiting[0].Error {
		t.Errorf("waiting %v", m)
	}
	ft.screens["%1"] = idleScreen("")
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) != 0 {
		t.Fatalf("tried unasked: %q", got)
	}
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[0].ID, "retry": true}, 200)
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) != 2 {
		t.Errorf("retry: %q", got)
	}
	// What is kept for a session that ended goes.
	r.side.wait(*s, "x", nil)
	r.fleet.publish(swSnapshot{Sessions: []swSession{{Name: "b"}}}, RateLimits{}, false, nil, rt0)
	r.deliverWaiting(rt0)
	r.deliverWaiting(rt0.Add(2 * remoteWaitingGone))
	if len(r.side.m) != 0 {
		t.Errorf("kept %+v", r.side.m)
	}
}

// /clear and the same question asked again let go of a held one; a late
// answer waits for another question's dialog, and is held again if taken back.
func TestHeldQuestionLetGo(t *testing.T) {
	hold := func(r *webRemote, s *swSession) {
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size do you want?"}}})
	}
	r, _, h, s := sideRemote(t, "Idle", idleScreen(""))
	hold(r, s)
	if sideOf(t, h) == nil {
		t.Fatal("not held")
	}
	writeSidePane(t, "sid-2", "clear")
	if v := sideOf(t, h); v != nil {
		t.Errorf("after /clear: %+v", v)
	}
	r, _, h, s = sideRemote(t, "Asking", readFixture(t, "dialog_ask_two_questions.txt"), sideTwo...)
	hold(r, s)
	if v := sideOf(t, h); v == nil {
		t.Error("the closed question's own marker let it go")
	}
	soon := time.Now().Add(time.Minute)
	os.Chtimes(filepath.Join(askMarkerDir(), "sid-1.json"), soon, soon)
	if v := sideOf(t, h); v != nil {
		t.Errorf("asked again: %+v", v)
	}
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single.txt"), askQuestion{Question: "Which colour do you choose?"})
	hold(r, s)
	v := sideOf(t, h)
	if out := sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Asks[0].ID, "answers": []string{"Large"}}, 200); out["waiting"] != true || len(ft.log()) != 0 {
		t.Fatalf("late over a dialog: %v, %q", out, ft.log())
	}
	v = sideOf(t, h)
	if len(v.Asks) != 0 || len(v.Waiting) != 1 {
		t.Fatalf("side %+v", v)
	}
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[0].ID}, 200)
	if v = sideOf(t, h); v == nil || len(v.Asks) != 1 {
		t.Errorf("taken back: %+v", v)
	}
	// An old id lets go of nothing, and says so only while there is something.
	if out := sidePost(t, h, "late", map[string]any{"name": "a", "id": "old", "drop": true}, 409); out["code"] != "moved" {
		t.Errorf("an old id: %v", out)
	}
	if left := sideOf(t, h); left == nil || len(left.Asks) != 1 {
		t.Errorf("an old id let go: %+v", left)
	}
	for range 2 {
		sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Asks[0].ID, "drop": true}, 200)
		if left := sideOf(t, h); left != nil {
			t.Errorf("dropped: %+v", left)
		}
	}
}

// A question asked in a reply: an answer names it, a message leaves it open,
// and a command is never dressed up.
func TestSideMessageAtThePrompt(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	path := writeTranscriptLines(t, userLine("go"), assistantLine("Built it. Want me to publish it?"))
	r.convo = newConvoStore(func(string) (string, bool) { return path, true })
	send := func(text, kind string) string {
		ft.calls = nil
		s.Since = s.Since.Add(time.Minute)
		r.fleet.publish(swSnapshot{Sessions: []swSession{*s}}, RateLimits{}, false, nil, rt0)
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": text, kind: true}, 200)
		return strings.TrimPrefix(ft.log()[0], "type %1 ")
	}
	if got := send("/compact", "answer"); got != "/compact" {
		t.Errorf("command answer: %q", got)
	}
	if got := send("/compact", "side"); got != "/compact" || len(r.side.open(*s)) != 0 {
		t.Errorf("command: %q", got)
	}
	s.State = "Thinking" // the reply is not its last yet
	if got := send("go on", "side"); got != "go on" || len(r.side.open(*s)) != 0 {
		t.Errorf("side, while thinking: %q", got)
	}
	s.State = "Idle"
	if got := send("which host?", "side"); !strings.HasPrefix(got, `which host? (Your question "Want me to publish it?" is still open.`) {
		t.Errorf("side: %q", got)
	}
	ask := r.side.open(*s)
	if len(ask) != 1 || ask[0].Dialog || !ask[0].Told {
		t.Fatalf("held %+v", ask)
	}
	if v := sideOf(t, h); v == nil {
		t.Error("the reply it was asked in let it go")
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(assistantLine("On the usual one. Want me to publish it?") + "\n")
	f.Close()
	if v := sideOf(t, h); v != nil {
		t.Errorf("asked again in a reply: %+v", v)
	}
	if got := send("yes", "answer"); got != `Answering your question "Want me to publish it?": yes` {
		t.Errorf("answer: %q", got)
	}
	if got := send("which host?", "side"); got != "which host?" || len(r.side.open(*s)) != 0 {
		t.Errorf("side, once answered: %q", got)
	}
}

// Other is typed in the dialog's own row, which a multi-select needs the
// marker walked to and its Submit row confirmed.
func TestOtherAnswersInTheDialog(t *testing.T) {
	single := readFixture(t, "dialog_v2_ask_single.txt")
	multi := readFixture(t, "dialog_v2_ask_multi.txt")
	for name, c := range map[string]struct {
		screen string
		want   []string
	}{
		"single": {single, []string{"keys %1 ", "type %1 2 of each", "keys %1 Enter"}},
		"multi":  {multi, []string{"keys %1 Down", "type %1 2 of each", "keys %1 Down", "keys %1 Enter"}},
	} {
		r, ft, h, s := sideRemote(t, "Asking", c.screen)
		dlg := parsePaneDialog(c.screen)
		free := dlg.Rows[len(dlg.Rows)-1]
		q := dialogQuestion(c.screen)
		numbered := func(n int) string { return string(rune('0'+n)) + "." }
		at := 1
		ft.onKeys = func(_, k string) {
			switch {
			case k == numbered(free.N)[:1]:
				ft.screens["%1"] = moveMarker(ft.screens["%1"], "1.", numbered(free.N))
			case k == "Down" && at < free.N:
				ft.screens["%1"] = moveMarker(ft.screens["%1"], numbered(at), numbered(at+1))
				at++
			case k == "Down":
				ft.screens["%1"] = strings.Replace(moveMarker(ft.screens["%1"], numbered(at), "zzz"), "       Submit", "  ❯    Submit", 1)
			}
		}
		body := map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "question": "Something else?", "text": "2 of each"}
		sidePost(t, h, "other", body, 409)
		body["question"] = q
		sidePost(t, h, "other", body, 200)
		got := ft.log()
		tail := got[len(got)-len(c.want):]
		for i, w := range c.want {
			if !strings.HasPrefix(tail[i], w) {
				t.Errorf("%s: calls %q, want ending %q", name, got, c.want)
			}
		}
		if len(got) != map[string]int{"single": 3, "multi": free.N + 2}[name] {
			t.Errorf("%s: %d calls %q", name, len(got), got)
		}
		if r.side.typed(*s) != "2 of each" {
			t.Errorf("%s: typed %q", name, r.side.typed(*s))
		}
	}
	// The row did not open: nothing is typed, and it says to look.
	_, ft, h, s := sideRemote(t, "Asking", single)
	out := sidePost(t, h, "other", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "question": dialogQuestion(single), "text": "x"}, 502)
	if out["code"] != "partial" || len(ft.log()) != 1 {
		t.Errorf("reply %v, calls %q", out, ft.log())
	}
}

// An answer that fails on its way in is reported and not remembered as typed;
// one that goes in drops the suggestions, which were for the question before.
func TestOtherFailsOnItsWay(t *testing.T) {
	screen := readFixture(t, "dialog_v2_ask_single.txt")
	r, ft, h, s := sideRemote(t, "Asking", screen)
	r.suggest = newRemoteSuggestions(&fakeSuggester{out: []remoteSuggestion{{Label: "Apple", Key: "1"}}})
	waitFor(t, "a draft", func() bool {
		return decodeSessionView(t, remoteDo(t, h, "GET", "/api/remote/session?name=a", testRemoteToken, nil)).Suggestions.Status == suggestStatusReady
	})
	ft.onKeys = func(_, k string) {
		if k == "3" {
			ft.screens["%1"] = moveMarker(ft.screens["%1"], "1.", "3.")
		}
	}
	const typing = "type %1 2 of each"
	for _, c := range []struct {
		what     string
		failType bool
		failKeys map[string]bool
		status   int
		code     any
		calls    []string
		typed    string
		drafted  int
	}{
		{"typing fails", true, nil, 502, "partial", []string{"keys %1 3"}, "", 1},
		{"Enter fails", false, map[string]bool{"Enter": true}, 502, "partial", []string{"keys %1 3", typing}, "", 1},
		{"it goes in", false, nil, 200, nil, []string{"keys %1 3", typing, "keys %1 Enter"}, "2 of each", 0},
	} {
		ft.calls, ft.screens["%1"], ft.failType, ft.failKeys = nil, screen, c.failType, c.failKeys
		out := sidePost(t, h, "other", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "question": dialogQuestion(screen), "text": "2 of each"}, c.status)
		if got := ft.log(); out["code"] != c.code || !reflect.DeepEqual(got, c.calls) {
			t.Errorf("%s: reply %v, calls %q, want code %v and %q", c.what, out, got, c.code, c.calls)
		}
		if got := r.side.typed(*s); got != c.typed {
			t.Errorf("%s: typed %q, want %q", c.what, got, c.typed)
		}
		if got := r.suggest.get(*s); len(got.Items) != c.drafted {
			t.Errorf("%s: suggestions %+v, want %d", c.what, got, c.drafted)
		}
	}
}

// A capture with its colours is read like a plain one.
func TestSideMessageReadsColours(t *testing.T) {
	r, _, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single_ansi.txt"))
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, 200)
	ask := r.side.open(*s)
	if len(ask) != 1 || ask[0].Questions[0].Question != "Which colour do you choose?" || len(ask[0].Questions[0].Options) != 3 || ask[0].Questions[0].Options[1] != (heldOption{Label: "Green", Desc: "Choose green"}) {
		t.Errorf("held %+v", ask)
	}
}

// An Esc'd question still reads as Asking until the next prompt: with the
// prompt back on screen, messages, answers and waiting ones all go in.
func TestSideMessageStaleAsking(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Asking", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size do you want?"}}})
	body := map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}
	sidePost(t, h, "send", body, 200)
	sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large"}}, 200)
	r.side.wait(*s, "later", nil)
	r.deliverWaiting(rt0)
	got := ft.log()
	if len(got) != 6 || !strings.HasPrefix(got[0], "type %1 hm (Your") || got[2] != `type %1 Answering your earlier question "Which size do you want?": Large` || got[4] != "type %1 later" {
		t.Errorf("calls %q", got)
	}
}

// sideSource is the page's code for Other boxes, open questions and waiting
// messages.
func sideSource(t *testing.T, page string) string {
	t.Helper()
	src := pageSlice(t, page, "// OTHERS is the", "\n// liveChips builds")
	if !strings.Contains(src, "function editAnswer(") {
		src += "\n" + jsWhole(t, page, "editAnswer")
	}
	return src + "\n"
}

// withTicks gives a harness the page's code for ticked answers when it draws
// answers or the palette without it, and what that code needs.
func withTicks(t *testing.T, src string) string {
	t.Helper()
	if !regexp.MustCompile(`\b(drawTicks|clearTicks|takesNote|answerWith|tickBox)\(`).MatchString(src) {
		return src
	}
	page, add := string(webRemoteHTML), ""
	need := func(name, code string) {
		if !regexp.MustCompile(`(function ` + name + `\(|(const|let|,) ` + name + ` = )`).MatchString(src) {
			add += code + "\n"
		}
	}
	need("TICKS", pageSlice(t, page, "// ---------- several answers at once", "\n// keepOther remembers"))
	need("OTHERS", "const OTHERS = new Map(), otherKey = (n, w) => JSON.stringify([n, w]);")
	need("DEC", jsBlock(t, page, "const DEC = {"))
	need("tickBox", jsWhole(t, page, "tickBox"))
	need("keepOther", "const keepOther = () => () => {};")
	return add + src
}

// The card of a question left open: one choice answers a single question, two
// are chosen first and sent together, an answer of your own replaces a choice,
// and a dialog on screen keeps the number keys.
func TestWebRemoteStillOpenCard(t *testing.T) {
	page := string(webRemoteHTML)
	got := runPageHarness(t, fakeDOM+`
const WIDE = { matches: true }, S = { current: 'a', detail: null }, calls = [], out = {};
let detailSeq = 0;
document.body = el('body');
Object.assign(N.prototype, { focus() {}, blur() {}, setSelectionRange() {}, querySelectorAll(q) { return q === '.held' ? classed(this, 'held') : this.all(n => n.dataset.pick); } });
const doSend = async (name, ep, text, o) => { calls.push([o.late, o.answers]); if (o.onSent) await o.onSent(); return true; };
const sendWithUndo = (name, label, fn) => fn({});
const api = async (path, body) => { calls.push([path.split('/').pop(), body]); };
const giveBack = (name, text) => calls.push(['back', text]);
const renderDetail = () => {}, pollDetail = () => {}, pollQueue = () => {}, clearNote = () => {}, sendErr = () => {}, handleWriteFailure = () => false;
const DEC = { node: null, on: ['a'], for: 'q' };
let PICK = null;
const pendNow = p => p, pendDrop = p => { p.dropped = true; };
`+jsWhole(t, page, "setPick")+"\n"+jsWhole(t, page, "markPick")+"\n"+sideSource(t, page)+`
const ds = { name: 'a', episode: 'e' };
const draw = (side, dialog) => { S.detail = { session: { name: 'a' }, side }; const d = el('div'); d.append(sideNodes({ ...ds, dialog }, side, false)); return d; };
const btn = (d, t) => d.all(n => n.tag === 'button' && n.textContent.includes(t))[0];
const keys = d => d.all(n => n.dataset.key).map(n => n.dataset.key).join('');
(async () => {
  const opt = l => ({ label: l });
  const one = { id: '1', dialog: true, questions: [{ question: 'Size?', options: [opt('Small'), { label: 'Go', text: 'Go on then' }] }] };
  let d = draw({ asks: [one] });
  out.keys = keys(d); out.underDialog = keys(draw({ asks: [one] }, true)); out.holds = sideHolds();
  await btn(d, 'Go').onclick(); out.one = calls.splice(0);
  btn(d, 'Other').onclick(); d = draw({ asks: [one] });
  out.openKeys = keys(d);
  const mine = otherOf('a', 'h:1Size?'); mine.node.value = ' both '; await mine.go(); out.other = calls.splice(0); out.closed = [mine.open, mine.node.value];
  btn(d, '✕').onclick(); out.drop = calls.splice(0);

  const two = { id: '2', dialog: true, questions: [{ question: 'Size?', answer: 'extra large', options: [opt('Small')] }, { question: 'Shapes?', multi: true, options: [opt('Round'), opt('Square')] }] };
  d = draw({ asks: [two] }); out.notYet = btn(d, 'Send answers').disabled;
  btn(d, 'Round').onclick(); d = draw({ asks: [two] }); btn(d, 'Square').onclick(); d = draw({ asks: [two] });
  out.ready = btn(d, 'Send answers').disabled;
  await btn(d, 'Send answers').onclick(); out.two = calls.splice(0);
  out.emptied = [...OTHERS.values()].filter(o => o.open || o.node.value).length;
  // Open again, it has the answer it is kept with, which a choice replaces.
  d = draw({ asks: [two] }); out.again = classed(d, 'other-input').map(n => n.value);
  for (const l of ['Small', 'Round', 'Square']) { btn(d, l).onclick(); d = draw({ asks: [two] }); }
  out.changed0 = btn(d, 'Send answers').disabled; await btn(d, 'Send answers').onclick(); out.changed = calls.splice(0);
  // A kept answer that is a choice's label, or its text, is that choice.
  const go = [opt('Small'), { label: 'Go', text: 'Go on then' }];
  d = draw({ asks: [{ id: '4', dialog: true, questions: [{ question: 'Crust?', answer: 'Small', options: go }, { question: 'Sauce?', answer: 'Go on then', options: go }] }] });
  out.chosen = [classed(d, 'chosen').map(b => b.lastChild.textContent), classed(d, 'other-input').length, btn(d, 'Send answers').disabled];

  // Behind a dialog the answer waits: what was typed stays, for an Undo.
  const own = otherOf('a', 'h:1Size?'); own.open = true; own.node.value = 'mine';
  d = draw({ asks: [one], waiting: [{ id: 'w', ask: one }] });
  await own.go(); out.waits = [own.open, own.node.value]; own.open = false; own.node.value = ''; calls.length = 0;
  // Two open at once are two cards, numbered through, each picked by itself.
  const three = { id: '3', dialog: false, questions: [{ question: 'Ship?', options: [opt('Yes')] }] };
  DEC.node = draw({ asks: [one, three] }); out.cards = keys(DEC.node);
  const marks = () => classed(DEC.node, 'held').map(c => c.className);
  setPick({ name: 'a', id: 'h:3:Yes' }); out.picked = marks(); setPick(null); out.undone = marks();
  // A box no longer on the page doesn't hold the conductor; one on it does.
  S.detail = { session: { name: 'a' } };
  const box = otherOf('a', 'd:Q?'); box.open = true; box.node.value = 'x'; out.gone = sideHolds();
  LIVE = document.body; document.body.append(box.node); out.there = sideHolds();
  document.activeElement = box.node; document.body.classList.add('othering');
  const put = keepOther(); box.node.remove(); put(); out.othering = document.body.classList.contains('othering');
  box.open = false;

  const rows = waitingRows('a', { waiting: [{ id: 'w', text: 'hi' }, { id: 'x', text: 'late', error: 'no', ask: one }] });
  out.behind = waitingRows('a', { waiting: [{ id: 'x', error: 'no' }, { id: 'y' }] })[1].lab;
  out.rows = rows.map(r => [r.lab, r.acts.map(a => a[0])]);
  await rows[0].acts[0][1](); await rows[1].acts[1][1](); out.undo = calls.splice(0).map(c => c[1].id || c[1]);
  // The terminal view draws them itself, with their buttons.
  const kept = { waiting: [{ id: 'y', text: 'hi' }, { id: 'z', text: 'late', error: 'no' }] };
  const term = el('div'); term.append(sideNodes(ds, kept, true));
  out.term = classed(term, 'note').map(n => [n.className, n.own, tags(n, 'button').map(b => b.textContent)]);
  await btn(term, 'Undo').onclick(); await btn(term, 'Try again').onclick(); out.termCalls = calls.splice(0);
  out.convo = draw(kept).childNodes.length;
  const p = { images: 1 }, q = { images: 0 };
  sideCame('a', { text: 'x (note)', side: { asks: [one] } }, p); sideCame('a', { waiting: true }, q);
  out.pend = [p.text, p.shown, q.dropped]; out.free = sideHolds();
  console.log(JSON.stringify(out));
})();
`)
	other := func(answers ...any) []any { return answers }
	wantHarness(t, got, map[string]any{
		"keys": "123", "underDialog": "", "holds": true, "openKeys": "123",
		"one":    []any{[]any{"1", other("Go on then")}},
		"other":  []any{[]any{"1", other("both")}},
		"closed": []any{false, ""},
		"drop":   []any{[]any{"late", map[string]any{"name": "a", "id": "1", "drop": true}}},
		"notYet": true, "ready": false,
		"two":     []any{[]any{"2", other("extra large", "Round, Square")}},
		"again":   []any{"extra large"},
		"changed": []any{[]any{"2", other("Small", "Round, Square")}},
		"chosen":  []any{[]any{"Small", "Go"}, 0.0, false},
		"rows":    []any{[]any{"Sends after you answer this", []any{"Undo"}}, []any{"Not sent: no", []any{"Try again", "Take back"}}},
		"undo":    []any{"w", "hi", "x"},
		"term": []any{
			[]any{"note", "Sends after you answer this: hi ", []any{"Undo"}},
			[]any{"note bad", "Not sent: no: late ", []any{"Try again", "Take back"}},
		},
		"termCalls": []any{
			[]any{"waiting", map[string]any{"name": "a", "id": "y", "retry": false}}, []any{"back", "hi"},
			[]any{"waiting", map[string]any{"name": "a", "id": "z", "retry": true}},
		},
		"convo": 0.0,
		"pend":  []any{"[image] x (note)", "x (note)", true},
		"free":  false, "emptied": 0.0, "waits": []any{true, "mine"}, "changed0": false, "cards": "12345",
		"picked": []any{"held", "held picking"}, "undone": []any{"held", "held"},
		"gone": false, "there": true, "othering": false, "behind": "Sends after the one above",
	})
}

// Two pages answering the same question at once: one goes in, and it closes
// no question but its own.
func TestLateAnswerOnce(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which route?"}}})
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which size?"}}})
	ask := r.side.open(*s)[0]
	var got []int
	for range 2 {
		res := &sideResult{}
		text, _ := lateAnswer(&ask, []string{"/clear"})
		r.send(res, t.Context(), remoteSendReq{Name: "a", Text: text, late: &ask})
		got = append(got, res.status)
	}
	if got[1] != http.StatusConflict || len(ft.log()) != 2 || ft.log()[0] != `type %1 Answering your earlier question "Which route?": /clear` {
		t.Errorf("statuses %v, calls %q", got, ft.log())
	}
	if left := r.side.open(*s); len(left) != 1 || left[0].Questions[0].Question != "Which size?" {
		t.Errorf("left %+v", left)
	}
}

// A late answer leaves what the last reply asks open, and says nothing of it,
// unless that is what it answers: held already, or in the words of an older one.
func TestLateAnswerKeepsTheReplysQuestion(t *testing.T) {
	const size, publish = "Which size?", "Want me to publish it?"
	for _, first := range []string{size, publish} {
		r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
		sideReply(t, r, "Built it. "+publish)
		r.side.hold(*s, "sid-1", heldAsk{Reply: 1, Questions: []heldQuestion{{Question: first}}})
		for q := first; q != ""; {
			ft.calls = nil
			sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"yes"}}, 200)
			if got, want := ft.log()[0], `type %1 Answering your earlier question "`+q+`": yes`; got != want {
				t.Errorf("typed %q, want %q", got, want)
			}
			open := r.side.open(*s)
			if q == publish && len(open) != 0 || q == size && (len(open) != 1 || open[0].Questions[0].Question != publish || open[0].Told) {
				t.Fatalf("%s answered: held %+v", q, open)
			}
			q = map[string]string{size: publish}[q]
		}
	}
}

// On the review of the answers the hook's record says what is asked; without
// one the dialog is left alone and the message waits.
func TestSideMessageOnTheReview(t *testing.T) {
	screen := readFixture(t, "dialog_v2_ask_two_submit.txt")
	r, ft, h, s := sideRemote(t, "Asking", screen, sideTwo...)
	body := map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}
	sidePost(t, h, "send", body, 200)
	if a := r.side.open(*s); len(a) != 1 || len(a[0].Questions) != 2 || a[0].Questions[1].Question != sideTwo[1].Question {
		t.Errorf("held %+v", a)
	}
	r, ft, h, s = sideRemote(t, "Asking", screen)
	if out := sidePost(t, h, "send", body, 200); out["waiting"] != true || len(ft.log()) != 0 {
		t.Errorf("no record: %v, calls %q", out, ft.log())
	}
}

// A question held stays when another is: in a dialog, or in a reply.
func TestSideMessageHoldsBoth(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single.txt"))
	first := heldAsk{Told: true, Questions: []heldQuestion{{Question: "Which size?"}}}
	r.side.hold(*s, "sid-1", first)
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, 200)
	if a := r.side.open(*s); len(a) != 2 || !a[1].Told || ft.log()[1] != `type %1 hm (Your question "Which colour do you choose?" is still open. I'll answer it separately, so don't assume an answer.)` {
		t.Errorf("held %+v, calls %q", a, ft.log())
	}

	r, ft, h, s = sideRemote(t, "Idle", idleScreen(""))
	path := writeTranscriptLines(t, userLine("go"), assistantLine("Built it. Want me to publish it?"))
	r.convo = newConvoStore(func(string) (string, bool) { return path, true })
	r.side.hold(*s, "sid-1", first)
	// One that waited for an approval leaves the reply's question open too.
	r.side.wait(*s, "later", nil)
	r.deliverWaiting(rt0)
	a := r.side.open(*s)
	if len(a) != 2 || !strings.Contains(ft.log()[0], `later (Your question "Want me to publish it?" is still open.`) {
		t.Fatalf("held %+v, calls %q", a, ft.log())
	}
	// Answered from the suggestions, or let go, it is not held again.
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "yes", "answer": true}, 200)
	if a = r.side.open(*s); len(a) != 1 || a[0].Questions[0].Question != "Which size?" {
		t.Errorf("after answering %+v", a)
	}
	ft.calls = nil
	s.Since = s.Since.Add(time.Minute)
	r.fleet.publish(swSnapshot{Sessions: []swSession{*s}}, RateLimits{}, false, nil, rt0)
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "thanks", "side": true}, 200)
	if got := ft.log()[0]; got != "type %1 thanks" || len(r.side.open(*s)) != 1 {
		t.Errorf("held again: %q, %+v", got, r.side.open(*s))
	}
}

// Sleeping and waking keeps a question; another session of the name does not
// get it.
func TestHeldQuestionSleeps(t *testing.T) {
	r, _, _, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which size?"}}})
	count := func(what string, x swSession, want int) {
		t.Helper()
		n := 0
		if v := r.side.view(x); v != nil {
			n = len(v.Asks)
		}
		if n != want {
			t.Errorf("%s: %d held, want %d", what, n, want)
		}
	}
	asleep, waking, woken := *s, *s, *s
	asleep.Sleeping, asleep.Created, asleep.ClaudePane = true, 0, ""
	waking.Created, waking.ClaudePane = 8, "%9"
	woken.Created = 8
	count("asleep", asleep, 0)
	count("waking", waking, 0)
	count("woken", woken, 1)
	writeSidePane(t, "sid-2")
	other := *s
	other.Created = 9
	count("another", other, 0)
	count("the first, still", woken, 1)
}

// A new session under a dead one's name gets nothing of the old one's, even
// before its hooks have said which claude it is.
func TestWaitingMessageNotForANamesake(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which size?"}}})
	r.side.wait(*s, "old", nil)
	s.Created, s.ClaudePane, s.State = 8, "%2", "Idle"
	ft.screens["%2"] = idleScreen("")
	r.fleet.publish(swSnapshot{Sessions: []swSession{*s}}, RateLimits{}, false, nil, rt0)
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) != 0 {
		t.Fatalf("typed into the new session: %q", got)
	}
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hi", "side": true}, 200)
	if got := ft.log()[0]; got != "type %2 hi" {
		t.Errorf("sent %q", got)
	}
	// A message that waits there now is its own, and outlasts its hooks.
	r.side.wait(*s, "new", nil)
	if v := r.side.view(*s); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Text != "new" || len(v.Asks) != 0 {
		t.Errorf("view %+v", v)
	}
}

// Asked again, one question of a set leaves the others open.
func TestHeldSetAskedAgainInPart(t *testing.T) {
	r, _, _, s := sideRemote(t, "Idle", idleScreen(""))
	size, crust := heldQuestion{Question: "Which size?"}, heldQuestion{Question: "Which crust?"}
	names := func() (out []string) {
		for _, a := range r.side.open(*s) {
			for _, q := range a.Questions {
				out = append(out, q.Question)
			}
		}
		return out
	}
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{size, crust}})
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{size}})
	if got := names(); !reflect.DeepEqual(got, []string{"Which crust?", "Which size?"}) {
		t.Errorf("held %q", got)
	}
	r.sideView(*s, convoReply{Text: "Fine. Which crust?", Key: 1})
	if got := names(); !reflect.DeepEqual(got, []string{"Which size?"}) {
		t.Errorf("after the reply: %q", got)
	}
}

// What was answered is not offered again until there is a newer reply, and a
// command is no answer.
func TestAnsweredReplyQuestion(t *testing.T) {
	r, _, h, s := sideRemote(t, "Idle", idleScreen(""))
	const one, two = "Shall I go on?", "Shall I stop?"
	sideReply(t, r, two)
	first, second := convoReply{Text: one, Key: 1}, r.lastReply(*s)
	for _, q := range []convoReply{first, second} {
		r.side.hold(*s, "sid-1", heldAsk{Reply: q.Key, Questions: []heldQuestion{{Question: q.Text}}})
	}
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "/compact", "answer": true}, 200)
	asks := r.side.open(*s)
	if len(asks) != 2 {
		t.Fatalf("a command answered: %+v", asks)
	}
	r.side.close(*s, asks[1].ID)
	r.side.close(*s, asks[0].ID)
	for _, c := range []struct {
		reply convoReply
		want  string
	}{{second, ""}, {first, ""}, {convoReply{Text: "Now what?", Key: 2}, "Now what?"}, {first, one}} {
		if got := r.side.question(*s, c.reply); got != c.want {
			t.Errorf("question(%q) = %q, want %q", c.reply.Text, got, c.want)
		}
	}
}

// A late answer that waited behind an approval goes in as the answer it is: it
// names its question, and says nothing of the other one still open.
func TestLateAnswerWaitsForApproval(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	for _, q := range []string{"Which route?", "Which size?"} {
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: q}}})
	}
	id := r.side.open(*s)[0].ID
	out := sidePost(t, h, "late", map[string]any{"name": "a", "id": id, "answers": []string{"North"}}, 200)
	if out["waiting"] != true || len(ft.log()) != 0 {
		t.Fatalf("over an approval: %v, calls %q", out, ft.log())
	}
	// By the names the page reads.
	m := sideRaw(t, out, "waiting")
	if ask, _ := m["ask"].(map[string]any); m["id"] != r.side.view(*s).Waiting[0].ID || m["text"] != `Answering your earlier question "Which route?": North` || ask["id"] != id {
		t.Errorf("waiting %v", m)
	}
	r.sideMove(s, "Idle")
	ft.screens["%1"] = idleScreen("")
	r.deliverWaiting(rt0)
	if got := ft.log(); !reflect.DeepEqual(got, []string{`type %1 Answering your earlier question "Which route?": North`, "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
	if v := sideOf(t, h); v == nil || len(v.Waiting) != 0 || len(v.Asks) != 1 || v.Asks[0].Questions[0].Question != "Which size?" {
		t.Errorf("left %+v", v)
	}
}

// A reply's question answered from the answers, never having been held, is not
// open: the next message says nothing of it, though the reply is still the last.
func TestAnsweredReplyIsNotHeldLater(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	sideReply(t, r, "Built it. Want me to publish it?")
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "yes", "answer": true}, 200)
	if got := ft.log()[0]; got != `type %1 Answering your question "Want me to publish it?": yes` {
		t.Fatalf("answer: %q", got)
	}
	r.sideMove(s, "Idle")
	if v := sideGet(t, h, "session?name=a"); v["question"] != nil {
		t.Errorf("still offered: %v", v["question"])
	}
	ft.calls = nil
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "thanks", "side": true}, 200)
	if got := ft.log()[0]; got != "type %1 thanks" || len(r.side.open(*s)) != 0 {
		t.Errorf("sent %q, held %+v", got, r.side.open(*s))
	}
}

// A quick reply typed but not submitted has answered nothing: the reply's
// question is still offered.
func TestReplyAnswerNotSubmitted(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	sideReply(t, r, "Built it. Want me to publish it?")
	ft.failKeys = map[string]bool{"Enter": true}
	out := sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "yes", "answer": true}, 502)
	if got := ft.log(); out["code"] != "partial" || !reflect.DeepEqual(got, []string{`type %1 Answering your question "Want me to publish it?": yes`}) {
		t.Errorf("reply %v, calls %q", out, got)
	}
	if v := sideGet(t, h, "session?name=a"); v["question"] != "Want me to publish it?" {
		t.Errorf("no longer offered: %v", v["question"])
	}
}

// A message that waits after a /clear is the new claude's: it outlasts the
// session coming back under its name.
func TestWaitingMessageAfterClear(t *testing.T) {
	r, _, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	writeSidePane(t, "sid-2", "clear")
	if v := sideOf(t, h); v != nil {
		t.Fatalf("after /clear: %+v", v)
	}
	if out := sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "later", "side": true}, 200); out["waiting"] != true {
		t.Fatalf("sent: %v", out)
	}
	s.Created = 8
	r.sideMove(s, "Awaiting")
	if v := sideOf(t, h); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Text != "later" {
		t.Errorf("lost: %+v", v)
	}
}

// The session list says when a waiting message has stopped trying.
func TestUnsentInTheQueue(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	want := func(when string, want any) {
		t.Helper()
		row := sideGet(t, h, "queue")["sessions"].([]any)[0].(map[string]any)
		view := sideGet(t, h, "session?name=a")["session"].(map[string]any)
		if row["unsent"] != want || view["unsent"] != want {
			t.Errorf("%s: unsent %v in the queue, %v in the view, want %v", when, row["unsent"], view["unsent"], want)
		}
	}
	want("nothing sent", nil)
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, 200)
	want("waiting", nil)
	r.sideMove(s, "Idle")
	ft.screens["%1"] = idleScreen("someone's draft")
	r.deliverWaiting(rt0)
	want("stopped", true)
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": sideOf(t, h).Waiting[0].ID, "retry": true}, 200)
	want("trying again", nil)
}

// A reply's question is held with the replies drafted for it, but not a key,
// which only a dialog takes.
func TestReplyQuestionKeepsItsSuggestions(t *testing.T) {
	for _, state := range []string{"Idle", "Background:1"} {
		r, _, h, s := sideRemote(t, state, idleScreen(""))
		r.suggest = newRemoteSuggestions(&fakeSuggester{out: []remoteSuggestion{{Label: "Go", Text: "Go on then"}, {Label: "First", Key: "1"}, {Label: "Wait", Text: "Wait"}}})
		sideReply(t, r, "Built it. Want me to publish it?")
		waitFor(t, state+" to be drafted for", func() bool {
			return decodeSessionView(t, remoteDo(t, h, "GET", "/api/remote/session?name=a", testRemoteToken, nil)).Suggestions.Status == suggestStatusReady
		})
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "which host?", "side": true}, 200)
		v := sideOf(t, h)
		if v == nil || len(v.Asks) != 1 || v.Asks[0].Questions[0].Question != "Want me to publish it?" {
			t.Fatalf("%s: held %+v", state, v)
		}
		// By the names the page reads.
		q := sideRaw(t, sideGet(t, h, "session?name=a"), "asks")["questions"].([]any)[0].(map[string]any)
		want := []any{map[string]any{"label": "Go", "desc": "Go on then", "text": "Go on then"}, map[string]any{"label": "Wait"}}
		if !reflect.DeepEqual(q["options"], want) {
			t.Errorf("%s: options %v, want %v", state, q["options"], want)
		}
	}
}

// A late answer that did not go in leaves its question open; one that replaces
// the draft closes it.
func TestLateAnswerRefusedStaysOpen(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen("someone's draft"))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	body := map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large"}}
	const typed = `type %1 Answering your earlier question "Which size?": Large`
	late := func(status int, code any, open int, calls ...string) {
		t.Helper()
		ft.calls = nil
		out := sidePost(t, h, "late", body, status)
		if got := ft.log(); out["code"] != code || len(got) != len(calls) || len(calls) > 0 && !reflect.DeepEqual(got, calls) {
			t.Errorf("reply %v, calls %q, want code %v and %q", out, got, code, calls)
		}
		if a := r.side.open(*s); len(a) != open {
			t.Errorf("after %v: %d open, want %d", out, len(a), open)
		} else if open > 0 && a[0].Questions[0].Answer != "" {
			t.Errorf("after %v: held as answered: %+v", out, a)
		}
	}
	late(409, "draft", 1)
	ft.screens["%1"] = idleScreen("")
	ft.failKeys = map[string]bool{"Enter": true}
	late(502, "partial", 1, typed)
	ft.failKeys = nil
	ft.screens["%1"] = idleScreen("someone's draft")
	body["replace"] = true
	late(200, nil, 0, "keys %1 C-u", typed, "keys %1 Enter")
}

// Enter on any row but Submit would tick it: with the marker elsewhere, what
// was typed is left for you to look at.
func TestOtherStopsShortOfSubmit(t *testing.T) {
	screen := readFixture(t, "dialog_v2_ask_multi.txt")
	_, ft, h, s := sideRemote(t, "Asking", screen)
	rows := parsePaneDialog(screen).Rows
	free, at := rows[len(rows)-1].N, 1
	numbered := func(n int) string { return string(rune('0'+n)) + "." }
	ft.onKeys = func(_, k string) {
		if k == "Down" && at < free { // and no further
			ft.screens["%1"] = moveMarker(ft.screens["%1"], numbered(at), numbered(at+1))
			at++
		}
	}
	out := sidePost(t, h, "other", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "question": dialogQuestion(screen), "text": "2 of each"}, 502)
	got := ft.log()
	if out["code"] != "partial" || len(got) < 2 || !reflect.DeepEqual(got[len(got)-2:], []string{"type %1 2 of each", "keys %1 Down"}) {
		t.Errorf("reply %v, calls %q", out, got)
	}
	if slices.Contains(got, "keys %1 Enter") {
		t.Errorf("pressed Enter: %q", got)
	}
}

// A message to a session published as asking presses nothing unless the screen
// shows a question it may close.
func TestSideMessageLeavesTheScreenAlone(t *testing.T) {
	for name, c := range map[string]struct {
		screen     string
		unreadable bool
		status     int
		code       any
	}{
		"account dialog": {readFixture(t, "dialog_account.txt"), false, 409, "blocked"},
		"failed capture": {readFixture(t, "dialog_ask_single.txt"), true, 502, "tmux"},
		"unknown dialog": {readFixture(t, "dialog_unknown_automode.txt"), false, 200, nil},
	} {
		r, ft, h, s := sideRemote(t, "Asking", c.screen)
		ft.failCapture = c.unreadable
		out := sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, c.status)
		waits := c.status == 200
		if out["code"] != c.code || (out["waiting"] == true) != waits {
			t.Errorf("%s: reply %v", name, out)
		}
		if got := ft.log(); len(got) != 0 {
			t.Errorf("%s: calls %q", name, got)
		}
		if v := r.side.view(*s); (v != nil) != waits || waits && (len(v.Waiting) != 1 || len(v.Asks) != 0) {
			t.Errorf("%s: kept %+v", name, v)
		}
	}
}

// Text that may have half landed is not typed again; a screen still being
// drawn is given a while.
func TestWaitingMessageTries(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.wait(*s, "hm", nil)
	failed := func() string { return r.side.view(*s).Waiting[0].Error }
	ft.failType = true
	r.deliverWaiting(rt0)
	if failed() == "" {
		t.Error("typing failed, and it says nothing")
	}
	ft.failType = false
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) != 0 {
		t.Errorf("tried again: %q", got)
	}

	r, ft, _, s = sideRemote(t, "Idle", "  redrawing\n")
	r.side.wait(*s, "hm", nil)
	for range 29 {
		r.deliverWaiting(rt0)
	}
	if e := failed(); e != "" {
		t.Errorf("gave up early: %q", e)
	}
	r.deliverWaiting(rt0)
	if failed() == "" || len(ft.log()) != 0 {
		t.Errorf("after 30 tries: error %q, calls %q", failed(), ft.log())
	}
}

// The page is told what the last reply asks only where it can be answered as a
// reply: a dialog has its own question.
func TestSessionQuestion(t *testing.T) {
	for state, want := range map[string]any{"Idle": "Want me to publish it?", "Background:1": "Want me to publish it?", "Asking": nil, "Thinking": nil} {
		screen := idleScreen("")
		if state == "Asking" {
			screen = readFixture(t, "dialog_ask_single.txt")
		}
		r, _, h, _ := sideRemote(t, state, screen)
		sideReply(t, r, "Built it. Want me to publish it?")
		if got := sideGet(t, h, "session?name=a")["question"]; got != want {
			t.Errorf("%s: question %v, want %v", state, got, want)
		}
	}
}

// A digit in a multi-select only ticks its row, so it is no answer to keep.
func TestTickIsNoAnswer(t *testing.T) {
	screen := readFixture(t, "dialog_v2_ask_multi.txt")
	r, ft, h, s := sideRemote(t, "Asking", screen)
	ep := webRemoteEpisode(*s)
	sidePost(t, h, "key", map[string]any{"name": "a", "episode": ep, "key": "1", "label": "[ ] Ham", "question": dialogQuestion(screen)}, 200)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"keys %1 1"}) {
		t.Fatalf("calls %q", got)
	}
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": ep, "text": "hm", "side": true}, 200)
	if a := r.side.open(*s); len(a) != 1 || !a[0].Questions[0].Multi || a[0].Questions[0].Answer != "" {
		t.Errorf("held %+v", a)
	}
}

// The lobby itself starts the delivery of waiting messages: no page has to ask.
func TestLobbyDeliversWaiting(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv(remoteTokenKey, testRemoteToken)
	cfg := defaultConfig()
	cfg.Web.Listen = "127.0.0.1:0"
	cfg.Web.Control = true
	cfg.Summary.Enabled = false
	cfg.Summary.APIKeyFile = filepath.Join(t.TempDir(), "env")
	w, err := startSwitchboardWeb(cfg, func() (string, error) { return "", nil }, func() (webAllow, error) { return webAllow{}, nil })
	if err != nil || w == nil || w.phone == nil {
		t.Fatalf("got %+v, %v", w, err)
	}
	defer w.stop()
	// Without a pane: the tmux here is the real one.
	w.fleet.publish(swSnapshot{Sessions: []swSession{{Name: "a", State: "Idle", Since: rt0}}}, RateLimits{}, false, nil, rt0)
	waitFor(t, "a delivery tick", func() bool {
		w.phone.side.mu.Lock()
		defer w.phone.side.mu.Unlock()
		return w.phone.side.loaded
	})
}

// A session missing from the fleet for a moment keeps its questions, and each
// absence is timed on its own.
func TestHeldQuestionMissingSession(t *testing.T) {
	r, _, _, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which size?"}}})
	for _, c := range []struct {
		after        time.Duration
		listed, kept bool
	}{
		{0, true, true},
		{10 * time.Second, false, true},
		{30 * time.Second, true, true},
		{90 * time.Second, false, true},
		{150 * time.Second, false, true},
		{151 * time.Second, false, false},
	} {
		fleet := []swSession{{Name: "b"}}
		if c.listed {
			fleet = append(fleet, *s)
		}
		r.fleet.publish(swSnapshot{Sessions: fleet}, RateLimits{}, false, nil, rt0)
		r.deliverWaiting(rt0.Add(c.after))
		if kept := r.side.view(*s) != nil; kept != c.kept {
			t.Fatalf("after %v: kept %v, want %v", c.after, kept, c.kept)
		}
	}
}

// sizeOpen is what a message says of the question "Which size?".
const sizeOpen = ` (Your question "Which size?" is still open. I'll answer it separately, so don't assume an answer.)`

// After a message of several lines, the note is a paragraph of its own.
func TestSideNoteAfterSeveralLines(t *testing.T) {
	ask := []heldAsk{{Questions: []heldQuestion{{Question: "Which size?"}}}}
	if got, want := sideNote("one\ntwo", ask), "one\ntwo\n\n"+strings.TrimSpace(sizeOpen); got != want {
		t.Errorf("sideNote = %q, want %q", got, want)
	}
}

// After a reboot a session can take long to be restored: what is kept for one
// this lobby has not seen yet stays, and goes to it once it is back.
func TestKeptUntilRestored(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	r.side.wait(*s, "hm", nil)
	r.side = remoteSide{path: r.side.path}
	without := func(after time.Duration) {
		r.fleet.publish(swSnapshot{Sessions: []swSession{{Name: "b"}}}, RateLimits{}, false, nil, rt0)
		r.deliverWaiting(rt0.Add(after))
	}
	without(0)
	without(10 * time.Minute)
	r.sideKept(t, "not restored yet", *s, 1, 1)

	s.Created = 8
	writeSidePane(t, "sid-1")
	ft.screens["%1"] = idleScreen("")
	r.sideMove(s, "Idle")
	r.deliverWaiting(rt0.Add(11 * time.Minute))
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm" + sizeOpen, "keys %1 Enter"}) {
		t.Errorf("restored: calls %q", got)
	}
	r.sideKept(t, "restored", *s, 1, 0)

	// Seen now, it is gone a minute after it ends.
	without(12 * time.Minute)
	r.sideKept(t, "just ended", *s, 1, 0)
	without(14 * time.Minute)
	r.sideKept(t, "ended", *s, 0, 0)
}

// A session whose head pane is missing still runs: it is not gone, and nothing
// can be typed into it.
func TestKeptWhileHeadless(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	r.side.wait(*s, "hm", nil)
	r.deliverWaiting(rt0) // seen
	ft.screens["%1"] = idleScreen("")
	for _, c := range []struct {
		after    time.Duration
		headless []string
	}{
		{0, nil}, {30 * time.Second, []string{"a"}}, {10 * time.Minute, []string{"a"}},
		{10*time.Minute + time.Second, nil}, // an absence of its own
	} {
		r.fleet.publish(swSnapshot{Sessions: []swSession{{Name: "b"}}, Headless: c.headless}, RateLimits{}, false, nil, rt0)
		r.deliverWaiting(rt0.Add(c.after))
		r.sideKept(t, "after "+c.after.String(), *s, 1, 1)
	}
	if got := ft.log(); len(got) != 0 {
		t.Errorf("calls %q", got)
	}
}

// Sleep keeps a question and a message however long it lasts, and waking
// delivers the message with no page looking.
func TestWaitingMessageSleeps(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	r.side.wait(*s, "hm", nil)
	r.deliverWaiting(rt0) // seen
	ft.screens["%1"] = idleScreen("")
	asleep := *s
	asleep.Sleeping, asleep.Created, asleep.ClaudePane = true, 0, ""
	r.sideMove(&asleep, "Idle")
	for _, after := range []time.Duration{0, 10 * time.Minute} {
		r.deliverWaiting(rt0.Add(after))
		r.sideKept(t, "asleep", *s, 1, 1)
	}
	if got := ft.log(); len(got) != 0 {
		t.Fatalf("asleep: calls %q", got)
	}
	s.Created = 8
	writeSidePane(t, "sid-1")
	r.sideMove(s, "Idle")
	r.deliverWaiting(rt0.Add(11 * time.Minute))
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm" + sizeOpen, "keys %1 Enter"}) {
		t.Errorf("awake: calls %q", got)
	}
	r.sideKept(t, "awake", *s, 1, 0)
}

// Pane numbers restart with the tmux server: a pane's file from before the
// session was made names another's claude, so nothing is known until its own
// hooks have written it.
func TestKeptBehindAnOldPaneFile(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	r.side.wait(*s, "hm", nil)
	s.Created = time.Now().Unix()
	old := time.Unix(s.Created-60, 0)
	if err := os.Chtimes(filepath.Join(paneMapDir(), "1.json"), old, old); err != nil {
		t.Fatal(err)
	}
	r.sideMove(s, "Idle")
	r.deliverWaiting(rt0)
	if v := sideOf(t, h); v != nil || len(ft.log()) != 0 {
		t.Fatalf("by an old file: shown %+v, calls %q", v, ft.log())
	}
	writeSidePane(t, "sid-1")
	if v := sideOf(t, h); v == nil || len(v.Asks) != 1 || len(v.Waiting) != 1 {
		t.Fatalf("by its own: %+v", v)
	}
	r.deliverWaiting(rt0)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm" + sizeOpen, "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
}

// One screen that can't be read is no failure of the message.
func TestWaitingMessageFailedCapture(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.wait(*s, "hm", nil)
	ft.failCapture = true
	r.deliverWaiting(rt0)
	if v := r.side.view(*s); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Error != "" || len(ft.log()) != 0 {
		t.Fatalf("unread: %+v, calls %q", v, ft.log())
	}
	ft.failCapture = false
	r.deliverWaiting(rt0)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm", "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
}

// A late answer waiting for an approval outlives the lobby: it still goes in
// as the answer it is, and its question is held again, with the answer given, if
// it is taken back.
func TestWaitingMessageOutlivesTheLobby(t *testing.T) {
	for _, takeBack := range []bool{false, true} {
		r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which route?"}}})
		if out := sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"North"}}, 200); out["waiting"] != true {
			t.Fatalf("over an approval: %v", out)
		}
		id := r.side.view(*s).Waiting[0].ID
		r.side = remoteSide{path: r.side.path}
		if takeBack {
			sidePost(t, h, "waiting", map[string]any{"name": "a", "id": id}, 200)
			if v := r.side.view(*s); v == nil || len(v.Waiting) != 0 || len(v.Asks) != 1 || v.Asks[0].Questions[0].Question != "Which route?" || v.Asks[0].Questions[0].Answer != "North" {
				t.Errorf("taken back: %+v", v)
			}
			continue
		}
		r.sideMove(s, "Idle")
		ft.screens["%1"] = idleScreen("")
		r.deliverWaiting(rt0)
		if got := ft.log(); !reflect.DeepEqual(got, []string{`type %1 Answering your earlier question "Which route?": North`, "keys %1 Enter"}) {
			t.Errorf("calls %q", got)
		}
		if v := r.side.view(*s); v != nil {
			t.Errorf("left %+v", v)
		}
	}
}

// With no question open, the same message posted twice goes in once.
func TestSideMessageNotSentTwice(t *testing.T) {
	for _, state := range []string{"Idle", "Thinking"} {
		_, ft, h, s := sideRemote(t, state, idleScreen(""))
		body := map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}
		sidePost(t, h, "send", body, 200)
		if out := sidePost(t, h, "send", body, 409); out["code"] != "moved" {
			t.Errorf("%s: second reply %v", state, out)
		}
		if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm", "keys %1 Enter"}) {
			t.Errorf("%s: calls %q", state, got)
		}
	}
}

// A message being typed is past taking back.
func TestWaitingMessageTakenBackTooLate(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	id := r.side.wait(*s, "hm", nil)
	typing, release := make(chan string, 1), make(chan struct{})
	ft.set(func(f *fakeRemoteTmux) { f.typing, f.release = typing, release })
	delivered, answered := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(delivered)
		r.deliverWaiting(rt0)
	}()
	<-typing
	status, out := 0, map[string]any{}
	go func() {
		defer close(answered)
		rec := remoteDo(t, h, "POST", "/api/remote/waiting", testRemoteToken, map[string]any{"name": "a", "id": id})
		status = rec.Code
		json.Unmarshal(rec.Body.Bytes(), &out)
	}()
	waitWriteMuWaiters(t, "handleWaiting", 1)
	close(release)
	<-delivered
	<-answered
	if status != http.StatusConflict || out["code"] != "moved" || out["message"] != waitingGone {
		t.Errorf("taken back: %d %v", status, out)
	}
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm", "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
}

// A blocked session is waited out: that is no failure of the message.
func TestWaitingMessageWhileBlocked(t *testing.T) {
	r, ft, _, s := sideRemote(t, blockedPublishPrefix+blockedAccount, readFixture(t, "dialog_account.txt"))
	r.side.wait(*s, "hm", nil)
	r.deliverWaiting(rt0)
	r.sideMove(s, "Awaiting") // the dialog is up before it is published
	r.deliverWaiting(rt0)
	if v := r.side.view(*s); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Error != "" || len(ft.log()) != 0 {
		t.Fatalf("while blocked: %+v, calls %q", v, ft.log())
	}
	r.sideMove(s, "Idle")
	ft.screens["%1"] = idleScreen("")
	r.deliverWaiting(rt0)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm", "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
}

// "Replace and send", after closing the dialog uncovered a draft: the message
// still says what is open, and the question stays held.
func TestSideMessageReplacesTheDraft(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_two_questions.txt"), sideTwo...)
	ft.escapeScreen = idleScreen("someone's draft")
	body := map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}
	if out := sidePost(t, h, "send", body, 409); out["code"] != "dismissed_draft" {
		t.Fatalf("reply %v", out)
	}
	r.sideMove(s, "Idle")
	ft.calls = nil
	body["episode"], body["replace"] = webRemoteEpisode(*s), true
	sidePost(t, h, "send", body, 200)
	want := `type %1 hm (Your questions "Which size do you want?" and "Which shape do you want?" are still open. I'll answer them separately, so don't assume answers.)`
	if got := ft.log(); !reflect.DeepEqual(got, []string{"keys %1 C-u", want, "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
	if a := r.side.open(*s); len(a) != 1 || len(a[0].Questions) != 2 {
		t.Errorf("held %+v", a)
	}
}

// A state file that can't be read is put aside as it was, and a save that
// fails is made good once it can be.
func TestSideStateFile(t *testing.T) {
	r, _, _, s := sideRemote(t, "Idle", idleScreen(""))
	path := r.side.path
	const broken = `{"a": {"asks": [`
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	saved := func() int { return len((&remoteSide{path: path}).open(*s)) }
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which size?"}}})
	if blob, err := os.ReadFile(path + ".bad"); err != nil || string(blob) != broken {
		t.Errorf("kept %q, %v", blob, err)
	}
	if n := saved(); n != 1 {
		t.Errorf("%d questions in the new file, want 1", n)
	}

	// A directory in its place: nothing can be saved there.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which route?"}}})
	r.deliverWaiting(rt0)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r.deliverWaiting(rt0)
	if n := saved(); n != 2 {
		t.Errorf("%d questions saved after the retry, want 2", n)
	}
}

// /clear ends a question whose answer still waits, or is only being sent.
func TestLateAnswerAfterClear(t *testing.T) {
	r, _, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	hold := func() map[string]any {
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
		return map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large"}}
	}
	sidePost(t, h, "late", hold(), 200)
	writeSidePane(t, "sid-2", "clear")
	v := sideOf(t, h)
	if v == nil || len(v.Waiting) != 1 {
		t.Fatalf("after /clear: %+v", v)
	}
	// By the name the page reads: Undo then gives nothing back to the question.
	if m := sideRaw(t, sideGet(t, h, "session?name=a"), "waiting"); m["cleared"] != true {
		t.Errorf("waiting %v", m)
	}
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[0].ID}, 200)
	if v := sideOf(t, h); v != nil {
		t.Errorf("held again: %+v", v)
	}

	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	late := hold()
	writeSidePane(t, "sid-2", "clear")
	if out := sidePost(t, h, "late", late, 409); out["code"] != "moved" || len(ft.log()) != 0 {
		t.Errorf("late: %v, calls %q", out, ft.log())
	}
}

// A waiting answer whose question /clear ended is not typed into the new
// conversation, even when no page has looked since, until you try it again.
func TestWaitingAnswerAfterClear(t *testing.T) {
	for _, viewed := range []bool{true, false} {
		r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
		out := sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large"}}, 200)
		writeSidePane(t, "sid-2", "clear")
		if viewed {
			sideOf(t, h)
		}
		r.sideMove(s, "Idle")
		ft.screens["%1"] = idleScreen("")
		r.deliverWaiting(rt0)
		r.deliverWaiting(rt0)
		if got := ft.log(); len(got) != 0 {
			t.Fatalf("viewed=%v: typed %q", viewed, got)
		}
		const why = "its question ended with /clear; take it back to use the text"
		if v := r.side.view(*s); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Error != why {
			t.Fatalf("viewed=%v: kept %+v, want error %q", viewed, v, why)
		}
		sidePost(t, h, "waiting", map[string]any{"name": "a", "id": sideRaw(t, out, "waiting")["id"], "retry": true}, 200)
		r.deliverWaiting(rt0)
		if got := ft.log(); !reflect.DeepEqual(got, []string{`type %1 Answering your earlier question "Which size?": Large`, "keys %1 Enter"}) {
			t.Errorf("viewed=%v: tried again: calls %q", viewed, got)
		}
		r.sideKept(t, "tried again", *s, 0, 0)
	}
}

// An answer is kept for the dialog it was given in, not for a later one that
// asks the same.
func TestAnswerStaysInItsDialog(t *testing.T) {
	screen := readFixture(t, "dialog_ask_single.txt")
	for _, later := range []bool{false, true} {
		r, _, h, s := sideRemote(t, "Asking", screen)
		sidePost(t, h, "key", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "key": "2", "label": "Green", "question": dialogQuestion(screen)}, 200)
		want := "Green"
		if later {
			r.sideMove(s, "Asking")
			want = ""
		}
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, 200)
		if a := r.side.open(*s); len(a) != 1 || a[0].Questions[0].Answer != want {
			t.Errorf("later=%v: held %+v, want answer %q", later, a, want)
		}
	}
}

// The hook's record is used when it is of the question on the pane, however
// the pane shows it.
func TestDialogAskOf(t *testing.T) {
	const colour = "Which colour do you choose?"
	screen := readFixture(t, "dialog_ask_single.txt")
	for name, c := range map[string]struct {
		screen, recorded string
		options          []string
	}{
		"wrapped by the pane": {strings.Replace(screen, "colour do you", "colour do\nyou", 1), colour, []string{"Recorded"}},
		"control character":   {screen, "Which \x1bcolour do you choose?", []string{"Recorded"}},
		"another question":    {screen, "Which size?", []string{"Red", "Green", "Blue"}},
	} {
		_, _, _, s := sideRemote(t, "Asking", c.screen, askQuestion{Question: c.recorded, Options: []askOption{{Label: "Recorded"}}})
		ask, ok := dialogAskOf(*s, parsePaneDialog(c.screen))
		if !ok || len(ask.Questions) != 1 || ask.Questions[0].Question != colour {
			t.Errorf("%s: %+v, %v", name, ask, ok)
			continue
		}
		var got []string
		for _, o := range ask.Questions[0].Options {
			got = append(got, o.Label)
		}
		if !reflect.DeepEqual(got, c.options) {
			t.Errorf("%s: options %q, want %q", name, got, c.options)
		}
	}
}

// Messages go in in the order written: one that failed holds up the next until
// it is tried again.
func TestWaitingMessagesKeepTheirOrder(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen("someone's draft"))
	first := r.side.wait(*s, "first", nil)
	r.side.wait(*s, "second", nil)
	r.deliverWaiting(rt0)
	ft.screens["%1"] = idleScreen("")
	r.deliverWaiting(rt0)
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) != 0 {
		t.Fatalf("overtaken: %q", got)
	}
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": first, "retry": true}, 200)
	r.deliverWaiting(rt0)
	r.deliverWaiting(rt0)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 first", "keys %1 Enter", "type %1 second", "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
}

// Answering the question a reply repeats leaves the rest of its set open.
func TestAnswerLeavesTheRestOfTheSet(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}, {Question: "Want me to publish it?"}}})
	sideReply(t, r, "Built it. Want me to publish it?")
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "yes", "answer": true}, 200)
	if got := ft.log()[0]; got != `type %1 Answering your question "Want me to publish it?": yes` {
		t.Errorf("answer: %q", got)
	}
	if a := r.side.open(*s); len(a) != 1 || len(a[0].Questions) != 1 || a[0].Questions[0].Question != "Which size?" {
		t.Errorf("left %+v", a)
	}
}

// Each dialog gives a waiting message its tries afresh.
func TestWaitingMessageTriesStartOver(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Idle", "")
	r.side.wait(*s, "hm", nil)
	redrawing := func() {
		ft.screens["%1"] = "  redrawing\n"
		for range 20 {
			r.deliverWaiting(rt0)
		}
	}
	redrawing()
	r.sideMove(s, "Awaiting")
	ft.screens["%1"] = readFixture(t, "dialog_permit_bash.txt")
	r.deliverWaiting(rt0)
	r.sideMove(s, "Idle")
	redrawing()
	if v := r.side.view(*s); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Error != "" || len(ft.log()) != 0 {
		t.Errorf("after the dialog: %+v, calls %q", v, ft.log())
	}
}

// A waiting message is no reason to close a question: it waits that out too,
// and goes in at the prompt.
func TestWaitingMessageBehindAQuestion(t *testing.T) {
	r, ft, _, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single.txt"))
	r.side.wait(*s, "hm", nil)
	r.deliverWaiting(rt0)
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) != 0 {
		t.Fatalf("pressed %q", got)
	}
	if v := r.side.view(*s); v == nil || len(v.Asks) != 0 || len(v.Waiting) != 1 || v.Waiting[0].Error != "" {
		t.Fatalf("kept %+v", v)
	}
	r.sideMove(s, "Idle")
	ft.screens["%1"] = idleScreen("")
	r.deliverWaiting(rt0)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm", "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
}

// A message taken back after the ticker picked it, but before its send, is not
// typed.
func TestWaitingMessageTakenBackInTime(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	id := r.side.wait(*s, "hm", nil)
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": id}, 200)
	r.send(&sideResult{}, t.Context(), remoteSendReq{Name: "a", Text: "hm", waiting: id})
	if got := ft.log(); len(got) != 0 {
		t.Errorf("calls %q", got)
	}
}

// An answer that may not be typed, or is for another moment, presses nothing.
func TestOtherRefused(t *testing.T) {
	screen := readFixture(t, "dialog_v2_ask_single.txt")
	_, ft, h, s := sideRemote(t, "Asking", screen)
	ep := webRemoteEpisode(*s)
	for name, c := range map[string]struct {
		text, episode string
		status        int
		code          string
	}{
		"control character": {"a\x1b[201~b", ep, 400, "control"},
		"blank":             {" \n\t", ep, 400, "empty"},
		"over-long":         {strings.Repeat("x", remoteTextMaxRunes+1), ep, 400, "long"},
		"no episode":        {"x", "", 400, "episode"},
		"stale episode":     {"x", "old", 409, "moved"},
	} {
		out := sidePost(t, h, "other", map[string]any{"name": "a", "episode": c.episode, "question": dialogQuestion(screen), "text": c.text}, c.status)
		if out["code"] != c.code {
			t.Errorf("%s: code %v, want %q", name, out["code"], c.code)
		}
		if got := ft.log(); len(got) != 0 {
			t.Fatalf("%s: calls %q", name, got)
		}
	}
}

// A new message does not overtake one that waits: the question is closed for
// it, and the ticker sends both in order. Failed ones alone hold up no new one.
func TestSideMessageWaitsItsTurn(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single.txt"))
	r.side.wait(*s, "first", nil)
	out := sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "second", "side": true}, 200)
	if got := ft.log(); out["ok"] != true || out["waiting"] != true || !reflect.DeepEqual(got, []string{"keys %1 Escape"}) {
		t.Fatalf("reply %v, calls %q", out, got)
	}
	if first := sideRaw(t, out, "waiting"); first["text"] != "first" {
		t.Errorf("first in the reply: %v", first)
	}
	if v := r.side.view(*s); v == nil || len(v.Waiting) != 2 || v.Waiting[1].Text != "second" || len(v.Asks) != 1 || v.Asks[0].Questions[0].Question != "Which colour do you choose?" {
		t.Fatalf("kept %+v", v)
	}
	ft.calls = nil
	r.deliverWaiting(rt0)
	r.deliverWaiting(rt0)
	want := []string{`type %1 first (Your question "Which colour do you choose?" is still open. I'll answer it separately, so don't assume an answer.)`, "keys %1 Enter", "type %1 second", "keys %1 Enter"}
	if got := ft.log(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}

	r, ft, h, s = sideRemote(t, "Idle", idleScreen("someone's draft"))
	r.side.wait(*s, "first", nil)
	r.deliverWaiting(rt0)
	ft.screens["%1"] = idleScreen("")
	out = sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "second", "side": true}, 200)
	if got := ft.log(); out["waiting"] != nil || !reflect.DeepEqual(got, []string{"type %1 second", "keys %1 Enter"}) {
		t.Errorf("after a failed one: reply %v, calls %q", out, got)
	}
	if v := r.side.view(*s); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Error == "" {
		t.Errorf("the failed one: %+v", v)
	}
}

// One that failed holds up those behind it, and so any new one too.
func TestSideMessageBehindAFailedOne(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen("someone's draft"))
	first := r.side.wait(*s, "first", nil)
	r.deliverWaiting(rt0)
	r.side.wait(*s, "second", nil)
	ft.screens["%1"] = idleScreen("")
	out := sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "third", "side": true}, 200)
	if got := ft.log(); out["waiting"] != true || len(got) != 0 {
		t.Fatalf("reply %v, calls %q", out, got)
	}
	if v := r.side.view(*s); v == nil || len(v.Waiting) != 3 || v.Waiting[0].Error == "" || v.Waiting[1].Error != "" || v.Waiting[2].Text != "third" {
		t.Fatalf("kept %+v", v)
	}
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": first, "retry": true}, 200)
	for range 3 {
		r.deliverWaiting(rt0)
	}
	want := []string{"type %1 first", "keys %1 Enter", "type %1 second", "keys %1 Enter", "type %1 third", "keys %1 Enter"}
	if got := ft.log(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
}

// Another claude under the name sees nothing of what is kept, and looking
// throws none of it away; only something new kept for it does.
func TestKeptForAnotherClaude(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Questions: []heldQuestion{{Question: "Which size?"}}})
	r.side.wait(*s, "old", nil)
	s.Created = 8
	r.sideMove(s, "Idle")
	writeSidePane(t, "sid-2")
	for range 2 {
		if v := sideOf(t, h); v != nil {
			t.Fatalf("shown to another: %+v", v)
		}
	}
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) != 0 {
		t.Fatalf("typed into another: %q", got)
	}
	writeSidePane(t, "sid-1")
	if v := sideOf(t, h); v == nil || len(v.Asks) != 1 || len(v.Waiting) != 1 || v.Waiting[0].Text != "old" {
		t.Fatalf("back with its claude: %+v", v)
	}
	first := *s
	s.Created = 9
	r.sideMove(s, "Idle")
	writeSidePane(t, "sid-2")
	r.side.wait(*s, "new", nil)
	if v := sideOf(t, h); v == nil || len(v.Asks) != 0 || len(v.Waiting) != 1 || v.Waiting[0].Text != "new" {
		t.Errorf("its own: %+v", v)
	}
	writeSidePane(t, "sid-1")
	if v := r.side.view(first); v != nil {
		t.Errorf("not replaced: %+v", v)
	}
}

// A command can't say that a question is open, so the next message still does.
func TestCommandLeavesTheQuestionUntold(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	for _, text := range []string{"/compact", "!git status", "# note", "hm"} {
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": text, "side": true}, 200)
	}
	want := []string{"type %1 /compact", "keys %1 Enter", "type %1 !git status", "keys %1 Enter", "type %1 # note", "keys %1 Enter", `type %1 hm (Your question "Which size?" is still open. I'll answer it separately, so don't assume an answer.)`, "keys %1 Enter"}
	if got := ft.log(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls %q, want %q", got, want)
	}
}

// An image alone can't say that a question is open; one with text does.
func TestImagesBesideAQuestion(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	id, err := saveRemoteImage([]byte(testPNG), "png")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := remoteImageDir()
	paste := "paste %1 " + filepath.Join(dir, id)
	ft.onPaste = func(string) string { return idleScreen("[Image #1] ") }
	for _, c := range []struct {
		text  string
		told  bool
		calls []string
	}{
		{"", false, []string{paste, "keys %1 Enter"}},
		{"what is this?", true, []string{paste, "type %1 what is this?" + sizeOpen, "keys %1 Enter"}},
	} {
		ft.calls, ft.screens["%1"] = nil, idleScreen("")
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": c.text, "images": []string{id}, "side": true}, 200)
		if got := ft.log(); !reflect.DeepEqual(got, c.calls) {
			t.Errorf("%q: calls %q, want %q", c.text, got, c.calls)
		}
		if a := r.side.open(*s); len(a) != 1 || a[0].Told != c.told {
			t.Errorf("%q: held %+v, want told %v", c.text, a, c.told)
		}
	}
}

// sideAnswersHarness is the page's answers area, with its real answerNodes.
func sideAnswersHarness(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM + `
N.prototype.querySelectorAll = function (sel) {
  if (/^\[data-(pick|tick)\]$/.test(sel)) return this.all(n => n.dataset[sel.slice(6, -1)] !== undefined);
  const m = /^(?:\.([\w-]+))?(?:\[data-key(?:="(\w+)")?\])?$/.exec(sel);
  return this.all(n => (!m[1] || n.className.split(' ').includes(m[1])) && (!sel.includes('[') || (n.dataset.key !== undefined && (m[2] === undefined || n.dataset.key === m[2]))));
};
N.prototype.querySelector = function (sel) { return this.querySelectorAll(sel)[0] || null; };
N.prototype.prepend = function (x) { this.insertBefore(x, this.childNodes[0] || null); };
Object.assign(N.prototype, { focus() { document.activeElement = this; }, blur() { document.activeElement = null; }, setSelectionRange(a, b) { this.caret = [a, b]; } });
document.body = el('body');
globalThis.setTimeout = fn => { queueMicrotask(fn); };
const WIDE = { matches: true };
const S = { current: 'a', sessions: [{ name: 'a' }], replies: [], suggestOn: true, detailError: '', detail: null };
const calls = [], sent = [], loaded = [], back = [], errs = [], out = {};
let detailSeq = 0, landed = true, meanwhile = () => {}, answer = () => '', reply = {};
const api = async (path, body) => {
  calls.push([path, body]);
  const code = answer();
  if (code) throw Object.assign(new Error('it says ' + code), { code });
  return { ok: true, ...reply };
};
const doSend = async (name, ep, text, o) => { sent.push([text, o]); meanwhile(); if (landed && o.onSent) await o.onSent(); return landed; };
const sendWithUndo = (name, label, fn) => fn({}), doKey = () => {}, attachLongPress = (b, fn) => { b.press = fn; };
const loadIntoComposer = t => loaded.push(t), giveBack = (name, t, images) => back.push(t + '+image'.repeat(images.length)), sendErr = (name, m) => errs.push(m);
const renderDetail = () => {}, pollDetail = () => {}, pollQueue = () => {}, clearNote = () => {}, handleWriteFailure = () => false;
`
	for _, f := range []string{"termButton", "termNote", "answerNodes", "atPrompt", "liveChips", "markKeyChip", "svNumberChips", "suggestionChip", "offeredQuestion", "dialogFocusQuestion"} {
		src += jsWhole(t, page, f) + "\n"
	}
	return src + sideSource(t, page) + `
const draw = (ds, d, fc) => {
  S.detail = { session: ds, screen: 'x', focus: fc, suggestions: { status: 'ready', items: [] }, ...d };
  freeOthers(ds, S.detail);
  const root = el('div'); root.append(answerNodes(ds, S.detail, fc, false, true)); return root;
};
const asking = { name: 'a', episode: 'e', dialog: true, waiting: true }, idle = { name: 'a', episode: 'e', waiting: true };
const said = { kind: 'message', text: 'hi' };
const others = r => classed(r, 'other').length;
const held = { id: '1', dialog: false, questions: [{ question: 'Ship it?', options: [{ label: 'Yes' }] }] };
`
}

// The answers area offers a box for an answer of your own to a question, in a
// dialog or a reply, and none for an approval.
func TestWebRemoteAnswersOffersOther(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
(async () => {
  const size = own => ({ kind: 'ask', text: 'Which size?', options: [{ n: 1, label: 'Small' }, { n: 2, label: 'Large' }, { n: 3, label: own, free: true }, { n: 4, label: 'Chat about this', free: true }] });
  let r = draw(asking, {}, size('Type something.'));
  out.ask = others(r); out.key = classed(r, 'other')[0].dataset.key;
  classed(r, 'other')[0].onclick();
  r = draw(asking, {}, size('Type something.'));
  classed(r, 'other-input')[0].value = ' both ';
  // Refused, it stays in its box, and says why.
  answer = () => 'moved';
  await classed(r, 'other-go')[0].onclick();
  r = draw(asking, {}, size('Type something.'));
  out.refused = [classed(r, 'other-input').map(n => n.value), classed(r, 'other-go')[0].disabled === true, errs.splice(0), calls.splice(0).length];
  answer = () => '';
  await classed(r, 'other-go')[0].onclick();
  out.posted = calls.splice(0);
  r = draw(asking, {}, size('Type something.'));
  out.after = [others(r), classed(r, 'other-box').length];
  out.multi = others(draw(asking, {}, size('[ ] Type something else')));
  out.permit = others(draw(asking, {}, { kind: 'permit', text: 'Proceed?', options: [{ n: 1, label: 'Yes' }, { n: 2, label: 'No, and tell Claude what to do', free: true }] }));

  r = draw(asking, { side: { asks: [held] } }, { kind: 'permit', text: 'Proceed?', options: [{ n: 1, label: 'Yes' }] });
  out.card = classed(r, 'held').map(c => classed(c, 'held-q').map(q => q.textContent));

  // A reply's question: an Other of its own, unless its card has one.
  r = draw(idle, { side: { asks: [held] }, question: 'Ship it?' }, said);
  out.held = [others(r), others(classed(r, 'held')[0])];
  out.plain = others(draw(idle, {}, said));
  r = draw(idle, { question: 'Ship it?' }, said);
  out.reply = others(r);
  classed(r, 'other')[0].onclick();
  r = draw(idle, { question: 'Ship it?' }, said);
  const box = classed(r, 'other-input')[0];
  box.value = 'not yet';
  // Refused for a draft, it stays; "Replace and send" lands it later.
  landed = false; await classed(r, 'other-go')[0].onclick();
  const [text, opts] = sent.pop();
  out.sent = [text, opts.answer, box.value];
  if (opts.onSent) await opts.onSent();
  out.replaced = [box.value, others(draw(idle, { question: 'Ship it?' }, said))];
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"ask": 1.0, "key": "3", "multi": 1.0, "permit": 0.0, "plain": 0.0, "reply": 1.0,
		"posted":   []any{[]any{"/api/remote/other", map[string]any{"name": "a", "episode": "e", "question": "Which size?", "text": "both"}}},
		"after":    []any{1.0, 0.0},
		"refused":  []any{[]any{" both "}, false, []any{"it says moved"}, 1.0},
		"card":     []any{[]any{"Ship it?"}},
		"held":     []any{1.0, 1.0},
		"sent":     []any{"not yet", true, "not yet"},
		"replaced": []any{"", 1.0},
	})
}

// On a wide screen each answer has a number key of its own, in the order drawn:
// a card's, the suggestions', then the reply's question's.
func TestWebRemoteAnswerKeys(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
const items = [{ label: 'Postgres', text: 'use postgres' }, { label: 'SQLite', text: 'use sqlite' }];
const r = draw(idle, { side: { asks: [held] }, question: 'Which host?', suggestions: { status: 'ready', items } }, said);
out.keys = r.all(n => n.dataset.key !== undefined).map(n => [n.dataset.key, n.textContent]);
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{"keys": []any{
		[]any{"1", "1Yes"}, []any{"2", "2Other…"}, []any{"3", "3Postgresuse postgres"}, []any{"4", "4SQLiteuse sqlite"}, []any{"5", "5Other…"},
	}})
}

// Editing a drafted reply opens the box that answers its question, filled in:
// from the message box it would answer nothing. What was typed there already
// stays, after it, and a second tap adds nothing.
func TestWebRemoteEditAnswer(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
const drafted = 'use postgres';
S.replies = ['go on']; DEC.bar = el('div'); DEC.on = ['a', 'e'];
const tap = (d, fn) => {
  OTHERS.clear(); LATE.clear(); document.activeElement = null;
  fn(draw(idle, { ...d, suggestions: { status: 'ready', items: [{ label: 'Postgres', text: drafted }] } }, said));
  const boxes = [...OTHERS].filter(([, o]) => o.open);
  return [boxes.map(([k, o]) => [JSON.parse(k)[1], o.node.value, document.activeElement === o.node, o.node.caret]), loaded.splice(0)];
};
const edit = () => editAnswer(drafted), pen = r => { DEC.node = r; toggleTick('t:' + drafted); drawTicks(); classed(DEC.bar, 'tick-act').find(b => b.textContent === 'Edit text').onclick(); }, press = r => classed(r, 'fixed')[0].press();
out.prompt = tap({ question: 'Ship it?' }, edit);
out.held = tap({ question: 'Ship it?', side: { asks: [held] } }, edit);
out.other = tap({ question: 'Which host?', side: { asks: [held] } }, edit);
out.none = tap({}, edit);
out.pen = tap({ question: 'Ship it?' }, pen);
out.press = tap({ question: 'Ship it?' }, press);
const over = (what, fn) => r => { const o = otherOf('a', what); o.open = true; o.node.value = 'mine'; fn(r); };
out.penOver = tap({ question: 'Ship it?' }, over('p:Ship it?', pen));
out.pressOver = tap({ question: 'Ship it?' }, over('p:Ship it?', press));
out.heldOver = tap({ question: 'Ship it?', side: { asks: [held] } }, over('h:1Ship it?', edit));
out.twice = tap({ question: 'Ship it?' }, over('p:Ship it?', r => { pen(r); pen(r); }));
console.log(JSON.stringify(out));
`)
	box := func(what, drafted string, typed ...string) []any {
		end := float64(len(drafted))
		return []any{[]any{[]any{what, strings.Join(append([]string{drafted}, typed...), "\n"), true, []any{end, end}}}, []any{}}
	}
	wantHarness(t, got, map[string]any{
		"prompt": box("p:Ship it?", "use postgres"),
		"held":   box("h:1Ship it?", "use postgres"),
		"other":  box("p:Which host?", "use postgres"),
		"none":   []any{[]any{}, []any{"use postgres"}},
		"pen":    box("p:Ship it?", "use postgres"),
		"press":  box("p:Ship it?", "go on"),

		"penOver":   box("p:Ship it?", "use postgres", "mine"),
		"pressOver": box("p:Ship it?", "go on", "mine"),
		"heldOver":  box("h:1Ship it?", "use postgres", "mine"),
		"twice":     box("p:Ship it?", "use postgres", "mine"),
	})
}

// Several drafted answers are ticked and sent as one message, with a note after
// them; a choice of a dialog takes its note as the answer in words, or, for an
// approval, behind the key press.
func TestWebRemoteTicks(t *testing.T) {
	src := sideAnswersHarness(t)
	// The send waits, as in the page, until it is let go or taken back.
	src = strings.Replace(src, "const sendWithUndo = (name, label, fn) => fn({}), doKey = () => {},", `let held1 = null;
const sendWithUndo = (name, label, fn, text, pick, ticks, undone) => { held1 = { label, text, pick, go: () => fn({}), undone }; };
const doKey = async (...a) => { calls.push(['key', a[2], a[6]]); if (!landed) a[7](); return landed; },`, 1)
	src = strings.Replace(src, "const renderDetail = () => {},", "let redraw = () => {};\nconst renderDetail = () => redraw(),", 1)
	got := runPageHarness(t, src+`
let turn = 't1';
DEC.bar = el('div');
const items = [{ label: 'Tests', text: 'add tests' }, { label: 'Docs', text: 'fix the docs\nand README' }, { label: 'Done', text: '/done' }, { label: 'Shell', text: '!ls' }];
const show = (ds, d, fc, q) => {
  DEC.on = ['a', ds.episode]; DEC.for = JSON.stringify(['a', ds.episode, turn, !!ds.dialog, q || '']); DEC.can = new Map();
  DEC.node = draw(ds, { ...d, session: { ...ds, turn } }, fc); drawTicks();
};
const plain = () => (redraw = () => show(idle, { suggestions: { status: 'ready', items } }, said))();
const pick = id => DEC.node.all(n => n.dataset.pick === id)[0], bar = () => DEC.bar.all(n => n.tag === 'button').map(b => b.textContent);
const press = t => DEC.bar.all(n => n.tag === 'button' && n.textContent.startsWith(t))[0].onclick();
const boxes = () => DEC.node.all(n => n.dataset.tick !== undefined).map(n => n.attrs ? n.textContent : n.textContent).join('');
const box = id => DEC.node.all(n => n.dataset.tick === id)[0].onclick();
const A = 't:add tests', B = 't:fix the docs\nand README';
(async () => {
  // A click alone sends at once, as before.
  plain(); pick(A).onclick(); out.plain = [held1.text, held1.pick, bar()]; held1 = null;
  // Once one is ticked, clicks tick. Order is that on show, not of the taps.
  box(B); plain(); pick(A).onclick(); plain();
  out.two = [ticked(), boxes(), bar(), held1];
  press('Add a note'); plain(); noteOf().node.value = ' then push '; out.noted = bar();
  press('Send 2'); plain();
  out.sending = [held1.text, held1.pick, held1.label, bar(), noteOf().node.readOnly];
  toggleTick(A); out.locked = ticked().length;
  // Taken back, or refused: all of it is still there.
  held1.undone(); plain(); out.undone = [ticked().length, noteOf().node.value, noteOf().open, noteOf().node.readOnly];
  landed = false; press('Send 2'); await held1.go(); plain(); out.refused = [ticked().length, noteOf().open];
  landed = true; press('Send 2'); await held1.go(); plain();
  out.sent = [sent.splice(0).map(([t, o]) => [t, o.turn, o.answer]).pop(), ticked().length, noteOf().open, bar()];
  // A redraft takes a ticked one away: it isn't sent, and is back if it is.
  box(A); box(B); show(idle, { suggestions: { status: 'ready', items: items.slice(1) } }, said); out.redraft = [ticked(), bar()[0]]; plain(); out.returned = ticked().length;
  // A command goes alone, with the note on its line. Nothing follows a shell line.
  box('t:/done'); out.command = ticked(); press('Add a note'); noteOf().node.value = 'keep\nthe branch'; press('Send'); out.commandText = held1.text; held1.undone();
  clearTicks(); plain(); out.cleared = [ticked().length, noteOf().open, clearTicks()];
  box('t:!ls'); plain(); out.shell = bar(); clearTicks();
  // A note open when the pick changes to one isn't sent with it, and isn't lost.
  box(A); openNote(); noteOf().node.value = 'then push'; pick('t:!ls').onclick(); out.shellNote = [ticked(), bar()];
  press('Send'); out.shellText = held1.text; await held1.go(); sent.length = 0; out.shellKept = noteOf().node.value; shutOther(noteOf()); plain();
  // Nor when it was given back to the message box on the way: it stays there.
  const wasUngive = ungive; let took = 0; ungive = o => { took++; wasUngive(o); };
  box('t:!ls'); noteOf(true).gave = 'then push'; press('Send'); await held1.go(); sent.length = 0; out.shellGiven = took; ungive = wasUngive; plain();
  // While a click ticks, the cards say so to a screen reader.
  const said1 = () => [pick(A), pick(B)].map(b => (b.attrs || {})['aria-pressed'] ?? '-').join();
  const quiet = said1(); box(A); out.pressed = [quiet, said1()]; clearTicks(); out.pressed.push(said1());
  // The next turn's answers start clean, and the old ones are dropped.
  box(A); turn = 't2'; plain(); out.nextTurn = [ticked().length, TICKS.size];
  turn = 't1';
  // An approval: one choice, and its note behind the key.
  const permit = { kind: 'permit', text: 'Run it?', options: [{ n: 1, label: 'Yes' }, { n: 2, label: 'No' }] };
  const perm = () => (redraw = () => show(asking, {}, permit, 'Run it?'))();
  perm(); toggleTick('k:1'); toggleTick('k:2'); perm(); out.oneKey = [ticked(), bar()];
  press('Add a note'); noteOf().node.value = 'use staging';
  // No answer from the lobby: it may have gone, and the note must say so later.
  landed = false; press('Send'); await held1.go(); out.unsure = [noteOf().unsure, noteOf().node.value]; landed = true; calls.length = 0;
  press('Send'); await held1.go(); out.key = calls.splice(0);
  // The voice conductor's approval takes no note, which would wait; its question does.
  const voiced = fc => { show({ ...asking, voice: true }, {}, fc, 'Run it?'); return [classed(DEC.node, 'sugg-edit').length, DEC.can.size]; };
  out.voicePermit = voiced(permit); pick('k:1').onclick(); out.voicePress = held1.pick;
  out.voiceAsk = voiced({ kind: 'ask', text: 'Which?', options: [{ n: 1, label: 'Postgres' }, { n: 2, label: 'Type something.', free: true }] });
  // A question: the choice and the note are the answer in words.
  const ask = { kind: 'ask', text: 'Which?', options: [{ n: 1, label: 'Postgres' }, { n: 2, label: 'Type something.', free: true }] };
  (redraw = () => show(asking, {}, ask, 'Which?'))(); toggleTick('k:1'); openNote(); noteOf().node.value = 'v16'; press('Send'); await held1.go();
  out.ask = calls.splice(0).filter(c => c[0].endsWith('other')).map(c => [c[1].question, c[1].text]);
  // One that takes several answers has no pencil, and ticks nothing of its own.
  show(asking, {}, { kind: 'ask', text: 'Which?', options: [{ n: 1, label: '[ ] Ham' }, { n: 2, label: '[ ] Type something', free: true }] }, 'Which?');
  out.multi = [classed(DEC.node, 'sugg-edit').length, DEC.can.size];
  console.log(JSON.stringify(out));
})();
`)
	const both = "Do all of these:\n1. add tests\n2. fix the docs\n   and README\n\nthen push"
	a, b := "t:add tests", "t:fix the docs\nand README"
	all := []any{"Send 2", "Add a note", "Edit text", "Clear"}
	wantHarness(t, got, map[string]any{
		"plain":   []any{"add tests", a, []any{}},
		"two":     []any{[]any{a, b}, "☑☑☐☐", all, nil},
		"noted":   []any{"Send 2 with note", "Edit text", "Clear"},
		"sending": []any{both, []any{a, b}, "Tests + Docs", []any{"Sending…"}, true}, "locked": 2.0,
		"undone": []any{2.0, " then push ", true, false}, "refused": []any{2.0, true},
		"sent":    []any{[]any{both, "t1", true}, 0.0, false, []any{}},
		"redraft": []any{[]any{b}, "Send"}, "returned": 2.0,
		"command": []any{"t:/done"}, "commandText": "/done keep the branch",
		"cleared": []any{0.0, false, false}, "shell": []any{"Send", "Edit text", "Clear"},
		"shellNote": []any{[]any{"t:!ls"}, []any{"Send", "Edit text", "Clear"}}, "shellText": "!ls", "shellKept": "then push", "shellGiven": 0.0,
		"pressed": []any{"-,-", "true,false", "-,-"}, "unsure": []any{true, "use staging"},
		"nextTurn":    []any{0.0, 0.0},
		"oneKey":      []any{[]any{"k:2"}, []any{"Send", "Add a note", "Clear"}},
		"key":         []any{[]any{"key", "2", "use staging"}},
		"ask":         []any{[]any{"Which?", "Postgres. v16"}},
		"multi":       []any{0.0, 0.0},
		"voicePermit": []any{0.0, 0.0}, "voicePress": "k:1", "voiceAsk": []any{1.0, 1.0},
	})
}

// A note sent with a choice in a dialog follows it: nothing is typed while a
// prompt is open, and nothing is pressed when the note can't go.
func TestRemoteKeyNote(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	body := func(key, note string) map[string]any {
		return map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "key": key, "note": note}
	}
	for _, c := range []struct {
		key, note string
		want      int
	}{{"Enter", "hm", 400}, {"1", strings.Repeat("x", 1<<20), 0}, {"1", " \n ", 0}} {
		rec := remoteDo(t, h, "POST", "/api/remote/key", testRemoteToken, body(c.key, c.note))
		if rec.Code < 400 || c.want != 0 && rec.Code != c.want {
			t.Errorf("%s with a %d byte note: %d, want it refused", c.key, len(c.note), rec.Code)
		}
	}
	if got := ft.log(); len(got) != 0 {
		t.Fatalf("a refused note pressed %q", got)
	}
	out := sidePost(t, h, "key", body("1", "use staging"), 200)
	if out["waiting"] != true || out["side"] == nil {
		t.Errorf("answer %v, want the note waiting", out)
	}
	r.deliverWaiting(rt0) // the next prompt is up
	if got := ft.log(); !reflect.DeepEqual(got, []string{"keys %1 1"}) {
		t.Fatalf("calls %q, want only the press", got)
	}
	ft.set(func(f *fakeRemoteTmux) { f.screens["%1"] = idleScreen("") })
	r.deliverWaiting(rt0)
	if got := ft.log(); len(got) < 2 || !strings.HasPrefix(got[1], "type %1 use staging") {
		t.Fatalf("calls %q, want the note typed after it", got)
	}
}

// Nothing waits for the voice conductor: words typed later could count as a
// yes to something it proposed in between. What would wait is refused with
// nothing pressed, and the choice alone still goes.
func TestNothingWaitsForTheConductor(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	s.VoiceConductor = true
	r.sideMove(s, "Awaiting")
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
	refused := func(what, path string, body map[string]any) {
		t.Helper()
		body["name"] = "a"
		out := sidePost(t, h, path, body, 409)
		// "dialog" would have the page offer to press Esc, which refuses an approval.
		if msg, _ := out["message"].(string); out["code"] != "moved" || !strings.Contains(msg, "othing was") {
			t.Errorf("%s: %v", what, out)
		}
		if got := ft.log(); len(got) != 0 {
			t.Fatalf("%s: calls %q", what, got)
		}
		r.sideKept(t, what, *s, 1, 0)
	}
	ep := webRemoteEpisode(*s)
	refused("a message", "send", map[string]any{"episode": ep, "text": "yes, go on", "side": true})
	refused("a message that may press Esc", "send", map[string]any{"episode": ep, "text": "yes, go on", "side": true, "escape": true})
	refused("a late answer", "late", map[string]any{"id": r.side.open(*s)[0].ID, "answers": []string{"Large"}})
	refused("a note", "key", map[string]any{"episode": ep, "key": "1", "note": "yes, go on"})
	sidePost(t, h, "key", map[string]any{"name": "a", "episode": ep, "key": "1"}, 200)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"keys %1 1"}) {
		t.Errorf("the choice alone: %q", got)
	}
}

// One already waiting for the conductor, kept by an older lobby, is not typed
// or tried again. It can be taken back, and holds up nothing.
func TestOldWaitingMessageForTheConductor(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	s.VoiceConductor = true
	r.sideMove(s, "Idle")
	id := r.side.wait(*s, "yes, go on", nil)
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, 200)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 hm", "keys %1 Enter"}) {
		t.Fatalf("a new message: %q", got)
	}
	for range 2 {
		r.deliverWaiting(rt0)
		if v := sideOf(t, h); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Error == "" {
			t.Fatalf("side %+v", v)
		}
		if out := sidePost(t, h, "waiting", map[string]any{"name": "a", "id": id, "retry": true}, 409); out["code"] != "moved" {
			t.Errorf("tried again: %v", out)
		}
	}
	if got := ft.log(); len(got) != 2 {
		t.Errorf("typed: %q", got)
	}
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": id}, 200)
	if v := sideOf(t, h); v != nil {
		t.Errorf("left %+v", v)
	}
}

// A choice with a note on a pane whose dialog has gone presses nothing.
func TestRemoteKeyNoteNoDialog(t *testing.T) {
	_, ft, h, s := sideRemote(t, "Awaiting", idleScreen(""))
	rec := remoteDo(t, h, "POST", "/api/remote/key", testRemoteToken, map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "key": "1", "note": "x"})
	if rec.Code != http.StatusConflict || len(ft.log()) != 0 {
		t.Fatalf("got %d %s, calls %q", rec.Code, rec.Body, ft.log())
	}
}

// What was typed for a question is in the box of its card once it is held,
// wherever it was typed: under the reply, in the dialog, or on the card of the
// set it was in before. A set still held keeps its own, and text already sent,
// waiting for a dialog, is no answer to a later asking.
func TestWebRemoteTypedMovesToTheCard(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
const Q = 'Which size do you want?';
const ask = (id, answer) => ({ id, dialog: true, questions: [{ question: Q, options: [{ label: 'Small' }], answer }] });
const cards = (...asks) => draw(idle, { side: { asks } }, said);
// type opens the Other… box of what first draws, and types in it.
const type = first => {
  OTHERS.clear(); LATE.clear();
  classed(first(), 'other')[0].onclick();
  classed(first(), 'other-input')[0].value = 'both';
};
// boxes is what is in the box of each card, and how many boxes elsewhere are
// open or have text.
const boxes = r => {
  const on = classed(r, 'other-input');
  return [classed(r, 'held').map(c => classed(c, 'other-input').map(n => n.value)), [...OTHERS.values()].filter(o => !on.includes(o.node) && (o.open || o.node.value)).length];
};
const move = (first, ...asks) => { type(first); return boxes(cards(...asks)); };
const inReply = () => draw(idle, { question: Q }, said);
// The dialog's question is as the pane wraps it.
const dialog = () => draw(asking, {}, { kind: 'ask', text: 'Which size do\n  you want?', options: [{ n: 1, label: 'Small' }, { n: 2, label: 'Type something.', free: true }] });
const card = () => cards(ask('0'));
(async () => {
  out.reply = move(inReply, ask('1'));
  const old = otherOf('a', 'p:' + Q); out.old = [old.open, old.node.value];
  out.dialog = move(dialog, ask('1'));
  out.newId = move(card, ask('1'));
  out.overKept = move(inReply, ask('1', 'huge'));
  out.stillHeld = move(card, ask('0'), ask('1'));
  type(card);
  meanwhile = () => { S.detail.side = { waiting: [{ id: 'w', ask: ask('0') }] }; };
  await classed(card(), 'other-go')[0].onclick();
  out.waits = boxes(cards(ask('1')));
  console.log(JSON.stringify(out));
})();
`)
	moved := []any{[]any{[]any{"both"}}, 0.0}
	wantHarness(t, got, map[string]any{
		"reply": moved, "old": []any{false, ""}, "dialog": moved, "newId": moved, "overKept": moved,
		"stillHeld": []any{[]any{[]any{"both"}, []any{}}, 0.0},
		"waits":     []any{[]any{[]any{}}, 1.0},
	})
}

// An answer that lands while another session is on screen, and is then taken
// back, is on its card again.
func TestWebRemoteAnswerBackOnItsCard(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
(async () => {
  const card = answer => draw(idle, { side: { asks: [{ ...held, questions: [{ ...held.questions[0], answer }] }] } }, said);
  classed(card(), 'other')[0].onclick();
  const r = card();
  classed(r, 'other-input')[0].value = 'not yet';
  meanwhile = () => { S.current = 'b'; S.detail = { session: { name: 'b' } }; };
  await classed(r, 'other-go')[0].onclick();
  out.sent = sent.map(x => x[1].answers);
  S.current = 'a';
  out.back = classed(card('not yet'), 'other-input').map(n => n.value);
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{"sent": []any{[]any{"not yet"}}, "back": []any{"not yet"}})
}

// Undo gives the text back once, unless the message was sent. When it can't
// tell it asks again, and if it still can't, gives the text back and says so: it
// may be nowhere else. An answer's goes back to its question instead, unless it
// can't tell, the session is gone, /clear has ended the question, or it was
// asked again.
func TestWebRemoteUndoWaiting(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
// undo answers the page's tries with codes in turn, the last for good.
let id = 0;
const undo = async (codes, ask, cleared) => {
  const mine = 'w' + ++id;
  answer = () => codes.length > 1 ? codes.shift() : codes[0];
  await waitingRows('a', { waiting: [{ id: mine, text: 'hi', ask, cleared }] })[0].acts[0][1]();
  const tries = calls.splice(0);
  return { tries: tries.length, same: tries.every(([p, b]) => p === '/api/remote/waiting' && b.id === mine && !b.retry), back: back.splice(0), errs: errs.splice(0) };
};
(async () => {
  const brief = u => [u.tries, u.same, u.back, u.errs.length > 0];
  out.ok = brief(await undo(['']));
  out.moved = brief(await undo(['moved']));
  out.second = brief(await undo(['unconfirmed', '']));
  // Not there after a lost reply: sent, or taken back by the try nobody heard.
  const lost = await undo(['unconfirmed', 'moved']);
  out.lostThenMoved = brief(lost); out.lostSays = /confirm/i.test(lost.errs.at(-1));
  out.answerLostThenMoved = brief(await undo(['unconfirmed', 'moved'], held));
  out.answerMoved = brief(await undo(['moved'], held));
  out.answerGone = brief(await undo(['gone'], held));
  const never = await undo(['unconfirmed']);
  out.never = brief(never); out.says = /confirm/i.test(never.errs.at(-1));
  out.answer = brief(await undo(['unconfirmed'], held));
  out.reopened = brief(await undo([''], held));
  out.cleared = brief(await undo([''], held, true));
  out.gone = brief(await undo(['gone']));
  out.signedout = brief(await undo(['signedout']));
  out.lostThenOut = brief(await undo(['unconfirmed', 'signedout']));
  answer = () => '';
  const tap = waitingRows('a', { waiting: [{ id: 'twice', text: 'hi' }] })[0].acts[0][1];
  await Promise.all([tap(), tap()]);
  out.twice = [calls.splice(0).length, back.splice(0)];
  await tap(); out.later = back.splice(0);
  // Its question was asked again: the lobby hands the answer over, and the page says where it is.
  reply = { back: 'Large' };
  await waitingRows('a', { waiting: [{ id: 'again', text: 'hi', ask: held }] })[0].acts[0][1]();
  out.returned = [back.splice(0), /message box/.test(errs.at(-1))];
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"ok":            []any{1.0, true, []any{"hi"}, false},
		"moved":         []any{1.0, true, []any{}, true},
		"second":        []any{2.0, true, []any{"hi"}, false},
		"lostThenMoved": []any{2.0, true, []any{"hi"}, true}, "lostSays": true,
		"answerLostThenMoved": []any{2.0, true, []any{"hi"}, true},
		"answerMoved":         []any{1.0, true, []any{}, true},
		"answerGone":          []any{1.0, true, []any{"hi"}, true},
		"never":               []any{3.0, true, []any{"hi"}, true}, "says": true,
		"answer":      []any{3.0, true, []any{"hi"}, true},
		"reopened":    []any{1.0, true, []any{}, false},
		"cleared":     []any{1.0, true, []any{"hi"}, false},
		"gone":        []any{1.0, true, []any{"hi"}, true},
		"signedout":   []any{1.0, true, []any{}, true},
		"lostThenOut": []any{2.0, true, []any{"hi"}, true},
		"twice":       []any{1.0, []any{"hi"}}, "later": []any{},
		"returned": []any{[]any{"Large"}, true},
	})
}

// What is sent, taken back, answered or dropped is gone from the file too: a
// new lobby would send or show it again. Nothing else is kept here, as saving
// that would save the removal with it.
func TestRemovedIsNotKept(t *testing.T) {
	hold := func(r *webRemote, s *swSession) string {
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
		r.sideKept(t, "held", *s, 1, 0)
		return r.side.open(*s)[0].ID
	}
	wait := func(r *webRemote, s *swSession) string {
		id := r.side.wait(*s, "hm", nil)
		r.sideKept(t, "waiting", *s, 0, 1)
		return id
	}
	for name, c := range map[string]struct {
		remove func(r *webRemote, h http.Handler, s *swSession)
		calls  int
	}{
		"delivered": {func(r *webRemote, _ http.Handler, s *swSession) {
			wait(r, s)
			r.deliverWaiting(rt0)
		}, 2},
		"taken back": {func(r *webRemote, h http.Handler, s *swSession) {
			sidePost(t, h, "waiting", map[string]any{"name": "a", "id": wait(r, s)}, 200)
		}, 0},
		"answered": {func(r *webRemote, h http.Handler, s *swSession) {
			sidePost(t, h, "late", map[string]any{"name": "a", "id": hold(r, s), "answers": []string{"Large"}}, 200)
		}, 2},
		"dropped": {func(r *webRemote, h http.Handler, s *swSession) {
			sidePost(t, h, "late", map[string]any{"name": "a", "id": hold(r, s), "drop": true}, 200)
		}, 0},
	} {
		r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
		c.remove(r, h, s)
		r.sideKept(t, name, *s, 0, 0)
		r.side = remoteSide{path: r.side.path}
		r.deliverWaiting(rt0)
		if got := ft.log(); len(got) != c.calls {
			t.Errorf("%s: %d calls %q, want %d", name, len(got), got, c.calls)
		}
	}
}

// A message with an image can't wait, as only text is kept, and an answer need
// not, as it is for what is asked now: both go in ahead of a message that
// waits. So does a quick reply to a reply that asks nothing, which names no
// question.
func TestSentAheadOfAWaitingMessage(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	id, err := saveRemoteImage([]byte(testPNG), "png")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := remoteImageDir()
	for name, c := range map[string]struct {
		reply string
		body  map[string]any
		calls []string
	}{
		"image": {"Done.", map[string]any{"text": "what is this?", "images": []string{id}, "side": true},
			[]string{"paste %1 " + filepath.Join(dir, id), "type %1 what is this?", "keys %1 Enter"}},
		"answer": {"Built it. Want me to publish it?", map[string]any{"text": "yes", "answer": true},
			[]string{`type %1 Answering your question "Want me to publish it?": yes`, "keys %1 Enter"}},
		"unnamed": {"Done.", map[string]any{"text": "go on", "answer": true},
			[]string{"type %1 go on", "keys %1 Enter"}},
	} {
		r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
		ft.onPaste = func(string) string { return idleScreen("[Image #1] ") }
		sideReply(t, r, c.reply)
		r.side.wait(*s, "first", nil)
		c.body["name"], c.body["episode"] = "a", webRemoteEpisode(*s)
		out := sidePost(t, h, "send", c.body, 200)
		if got := ft.log(); out["waiting"] != nil || !reflect.DeepEqual(got, c.calls) {
			t.Errorf("%s: reply %v, calls %q, want %q", name, out, got, c.calls)
		}
		if v := r.side.view(*s); v == nil || len(v.Waiting) != 1 || v.Waiting[0].Text != "first" || v.Waiting[0].Error != "" {
			t.Errorf("%s: kept %+v", name, v)
		}
	}
}

// Someone typing in the dialog's own row has replaced its label: another
// answer must not land in the middle of theirs.
func TestOtherWhileSomeoneTypes(t *testing.T) {
	for fixture, free := range map[string]string{"dialog_v2_ask_single.txt": "3.", "dialog_v2_ask_multi.txt": "4."} {
		screen := readFixture(t, fixture)
		typing := moveMarker(strings.Replace(screen, "Type something else", "one of ea", 1), "1.", free)
		if strings.Contains(typing, "Type something") || !strings.Contains(typing, "❯ "+free) {
			t.Fatalf("%s: nobody is typing in\n%s", fixture, typing)
		}
		_, ft, h, s := sideRemote(t, "Asking", typing)
		out := sidePost(t, h, "other", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "question": dialogQuestion(screen), "text": "2 of each"}, 409)
		if got := ft.log(); out["code"] != "moved" || len(got) != 0 {
			t.Errorf("%s: reply %v, calls %q", fixture, out, got)
		}
	}
}

// Sessions still at an approval don't hold up another's message. There are
// many, as the order they are tried in is random.
func TestWaitingMessageOfAnotherSession(t *testing.T) {
	r, ft, _, idle := sideRemote(t, "Idle", idleScreen(""))
	fleet := []swSession{*idle}
	for _, n := range []string{"2", "3", "4", "5", "6", "7", "8", "9"} {
		fleet = append(fleet, swSession{Name: "s" + n, State: "Awaiting", Since: rt0, ClaudePane: "%" + n, Created: 7})
		ft.screens["%"+n] = readFixture(t, "dialog_permit_bash.txt")
	}
	r.fleet.publish(swSnapshot{Sessions: fleet}, RateLimits{}, false, nil, rt0)
	for _, s := range fleet {
		r.side.wait(s, "for "+s.Name, nil)
	}
	r.deliverWaiting(rt0)
	if got := ft.log(); !reflect.DeepEqual(got, []string{"type %1 for a", "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
	r.sideKept(t, "idle", *idle, 0, 0)
	for _, s := range fleet[1:] {
		r.sideKept(t, s.Name, s, 0, 1)
	}
}

// A late answer taken back after one question of its set was asked and held
// again: that one is not there twice, its answer is handed to the page, and the
// older ones come first.
func TestLateAnswerTakenBackInPart(t *testing.T) {
	r, _, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}, {Question: "Which crust?"}, {Question: "Which sauce?"}}})
	r.side.m["a"].Asks[0].At -= 1000 // not in the same millisecond as the next
	out := sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large", "Thin", "Red"}}, 200)
	r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which crust?"}}})
	out = sidePost(t, h, "waiting", map[string]any{"name": "a", "id": sideRaw(t, out, "waiting")["id"]}, 200)
	if want := `Answering your earlier question "Which crust?": Thin`; out["back"] != want {
		t.Errorf("back %v, want %q", out["back"], want)
	}
	var got []string
	for _, a := range r.side.open(*s) {
		for _, q := range a.Questions {
			got = append(got, q.Question+" "+q.Answer)
		}
	}
	if want := []string{"Which size? Large", "Which sauce? Red", "Which crust? "}; !reflect.DeepEqual(got, want) {
		t.Errorf("held %q, want %q", got, want)
	}
	r.sideKept(t, "taken back", *s, 2, 0)
}

// An answer taken back whose question can't have it any more is handed to the
// page, however often it asks, even once the session is gone: it is kept nowhere
// else.
func TestTakenBackAnswerIsNotLost(t *testing.T) {
	const text = `Answering your earlier question "Which size?": Large`
	size := func() heldAsk { return heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}} }
	for name, c := range map[string]struct {
		meanwhile func(t *testing.T, r *webRemote, s *swSession)
		back      any
		held      int
	}{
		"nothing":    {func(*testing.T, *webRemote, *swSession) {}, nil, 1},
		"held again": {func(_ *testing.T, r *webRemote, s *swSession) { r.side.hold(*s, "sid-1", size()) }, text, 1},
		"in a reply": {func(t *testing.T, r *webRemote, _ *swSession) { sideReply(t, r, "Which size?") }, text, 0},
		"cleared":    {func(t *testing.T, _ *webRemote, _ *swSession) { writeSidePane(t, "sid-2", "clear") }, text, 0},
	} {
		r, _, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
		r.side.hold(*s, "sid-1", size())
		out := sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large"}}, 200)
		c.meanwhile(t, r, s)
		for _, gone := range []bool{false, false, true} {
			if gone {
				r.fleet.publish(swSnapshot{Sessions: []swSession{{Name: "b"}}}, RateLimits{}, false, nil, rt0)
			}
			if got := sidePost(t, h, "waiting", map[string]any{"name": "a", "id": sideRaw(t, out, "waiting")["id"]}, 200); got["back"] != c.back {
				t.Errorf("%s, gone=%v: back %v, want %v", name, gone, got["back"], c.back)
			}
		}
		if asks := r.side.open(*s); len(asks) != c.held || c.back == nil && asks[0].Questions[0].Answer != "Large" {
			t.Errorf("%s: held %+v", name, asks)
		}
	}
}

// The same words at the end of a later reply are a new question.
func TestSameReplyAsksAgain(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	path := writeTranscriptLines(t, userLine("go"), assistantLine("Shall I continue?"))
	r.convo = newConvoStore(func(string) (string, bool) { return path, true })
	answer := func() {
		t.Helper()
		ft.calls = nil
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "yes", "answer": true}, 200)
		if got := ft.log()[0]; got != `type %1 Answering your question "Shall I continue?": yes` {
			t.Errorf("answer: %q", got)
		}
		r.sideMove(s, "Idle")
	}
	answer()
	appendTranscript(t, path, userLine("yes")+"\n")
	if v := sideGet(t, h, "session?name=a"); v["question"] != nil {
		t.Errorf("answered, still offered: %v", v["question"])
	}
	appendTranscript(t, path, assistantLine("Shall I continue?")+"\n")
	if v := sideGet(t, h, "session?name=a"); v["question"] != "Shall I continue?" {
		t.Errorf("asked again: %v", v["question"])
	}
	answer()
}

// Answering one of two open questions doesn't hold up a message in the same
// busy spell, but a second quick reply is still refused.
func TestMessageAfterOneOfTwoAnswers(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Working", idleScreen(""))
	for _, q := range []string{"Which route?", "Which size?"} {
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: q}}})
	}
	send := func(as string, status int) {
		t.Helper()
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", as: true}, status)
	}
	late := func() {
		t.Helper()
		sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"North"}}, 200)
	}
	late()
	send("side", 200)
	send("side", 200)
	ft.calls = nil
	old := sidePost(t, h, "send", map[string]any{"name": "a", "episode": "old", "text": "hm", "side": true}, 409)
	if old["code"] != "moved" || len(ft.log()) != 0 || len(r.side.open(*s)) != 1 {
		t.Errorf("an old episode: %v, calls %q, held %+v", old, ft.log(), r.side.open(*s))
	}
	send("answer", 409)
	late()
	send("side", 409) // nothing is open now: one follow-up a spell
	if got := ft.log(); len(got) != 2 {
		t.Errorf("calls %q", got)
	}
}

// Another claude id in the pane's record is not /clear unless it says so: a
// `claude -p` run by the session writes its own there until the next prompt.
// What is held and what waits stay, before and after the first id is back.
func TestKeptThroughANestedClaude(t *testing.T) {
	for _, source := range []string{"", "startup", "resume", "compact", "clear"} {
		r, ft, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
		for _, q := range []string{"Which size?", "Which route?"} {
			r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: q}}})
		}
		sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large"}}, 200)
		asks, cleared := 1, source == "clear"
		if cleared {
			asks = 0
		}
		writeSidePane(t, "sid-2", source)
		for _, id := range []string{"sid-2", "sid-1"} {
			if id == "sid-1" {
				writeSidePane(t, id) // its next prompt, which has no source
			}
			r.deliverWaiting(rt0)
			v := sideOf(t, h)
			if v == nil || len(v.Asks) != asks || len(v.Waiting) != 1 || v.Waiting[0].Cleared != cleared {
				t.Fatalf("source %q, then %s: %+v, want %d questions and cleared %v", source, id, v, asks, cleared)
			}
			r.sideKept(t, source+", then "+id, *s, asks, 1)
		}
		r.sideMove(s, "Idle")
		ft.screens["%1"] = idleScreen("")
		r.deliverWaiting(rt0)
		want := []string{`type %1 Answering your earlier question "Which size?": Large`, "keys %1 Enter"}
		if cleared {
			want = nil
		}
		if got := ft.log(); len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("source %q: calls %q, want %q", source, got, want)
		}
	}
}

// The ticker sees a /clear by itself: a nested claude may write over its
// record before any page looks.
func TestClearSeenByTheTicker(t *testing.T) {
	for _, answered := range []bool{false, true} {
		r, _, h, s := sideRemote(t, "Awaiting", readFixture(t, "dialog_permit_bash.txt"))
		r.side.hold(*s, "sid-1", heldAsk{Dialog: true, Questions: []heldQuestion{{Question: "Which size?"}}})
		waiting := 0
		if answered {
			sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s)[0].ID, "answers": []string{"Large"}}, 200)
			waiting = 1
		}
		writeSidePane(t, "sid-2", "clear")
		r.deliverWaiting(rt0)
		writeSidePane(t, "sid-3", "startup")
		r.sideKept(t, "after /clear", *s, 0, waiting)
		if v := sideOf(t, h); answered && (v == nil || !v.Waiting[0].Cleared) || !answered && v != nil {
			t.Errorf("answered=%v: %+v", answered, v)
		}
	}
}

// A dialog can ask what the reply before it ended with. Closed for a message,
// its question is held, not taken for one asked again; a later reply that ends
// with it does ask again.
func TestDialogRepeatsItsReply(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single.txt"))
	path := writeTranscriptLines(t, userLine("go"), assistantLine("Two are left. Which colour do you choose?"))
	r.convo = newConvoStore(func(string) (string, bool) { return path, true })
	send := func(text string) {
		t.Helper()
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": text, "side": true}, 200)
	}
	send("hm")
	r.sideMove(s, "Idle")
	if v := sideOf(t, h); v == nil || len(v.Asks) != 1 || !v.Asks[0].Dialog || v.Asks[0].Questions[0].Question != "Which colour do you choose?" {
		t.Fatalf("held %+v", v)
	}
	ft.calls = nil
	send("thanks") // nor is it held a second time, as the reply's
	if got := ft.log(); got[0] != "type %1 thanks" || len(r.side.open(*s)) != 1 {
		t.Errorf("calls %q, held %+v", got, r.side.open(*s))
	}
	appendTranscript(t, path, assistantLine("Noted. Which colour do you choose?")+"\n")
	if v := sideOf(t, h); v != nil {
		t.Errorf("asked again: %+v", v)
	}
}

// A reply's question held by a message is still held, and known to be, when a
// new lobby reads the same file and the same transcript.
func TestReplyQuestionOutlivesTheLobby(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Idle", idleScreen(""))
	path := writeTranscriptLines(t, userLine("go"), assistantLine("Built it. Want me to publish it?"))
	store := func() *convoStore { return newConvoStore(func(string) (string, bool) { return path, true }) }
	r.convo = store()
	send := func(text string) {
		t.Helper()
		sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": text, "side": true}, 200)
		r.sideMove(s, "Idle")
	}
	send("which host?")
	id := r.side.open(*s)[0].ID
	r.side, r.convo, ft.calls = remoteSide{path: r.side.path}, store(), nil
	if v := sideOf(t, h); v == nil || len(v.Asks) != 1 || v.Asks[0].ID != id || !v.Asks[0].Told {
		t.Fatalf("held %+v", v)
	}
	send("thanks")
	if got := ft.log(); got[0] != "type %1 thanks" || len(r.side.open(*s)) != 1 {
		t.Errorf("calls %q, held %+v", got, r.side.open(*s))
	}
}

// Typing that fails once Esc has set the question aside told the session
// nothing: the next message still says that it is open.
func TestTypingFailsAfterTheQuestionIsSetAside(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single.txt"))
	send := func(status int) map[string]any {
		t.Helper()
		return sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, status)
	}
	ft.failType = true
	if out := send(502); out["code"] != "partial" || !reflect.DeepEqual(ft.log(), []string{"keys %1 Escape"}) {
		t.Errorf("reply %v, calls %q", out, ft.log())
	}
	if a := r.side.open(*s); len(a) != 1 || a[0].Told {
		t.Fatalf("held %+v", a)
	}
	ft.failType, ft.calls = false, nil
	send(200)
	if got := ft.log(); !reflect.DeepEqual(got, []string{`type %1 hm (Your question "Which colour do you choose?" is still open. I'll answer it separately, so don't assume an answer.)`, "keys %1 Enter"}) {
		t.Errorf("calls %q", got)
	}
	if a := r.side.open(*s); len(a) != 1 || !a[0].Told {
		t.Errorf("held %+v", a)
	}
}

// An answer half typed when its question goes is put in the message box, once,
// with a note. It stays where it is while its question is there, may be there
// (what can't be read proves nothing), or has a card that takes the box, and
// while it is being sent.
func TestWebRemoteTypedAnswerIsNotLost(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
const Q = 'Which size?', opt = { n: 1, label: 'Small' }, own = { n: 2, label: 'Type something.', free: true };
const fc = text => ({ kind: 'ask', text, options: [opt, own] });
const ask = id => ({ id, dialog: true, questions: [{ question: Q, options: [{ label: 'Small' }] }] });
const inReply = () => draw(idle, { question: Q }, said), dialog = () => draw(asking, {}, fc(Q)), card = () => draw(idle, { side: { asks: [ask('0')] } }, said);
const none = () => draw(idle, {}, said);
const type = first => {
  OTHERS.clear(); LATE.clear(); S.current = 'a';
  classed(first(), 'other')[0].onclick();
  classed(first(), 'other-input')[0].value = ' both ';
};
// left is the open boxes' text, then what went to the message box, and the notes.
const left = () => [[...OTHERS.values()].filter(o => o.open).map(o => o.node.value), back.splice(0), errs.splice(0)];
// after types an answer in first, and draws then twice: it moves only once.
const after = (first, then) => { type(first); then(); then(); return left(); };
(async () => {
  out.moved = {
    reply: after(inReply, none),
    otherReply: after(inReply, () => draw(idle, { question: 'Which host?' }, said)),
    dialog: after(dialog, none),
    otherDialog: after(dialog, () => draw(asking, {}, fc('Which host?'))),
    card: after(card, none),
    otherCard: after(card, () => draw(idle, { side: { asks: [{ id: '1', dialog: true, questions: [{ question: 'Which host?' }] }] } }, said)),
  };
  out.stays = {
    reply: after(inReply, inReply), dialog: after(dialog, dialog), card: after(card, card),
    transcriptUnread: after(inReply, () => draw(idle, { conversation_error: 'can’t read the conversation' }, said)),
    screenUnread: after(dialog, () => draw(asking, { screen: '', screen_error: 'x' }, undefined)),
    dialogUnread: after(dialog, () => draw(asking, {}, { kind: 'dialog', text: 'x', block: 'x' })),
    replyToCard: after(inReply, () => draw(idle, { side: { asks: [ask('1')] } }, said)),
    dialogToCard: after(dialog, () => draw(idle, { side: { asks: [ask('1')] } }, said)),
    cardToCard: after(card, () => draw(idle, { side: { asks: [ask('1')] } }, said)),
    otherSession: after(inReply, () => { S.current = 'b'; draw({ ...idle, name: 'b' }, {}, said); }),
    asleep: after(card, () => draw({ ...idle, sleeping: true }, {}, said)),
    justWoken: after(card, () => draw(idle, { session: { name: 'a', sleeping: true } }, said)),
  };
  // Waiting for a dialog it stays put; taken back, it is typed text again.
  const side = { waiting: [{ id: 'w', ask: ask('0') }] };
  type(card);
  meanwhile = () => { S.detail.side = side; };
  await classed(card(), 'other-go')[0].onclick();
  none(); out.waits = left();
  await waitingRows('a', side)[0].acts[0][1]();
  draw(idle, { side }, said); card(); out.takenBack = left();
  none(); out.thenGone = left();
  type(inReply); classed(inReply(), 'other-input')[0].value = '  '; none(); out.blank = left().slice(1);
  type(inReply); classed(inReply(), 'other-no')[0].onclick(); none(); out.closed = left().slice(1);
  // On its way it stays; refused, it moves at the next look.
  type(inReply); landed = false;
  let during;
  meanwhile = () => { none(); during = left(); };
  await classed(inReply(), 'other-go')[0].onclick();
  none(); out.sending = [during, left()];
  type(inReply); landed = true; await classed(inReply(), 'other-go')[0].onclick(); none(); out.landed = [during, left()];
  console.log(JSON.stringify(out));
})();
`)
	each := func(v any, names ...string) map[string]any {
		all := map[string]any{}
		for _, n := range names {
			all[n] = v
		}
		return all
	}
	none := []any{}
	moved := []any{none, []any{"both"}, []any{"That question has gone, so your answer is in the message box."}}
	stays := []any{[]any{" both "}, none, none}
	wantHarness(t, got, map[string]any{
		"moved": each(moved, "reply", "otherReply", "dialog", "otherDialog", "card", "otherCard"),
		"stays": each(stays, "reply", "dialog", "card", "transcriptUnread", "screenUnread", "dialogUnread",
			"replyToCard", "dialogToCard", "cardToCard", "otherSession", "asleep", "justWoken"),
		"waits": stays, "takenBack": stays, "thenGone": moved,
		"blank": []any{none, none}, "closed": []any{none, none},
		"sending": []any{stays, moved}, "landed": []any{stays, []any{none, none, none}},
	})
}

// An answer that may have landed says so when its question goes, from whichever
// box, after "Replace and send" too. One sent again, and refused, does not.
func TestWebRemoteUnconfirmedAnswer(t *testing.T) {
	src := strings.Replace(sideAnswersHarness(t), "const doSend =", "const stubSend =", 1) +
		pageSlice(t, string(webRemoteHTML), "async function doSend(", "// After \"Dismiss and send\"")
	got := runPageHarness(t, src+`
let sheet;
const pendSend = () => null, pendGo = pendSend, pendSettle = () => {}, confirmSheet = (a, b, c, fn) => { sheet = fn; };
const firsts = {
  reply: () => draw(idle, { question: 'Ship it?' }, said), card: () => draw(idle, { side: { asks: [held] } }, said),
  dialog: () => draw(asking, {}, { kind: 'ask', text: 'Ship it?', options: [{ n: 1, label: 'Yes' }, { n: 2, label: 'Type something.', free: true }] }),
};
const gone = () => { errs.splice(0); draw(idle, {}, said); return [back.splice(0), errs.splice(0)]; };
(async () => {
  for (const [name, first] of Object.entries(firsts)) {
    const go = async code => { answer = () => code; await classed(first(), 'other-go')[0].onclick(); };
    const type = () => { classed(first(), 'other')[0].onclick(); classed(first(), 'other-input')[0].value = 'not yet'; };
    type(); await go('unconfirmed'); out[name] = [gone()];
    type(); await go('unconfirmed'); await go('moved'); out[name].push(gone());
    if (name === 'dialog') continue;
    type(); await go('draft'); answer = () => 'unconfirmed'; await sheet(); out[name].push(gone());
  }
  // A choice was sent, not what is typed beside it.
  classed(firsts.card(), 'other')[0].onclick(); classed(firsts.card(), 'other-input')[0].value = 'not yet';
  answer = () => 'unconfirmed'; await classed(firsts.card(), 'opt')[0].onclick(); out.choice = gone();
  console.log(JSON.stringify(out));
})();
`)
	unsure := []any{[]any{"not yet"}, []any{"Couldn’t confirm that your answer reached a. It is in the message box; check the conversation before sending it again."}}
	sure := []any{[]any{"not yet"}, []any{"That question has gone, so your answer is in the message box."}}
	wantHarness(t, got, map[string]any{"reply": []any{unsure, sure, unsure}, "card": []any{unsure, sure, unsure}, "dialog": []any{unsure, sure}, "choice": sure})
}

// A session that ended takes the answers being typed to it along, quoted in a
// toast, as its name may be reused. One that only lost its head pane keeps them.
func TestWebRemoteEndedSessionsAnswers(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+jsWhole(t, string(webRemoteHTML), "pruneDrafts")+jsWhole(t, string(webRemoteHTML), "unsentOther")+`
const toasts = [], toast = m => toasts.push(m), byName = n => S.sessions.find(s => s.name === n), dropImages = () => {}, $ = () => ({ value: '' });
Object.assign(S, { current: null, drafts: new Map(), images: new Map(), headless: ['a'] });
const put = (name, what, text, open, sent) => { const o = otherOf(name, what); o.open = open; o.node.value = text; o.sent = sent; };
put('a', 'p:Ship it?', 'not yet', true);
put('a', 'd:Which size?', 'already sent', true, 'already sent');
put('a', 'h:1Which host?', 'given up', false);
put('b', 'p:Ship it?', 'its own', true);
S.sessions = [{ name: 'b' }];
pruneDrafts(); out.headless = [toasts.length, OTHERS.size];
S.headless = []; pruneDrafts(); pruneDrafts();
out.toasts = [toasts.length, ...['a ended', 'not yet', 'already sent', 'given up'].map(t => toasts.join().includes(t))];
out.left = [...OTHERS.values()].map(o => [o.name, o.node.value]);
S.sessions.push({ name: 'a' }); S.current = 'a';
const again = () => draw(idle, { question: 'Ship it?' }, said);
let r = again(); out.closed = [others(r), classed(r, 'other-box').length];
classed(r, 'other')[0].onclick(); out.empty = classed(again(), 'other-input').map(n => n.value);
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"headless": []any{0.0, 4.0},
		"toasts":   []any{1.0, true, true, false, false},
		"left":     []any{[]any{"b", "its own"}},
		"closed":   []any{1.0, 0.0}, "empty": []any{""},
	})
}

// In a set each question gets one answer, the last one given: typing drops a
// choice, and so does opening the box again on what was typed before it. The
// last answer typed is enough to send them.
func TestWebRemoteOneAnswerEach(t *testing.T) {
	got := runPageHarness(t, sideAnswersHarness(t)+`
N.prototype.addEventListener = function (ev, fn) { (this.heard = this.heard || {})[ev] = fn; };
const opts = (...ls) => ls.map(label => ({ label }));
const two = { id: '2', dialog: true, questions: [{ question: 'Size?', options: opts('Small', 'Large') }, { question: 'Shape?', options: opts('Round') }] };
const card = () => draw(idle, { side: { asks: [two] } }, said);
const choose = l => card().all(n => n.tag === 'button' && n.textContent.endsWith(l))[0].onclick();
const open = () => classed(card(), 'other')[0].onclick(); // the first one closed: Size?'s
const type = (r, v) => { const n = classed(r, 'other-input')[0]; n.value = v; n.heard.input(); };
const chosen = () => classed(card(), 'chosen').map(b => b.lastChild.textContent);
const send = async () => { await classed(card(), 'held-go')[0].onclick(); return sent.splice(0).map(x => x[1].answers); };
(async () => {
  choose('Small'); choose('Round'); open(); out.opened = chosen();
  type(card(), 'huge'); out.typed = chosen(); out.typedSent = await send();
  open(); type(card(), 'huge'); choose('Small'); out.over = chosen();
  open(); out.reopened = chosen();
  choose('Round'); out.reopenedSent = await send();
  choose('Round'); open();
  const r = card(), go = classed(r, 'held-go')[0];
  out.ready = [go.disabled]; type(r, 'h'); out.ready.push(go.disabled); type(r, ' '); out.ready.push(go.disabled);
  console.log(JSON.stringify(out));
})();
`)
	both := []any{[]any{"huge", "Round"}}
	wantHarness(t, got, map[string]any{
		"opened": []any{"Small", "Round"}, "typed": []any{"Round"}, "typedSent": both,
		"over": []any{"Small"}, "reopened": []any{}, "reopenedSent": both,
		"ready": []any{true, false, true},
	})
}

// Over a phone's keyboard one line says what is open, in a reply or held; a
// tap puts the keyboard away. A wide screen has none.
func TestWebRemoteQuestionLine(t *testing.T) {
	page := string(webRemoteHTML)
	src := sideAnswersHarness(t)
	for _, f := range []string{"convoStale", "askNodes", "renderDecision"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+jsBlock(t, page, "const DEC = {")+`
const CV = { cv: WebConvo.create('a'), view: { view: 'chat' } }, markPick = () => {};
let blurred = 0;
const $ = id => ({ blur() { if (id === 'input') blurred++; } });
const lines = d => {
  S.detail = { session: idle, screen: 'x', focus: said, suggestions: { status: 'ready', items: [] }, ...d };
  return classed(renderDecision(idle, S.detail).node, 'q-line');
};
const look = d => lines(d).map(n => n.textContent);
const size = { id: '2', dialog: true, questions: [{ question: 'Which size?' }, { question: 'Which shape?' }] };
for (const wide of [false, true]) {
  WIDE.matches = wide;
  out[wide ? 'wide' : 'phone'] = [look({ question: 'Ship it?' }), look({ side: { asks: [held] } }), look({ question: 'Ship it?', side: { asks: [size] } }), look({})];
}
WIDE.matches = false;
lines({ question: 'Ship it?' })[0].onclick(); out.blurred = blurred;
// The real redraw is what saves an answer whose question has gone.
Object.assign(otherOf('a', 'p:Ship it?'), { open: true }).node.value = 'not yet';
look({ question: 'Ship it?' }); out.kept = back.slice(); look({}); look({}); out.saved = back;
console.log(JSON.stringify(out));
`)
	none := []any{}
	wantHarness(t, got, map[string]any{
		"phone":   []any{[]any{"Still open: Ship it?"}, []any{"Still open: Ship it?"}, []any{"Still open: Which size? Which shape?"}, none},
		"wide":    []any{none, none, none, none},
		"blurred": 1.0,
		"kept":    none, "saved": []any{"not yet"},
	})
}
