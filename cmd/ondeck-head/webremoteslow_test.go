package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// deadlineRecorder is a response that keeps the write deadline it was given.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	at time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error { d.at = t; return nil }

// A tmux that takes seconds to answer must not fail a message: the remote's
// calls get longer than the TUI's, and a POST longer than the server's
// deadline.
func TestWebRemoteSlowTmuxLimits(t *testing.T) {
	setTmuxTimeout(t, 2*time.Second)
	if got := (execRemoteTmux{}).timeout(); got != 2*time.Second {
		t.Errorf("a call with no limit of its own gets %v", got)
	}
	r := &webRemote{secret: fixedRemoteSecret("0123456789abcdef")}
	mux := http.NewServeMux()
	r.register(mux, nil)
	req := httptest.NewRequest("POST", "/api/remote/send", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer 0123456789abcdef")
	req.Header.Set("Content-Type", "application/json")
	w := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	start := time.Now()
	mux.ServeHTTP(w, req)
	if w.at.Before(start.Add(remoteWriteTimeout)) {
		t.Errorf("a send (%d %s) has a deadline of %v", w.Code, w.Body, w.at)
	}
	// A plain send is a capture, the text and Enter: all three may be slow. One
	// call must also fit a poll's deadline.
	if 3*remoteTmuxTimeout+teardownKeyDelay >= remoteWriteTimeout || remoteTmuxTimeout >= webWriteTimeout {
		t.Error("the limits do not fit in one another")
	}
}

// What the page makes of an answer: a proxy's own 502 or 504 to a POST says
// nothing of whether the lobby did it, so it is unconfirmed; the lobby's own
// errors, and any to a poll, are as they say.
func TestWebRemoteProxyError(t *testing.T) {
	page := string(webRemoteHTML)
	src := "let token = '';\n" + "class ApiError extends Error { constructor(status, code, message) { super(message); this.status = status; this.code = code; } }\n"
	for _, l := range []string{"API_TIMEOUT_MS", "POST_TIMEOUT_MS", "SIGNED_OUT_MSG"} {
		src += jsLine(t, page, l) + "\n"
	}
	got := runPageHarness(t, src+jsFunction(t, page, "api")+`
console.error = () => {};
const out = {}; let limit = 0;
const realSet = setTimeout; globalThis.setTimeout = (f, ms) => { limit = ms; return realSet(() => {}, 0); };
const answer = (status, body) => { globalThis.fetch = async () => ({ status, ok: status < 300, type: 'basic', json: async () => JSON.parse(body) }); };
const go = async (status, body, post) => { answer(status, body); try { await api('/x', post); return 'ok'; } catch (e) { return e.status + ' ' + e.code; } };
(async () => {
  out.proxy = [await go(504, '<html>', { name: 'a' }), await go(502, '', { name: 'a' }), await go(504, '{}', { name: 'a' })]; out.post = limit;
  out.lobby = [await go(502, '{"code":"tmux","message":"m"}', { name: 'a' }), await go(409, '{"code":"moved","message":"m"}', { name: 'a' })];
  out.poll = await go(504, '<html>'); out.get = limit;
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"proxy": []any{"0 unconfirmed", "0 unconfirmed", "0 unconfirmed"}, "lobby": []any{"502 tmux", "409 moved"},
		"poll": "504 http", "post": 30000.0, "get": 10000.0,
	})
	if limit := 30 * time.Second; remoteWriteTimeout >= limit {
		t.Errorf("the page gives up at %v, before the lobby's %v", limit, remoteWriteTimeout)
	}
}
