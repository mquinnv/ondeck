package main

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

// Both pages count down with one script, which follows swCountdown.
func TestWebCountdownScript(t *testing.T) {
	const day = 24 * time.Hour
	ins := []time.Duration{-time.Hour, 0, 59 * time.Second, 4 * time.Minute,
		59*time.Minute + 59*time.Second, time.Hour, 2*time.Hour + 10*time.Minute,
		23*time.Hour + 59*time.Minute, 24 * time.Hour, 43 * time.Hour,
		9*day + 23*time.Hour, 10 * day, 20 * day}
	var secs []float64
	var want []any
	for _, in := range ins {
		secs = append(secs, in.Seconds())
		want = append(want, swCountdown(upNow.Add(in), upNow))
	}
	in, err := json.Marshal(secs)
	if err != nil {
		t.Fatal(err)
	}
	for name, page := range map[string][]byte{"status": webPageHTML, "remote": webRemoteHTML} {
		if !bytes.Contains(page, webCountdownJS) || bytes.Count(page, []byte("function swCountdown(")) != 1 {
			t.Errorf("%s page does not carry webcountdown.js as its one swCountdown", name)
		}
	}
	got := runPageHarness(t, string(webCountdownJS)+`
const now = 1800000000000;
console.log(JSON.stringify({ out: `+string(in)+`.map(sec => swCountdown(now / 1000 + sec, now)) }));
`)
	wantHarness(t, got, map[string]any{"out": want})
}

// The remote's grouped list has the lobby's upcoming group between working
// and deferred, each session still listed once, and a row with a return time
// counts down beside its state.
func TestRemoteListUpcoming(t *testing.T) {
	page := string(webRemoteHTML)
	src := fakeDOM + `
N.prototype.querySelectorAll = function (sel) { return this.all(n => n.className.split(' ').includes(sel.slice(1))); };
let NOW = 1800000000000;
Date.now = () => NOW;
const up = (name, more) => ({ name, state: 'Idle', family_group: 2, deferred: true, waiting: true, ...more });
const S = { current: '', queue: ['asks'], sessions: [
  { name: 'asks', state: 'Idle', waiting: true, queue: 1, family_group: 0 },
  { name: 'closer', state: 'Idle', closing: 'ready', family_group: 1 },
  { name: 'busy', state: 'Thinking', family_group: 0 },
  up('soon', { returns: '3:30 PM', returns_at: NOW / 1000 + 7800 }),
  up('limited', { deferred: false, waiting: false, state: 'Limited:1', returns: '4:00 PM', returns_at: NOW / 1000 + 240 }),
  up('working', { waiting: false, state: 'Thinking' }),
  { name: 'untimed', state: 'Idle', family_group: 3, deferred: true, waiting: true },
  { name: 'kept', state: 'Idle', family_group: 0, deferred: true, waiting: true },
] };
const byName = n => S.sessions.find(s => s.name === n) || null;
const openSession = () => {}, prChip = () => null, swatch = () => el('div');
const stateText = s => s.state, stateClass = () => '', blockerGlyph = (r, other) => other;
const side = el('div'), list = el('div');
const $ = id => id === 'sidebar' ? side : list;
let groupBy = 'status';
const compact = false;
`
	src += jsLine(t, page, "SW_GROUP_CLOSING") + "\n" + jsLine(t, page, "sidebarSig") + "\n" + string(webCountdownJS)
	for _, f := range []string{"backText", "sessionRow", "statusGroups", "projectGroups", "sessionGroups",
		"familyOrder", "fillSessionList", "renderSidebar"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+`
const out = {};
out.groups = statusGroups().map(g => [g[0], g[1].map(s => s.name)]);
out.project = projectGroups().flatMap(g => g[1].map(s => s.name)).sort();
const backs = () => classed(list, 'row-back').map(e => e.textContent);
renderSidebar();
out.backs = backs();
const first = list.childNodes[0];
NOW += 7800 * 1000;
renderSidebar();
out.later = backs();
out.kept = list.childNodes[0] === first;
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"groups": []any{
			[]any{"Waiting", []any{"asks"}},
			[]any{"Closing", []any{"closer"}},
			[]any{"Working", []any{"busy"}},
			[]any{"Upcoming", []any{"soon", "limited", "working"}},
			[]any{"Deferred", []any{"untimed", "kept"}},
		},
		"project": []any{"asks", "busy", "closer", "kept", "limited", "soon", "untimed", "working"},
		"backs":   []any{"in 2h10m", "in 4:00"},
		"later":   []any{"due", "due"},
		"kept":    true,
	})
}
