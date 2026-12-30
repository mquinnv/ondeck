package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testPNG = "\x89PNG\r\n\x1a\n rest"

func postImage(t *testing.T, h http.Handler, auth, ctype, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/remote/image", strings.NewReader(body))
	req.RemoteAddr, req.Host = "127.0.0.1:5555", "localhost:7474"
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	req.Header.Set("Content-Type", ctype)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRemoteImageUpload(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	_, _, h := newTestRemote(t, testFleet(idleSession()), nil)
	bearer := "Bearer " + testRemoteToken
	for _, tc := range []struct {
		what, auth, ctype, body string
		code                    int
	}{
		{"no sign-in", "", "image/png", testPNG, http.StatusUnauthorized},
		{"a form post", bearer, "text/plain", testPNG, http.StatusUnsupportedMediaType},
		{"not an image inside", bearer, "image/png", "<html><script>", http.StatusUnsupportedMediaType},
		{"an SVG", bearer, "image/svg+xml", "<svg xmlns='http://www.w3.org/2000/svg'/>", http.StatusUnsupportedMediaType},
		{"empty", bearer, "image/png", "", http.StatusUnsupportedMediaType},
		{"too big", bearer, "image/png", testPNG + strings.Repeat("x", remoteImageMaxBytes), http.StatusRequestEntityTooLarge},
	} {
		if rec := postImage(t, h, tc.auth, tc.ctype, tc.body); rec.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", tc.what, rec.Code, rec.Body, tc.code)
		}
	}
	dir, _ := remoteImageDir()
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("refused uploads were kept: %v", left)
	}
	rec := postImage(t, h, bearer, "image/png", testPNG)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), dir) {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 1 || !remoteImageID.MatchString(files[0].Name()) {
		t.Fatalf("stored %v", files)
	}
	info, _ := files[0].Info()
	dinfo, _ := os.Stat(dir)
	if info.Mode().Perm() != 0o600 || dinfo.Mode().Perm() != 0o700 {
		t.Errorf("modes %v in %v, want private", info.Mode(), dinfo.Mode())
	}
}

func TestSweepRemoteImages(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	id, err := saveRemoteImage([]byte(testPNG), "png")
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := remoteImageDir()
	other := filepath.Join(dir, "mine.png")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-remoteImageKeep - time.Hour)
	if err := os.Chtimes(other, old, old); err != nil {
		t.Fatal(err)
	}
	sweepRemoteImages(time.Now())
	if _, err := os.Stat(filepath.Join(dir, id)); err != nil {
		t.Errorf("a new image was swept: %v", err)
	}
	sweepRemoteImages(time.Now().Add(remoteImageKeep + time.Minute))
	if _, err := os.Stat(filepath.Join(dir, id)); !os.IsNotExist(err) {
		t.Errorf("an old image is still there: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a file the lobby did not store was swept: %v", err)
	}
}

