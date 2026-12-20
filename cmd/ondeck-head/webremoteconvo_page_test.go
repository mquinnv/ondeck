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

// fakeDOM is as much of a DOM as the page's drawing functions need. text is a
// node's whole text.
const fakeDOM = `
class N {
  constructor(tag) { this.tag = tag; this.childNodes = []; this.dataset = {}; this.style = {}; this.attrs = {}; this.className = ''; this.own = '';
    const self = this; this.classList = { add(c) { self.className = (self.className + ' ' + c).trim(); } }; }
  append(...xs) { xs.forEach(x => { if (x instanceof N && x.tag === '#frag') this.append(...x.childNodes.splice(0)); else this.childNodes.push(x instanceof N ? x : text(String(x))); }); }
  replaceChildren(...xs) { this.childNodes = []; this.append(...xs); }
  setAttribute(k, v) { this.attrs[k] = v; }
  set textContent(v) { this.childNodes = []; this.own = v; }
  get textContent() { return this.own + this.childNodes.map(c => c.textContent).join(''); }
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
	for _, f := range []string{"openConvo", "convoStale", "fetchConvo", "pollConvo", "earlierConvo", "loadEarlier"} {
		src += jsFunction(t, page, f) + "\n"
	}
	src += jsBlock(t, page, "const CV = {") + `
const S = { detail: null, detailError: '' };
let calls = [], waiting = [], draws = 0, toasts = [];
const api = path => { calls.push(path); return new Promise((ok, no) => waiting.push({ ok, no })); };
const isGlobalFailure = () => false, handleApiFailure = () => {}, pageError = e => { throw e; };
const renderDetail = () => { draws++; }, toast = m => toasts.push(m);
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
	})
}

// Nothing is approved blind: answer keys are drawn only in a view that shows
// what they answer.
func TestWebRemoteDecisionNeverBlind(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM
	for _, f := range []string{"inlineNodes", "mdNodes", "convoStale", "askNodes", "termButton", "termNote", "renderDecision", "answerNodes",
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
out.unknown = keys(d({ kind: 'dialog', text: 't', block: 'Fetch?' }), 'chat');
// A plan's screen block has the question, not the plan.
const plan = { kind: 'plan', text: 'proceed?', block: 'proceed?', options };
out.planMissing = keys(d(plan), 'chat');
CV.cv = { ...CV.cv, id: 'c', rev: 5, items: [{ id: '5-0', kind: 'plan', text: 'Do **it**', tool_id: 't' }], open: ['t'] };
out.planStale = keys({ ...d(plan), conversation: { id: 'c', rev: 9 } }, 'chat');
out.plan = keys({ ...d(plan), conversation: { id: 'c', rev: 5 } }, 'chat');
const blocked = { name: 'a', episode: 'e', waiting: true, blocked: 'on a dialog' };
out.blocked = keys({ session: blocked, screen: 'x' }, 'chat', blocked);
out.blockedTerm = keys({ session: blocked, screen: 'x' }, 'term', blocked);
// Unchanged input keeps the nodes, so a selection in them survives.
CV.view.view = 'chat';
const a = renderDecision(ds, d(permit)).node.childNodes[0];
out.kept = a === renderDecision(ds, d({ ...permit })).node.childNodes[0];
console.log(JSON.stringify(out));
`
	pair := func(a, b float64) any { return []any{a, b} }
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"permit": pair(6, 1), "permitTerm": pair(6, 0), "command": true,
		"unread": pair(0, 0), "unreadTerm": pair(8, 0), "loading": pair(0, 0), "loadingTerm": pair(0, 0),
		"noScreen": pair(0, 0), "unknown": pair(8, 1),
		"planMissing": pair(0, 1), "planStale": pair(0, 1), "plan": pair(6, 1),
		"blocked": pair(0, 0), "blockedTerm": pair(3, 0), "kept": true,
	})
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
