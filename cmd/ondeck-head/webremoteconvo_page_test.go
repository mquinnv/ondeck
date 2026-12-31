package main

import (
	"strings"
	"testing"
)

// TestWebRemoteConversationView: the page fetches the conversation, draws it
// as nodes and can switch to the terminal, saying why when it does so itself.
func TestWebRemoteConversationView(t *testing.T) {
	page := string(webRemoteHTML)
	for _, want := range []string{
		"function pollConvo(",
		"function mdNodes(",
		"'/api/remote/conversation?name='",
		"[['v'], 'Conversation / terminal', () => toggleView()]",
		"rel = 'noopener noreferrer'",
		"Showing the terminal: this prompt can only be answered there.",
		"Showing the terminal: this prompt couldn’t be read.",
		"Showing the terminal: there is no conversation to show yet.",
		`id="viewBtn"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(page, "innerHTML") {
		t.Error("the page must build nodes, never markup")
	}
}

// fakeDOM is as much of a DOM as the page's drawing functions need, with a
// layout: a node with no children is 20 high, any other as high as its
// children, and the conversation's scroller shows ROOM of what is in it. As in
// a browser, reading scrollTop clamps it to what there is, for good, and a node
// taken out of the page loses it.
const fakeDOM = `
let ROOM = 400, LIVE = null;
class N {
  constructor(tag) { this.tag = tag; this.childNodes = []; this.parentNode = null; this.dataset = {}; this.style = { setProperty() {}, removeProperty() {} }; this.attrs = {}; this.className = ''; this.own = ''; this.hidden = false; this.at = 0;
    const self = this, has = c => self.className.split(' ').includes(c);
    this.classList = { contains: has, add(c) { if (!has(c)) self.className = (self.className + ' ' + c).trim(); }, remove(c) { this.toggle(c, false); },
      toggle(c, on) { self.className = self.className.split(' ').filter(x => x && x !== c).concat(on ? [c] : []).join(' '); } }; }
  insertBefore(x, ref) {
    if (x.tag === '#frag') { x.childNodes.slice().forEach(c => this.insertBefore(c, ref)); return; }
    x.remove();
    this.childNodes.splice(ref ? this.childNodes.indexOf(ref) : this.childNodes.length, 0, x);
    x.parentNode = this;
  }
  append(...xs) { xs.forEach(x => this.insertBefore(x instanceof N ? x : text(String(x)), null)); }
  remove() { if (this.isConnected) [this, ...this.all(() => true)].forEach(n => { n.at = 0; }); if (this.parentNode) { const l = this.parentNode.childNodes; l.splice(l.indexOf(this), 1); this.parentNode = null; } }
  replaceChildren(...xs) { this.childNodes.slice().forEach(c => c.remove()); this.own = ''; this.append(...xs); }
  setAttribute(k, v) { this.attrs[k] = v; }
  addEventListener() {}
  focus() {}
  removeAttribute(k) { if (this.attrs) delete this.attrs[k]; }
  contains(x) { for (; x; x = x.parentNode) if (x === this) return true; return false; }
  replaceWith(x) { this.parentNode.insertBefore(x, this); this.remove(); }
  isEqualNode(x) { const own = n => JSON.stringify([n.tag, n.className, n.own, n.title, n.href, n.hidden, n.attrs]);
    return own(this) === own(x) && this.childNodes.length === x.childNodes.length && this.childNodes.every((c, i) => c.isEqualNode(x.childNodes[i])); }
  get lastChild() { return this.childNodes[this.childNodes.length - 1] || null; }
  get children() { return this.childNodes.filter(c => c.tag !== '#text'); }
  get firstChild() { return this.childNodes[0] || null; }
  get nextSibling() { const l = this.parentNode.childNodes; return l[l.indexOf(this) + 1] || null; }
  get isConnected() { for (let n = this; n; n = n.parentNode) if (n === LIVE) return true; return false; }
  set textContent(v) { this.replaceChildren(); this.own = v; }
  get textContent() { return this.own + this.childNodes.map(c => c.textContent).join(''); }
  get offsetHeight() { return this.hidden ? 0 : this.childNodes.length ? this.childNodes.reduce((h, c) => h + c.offsetHeight, 0) : this.own || this.tag !== 'div' ? 20 : 0; }
  get offsetTop() {
    let y = 0;
    for (let n = this; n.parentNode && !n.classList.contains('cv-scroll'); n = n.parentNode)
      for (const c of n.parentNode.childNodes) { if (c === n) break; y += c.offsetHeight; }
    return y;
  }
  get scrollHeight() { return Math.max(this.offsetHeight, ROOM); }
  get clientHeight() { return ROOM; }
  get scrollTop() { return this.isConnected ? this.at = Math.min(this.at, this.scrollHeight - ROOM) : 0; }
  set scrollTop(v) { if (this.isConnected) this.at = Math.max(0, Math.min(v, this.scrollHeight - ROOM)); }
  querySelectorAll(sel) { return this.all(n => sel[0] === '.' ? n.classList.contains(sel.slice(1)) : n.tag === sel); }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  all(f) { return this.childNodes.flatMap(c => [...(f(c) ? [c] : []), ...c.all(f)]); }
}
function text(v) { const n = new N('#text'); n.own = v; return n; }
const document = { createElement: t => new N(t), createTextNode: text, createDocumentFragment: () => new N('#frag') };
function el(tag, cls, t) { const e = document.createElement(tag); if (cls) e.className = cls; if (t != null) e.textContent = t; return e; }
const tags = (root, tag) => root.all(n => n.tag === tag);
const classed = (root, c) => root.all(n => n.className.split(' ').includes(c));
`

func TestWebRemoteMarkdownNodes(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM
	for _, f := range []string{"inlineNodes", "mdNodes"} {
		src += jsFunction(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+`
const out = {};
const draw = md => { const d = el('div'); d.append(mdNodes(WebConvo.markdown(md))); return d; };
const a = tags(draw('see [docs](https://example.com/a) and [bad](javascript:alert(1))'), 'a');
out.links = a.map(x => [x.href, x.target, x.rel]);
out.tag = draw('<img src=x onerror=alert(1)>').textContent;
out.tagNodes = tags(draw('<img src=x>'), 'img').length;
const tb = draw('| a | b |\n|---|--:|\n| 1 | 2 | 3 |');
out.cells = tags(tb, 'td').map(x => x.textContent);
out.tableBox = classed(tb, 'cv-x').length;
out.codeBox = classed(draw('~~~\nx = 1\n~~~'), 'cv-x').length;
out.code = draw('~~~\nx = 1\n~~~').textContent;
const l = draw('3. one\n4.\n\n- [x] done\n- [ ] todo');
out.start = tags(l, 'ol')[0].start;
out.items = tags(l, 'li').length;
out.tasks = classed(l, 'cv-box').map(x => x.textContent);
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"links": []any{[]any{"https://example.com/a", "_blank", "noopener noreferrer"}},
		"tag":   "<img src=x onerror=alert(1)>", "tagNodes": 0.0,
		"cells": []any{"1", "2", "3"}, "tableBox": 1.0, "codeBox": 1.0, "code": "x = 1",
		"start": 3.0, "items": 4.0, "tasks": []any{"☑", "☐"},
	})
}