func TestRemoteSendImages(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir, _ := remoteImageDir()
	one, err := saveRemoteImage([]byte(testPNG), "png")
	if err != nil {
		t.Fatal(err)
	}
	two, _ := saveRemoteImage([]byte(testPNG), "png")
	p1, p2 := filepath.Join(dir, one), filepath.Join(dir, two)
	boxed := func(text string) string { return strings.Replace(idleScreen(""), "❯", "❯ "+text, 1) }
	attaches := func() func(string) string {
		box := ""
		return func(string) string {
			box += "[Image #" + string(rune('6'+strings.Count(box, "#"))) + "] "
			return boxed(box)
		}
	}
	codex, asking := idleSession(), idleSession()
	codex.Codex, asking.State = true, "Asking"
	for _, tc := range []struct {
		what    string
		s       swSession
		ids     []string
		text    string
		onPaste func(string) string
		code    int
		calls   []string
	}{
		{"two and text", idleSession(), []string{one, two}, "what is this", attaches(), 200,
			[]string{"paste %1 " + p1, "paste %1 " + p2, "type %1 what is this", "keys %1 Enter"}},
		{"no text", idleSession(), []string{one}, "", attaches(), 200, []string{"paste %1 " + p1, "keys %1 Enter"}},
		{"path left as text", idleSession(), []string{one, two}, "x", boxed, http.StatusBadGateway, []string{"paste %1 " + p1, "keys %1 C-u"}},
		{"gone", idleSession(), []string{strings.Repeat("0", 32) + ".png"}, "x", nil, http.StatusConflict, nil},
		{"a path", idleSession(), []string{"../../secret.png"}, "x", nil, http.StatusConflict, nil},
		{"too many", idleSession(), []string{one, one, one, one, one, one}, "x", nil, http.StatusConflict, nil},
		{"codex", codex, []string{one}, "x", nil, http.StatusConflict, nil},
		{"a question open", asking, []string{one}, "x", nil, http.StatusConflict, nil},
		{"nothing", idleSession(), nil, " ", nil, http.StatusBadRequest, nil},
	} {
		_, ft, h := newTestRemote(t, testFleet(tc.s), nil)
		ft.screens["%1"], ft.onPaste = idleScreen(""), tc.onPaste
		rec := remoteDo(t, h, "POST", "/api/remote/send", testRemoteToken,
			remoteSendReq{Name: "a", Episode: webRemoteEpisode(tc.s), Text: tc.text, Images: tc.ids, Escape: tc.s.State == "Asking"})
		if rec.Code != tc.code {
			t.Errorf("%s: %d %s, want %d", tc.what, rec.Code, rec.Body, tc.code)
		}
		if got := ft.log(); !(len(got) == 0 && len(tc.calls) == 0) && !reflect.DeepEqual(got, tc.calls) {
			t.Errorf("%s: calls %q, want %q", tc.what, got, tc.calls)
		}
	}
	// Marks a narrow pane wrapped, and marks above the box.
	rule := strings.Repeat("─", 12)
	if n, ok := attachedImages("[Image #1]\n" + rule + "\n❯ [Image #2] [Im\n  age #3]\n" + rule + "\n"); n != 2 || !ok {
		t.Errorf("wrapped marks: %d %v", n, ok)
	}
}

// An upload slower than the server's own timeouts still arrives, and is
// answered.
func TestRemoteImageUploadOutlastsServerTimeouts(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	_, _, h := newTestRemote(t, testFleet(idleSession()), nil)
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	srv.Start()
	defer srv.Close()
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte(testPNG))
		time.Sleep(500 * time.Millisecond)
		_, _ = pw.Write([]byte("tail"))
		pw.Close()
	}()
	req, _ := http.NewRequest("POST", srv.URL+"/api/remote/image", pr)
	req.Header.Set("Authorization", "Bearer "+testRemoteToken)
	req.Header.Set("Content-Type", "image/png")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(res.Body)
		t.Errorf("slow upload: %d %s", res.StatusCode, b)
	}
}

// sendingSource is the page's real sending code, with the composer, the
// line above it and the conversation's list of sends, over an API the test
// answers.
func sendingSource(t *testing.T) string {
	page := string(webRemoteHTML)
	src := fakeDOM + `
document.body = el('body');
const ids = {}, $ = id => ids[id] = ids[id] || el('div');
const input = $('input'); input.value = '';
const toasts = [], sent = [], flags = [], answered = [], toast = m => toasts.push(m), setComposerHeight = () => {}, autosize = () => {}, renderDetail = () => {}, afterAnswer = n => answered.push(n), pollQueue = () => {}, pollDetail = () => {}, handleWriteFailure = () => false;
let sheet = null, says = []; const confirmSheet = (a, b, c, go) => { says = [a, b, c]; sheet = go; };
const sessions = { a: { name: 'a', episode: 'e', pane: true, waiting: true }, b: { name: 'b', episode: 'f', pane: true }, cx: { name: 'cx', codex: true, pane: true }, q: { name: 'q', dialog: true, pane: true } };
const byName = n => sessions[n];
const S = { current: 'a', images: new Map(), drafts: new Map(), sending: false, outgoing: '' };
const DEC = { node: null, on: ['a'], for: 'q1' };
const CV = { cv: { name: 'a', id: '' }, view: { view: 'chat' }, pending: [], keys: 0 };
let ups = [], posts = [];
const calls = []; // every call as [path, body]
const api = (path, b, t, ctl) => new Promise((ok, no) => {
  calls.push([path, b]);
  if (path === '/api/remote/late' || path === '/api/remote/other') { posts.push({ ok, no }); return; }
  if (path.startsWith('/api/remote/session?')) { ok({ session: { episode: 'e2' } }); return; }
  if (path === '/api/remote/send') { sent.push([b.name, b.text, b.images || []]); flags.push([b.side, b.answer].map(Boolean)); posts.push({ ok, no }); return; }
  ups.push({ ok, no }); ctl.signal.addEventListener('abort', () => no({ code: 'unconfirmed' }));
});
globalThis.FileReader = class { readAsDataURL() { this.result = 'data:x'; this.onload(); } };
const png = (size, type) => ({ name: 'f', type: type || 'image/png', size: size || 9 });
const tick = () => new Promise(r => setTimeout(r, 0));
const err = (code, message) => Object.assign(new Error(message), { code });
const line = () => $('note').classList.contains('hidden') ? '' : $('note').childNodes[0].textContent;
const press = () => $('note').childNodes[1].onclick();
const shown = () => CV.pending.map(p => [p.shown, p.state]);
`
	for _, l := range []string{"IMAGE_TYPES", "IMAGE_MAX", "pendingSend", "queueTimer", "NOTE", "PICK", "PICK_GONE_MS"} {
		src += jsLine(t, page, l) + "\n"
	}
	for _, f := range []string{"imagesOf", "outgoing", "composerDraft", "noImages", "addImages", "startImage", "dropImages", "renderThumbs", "takeInput", "giveBack",
		"note", "sendErr", "clearNote", "renderNote", "pendAt", "pendSend", "pendNow", "pendGo", "pendDrop", "pendSettle", "drawSends", "sendWithUndo", "tickBox", "setPick", "pickDone", "markPick", "sideCame"} {
		src += jsWhole(t, page, f) + "\n"
	}
	return src + jsFunction(t, page, "sendTyped") + "\n" + pageSlice(t, page, "async function doSend(", "// After \"Dismiss and send\"") + "\nconst pageError = e => { throw e; };\n"
}

