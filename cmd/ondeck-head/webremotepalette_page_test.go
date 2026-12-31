package main

import (
	"regexp"
	"strings"
	"testing"
)

// boardView is WebConductor.LOBBY, the view with no session open.
const boardView = "\x00lobby"

// boardHarness is what the switchboard needs around it: a wide window with
// nothing open, listeners and a focus that work, and stand-ins that note what
// the page's own handlers were asked. press is a key as a browser delivers it:
// the page's handler first, and then, unless it was prevented, the text goes to
// whatever has the focus.
const boardHarness = `
const Element = N, HTMLElement = N;
const matches = (n, sel) => sel.split(',').some(s => {
  const m = /^([a-z]*)((?:\.[\w-]+)*)(?:\[(?:data-([\w-]+)|\w+)\])?$/.exec(s.trim());
  if (/\[(?!data-)/.test(s)) return false;
  return (!m[1] || n.tag === m[1]) && m[2].split('.').filter(Boolean).every(c => n.classList.contains(c)) && (!m[3] || n.dataset[m[3]] !== undefined);
});
let scrolledTo = [];
Object.assign(N.prototype, {
  addEventListener(ev, f, capture) { const k = capture ? 'caught' : 'on'; (this[k] = this[k] || {})[ev] = f; },
  contains(x) { for (; x; x = x.parentNode) if (x === this) return true; return false; },
  closest(sel) { for (let n = this; n; n = n.parentNode) if (matches(n, sel)) return n; return null; },
  querySelectorAll(sel) { return this.all(n => matches(n, sel)); },
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; },
  scrollIntoView() { scrolledTo.push(this.dataset.item); },
  focus() { document.activeElement = this; },
  blur() { if (document.activeElement === this) document.activeElement = document.body; },
});
// The caret goes to the end whenever the page writes the value, as in a browser.
Object.defineProperty(N.prototype, 'value', { get() { return this.val || ''; }, set(v) { this.val = v; this.caret = v.length; this.writes = (this.writes || 0) + 1; } });
document.body = document.activeElement = el('body');
document.addEventListener = (ev, f, capture) => N.prototype.addEventListener.call(document, ev, f, capture);
const ids = { input: el('textarea'), palInput: el('input') }, $ = id => ids[id] = ids[id] || el('div');
$('newSheet').className = $('sheet').className = $('palette').className = 'hidden';
$('palette').append($('palInput'), $('palList'));
$('input').value = '';
// An empty storage, for a test that brings none of its own (node's own warns).
Object.defineProperty(globalThis, 'localStorage', { configurable: true, value: { getItem: () => null, setItem() {}, removeItem() {} } });
const listButtons = [el('button'), el('button')];
document.querySelectorAll = sel => sel === '.listmode' ? listButtons : [];
LIVE = document.body; document.body.append($('main'), $('input'), $('newSheet'), $('palette'), $('confirmHost'));
const WIDE = { matches: true }; let inside = true;
const KEYS = { restart: null };
const calls = [], note = (...a) => { calls.push(a.join(' ')); };
const row = (name, o) => ({ name, state: 'Idle', waiting: true, pane: true, episode: 'e-' + name, topic: '', prompt: '', ...o });
const fleet = () => [row('api', { pr: '#101' }), row('remix-3'), row('docs-pass'), row('old', { deferred: true, family_group: 3 }), row('zed', { sleeping: true, deferred: true, waiting: false, pane: false, family_group: 3 })];
const S = { sessions: fleet(), queue: [], conduct: false, cond: WebConductor.create(), view: WebConductor.LOBBY, lastView: '', sel: 'remix-3', previewOn: true, online: true, accounts: [], banner: 'none', doneCommand: '/done',
  drafts: new Map(), images: new Map(), awaitNew: null, viewByConductor: false, get current() { return this.view === WebConductor.LOBBY ? null : this.view; } };
const CV = { view: { view: 'chat' } }, PR_CHECKS = {}, ANSWERS = {};
const toast = m => note('toast', m), render = () => { syncPalette(inside && WIDE.matches && !swShown()); if (swShown()) renderSwitchboard(); };
const answeredHeld = () => false, voiceIdle = () => false, fitView = () => {}, setComposerHeight = () => {}, swAccountColor = () => '';
const openConvo = () => {}, restoreDraft = () => {}, pollDetail = () => {}, pollQueue = () => {}, closeSheet = () => {}, showArrival = () => {};
const window = { scrollTo() {}, open: (...a) => note('window.open', ...a) }, location = { reload: () => note('reload') };
const swRenderPreview = () => {}, PV = { name: '' };
const pollPreview = () => { PV.name = swPreviewed(); };
const deferSession = (n, o) => note('defer', n, o && o.ask ? 'ask' : o && o.pick ? 'pick' : ''), editBlocker = (n, o) => note('blocker', n, ...(o && o.pick ? ['pick'] : [])), sleepSession = (n, b, o) => note('sleep', n, b, ...(o && o.pick ? ['pick'] : []));
const undeferSleeper = n => note('wake', n), editSleeperBlocker = n => note('sleepBlocker', n), togglePriority = n => note('priority', n);
const onEndTap = s => note('close', s.name), sendDone = c => note('wrap', S.current, c), toggleView = () => note('view');
const restartGo = fresh => { note('restart', KEYS.restart.name, KEYS.restart.episode, fresh ? 'fresh' : 'resume'); KEYS.restart = null; };
const openNewSheet = o => note('new', o && o.accounts ? 'accounts' : ''), cycleTheme = () => note('theme');
const wakeSleeper = async n => { note('waking', n); return true; };
let wakingNow = false, api = async (path, body) => note(path, JSON.stringify(body));
const startVoice = () => note('voice');
const handleWriteFailure = () => false, closeNewSheet = () => {};
// A MutationObserver hears of a change once the event that made it is over: settle
// is that moment. What had the focus and left the page has lost it by then.
const watchers = [];
class MutationObserver {
  constructor(f) { this.f = f; this.seen = []; watchers.push(this); }
  observe(n, o) { const look = () => [...(o.childList ? n.childNodes : []), o.attributes ? n.className : '']; this.seen.push({ look, was: look() }); }
}
function settle() {
  if (!document.activeElement.isConnected) document.activeElement = document.body;
  watchers.forEach(w => {
    const changed = w.seen.filter(s => { const now = s.look(), same = now.length === s.was.length && now.every((x, i) => x === s.was[i]); s.was = now; return !same; });
    if (changed.length) w.f();
  });
}
// clicks is n quick clicks in one place, each a press and a click on what is
// there by then (at), the page's capture listeners first. It says which presses
// the browser was left to act on (to move the focus).
function clicks(n, at, from = 1) {
  const kept = [];
  for (let detail = from; detail < from + n; detail++) {
    const target = at(detail);
    for (const type of ['mousedown', 'click']) {
      const e = { type, target, detail, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; } };
      if (document.caught[type]) document.caught[type](e);
      for (let x = target; x && !e.stopped; x = x.parentNode) {
        if (x.on && x.on[type]) x.on[type](e);
        if (type === 'click' && x.onclick) x.onclick(e);
      }
      if (type === 'mousedown') kept.push(!e.defaultPrevented);
      settle();
    }
  }
  return kept;
}
function press(key, o = {}) {
  const e = { key, code: '', repeat: false, isComposing: false, keyCode: 0, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...o,
    target: document.activeElement, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; } };
  document.caught.keydown(e);
  if (!e.stopped) onShortcut(e);
  settle();
  const f = document.activeElement;
  if (e.defaultPrevented || ![SW.input, $('palInput'), $('input')].includes(f) || e.metaKey || e.ctrlKey || e.altKey) return e.defaultPrevented;
  if (key.length === 1) { f.val = f.value + key; f.caret = f.val.length; if (f !== $('input')) f.on.input({}); }
  else if (key === 'Backspace' && f.value) { f.val = f.value.slice(0, -1); f.caret = f.val.length; if (f !== $('input')) f.on.input({}); }
  return e.defaultPrevented;
}
// enterOn is Enter on whatever has the focus in a sheet or dialog: the listeners
// around it that catch it, its own, and then the click a browser gives a button.
function enterOn(repeat) {
  const at = document.activeElement, e = { key: 'Enter', repeat, target: at, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; } };
  for (let n = at.parentNode; n && !e.stopped; n = n.parentNode) if (n.caught && n.caught.keydown) n.caught.keydown(e);
  if (!e.stopped && at.on && at.on.keydown) at.on.keydown(e);
  const done = at.tag === 'button' && !e.defaultPrevented ? at.onclick() : undefined;
  settle();
  return done;
}
const type = s => [...s].forEach(c => press(c));
const took = () => calls.splice(0);
const rowsOf = () => SW.list.querySelectorAll('.sw-row').map(r => r.dataset.name);
const actsOf = () => SW.actList.children.map(a => a.dataset.item);
const lit = () => SW.root.querySelectorAll('.sel').map(n => n.dataset.item);
const click = n => (n.closest('.sw-act') ? SW.actList : SW.list).on.click({ target: n });
const board = (sel = 'remix-3') => { $('confirmHost').textContent = ''; $('input').value = ''; S.view = WebConductor.LOBBY; S.sessions = fleet(); S.sel = sel; S.conduct = false; S.awaitNew = null; calls.length = 0; document.activeElement = document.body; renderSwitchboard(); palQuery(''); calls.length = 0; scrolledTo = []; };
const out = {};
`