// The conversation's fetches: none while the stamp is the one held, one at a
// time with one more for a change that came meanwhile, and a failure keeps
// what is drawn.
func TestWebRemotePollConvo(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + "\nlet inside = true;\n"
	for _, f := range []string{"openConvo", "convoStale", "fetchConvo", "pollConvo", "earlierConvo", "loadEarlier", "pendAt", "pendSend", "drawSends"} {
		src += jsFunction(t, page, f) + "\n"
	}
	src += jsBlock(t, page, "const CV = {") + `
const S = { detail: null, detailError: '' };
let calls = [], waiting = [], draws = 0, toasts = [];
const api = path => { calls.push(path); return new Promise((ok, no) => waiting.push({ ok, no })); };
const isGlobalFailure = () => false, handleApiFailure = () => {}, pageError = e => { throw e; };
const renderNote = () => {}, renderDetail = () => { draws++; }, toast = m => toasts.push(m);
console.error = () => {};
const tick = () => new Promise(r => setTimeout(r, 0));
const at = (name, rev, id = 'c') => { S.detail = { session: { name }, conversation: { id, rev } }; pollConvo(); };
const item = n => ({ id: n + '-0', kind: 'text', text: 't' + n });
const answer = async p => { waiting.shift().ok(p); await tick(); };
(async () => {
  const out = {};
  openConvo('a b');
  at('a b', 10); at('a b', 20); at('a b', 20);
  out.first = calls.slice();
  await answer({ id: 'c', rev: 10, start: 5, more: true, items: [item(10)] });
  out.second = calls.slice(1);
  await answer({ id: 'c', rev: 20, start: 20, items: [item(20)] });
  out.items = CV.cv.items.map(i => i.id);
  at('a b', 20); out.same = calls.length;
  at('a b', 30); waiting.shift().no(Object.assign(new Error('no'), { code: 'read' })); await tick();
  out.failed = [CV.err, CV.cv.items.length, calls.length];
  // An older page with nothing in it goes on to the one above.
  calls = []; loadEarlier(); loadEarlier();
  await answer({ id: 'c', rev: 30, start: 3, more: true, items: [] });
  await answer({ id: 'c', rev: 30, start: 0, more: false, items: [item(1)] });
  out.earlier = calls; out.all = CV.cv.items.map(i => i.id); out.more = CV.cv.more;
  // Another session's answer does not land, and does not hold this one up.
  calls = []; at('a b', 40); openConvo('z'); at('z', 7, 'd');
  await answer({ id: 'c', rev: 40, start: 40, items: [item(40)] });
  out.other = [calls.length, CV.cv.items.length];
  await answer({ id: 'd', rev: 7, start: 0, items: [item(7)] });
  out.mine = CV.cv.items.map(i => i.id);
  // The stamp went (after /clear): ask, and start over.
  S.detail = { session: { name: 'z' } }; pollConvo();
  await answer({ id: '', rev: 0, start: 0, items: [] });
  out.gone = [CV.cv.id, CV.cv.items.length];
  // Sends around a /clear: one the old transcript has is done with, and the
  // /clear itself is in the new one, at a lower offset than it was sent at.
  const said = (n, text) => ({ id: n + '-0', kind: 'prompt', text });
  openConvo('m'); at('m', 100); await answer({ id: 'c', rev: 100, start: 0, items: [item(90)] });
  pendSend('m', 'before'); at('m', 200); await answer({ id: 'c', rev: 200, start: 200, items: [said(150, 'before')] });
  pendSend('m', '/clear'); pendSend('m', 'after'); pendSend('other', 'x');
  at('m', 60, 'n'); await answer({ id: 'n', rev: 60, start: 0, reset: true, items: [said(5, '/clear')] });
  const shownAll = r => r.filter(p => WebConvo.shownSends(r, p.name).includes(p)).map(p => p.text);
  out.cleared = shownAll(WebConvo.settlePending(CV.pending, CV.cv, Date.now()));
  // One only queued in the old transcript has not been delivered: still shown.
  CV.pending = [];
  openConvo('m'); at('m', 100); await answer({ id: 'c', rev: 100, start: 0, items: [item(90)] });
  pendSend('m', '/clear'); pendSend('m', 'do X');
  at('m', 200); await answer({ id: 'c', rev: 200, start: 200, items: [], queued: ['/clear', 'do X'] });
  // Sent over 30 s ago and still waiting (as a render settles it against the
  // queue): the change of transcript leaves it queued, not unconfirmed.
  CV.pending = WebConvo.settlePending(CV.pending, CV.cv, Date.now()).map(p => ({ ...p }));
  CV.pending.forEach(p => { p.state = 'sent'; p.at -= 60000; });
  at('m', 60, 'n'); await answer({ id: 'n', rev: 60, start: 0, reset: true, items: [said(5, '/clear')] });
  out.queuedKept = CV.pending.filter(p => p.text === 'do X').map(p => [p.state, !!p.queued]);
  out.clearedQueued = shownAll(WebConvo.settlePending(CV.pending, CV.cv, Date.now()));
  console.log(JSON.stringify(out));
})();
`
	base := "/api/remote/conversation?name=a%20b"
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"first":  []any{base},
		"second": []any{base + "&id=c&after=10"},
		"items":  []any{"10-0", "20-0"}, "same": 2.0,
		"failed":  []any{"no", 2.0, 3.0},
		"earlier": []any{base + "&id=c&before=5", base + "&id=c&before=3"},
		"all":     []any{"1-0", "10-0", "20-0"}, "more": false,
		"other": []any{2.0, 0.0}, "mine": []any{"7-0"}, "gone": []any{"", 0.0},
		"cleared": []any{"after", "x"}, "clearedQueued": []any{"do X"},
		"queuedKept": []any{[]any{"sent", true}},
	})
}

