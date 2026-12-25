package main

import "testing"

// c and Enter on the switchboard is the terminal's Compact list / Full list:
// every row is one line, the selection and the keys carry on, and the browser
// remembers.
func TestWebCompactList(t *testing.T) {
	got := runPageHarness(t, `const saved = {};
const localStorage = { getItem: k => k in saved ? saved[k] : null, setItem: (k, v) => { saved[k] = String(v); }, removeItem: k => { delete saved[k]; } };
`+boardSource(t)+`
const busy = () => fleet().map(s => ({ ...s, detail: [{ k: 'text', t: 'summary of ' + s.name }], badges: [], family_group: s.deferred ? 3 : 0 }))
  .map(s => s.name !== 'old' ? s : { ...s, badges: [{ k: 'defer', t: 'DEFER' }], detail: [{ k: 'blocker', t: 'waiting on review' }, ...s.detail] });
const lines = () => SW.list.querySelectorAll('.sw-row').map(r => r.querySelectorAll('.sw-line').length);
const texts = c => SW.list.querySelectorAll('.' + c).map(n => n.textContent);
const rules = () => texts('sw-divider');
const labels = () => listButtons.map(b => b.textContent);
const state = () => [lines(), texts('sw-detail').length, texts('sw-d-blocker'), rules(), lit(), labels(), document.body.classList.contains('compact'), saved['ondeck.remote.list'] || ''];
board(); S.sessions = busy(); renderSwitchboard();
out.full = state();
type('c'); out.found = [lit(), SW.actList.children[0].textContent]; press('Enter');
out.compact = state(); out.query = PAL.q; out.scrolled = scrolledTo.at(-1);
press('ArrowDown'); out.moved = lit();
type('list'); out.words = actsOf()[0]; out.offers = SW.actList.children[0].textContent; press('Enter');
out.again = state();
console.log(JSON.stringify(out));
`)
	one, two := []any{1.0, 1.0, 1.0, 1.0, 1.0}, []any{2.0, 2.0, 2.0, 2.0, 2.0}
	full := func(sel, saved string) []any {
		return []any{two, 5.0, []any{"waiting on review"}, []any{"─ deferred"}, []any{sel}, []any{"Compact list", "Compact list"}, false, saved}
	}
	wantHarness(t, got, map[string]any{
		"full":    full("s:remix-3", ""),
		"found":   []any{[]any{"a:compact"}, "Compact listc"},
		"compact": []any{one, 0.0, []any{"waiting on review"}, []any{"─ deferred"}, []any{"s:remix-3"}, []any{"Full list", "Full list"}, true, "compact"},
		"query":   "", "scrolled": "s:remix-3",
		"moved": []any{"s:docs-pass"},
		"words": "a:compact", "offers": "Full listc",
		"again": full("s:docs-pass", "full"),
	})
}

// The saved choice is on the page before anything is drawn; storage that
// throws leaves the full list, and the toggle still works until a reload.
func TestWebCompactListStorage(t *testing.T) {
	for name, tc := range map[string]struct {
		storage string
		load    bool
	}{
		"saved":       {`const localStorage = { getItem: () => 'compact', setItem() {} };`, true},
		"other":       {`const localStorage = { getItem: () => 'garbage', setItem() {} };`, false},
		"unavailable": {`const localStorage = { getItem() { throw new Error('denied'); }, setItem() { throw new Error('denied'); } };`, false},
	} {
		t.Run(name, func(t *testing.T) {
			got := runPageHarness(t, tc.storage+"\n"+boardSource(t)+`
const at = () => [compact, document.body.classList.contains('compact'), listButtons[0].textContent];
out.load = at();
listButtons[1].on.click(); out.tapped = at();
console.log(JSON.stringify(out));
`)
			label := map[bool]string{false: "Compact list", true: "Full list"}
			wantHarness(t, got, map[string]any{
				"load":   []any{tc.load, tc.load, label[tc.load]},
				"tapped": []any{!tc.load, !tc.load, label[!tc.load]},
			})
		})
	}
}

// A compact row in the phone's list keeps the topic, or the defer blocker, and
// drops the summary and the last prompt.
func TestWebCompactPhoneRow(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webCountdownJS) + fakeDOM + `
const S = { current: null }, prChip = () => null, swatch = () => el('div'), stateText = s => s.state, stateClass = () => '', blockerGlyph = (r, other) => other;
let compact = false;
` + jsWhole(t, page, "backText") + "\n" + jsWhole(t, page, "sessionRow") + `
const subs = () => [{ topic: 'the topic', summary: 'doing' }, { prompt: 'asked' }, { topic: 't', deferred: true, defer_reason: 'review' }]
  .map(o => sessionRow({ name: 'a', state: 'Idle', ...o }, null).all(n => n.classList.contains('row-sub'))[0].textContent);
const out = { full: subs() };
compact = true; out.compact = subs();
console.log(JSON.stringify(out));
`
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"full":    []any{"the topic — doing", "asked", "◆ review"},
		"compact": []any{"the topic", "", "◆ review"},
	})
}