// boardSource is the page's own switchboard and palette over boardHarness.
func boardSource(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := string(webConductorJS) + string(webPaletteJS) + string(webCountdownJS) + fakeDOM + boardHarness
	for _, l := range []string{"SW_FOOTER", "SW_GROUP_CLOSING", "PAL", "SPAL", "MODIFIER_KEYS", "REPEAT_KEYS", "KEY_LABELS", "byName"} {
		src += jsLine(t, page, l) + "\n"
	}
	for _, l := range regexp.MustCompile(`(?m)^(let palClicked = .*|document\.addEventListener\(.*palRestOfClick, true\));$`).FindAllString(page, -1) {
		src += l + "\n"
	}
	for _, b := range []string{"const SW_FOOTER_ACTS = {"} {
		src += jsBlock(t, page, b)
	}
	src += jsBlock(t, page, "const store = {") + pageSlice(t, page, "\nconst COMPACT_KEY", "\n// familyOrder lays") + "\nconst ROOMY = { matches: false }; let DEC = { node: null };" + pageSlice(t, page, "\nconst ASIDE_KEY", "\n// renderRail shows") + "\n"
	for _, c := range []string{"SESSION_KEYS", "SWITCHBOARD_HELP", "CHORD_HELP"} {
		src += webKeyMapBody(t, page, c) + "\n];\n"
	}
	i := strings.Index(page, "\nconst SW_NAME_COL_W")
	src += page[i:i+strings.Index(page[i:], ";\n")+2] + "\n"
	i = strings.Index(page, "\nconst SW = {")
	src += page[i:i+strings.Index(page[i:], "};\n")+3] + "\n"
	for _, f := range []string{"swShown", "swDividerAt", "swSleepAge", "swThreshold", "swCtxBar", "swCell", "stateWord", "swRowState", "swCloseLook", "swRow",
		"swActRow", "swItem", "swIdent", "swPrCell", "swPrWidth", "swStateCell", "swBuild", "swMarkSel", "swShowSel", "swPickSel", "swMode", "swPreviewed", "swSelect", "swBack", "swKey", "renderSwitchboard", "fillKept",
		"palItems", "palKey", "palAt", "palStep", "palQuery", "palRestOfClick", "palMove", "palRun", "palDo", "palHolds", "stepOf", "typeInto", "focusConfirm", "heldEnter", "paletteActions", "voiceListed", "overlayOpen", "onShortcut", "showHelp", "conductTick", "goView", "openSession",
		"draftHolds", "backToQueue", "skipSession", "toggleConduct", "setConduct", "confirmSheet", "forgetSleeper", "endMode",
		"imagesOf", "outgoing", "composerDraft", "renderThumbs"} {
		src += jsWhole(t, page, f) + "\n"
	}
	i = strings.Index(page, "\n// ---------- the palette over an open session ----------")
	if i < 0 {
		t.Fatal("the page has no palette over an open session")
	}
	src += page[i:i+1+strings.Index(page[i+1:], "\n// ---------- ")] + "\n"
	return src + jsFunction(t, page, "swOpen") + "\n" + jsLine(t, page, "FORCE_RESTING") + "\n" + jsLine(t, page, "pendingSend") + "\n" + jsLine(t, page, "forceRests") + "\n"
}

// The palette offers what applies to the session it is about, that session's
// own actions first, and nothing else; and a letter finds one action.
func TestWebPaletteActions(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+`
const idsOf = (s, where) => paletteActions(s, where).map(a => a.id).join(' ');
const full = { pr: '#7', pr_url: 'https://example.com/7', parent: 'api' };
const cases = { awake: row('remix-3', full), deferred: row('remix-3', { ...full, deferred: true }), sleeping: row('remix-3', { sleeping: true, deferred: true, waiting: false }), none: null,
  busy: row('remix-3', { waiting: false, state: 'Thinking' }), asking: row('remix-3', { dialog: true, state: 'Asking' }), closing: row('remix-3', { closing: 'running' }) };
out.board = {}; out.session = {}; out.twice = [];
for (const [k, s] of Object.entries(cases)) for (const where of ['board', 'session']) {
  if (s) { S.sessions = [row('api'), s]; S.view = s.name; } else S.view = WebConductor.LOBBY;
  out[where][k] = idsOf(s, where);
  const by = {};
  paletteActions(s, where).forEach(a => [...a.keys].forEach(c => { (by[c] = by[c] || []).push(a.id); }));
  Object.values(by).filter(l => l.length > 1).forEach(l => out.twice.push(l.join('+')));
}
out.twice = [...new Set(out.twice)];
S.doneCommand = ''; out.noWrap = idsOf(cases.awake, 'session').includes('wrap'); S.doneCommand = '/done';
CV.view = null; out.noView = idsOf(cases.awake, 'session').includes('view'); CV.view = { view: 'chat' };
S.sessions = [cases.awake]; out.noParent = idsOf(cases.awake, 'session').includes('parent');

// What each one is called and does, on the session it names.
const does = (s, where) => { S.sessions = [row('api'), s]; S.view = where === 'session' ? s.name : WebConductor.LOBBY; const view = S.view;
  return Object.fromEntries(paletteActions(s, where).map(a => { calls.length = 0; S.view = view; $('confirmHost').textContent = ''; a.run(); return [a.id, [a.label, a.keys, took().join('|')].join(' / ')]; })); };
const some = (o, ...ks) => ks.map(k => o[k]);
out.awake = some(does(cases.awake, 'session'), 'defer', 'defer-until', 'sleep', 'sleep-until', 'view', 'wrap', 'close', 'restart', 'restart-fresh', 'pr', 'new', 'new-account', 'theme');
out.deferred = some(does(cases.deferred, 'board'), 'defer', 'blocker', 'defer-until', 'sleep-blocker', 'sleep-until', 'priority', 'reload');
out.sleeping = some(does(cases.sleeping, 'board'), 'wake', 'blocker', 'forget');
const act = (id, s, where) => paletteActions(s, where).find(a => a.id === id);
// Defer until goes by the session as it is when run, not as it was when listed:
// deferring a deferred session would undefer it.
out.until = [[false, true], [true, false]].map(([listed, then]) => {
  S.view = WebConductor.LOBBY; S.sessions = [row('remix-3', { deferred: listed })]; const a = act('defer-until', S.sessions[0], 'board');
  S.sessions = [row('remix-3', { deferred: then })]; took(); a.run(); return took().join('|');
});
out.prioritized = act('priority', { ...cases.awake, priority: true }, 'board').label;
S.view = 'remix-3'; CV.view = { view: 'term' }; out.inTerm = act('view', cases.awake, 'session').label; CV.view = { view: 'chat' };
const conductLabel = on => { S.conduct = on; return act('conduct', null, 'board').label; };
out.conduct = [true, false].map(conductLabel);

// Skip is Esc's: the waiting episode is snoozed, and a draft holds the view,
// which goes for the parent too.
S.sessions = [row('api'), cases.awake]; S.viewByConductor = true; S.conduct = true; S.view = 'remix-3';
out.skip = act('leave', cases.awake, 'session').label; out.back = (S.viewByConductor = false, act('leave', cases.awake, 'session').label);
$('input').value = 'draft'; act('leave', cases.awake, 'session').run(); act('parent', cases.awake, 'session').run();
out.held = [S.view, took().length, S.cond.snoozed.size];
$('input').value = ''; act('leave', cases.awake, 'session').run(); out.left = [S.view, S.cond.snoozed.has('remix-3')];
S.view = 'remix-3'; act('parent', cases.awake, 'session').run(); out.parent = S.view;
// An action of a session no longer on screen does not land on the one that is.
took(); S.view = 'remix-3'; const late = act('wrap', cases.awake, 'session'); S.view = 'api'; late.run(); out.late = took();

// Forget asks first, and asks again whether there is anything to forget.
(async () => {
  const go = () => $('confirmHost').querySelectorAll('button')[0].onclick();
  S.sessions = [cases.sleeping]; const forget = act('forget', cases.sleeping, 'board');
  forget.run(); out.asked = [took(), $('confirmHost').childNodes.length]; await go(); out.forgot = took();
  forget.run(); S.sessions = []; await go(); out.forgetGone = took();
  console.log(JSON.stringify(out));
})();
`)
	const boardAny, sessionAny = " new new-account voice conduct theme help preview compact reload", " new new-account voice conduct theme help"
	wantHarness(t, got, map[string]any{
		"board": map[string]any{
			"awake":    "defer defer-until sleep sleep-until priority" + boardAny,
			"deferred": "defer blocker defer-until sleep sleep-blocker sleep-until priority" + boardAny,
			"sleeping": "wake blocker forget" + boardAny,
			"none":     strings.TrimSpace(boardAny),
			"busy":     "defer defer-until sleep sleep-until priority" + boardAny,
			"asking":   "defer defer-until sleep sleep-until priority" + boardAny,
			"closing":  "defer defer-until sleep sleep-until priority" + boardAny,
		},
		"session": map[string]any{
			"awake":    "defer defer-until sleep sleep-until view leave wrap wrap-note close restart restart-fresh parent pr" + sessionAny,
			"deferred": "defer blocker defer-until sleep sleep-blocker sleep-until view leave wrap wrap-note close restart restart-fresh parent pr" + sessionAny,
			"sleeping": "wake blocker forget leave" + sessionAny,
			"none":     strings.TrimSpace(sessionAny),
			"busy":     "defer defer-until sleep sleep-until view leave restart restart-fresh" + sessionAny,
			"asking":   "defer defer-until sleep sleep-until view leave close restart restart-fresh" + sessionAny,
			"closing":  "defer defer-until sleep sleep-until view leave close restart restart-fresh" + sessionAny,
		},
		"twice": []any{"restart+restart-fresh"}, "noWrap": false, "noView": false, "noParent": false,
		"awake": []any{"Defer remix-3… / d / defer remix-3 ask", "Defer remix-3 until a date and time… /  / defer remix-3 pick",
			"Sleep remix-3… / s / sleep remix-3 false", "Sleep remix-3 until a date and time… /  / sleep remix-3 true pick", "Terminal / v / view", "Wrap up remix-3 / x / wrap remix-3 false",
			"Close remix-3… / X / close remix-3", "Restart Claude: resume / c / restart remix-3 e-remix-3 resume", "Restart Claude: fresh / c / restart remix-3 e-remix-3 fresh",
			"Open pull request #7 / o / window.open https://example.com/7 _blank noopener", "New session / n / new ", "New session, choose account / N / new accounts", "Colour scheme: auto, light, dark / T / theme"},
		"deferred": []any{"Undefer remix-3… / d / defer remix-3 ask", "Edit remix-3’s blocker… / D / blocker remix-3", "Defer remix-3 until a date and time… /  / blocker remix-3 pick",
			"Sleep remix-3, edit blocker… / S / sleep remix-3 true", "Sleep remix-3 until a date and time… /  / sleep remix-3 true pick",
			"remix-3: first in the queue / p / priority remix-3", "Reload the page / R / reload"},
		"sleeping":    []any{"Wake and undefer remix-3… / s / wake remix-3", "Edit remix-3’s blocker… / S / sleepBlocker remix-3", "Forget remix-3… / X / "},
		"until":       []any{"blocker remix-3 pick", "defer remix-3 pick"},
		"prioritized": "remix-3: back in line", "inTerm": "Conversation", "conduct": []any{"Pause conducting", "Resume conducting"},
		"skip": "Skip remix-3", "back": "Back to switchboard", "held": []any{"remix-3", 2.0, 0.0}, "left": []any{boardView, true}, "parent": "api",
		"late":  []any{"toast remix-3 is no longer open"},
		"asked": []any{[]any{}, 1.0}, "forgot": []any{`/api/remote/forget {"name":"remix-3"}`, "toast Forgot remix-3"},
		"forgetGone": []any{"toast remix-3 is gone"},
	})
}

