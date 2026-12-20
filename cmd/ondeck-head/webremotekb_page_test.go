package main

import (
	"strings"
	"testing"
)

// kbWindow is a phone's window, 390x844 with its scroll position, and the
// visual viewport in it, which the keyboard makes shorter. It has no
// innerHeight, which on iOS shrinks with a zoom. Variables set on
// the page are kept in vars.
const kbWindow = `
const vars = {};
document.documentElement = { clientHeight: 844, style: { setProperty(k, v) { vars[k] = v; }, removeProperty(k) { delete vars[k]; } } };
document.body = el('body');
const vv = { height: 844, offsetTop: 0, scale: 1 };
const window = { scrollY: 0, visualViewport: vv, scrollTo(x, y) { this.scrollY = y; } };
let frames = [];
const requestAnimationFrame = f => { frames.push(f); };
const frame = () => { const l = frames; frames = []; l.forEach(f => f()); };
const is = c => document.body.classList.contains(c);
// see is a viewport event: what is visible changed to this.
const see = v => { Object.assign(vv, v); fitView(FIT.chat, true); };
`

// The session view fills what is visible, tells the keyboard from everything
// else that makes that shorter, and leaves nothing behind for other views.
func TestWebRemoteKeyboardFit(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM + kbWindow + `
const CV = { card: null }, SCR = { card: null, pre: null }, S = { current: 'a' }, byName = n => ({ name: n });
let heads = 0;
const renderHead = () => { heads++; }, setComposerHeight = () => {}, convoScrolled = () => {}, convoRest = () => {};
`
	for _, f := range []string{"typing", "fitView", "settleView"} {
		src += jsWhole(t, page, f) + "\n"
	}
	src += jsLine(t, page, "FIT") + `
const out = {}, now = () => [is('chat'), is('kb-open'), vars['--vvt'] || '', vars['--vvh'] || '', vars['--kb'], typing()];
fitView(false); out.before = now();
fitView(true); out.chat = now();
window.scrollY = 120; see({ height: 480 }); out.open = now(); out.scrolled = window.scrollY; out.heads = heads;
see({ height: 480 }); out.headsAgain = heads;
see({ offsetTop: 60 }); out.panned = now();
see({ offsetTop: 0, height: 844 }); out.shut = now(); out.headsShut = heads;
// None of these is a keyboard: the bar over a hardware one, the browser's own
// bar, a pinch (which pans, and is not panned back), a turn of the phone.
see({ height: 775 }); out.hardware = now();
document.documentElement.clientHeight = 760; see({ height: 760 }); out.urlBar = now(); document.documentElement.clientHeight = 844;
window.scrollY = 50; see({ height: 422, offsetTop: 200, scale: 2 }); out.pinch = [now(), window.scrollY];
see({ height: 240, offsetTop: 100, scale: 2 }); out.pinchTyping = now();
window.scrollY = 0; document.documentElement.clientHeight = 390; see({ height: 390, offsetTop: 0, scale: 1 }); out.turned = now(); document.documentElement.clientHeight = 844;
// Left with the keyboard up: to another view, and to a wide window.
see({ height: 480 }); fitView(false); out.left = now();
window.scrollY = 70; see({ height: 480 }); out.otherView = window.scrollY;
fitView(true); out.leftOver = (see({ height: 480, offsetTop: 60 }), see({ height: 844, offsetTop: 24 }), now());
// Asking for no pan can bring another event at once, with the pan still there:
// it is asked for once, and again when it has changed or the view is drawn, as
// iOS can ignore it while the keyboard moves.
let asks = 0;
window.scrollTo = () => { asks++; if (asks < 50) fitView(FIT.chat, true); };
see({ height: 480, offsetTop: 60 }); out.asks = [asks]; fitView(true); out.asks.push(asks);
see({ offsetTop: 61 }); out.asks.push(asks); see({ offsetTop: 0 }); out.asks.push(asks); see({ offsetTop: 61 }); out.asks.push(asks); see({ offsetTop: 0 });
// A browser with no visual viewport gets the style sheet's own sizes.
window.visualViewport = undefined; fitView(true); out.none = now();
console.log(JSON.stringify(out));
`
	row := func(v ...any) []any { return v }
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"before": row(false, false, "", "", "0px", false), "chat": row(true, false, "0px", "844px", "0px", false),
		"open": row(true, true, "0px", "480px", "364px", true), "scrolled": 0.0, "heads": 1.0, "headsAgain": 1.0,
		"panned": row(true, true, "60px", "480px", "304px", true),
		"shut":   row(true, false, "0px", "844px", "0px", false), "headsShut": 2.0,
		"hardware": row(true, false, "0px", "775px", "69px", false), "urlBar": row(true, false, "0px", "760px", "0px", false),
		"pinch":       row(row(true, false, "0px", "844px", "0px", false), 50.0),
		"pinchTyping": row(true, true, "0px", "480px", "364px", true),
		"turned":      row(true, false, "0px", "390px", "0px", false),
		"left":        row(false, true, "", "", "364px", false), "otherView": 70.0,
		"leftOver": row(true, false, "0px", "844px", "0px", false), "asks": row(1.0, 2.0, 3.0, 3.0, 4.0),
		"none": row(true, false, "", "", "0px", false),
	})
}

