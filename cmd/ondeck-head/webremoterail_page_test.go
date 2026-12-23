package main

import (
	"strings"
	"testing"
)

// railNodes gives the harness its elements by id, with the rail as it is in
// the page: #svRail around #railAnswers and #railFacts.
const railNodes = `
const rail = $('svRail'), answers = $('railAnswers'), facts = $('railFacts');
rail.append(answers, facts); rail.className = 'hidden';
`

// railSource is the page's own drawing of an open session, as placingSource
// has it, with each element its own node.
func railSource(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	harness := strings.Replace(placingHarness, "const $ = () => main,", "const ids = { main }, $ = id => ids[id] = ids[id] || el('div'),", 1)
	harness = strings.Replace(harness, "const renderRail = (ds, a) => { if (a) RAIL.append(a); };", "", 1)
	return string(webConvoJS) + fakeDOM + placingSource(t, "fillKept", "renderRail", "hideRail", "chooseDigit") + harness + railNodes +
		"const svHead = () => ({ line: [], rest: [el('p', null, 'fact')] });\n" + jsWhole(t, page, "renderSleeper") + `
N.prototype.click = function () { this.onclick(); };
N.prototype.querySelector = function (sel) {
  const m = /^(\.opt)?\[data-key="(\d)"\]$/.exec(sel);
  return this.all(n => n.dataset.key === m[2] && (!m[1] || n.classList.contains('opt')))[0] || null;
};
const both = [main, rail], found = f => both.map(r => r.all(f).length);
const digits = r => r.all(n => n.dataset.key !== undefined).map(n => n.dataset.key).join('');
`
}

// On a wide screen the question is in the main column and its answers in the
// rail; on a phone they are one node. Going between the two loses neither and
// draws neither twice.
func TestWebRemoteRailPlacement(t *testing.T) {
	got := runPageHarness(t, railSource(t)+`
const ask = { kind: 'ask', text: 'Which size?', header: 'Size', block: 'Which size?', options };
const ds = { name: 'a', episode: 'e', waiting: true, dialog: true }, d = { session: ds, screen: 'x', focus: ask };
CV.view = { view: 'chat' };
const says = (n, s) => !!n && n.textContent.includes(s);
const look = wide => { WIDE.matches = wide; const r = renderDecision(ds, d);
  return [r.ask && [says(r.ask, 'Which size?'), digits(r.ask)], says(r.node, 'Which size?'), digits(r.node), says(r.node, 'Yes') && says(r.node, 'No')]; };
out.parts = [true, false, true, false].map(look);
WIDE.matches = true; out.noAsk = renderDecision(ds, { ...d, focus: { kind: 'message', text: 'hi' } }).ask;

// The whole view: [main, rail] counts of the question and of each digit.
start(); load();
const count = () => [found(n => n.className.split(' ').includes('ask')), found(n => n.dataset.key === '1'), found(n => n.dataset.key === '2')];
out.view = [true, false, true, true, false].map(wide => { WIDE.matches = wide; if (!wide) hideRail(); poll(ask); return count(); });
// The nodes last through polls, and through new answers to the same question.
WIDE.matches = true; poll(ask); const box = classed(main, 'ask')[0], btn = classed(rail, 'opt')[0];
poll({ ...ask }); out.kept = [box === classed(main, 'ask')[0], btn === classed(rail, 'opt')[0]];
poll({ ...ask, selected: 2 }); out.keptBox = box === classed(main, 'ask')[0];
// A question with a note under it keeps their order in either place.
const odd = { kind: 'dialog', text: 'Fetch?', block: 'Fetch?', block_cut: true };
out.noted = [true, false, true].map(wide => { WIDE.matches = wide; const r = renderDecision(ds, { ...d, focus: odd });
  return (r.ask || r.node).children.slice(0, 2).map(n => n.className).join(); });
// In the terminal the screen has the question, so only the answers show.
poll(ask); toggleView(); out.term = count();
toggleView(); out.back = count();
// It closes and the session works on: nothing is left of it on either side.
extra = { session: { name: 'a', episode: 'f' } }; poll(); out.closed = [count(), answers.childNodes.length, main.childNodes.filter(n => n === DEC.ask).length];
// Nor does the empty node stay in a phone's conversation when the window widens.
WIDE.matches = false; hideRail(); poll(); WIDE.matches = true; poll(); out.widened = [answers.childNodes.length, DEC.node.parentNode === null];
extra = {};

// 1-9 press the answer wherever it is; with the rail put away there is none.
const pressed = [];
const press = () => { classed(rail, 'opt').concat(classed(main, 'opt')).forEach(b => { b.onclick = () => pressed.push(b.dataset.key); }); return chooseDigit('2'); };
WIDE.matches = true; poll(ask); out.wideKey = [press(), pressed.join()];
hideRail(); out.hiddenKey = [chooseDigit('2'), pressed.join()];
WIDE.matches = false; poll(ask); out.phoneKey = [press(), pressed.join()];
console.log(JSON.stringify(out));
`)
	wide := []any{[]any{true, ""}, false, "12", true}
	phone := []any{nil, true, "12", true}
	counts := func(main, rail float64) []any {
		return []any{[]any{main, rail}}
	}
	inWide := append(counts(1, 0), []any{0.0, 1.0}, []any{0.0, 1.0})
	inPhone := append(counts(1, 0), []any{1.0, 0.0}, []any{1.0, 0.0})
	inTerm := append(counts(0, 0), []any{0.0, 1.0}, []any{0.0, 1.0})
	none := append(counts(0, 0), []any{0.0, 0.0}, []any{0.0, 0.0})
	wantHarness(t, got, map[string]any{
		"parts": []any{wide, phone, wide, phone}, "noAsk": nil,
		"view": []any{inWide, inPhone, inWide, inWide, inPhone},
		"kept": []any{true, true}, "keptBox": true,
		"noted": []any{"ask mono,ask-note", "ask mono,ask-note", "ask mono,ask-note"},
		"term":  inTerm, "back": inWide, "closed": []any{none, 0.0, 0.0}, "widened": []any{0.0, true},
		"wideKey": []any{nil, "2"}, "hiddenKey": []any{false, "2"}, "phoneKey": []any{nil, "2,2"},
	})
}