// Keys on the switchboard are search text, but for the few that never are.
func TestWebSwitchboardTyping(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+`
// The action is about the row selected when typing began, wherever the
// highlight has been since.
board(); out.unfocused = document.activeElement === SW.input;
type('do'); out.typed = [SW.input.value, PAL.q, PAL.target, rowsOf(), lit(), swPreviewed()];
press('Backspace'); out.d = [PAL.key, lit(), swPreviewed(), SW.actList.children[0].textContent, S.sel];
press('Enter'); out.ran = [took(), PAL, SW.input.value, document.activeElement === SW.input, rowsOf().length, actsOf().length, lit()];
press('Enter', { repeat: true }); out.heldEnter = [took(), S.view];

// Space, with nothing typed and with something.
press(' '); out.space = [S.conduct, PAL.q]; press(' ', { repeat: true }); out.spaceHeld = [S.conduct, SW.input.value];
board(); type('new s'); out.spaced = [PAL.q, S.conduct, PAL.key];
board(); type('zzz'); out.none = [SW.list.textContent, SW.acts.hidden, lit()]; press('Enter'); out.noneRun = [took(), PAL.q];

// Esc clears, then goes back; held, it does only the first.
board(); S.lastView = 'api'; type('do');
press('Escape'); out.esc1 = [PAL.q, SW.input.value, S.view, S.sel]; press('Escape', { repeat: true }); out.escHeld = S.view;
press('Escape'); out.esc2 = S.view;
board(); type('do'); press('Backspace'); press('Backspace', { repeat: true }); press('Backspace', { repeat: true }); out.bsHeld = [PAL.q, S.view];
press('Backspace'); out.bs = S.view;

// Alt and a digit is a row of the list as it is now.
const alt = (n, key) => press(key || '™', { code: 'Digit' + n, altKey: true });
board(); out.altTook = alt(2); out.alt = S.view; board(); type('old'); alt(1); out.altFound = S.view; board(); alt(9); out.altNone = S.view;
board(); alt(5); out.altSleeper = [took(), S.view];

// A composition: its Enter is not Enter, and nothing runs while it is on.
board(); type('d'); press('Enter', { isComposing: true }); press('Enter', { keyCode: 229 }); press('Escape', { isComposing: true }); press('ArrowDown', { isComposing: true });
out.composing = [took(), PAL.q, PAL.key];

// The movement keys stop at the ends of the list, and go round what was found.
const at = () => lit()[0];
board('api'); press('ArrowUp'); const top = at(); press('ArrowDown'); press('Tab'); const down = at(); press('Tab', { shiftKey: true }); press('p', { ctrlKey: true }); press('n', { ctrlKey: true });
out.moved = [top, down, at(), S.sel, PAL.q]; press('ArrowDown', { repeat: true }); out.movedHeld = at(); out.scrolled = scrolledTo.length > 0;
board(); type('d'); const seen = [at()]; press('ArrowDown'); seen.push(at()); press('ArrowUp'); press('ArrowUp'); seen.push(at());
out.round = [seen, actsOf().slice(0, 2), rowsOf(), S.sel];
board(); type('d'); for (let i = 0; i < rowsOf().length + actsOf().length; i++) press('ArrowDown'); out.wholeRound = PAL.key;

// Nothing typed starts from a held key or a modifier, and an AltGr or a dead
// key is the browser's.
board(); press('d', { repeat: true }); press('Shift'); press('F5'); press('Dead'); press('å', { altKey: true }); out.stray = [PAL.q, took()];
// A search left without the focus takes the next key as more of itself.
board(); type('d'); SW.input.blur(); type('o'); out.more = PAL.q; SW.input.blur(); press('Backspace'); out.less = PAL.q;

// Under a dialog no key is the switchboard's.
board(); type('d'); $('confirmHost').append(el('div')); press('Enter'); press('ArrowDown'); out.dialog = [took(), PAL.key]; press('Escape'); out.dialogEsc = [$('confirmHost').childNodes.length, PAL.q];
// The chords: the search line.
board(); press('k', { metaKey: true }); out.chord = document.activeElement === SW.input;

// The mouse: an action runs, a session is selected and, twice, opened.
board(); type('d'); click(SW.actList.children[0].firstChild); out.clicked = [took(), PAL.q];
board(); type('p'); const docs = () => SW.list.querySelectorAll('.sw-row').find(r => r.dataset.name === 'docs-pass');
click(docs()); out.click = [lit(), PAL.target, PAL.q, swPreviewed(), S.view]; click(docs()); out.twice = [S.view, PAL.q];
board(); click(docs()); out.clickPlain = [S.sel, S.view];
// Opening a sleeper wakes it, and it opens once it is up.
(async () => {
  board(); type('zed'); press('Enter'); await null; await null; out.woke = [took(), S.view === WebConductor.LOBBY, S.awaitNew && S.awaitNew.name, S.sel];
  console.log(JSON.stringify(out));
})();
`)
	none := []any{}
	wantHarness(t, got, map[string]any{
		"unfocused": false,
		"typed":     []any{"do", "do", "remix-3", []any{"docs-pass"}, []any{"s:docs-pass"}, "docs-pass"},
		"d":         []any{"a:defer", []any{"a:defer"}, "remix-3", "Defer remix-3…d", "remix-3"},
		"ran":       []any{[]any{"defer remix-3 ask"}, map[string]any{"q": "", "key": "", "target": "", "row": nil}, "", false, 5.0, 0.0, []any{"s:remix-3"}},
		"heldEnter": []any{none, boardView},
		"space":     []any{true, ""}, "spaceHeld": []any{true, ""}, "spaced": []any{"new s", false, "a:new"},
		"none": []any{"no matches", true, none}, "noneRun": []any{none, "zzz"},
		"esc1": []any{"", "", boardView, "remix-3"}, "escHeld": boardView, "esc2": "api",
		"bsHeld": []any{"", boardView}, "bs": "api",
		"altTook": true, "alt": "remix-3", "altFound": "old", "altNone": boardView, "altSleeper": []any{[]any{"waking zed"}, boardView},
		"composing": []any{none, "d", "a:defer"},
		"moved":     []any{"s:api", "s:docs-pass", "s:remix-3", "remix-3", ""}, "movedHeld": "s:docs-pass", "scrolled": true,
		"wholeRound": "a:defer", "stray": []any{"", none}, "more": "do", "less": "d",
		"dialog": []any{none, "a:defer"}, "dialogEsc": []any{0.0, "d"},
		"chord":   true,
		"clicked": []any{[]any{"defer remix-3 ask"}, ""},
		"click":   []any{[]any{"s:docs-pass"}, "remix-3", "p", "docs-pass", boardView}, "twice": []any{"docs-pass", ""},
		"clickPlain": []any{"docs-pass", boardView},
		"woke":       []any{[]any{"waking zed"}, true, "zed", "zed"},
	})
	round, _ := got["round"].([]any)
	if len(round) != 4 {
		t.Fatalf("round = %v", got["round"])
	}
	seen, acts, rows := round[0].([]any), round[1].([]any), round[2].([]any)
	if seen[0] != acts[0] || seen[1] != acts[1] || seen[2] != "s:"+rows[len(rows)-1].(string) || round[3] != "remix-3" {
		t.Errorf("moving through what d finds: %v", round)
	}
}

