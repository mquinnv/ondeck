package main

import "testing"

// A dialog's suggested pick is a mark on its answer button, not a second
// list: no "Suggested" section over a dialog, on a phone or a wide screen;
// a pick drafted for another question marks nothing; and a plain waiting
// prompt keeps its Suggested section and Quick replies.
func TestWebRemoteDialogSuggestionIsAMark(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM + `
// The few selectors the page uses: .class, [data-key] and .class[data-key="k"].
N.prototype.querySelectorAll = function (sel) {
  const m = /^(?:\.([\w-]+))?(?:\[data-key(?:="(\w+)")?\])?$/.exec(sel);
  return this.all(n => (!m[1] || n.className.split(' ').includes(m[1])) && (!sel.includes('[') || (n.dataset.key !== undefined && (m[2] === undefined || n.dataset.key === m[2]))));
};
N.prototype.querySelector = function (sel) { return this.querySelectorAll(sel)[0] || null; };
N.prototype.prepend = function (x) { this.insertBefore(x, this.childNodes[0] || null); };
const WIDE = { matches: false };
const S = { replies: ['go on'], suggestOn: true, detailError: '' };
const sent = [], sendWithUndo = (n, l, f) => f(), doKey = () => {}, loadIntoComposer = () => {};
const doSend = (n, e, t, o) => { sent.push([t, o && o.turn, o && o.answer]); return Promise.resolve(true); };
// What would be opened for editing, and each button's long-press.
const edited = [], editAnswer = t => { edited.push(t); }, attachLongPress = (b, fn) => { b.hold = fn; };
// The Other box, down to what it answers and how it sends.
const others = [], heldHere = () => null, otherNode = (n, what, digit, send) => { others.push({ what, send }); return el('button', 'opt other'); };
`
	for _, f := range []string{"termButton", "termNote", "answerNodes", "atPrompt", "liveChips", "markKeyChip", "svNumberChips", "suggestionChip", "offeredQuestion", "dialogFocusQuestion", "nextDigit"} {
		src += jsWhole(t, page, f) + "\n"
	}
	src += `
const options = [{ n: 1, label: 'Yes' }, { n: 2, label: 'No' }];
const permit = { kind: 'permit', text: 'Proceed?', block: 'Proceed?', options };
const dlg = { name: 'a', episode: 'e', dialog: true, waiting: true };
const plain = { name: 'a', episode: 'e', waiting: true };
const ready = (question, items) => ({ suggestions: { status: 'ready', question, items } });
const draw = (ds, fc, extra, wide) => {
  WIDE.matches = wide;
  const f = answerNodes(ds, { session: ds, screen: 'x', focus: fc, ...extra }, fc, false, true);
  const root = el('div'); root.append(f); return root;
};
const labels = r => classed(r, 'section-label').map(n => n.textContent.trim());
const marked = r => r.all(n => n.className.split(' ').includes('suggested')).map(n => n.dataset.key + ':' + n.title);
const out = {};
for (const wide of [false, true]) {
  const w = wide ? 'wide' : 'phone';
  // The pick is a mark on its button, and there is no section.
  const r = draw(dlg, permit, ready('Proceed?', [{ label: 'Approve it', key: '1' }]), wide);
  out[w + 'Section'] = [labels(r), classed(r, 'suggestions').length, classed(r, 'sugg').length, classed(r, 'shimmer').length];
  out[w + 'Marked'] = [marked(r), classed(r, 'opt-mark').length, classed(r, 'opt-sugg').length, classed(r, 'opt')[0].textContent.includes('✦')];
  // Pending, failed and text-only drafts show nothing over a dialog either.
  out[w + 'Quiet'] = [{ status: 'pending' }, { status: 'error', error: 'network' }, { status: 'ready', question: 'Proceed?', items: [{ label: 'Hm', text: 'hm' }] }]
    .map(sg => { const q = draw(dlg, permit, { suggestions: sg }, wide); return [labels(q), classed(q, 'suggestions').length, classed(q, 'sugg').length, marked(q).length]; });
  // A pick drafted for another question is not marked.
  const st = draw(dlg, permit, ready('Another question?', [{ label: 'Approve it', key: '1' }]), wide);
  out[w + 'Stale'] = [marked(st).length, labels(st), classed(st, 'sugg').length];
  // Bare keys when the rows were not read: the key carries the mark.
  const bare = draw(dlg, { kind: 'dialog', text: 'x', block: 'x' }, ready('', [{ label: 'Pick', key: '2' }]), wide);
  out[w + 'Bare'] = [marked(bare), classed(bare, 'key').filter(k => k.dataset.key === '2').map(k => k.textContent)];
  // A waiting prompt with no dialog still lists suggestions and quick replies.
  const p = draw(plain, { kind: 'message', text: 'hi' }, ready('', [{ label: 'Continue', text: 'continue please' }]), wide);
  out[w + 'Plain'] = [labels(p), classed(p, 'sugg').length, classed(p, 'fixed').length];
}
// At its prompt with background work running, a session is offered both; while
// a turn runs, neither.
const rest = { name: 'a', episode: 'e', waiting: false, resting: true };
out.resting = [rest, { ...rest, resting: false }].map(s => { const q = draw(s, { kind: 'message', text: 'hi' }, ready('', [{ label: 'Go', text: 'go' }]), true); return [labels(q), classed(q, 'sugg').length]; });
// Both kinds of one-tap reply, and the prompt's Other box, carry the turn they
// were offered for and say they are answers: without that, the lobby does not
// name or close the question. Editing either reply first opens it as an answer.
{
  const d = { ...rest, turn: 't1' }, fc = { kind: 'message', text: 'hi' };
  const root = el('div'); root.append(answerNodes(rest, { session: d, screen: 'x', focus: fc, question: 'Ship it?', ...ready('', [{ label: 'Go', text: 'go' }]) }, fc, false, true));
  classed(root, 'sugg-send')[0].onclick(); classed(root, 'fixed')[0].onclick();
  others.forEach(o => o.send('my own'));
  out.turns = sent; out.others = others.map(o => o.what);
  classed(root, 'sugg-edit')[0].onclick(); classed(root, 'fixed')[0].hold();
  out.edited = edited;
}
// Blocked sessions still show no suggestions.
const blocked = { name: 'a', episode: 'e', waiting: true, blocked: 'on a dialog' };
const b = draw(blocked, permit, ready('', [{ label: 'x', text: 'x' }]), false);
out.blocked = [labels(b).includes('Suggested'), classed(b, 'sugg').length];
console.log(JSON.stringify(out));
`
	got := runPageHarness(t, src)
	want := map[string]any{"blocked": []any{false, 0.0},
		"turns":   []any{[]any{"go", "t1", true}, []any{"go on", "t1", true}, []any{"my own", "t1", true}},
		"others":  []any{"p:Ship it?"},
		"edited":  []any{"go", "go on"},
		"resting": []any{[]any{[]any{"✦ Suggested", "Quick replies"}, 1.0}, []any{[]any{}, 0.0}}}
	for _, w := range []string{"phone", "wide"} {
		want[w+"Section"] = []any{[]any{"Answer"}, 0.0, 0.0, 0.0}
		want[w+"Marked"] = []any{[]any{"1:Suggested: Approve it"}, 1.0, 1.0, true}
		want[w+"Quiet"] = []any{
			[]any{[]any{"Answer"}, 0.0, 0.0, 0.0},
			[]any{[]any{"Answer"}, 0.0, 0.0, 0.0},
			[]any{[]any{"Answer"}, 0.0, 0.0, 0.0},
		}
		want[w+"Stale"] = []any{0.0, []any{"Answer"}, 0.0}
		want[w+"Bare"] = []any{[]any{"2:Suggested: Pick"}, []any{"✦ 2"}}
		want[w+"Plain"] = []any{[]any{"✦ Suggested", "Quick replies"}, 1.0, 1.0}
	}
	wantHarness(t, got, want)
}