// Nothing is approved blind: answer keys are drawn only in a view that shows
// what they answer.
func TestWebRemoteDecisionNeverBlind(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM
	for _, f := range []string{"inlineNodes", "mdNodes", "convoStale", "askNodes", "termButton", "termNote", "renderDecision", "answerNodes", "atPrompt",
		"offeredQuestion", "dialogFocusQuestion"} {
		src += jsFunction(t, page, f) + "\n"
	}
	src += jsBlock(t, page, "const DEC = {") + `
const CUT_MSG = '', showView = () => {};
const WIDE = { matches: false };
const S = { replies: [], suggestOn: false, detailError: '' };
const CV = { cv: WebConvo.create('a'), view: { view: 'chat' } };
const ds = { name: 'a', episode: 'e', dialog: true, waiting: true };
const options = [{ n: 1, label: 'Yes' }, { n: 2, label: 'No' }];
const permit = { kind: 'permit', text: 'q', block: 'rm -r build\nDo you want to proceed?', options };
const keys = (d, view, s) => {
  CV.view.view = view;
  const node = renderDecision(s || ds, d).node;
  return [tags(node, 'button').filter(b => /^(opt|key)/.test(b.className)).length, classed(node, 'ask').length];
};
const d = focus => ({ session: ds, screen: 'x', focus });
const out = {};
out.permit = keys(d(permit), 'chat');
out.permitTerm = keys(d(permit), 'term');
out.command = classed((CV.view.view = 'chat', renderDecision(ds, d(permit)).node), 'ask')[0].textContent.includes('rm -r build');
out.unread = keys(d({ kind: 'message', text: 'hi' }), 'chat');
out.unreadTerm = keys(d({ kind: 'message', text: 'hi' }), 'term');
out.loading = keys(null, 'chat');
out.loadingTerm = keys(null, 'term');
out.noScreen = keys({ session: ds, screen: '', screen_error: 'x' }, 'term');
// A prompt the parser has no layout for: its block and the bare keys, and a
// note when the block may lack its top.
const notes = () => classed(DEC.node, 'ask-note').map(n => [n.childNodes[0].textContent, tags(n, 'button').length]);
const odd = { kind: 'dialog', text: 'Fetch?', block: 'Fetch?' };
out.odd = [keys(d(odd), 'chat'), notes()];
out.oddCut = [keys(d({ ...odd, block_cut: true }), 'chat'), notes()];
out.oddCutOrder = DEC.node.children.slice(0, 3).map(n => n.className);
out.permitCut = [keys(d({ ...permit, block_cut: true }), 'chat'), notes()];
// An ask whose rows weren't read: the dialog's text with them in it, over the
// bare keys, though the conversation has the question too.
const rowless = { kind: 'ask', text: 'Which?', header: '☐ Size  ✔ Submit', block: '←  ☐ Size  ✔ Submit  →\nWhich?\n  1. Small\n❯ 2. a triangle' };
out.rowless = [keys(d({ ...rowless, block_cut: true }), 'chat'), notes()];
CV.cv = { ...CV.cv, id: 'c', rev: 5, items: [{ id: '5-0', kind: 'question', qa: [{ question: 'Which?' }], tool_id: 'q' }], open: ['q'] };
const rl = renderDecision(ds, { ...d(rowless), conversation: { id: 'c', rev: 5 } });
out.rowlessSays = [classed(rl.node, 'mono').length, tags(rl.node, 'pre')[0].textContent === rowless.block, classed(rl.node, 'ask-head').length, rl.holds];
CV.cv = WebConvo.create('a');
// The row Enter would pick is marked, and only that one.
const marked = f => (CV.view.view = 'chat', classed(renderDecision(ds, d(f)).node, 'opt').map(b => b.attrs['aria-current'] || ''));
out.marked = [marked({ ...permit, selected: 1 })];
const q0 = classed(DEC.node, 'ask')[0];
out.marked.push(marked({ ...permit, selected: 2 }), q0 === classed(DEC.node, 'ask')[0], marked(permit), marked({ ...permit, selected: 4 }));
out.oddTerm = [keys(d({ ...odd, block_cut: true }), 'term'), notes()];
// A plan's screen block has the question, not the plan.
const plan = { kind: 'plan', text: 'proceed?', block: 'proceed?', options };
out.planMissing = keys(d(plan), 'chat');
CV.cv = { ...CV.cv, id: 'c', rev: 5, items: [{ id: '5-0', kind: 'plan', text: 'Do **it**', tool_id: 't' }], open: ['t'] };
out.planStale = keys({ ...d(plan), conversation: { id: 'c', rev: 9 } }, 'chat');
out.plan = keys({ ...d(plan), conversation: { id: 'c', rev: 5 } }, 'chat');
// The same over an open plan is that plan's prompt: the plan is shown with it,
// or there are no keys.
const current = f => ({ ...d(f), conversation: { id: 'c', rev: 5 } });
out.oddPlan = keys(current(odd), 'chat');
const said = classed(DEC.node, 'ask')[0].textContent;
out.oddPlanSays = [said.indexOf('Do it') >= 0, said.indexOf('Fetch?') > said.indexOf('Do it')];
out.oddPlanTerm = keys(current(odd), 'term');
out.oddPlanStale = [keys({ ...d(odd), conversation: { id: 'c', rev: 9 } }, 'chat'), notes().length];
const holds = f => (CV.view.view = 'chat', !!renderDecision(ds, f).holds);
out.holds = [current(plan), current(odd), { ...d(odd), conversation: { id: 'c', rev: 9 } }, current({ kind: 'ask', text: 'q?', block: 'q?', options }), current(permit)].map(holds);
const cv = CV.cv;
CV.cv = { ...cv, items: [{ ...cv.items[0], text: '' }] };
out.oddPlanEmpty = [keys(current(odd), 'chat'), holds(current(odd))];
// A conversation still on its way may have a plan in it.
CV.cv = WebConvo.create('a');
out.oddUnloaded = keys(current(odd), 'chat');
CV.cv = { ...cv, open: [] };
out.oddAfterPlan = [keys(current(odd), 'chat'), holds(current(odd))];
CV.cv = cv;
const blocked = { name: 'a', episode: 'e', waiting: true, blocked: 'on a dialog' };
out.blocked = keys({ session: blocked, screen: 'x' }, 'chat', blocked);
out.blockedTerm = keys({ session: blocked, screen: 'x' }, 'term', blocked);
// Unchanged input keeps the nodes, and new suggestions keep the question's,
// so a selection and the scroll position in it survive.
CV.view.view = 'chat';
const box = f => classed(renderDecision(ds, f).node, 'ask')[0];
const cut = { ...permit, block_cut: true };
const a = box(d(cut)), b1 = classed(DEC.node, 'opt')[0];
out.kept = a === box(d({ ...cut })) && b1 === classed(DEC.node, 'opt')[0];
S.suggestOn = true;
// A dialog has no suggestions section, whatever state they are in.
out.keptOnSuggest = a === box({ ...d(cut), suggestions: { status: 'pending' } }) && classed(DEC.node, 'shimmer').length === 0 && classed(DEC.node, 'suggestions').length === 0;
out.order = DEC.node.children[0] === a && DEC.node.children[1].className === 'ask-note';
S.suggestOn = false;
out.replaced = a !== box(d(permit)) && classed(DEC.node, 'ask').length === 1 && classed(DEC.node, 'ask-note').length === 0;
console.log(JSON.stringify(out));
`
	pair := func(a, b float64) any { return []any{a, b} }
	pairAny := func(a, b any) any { return []any{a, b} }
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"permit": pair(6, 1), "permitTerm": pair(6, 0), "command": true,
		"unread": pair(0, 0), "unreadTerm": pair(8, 0), "loading": pair(0, 0), "loadingTerm": pair(0, 0),
		"noScreen": pair(0, 0), "odd": []any{pair(8, 1), []any{}},
		"oddCut":      []any{pair(8, 1), []any{pairAny("The top of this prompt may be cut off.", 1.0)}},
		"oddCutOrder": []any{"ask mono", "ask-note", "section-label"},
		"permitCut":   []any{pair(6, 1), []any{pairAny("The top of this prompt may be cut off.", 1.0)}},
		"rowless":     []any{pair(8, 1), []any{pairAny("The top of this prompt may be cut off.", 1.0)}},
		"rowlessSays": []any{1.0, true, 0.0, true},
		"marked":      []any{pairAny("true", ""), pairAny("", "true"), true, pairAny("", ""), pairAny("", "")},
		"oddTerm":     []any{pair(8, 0), []any{}},
		"oddPlan":     pair(8, 1), "oddPlanSays": []any{true, true}, "oddPlanTerm": pair(8, 0),
		"oddPlanStale": []any{pair(0, 1), 1.0}, "holds": []any{true, true, false, true, false},
		"oddPlanEmpty": []any{pair(0, 1), false}, "oddUnloaded": pair(0, 1), "oddAfterPlan": []any{pair(8, 1), false},
		"planMissing": pair(0, 1), "planStale": pair(0, 1), "plan": pair(6, 1),
		"blocked": pair(0, 0), "blockedTerm": pair(3, 0), "kept": true,
		"keptOnSuggest": true, "order": true, "replaced": true,
	})
}