// A poll in the middle of a search changes none of what is being done.
func TestWebSwitchboardPollKeepsSearch(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+`
board(); type('d'); press('ArrowDown'); const key = PAL.key, input = SW.input, act = SW.actList.children[0];
input.caret = 0; input.writes = 0; scrolledTo = []; SW.list.at = SW.actList.at = 0;
S.sessions = [row('defer'), row('dd'), ...fleet().slice(1)]; renderSwitchboard();
out.kept = [SW.input === input, input.isConnected, input.value, input.caret, input.writes, document.activeElement === input, PAL.key === key, lit().join() === key, scrolledTo.length, act === SW.actList.children[0]];
out.rows = rowsOf();

// The highlighted row went: the best of what is left. A better match that
// only just came takes nothing from the one highlighted.
board(); type('docs'); const was = PAL.key; S.sessions = [row('docs'), ...fleet()]; renderSwitchboard(); out.better = [was, PAL.key];
S.sessions = [row('remix-3'), row('my-docs')]; renderSwitchboard(); out.fell = PAL.key;
S.sessions = [row('remix-3')]; renderSwitchboard(); out.empty = [PAL.key, lit()]; S.sessions = fleet(); renderSwitchboard(); out.again = PAL.key;

// The session the action is about went: the highlight stays, and Enter says so.
board(); type('d'); S.sessions = fleet().filter(s => s.name !== 'remix-3'); renderSwitchboard(); out.goneKey = PAL.key; press('Enter'); out.gone = [took(), PAL.q, S.sel];
// It fell asleep: what it cannot do any more goes.
board(); type('sle'); out.sleepKey = PAL.key; S.sessions = fleet().map(s => s.name === 'remix-3' ? row('remix-3', { sleeping: true }) : s); renderSwitchboard(); out.asleep = actsOf().includes('a:sleep');

// The view going to a session ends the search, and a tree line needs the row
// above it.
board(); S.sessions = [row('boss'), row('kid', { tree_prefix: '└ ' })]; renderSwitchboard(); out.tree = SW.list.textContent.includes('└');
type('kid'); out.noTree = SW.list.textContent.includes('└');
openSession('boss'); out.opened = PAL.q; S.view = WebConductor.LOBBY; renderSwitchboard(); out.cameBack = [SW.input.value, rowsOf().length];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"kept": []any{true, true, "d", 0.0, 0.0, true, true, true, 0.0, true}, "rows": []any{"defer", "dd", "docs-pass", "old", "zed"},
		"better": []any{"s:docs-pass", "s:docs-pass"}, "fell": "s:my-docs", "empty": []any{"", []any{}}, "again": "s:docs-pass",
		"goneKey": "a:defer", "gone": []any{[]any{"toast remix-3 is gone"}, "", "api"}, "sleepKey": "a:sleep", "asleep": false,
		"tree": true, "noTree": false, "opened": "", "cameBack": []any{"", 2.0},
	})
}

// The conductor waits for a search to end.
func TestWebPaletteHoldsConductor(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+`
board(); S.conduct = true; S.queue = ['api']; S.sessions[0].since_unix = 100;
type('do'); conductTick(); conductTick(); out.searching = S.view;
// Narrowed to a phone there is no search to wait for.
WIDE.matches = false; conductTick(); out.phone = S.view; WIDE.matches = true;
board(); S.cond = WebConductor.create(); S.conduct = true; S.queue = ['api']; S.sessions[0].since_unix = 100;
type('do'); conductTick(); press('Escape'); out.before = S.view; conductTick(); out.cleared = S.view;
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{"searching": boardView, "phone": "api", "before": boardView, "cleared": "api"})
}

// A window with room for the answers beside the conversation has an action that
// moves them there and back, by letter or search, and it is remembered. A
// narrower one says why not, and keeps the choice for when there is room.
func TestWebAnswersAside(t *testing.T) {
	got := runPageHarness(t, "const stored = {}, localStorage = { getItem: k => k in stored ? stored[k] : null, setItem(k, v) { stored[k] = String(v); }, removeItem(k) { delete stored[k]; } };\n"+boardSource(t)+sessionHarness+`
const offered = () => { open(); const n = items().includes('a:aside'); type('inline'); const found = items(); closePalette(); return [n, found]; };
const kept = () => store.get(ASIDE_KEY);
const at = () => { closePalette(); board(); S.view = 'remix-3'; document.activeElement = document.body; };
out.narrow = offered(); at(); press('i'); out.refused = [answersAside(), kept() || ''];
ROOMY.matches = true; out.roomy = offered();
at(); press('i'); out.side = [answersAside(), kept()];
ROOMY.matches = false; out.shrunk = [answersAside(), kept()]; ROOMY.matches = true; out.grown = answersAside();
open(); type('inline'); press('Enter'); out.under = [answersAside(), kept(), paletteOpen()];
at(); $('input').focus(); press('i'); out.typed = [answersAside(), $('input').value];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"narrow": []any{false, []any{}}, "refused": []any{false, ""}, "roomy": []any{true, []any{"a:aside"}},
		"side": []any{true, "side"}, "shrunk": []any{false, "side"}, "grown": true, "under": []any{false, "under", false}, "typed": []any{false, "i"},
	})
}

// With answers to tick: Shift and a digit ticks, by the key's place; Enter sends
// what is ticked, but not from a button or while typing; e opens the note; and
// Escape clears before it does anything else.
func TestWebTickKeys(t *testing.T) {
	page := string(webRemoteHTML)
	src := boardSource(t)
	for _, f := range []string{"svEsc", "digitButton", "tickDigit"} {
		if !strings.Contains(src, "function "+f+"(") {
			src += jsWhole(t, page, f) + "\n"
		}
	}
	got := runPageHarness(t, src+sessionHarness+`
closePalette(); board(); S.view = 'remix-3'; document.activeElement = document.body;
for (const id of ['1', '2']) {
  const b = el('button', 'opt'); b.dataset.key = id; b.dataset.pick = 't:' + id; $('main').append(b);
}
$('main').querySelector = sel => $('main').all(n => sel.includes('"' + n.dataset.key + '"'))[0] || null;
DEC = { node: $('main'), bar: el('div'), on: ['remix-3'], for: '["remix-3"]', can: new Map([['t:1', { text: 'one' }], ['t:2', { text: 'two' }]]) };
const did = []; sendTicked = () => did.push('send'); openNote = () => { did.push('note'); }; drawTicks = () => {}; renderDetail = () => {};
press('Enter'); out.nothing = did.splice(0);
press('!', { code: 'Digit1', shiftKey: true }); press('@', { code: 'Digit2', shiftKey: true }); out.ticked = ticked();
press('e'); press('Enter'); out.sent = did.splice(0);
const b = el('button'); b.closest = () => b; document.activeElement = b; press('Enter'); out.onButton = did.splice(0);
$('input').focus(); press('Enter'); press('e'); press('!', { code: 'Digit1', shiftKey: true }); out.typing = [did.splice(0), ticked().length];
document.activeElement = document.body; press('Escape'); out.esc = [ticked().length, S.view];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"nothing": []any{}, "ticked": []any{"t:1", "t:2"}, "sent": []any{"note", "send"},
		"onButton": []any{}, "typing": []any{[]any{}, 2.0}, "esc": []any{0.0, "remix-3"},
	})
}

// The phone's Wrap up asks first, and a note goes as the command's argument.
func TestWebWrapUpNote(t *testing.T) {
	page := string(webRemoteHTML)
	got := runPageHarness(t, `
const S = { doneCommand: '/done', current: 'a' }, s = { name: 'a', episode: 'e', waiting: true }, byName = () => s, out = {}, sent = [], asked = [];
const sendWithUndo = (name, label, fn, text) => sent.push(text), sendErr = () => {}, pollQueue = () => {};
const confirmSheet = (t, b, go, fn) => { asked.push('confirm'); fn(); }, reasonSheet = (o, pre, fn) => { asked.push(o.goLabel); fn('keep the branch\nfor now'); };
`+jsLine(t, page, "WRAP_NOTE_MAX")+"\n"+jsWhole(t, page, "sendDone")+`
sendDone(true); sendDone(false); S.doneCommand = '!wrap'; sendDone(true);
console.log(JSON.stringify({ sent, asked }));
`)
	wantHarness(t, got, map[string]any{"sent": []any{"/done keep the branch for now", "/done", "!wrap"}, "asked": []any{"Send /done", "confirm"}})
}

