package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// GET /api/remote/access tells the pages what this viewer may do and where
// to sign in. It answers everyone the guard lets through.
func TestRemoteAccess(t *testing.T) {
	const signIn = "https://" + accessTestHost + "/remote"
	noToken := errors.New("no token set")
	you := []string{"you@example.com"}
	for _, c := range []struct {
		name     string
		users    []string
		token    string
		tokenErr error
		q        ctReq
		want     remoteAccess
	}{
		{"tailnet viewer", you, testRemoteToken, nil, ctReq{tailnet: true}, remoteAccess{SignIn: signIn}},
		{"tailnet viewer, wrong token", you, testRemoteToken, nil, ctReq{tailnet: true, bearer: "wrong"}, remoteAccess{SignIn: signIn}},
		{"tailnet, right token", you, testRemoteToken, nil, ctReq{tailnet: true, bearer: testRemoteToken}, remoteAccess{Control: true, AccessURL: signIn}},
		// A saved token still finds the Cloudflare address, but only where
		// Access is configured (a control_users list is what configures it).
		{"right token, no Access configured", nil, testRemoteToken, nil, ctReq{tailnet: true, bearer: testRemoteToken}, remoteAccess{Control: true}},
		{"signed in, listed", you, "", noToken, ctReq{email: "you@example.com"}, remoteAccess{Control: true}},
		{"signed in, listed, not from our page", you, "", noToken, ctReq{email: "you@example.com", page: "-"}, remoteAccess{}},
		{"signed in, unlisted", you, testRemoteToken, nil, ctReq{email: "other@example.com"}, remoteAccess{}},
		{"no list: nothing to sign in to", nil, testRemoteToken, nil, ctReq{tailnet: true}, remoteAccess{}},
		{"API off", nil, "", noToken, ctReq{tailnet: true}, remoteAccess{}},
	} {
		ct := newControlTest(t, c.users, c.token, c.tokenErr)
		c.q.path = "/api/remote/access"
		rec := ct.do(c.q)
		var got remoteAccess
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != 200 || err != nil || got != c.want {
			t.Errorf("%s: got %d %s, want %+v", c.name, rec.Code, rec.Body, c.want)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q", c.name, cc)
		}
		noCORS(t, c.name, rec)
	}
}

// With web.control off there is no such route, so the links stay hidden.
func TestRemoteAccessOffWithoutControl(t *testing.T) {
	rec := httptest.NewRecorder()
	webTestHandler(t).ServeHTTP(rec, webTestRequest("GET", "/api/remote/access"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("got %d, want 404", rec.Code)
	}
}

const viewerHarness = `
const out = {};
let els, sent;
const document = { getElementById: id => els[id] };
const localStorage = { getItem: k => k === 'claudemux.remote.token' ? saved : null };
let saved = null;
console.warn = () => {};
@@SRC@@
async function run(tok, answer) {
  saved = tok; sent = null;
  els = { newlink: { hidden: true }, signin: { hidden: true, href: '' }, signinlink: { href: '' } };
  globalThis.fetch = (path, opts) => { sent = { path, headers: opts.headers }; return Promise.resolve(answer); };
  await showViewerLinks();
  return { new: !els.newlink.hidden, signin: !els.signin.hidden, href: els.signinlink.href };
}
const ok = body => ({ type: 'basic', ok: true, status: 200, json: async () => body });
(async () => {
  out.viewer = await run(null, ok({ control: false, sign_in: 'https://fleet.example.com/remote' }));
  out.unlisted = await run(null, ok({ control: false }));
  out.controller = await run('tok', ok({ control: true }));
  out.bearer = sent.headers['Authorization'];
  out.page = sent.headers['X-Ondeck-Remote'];
  out.off = await run(null, { type: 'basic', ok: false, status: 404 });
  out.expired = await run(null, { type: 'opaqueredirect', ok: false, status: 0 });
  console.log(JSON.stringify(out));
})();
`

// The status page offers New session only to someone who may start one, and
// the sign-in link only to someone it would help.
func TestWebPageViewerLinks(t *testing.T) {
	page := string(webPageHTML)
	got := runPageHarness(t, strings.Replace(viewerHarness, "@@SRC@@", pageSlice(t, page, "async function showViewerLinks", "  showViewerLinks();\n"), 1))
	none := map[string]any{"new": false, "signin": false, "href": ""}
	wantHarness(t, got, map[string]any{
		"viewer":     map[string]any{"new": false, "signin": true, "href": "https://fleet.example.com/remote"},
		"unlisted":   none,
		"controller": map[string]any{"new": true, "signin": false, "href": ""},
		"bearer":     "Bearer tok",
		"page":       "1",
		"off":        none,
		"expired":    none,
	})
	if !strings.Contains(string(webRemoteHTML), "TOKEN_KEY = 'claudemux.remote.token'") {
		t.Error("the status page reads the remote's saved token by this key; keep them the same")
	}
}

// Until the lobby lets this page in, its header has no session controls.
func TestWebRemoteHeaderHiddenUntilInside(t *testing.T) {
	page := string(webRemoteHTML)
	if !strings.Contains(page, "body.no-token :is(#count, #conductBtn, #newBtn, #voiceBtn, #listBtn, #talkBtn, .listmode) { display: none; }") {
		t.Error("the header shows session controls to someone who can't use them")
	}
	if !strings.Contains(jsFunction(t, page, "render"), "classList.toggle('no-token', !inside)") {
		t.Error("render no longer sets no-token, which hides them")
	}
}