// The header folds while the keyboard is up and comes back as it was. The
// expander then only puts the keyboard away: no choice is stored.
func TestWebRemoteKeyboardFoldsHead(t *testing.T) {
	page := string(webRemoteHTML)
	i := strings.Index(page, "\nHEAD.more.onclick = ")
	if i < 0 {
		t.Fatal("the expander's handler is not in the page")
	}
	handler, _, _ := strings.Cut(page[i+1:], "\n};\n")
	got := runPageHarness(t, headSource(t)+handler+`
};
let blurs = 0;
document.activeElement = { tag: 'textarea', matches() { return this.tag === 'textarea'; }, blur() { blurs++; } };
const fitView = () => { reread++; if (!short) { FIT.kb = false; renderHead(row); } };
const setComposerHeight = () => {};
let reread = 0, short = true;
document.body = el('body');
const look = () => [headOpen(), shown($('headExtra')), $('headMore').attrs['aria-expanded'], shown($('headState')), JSON.stringify(kept)];
load(); HEAD.more.onclick(); out.open = look();
FIT.chat = true; FIT.kb = true; renderHead(row); out.typing = look();
HEAD.more.onclick(); out.tapped = look(); out.blurs = blurs;
FIT.kb = false; renderHead(row); out.back = look();
HEAD.more.onclick(); FIT.kb = true; renderHead(row); HEAD.more.onclick(); FIT.kb = false; renderHead(row); out.folded = look();
// A wide screen's is its own matter.
FIT.kb = true; FIT.chat = false; WIDE.matches = true; out.wide = headOpen();
WIDE.matches = false;
// No field has the focus, so it is no keyboard, or none any more: a tap opens
// the header as ever, whatever was stored, and whether the viewport has
// recovered or not.
document.activeElement.tag = 'body'; blurs = 0;
out.stuck = [[false, true], [true, true], [false, false], [true, false]].map(([stored, still]) => {
  FIT.chat = true; FIT.kb = false; setHeadOpen(stored); FIT.kb = true; renderHead(row); short = still; reread = 0;
  HEAD.more.onclick(); const l = [shown($('headExtra')), reread]; HEAD.more.onclick(); return l.concat(shown($('headExtra')));
});
out.stuckBlurs = blurs;
console.log(JSON.stringify(out));
`)
	open, folded := `{"ondeck.remote.head.phone":"open"}`, `{"ondeck.remote.head.phone":"folded"}`
	up := []any{false, false, "false", true, open}
	wantHarness(t, got, map[string]any{
		"open": []any{true, true, "true", true, open}, "typing": up, "tapped": up, "blurs": 1.0,
		"back": []any{true, true, "true", true, open}, "folded": []any{false, false, "false", true, folded}, "wide": true,
		"stuck": []any{[]any{true, 1.0, false}, []any{true, 1.0, false}, []any{true, 1.0, false}, []any{true, 1.0, false}}, "stuckBlurs": 0.0,
	})
}