// The switchboard's help is its movement keys and then every action the
// selected row has, by the letter that finds it.
func TestWebSwitchboardHelp(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+`
const help = () => { showHelp(); const l = $('confirmHost').querySelectorAll('tr').map(r => r.querySelectorAll('kbd').map(k => k.textContent).join(' ') + ' = ' + r.childNodes[1].textContent); $('confirmHost').textContent = ''; return l; };
board(); let l = help(); out.awake = ['d + enter = Defer remix-3…', 'n + enter = New session', '? + enter = Help'].filter(x => !l.includes(x));
out.all = paletteActions(byName('remix-3'), 'board').filter(a => a.keys && !l.includes(a.keys + ' + enter = ' + a.label)).length;
out.moves = ['↑ ↓', 'enter', 'space', 'esc', '⌫', 'alt+1–9'].filter(k => !l.some(x => x.startsWith(k + ' = ')));
board('zed'); l = help(); out.sleeper = l.includes('X + enter = Forget zed…');
// ? is found and run like the rest.
board(); type('?'); press('Enter'); out.ran = $('confirmHost').querySelector('.help') !== null; press('?'); out.closed = [$('confirmHost').childNodes.length, PAL.q];
S.view = 'api'; l = help(); out.session = [l.some(x => /^\S \+ enter = /.test(x)), l.some(x => x.startsWith('x = '))];
// The footer's keys with a click behind them.
S.view = WebConductor.LOBBY; const acts = SW.footer.childNodes.filter(n => n.dataset.act); out.footer = [SW.footer.textContent, acts.map(n => n.dataset.act)];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"awake": []any{}, "all": 0.0, "moves": []any{}, "sleeper": true, "ran": true, "closed": []any{0.0, ""}, "session": []any{false, true},
		"footer": []any{"type to search · ↑↓ select · enter open/run · space conduct/standby · esc back · n new · ? keys", []any{"space", "n", "?"}},
	})
}

// A held Enter that opened a dialog does not also answer it.
func TestWebReasonSheetIgnoresHeldEnter(t *testing.T) {
	page := string(webRemoteHTML)
	got := runPageHarness(t, boardSource(t)+"const DEFER_REASON_MAX = 200;\n"+jsWhole(t, page, "reasonSheet")+`
N.prototype.setSelectionRange = () => {};
let saved = 0; reasonSheet({ title: 't', body: 'b', goLabel: 'g' }, '', async () => { saved++; return true; });
const box = $('confirmHost').querySelector('textarea');
const enter = repeat => { let p = false; box.on.keydown({ key: 'Enter', repeat, preventDefault() { p = true; } }); return [p, saved]; };
out.held = enter(true); out.fresh = enter(false);
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{"held": []any{true, 0.0}, "fresh": []any{true, 1.0}})
}

// newSheetSource is boardSource with the page's own New sheet opening and the
// keys it takes.
func newSheetSource(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := boardSource(t)
	stub := "const openNewSheet = o => note('new', o && o.accounts ? 'accounts' : ''), cycleTheme"
	if !strings.Contains(src, stub) {
		t.Fatal("boardHarness no longer stubs openNewSheet")
	}
	src = strings.Replace(src, stub, "const cycleTheme", 1) + jsWhole(t, page, "openNewSheet") + `
let newKeepFilter = false, newAccountPicked = false;
$('newAcct').append(el('button')); $('newList').append(el('button', 'row'));
$('newAcct').firstChild.onclick = () => note('account'); $('newList').firstChild.onclick = () => note('launch');
$('newList').firstChild.click = $('newList').firstChild.onclick;
$('newSheet').append($('newFilter'), $('newAcct'), $('newList'));
const loadProjects = async () => {}, renderNewSheet = () => {};
const shut = () => { $('newSheet').className = 'hidden'; };
`
	i := strings.Index(page, "\n$('newFilter').addEventListener('keydown'")
	src += page[i : i+strings.Index(page[i:], "\n});\n")+5]
	for _, l := range regexp.MustCompile(`(?m)^\$\('newSheet'\)\.addEventListener\(.*;$`).FindAllString(page, -1) {
		src += l + "\n"
	}
	return src
}

// What the reader asks to open ends the search it was asked from, which would
// hold it back when it comes up; a search typed since still does.
func TestWebAskedSessionEndsSearch(t *testing.T) {
	got := runPageHarness(t, newSheetSource(t)+jsWhole(t, string(webRemoteHTML), "awaitNewTick")+`
(async () => {
  const wake = async () => { board(); type('zed'); press('™', { code: 'Digit1', altKey: true }); await null; await null; };
  await wake(); out.woke = [PAL.q, SW.input.value, S.awaitNew && S.awaitNew.name];
  S.sessions.find(s => s.name === 'zed').sleeping = false; awaitNewTick(); out.opened = S.view;
  await wake(); type('do'); S.sessions.find(s => s.name === 'zed').sleeping = false; awaitNewTick(); out.since = S.view;
  const news = {};
  for (const [k, ask] of Object.entries({ chord: () => press('n', { metaKey: true }), footer: () => SW_FOOTER_ACTS.n() })) {
    board(); type('do'); ask(); news[k] = [PAL.q, $('newSheet').classList.contains('hidden'), document.activeElement === $('newFilter')]; shut();
    S.awaitNew = { name: 'api', draft: '', until: Date.now() + 30000 }; awaitNewTick(); news[k].push(S.view);
  }
  out.news = news;
  console.log(JSON.stringify(out));
})();
`)
	asked := []any{"", false, true, "api"}
	wantHarness(t, got, map[string]any{
		"woke": []any{"", "", "zed"}, "opened": "zed", "since": boardView,
		"news": map[string]any{"chord": asked, "footer": asked},
	})
}

// The Enter that opened the New sheet, still held, neither launches what a
// failed launch left in its filter nor picks an account.
func TestWebNewSheetIgnoresHeldEnter(t *testing.T) {
	got := runPageHarness(t, newSheetSource(t)+`
(async () => {
  board(); $('newFilter').value = 'app'; newKeepFilter = true; type('n'); press('Enter');
  out.filter = [document.activeElement === $('newFilter'), $('newFilter').value];
  enterOn(true); out.held = took(); enterOn(false); out.fresh = took(); shut();
  board(); type('N'); press('Enter'); await null; await null;
  out.account = document.activeElement === $('newAcct').firstChild; enterOn(true); out.heldAccount = took(); enterOn(false); out.freshAccount = took();
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"filter": []any{true, "app"}, "held": []any{}, "fresh": []any{"launch"},
		"account": true, "heldAccount": []any{}, "freshAccount": []any{"account"},
	})
}

// The preview is of the session a highlighted action names, or of none once
// that is gone, and a double click selects what it opens.
func TestWebSwitchboardPreviewAndDoubleClick(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+`
board(); type('d'); out.before = swPreviewed(); S.sessions = fleet().filter(s => s.name !== 'remix-3'); renderSwitchboard();
out.gone = [PAL.key, byName(swPreviewed()) === undefined, S.sel];
press('Escape'); out.cleared = swPreviewed();
board(); type('p'); const docs = () => SW.list.querySelectorAll('.sw-row').find(r => r.dataset.name === 'docs-pass');
click(docs()); click(docs()); out.opened = [S.view, S.sel];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"before": "remix-3", "gone": []any{"a:defer", true, "api"}, "cleared": "api", "opened": []any{"docs-pass", "docs-pass"},
	})
}

// A dialog that a palette action asks in is answered by a second Enter, not by
// the first one held. Opened any other way it takes no focus.
func TestWebPaletteConfirmTakesEnter(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+`
(async () => {
  const open = () => $('confirmHost').childNodes.length;
  board('zed'); type('X'); press('Enter'); out.asked = [document.activeElement.textContent, open(), took()];
  await enterOn(true); out.held = [open(), took()];
  await enterOn(false); out.fresh = [open(), took()];
  board('zed'); type('X'); click(SW.actList.children[0]); out.clicked = document.activeElement.textContent; press('Escape'); out.esc = [open(), took()];
  board(); confirmSheet('t', 'b', 'Go', () => {}); out.plain = document.activeElement === document.body;
  console.log(JSON.stringify(out));
})();
`)
	none := []any{}
	wantHarness(t, got, map[string]any{
		"asked": []any{"Forget", 1.0, none}, "held": []any{1.0, none},
		"fresh":   []any{0.0, []any{`/api/remote/forget {"name":"zed"}`, "toast Forgot zed"}},
		"clicked": "Forget", "esc": []any{0.0, none}, "plain": true,
	})
}