// placingHarness is what the page's real renderDetail needs around it.
const placingHarness = `
const WIDE = { matches: false };
const S = { current: 'a', detail: null, detailError: '', suggestOn: false, replies: [], queue: [], viewByConductor: true };
const window = { scrollY: 0 }, main = new N('main');
LIVE = main;
const $ = () => main, byName = n => ({ name: n }), requestAnimationFrame = f => f();
let resized = () => {}, watching = 0;
class ResizeObserver { constructor(f) { resized = f; watching++; } observe() {} disconnect() { watching--; } }
const fitView = () => {};
const nop = () => {}, none = () => null;
const loadEarlier = nop, apiBanner = nop, nextBar = nop, renderComposer = nop, attachLongPress = nop, prChip = none, familyLine = none;
const TOP = el('div'), svTop = () => TOP, swatch = () => el('i'), stateClass = () => '', stateText = () => '', screenBusy = () => false;
const RAIL = el('div');
const renderRail = a => { if (a) RAIL.append(a); };
let side = true;
const answersAside = () => side, answersTop = nop;
const svNumberChips = chips => chips;
const SCR = { card: null };
const renderScreen = () => { if (!SCR.card) { SCR.card = el('div', 'screen-card'); SCR.pre = el('pre'); SCR.card.append(SCR.pre); } };
const words = n => Array.from({ length: n }, (_, i) => 'line ' + i).join('\n');
let items = [], rev = 0, extra = {};
const say = () => { rev += 10; items = items.concat({ id: rev + '-0', kind: 'text', text: 'reply ' + rev }); };
const load = () => { CV.cv = { ...CV.cv, id: 'c', rev, items }; };
// poll is a detail answer drawn: focus is the open dialog, if any.
const poll = focus => { S.detail = { session: { name: 'a', episode: 'e', waiting: true, dialog: !!focus }, screen: 'x', focus, conversation: { id: 'c', rev }, ...extra }; pickConvoView(S.detail); renderDetail(); events(); };
// events are what the browser sends after a layout: a scroll event if it
// clamped, and the observer's call.
const events = () => { if (CV.card && CV.card.isConnected) { convoScrolled(); resized(); convoScrolled(); } };
// miss is a poll that could not read the dialog that is still open.
const miss = () => { extra = { ...extra, session: { name: 'a', episode: 'e', waiting: true, dialog: true } }; poll({ kind: 'message', text: 'hi' }); delete extra.session; };
const options = [{ n: 1, label: 'Yes' }, { n: 2, label: 'No' }];
const permit = n => ({ kind: 'permit', text: 'q' + n, block: words(n), options });
const start = () => { openConvo('a'); items = []; extra = {}; S.suggestOn = false; for (let i = 0; i < 30; i++) say(); };
const top = () => CV.scroll.scrollTop, end = () => CV.scroll.scrollHeight - ROOM, gap = () => end() - top();
// askAt is where the question's top is in the scroller.
const askAt = () => classed(main, 'ask')[0].offsetTop - top();
const sg = n => ({ suggestions: { status: 'ok', items: Array.from({ length: n }, (_, i) => ({ label: 'l' + i, text: 't' + i })), question: S.q } });
const sgs = n => ({ suggestions: n < 0 ? { status: 'pending' } : sg(n).suggestions });
const rowsOf = n => Array.from({ length: n }, (_, i) => ({ n: i + 1, label: 'row ' + i }));
const read = y => { CV.scroll.scrollTop = y; convoScrolled(); };
const out = {};
`

// placingSource is the page's own drawing of an open session, and the
// functions in more.
func placingSource(t *testing.T, more ...string) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := ""
	for _, f := range append(more, "renderDetail", "openConvo", "pickConvoView", "showView", "toggleView", "convoStale", "inlineNodes", "mdNodes", "convoRow",
		"toolRun", "fillRun", "makeConvoCard", "convoAtEnd", "convoSize", "convoScrolled", "convoTook", "convoMark", "convoRest", "convoJump", "answersStart", "keepOther", "typing", "renderConvo", "convoState", "convoTail",
		"askNodes", "termButton", "termNote", "renderDecision", "answerNodes", "atPrompt", "offeredQuestion", "dialogFocusQuestion", "suggestionChip", "liveChips", "markKeyChip") {
		src += jsWhole(t, page, f) + "\n"
	}
	return src + jsLine(t, page, "FIT") + "\n" + jsLine(t, page, "CONVO_NEAR_PX") + "\n" + jsLine(t, page, "CUT_MSG") + "\n" +
		jsBlock(t, page, "const CV = {") + jsBlock(t, page, "const DEC = {") + jsBlock(t, page, "const CONVO_WHY = {")
}