// The composer's images: checked, uploaded, kept with their session, and sent
// only once all are up.
func TestWebRemoteComposerImages(t *testing.T) {
	got := runPageHarness(t, sendingSource(t)+`
(async () => {
  const out = {};
  addImages([png(), png(0, 'image/svg+xml'), png(11 * 1024 * 1024)]);
  out.checked = [imagesOf('a').length, line(), composerDraft()];
  const first = sendTyped(); await tick();
  out.waits = [sent.length, imagesOf('a').length, CV.pending.map(p => [p.state, p.label, p.pics.length]), composerDraft()];
  ups[0].ok({ id: 'one' }); await tick(); posts[0].ok({}); await first;
  out.sent = sent.slice(); out.after = [imagesOf('a').length, composerDraft()];
  // Leaving doesn't stop one on its way, nor send it elsewhere.
  addImages([png()]); const second = sendTyped(); S.current = 'b'; ups[1].ok({ id: 'two' }); await tick(); posts[1].ok({}); await second;
  out.left = [sent[1], imagesOf('b').length];
  // A failed upload stops the send, and all of it is back.
  addImages([png()]); input.value = 'look'; const third = sendTyped(); out.gone = input.value; ups[2].no(err('image', 'no')); await third;
  out.failed = [sent.length, imagesOf('b')[0].state, input.value, line(), CV.pending.length - 2];
  dropImages('b', imagesOf('b')); input.value = '';
  // Undo while it uploads.
  addImages([png()]); input.value = 'hm'; const fourth = sendTyped(); await tick(); CV.pending[CV.pending.length - 1].undo(); await fourth;
  out.undone = [sent.length, S.sending, input.value, imagesOf('b').length, composerDraft()];
  dropImages('b', imagesOf('b')); input.value = '';
  addImages([1, 2, 3, 4, 5, 6].map(() => png())); out.capped = imagesOf('b').length;
  for (const n of ['cx', 'q']) { S.current = n; addImages([png()]); }
  out.refused = [imagesOf('cx').length, imagesOf('q').length];
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"checked": []any{1.0, "That image is over 10 MB.", "[image]"},
		"waits":   []any{0.0, 0.0, []any{[]any{"held", "Uploading…", 1.0}}, "[sending]"},
		"sent":    []any{[]any{"a", "", []any{"one"}}},
		"after":   []any{0.0, ""},
		"left":    []any{[]any{"a", "", []any{"two"}}, 0.0},
		"gone":    "",
		"failed":  []any{2.0, "bad", "look", "An image did not upload; remove it or add it again. Nothing was sent.", 0.0},
		"undone":  []any{2.0, false, "hm", 1.0, "hm"},
		"capped":  5.0,
		"refused": []any{0.0, 0.0},
	})
}

// A message goes from the box to the conversation the moment it is sent, with
// no toast. One that fails is back in the box, why on the line above it, until
// the next send.
func TestWebRemoteSendIsInPlace(t *testing.T) {
	got := runPageHarness(t, sendingSource(t)+`
globalThis.setTimeout = (f => (g, ms) => f(g, ms > 5000 ? 200 : ms > 1000 ? 5 : ms))(setTimeout);
const later = () => new Promise(r => setTimeout(r, 20));
(async () => {
  const out = {};
  input.value = 'hello'; let p = sendTyped();
  out.going = [input.value, shown(), composerDraft()];
  posts[0].ok({}); await p; out.sent = [input.value, shown(), line(), composerDraft()];
  CV.pending = [];
  input.value = 'again'; p = sendTyped(); input.value = 'next'; posts[1].no(err('moved', 'already answered')); await p;
  out.refused = [input.value, shown(), line(), $('note').classList.contains('err')];
  input.value = 'x'; p = sendTyped(); out.cleared = line(); posts[2].no(err('draft', '')); await p;
  // Behind a question too it is in the box, until the answer sends it.
  out.asked = input.value; p = sheet(); out.replacing = [input.value, shown()]; posts[3].ok({}); await p; out.replaced = shown();
  CV.pending = [];
  // Refused after you left: kept with its session, and said in a toast.
  out.noToast = toasts.length;
  input.value = 'far'; p = sendTyped(); S.current = 'b'; posts[4].no(err('moved', 'too late')); await p;
  out.away = [input.value, S.drafts.get('a'), toasts.slice(), line()]; S.current = 'a'; S.drafts.clear();
  // One tap: there from the tap, undone in place, and a second replaces it.
  sendWithUndo('a', 'Go', pend => doSend('a', 'e', 'go', { pend }), 'go');
  out.tap = [shown(), composerDraft()]; CV.pending[0].undo(); await later(); out.untapped = [shown(), sent.length];
  sendWithUndo('a', 'Go', pend => doSend('a', 'e', 'go', { pend }), 'go');
  sendWithUndo('a', 'Stop', pend => doSend('a', 'e', 'stop', { pend }), 'stop');
  out.second = [shown(), line()]; await later(); out.fired = [shown(), sent.length]; posts[5].ok({}); await tick(); out.landed = shown();
  // A key has no message: the line has it, and its Undo.
  let keys = 0; sendWithUndo('a', 'Pressing 1 (Yes)', () => { keys++; }); out.key = line(); press(); await later(); out.unkeyed = [line(), keys];
  // The terminal has nowhere else to show one on its way.
  CV.pending = []; CV.view.view = 'term'; sendWithUndo('a', 'Go', pend => doSend('a', 'e', 'go', { pend }), 'go'); out.term = line(); press(); out.termUndone = [line(), shown()];
  out.toasts = toasts.length;
  // The answer picked is marked at once and the rest step back; they are all
  // back after Undo or a refusal, and fade once it has landed.
  CV.pending = []; CV.view.view = 'chat'; DEC.node = el('div');
  const drawn = () => { DEC.node.replaceChildren(...['k:1', 'k:2'].map(id => { const b = el('button', 'opt'); b.dataset.pick = id; return b; })); DEC.node.querySelectorAll = () => DEC.node.children; };
  const look = () => [DEC.node.className, DEC.node.children.map(b => b.className)];
  drawn(); let answer = true;
  const pick = () => sendWithUndo('a', 'Pressing 2', async () => answer, '', 'k:2');
  pick(); out.picked = look(); drawn(); markPick(); out.redrawn = look();
  press(); out.unpicked = look();
  answer = undefined; pick(); await later(); out.pickRefused = look();
  answer = true; pick(); await later(); out.pickLanded = [DEC.node.className, PICK.gone];
  DEC.for = 'q2'; markPick(); out.nextQuestion = look();
  // A box ticked leaves its question open, so the answers stay.
  sendWithUndo('a', 'Pressing 2', async () => true, '', 'k:2', tickBox('[ ] Olives')); out.ticking = look(); await later(); out.ticked = look();
  console.log(JSON.stringify(out));
})();
`)
	row := func(text, state string) any { return []any{text, state} }
	wantHarness(t, got, map[string]any{
		"going":     []any{"", []any{row("hello", "sending")}, "[sending]"},
		"sent":      []any{"", []any{row("hello", "sent")}, "", ""},
		"refused":   []any{"again\nnext", []any{}, "already answered", true},
		"cleared":   "",
		"asked":     "x",
		"replacing": []any{"", []any{row("x", "sending")}},
		"replaced":  []any{row("x", "sent")},
		"noToast":   0.0,
		"away":      []any{"", "far", []any{"too late"}, ""},
		"tap":       []any{[]any{row("go", "held")}, "[sending]"},
		"untapped":  []any{[]any{}, 5.0},
		"second":    []any{[]any{row("stop", "held")}, "Not sent, replaced by your next tap: Go."},
		"fired":     []any{[]any{row("stop", "sending")}, 6.0},
		"landed":    []any{row("stop", "sent")},
		"key":       "Pressing 1 (Yes)", "unkeyed": []any{"", 0.0},
		"term":       "Sending… go",
		"termUndone": []any{"", []any{}},
		"toasts":     1.0,
		"picked":     []any{"picking", []any{"opt", "opt picked"}}, "redrawn": []any{"picking", []any{"opt", "opt picked"}},
		"unpicked": []any{"", []any{"opt", "opt"}}, "pickRefused": []any{"", []any{"opt", "opt"}},
		"pickLanded": []any{"picking pick-gone", true}, "nextQuestion": []any{"", []any{"opt", "opt"}},
		"ticking": []any{"picking", []any{"opt", "opt picked"}}, "ticked": []any{"", []any{"opt", "opt"}},
	})
}

// A typed message says it goes beside an open question, never that it answers
// one, and still does after "Replace and send". The session counts as answered
// only when the reply left no question open.
func TestWebRemoteTypedGoesBeside(t *testing.T) {
	got := runPageHarness(t, sendingSource(t)+`
(async () => {
  const out = {};
  input.value = 'one'; let p = sendTyped(); posts[0].no(err('draft', '')); await p;
  out.refused = answered.length;
  p = sheet(); posts[1].ok({ ok: true, side: { asks: [{ id: 'h1' }] } }); await p;
  out.beside = answered.length;
  input.value = 'two'; p = sendTyped(); posts[2].ok({ ok: true }); await p;
  out.plain = answered; out.sent = sent.map(x => x[1]); out.flags = flags;
  console.log(JSON.stringify(out));
})();
`)
	side := []any{true, false} // side, answer
	wantHarness(t, got, map[string]any{
		"refused": 0.0, "beside": 0.0, "plain": []any{"a"},
		"sent": []any{"one", "one", "two"}, "flags": []any{side, side, side},
	})
}

// What the lobby answers a send with is taken in at once: the message as it was
// typed, which is what its prompt will say, and what is left open, which a poll
// already on its way is too old to undo. One that waits is drawn from there, and
// not as a send too.
func TestWebRemoteSendTakesInReply(t *testing.T) {
	got := runPageHarness(t, sendingSource(t)+`
(async () => {
  const out = {};
  S.detail = { session: { name: 'a' }, screen: 'x' };
  const asks = [{ id: 'h1' }], typed = 'hm (Your question "Which size?" is still open.)';
  input.value = 'hm'; let p = sendTyped(); out.going = shown(); posts[0].ok({ ok: true, text: typed, side: { asks } }); await p;
  out.sent = CV.pending.map(x => [x.text, x.shown, x.state]); out.side = S.detail.side; out.kept = S.detail.screen; out.seq = detailSeq;
  CV.pending = [];
  const waiting = [{ id: 'w', text: 'later' }];
  input.value = 'later'; p = sendTyped(); out.waitGoing = shown(); posts[1].ok({ ok: true, waiting: true, side: { waiting } }); await p;
  out.waits = [shown(), S.detail.side, detailSeq, input.value];
  // Another session's detail is not touched.
  S.detail = { session: { name: 'b' } }; input.value = 'far'; p = sendTyped(); posts[2].ok({ ok: true, side: { asks } }); await p;
  out.other = [S.detail.side === undefined, detailSeq];
  console.log(JSON.stringify(out));
})();
`)
	const typed = `hm (Your question "Which size?" is still open.)`
	wantHarness(t, got, map[string]any{
		"going": []any{[]any{"hm", "sending"}}, "sent": []any{[]any{typed, typed, "sent"}},
		"side": map[string]any{"asks": []any{map[string]any{"id": "h1"}}}, "kept": "x", "seq": 1.0,
		"waitGoing": []any{[]any{"later", "sending"}},
		"waits":     []any{[]any{}, map[string]any{"waiting": []any{map[string]any{"id": "w", "text": "later"}}}, 2.0, ""},
		"other":     []any{true, 2.0},
	})
}

// A send whose reply was lost settles on its prompt as the lobby typed it: with
// the note about the open question after it, or as an answer after the question
// it names, or each answer of a set after its own. A plain send is typed as it
// is, so only its own text will do.
func TestWebRemoteLostReplySettles(t *testing.T) {
	ask := []heldAsk{{Questions: []heldQuestion{{Question: "Which size?"}}}}
	two := []heldAsk{{Questions: []heldQuestion{{Question: "Which size?"}, {Question: "Which crust?"}}}}
	late := func(ask heldAsk, answers ...string) string {
		text, err := lateAnswer(&ask, answers)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	prompts, err := json.Marshal(map[string]string{
		"exact": "hm", "beside": sideNote("hm", ask), "besideTwo": sideNote("hm", two),
		"answer": answerText("Which size?", "hm"), "late": late(ask[0], "hm"), "longer": "hm and more", "ends": "well hm",
		"lateTwo": late(two[0], "hm", "thin"), "lateWrong": late(two[0], "huge", "thin"),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := runPageHarness(t, string(webConvoJS)+sendingSource(t)+`
const prompts = `+string(prompts)+`;
(async () => {
  const out = {};
  const not = ['longer', 'ends'];
  const ways = [
    ['side', { side: true }, ['exact', 'beside', 'besideTwo', ...not]], ['answer', { answer: true }, ['exact', 'answer', ...not]],
    ['tap', { answer: true, held: true }, ['exact', 'answer', ...not]], // a quick reply, held for its Undo first
    ['late', { late: 'h1', answers: ['hm'] }, ['exact', 'late', ...not]],
    ['lateTwo', { late: 'h2', answers: ['hm', 'thin'] }, ['lateTwo', 'lateWrong', ...not]], ['plain', {}, Object.keys(prompts)],
  ];
  for (const [way, opts, tries] of ways) {
    CV.pending = [];
    const p = doSend('a', 'e', (opts.answers || ['hm']).join(', '), { ...opts, pend: opts.held && pendSend('a', 'hm', [], 'held') }); posts[posts.length - 1].no(err('unconfirmed', 'timed out')); await p;
    const lost = CV.pending, at = text => WebConvo.settlePending(lost, { ...WebConvo.create('a'), id: 'c', rev: 50, items: [{ id: '20-0', kind: 'prompt', text }], queued: [] }, Date.now())[0].state;
    out[way] = [lost.map(x => x.state), tries.filter(k => at(prompts[k]) === 'seen')];
  }
  console.log(JSON.stringify(out));
})();
`)
	lost := []any{"unconfirmed"}
	wantHarness(t, got, map[string]any{
		"side":    []any{lost, []any{"exact", "beside", "besideTwo"}},
		"answer":  []any{lost, []any{"exact", "answer"}},
		"tap":     []any{lost, []any{"exact", "answer"}},
		"late":    []any{lost, []any{"exact", "late"}},
		"lateTwo": []any{lost, []any{"lateTwo"}},
		"plain":   []any{lost, []any{"exact"}},
	})
}

// While an Other… box has a phone's keyboard, the composer and the note in it
// are hidden, so why an answer failed is a toast too. With the keyboard up for
// the message box, the note is enough.
func TestWebRemoteOtherFailureIsSeen(t *testing.T) {
	got := runPageHarness(t, sendingSource(t)+jsFunction(t, string(webRemoteHTML), "sendOther")+`
(async () => {
  const out = {};
  const fail = async (...classes) => {
    document.body.className = classes.join(' '); clearNote('a'); toasts.length = 0;
    const p = sendOther('a', 'e', 'Which size?', 'huge'); posts[posts.length - 1].no(err('moved', 'too late')); await p;
    return [toasts.slice(), line()];
  };
  out.box = await fail('kb-open', 'othering');
  out.message = await fail('kb-open');
  out.noKeyboard = await fail('othering');
  console.log(JSON.stringify(out));
})();
`)
	inNote := []any{[]any{}, "too late"}
	wantHarness(t, got, map[string]any{"box": []any{[]any{"too late"}, "too late"}, "message": inNote, "noKeyboard": inNote})
}

// An answer to a question left open goes by its id, and "Replace and send" over
// a draft sends the same answers to the same question.
func TestWebRemoteLateAnswerSend(t *testing.T) {
	got := runPageHarness(t, sendingSource(t)+`
(async () => {
  const out = {};
  let p = doSend('a', 'e', 'Large', { late: 'h1', answers: ['Large'] });
  out.first = calls.splice(0); posts[0].no(err('draft', '')); out.refused = [await p, says[2], calls.length];
  p = sheet(); out.second = calls.splice(0); posts[1].ok({ ok: true }); out.landed = [await p, shown()];
  console.log(JSON.stringify(out));
})();
`)
	late := func(replace bool) any {
		return []any{[]any{"/api/remote/late", map[string]any{"name": "a", "id": "h1", "answers": []any{"Large"}, "replace": replace}}}
	}
	wantHarness(t, got, map[string]any{
		"first": late(false), "refused": []any{false, "Replace and send", 0.0},
		"second": late(true), "landed": []any{true, []any{[]any{"Large", "sent"}}},
	})
}

// A message whose Esc found a draft behind the dialog says the question is
// kept, and goes again to the session's new episode, still a message and with
// no second Esc.
func TestWebRemoteReplaceAfterDismissKeepsQuestion(t *testing.T) {
	got := runPageHarness(t, sendingSource(t)+jsFunction(t, string(webRemoteHTML), "offerReplaceAfterDismiss")+`
(async () => {
  const out = {};
  let p = doSend('a', 'e', 'hm', { side: true, escape: true }); posts[0].no(err('dismissed_draft', '')); await p;
  out.kept = [says[1].includes('question is kept'), says[1].includes('gone')]; out.read = calls[1][0];
  calls.length = 0; p = sheet(); out.again = calls.splice(0); posts[1].ok({ ok: true }); out.landed = await p;
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"kept": []any{true, false}, "read": "/api/remote/session?name=a", "landed": true,
		"again": []any{[]any{"/api/remote/send", map[string]any{"name": "a", "episode": "e2", "text": "hm", "side": true, "replace": true, "escape": false}}},
	})
}

// A send with images is found in the conversation whatever Claude Code
// numbered them, and never by a prompt that has none.
func TestWebConvoSettlesImageSends(t *testing.T) {
	src := string(webConvoJS) + `
const cv = text => ({ ...WebConvo.create('a'), id: 'c', rev: 50, items: [{ id: '20-0', kind: 'prompt', text }], queued: [] });
const p = { key: 1, name: 'a', text: '[image] [image] what is this', images: 2, id: 'c', rev: 10, state: 'sent', at: 0 };
const st = text => WebConvo.settlePending([p], cv(text), 1000)[0].state;
console.log(JSON.stringify({ queued: WebConvo.settlePending([{ ...p, text: '[image] ' + 'word '.repeat(200) }], { ...cv(''), items: [], queued: [('[Image #4] ' + 'word '.repeat(200)).slice(0, 500)] }, 1000)[0].queued, hit: st('[Image #4] [Image #5] what is this'), plain: st('what is this'), other: st('[Image #4] else') }));
`
	wantHarness(t, runPageHarness(t, src), map[string]any{"queued": true, "hit": "seen", "plain": "sent", "other": "sent"})
}

// An attachment that turns up after the lobby gave up on it is cleared too.
func TestRemoteSendImagesLateAttachment(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	id, err := saveRemoteImage([]byte(testPNG), "png")
	if err != nil {
		t.Fatal(err)
	}
	r, ft, h := newTestRemote(t, testFleet(idleSession()), nil)
	ft.screens["%1"] = idleScreen("")
	r.sleep = func(d time.Duration) {
		if d == remoteImageLate {
			ft.mu.Lock()
			ft.screens["%1"] = strings.Replace(idleScreen(""), "❯", "❯ [Image #1] ", 1)
			ft.mu.Unlock()
		}
	}
	rec := remoteDo(t, h, "POST", "/api/remote/send", testRemoteToken,
		remoteSendReq{Name: "a", Episode: webRemoteEpisode(idleSession()), Text: "x", Images: []string{id}})
	dir, _ := remoteImageDir()
	if got, want := ft.log(), []string{"paste %1 " + filepath.Join(dir, id), "keys %1 C-u", "keys %1 C-u"}; !reflect.DeepEqual(got, want) || rec.Code != http.StatusBadGateway {
		t.Errorf("%d, calls %q, want %q", rec.Code, got, want)
	}
}