// sessionHarness opens remix-3 with the focus in the message box, and reads the
// palette over it.
const sessionHarness = `
const pal = $('palInput'), list = $('palList');
const open = (draft = '', at = $('input')) => { closePalette(); board(); S.view = 'remix-3'; S.lastView = ''; $('input').value = draft; $('input').caret = 1; (at || document.body).focus(); if (!at) document.activeElement = document.body; press('k', { metaKey: true }); took(); };
const items = () => list.children.map(n => n.dataset.item).filter(Boolean);
const litIn = () => list.querySelectorAll('.sel').map(n => n.dataset.item);
const look = () => [paletteOpen(), S.view, $('input').value, document.activeElement === $('input')];
const pick = k => { while (SPAL.key !== k) { const was = SPAL.key; press('ArrowDown'); if (SPAL.key === was) throw new Error('no ' + k); } };
const mouse = (n, from = n) => { let kept = false; $('palette').on.mousedown({ target: from, preventDefault() { kept = true; } }); $('palette').on.click({ target: n }); return kept; };
const poll = () => { conductTick(); render(); };
`

// The chords open the palette over the session, the message box's draft and
// all, and put everything back.
func TestWebSessionPalette(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+sessionHarness+`
closePalette(); board(); S.view = 'remix-3';
out.chords = [['k', { metaKey: true }], ['k', { ctrlKey: true }], ['f', { metaKey: true }]].map(([k, o]) => {
  $('input').value = 'a draft'; $('input').caret = 3; $('input').focus();
  const seen = [press(k, o), ...look(), document.activeElement === pal]; press(k, { ...o, repeat: true }); seen.push(paletteOpen());
  press(k, o); return [...seen, ...look(), $('input').caret];
});
open('a draft'); out.esc = [press('Escape'), ...look()]; press('Escape', { repeat: true }); out.escHeld = look();
open('', null); press('Escape'); out.fromPage = [document.activeElement === document.body, took(), S.view];

// This session's actions with their keys, then the other sessions.
open(); out.items = items(); out.lit = litIn(); out.kbd = list.children[0].querySelectorAll('kbd').map(k => k.textContent);
out.aria = [pal.attrs['aria-activedescendant'] === list.children[0].id, list.children[0].attrs['aria-selected'], list.children[1].attrs['aria-selected'], list.children[0].attrs.role];
type('docs'); out.found = [items(), litIn()]; type('zz'); out.none = [items(), list.textContent, 'aria-activedescendant' in pal.attrs ? pal.attrs['aria-activedescendant'] : '']; press('Enter'); out.noneRun = [paletteOpen(), took()];
open(); type('remix-3'); out.self = items().filter(k => k.startsWith('s:'));
open(); press('ArrowUp'); const top = SPAL.key; press('Tab'); press('n', { ctrlKey: true }); const down = SPAL.key; press('p', { ctrlKey: true }); press('Tab', { shiftKey: true }); out.moved = [top, down, SPAL.key, PAL.q, S.sel];
open(); type('d'); const lap = [SPAL.key]; for (let i = 0; i < items().length; i++) { press('ArrowUp'); lap.push(SPAL.key); } out.round = lap[0] === lap.pop() && new Set(lap).size === items().length;
open(); press('Escape'); press('k', { metaKey: true }); type('x'); press('Escape'); press('k', { metaKey: true }); out.fresh = [SPAL.q, pal.value, SPAL.key];

// What is a key of the session is text here, and the conductor waits.
closePalette(); board(); S.cond = WebConductor.create(); S.conduct = true; S.queue = ['api']; S.sessions.forEach((s, i) => { s.since_unix = 100 + i; }); poll(); out.escorted = S.view;
press('k', { metaKey: true }); [...'jd1X?', ' '].forEach(k => press(k)); byName('api').waiting = false; S.queue = ['docs-pass']; poll(); poll(); out.text = [pal.value, took(), S.view, S.conduct];
press('Escape'); poll(); out.after = S.view;

// It opens over nothing that asks for itself, nor before sign-in.
const tryOpen = () => { press('k', { metaKey: true }); openPalette(); return paletteOpen(); };
open(); press('Escape'); $('newSheet').className = ''; out.sheet = tryOpen(); $('newSheet').className = 'hidden';
$('confirmHost').append(el('div')); out.dialog = tryOpen(); $('confirmHost').textContent = '';
inside = false; out.outside = tryOpen(); inside = true; WIDE.matches = false; out.narrow = tryOpen(); WIDE.matches = true;

// It goes with the wide window, the session, and a dialog that comes late.
open('a draft'); WIDE.matches = false; render(); out.narrowed = look(); WIDE.matches = true;
open('a draft'); S.sessions = fleet().filter(s => s.name !== 'remix-3'); S.view = WebConductor.LOBBY; render(); out.left = [paletteOpen(), document.activeElement === document.body];
open('a draft'); confirmSheet('t', 'b', 'Go', () => {}); out.late = [paletteOpen(), document.activeElement === document.body];
open('a draft'); press('n', { metaKey: true }); out.newChord = [paletteOpen(), took()];
// An armed restart prompt does not outlive it.
closePalette(); board(); S.view = 'remix-3'; KEYS.restart = { name: 'remix-3' }; press('k', { metaKey: true }); press('Escape'); out.armed = KEYS.restart;

// On the switchboard the chords are the search line's.
closePalette(); board(); press('k', { metaKey: true }); out.board = [paletteOpen(), document.activeElement === SW.input];
console.log(JSON.stringify(out));
`)
	none := []any{}
	chord := []any{true, true, "remix-3", "a draft", false, true, true, false, "remix-3", "a draft", true, 3.0}
	back := []any{false, "remix-3", "a draft", true}
	wantHarness(t, got, map[string]any{
		"chords": []any{chord, chord, chord}, "esc": append([]any{true}, back...), "escHeld": back, "fromPage": []any{true, none, "remix-3"},
		"items": []any{"a:defer", "a:defer-until", "a:sleep", "a:sleep-until", "a:view", "a:leave", "a:wrap", "a:wrap-note", "a:close", "a:restart", "a:restart-fresh", "a:new", "a:new-account", "a:voice", "a:conduct", "a:theme", "a:help",
			"s:api", "s:docs-pass", "s:old", "s:zed"},
		"lit": []any{"a:defer"}, "kbd": []any{"d"}, "aria": []any{true, "true", "false", "option"},
		"found": []any{[]any{"s:docs-pass"}, []any{"s:docs-pass"}}, "none": []any{none, "no matches", ""}, "noneRun": []any{true, none}, "self": none,
		"moved": []any{"a:defer", "a:sleep", "a:defer", "", "remix-3"}, "round": true, "fresh": []any{"", "", "a:defer"},
		"text": []any{"jd1X? ", none, "api", true}, "escorted": "api", "after": "docs-pass",
		"sheet": false, "dialog": false, "outside": false, "narrow": false,
		"narrowed": back, "left": []any{false, true}, "late": []any{false, true}, "newChord": []any{false, []any{"new "}}, "armed": nil,
		"board": []any{false, true},
	})
}

// What Enter and a click do: the palette closes, and then the one thing chosen
// happens, once.
func TestWebSessionPaletteRuns(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+sessionHarness+`
(async () => {
  // Closed first; the focus goes back unless what ran took it, or the view went.
  open('a draft'); type('T'); press('Enter'); out.ran = [took(), ...look()]; out.held = [press('Enter', { repeat: true }), took()];
  const real = paletteActions, order = []; paletteActions = (...a) => real(...a).map(x => ({ ...x, run: () => { order.push(paletteOpen()); return x.run(); } }));
  open(); pick('a:view'); press('Enter'); out.order = [order, took()]; paletteActions = real;
  open('a draft'); type('?'); press('Enter'); out.help = [$('confirmHost').querySelector('.help') !== null, document.activeElement === document.body]; press('Escape'); out.helpEsc = [$('confirmHost').childNodes.length, ...look()];
  open(); pick('a:leave'); press('Enter'); out.leave = [S.view, document.activeElement === document.body];
  open(); type('c'); press('Enter'); out.resume = took();
  open(); pick('a:restart-fresh'); press('Enter'); out.freshStart = took();
  open('a draft'); type('d'); press('Enter', { isComposing: true }); press('Enter', { keyCode: 229 }); press('Enter', { repeat: true }); out.composing = [paletteOpen(), took()];

  // A session: a draft holds it, with today's words.
  open('a draft'); type('docs'); press('Enter'); out.drafted = [S.view, $('input').value, took()];
  open(); type('docs'); press('Enter'); out.opened = [paletteOpen(), S.view, document.activeElement === document.body, took()];
  open(); type('zed'); press('Enter'); await null; await null; out.woke = [took(), S.view, S.awaitNew.name];

  // The mouse: a row, the box, outside, and a drag from the line to outside.
  const rowOf = k => list.children.find(n => n.dataset.item === k);
  open(); out.keepsFocus = mouse(rowOf('a:theme').firstChild); out.click = [took(), paletteOpen()];
  open(); mouse(rowOf('s:api').firstChild); out.clickSession = S.view;
  open('a draft'); mouse(list); out.inBox = paletteOpen(); mouse($('palette'), pal); out.drag = paletteOpen(); mouse($('palette')); out.outside = look();
  open(); out.caret = mouse(pal);

  // The session goes between polls: an action that is not about it still runs.
  // One that is runs nothing, and the palette stays for another choice.
  const without = () => { S.sessions = fleet().filter(s => s.name !== 'remix-3'); };
  open(); type('T'); without(); press('Enter'); out.global = took();
  out.goneKeys = ['a:defer', 'a:close'].map(k => { open(); pick(k); without(); press('Enter'); return [took(), paletteOpen()]; });
  open(); without(); mouse(rowOf('a:sleep')); out.goneClick = [took(), paletteOpen()];
  console.log(JSON.stringify(out));
})();
`)
	none := []any{}
	wantHarness(t, got, map[string]any{
		"ran": []any{[]any{"theme"}, false, "remix-3", "a draft", true}, "held": []any{true, none},
		"order": []any{[]any{false}, []any{"view"}}, "help": []any{true, true}, "helpEsc": []any{0.0, false, "remix-3", "a draft", true}, "leave": []any{boardView, true},
		"resume": []any{"restart remix-3 e-remix-3 resume"}, "freshStart": []any{"restart remix-3 e-remix-3 fresh"}, "composing": []any{true, none},
		"drafted": []any{"remix-3", "a draft", []any{"toast Send or clear your draft first; it holds this session"}},
		"opened":  []any{false, "docs-pass", true, none}, "woke": []any{[]any{"waking zed"}, "remix-3", "zed"},
		"keepsFocus": true, "click": []any{[]any{"theme"}, false}, "clickSession": "api",
		"inBox": true, "drag": true, "outside": []any{false, "remix-3", "a draft", true}, "caret": false,
		"global": []any{"theme"}, "goneKeys": []any{[]any{none, true}, []any{none, true}}, "goneClick": []any{none, true},
	})
}