// Where the reader is put, and left: the page's own drawing over a fake
// layout.
func TestWebRemoteConversationPlacing(t *testing.T) {
	src := string(webConvoJS) + fakeDOM + placingSource(t) + placingHarness
	got := runPageHarness(t, src+`
// A long question that comes up while the reader is at the end: its top.
start(); load(); poll(); out.opensAtEnd = gap();
poll(permit(30)); out.long = askAt();
poll(permit(30)); resized(); out.longPolled = askAt();
S.suggestOn = true; S.q = 'q30'; extra = sg(3);
poll(permit(30)); resized(); out.longSuggested = askAt();
say(); load(); poll(permit(30)); out.longMoreText = askAt();
ROOM = 200; resized(); poll(permit(30)); out.longLessRoom = askAt();
ROOM = 400; resized(); out.longMoreRoom = askAt();
// The next question, long and then short.
poll(permit(31)); out.nextLong = askAt();
S.suggestOn = false; poll(permit(4)); out.nextShort = gap();
// The reader goes down to the buttons: nothing pulls them back up.
poll(permit(30)); read(end()); poll(permit(30)); resized(); out.atButtons = gap();
// It closes: the end again.
poll(permit(31)); poll(); out.closed = gap();
// Opening on one: the question is known before the conversation is.
start(); poll(permit(30)); load(); poll(permit(30)); out.opensOnLong = askAt();
// Answer rows that come later (a dialog has no suggestions list to grow it) are what makes it too long.
start(); load(); const grown = permit(4); poll(grown); const fits = gap() === 0 && askAt() >= 0;
grown.options = rowsOf(8); poll(grown); out.grew = [fits, askAt()];
// A short one: the end, whole.
start(); load(); poll(); poll(permit(4)); out.short = [gap(), askAt() >= 0];
// Scrolled up: not moved, and the button goes to the question.
start(); load(); poll(); read(100); poll(permit(30)); resized(); out.up = [top(), CV.fresh.hidden];
CV.fresh.onclick(); out.upTapped = askAt();
// Scrolled up, then down to the buttons by hand: left there.
start(); load(); poll(); read(100); poll(permit(30)); read(end()); poll(permit(30)); out.upThenDown = gap();
// Near the end: moved only when something changed size.
start(); load(); poll(); read(end() - 30); poll(); poll(); resized(); out.near = gap();
say(); load(); poll(); out.nearNew = gap();
// The screen's selection marker moving is not another question.
const at = k => ({ kind: 'dialog', text: 'pick', block: words(30) + (k ? '\\n  1. Yes\\n❯ 2. No' : '\\n❯ 1. Yes\\n  2. No') });
start(); load(); poll(at(0)); out.oddLong = askAt(); read(end()); poll(at(1)); out.cursor = gap();
// Nor is the selection moving on labelled buttons, or an ask's free row typed into.
const on = n => ({ ...permit(30), selected: n });
start(); load(); poll(on(1)); poll(on(2)); out.sel = [askAt()]; read(end()); poll(on(1)); out.sel.push(gap()); read(top() - 150); const was = askAt(); poll(on(2)); out.sel.push(askAt() - was);
const typed = s => ({ kind: 'ask', text: 'pick', block: words(30) + '\n❯ 3. ' + s });
start(); load(); poll(typed('a')); read(end()); poll(typed('ab')); out.typed = gap();
// Only the card in use is watched for a change of size.
start(); load(); poll(); start(); load(); poll(); out.watching = [watching]; openConvo(''); out.watching.push(watching);
// One live card in main, whichever view; and back to the same place.
const cards = () => [classed(main, 'cv-card').length, classed(main, 'screen-card').length, main.childNodes.filter(n => n === CV.card || n === SCR.card).length].join();
start(); load(); poll(); read(140); out.cards = [cards()];
const card = CV.card; poll(); out.cards.push(cards());
toggleView(); out.cards.push(cards()); poll(); out.cards.push(cards());
toggleView(); out.cards.push(cards()); out.sameCard = card === CV.card; out.back = top();
WIDE.matches = true; poll(permit(30)); out.cards.push(cards()); toggleView(); out.cards.push(cards()); poll(permit(30)); out.cards.push(cards());
WIDE.matches = false; toggleView();
// A long question's top is still there after a look at the terminal.
start(); load(); poll(); poll(permit(30)); toggleView(); poll(permit(30)); toggleView(); out.backLong = askAt();
// A plan is in the page once: in the box, or as its row.
start(); items = items.concat({ id: '99999-0', kind: 'plan', text: 'Do it', tool_id: 't' }); rev = 99999; load(); CV.cv.open = ['t'];
const times = () => [classed(main, 'cv-plan').length, classed(main, 'ask')[0].textContent.includes('Do it')];
poll({ kind: 'dialog', text: 'proceed?', block: 'proceed?' }); out.planOdd = times();
extra = { conversation: { id: 'c', rev: 1e6 } };
poll({ kind: 'dialog', text: 'proceed?', block: 'proceed?' }); out.planOddStale = times();
extra = {};
poll({ kind: 'plan', text: 'proceed?', block: 'proceed?', options }); out.plan = times();
// What may happen to a long question while it is open, for a reader who was
// placed at its top, went down to the buttons, scrolled up, or read on into it.
const happens = {
  miss1: f => { miss(); },
  miss3: f => { miss(); miss(); miss(); },
  missText: f => { miss(); say(); load(); miss(); },
  shrink: f => { f.options = rowsOf(2); poll(f); poll(f); },
  shrinkMiss: f => { f.options = rowsOf(1); poll(f); miss(); },
  wide: f => { WIDE.matches = true; poll(f); poll(f); WIDE.matches = false; },
  wideMiss: f => { WIDE.matches = true; poll(f); miss(); WIDE.matches = false; },
  term: f => { toggleView(); poll(f); toggleView(); },
  // Two layouts before we look: the first clamps, the second has more room to
  // scroll again, so the place is neither the old one nor the end.
  relaid: f => { ROOM = 900; top(); ROOM = 500; events(); ROOM = 900; top(); ROOM = 400; events(); },
  relaidWide: f => { ROOM = 900; top(); ROOM = 300; WIDE.matches = true; poll(f); ROOM = 900; top(); ROOM = 400; WIDE.matches = false; },
};
out.through = {};
for (const [name, go] of Object.entries(happens)) {
  out.through[name] = [0, 1, 2, 3].map(who => {
    start(); load(); const f = permit(6); f.options = rowsOf(8);
    if (who === 2) { poll(); read(100); }
    poll(f);
    if (who === 1) read(end());
    if (who === 3) read(top() + 60);
    for (let i = 0; i < 2; i++) { go(f); f.options = rowsOf(8); poll(f); poll(f); }
    return who === 1 ? gap() : who === 2 ? top() : askAt();
  });
}
// Asked again after it really closed: afresh for a reader at the end.
const again = (shut, who) => {
  start(); load(); poll(); if (who === 2) read(100);
  poll(permit(30)); if (who === 1) read(end()); if (who === 3) read(top() + 60);
  shut(); poll(permit(30)); if (CV.view.view === 'term') toggleView();
  return who === 2 ? top() : askAt();
};
out.again = [0, 1, 2, 3].map(w => again(() => poll(), w));
out.againInTerm = [0, 1, 2].map(w => again(() => { toggleView(); poll(); }, w));
// A question already known does not count as new messages.
start(); load(); poll(); read(100); poll(permit(30)); CV.fresh.hidden = true; miss(); poll(permit(30)); out.notNew = CV.fresh.hidden;
console.log(JSON.stringify(out));
`)
	stays := []any{0.0, 0.0, 100.0, -60.0}
	chat, term := "1,0,1", "0,1,1"
	wantHarness(t, got, map[string]any{
		"opensAtEnd": 0.0, "long": 0.0, "longPolled": 0.0, "longSuggested": 0.0, "longMoreText": 0.0, "longLessRoom": 0.0, "longMoreRoom": 0.0,
		"nextLong": 0.0, "nextShort": 0.0, "atButtons": 0.0, "closed": 0.0, "opensOnLong": 0.0, "grew": []any{true, 0.0}, "short": []any{0.0, true},
		"up": []any{100.0, false}, "upTapped": 0.0, "upThenDown": 0.0, "near": 30.0, "nearNew": 0.0, "oddLong": 0.0, "cursor": 0.0,
		"sel": []any{0.0, 0.0, 0.0}, "typed": 0.0, "watching": []any{1.0, 0.0},
		"cards": []any{chat, chat, term, term, chat, chat, term, term}, "sameCard": true, "back": 140.0, "backLong": 0.0,
		"planOdd": []any{0.0, true}, "planOddStale": []any{1.0, false}, "plan": []any{0.0, true},
		"through": map[string]any{"miss1": stays, "miss3": stays, "missText": stays, "shrink": stays, "shrinkMiss": stays,
			"wide": stays, "wideMiss": stays, "term": stays, "relaid": stays, "relaidWide": stays},
		"again": []any{0.0, 0.0, 100.0, 0.0}, "againInTerm": []any{0.0, 0.0, 100.0}, "notNew": true,
	})
}

