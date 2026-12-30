package main

import (
	"regexp"
	"strings"
	"testing"
)

// railNodes gives the harness its elements by id, with the rail as it is in
// the page: #svRail around #railAnswers.
const railNodes = `
const rail = $('svRail'), answers = $('railAnswers');
rail.append(answers); rail.className = 'hidden';
`

// railSource is the page's own drawing of an open session, as placingSource
// has it, with each element its own node.
func railSource(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	harness := strings.Replace(placingHarness, "const $ = () => main,", "const ids = { main }, $ = id => ids[id] = ids[id] || el('div'),", 1)
	harness = strings.Replace(harness, "const renderRail = a => { if (a) RAIL.append(a); };", "", 1)
	harness = strings.Replace(harness, ", answersTop = nop;", ";\ndocument.body = el('body');", 1)
	return string(webConvoJS) + fakeDOM + placingSource(t, "fillKept", "renderRail", "hideRail", "answersTop", "digitButton", "chooseDigit", "tickDigit") + harness + railNodes +
		jsWhole(t, page, "renderSleeper") + `
N.prototype.click = function () { this.onclick(); };
N.prototype.querySelector = function (sel) {
  const m = /^(?:\.([\w-]+))?(?:\[data-key="(\d)"\])?$/.exec(sel);
  return this.all(n => (!m[2] || n.dataset.key === m[2]) && (!m[1] || n.classList.contains(m[1])))[0] || null;
};
N.prototype.prepend = function (x) { this.insertBefore(x, this.firstChild); };
const both = [main, rail], found = f => both.map(r => r.all(f).length);
const digits = r => r.all(n => n.dataset.key !== undefined).map(n => n.dataset.key).join('');
`
}

// On a wide screen with its answers aside, the question is in the main column
// and they are in the rail; on a phone they are one node. Going between the two loses neither and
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

// Under the conversation, the answers follow the question and are over the
// message box. Moving them aside and back draws neither twice, a poll leaves the
// nodes where they are, and with nothing to answer there is neither.
func TestWebRemoteAnswersUnder(t *testing.T) {
	got := runPageHarness(t, railSource(t)+`
const ask = { kind: 'ask', text: 'Which size?', header: 'Size', block: 'Which size?', options };
CV.view = { view: 'chat' }; WIDE.matches = true; side = false;
start(); load();
const order = () => main.childNodes.map(n => n === TOP ? 'top' : n === CV.card ? 'talk' : n === SCR.card ? 'screen' : n === DEC.ask ? 'ask' : n === DEC.node ? 'answers' : '?').join(' ');
const look = () => [order(), digits(main), digits(rail), rail.classList.contains('hidden')];
const working = () => { extra = { session: { name: 'a', episode: 'f' } }; poll(); extra = {}; };
working(); out.none = look();
poll(ask); out.under = look();
const node = DEC.node; let moved = 0; const was = node.remove; node.remove = function () { moved++; was.call(this); };
poll(ask); poll({ ...ask, selected: 2 }); out.still = [order(), moved];
side = true; poll(ask); out.aside = look();
side = false; poll(ask); out.back = look();
toggleView(); out.term = look(); toggleView();
WIDE.matches = false; poll(ask); out.phone = [DEC.node.parentNode === CV.col, digits(main)];
WIDE.matches = true; poll(ask); out.wideAgain = look();
working(); out.closed = look();
console.log(JSON.stringify(out));
`)
	under := []any{"top talk ask answers", "12", "", true}
	none := []any{"top talk", "", "", true}
	wantHarness(t, got, map[string]any{
		"none": none, "under": under, "still": []any{"top talk ask answers", 0.0},
		"aside": []any{"top talk ask", "", "12", false}, "back": under, "term": []any{"top screen answers", "12", "", true},
		"phone": []any{true, "12"}, "wideAgain": under, "closed": none,
	})
}

// The wide layout is chosen twice, by the styles and by the script. They must
// agree, or a window between them has half of each.
func TestWebRemoteWideBreakpoint(t *testing.T) {
	page := string(webRemoteHTML)
	js := regexp.MustCompile(`const WIDE = matchMedia\('([^']+)'\)`).FindStringSubmatch(page)
	if js == nil {
		js = regexp.MustCompile(`const WIDE = window\.matchMedia\('([^']+)'\)`).FindStringSubmatch(page)
	}
	if js == nil || !strings.Contains(page, "@media "+js[1]+" {") {
		t.Fatalf("no @media block for the script's wide query %q", js)
	}
}