// Close asks in the page's dialog, which a second, separate Enter answers.
func TestWebSessionPaletteCloseAsks(t *testing.T) {
	page := string(webRemoteHTML)
	src := boardSource(t)
	stub := "const onEndTap = s => note('close', s.name), sendDone"
	if !strings.Contains(src, stub) {
		t.Fatal("boardHarness no longer stubs onEndTap")
	}
	src = strings.Replace(src, stub, "const sendEnd = (n, mode) => note('end', n, mode), sendDone", 1) + jsWhole(t, page, "onEndTap")
	got := runPageHarness(t, src+sessionHarness+`
(async () => {
  for (const [mode, more] of Object.entries({ force: {}, end: { closing: 'ready' } })) {
    open('a draft'); Object.assign(byName('remix-3'), more); render(); type('X'); press('Enter');
    const seen = [paletteOpen(), document.activeElement.textContent, took()];
    press('Enter', { repeat: true }); await enterOn(true); seen.push(took(), $('confirmHost').childNodes.length);
    await enterOn(false); out[mode] = [...seen, took(), $('confirmHost').childNodes.length];
  }
  console.log(JSON.stringify(out));
})();
`)
	none := []any{}
	wantHarness(t, got, map[string]any{
		"force": []any{false, "Force end", none, none, 1.0, []any{"end remix-3 force"}, 0.0},
		"end":   []any{false, "End session", none, none, 1.0, []any{"end remix-3 end"}, 0.0},
	})
}

// A poll behind it changes nothing under the reader's hands.
func TestWebSessionPalettePoll(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+sessionHarness+`
ROOM = 100; open('a draft'); pick('s:docs-pass'); pal.caret = 0; pal.writes = 0; scrolledTo = []; list.at = 60; const mine = () => list.children.find(n => n.dataset.item === 's:docs-pass'), node = mine();
poll(); const same = node === mine();
S.sessions = [row('newer'), ...fleet()]; poll();
out.kept = [SPAL.key, litIn(), document.activeElement === pal, pal.caret, pal.writes, list.scrollTop, scrolledTo.length, same, items().includes('s:newer')];
// A better match that only just came takes nothing; a highlighted row that
// went gives way to the best of the rest.
open(); type('docs'); S.sessions = [row('docs'), ...fleet()]; poll(); out.better = SPAL.key;
S.sessions = [row('remix-3'), row('my-docs')]; poll(); out.fell = SPAL.key;
open(); pick('a:wrap'); byName('remix-3').waiting = false; poll(); out.unwrapped = SPAL.key;
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"kept":   []any{"s:docs-pass", []any{"s:docs-pass"}, true, 0.0, 0.0, 60.0, 0.0, true, true},
		"better": "s:docs-pass", "fell": "s:my-docs", "unwrapped": "a:defer",
	})
}

// The rest of a multi-click that ran a palette's row does nothing to what opened
// under the pointer; the next click of its own does, and so does a double click
// on a session row of the switchboard.
func TestWebPaletteSwallowsRestOfClick(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+sessionHarness+`
const under = el('button'); under.onclick = () => note('under'); $('main').append(under);
const opened = el('div'); opened.onclick = () => note('under'); document.body.append(opened);
const then = first => d => d === 1 ? first : opened;
const inBoard = () => SW.actList.children[0].firstChild, inPalette = k => list.children.find(n => n.dataset.item === k).firstChild;
board(); type('d'); out.board = [clicks(2, then(inBoard())), took()];
clicks(1, () => opened); out.boardNext = took();
board(); type('d'); clicks(3, then(inBoard())); out.boardTriple = took();
// Straight after an action, a double click on a session row still opens it.
const docs = () => SW.list.querySelectorAll('.sw-row').find(r => r.dataset.name === 'docs-pass');
board(); type('d'); clicks(1, inBoard); took(); out.row = [clicks(2, docs), S.view];

open(); out.palette = [clicks(2, then(inPalette('a:theme'))), took()];
clicks(2, () => opened); out.paletteNext = took();
open(); clicks(3, then(inPalette('s:docs-pass'))); out.session = [S.view, took()];
// A button the page clicks itself, or Enter does, is no part of it (detail 0).
open(); clicks(1, () => inPalette('a:theme')); took(); clicks(1, () => opened, 0); out.byKey = took(); clicks(1, () => opened, 2); out.after = took();
// Nor does one that ran nothing swallow anything.
open(); clicks(1, () => list); clicks(1, () => opened, 2); out.nothing = took();
console.log(JSON.stringify(out));
`)
	none := []any{}
	wantHarness(t, got, map[string]any{
		"board": []any{[]any{true, false}, []any{"defer remix-3 ask"}}, "boardNext": []any{"under"}, "boardTriple": []any{"defer remix-3 ask"},
		"row":     []any{[]any{true, true}, "docs-pass"},
		"palette": []any{[]any{false, false}, []any{"theme"}}, "paletteNext": []any{"under", "under"}, "session": []any{"docs-pass", none},
		"byKey": []any{"under"}, "after": none, "nothing": []any{"under"},
	})
}

// However a dialog or the New sheet that a palette action opened goes away, a
// draft half typed has the focus back, and what is typed next goes into it. The
// reader's own focus, another view and another dialog are left alone.
func TestWebPaletteDialogGivesFocusBack(t *testing.T) {
	page := string(webRemoteHTML)
	src := newSheetSource(t)
	for stub, with := range map[string]string{
		"const deferSession = (n, o) => note('defer', n, o && o.ask ? 'ask' : o && o.pick ? 'pick' : ''), ": "const deferSession = n => reasonSheet({ title: 't', body: 'b', goLabel: 'g' }, '', async v => { note('defer', n, v); return true; }), ",
		"const onEndTap = s => note('close', s.name), ":                                                     "const onEndTap = s => confirmSheet('t', 'b', 'g', () => note('close', s.name)), ",
		", closeNewSheet = () => {};":                                                                       ";",
	} {
		if !strings.Contains(src, stub) {
			t.Fatalf("the harness no longer stubs %q", stub)
		}
		src = strings.Replace(src, stub, with, 1)
	}
	src += "const DEFER_REASON_MAX = 200;\n" + jsWhole(t, page, "reasonSheet") + "\n" + jsWhole(t, page, "closeNewSheet") + `
N.prototype.setSelectionRange = () => {};
const wrapKey = () => note('wrap key'), svEsc = () => note('esc key');
`
	got := runPageHarness(t, src+sessionHarness+`
(async () => {
  const host = $('confirmHost'), box = () => document.activeElement;
  // A key on what has the focus: its own listener, then the page's.
  const keyIn = key => { const e = { key, target: box(), preventDefault() { this.defaultPrevented = true; }, stopPropagation() {} }; if (box().on && box().on.keydown) box().on.keydown(e); settle(); if (!e.defaultPrevented) press(key); };
  const button = text => () => host.querySelectorAll('button').find(b => b.textContent === text);
  // A press on a button takes the focus, one on anything else drops it.
  const hit = async at => { const n = at(); document.activeElement = n.tag === 'button' ? n : document.body; clicks(1, () => n); await null; await null; await null; settle(); };
  const back = () => hit(() => host.firstChild);
  const ways = {
    'a:help': { esc: () => press('Escape'), key: () => press('?'), button: () => hit(button('Close')), backdrop: back },
    'a:defer': { esc: () => keyIn('Escape'), cancel: () => hit(button('Cancel')), backdrop: back, confirm: () => hit(button('g')) },
    'a:close': { esc: () => press('Escape'), cancel: () => hit(button('Cancel')), backdrop: back, confirm: () => hit(button('g')) },
    'a:new': { esc: () => keyIn('Escape'), away: () => { document.activeElement = document.body; press('Escape'); }, cancel: () => hit(() => $('newClose')), started: () => { closeNewSheet(); settle(); } },
  };
  $('newClose').tag = 'button'; $('newClose').onclick = closeNewSheet;
  const from = k => { shut(); open('a draft'); pick(k); press('Enter'); return overlayOpen() && document.activeElement !== $('input'); };
  out.lost = [];
  for (const [k, by] of Object.entries(ways)) for (const [way, go] of Object.entries(by)) {
    const up = from(k); await go();
    const at = document.activeElement === $('input'); press('x');
    if (!up || overlayOpen() || !at || $('input').value !== 'a draftx' || S.view !== 'remix-3') out.lost.push([k, way, up, overlayOpen(), at, $('input').value]);
  }
  took();

  // Not when it is no longer wanted there.
  const where = () => document.activeElement === $('input') ? 'draft' : document.activeElement === document.body ? 'page' : 'elsewhere';
  const other = el('button'); document.body.append(other);
  from('a:help'); other.focus(); press('Escape'); out.focused = where();
  from('a:help'); S.view = 'api'; press('Escape'); out.moved = where();
  S.view = 'remix-3'; host.append(el('div')); settle(); host.textContent = ''; settle(); out.forgotten = where();
  from('a:help'); WIDE.matches = false; host.textContent = ''; settle(); out.narrowed = where(); WIDE.matches = true;
  // One dialog giving way to another waits for that one.
  from('a:close'); confirmSheet('t2', 'b', 'g', () => {}); settle(); out.second = where(); press('Escape'); out.thenBack = where();
  // A dialog that no palette action opened gives nothing back.
  shut(); open('a draft'); press('Escape'); document.activeElement = document.body; showHelp(); settle(); press('Escape'); out.plain = where();

  // The Enter that answers the dialog, still held, does not go on into the
  // draft it gives the focus to; nor does an Escape that closed it.
  const goesOn = key => { const e = { key, repeat: true, stopped: false, preventDefault() {}, stopPropagation() { this.stopped = true; } }; document.caught.keydown(e); return !e.stopped; };
  from('a:close'); press('Enter', { repeat: true }); const go = button('g')(); document.caught.keydown({ key: 'Enter', repeat: false }); go.onclick(); settle();
  out.held = [where(), goesOn('Enter')];
  from('a:help'); press('Escape'); out.heldEsc = goesOn('Escape');
  // A key held in the dialog's own box is that box's.
  from('a:defer'); document.caught.keydown({ key: 'Backspace', repeat: false }); out.heldInBox = goesOn('Backspace');
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"lost": []any{}, "focused": "elsewhere", "moved": "page", "forgotten": "page", "narrowed": "page",
		"second": "page", "thenBack": "draft", "plain": "page",
		"held": []any{"draft", false}, "heldEsc": false, "heldInBox": true,
	})
}

