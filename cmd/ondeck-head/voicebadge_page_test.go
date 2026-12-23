package main

import "testing"

// The web remote's rule for a voice session with nothing open in it: not your
// turn, listed once under Working, and the "is waiting" bar still shows over
// it. A dialog in it keeps the waiting look.
func TestVoiceWebRemotePage(t *testing.T) {
	page := string(webRemoteHTML)
	src := fakeDOM + `
const $ = () => ({ value: '' });
const idle = { name: 'voice', voice: true, waiting: true, state: 'Idle' };
const asking = { ...idle, dialog: true, state: 'Awaiting' };
const blocked = { ...idle, blocked: 'the account dialog', state: 'Blocked' };
const other = { name: 'a', waiting: true, state: 'Idle' };
const S = { sessions: [idle, other], queue: ['a'], current: 'voice', conduct: true, viewByConductor: false };
const byName = n => S.sessions.find(s => s.name === n) || null, answeredHeld = () => false;
const openSession = () => {}, toast = () => {};
const out = {};
`
	// renderEmpty's count of who is working.
	busyRule := jsLine(t, page, "IS_BUSY")
	src += busyRule + "\n" + jsLine(t, page, "SW_GROUP_CLOSING") + "\n"
	for _, f := range []string{"voiceIdle", "stateClass", "stateWord", "swRowState", "statusGroups", "nextWaiting", "nextBar"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+`
out.look = [idle, asking, blocked, other].map(s => [stateClass(s), swRowState(s, false, 0)[2]]);
out.groups = statusGroups().filter(g => g[1].length).map(g => [g[0], g[1].map(s => s.name)]);
const bar = cur => { const m = el('div'); nextBar(m, cur); return m.childNodes.length; };
out.bar = [idle, asking, blocked].map(bar);
out.busy = [idle, asking, { ...idle, deferred: true }, other, { ...other, waiting: false }].map(s => !!IS_BUSY(s));
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"look":   []any{[]any{"busy", "unknown"}, []any{"wait", "wait"}, []any{"wait", "wait"}, []any{"wait", "wait"}},
		"groups": []any{[]any{"Waiting", []any{"a"}}, []any{"Working", []any{"voice"}}},
		"bar":    []any{1.0, 0.0, 0.0},
		"busy":   []any{true, true, false, false, true},
	})
}