// Opening and closing the keyboard is not the reader's move: the end stays the
// end, a place further up is kept, and so is a long question's top. One that
// no longer fits over the keyboard gets its top, and the end again after.
func TestWebRemoteKeyboardKeepsPlace(t *testing.T) {
	// 400 of the window is the conversation's; suggestions and quick replies
	// are not there while typing, as the style sheet has it.
	harness := strings.Replace(placingHarness, "const window = { scrollY: 0 }, main", "const main", 1)
	harness = strings.Replace(harness, ", requestAnimationFrame = f => f()", "", 1)
	harness = strings.Replace(harness, "const fitView = () => {};\n", "", 1)
	src := string(webConvoJS) + fakeDOM + kbWindow + placingSource(t, "fitView", "settleView") + harness
	got := runPageHarness(t, src+`
const renderHead = () => {}, setComposerHeight = () => {};
const high = Object.getOwnPropertyDescriptor(N.prototype, 'offsetHeight').get;
Object.defineProperty(N.prototype, 'offsetHeight', { get() { return is('kb-open') && ['suggestions', 'fixed-row'].some(c => this.classList.contains(c)) ? 0 : high.call(this); } });
const set = document.documentElement.style.setProperty;
document.documentElement.style.setProperty = (k, v) => { set(k, v); if (k === '--vvh') ROOM = parseInt(v) - 344; };
const open = () => { see({ height: 480 }); events(); frame(); }, shut = () => { see({ height: 844 }); events(); frame(); };
const begin = f => { shut(); start(); load(); poll(); if (f) poll(f); };
// trip is where at() is with the keyboard shut, open, after a poll and new
// text, and shut again. Polls go on throughout.
const trip = (at, f) => { const l = [at()]; open(); l.push(at()); poll(f); say(); load(); poll(f); l.push(at()); shut(); l.push(at()); poll(f); l.push(at()); return l; };
begin(); out.end = [trip(gap), ROOM];
begin(); read(end() - 30); out.near = trip(gap);
begin(); read(100); out.up = trip(top);
begin(); poll(permit(30)); out.placed = trip(askAt, permit(30));
begin(); poll(permit(30)); read(end()); out.buttons = trip(gap, permit(30));
// It fits with its answers, but not over the keyboard.
begin(); poll(permit(8)); out.fits = [gap(), askAt() > 0]; open(); out.fitsNot = askAt(); shut(); out.fitsAgain = gap();
// Further up among suggestions taller than the room the keyboard takes: out
// of reach while typing, and there again after.
begin(); S.suggestOn = true; S.q = ''; extra = sgs(40); poll(); read(end() - 60); const was = top();
open(); poll(); out.reach = gap(); shut(); out.reachAgain = top() - was;
// Reading on while typing counts.
extra = {}; S.suggestOn = false; begin(); open(); read(60); shut(); out.moved = top();
begin(); open(); read(100); read(end()); shut(); out.movedToEnd = gap();
// The terminal stays at its end too.
begin(); toggleView(); frame(); const pre = SCR.pre; pre.append(...Array.from({ length: 60 }, () => el('p', null, 'x')));
pre.scrollTop = 1e6; open(); out.term = pre.scrollHeight - pre.clientHeight - pre.scrollTop;
see({ height: 844 }); see({ height: 480 }); pre.scrollTop -= 30; frame(); out.termFrame = pre.scrollHeight - pre.clientHeight - pre.scrollTop;
pre.scrollTop = 40; shut(); out.termUp = pre.scrollTop;
if (CV.view.view === 'term') toggleView();
// A header open in a short window leaves the conversation no room at all, and
// a scroll bar that comes with that can wrap a line above anew.
let wrapped = null;
const tall = Object.getOwnPropertyDescriptor(N.prototype, 'offsetHeight').get;
Object.defineProperty(N.prototype, 'offsetHeight', { get() { return tall.call(this) + (this === wrapped ? 25 : 0); } });
const squeeze = f => { const was = ROOM; ROOM = 0; wrapped = CV.rows.values().next().value.node; events(); poll(f); say(); load(); poll(f); ROOM = was; wrapped = null; events(); };
begin(); squeeze(); out.none = [gap()];
begin(); read(100); squeeze(); out.none.push(top());
begin(); read(117); squeeze(); out.none.push(top());
begin(); poll(permit(30)); squeeze(permit(30)); out.none.push(askAt());
console.log(JSON.stringify(out));
`)
	same := func(v float64) []any { return []any{v, v, v, v, v} }
	wantHarness(t, got, map[string]any{
		"end": []any{same(0), 500.0}, "near": []any{30.0, 0.0, 0.0, 0.0, 0.0}, "up": same(100), "placed": same(0), "buttons": same(0),
		"fits": []any{0.0, true}, "fitsNot": 0.0, "fitsAgain": 0.0, "reach": 0.0, "reachAgain": 0.0,
		"moved": 60.0, "movedToEnd": 0.0, "term": 0.0, "termUp": 40.0, "termFrame": 0.0, "none": []any{0.0, 100.0, 117.0, 0.0},
	})
}

