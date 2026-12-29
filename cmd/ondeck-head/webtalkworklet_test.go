package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The remote page may run one script file, the worklet that hands it the
// microphone's sound, and only the page itself is allowed it.
func TestTalkWorkletPolicy(t *testing.T) {
	for host, want := range map[string]string{
		"mac.example.ts.net":      "script-src 'unsafe-inline' mac.example.ts.net/remote/talk-worklet.js;",
		"mac.example.ts.net:8443": "script-src 'unsafe-inline' mac.example.ts.net:8443/remote/talk-worklet.js;",
		"127.0.0.1:7474":          "script-src 'unsafe-inline' 127.0.0.1:7474/remote/talk-worklet.js;",
		// Not a host a policy can name.
		"[::1]:7474": "script-src 'unsafe-inline';", "": "script-src 'unsafe-inline';", "a;b": "script-src 'unsafe-inline';", "a b": "script-src 'unsafe-inline';", "*": "script-src 'unsafe-inline';",
	} {
		got := webRemotePolicy(host)
		if !strings.Contains(got, want) {
			t.Errorf("%q: %q lacks %q", host, got, want)
		}
		if rest := strings.Replace(got, strings.TrimPrefix(want, "script-src 'unsafe-inline'"), ";", 1); rest != webContentSecurityPolicy {
			t.Errorf("%q: more than the script changed: %q", host, got)
		}
	}

	_, _, h := newTestRemote(t, testFleet(), nil)
	get := func(path string, mark ...string) *httptest.ResponseRecorder {
		req := webTestRequest("GET", path)
		if len(mark) > 0 {
			req.Header.Set(mark[0], mark[1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	page := get("/remote")
	if csp := page.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "/remote/talk-worklet.js;") {
		t.Errorf("remote page: %q", csp)
	}
	for _, path := range []string{"/", "/api/remote/access", "/api/remote/queue"} {
		if csp := get(path).Header().Get("Content-Security-Policy"); csp != webContentSecurityPolicy {
			t.Errorf("%s: %q", path, csp)
		}
	}

	js := get("/remote/talk-worklet.js")
	if js.Code != http.StatusOK || !strings.HasPrefix(js.Header().Get("Content-Type"), "text/javascript") || js.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("worklet: %d %v", js.Code, js.Header())
	}
	if !strings.Contains(js.Body.String(), "registerProcessor('talk'") || !strings.Contains(string(webRemoteHTML), "'/remote/talk-worklet.js'") {
		t.Error("the page and the worklet do not meet")
	}
}

func TestTalkWorkletNeedsControl(t *testing.T) {
	rec := httptest.NewRecorder()
	webTestHandler(t).ServeHTTP(rec, webTestRequest("GET", "/remote/talk-worklet.js"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("with control off: %d, want 404", rec.Code)
	}
}

// The worklet passes on every sample it is given, in order, and nothing else.
func TestTalkWorkletJS(t *testing.T) {
	got := runPageHarness(t, `
let Made; const sent = [];
class AudioWorkletProcessor { constructor() { this.port = { postMessage: (m, move) => sent.push([...m, move[0] === m.buffer]) }; } }
const registerProcessor = (name, c) => { Made = c; };
`+string(webTalkWorkletJS)+`
const p = new Made(); let n = 0; const keeps = [];
for (let i = 0; i < 9; i++) keeps.push(p.process([[Float32Array.from({ length: 128 }, () => n++)]], [[new Float32Array(128)]]));
keeps.push(p.process([[]], [[]]));
console.log(JSON.stringify({ n: sent.length, size: sent[0].length - 1, moved: sent.every(m => m[m.length - 1]), inOrder: sent.flatMap(m => m.slice(0, -1)).every((v, i) => v === i), keeps: keeps.every(k => k === true) }));
`)
	wantHarness(t, got, map[string]any{"n": 2.0, "size": 512.0, "moved": true, "inOrder": true, "keeps": true})
}