// The rail has what the head has no room for, whether or not there is
// anything to answer, and a poll that changes none of it leaves its nodes and
// its scroll position alone.
func TestWebRemoteRailFacts(t *testing.T) {
	page := string(webRemoteHTML)
	src := strings.Replace(headSource(t), "const swMeterBar = () => el('span'), swMeterRow = () => el('div');", "", 1)
	for _, f := range []string{"renderRail", "swMeterRow", "swMeterBar", "paceTick", "swResetText"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+railNodes+`
const DEC = { key: '' }, busy = { ...row, state: 'Thinking', waiting: false };
WIDE.matches = true;
const page = el('div'); LIVE = page; page.append(rail);
S.budget = { five_hour: { used_pct: 38 }, weekly: { used_pct: 61, pace_pct: 50 }, burn: { fill_pct: 10, per_hour: 3 }, models: [{ name: 'Fable', used_pct: 24 }] };
renderRail(busy, null);
out.busy = [shown(rail), answers.childNodes.length, ['the work', 'the prompt', 'ctx42%'].filter(x => !facts.textContent.includes(x)), facts.textContent.includes('the topic')];
out.order = facts.children.map(n => n.className + ':' + n.textContent.slice(0, 5).trim());
out.meters = classed(facts, 'sv-meters')[0].children.map(n => n.children[0].textContent.trim());
S.budget = { five_hour: { off: true }, weekly: { used_pct: 61 } };
renderRail(busy, null); out.off = classed(facts, 'sv-meters')[0].children.map(n => n.children[0].textContent.trim());
const head = svTop(busy, document.createDocumentFragment());
out.head = [head.textContent.split('the topic').length - 1, classed(head, 'sv-topic').map(n => n.textContent), head.textContent.indexOf('the topic') > head.textContent.indexOf('waiting')];
out.headNoTopic = classed(svTop({ ...busy, topic: '' }, document.createDocumentFragment()), 'sv-topic').map(n => n.textContent);
out.headNone = classed(svTop({ name: 'a' }, document.createDocumentFragment()), 'sv-topic').length;

const was = facts.childNodes.slice(); renderRail({ ...busy }, null);
out.same = was.length > 0 && was.length === facts.childNodes.length && was.every((n, i) => n === facts.childNodes[i]);
const a = el('div', null, 'the answers'); renderRail(busy, a); renderRail(busy, a);
out.answers = [answers.childNodes.length, answers.firstChild === a];
// The scroll position is the reader's until the session or question changes.
facts.append = () => {}; ROOM = 10;
const at = f => { rail.scrollTop = 30; f(); renderRail(busy, a); return rail.scrollTop; };
renderRail(busy, a);
out.scroll = [at(() => {}), at(() => { DEC.key = 'q'; }), at(() => {}), at(() => { S.current = 'b'; }), at(() => {})];
delete facts.append;

const says = s => { renderRail(s, null); return facts.textContent; };
out.deferred = says({ ...busy, deferred: true, defer_reason: 'the review' }).includes('the review');
out.closing = says({ ...busy, closing: 'wrapping up' }).includes('wrapping up');
const asleep = says({ ...row, sleeping: true, deferred: true, defer_reason: 'the vendor' });
out.sleeping = [answers.childNodes.length, ['the work', 'the prompt', 'the vendor'].filter(x => !asleep.includes(x))];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"busy":   []any{true, 0.0, []any{}, false},
		"order":  []any{"sv-row:now", "sv-row:last", "sv-meters:ctx42"},
		"meters": []any{"ctx", "5h", "burn", "wk", "fable"}, "off": []any{"ctx", "5h", "wk"},
		"head": []any{1.0, []any{"the topic"}, true}, "headNoTopic": []any{"the work"}, "headNone": 0.0,
		"same": true, "answers": []any{1.0, true}, "scroll": []any{30.0, 0.0, 30.0, 0.0, 30.0},
		"deferred": true, "closing": true, "sleeping": []any{0.0, []any{}},
	})
}

// A sleeping session has no answers, but its rail has its facts; what was
// asked before it slept is gone from both columns.
func TestWebRemoteRailSleeper(t *testing.T) {
	got := runPageHarness(t, railSource(t)+`
const setComposerHeight = nop, svFooter = n => n;
WIDE.matches = true; start(); load(); poll(permit(4));
out.asked = [found(n => n.className.split(' ').includes('ask')), digits(rail)];
renderSleeper({ name: 'a', sleeping: true });
out.asleep = [found(n => n.className.split(' ').includes('ask')), digits(rail), rail.classList.contains('hidden'), facts.textContent, main.textContent.includes('Undefer')];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"asked":  []any{[]any{1.0, 0.0}, "12"},
		"asleep": []any{[]any{0.0, 0.0}, "", false, "fact", true},
	})
}