// unconfirmedHarness is the tail's rows as [label, text, buttons], over the
// page's own drawing with a clock the test moves.
const unconfirmedHarness = `
const renderNote = () => {};
let NOW = 1e9;
Date.now = () => NOW;
const tail = () => CV.tail.children[1];
const tailRows = () => tail().children.map(n => [(classed(n, 'cv-lab')[0] || { textContent: '' }).textContent, n.childNodes.find(c => !c.className && c.textContent && c.tagName !== 'BUTTON' && c.tag !== 'button').textContent, tags(n, 'button').length]);
const said = text => { rev += 10; items = items.concat({ id: rev + '-0', kind: 'prompt', text }); };
`

// A send that never turned up in its session's loaded conversation is drawn,
// 30 s on, as not seen yet with one Dismiss; one still sending has none. One
// that did turn up never comes back as not seen: not 30 s on, and not with the
// conversation not loaded yet after a switch away and back.
func TestWebRemoteUnconfirmedSend(t *testing.T) {
	src := string(webConvoJS) + fakeDOM + placingSource(t, "pendAt", "pendNow", "pendSend", "pendGo", "pendDrop", "pendSettle", "drawSends") + placingHarness + unconfirmedHarness
	got := runPageHarness(t, src+`
start(); load(); poll();
const shipped = pendSend('a', 'shipped'); pendSettle(shipped, true);
said('shipped'); load(); poll();
NOW += 31000; poll();
out.delivered = [tailRows(), CV.pending.map(p => p.state)];
openConvo('a'); poll();
out.reopened = CV.pending.map(p => p.state);
load(); poll();
out.reloaded = [tailRows(), CV.pending.map(p => p.state)];

CV.pending = [];
const lost = pendSend('a', 'lost words'); pendSettle(lost, true);
pendSend('a', 'in flight');
poll(); out.early = tailRows();
NOW += 31000; poll();
out.late = tailRows();
out.buttons = tags(tail(), 'button').length;
// Dismiss goes by key: the entry may have been replaced by a copy since the
// row was drawn.
CV.pending = CV.pending.map(p => ({ ...p }));
poll();
tags(tail(), 'button')[0].onclick();
out.dismissed = [tailRows(), CV.pending.map(p => p.text)];

// A failed send is removed; an unconfirmed one stays, marked so.
CV.pending = [];
const failed = pendSend('a', 'failed'); pendSettle(failed, false);
out.failed = [tailRows(), CV.pending.length];
// One still undoable is drawn from the tap, is never taken for a prompt
// already there, and goes on its way as the same row.
CV.pending = []; let undone = 0;
said('go on'); load(); poll();
const kept = pendSend('a', 'go on', [], 'held'); kept.undo = () => { undone++; pendDrop(kept); };
said('go on'); load(); poll();
out.held = [tailRows(), kept.state]; pendGo(kept); out.going = [tailRows(), CV.pending.length];
const oops = pendSend('a', 'oops', [], 'held'); oops.undo = () => { undone++; pendDrop(oops); }; poll();
tags(tail(), 'button')[0].onclick(); out.undone = [undone, tailRows()];
CV.pending = [];
const maybe = pendSend('a', 'maybe'); pendSettle(maybe, 'unconfirmed');
out.unconfirmed = CV.pending.map(p => [p.text, p.state]);
console.log(JSON.stringify(out));
`)
	row := func(lab, text string, buttons float64) any { return []any{lab, text, buttons} }
	notSeen := "Not seen in the conversation yet: check the terminal"
	wantHarness(t, got, map[string]any{
		"delivered":   []any{[]any{}, []any{"seen"}},
		"reopened":    []any{"seen"},
		"reloaded":    []any{[]any{}, []any{"seen"}},
		"early":       []any{row("", "lost words", 0), row("Sending…", "in flight", 0)},
		"late":        []any{row(notSeen, "lost words", 1), row("Sending…", "in flight", 0)},
		"buttons":     1.0,
		"dismissed":   []any{[]any{row("Sending…", "in flight", 0)}, []any{"in flight"}},
		"failed":      []any{[]any{}, 0.0},
		"held":        []any{[]any{row("Sending…", "go on", 1)}, "held"},
		"going":       []any{[]any{row("Sending…", "go on", 0)}, 1.0},
		"undone":      []any{1.0, []any{row("Sending…", "go on", 0)}},
		"unconfirmed": []any{[]any{"maybe", "unconfirmed"}},
	})
}

