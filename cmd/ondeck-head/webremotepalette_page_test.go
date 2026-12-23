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
const ids = {}, $ = id => ids[id] = ids[id] || el('div');
$('newSheet').className = $('sheet').className = 'hidden';
$('input').value = '';
LIVE = $('main');
const WIDE = { matches: true }, inside = true;
const KEYS = { restart: null };
const calls = [], note = (...a) => { calls.push(a.join(' ')); };
const row = (name, o) => ({ name, state: 'Idle', waiting: true, pane: true, episode: 'e-' + name, topic: '', prompt: '', ...o });
const fleet = () => [row('api', { pr: '#101' }), row('remix-3'), row('docs-pass'), row('old', { deferred: true, family_group: 2 }), row('zed', { sleeping: true, deferred: true, waiting: false, pane: false, family_group: 2 })];
const S = { sessions: fleet(), queue: [], conduct: false, cond: WebConductor.create(), view: WebConductor.LOBBY, lastView: '', sel: 'remix-3', previewOn: true, online: true, accounts: [], banner: 'none', doneCommand: '/done',
  drafts: new Map(), awaitNew: null, viewByConductor: false, get current() { return this.view === WebConductor.LOBBY ? null : this.view; } };
const CV = { view: { view: 'chat' } }, PR_CHECKS = {}, ANSWERS = {};
const toast = m => note('toast', m), render = () => { if (swShown()) renderSwitchboard(); };
const answeredHeld = () => false, voiceIdle = () => false, fitView = () => {}, setComposerHeight = () => {}, swAccountColor = () => '';
const openConvo = () => {}, restoreDraft = () => {}, pollDetail = () => {}, pollQueue = () => {}, closeSheet = () => {}, showArrival = () => {};
const window = { scrollTo() {}, open: (...a) => note('window.open', ...a) }, location = { reload: () => note('reload') };
const swRenderPreview = () => {}, PV = { name: '' };
const pollPreview = () => { PV.name = swPreviewed(); };
const deferSession = (n, o) => note('defer', n, o && o.ask ? 'ask' : ''), editBlocker = n => note('blocker', n), sleepSession = (n, b) => note('sleep', n, b);
const undeferSleeper = n => note('wake', n), editSleeperBlocker = n => note('sleepBlocker', n), togglePriority = n => note('priority', n);
const onEndTap = s => note('close', s.name), sendDone = c => note('wrap', S.current, c), toggleView = () => note('view');
const restartGo = fresh => { note('restart', KEYS.restart.name, KEYS.restart.episode, fresh ? 'fresh' : 'resume'); KEYS.restart = null; };
const openNewSheet = o => note('new', o && o.accounts ? 'accounts' : ''), cycleTheme = () => note('theme');
const wakeSleeper = async n => { note('waking', n); return true; };
let wakingNow = false, api = async (path, body) => note(path, JSON.stringify(body));
const handleWriteFailure = () => false, closeNewSheet = () => {};
function press(key, o = {}) {
  const e = { key, code: '', repeat: false, isComposing: false, keyCode: 0, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...o,
    target: document.activeElement, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; } };
  onShortcut(e);
  const f = document.activeElement;
  if (e.defaultPrevented || f !== SW.input || e.metaKey || e.ctrlKey || e.altKey) return e.defaultPrevented;
  if (key.length === 1) { f.val = f.value + key; f.caret = f.val.length; f.on.input({}); }
  else if (key === 'Backspace' && f.value) { f.val = f.value.slice(0, -1); f.caret = f.val.length; f.on.input({}); }
  return e.defaultPrevented;
}
// enterOn is Enter on whatever has the focus in a sheet or dialog: the listeners
// around it that catch it, its own, and then the click a browser gives a button.
function enterOn(repeat) {
  const at = document.activeElement, e = { key: 'Enter', repeat, target: at, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; } };
  for (let n = at.parentNode; n && !e.stopped; n = n.parentNode) if (n.caught && n.caught.keydown) n.caught.keydown(e);
  if (!e.stopped && at.on && at.on.keydown) at.on.keydown(e);
  if (at.tag === 'button' && !e.defaultPrevented) return at.onclick();
}
const type = s => [...s].forEach(c => press(c));
const took = () => calls.splice(0);
const rowsOf = () => SW.list.querySelectorAll('.sw-row').map(r => r.dataset.name);
const actsOf = () => SW.actList.children.map(a => a.dataset.item);
const lit = () => SW.root.querySelectorAll('.sel').map(n => n.dataset.item);
const click = n => (n.closest('.sw-act') ? SW.actList : SW.list).on.click({ target: n });
const board = (sel = 'remix-3') => { $('confirmHost').textContent = ''; S.view = WebConductor.LOBBY; S.sessions = fleet(); S.sel = sel; S.conduct = false; S.awaitNew = null; calls.length = 0; document.activeElement = document.body; renderSwitchboard(); palQuery(''); calls.length = 0; scrolledTo = []; };
const out = {};
`

// boardSource is the page's own switchboard and palette over boardHarness.
func boardSource(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := string(webConductorJS) + string(webPaletteJS) + fakeDOM + boardHarness
	for _, l := range []string{"SW_FOOTER", "SW_GROUP_CLOSING", "PAL", "MODIFIER_KEYS", "REPEAT_KEYS", "KEY_LABELS", "byName"} {
		src += jsLine(t, page, l) + "\n"
	}
	for _, b := range []string{"const SW_FOOTER_ACTS = {"} {
		src += jsBlock(t, page, b)
	}
	for _, c := range []string{"SESSION_KEYS", "SWITCHBOARD_HELP", "CHORD_HELP"} {
		src += webKeyMapBody(t, page, c) + "\n];\n"
	}
	i := strings.Index(page, "\nconst SW_NAME_COL_W")
	src += page[i:i+strings.Index(page[i:], ";\n")+2] + "\n"
	i = strings.Index(page, "\nconst SW = {")
	src += page[i:i+strings.Index(page[i:], "};\n")+3] + "\n"
	for _, f := range []string{"swShown", "swDividerAt", "swDuration", "swSleepAge", "swThreshold", "swCtxBar", "swCell", "swRowState", "swCloseLook", "swRow",
		"swActRow", "swBuild", "swMarkSel", "swShowSel", "swPickSel", "swMode", "swPreviewed", "swSelect", "swBack", "swKey", "renderSwitchboard", "fillKept",
		"palItems", "palKey", "palQuery", "palMove", "palRun", "focusConfirm", "heldEnter", "paletteActions", "overlayOpen", "onShortcut", "showHelp", "conductTick", "goView", "openSession",
		"draftHolds", "backToQueue", "skipSession", "toggleConduct", "setConduct", "confirmSheet", "forgetSleeper", "endMode"} {
		src += jsWhole(t, page, f) + "\n"
	}
	return src + jsFunction(t, page, "swOpen") + "\n" + jsLine(t, page, "FORCE_RESTING") + "\n" + jsLine(t, page, "forceRests") + "\n"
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
out.awake = some(does(cases.awake, 'session'), 'defer', 'sleep', 'view', 'wrap', 'close', 'restart', 'restart-fresh', 'pr', 'new', 'new-account', 'theme');
out.deferred = some(does(cases.deferred, 'board'), 'defer', 'blocker', 'sleep-blocker', 'priority', 'reload');
out.sleeping = some(does(cases.sleeping, 'board'), 'wake', 'blocker', 'forget');
const act = (id, s, where) => paletteActions(s, where).find(a => a.id === id);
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
	const boardAny, sessionAny = " new new-account conduct theme help preview reload", " new new-account conduct theme help"
	wantHarness(t, got, map[string]any{
		"board": map[string]any{
			"awake":    "defer sleep priority" + boardAny,
			"deferred": "defer blocker sleep sleep-blocker priority" + boardAny,
			"sleeping": "wake blocker forget" + boardAny,
			"none":     strings.TrimSpace(boardAny),
			"busy":     "defer sleep priority" + boardAny,
			"asking":   "defer sleep priority" + boardAny,
			"closing":  "defer sleep priority" + boardAny,
		},
		"session": map[string]any{
			"awake":    "defer sleep view leave wrap close restart restart-fresh parent pr" + sessionAny,
			"deferred": "defer blocker sleep sleep-blocker view leave wrap close restart restart-fresh parent pr" + sessionAny,
			"sleeping": "wake blocker forget leave" + sessionAny,
			"none":     strings.TrimSpace(sessionAny),
			"busy":     "defer sleep view leave restart restart-fresh" + sessionAny,
			"asking":   "defer sleep view leave close restart restart-fresh" + sessionAny,
			"closing":  "defer sleep view leave close restart restart-fresh" + sessionAny,
		},
		"twice": []any{"restart+restart-fresh"}, "noWrap": false, "noView": false, "noParent": false,
		"awake": []any{"Defer remix-3… / d / defer remix-3 ask", "Sleep remix-3… / s / sleep remix-3 false", "Terminal / v / view", "Wrap up remix-3 / x / wrap remix-3 false",
			"Close remix-3… / X / close remix-3", "Restart Claude: resume / c / restart remix-3 e-remix-3 resume", "Restart Claude: fresh / c / restart remix-3 e-remix-3 fresh",
			"Open pull request #7 / o / window.open https://example.com/7 _blank noopener", "New session / n / new ", "New session, choose account / N / new accounts", "Colour scheme: auto, light, dark / T / theme"},
		"deferred": []any{"Undefer remix-3… / d / defer remix-3 ask", "Edit remix-3’s blocker… / D / blocker remix-3", "Sleep remix-3, edit blocker… / S / sleep remix-3 true",
			"remix-3: first in the queue / p / priority remix-3", "Reload the page / R / reload"},
		"sleeping":    []any{"Wake and undefer remix-3… / s / wake remix-3", "Edit remix-3’s blocker… / S / sleepBlocker remix-3", "Forget remix-3… / X / "},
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
// The chords: the search line, from a session by way of the switchboard.
board(); press('k', { metaKey: true }); out.chord = document.activeElement === SW.input;
goView('api'); document.activeElement = document.body; press('f', { metaKey: true }); out.chordBack = [S.view, document.activeElement === SW.input];
goView('api'); document.activeElement = document.body; $('input').value = 'draft'; press('k', { ctrlKey: true }); out.chordDraft = [S.view, document.activeElement === SW.input]; $('input').value = ''; took();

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
		"chord": true, "chordBack": []any{boardView, true}, "chordDraft": []any{"api", false},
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