// The wide head is the terminal's: its line, the gauges, then the topic, now
// and last rows, and the close and defer rows when there is something to say.
// A poll that changes none of it leaves its nodes alone.
func TestWebRemoteWideHead(t *testing.T) {
	page := string(webRemoteHTML)
	src := strings.Replace(headSource(t), "const swMeterBar = () => el('span'), swMeterRow = () => el('div');", "", 1)
	for _, f := range []string{"swMeterRow", "swMeterBar", "paceTick", "swResetText"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+`
const busy = { ...row, state: 'Thinking', waiting: false };
WIDE.matches = true;
S.budget = { five_hour: { used_pct: 38 }, weekly: { used_pct: 61, pace_pct: 50 }, burn: { fill_pct: 10, per_hour: 3 }, models: [{ name: 'Fable', used_pct: 24 }] };
const head = s => svTop(s, document.createDocumentFragment());
const rowTexts = s => classed(head(s), 'sv-row').map(n => n.children[0].textContent.split(' ')[0] + ':' + n.children[1].textContent + (n.children[1].title === n.children[1].textContent ? '' : ' (no title)'));
const gauges = s => classed(head(s), 'sw-meter').map(n => n.children[0].textContent.trim());
out.order = head(busy).children[1].children.map(n => n.className);
out.rest = classed(head(busy), 'sv-rest')[0].children.map(n => n.className.split(' ')[0]);
out.rows = rowTexts(busy);
out.bold = classed(head(busy), 'sv-topic').map(n => n.textContent);
out.noTopic = [rowTexts({ ...busy, topic: '' }), classed(head({ ...busy, topic: ' ' }), 'sv-topic').map(n => n.textContent)];
out.about = rowTexts({ ...busy, topic: '', summary: '', prompt: '' });
out.nothing = rowTexts({ name: 'a' });
out.deferred = rowTexts({ ...busy, deferred: true, defer_reason: 'the review', closing: 'wrapping up' }).slice(3);
out.asleep = rowTexts({ ...row, sleeping: true, deferred: true, defer_reason: 'the vendor' }).slice(3);
out.gauges = gauges(busy);
S.budget = { five_hour: { off: true }, weekly: { used_pct: 61 } }; out.off = gauges(busy);
S.accounts = [{ name: 'work', five_hour: { used_pct: 9 }, weekly: { used_pct: 8 } }]; S.budget = null;
out.account = [gauges({ ...busy, account: 'work' }), gauges({ ...busy, account: 'other' })];
head(busy); const nodes = head(busy).all(() => true); head({ ...busy });
out.same = nodes.length > 0 && nodes.every((n, i) => n === HEAD.top.all(() => true)[i]);
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"order": []any{"sv-line", "sv-rest"}, "rest": []any{"sv-meters", "sv-row", "sv-row", "sv-row"},
		"rows": []any{"topic:the topic", "now:the work", "last:the prompt"}, "bold": []any{"the topic"},
		"noTopic": []any{[]any{"now:the work", "last:the prompt"}, []any{"the work"}},
		"about":   []any{"about:the project"}, "nothing": []any{},
		"deferred": []any{"close:wrapping up", "defer:the review"}, "asleep": []any{"defer:the vendor"},
		"gauges": []any{"ctx", "5h", "burn", "wk", "fable"}, "off": []any{"ctx", "5h", "wk"},
		"account": []any{[]any{"work", "ctx", "5h", "wk"}, []any{"other", "ctx"}}, "same": true,
	})
}

// New answers are never above what is shown: what scrolls them goes to its top
// when there is something else to answer, in the conversation and the terminal,
// under the conversation and beside it. Whatever else a poll brings, it stays
// where the reader left it.
func TestWebRemoteAnswersScroll(t *testing.T) {
	got := runPageHarness(t, railSource(t)+`
const page = el('div'); page.append(main, rail); LIVE = page;
WIDE.matches = true; S.suggestOn = true; S.replies = Array.from({ length: 30 }, (_, i) => 'reply ' + i); ROOM = 100;
const box = () => side ? rail : DEC.node;
// at is where the answers are after a poll of session s, scrolled down before it.
const at = (s, focus, more) => { if (DEC.node) box().scrollTop = 40; extra = { session: { name: S.current, ...s }, ...more }; poll(focus); return box().scrollTop; };
const ask = (text, selected) => ({ kind: 'ask', text, header: 'Size', block: text, options, selected });
const asking = { episode: 'asking', waiting: true, dialog: true }, idle = { episode: 'idle', waiting: true };
const drafts = (question, items) => ({ suggestions: items ? { status: 'ready', question, items } : { status: 'pending' } });
for (const where of ['side', 'under']) for (const view of ['chat', 'term']) {
  side = where === 'side'; S.current = 'a'; start(); load(); poll();
  if (view === 'term') toggleView();
  const l = out[where + ' ' + view] = {};
  l.first = at(asking, ask('Which size?', 1));
  l.same = at(asking, ask('Which size?', 1));
  l.marker = at(asking, ask('Which size?', 2));
  l.drafting = at(asking, ask('Which size?', 2), drafts());
  l.drafted = at(asking, ask('Which size?', 2), drafts('Which size?', [{ label: 'Yes', key: '1' }]));
  l.nextQuestion = at(asking, ask('Which shape?', 1));
  l.turnEnds = at(idle, undefined, drafts());
  l.redrafts = [at(idle, undefined, drafts('', [{ label: 'Go on', text: 'go on' }])), at(idle, undefined, drafts('', [{ label: 'Stop', text: 'stop' }, { label: 'Wait', text: 'wait' }]))];
  l.nextTurn = at({ ...idle, episode: 'idle 2' }, undefined, drafts());
  l.view = CV.view.view;
  S.current = 'b'; openConvo('b'); l.otherSession = at({ ...idle, episode: 'idle 2' }, undefined, drafts());
}
console.log(JSON.stringify(out));
`)
	want := func(view string) any {
		return map[string]any{
			"first": 0.0, "same": 40.0, "marker": 40.0, "drafting": 40.0, "drafted": 40.0,
			"nextQuestion": 0.0, "turnEnds": 0.0, "redrafts": []any{40.0, 40.0}, "nextTurn": 0.0, "view": view, "otherSession": 0.0,
		}
	}
	wantHarness(t, got, map[string]any{"side chat": want("chat"), "side term": want("term"), "under chat": want("chat"), "under term": want("term")})
}

// A sleeping session has no answers, so no rail; what was asked before it slept
// is gone from both columns.
func TestWebRemoteRailSleeper(t *testing.T) {
	got := runPageHarness(t, railSource(t)+`
const setComposerHeight = nop, svFooter = n => n;
WIDE.matches = true; start(); load(); poll(permit(4));
out.asked = [found(n => n.className.split(' ').includes('ask')), digits(rail)];
renderSleeper({ name: 'a', sleeping: true });
out.asleep = [found(n => n.className.split(' ').includes('ask')), digits(rail), rail.classList.contains('hidden'), main.textContent.includes('Undefer')];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"asked":  []any{[]any{1.0, 0.0}, "12"},
		"asleep": []any{[]any{0.0, 0.0}, "", true, true},
	})
}

// The rail is the open session's: every other view puts it away, with the
// answers in it.
func TestWebRemoteRailLeaves(t *testing.T) {
	page := string(webRemoteHTML)
	src := headSource(t)
	for _, f := range []string{"render", "hideRail", "renderRail", "answersTop", "renderEmpty", "renderSetup"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+jsLine(t, page, "IS_BUSY")+railNodes+`
const DEC = { on: [] };
document.title = ''; document.body = el('body');
let board = false, checking = false;
const swShown = () => WIDE.matches && board;
const nop = () => {}, loadAccessUrl = nop, renderSidebar = nop, renderSheet = nop, renderSwitchboard = nop, renderDetail = nop, fitView = nop, setComposerHeight = nop, apiBanner = nop, addEventListener = nop, syncPalette = nop;
$('sheet').classList.add('hidden');
Object.assign(S, { sessions: [], signIn: '', setupError: '' });
const renderSessionView = () => { renderRail(el('div', null, 'the answers')); };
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
