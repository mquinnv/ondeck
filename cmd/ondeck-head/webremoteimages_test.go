package main

import (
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

// The composer's images: checked, uploaded, kept with their session, and sent
// only once all are up.
func TestWebRemoteComposerImages(t *testing.T) {
	page := string(webRemoteHTML)
	src := fakeDOM + `
const ids = {}, $ = id => ids[id] = ids[id] || el('div');
const input = $('input'); input.value = '';
const toasts = [], sent = [], toast = m => toasts.push(m), setComposerHeight = () => {};
const sessions = { a: { name: 'a', episode: 'e', pane: true, waiting: true }, b: { name: 'b', episode: 'f', pane: true }, cx: { name: 'cx', codex: true, pane: true }, q: { name: 'q', dialog: true, pane: true } };
const byName = n => sessions[n];
const S = { current: 'a', images: new Map(), sending: false };
let ups = [];
const api = (p, b, t, ctl) => new Promise((ok, no) => { ups.push({ ok, no }); ctl.signal.addEventListener('abort', () => no({ code: 'unconfirmed' })); });
const doSend = async (n, e, t, o) => { sent.push([n, t, o.images.map(i => i.id)]); dropImages(n, o.images); };
globalThis.FileReader = class { readAsDataURL() { this.result = 'data:x'; this.onload(); } };
const png = (size, type) => ({ name: 'f', type: type || 'image/png', size: size || 9 });
const tick = () => new Promise(r => setImmediate(r));
`
	for _, l := range []string{"IMAGE_TYPES", "IMAGE_MAX"} {
		src += jsLine(t, page, l) + "\n"
	}
	for _, f := range []string{"imagesOf", "composerDraft", "noImages", "addImages", "startImage", "dropImages", "renderThumbs"} {
		src += jsWhole(t, page, f) + "\n"
	}
	src += jsFunction(t, page, "sendTyped") + `
(async () => {
  const out = {};
  addImages([png(), png(0, 'image/svg+xml'), png(11 * 1024 * 1024)]);
  out.checked = [imagesOf('a').length, toasts.length, composerDraft()];
  const first = sendTyped(); await tick();
  out.waits = sent.length;
  ups[0].ok({ id: 'one' }); await first;
  out.sent = sent.slice(); out.after = [imagesOf('a').length, composerDraft()];
  // Left while uploading: not sent, and kept with its own session.
  addImages([png()]); const second = sendTyped(); S.current = 'b'; ups[1].ok({ id: 'two' }); await second;
  out.left = [sent.length, imagesOf('a').length, imagesOf('b').length];
  // A failed upload stops the send.
  S.current = 'b'; addImages([png()]); const third = sendTyped(); ups[2].no({ code: 'image', message: 'no' }); await third;
  out.failed = [sent.length, imagesOf('b')[0].state];
  dropImages('b', imagesOf('b'));
  addImages([1, 2, 3, 4, 5, 6].map(() => png())); out.capped = imagesOf('b').length;
  // One removed while it uploads doesn't keep a Send waiting.
  dropImages('b', imagesOf('b')); addImages([png()]); input.value = 'hm'; const fourth = sendTyped(); dropImages('b', imagesOf('b')); await fourth;
  out.removed = [sent.length, S.sending, input.value]; input.value = '';
  for (const n of ['cx', 'q']) { S.current = n; addImages([png()]); }
  out.refused = [imagesOf('cx').length, imagesOf('q').length];
  console.log(JSON.stringify(out));
})();
`
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"checked": []any{1.0, 1.0, "[image]"},
		"waits":   0.0,
		"sent":    []any{[]any{"a", "", []any{"one"}}},
		"after":   []any{0.0, ""},
		"left":    []any{1.0, 1.0, 0.0},
		"failed":  []any{1.0, "bad"},
		"capped":  5.0,
		"removed": []any{1.0, false, "hm"},
		"refused": []any{0.0, 0.0},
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