// A message waiting for the prompt on screen is a row at the conversation's
// end, saying when it goes in or why it did not, and Undo takes it back.
func TestWebRemoteWaitingInConversation(t *testing.T) {
	src := string(webConvoJS) + fakeDOM + placingSource(t) + pageSlice(t, string(webRemoteHTML), "// OTHERS is the", "\n// liveChips builds") + placingHarness + unconfirmedHarness
	got := runPageHarness(t, src+`
const posts = [], back = [];
const api = async (path, body) => { posts.push([path, body]); return { ok: true }; };
const pollDetail = () => {}, giveBack = (name, text) => back.push([name, text]);
const row = () => tailRows().map((r, i) => [r[0], r[1], tags(tail().children[i], 'button').map(b => b.textContent)]);
const waits = (...waiting) => { extra = { side: { waiting } }; poll(permit(4)); return row(); };
(async () => {
  start(); load(); poll(); out.none = row();
  out.failed = waits({ id: 'x', text: 'too late', error: 'the session is gone' });
  out.waits = waits({ id: 'w', text: 'and the tests' });
  await tags(tail(), 'button')[0].onclick();
  out.posts = posts; out.back = back;
  extra = {}; poll(); out.gone = row();
  out.voice = waitingRows('a', { waiting: [{ id: 'x', text: 'hm', error: 'late' }] }, true)[0].acts.map(a => a[0]);
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"none":   []any{},
		"failed": []any{[]any{"Not sent: the session is gone", "too late", []any{"Try again", "Take back"}}},
		"waits":  []any{[]any{"Sends after you answer this", "and the tests", []any{"Undo"}}},
		"posts":  []any{[]any{"/api/remote/waiting", map[string]any{"name": "a", "id": "w", "retry": false}}},
		"back":   []any{[]any{"a", "and the tests"}},
		"gone":   []any{},
		"voice":  []any{"Take back"},
	})
}

// What the answers draw besides the session itself is redrawn when it changes,
// by a poll or a tap: the reply's question, an open Other… box, the questions
// left open and what is chosen for them. Each step changes one of them only.
func TestWebRemoteDecisionRedrawsAnswers(t *testing.T) {
	src := string(webConvoJS) + fakeDOM + placingSource(t) + pageSlice(t, string(webRemoteHTML), "// OTHERS is the", "\n// liveChips builds") + placingHarness + unconfirmedHarness
	got := runPageHarness(t, src+`
Object.assign(N.prototype, { focus() {}, blur() {} });
const boxes = () => [classed(main, 'other').length, classed(main, 'other-box').length];
start(); load(); poll(); out.none = boxes();
extra = { question: 'Ship it?' }; poll(); out.asked = boxes();
classed(main, 'other')[0].onclick(); out.opened = boxes();
poll(); out.polled = boxes();
classed(main, 'other-no')[0].onclick(); out.shut = boxes();
const cards = () => classed(main, 'held').map(c => classed(c, 'held-q').map(q => q.textContent));
const chosen = () => classed(main, 'chosen').map(b => b.textContent);
const q = (question, ...labels) => ({ question, options: labels.map(label => ({ label })) });
extra = { ...extra, side: { asks: [{ id: 'h1', questions: [q('Which size?', 'Small', 'Large'), q('Which crust?', 'Thin', 'Thick')] }] } };
poll(); out.card = [cards(), chosen()];
classed(main, 'held')[0].all(n => n.tag === 'button' && n.textContent === 'Large')[0].onclick(); out.chosen = chosen();
poll(); out.chosenPolled = chosen();
extra = { question: 'Ship it?' }; poll(); out.gone = [cards(), chosen()];
console.log(JSON.stringify(out));
`)
	large := []any{"Large"}
	wantHarness(t, got, map[string]any{
		"none": []any{0.0, 0.0}, "asked": []any{1.0, 0.0}, "opened": []any{0.0, 1.0}, "polled": []any{0.0, 1.0}, "shut": []any{1.0, 0.0},
		"card":   []any{[]any{[]any{"Which size?", "Which crust?"}}, []any{}},
		"chosen": large, "chosenPolled": large, "gone": []any{[]any{}, []any{}},
	})
}

// Enter in an Other… box answers, once however long it takes; a line break, a
// word being composed and a held key do not. A redraw takes the box out of the
// page, and puts it back with the focus and the caret where they were.
func TestWebRemoteOtherBoxTyping(t *testing.T) {
	src := string(webConvoJS) + fakeDOM + placingSource(t) + pageSlice(t, string(webRemoteHTML), "// OTHERS is the", "\n// liveChips builds") + placingHarness + unconfirmedHarness
	got := runPageHarness(t, src+`
// As in a browser, what has the focus loses it when it leaves the page; here
// the caret goes too.
document.body = document.activeElement = el('body');
const takeOut = N.prototype.remove;
Object.assign(N.prototype, {
  addEventListener(ev, f) { (this.on = this.on || {})[ev] = f; },
  focus() { document.activeElement = this; if (this.on && this.on.focus) this.on.focus(); },
  blur() { if (document.activeElement !== this) return; document.activeElement = document.body; if (this.on && this.on.blur) this.on.blur(); },
  setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; },
  remove() {
    takeOut.call(this);
    const at = document.activeElement;
    if (at !== document.body && !at.isConnected) { document.activeElement = document.body; at.setSelectionRange(0, 0); lost++; }
  },
});
let lost = 0, land;
const sent = [], doSend = (name, episode, text, opts) => { sent.push([name, episode, text, !!opts.answer]); return new Promise(r => { land = r; }); };
(async () => {
  start(); load(); extra = { question: 'Ship it?' }; poll();
  classed(main, 'other')[0].onclick();
  const box = classed(main, 'other-input')[0];
  box.value = 'not yet'; box.setSelectionRange(2, 5);
  const now = () => [document.activeElement === box, box.isConnected, box.value, box.selectionStart, box.selectionEnd, document.body.classList.contains('othering')];
  out.typing = now();
  extra = { ...extra, side: { asks: [{ id: 'h1', questions: [{ question: 'Which size?', options: [{ label: 'Small' }] }] }] } };
  poll(); out.redrawn = now(); out.lost = lost > 0; out.card = classed(main, 'held').length;
  const enter = o => { let stopped = false; box.on.keydown({ key: 'Enter', shiftKey: false, isComposing: false, repeat: false, preventDefault() { stopped = true; }, ...o }); return [stopped, sent.length]; };
  out.not = [enter({ shiftKey: true }), enter({ isComposing: true }), enter({ repeat: true })];
  out.enter = enter(); out.again = enter(); out.sent = sent;
  land(true); await new Promise(r => setTimeout(r, 0));
  out.landed = [box.value, classed(main, 'other-box').length, sent.length];
  console.log(JSON.stringify(out));
})();
`)
	typing, not := []any{true, true, "not yet", 2.0, 5.0, true}, []any{false, 0.0}
	wantHarness(t, got, map[string]any{
		"typing": typing, "redrawn": typing, "lost": true, "card": 1.0,
		"not": []any{not, not, not}, "enter": []any{true, 1.0}, "again": []any{true, 1.0},
		"sent":   []any{[]any{"a", "e", "not yet", true}},
		"landed": []any{"", 0.0, 1.0},
	})
}

// A session with a message that was not sent says so in its row, on the
// switchboard and in the sidebar, from the poll that says it.
func TestWebRemoteUnsentRows(t *testing.T) {
	page := string(webRemoteHTML)
	got := runPageHarness(t, boardSource(t)+`
const marks = () => { renderSwitchboard(); return SW.list.querySelectorAll('.sw-row').flatMap(r => classed(r, 'unsent').map(b => [r.dataset.name, b.textContent])); };
S.sessions = [row('api'), row('remix-3')]; out.none = marks();
S.sessions = [row('api'), row('remix-3', { unsent: true })]; out.unsent = marks();
console.log(JSON.stringify(out));
`)
	want := func(mark string) map[string]any {
		return map[string]any{"none": []any{}, "unsent": []any{[]any{"remix-3", mark}}}
	}
	wantHarness(t, got, want("NOT SENT"))

	src := fakeDOM + `
N.prototype.querySelectorAll = function (sel) { return this.all(n => n.className.split(' ').includes(sel.slice(1))); };
const S = { current: '', queue: [], sessions: [] }, byName = n => S.sessions.find(s => s.name === n) || null;
const openSession = () => {}, prChip = () => null, swatch = () => el('div'), stateText = s => s.state, stateClass = () => '', blockerGlyph = (r, other) => other;
const side = el('div'), list = el('div'), $ = id => id === 'sidebar' ? side : list;
let groupBy = 'status';
` + jsLine(t, page, "SW_GROUP_CLOSING") + "\n" + jsLine(t, page, "sidebarSig") + "\n" + string(webCountdownJS)
	for _, f := range []string{"backText", "sessionRow", "statusGroups", "projectGroups", "sessionGroups", "familyOrder", "fillSessionList", "renderSidebar"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got = runPageHarness(t, src+`
const out = {}, row = (name, o) => ({ name, state: 'Idle', family_group: 0, ...o });
const compact = false; // the switchboard's list mode
const marks = () => { renderSidebar(); return classed(list, 'row-name').flatMap(r => classed(r, 'row-unsent').map(b => [classed(r, 'nm')[0].textContent, b.textContent])); };
S.sessions = [row('api'), row('remix-3')]; out.none = marks();
S.sessions = [row('api'), row('remix-3', { unsent: true })]; out.unsent = marks();
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, want("not sent"))
}