// The rail is the open session's: every other view puts it away, with the
// answers in it.
func TestWebRemoteRailLeaves(t *testing.T) {
	page := string(webRemoteHTML)
	src := headSource(t)
	for _, f := range []string{"render", "hideRail", "renderRail", "renderEmpty", "renderSetup"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+jsLine(t, page, "IS_BUSY")+railNodes+`
const DEC = { key: '' };
document.title = ''; document.body = el('body');
let board = false, checking = false;
const swShown = () => WIDE.matches && board;
const nop = () => {}, loadAccessUrl = nop, renderSidebar = nop, renderSheet = nop, renderSwitchboard = nop, renderDetail = nop, fitView = nop, setComposerHeight = nop, apiBanner = nop, addEventListener = nop;
$('sheet').classList.add('hidden');
Object.assign(S, { sessions: [], signIn: '', setupError: '' });
const renderSessionView = () => { renderRail(row, el('div', null, 'the answers')); };
const open = () => { WIDE.matches = true; board = false; inside = true; S.current = 'a'; render(); return look(); };
const look = () => [shown(rail), answers.childNodes.length];
load();
out.open = open(); render(); out.again = look();
board = true; render(); out.switchboard = look(); out.back = open();
WIDE.matches = false; render(); out.phone = look(); out.wideAgain = open();
inside = false; render(); out.signedOut = look(); open();
S.current = ''; renderEmpty(); out.gone = look(); open();
renderSetup(true); out.setup = look();
console.log(JSON.stringify(out));
`)
	on, off := []any{true, 1.0}, []any{false, 0.0}
	wantHarness(t, got, map[string]any{
		"open": on, "again": on, "switchboard": off, "back": on, "phone": off, "wideAgain": on, "signedOut": off, "gone": off, "setup": off,
	})
}

// The room under the pinned head follows its height, so that a banner coming
// or going moves the rail and not over it.
func TestWebRemoteRailTop(t *testing.T) {
	got := runPageHarness(t, headSource(t)+`
const vars = {};
document.documentElement = { style: { setProperty(k, v) { vars[k] = v; } } };
const main = el('div'); LIVE = main;
const frag = (...ns) => { const f = document.createDocumentFragment(); f.append(...ns); return f; };
const top = svTop(row, frag()); main.append(top); headResized();
const plain = parseInt(vars['--sv-top-h']);
svTop(row, frag(el('div', 'banner', 'Refresh failed'))); headResized();
out.grew = [plain > 0, parseInt(vars['--sv-top-h']) - plain];
svTop(row, frag()); headResized(); out.back = parseInt(vars['--sv-top-h']) - plain;
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{"grew": []any{true, 20.0}, "back": 0.0})
}