// Start voice conductor is found by its words while no conductor is listed. It
// asks the lobby once, and opens the session when it is listed, unless the
// reader went elsewhere; a refusal is the lobby's own words.
func TestWebPaletteStartsVoice(t *testing.T) {
	page := string(webRemoteHTML)
	src := boardSource(t)
	stub := "const startVoice = () => note('voice');\n"
	if !strings.Contains(src, stub) {
		t.Fatal("boardHarness no longer stubs startVoice")
	}
	src = strings.Replace(src, stub, "let voiceStarting = false;\n", 1) + jsLine(t, page, "NEW_TIMEOUT_MS") + "\n" +
		jsFunction(t, page, "startVoice") + "\n" + jsWhole(t, page, "sleepFailure") + "\n" + jsWhole(t, page, "awaitNewTick") + "\n" + jsWhole(t, page, "parkDraft") + "\nconst autosize = () => {}, talkApart = () => {};\n"
	got := runPageHarness(t, src+sessionHarness+`
(async () => {
  const best = q => { board(); type(q); return PAL.key; };
  out.found = ['voice', 'conductor', 'call', 'conduct'].map(best);
  open(); type('voice'); out.over = SPAL.key; closePalette();
  const conductor = () => row('voice', { voice: true });
  board(); S.sessions.push(conductor()); type('voice'); out.listed = [PAL.key, actsOf().includes('a:voice')];
  open(); S.sessions.push(conductor()); type('voice'); out.listedOver = items(); closePalette();

  // answer ends the request; list is a poll that has the session.
  let answer;
  api = (path, body) => { note(path, JSON.stringify(body)); return new Promise((ok, no) => { answer = e => { e ? no(e) : ok({ name: 'voice' }); }; }); };
  const done = async e => { answer(e); for (let i = 0; i < 5; i++) await null; };
  const list = () => { S.sessions.push(conductor()); awaitNewTick(); };
  board(); type('voice'); press('Enter'); out.asked = took();
  type('voice'); press('Enter'); out.second = took();
  await done(); out.up = [took(), S.view]; list(); out.opened = [took(), S.view];
  // Over a session, its draft stays with it.
  open('a draft'); type('voice'); press('Enter'); took(); await done(); took(); list();
  out.draft = [took(), S.view, S.drafts.get('remix-3')]; S.drafts.clear();
  // A session opened by hand meanwhile stays; one the conductor opened does not.
  const meanwhile = async byConductor => { board(); type('voice'); press('Enter'); goView('api', { byConductor }); took(); await done(); const said = took(); list(); return [said, S.view]; };
  out.elsewhere = await meanwhile(false); out.conducted = (await meanwhile(true))[1];
  // Refused, and then asked again.
  out.failed = [];
  for (const [code, message] of [['launch', 'voice conductor: why'], ['busy', 'a launch is in flight'], ['unconfirmed', 'Couldn’t confirm that reached the session']]) {
    board(); type('voice'); press('Enter'); took(); await done({ code, message }); out.failed.push(took()); out.wait = S.awaitNew;
  }
  console.log(JSON.stringify(out));
})();
`)
	const hint = "Type /voice call in the voice session to start the call"
	wantHarness(t, got, map[string]any{
		"found": []any{"a:voice", "a:voice", "a:voice", "a:conduct"}, "over": "a:voice",
		"listed": []any{"s:voice", false}, "listedOver": []any{"s:voice"},
		"asked":     []any{"toast Starting the voice conductor…", "/api/remote/voice {}"},
		"second":    []any{"toast Already starting the voice conductor…"},
		"up":        []any{[]any{"toast Voice conductor started; opening it…"}, boardView},
		"opened":    []any{[]any{"toast " + hint}, "voice"},
		"draft":     []any{[]any{"toast Your draft is kept with remix-3. " + hint}, "voice", "a draft"},
		"elsewhere": []any{[]any{"toast Voice conductor started. " + hint}, "api"}, "conducted": "voice",
		"failed": []any{[]any{"toast voice conductor: why"}, []any{"toast a launch is in flight"},
			[]any{"toast Couldn’t confirm the voice conductor started; check the session list before trying again"}},
		"wait": nil,
	})
}

// The list's groups and return times hold through a search, and count down
// while it is open; the palette's rows say when a session comes back too.
func TestWebPaletteUpcoming(t *testing.T) {
	got := runPageHarness(t, boardSource(t)+sessionHarness+`
let NOW = 1800000000000; Date.now = () => NOW;
const withUpcoming = () => { const f = fleet(); f.splice(3, 0, row('soon', { deferred: true, family_group: 2, returns: '3:30 PM', returns_at: NOW / 1000 + 7800 })); return f; };
const drawn = () => SW.list.children.map(n => n.dataset.name || n.textContent);
const cell = (root, name, c) => root.querySelectorAll('.sw-row').find(r => r.dataset.item === 's:' + name).querySelector(c).textContent;
board(); S.sessions = withUpcoming(); renderSwitchboard(); out.all = drawn();
type('o'); out.found = drawn(); out.at = cell(SW.list, 'soon', '.sw-st'); out.age = [cell(SW.list, 'soon', '.sw-age')];
[60, 7740].forEach(s => { NOW += s * 1000; renderSwitchboard(); out.age.push(cell(SW.list, 'soon', '.sw-age')); }); out.stays = [PAL.q, drawn().length];
press('Escape'); type('zed'); out.one = drawn();
open(); S.sessions = withUpcoming(); poll(); out.dialog = [cell(list, 'soon', '.sw-st'), cell(list, 'old', '.sw-st')];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"all":   []any{"api", "remix-3", "docs-pass", "─ upcoming", "soon", "─ deferred", "old", "zed"},
		"found": []any{"docs-pass", "─ upcoming", "soon", "─ deferred", "old"},
		"at":    "3:30 PM", "age": []any{"2h10m", "2h9m", "due"}, "stays": []any{"o", 5.0},
		"one": []any{"zed"}, "dialog": []any{"3:30 PM", "Idle"},
	})
}

// A search dropped where the switchboard is not showing draws no switchboard
// there; it is gone when the switchboard shows again.
func TestWebSearchDroppedOffTheSwitchboard(t *testing.T) {
	got := runPageHarness(t, newSheetSource(t)+`
board(); type('do'); WIDE.matches = false; const phone = el('div'); $('main').replaceChildren(phone); $('composer').className = '';
openNewSheet(); out.phone = [$('main').firstChild === phone, $('composer').classList.contains('hidden'), PAL.q]; shut();
WIDE.matches = true; render(); out.wide = [SW.input.value, rowsOf().length];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{"phone": []any{true, false, ""}, "wide": []any{"", 5.0}})
}