// A message that stops trying on a session not on screen is said once: not at
// every poll after, nor for one already so when the page loaded, nor for the
// session on screen, which shows it itself.
func TestWebRemoteUnsentToast(t *testing.T) {
	got := runPageHarness(t, `
globalThis.setTimeout = () => 0;
const nop = () => {}, document = { hidden: false }, WebConductor = { bannerStyle: nop }, S = { current: 'c', sessions: [] }, toasts = [];
const applyPriorityHolds = nop, renderMeters = nop, setSignedOut = nop, forgetStale = nop, pruneDrafts = nop, settleEndPending = nop, awaitNewTick = nop, conductTick = nop, render = nop;
const toast = m => toasts.push(m), byName = n => S.sessions.find(s => s.name === n), handleApiFailure = e => { throw e; }, pageError = e => { throw e; };
let inside = true, queueSeq = 0, queueTimer = 0, unsent = [];
const api = async () => ({ queue: [], sessions: ['a', 'b', 'c'].map(name => ({ name, unsent: unsent.includes(name) })) });
`+jsFunction(t, string(webRemoteHTML), "pollQueue")+`
(async () => {
  const out = {};
  const poll = async (...names) => { unsent = names; await pollQueue(); return toasts.splice(0).map(m => ['a', 'b', 'c'].filter(n => m.includes(' ' + n + ' '))); };
  out.loaded = await poll('a');
  out.turned = await poll('a', 'b');
  out.next = await poll('a', 'b');
  out.onScreen = await poll('a', 'b', 'c');
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"loaded": []any{}, "turned": []any{[]any{"b"}}, "next": []any{}, "onScreen": []any{},
	})
}

// jsWhole is the page's top-level function name up to the brace that closes it
// at the start of a line, which jsFunction gets wrong when a parameter is a
// pattern.
func jsWhole(t *testing.T, page, name string) string {
	t.Helper()
	i := strings.Index(page, "\nfunction "+name+"(")
	if i < 0 {
		t.Fatalf("function %s not found in the page", name)
	}
	src := page[i+1:]
	if line, _, _ := strings.Cut(src, "\n"); strings.HasSuffix(line, "}") {
		return line
	}
	n := strings.Index(src, "\n}\n")
	if n < 0 {
		t.Fatalf("function %s never closes", name)
	}
	return src[:n+2]
}

// jsBlock is the page's top-level declaration that starts with head, up to
// its closing line.
func jsBlock(t *testing.T, page, head string) string {
	t.Helper()
	i := strings.Index(page, "\n"+head)
	if i < 0 {
		t.Fatalf("%q not found in the page", head)
	}
	n := strings.Index(page[i+1:], "\n};\n")
	if n < 0 {
		t.Fatalf("%q never closes", head)
	}
	return page[i+1 : i+1+n+4]
}

// A conversation the lobby could not read is not "no conversation yet": the
// page keeps the chat view and offers a retry; and a Load earlier in flight
// when the session goes does not leave the button dead.
func TestWebRemoteConversationReadErrorPage(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM + "\nlet inside = true;\n"
	for _, f := range []string{"convoStale", "fetchConvo", "pollConvo", "pickConvoView", "convoState"} {
		src += jsFunction(t, page, f) + "\n"
	}
	src += jsBlock(t, page, "const CV = {") + `
const S = { detail: null, detailError: '' };
let draws = 0, polled = 0;
const api = () => Promise.reject(Object.assign(new Error('gone'), { code: 'gone' }));
const isGlobalFailure = () => false, handleApiFailure = () => {}, pageError = e => { throw e; };
const renderDetail = () => { draws++; };
const pollDetail = () => { polled++; };
console.error = () => {};
(async () => {
  const out = {};
  const d = extra => ({ session: { name: 'a' }, ...extra });
  CV.cv = { ...WebConvo.create('a') };
  const pick = x => { pickConvoView(x); return [CV.view.view, CV.view.reason]; };
  out.none = pick(d({}));
  out.readErr = pick(d({ conversation_error: "can't read the conversation" }));
  CV.state = new N('div');
  convoState(d({ conversation_error: "can't read the conversation" }));
  out.text = CV.state.dataset.text;
  out.retry = CV.state.children.length === 1;
  CV.state.children[0].onclick(); out.polled = polled;
  convoState(d({}));
  out.noneText = CV.state.dataset.text;
  // gone while Load earlier is pending
  S.detail = { session: { name: 'a' }, conversation: { id: 'c', rev: 5 } };
  CV.cv = { ...WebConvo.create('a') }; CV.earlier = true;
  await pollConvo();
  out.earlier = CV.earlier;
  console.log(JSON.stringify(out));
})();
`
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"none":     []any{"term", "none"},
		"readErr":  []any{"chat", ""},
		"text":     "Couldn’t read the conversation",
		"retry":    true,
		"polled":   1.0,
		"noneText": "There is no conversation to show yet.",
		"earlier":  false,
	})
	if !strings.Contains(page, `id="cfLink" rel="noopener noreferrer"`) {
		t.Error("the Cloudflare sign-in link needs rel=noopener noreferrer")
	}
}

// While a phone's answers are under what is in view, a button says what they
// are and goes to them; it goes before the one for new messages.
func TestWebRemoteJumpToAnswers(t *testing.T) {
	got := runPageHarness(t, string(webConvoJS)+fakeDOM+placingSource(t)+placingHarness+`
const look = () => [CV.jump.hidden ? '' : CV.jump.textContent, CV.card.classList.contains('jumps')];
const up = () => { read(0); convoJump(); return look(); };
start(); load(); poll(); out.nothing = up();
S.q = ''; start(); S.suggestOn = true;
load(); extra = sg(3); poll(); out.atEnd = look(); out.three = up();
CV.jump.onclick(); out.went = [look()[0], Math.abs(DEC.node.offsetTop - top()) < ROOM];
extra = sg(1); poll(); out.one = up();
say(); load(); poll(); out.withNew = [look()[0], CV.fresh.hidden];
FIT.chat = FIT.kb = true; out.keyboard = up(); FIT.chat = FIT.kb = false;
start(); load(); poll(); read(0); poll(permit(4)); out.asked = look();
// A prompt taller than the room opens at its top: the answers are still below,
// and the button goes to them, not to the top of the question again.
start(); load(); poll(); poll(permit(30)); convoJump(); out.long = [askAt(), look()[0]];
let focused = 0; DEC.node.all(n => n.tag === 'button').forEach(b => { b.focus = () => { focused++; }; });
CV.jump.onclick(); const opts = classed(main, 'opts')[0]; out.longWent = [look()[0], opts.offsetTop >= top() && opts.offsetTop < top() + ROOM, focused];
// A button in the question itself, "See it in the terminal", isn't an answer.
start(); load(); poll(); poll(permit(30)); convoJump();
const cut = el('button', 'cut'), got = []; DEC.box[DEC.box.length - 1].append(cut);
DEC.node.all(n => n.tag === 'button').forEach(b => { b.focus = () => got.push(b.className.split(' ')[0]); });
CV.jump.onclick(); out.pastCut = got;
WIDE.matches = true; poll(permit(4)); convoJump(); out.wide = look();
console.log(JSON.stringify(out));
`)
	none := []any{"", false}
	wantHarness(t, got, map[string]any{
		"nothing": none, "atEnd": none, "three": []any{"✦ 3 suggestions ↓", true}, "went": []any{"", true},
		"one": []any{"✦ 1 suggestion ↓", true}, "withNew": []any{"✦ 1 suggestion ↓", false}, "keyboard": none,
		"asked": []any{"Answer ↓", true}, "long": []any{0.0, "Answer ↓"}, "longWent": []any{"", true, 1.0}, "pastCut": []any{"opt"}, "wide": none,
	})
}