// Left with the keyboard up, whatever the page goes to has none of the open
// session's layout, and the header is as it was chosen again.
func TestWebRemoteKeyboardLeaves(t *testing.T) {
	page := string(webRemoteHTML)
	src := headSource(t)
	for _, f := range []string{"fitView", "settleView", "renderChecking", "renderSetup", "renderEmpty", "renderSleeper", "renderSwitchboard"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, string(webConvoJS)+src+kbWindow+`
const CV = { card: null }, SCR = { card: null, pre: null }, inside = true, swShown = () => WIDE.matches;
const setComposerHeight = () => {}, convoScrolled = () => {}, apiBanner = () => {}, nextBar = () => {}, swPickSel = () => {}, swMode = () => 'standby', swRenderPreview = () => {}, pollPreview = () => {};
const answeredHeld = () => false, FIND = { on: false }, SW_NAME_COL_W = 1, SW_TOPIC_COL_W = 1, SW_STATE_COL_W = 1, SW_AGE_COL_W = 1, SW_CTX_COL_W = 1, SW_MODEL_COL_W = 1, SW_BADGE_COL_W = 1;
const SW = { root: el('div'), title: el('div'), meters: el('div'), list: el('div'), status: el('div'), find: el('div') };
Object.assign(WebConductor, { snapFor: () => ({ queue: [], sessions: [] }) });
Object.assign(S, { conduct: false, cond: {}, sessions: [], setupError: '', signIn: '', detailError: '' });
load();
const asleep = { ...row, sleeping: true, slept_at: new Date().toISOString() };
const views = { checking: renderChecking, setup: () => renderSetup(false), empty: renderEmpty, sleeper: () => renderSleeper(asleep),
  switchboard: () => { WIDE.matches = true; renderSwitchboard(); WIDE.matches = false; } };
for (const [name, draw] of Object.entries(views)) {
  Object.assign(vv, { height: 844 }); fitView(true); setHeadOpen(true);
  see({ height: 480 }); const up = [is('chat'), vars['--vvh'], headOpen()];
  draw(); out[name] = [up, is('chat'), '--vvt' in vars, '--vvh' in vars, typing(), headOpen(), kept['ondeck.remote.head.phone']];
}
console.log(JSON.stringify(out));
`)
	want := map[string]any{}
	for _, v := range []string{"checking", "setup", "empty", "sleeper", "switchboard"} {
		want[v] = []any{[]any{true, "480px", false}, false, false, false, false, true, "open"}
	}
	wantHarness(t, got, want)
}

// On a phone the header names the session, so the composer has only its
// warnings; and the Esc beside Send is the action row's.
func TestWebRemoteComposerLine(t *testing.T) {
	page := string(webRemoteHTML)
	src := fakeDOM + `
const WIDE = { matches: false }, ids = {}, $ = id => ids[id] = ids[id] || el('div');
const S = { viewByConductor: true, doneCommand: '' }, renderEndBtn = () => {}, svChips = () => {}, setComposerHeight = () => {};
const hid = id => $(id).classList.contains('hidden');
` + jsWhole(t, page, "renderComposer") + `
const look = s => { $('composer').classList.toggle('hidden', false); renderComposer({ name: 'a', ...s }); return [hid('target'), $('target').textContent, hid('escBtn'), hid('escNear'), $('escNear').textContent]; };
const out = {}, states = { idle: { waiting: true }, asking: { waiting: true, dialog: true }, busy: {}, blocked: { waiting: true, blocked: 'x' } };
for (const [k, s] of Object.entries(states)) { WIDE.matches = false; out[k] = look(s); WIDE.matches = true; out[k + 'Wide'] = look(s).slice(0, 2); }
console.log(JSON.stringify(out));
`
	const ask, busy, blocked = "question open: sending will offer to dismiss it", "busy: your message queues behind the turn", "blocked: nothing can be typed into this dialog"
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"idle": []any{true, "", true, true, "Esc"}, "idleWide": []any{false, "to a"},
		"asking": []any{false, ask, false, false, "Esc"}, "askingWide": []any{false, "to a · " + ask},
		"busy": []any{false, busy, false, false, "Interrupt"}, "busyWide": []any{false, "to a · " + busy},
		"blocked": []any{false, blocked, true, true, "Esc"}, "blockedWide": []any{false, "to a · " + blocked},
	})
}
