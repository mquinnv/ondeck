package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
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

func writeSidePane(t *testing.T, sid string) {
	t.Helper()
	blob, _ := json.Marshal(map[string]string{"session_id": sid})
	os.MkdirAll(paneMapDir(), 0o700)
	if err := os.WriteFile(filepath.Join(paneMapDir(), "1.json"), blob, 0o600); err != nil {
		t.Fatal(err)
	}
	if id := remoteClaudeID("%1"); id != sid {
		t.Fatalf("pane's session = %q, want %q", id, sid)
	}
}

func (r *webRemote) sideMove(s *swSession, state string) {
	s.State, s.Since = state, s.Since.Add(time.Minute)
	r.fleet.publish(swSnapshot{Sessions: []swSession{*s}}, RateLimits{}, false, nil, rt0)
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

var sideTwo = []askQuestion{
	{Question: "Which size do you want?", Options: []askOption{{Label: "Small"}, {Label: "Large"}}},
	{Question: "Which shape do you want?", Options: []askOption{{Label: "Round"}, {Label: "Square"}}},
}

// A message beside a two-question ask closes the dialog, says both are open
// once, keeps them with the answer already given, and the late answer names
// each.
func TestSideMessageKeepsTheAsk(t *testing.T) {
	r, ft, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_two_questions.txt"), sideTwo...)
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
	if v == nil || v.Ask == nil || len(v.Ask.Questions) != 2 || v.Ask.Questions[0].Answer != "Large" || !v.Ask.Dialog {
		t.Fatalf("held %+v", v)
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
	if ask := r2.open(*s); ask == nil || ask.ID != v.Ask.ID || !ask.Told {
		t.Errorf("reloaded %+v", ask)
	}
	sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Ask.ID, "answers": []string{"Large", ""}}, 400)
	sidePost(t, h, "late", map[string]any{"name": "a", "id": "other", "answers": []string{"Large", "Round"}}, 409)
	ft.calls = nil
	sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Ask.ID, "answers": []string{"Large", "Round"}}, 200)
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
		if ask := r.side.open(*s); ask == nil || mine != (ask.Questions[0].Answer == "extra large") {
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
		sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[0].ID}, 200)
		sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[0].ID}, 409)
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
	writeSidePane(t, "sid-2")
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
	if out := sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Ask.ID, "answers": []string{"Large"}}, 200); out["waiting"] != true || len(ft.log()) != 0 {
		t.Fatalf("late over a dialog: %v, %q", out, ft.log())
	}
	v = sideOf(t, h)
	if v.Ask != nil || len(v.Waiting) != 1 {
		t.Fatalf("side %+v", v)
	}
	sidePost(t, h, "waiting", map[string]any{"name": "a", "id": v.Waiting[0].ID}, 200)
	if v = sideOf(t, h); v == nil || v.Ask == nil {
		t.Errorf("taken back: %+v", v)
	}
	sidePost(t, h, "late", map[string]any{"name": "a", "id": v.Ask.ID, "drop": true}, 200)
	if v = sideOf(t, h); v != nil {
		t.Errorf("dropped: %+v", v)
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
	if got := send("yes", "answer"); got != `Answering your question "Want me to publish it?": yes` {
		t.Errorf("answer: %q", got)
	}
	if got := send("/compact", "answer"); got != "/compact" {
		t.Errorf("command answer: %q", got)
	}
	if got := send("/compact", "side"); got != "/compact" || r.side.open(*s) != nil {
		t.Errorf("command: %q", got)
	}
	if got := send("which host?", "side"); !strings.HasPrefix(got, `which host? (Your question "Want me to publish it?" is still open.`) {
		t.Errorf("side: %q", got)
	}
	ask := r.side.open(*s)
	if ask == nil || ask.Dialog || !ask.Told {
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
}

// Other is typed in the dialog's own row, which a multi-select needs the
// marker walked to and its Submit row confirmed.
func TestOtherAnswersInTheDialog(t *testing.T) {
	single := readFixture(t, "dialog_v2_ask_single.txt")
	multi := readFixture(t, "dialog_v2_ask_multi.txt")
	move := func(screen, from, to string) string {
		return strings.Replace(strings.Replace(screen, "❯ "+from, "  "+from, 1), "  "+to, "❯ "+to, 1)
	}
	for name, c := range map[string]struct {
		screen, row, submit string
		want                []string
	}{
		"single": {single, "Type something", "", []string{"keys %1 ", "type %1 2 of each", "keys %1 Enter"}},
		"multi":  {multi, "[ ] Type something", "Submit", []string{"keys %1 Down", "type %1 2 of each", "keys %1 Down", "keys %1 Enter"}},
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
				ft.screens["%1"] = move(ft.screens["%1"], "1.", numbered(free.N))
			case k == "Down" && at < free.N:
				ft.screens["%1"] = move(ft.screens["%1"], numbered(at), numbered(at+1))
				at++
			case k == "Down":
				ft.screens["%1"] = strings.Replace(move(ft.screens["%1"], numbered(at), "zzz"), "       Submit", "  ❯    Submit", 1)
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

// A capture with its colours is read like a plain one.
func TestSideMessageReadsColours(t *testing.T) {
	r, _, h, s := sideRemote(t, "Asking", readFixture(t, "dialog_ask_single_ansi.txt"))
	sidePost(t, h, "send", map[string]any{"name": "a", "episode": webRemoteEpisode(*s), "text": "hm", "side": true}, 200)
	ask := r.side.open(*s)
	if ask == nil || ask.Questions[0].Question != "Which colour do you choose?" || len(ask.Questions[0].Options) != 3 || ask.Questions[0].Options[1] != (heldOption{Label: "Green", Desc: "Choose green"}) {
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
	sidePost(t, h, "late", map[string]any{"name": "a", "id": r.side.open(*s).ID, "answers": []string{"Large"}}, 200)
	r.side.wait(*s, "later", nil)
	r.deliverWaiting(rt0)
	got := ft.log()
	if len(got) != 6 || !strings.HasPrefix(got[0], "type %1 hm (Your") || got[2] != `type %1 Answering your earlier question "Which size do you want?": Large` || got[4] != "type %1 later" {
		t.Errorf("calls %q", got)
	}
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
Object.assign(N.prototype, { focus() {}, blur() {}, setSelectionRange() {} });
const doSend = async (name, ep, text, o) => { calls.push([o.late, o.answers]); return true; };
const sendWithUndo = (name, label, fn) => fn({});
const api = async (path, body) => { calls.push([path.split('/').pop(), body]); };
const giveBack = (name, text) => calls.push(['back', text]);
const renderDetail = () => {}, pollDetail = () => {}, pollQueue = () => {}, clearNote = () => {}, sendErr = () => {}, handleWriteFailure = () => false;
const pendNow = p => p, pendDrop = p => { p.dropped = true; };
`+pageSlice(t, page, "// OTHERS is the", "\n// liveChips builds")+`
const ds = { name: 'a', episode: 'e' };
const draw = (side, dialog) => { S.detail = { session: { name: 'a' }, side }; const d = el('div'); d.append(sideNodes({ ...ds, dialog }, side, false)); return d; };
const btn = (d, t) => d.all(n => n.tag === 'button' && n.textContent.includes(t))[0];
const keys = d => d.all(n => n.dataset.key).map(n => n.dataset.key).join('');
(async () => {
  const opt = l => ({ label: l });
  const one = { id: '1', dialog: true, questions: [{ question: 'Size?', options: [opt('Small'), { label: 'Go', text: 'Go on then' }] }] };
  let d = draw({ ask: one });
  out.keys = keys(d); out.underDialog = keys(draw({ ask: one }, true)); out.holds = sideHolds();
  btn(d, 'Go').onclick(); out.one = calls.splice(0);
  btn(d, 'Other').onclick(); d = draw({ ask: one });
  out.openKeys = keys(d);
  const mine = otherOf('a', 'h:1Size?'); mine.node.value = ' both '; await mine.go(); out.other = calls.splice(0); out.closed = [mine.open, mine.node.value];
  btn(d, '✕').onclick(); out.drop = calls.splice(0);

  const two = { id: '2', dialog: true, questions: [{ question: 'Size?', answer: 'extra large', options: [opt('Small')] }, { question: 'Shapes?', multi: true, options: [opt('Round'), opt('Square')] }] };
  d = draw({ ask: two }); out.notYet = btn(d, 'Send answers').disabled;
  btn(d, 'Round').onclick(); d = draw({ ask: two }); btn(d, 'Square').onclick(); d = draw({ ask: two });
  out.ready = btn(d, 'Send answers').disabled;
  await btn(d, 'Send answers').onclick(); out.two = calls.splice(0);
  btn(d, 'Small').onclick(); d = draw({ ask: two });
  await btn(d, 'Send answers').onclick(); out.changed = calls.splice(0);

  const rows = waitingRows('a', { waiting: [{ id: 'w', text: 'hi' }, { id: 'x', text: 'late', error: 'no', ask: one }] });
  out.rows = rows.map(r => [r.lab, r.acts.map(a => a[0])]);
  await rows[0].acts[0][1](); await rows[1].acts[1][1](); out.undo = calls.splice(0).map(c => c[1].id || c[1]);
  const p = { images: 1 }, q = { images: 0 };
  sideCame('a', { text: 'x (note)', side: { ask: one } }, p); sideCame('a', { waiting: true }, q);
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
		"changed": []any{[]any{"2", other("Small", "Round, Square")}},
		"rows":    []any{[]any{"Sends after you answer this", []any{"Undo"}}, []any{"Not sent: no", []any{"Try again", "Take back"}}},
		"undo":    []any{"w", "hi", "x"},
		"pend":    []any{"[image] x (note)", "x (note)", true},
		"free":    false,
	})
}
