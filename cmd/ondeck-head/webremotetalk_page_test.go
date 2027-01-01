package main

import (
	"regexp"
	"strings"
	"testing"
)

// talkHarness is what the page's conductor screen needs around it: a phone, a
// clock that only advance moves, an api whose calls wait for an answer, and a
// speechSynthesis that records. As in WebKit, cancel says error to the
// utterance it cuts off, before it returns.
const talkHarness = `
let NOW = 1e12, nextTimer = 1;
const timers = new Map();
Date.now = () => NOW;
const setTimeout = (f, ms) => { timers.set(nextTimer, { f, at: NOW + (ms || 0) }); return nextTimer++; };
const clearTimeout = id => { timers.delete(id); };
const tick = () => new Promise(r => setImmediate(r));
async function advance(ms) {
  const to = NOW + ms;
  for (;;) {
    const due = [...timers].filter(([, t]) => t.at <= to).sort((a, b) => a[1].at - b[1].at)[0];
    if (!due) break;
    timers.delete(due[0]); NOW = Math.max(NOW, due[1].at); due[1].f(); await tick();
  }
  NOW = to; await tick();
}
N.prototype.addEventListener = function (ev, f) { (this.on = this.on || {})[ev] = f; };
N.prototype.contains = function (n) { for (; n; n = n.parentNode) if (n === this) return true; return false; };
const WIDE = { matches: false };
const ids = {}, $ = id => ids[id] = ids[id] || Object.assign(el(id === 'main' ? 'main' : 'div'), { id, value: '' });
LIVE = $('main');
const docOn = {}, winOn = {};
let inside = true;
Object.assign(document, { hidden: false, body: new N('body'), addEventListener: (ev, f) => { docOn[ev] = f; } });
const said = [];
let voices = [{ name: 'Local', lang: 'en-US', localService: true, default: true }], mute = false;
const speech = {
  cur: null, getVoices: () => voices,
  speak(u) { said.push(u.volume === 0 ? '(quiet)' : u.text); if (u.volume !== 0 && !mute) this.cur = u; },
  cancel() { const u = this.cur; this.cur = null; if (u) { said.push('(cut)'); u.onerror({ error: 'canceled' }); } },
};
const heard = () => { const u = speech.cur; speech.cur = null; u.onstart(); u.onend(); };
class SpeechSynthesisUtterance { constructor(t) { this.text = t; } }
const window = { scrollY: 0, scrollTo() {}, speechSynthesis: speech, addEventListener: (ev, f) => { winOn[ev] = f; } };
const navigator = { language: 'en-US' };
const location = { pathname: '/remote', search: '', hash: '' };
const history = { replaceState: (a, b, url) => { location.hash = url.includes('#') ? url.slice(url.indexOf('#')) : ''; } };
const kept = {}, store = { get: k => k in kept ? kept[k] : null, set: (k, v) => { kept[k] = v; return true; }, del() {} };
class ResizeObserver { observe() {} disconnect() {} }
const requestAnimationFrame = f => f();
const calls = [], toasts = [], opened = [];
const api = (path, body) => { let c; const p = new Promise((ok, no) => { c = { path, body, ok, no: (code, message) => no(Object.assign(new Error(message || code), { code })) }; }); calls.push(c); return p; };
const posts = () => calls.filter(c => c.path === '/api/remote/send').map(c => c.body);
const toast = m => toasts.push(m);
let offers = 0; const confirmSheet = () => { offers++; };
const nop = () => {}, none = () => null;
let polls = 0; const pollQueue = () => { polls++; }, pollDetail = nop, closeSheet = nop, autosize = nop, renderThumbs = nop, fitView = nop, setComposerHeight = nop, renderHead = nop;
const palHolds = () => false, answeredHeld = () => false, dropImages = nop;
const loadEarlier = nop, apiBanner = nop, nextBar = nop, renderComposer = nop, attachLongPress = nop, prChip = none, familyLine = none, svTop = none, renderRail = nop, renderSleeper = nop;
const screenBusy = () => false, renderScreen = nop, renderEmpty = nop, svNumberChips = c => c, SCR = { card: null }, pageError = e => { throw e; };
const isGlobalFailure = e => e.code === 'offline', handleApiFailure = nop, handleWriteFailure = () => false;
const openSession = name => { opened.push(name); goView(name); render(); };
const render = () => { renderDetail(); };
const LOBBY = WebConductor.LOBBY, PAL = {}, KEYS = {};
const S = { talk: false, sessions: [], queue: [], view: LOBBY, viewByConductor: false, get current() { return this.view === LOBBY ? null : this.view; },
  detail: null, detailError: '', detailAt: 0, online: true, apiError: '', queueAt: 1, drafts: new Map(), images: new Map(), outgoing: '', awaitNew: null, headless: [], conduct: false, cond: WebConductor.create(), banner: 'none', suggestOn: true, replies: ['go on'] };
const byName = n => S.sessions.find(s => s.name === n), imagesOf = () => [];
const input = $('input');
let pendingSend = null, NOTE = null;
let PICK = null; const setPick = nop, pickDone = nop, NEW_TIMEOUT_MS = 40000;
$('talkState').className = '';
`

// talkDrive is what the tests do and look at. The conductor's session has a
// name that says nothing.
const talkDrive = `
let items = [], turn = 0, over = {}, extra = {};
const session = o => ({ name: 'desk', voice: true, waiting: true, state: 'Idle', episode: 'ep' + turn, turn: '@at-' + turn, ...over, ...o });
const other = { name: 'voice', waiting: true, state: 'Idle', episode: 'x' };
// show is a poll drawn, with the conversation fetched.
const show = o => {
  over = o || {};
  S.sessions = [other, session()];
  talkTick();
  S.detail = { session: session(), conversation: items.length ? { id: 'c', rev: turn } : undefined, ...extra };
  CV.cv = { ...CV.cv, id: items.length ? 'c' : '', rev: turn, items };
  render();
};
const add = o => { turn += 10; items = items.concat({ id: turn + '-0', ...o }); };
const reply = (text, o) => { add({ kind: 'text', text, end: true, ...o }); };
const his = (text, o) => { add({ kind: 'prompt', text, phone: true, ...o }); };
const shown = id => !$(id).classList.contains('hidden');
const state = () => $('talkState').textContent;
const type = t => { input.value = t; input.on.input(); };
// A finger put down does nothing: iOS counts no tap, so no speech, until it lifts.
const press = () => {
  const now = () => JSON.stringify([said, input.value, calls.length, CV.pending.length, TK.mine, TK.asked]), was = now();
  $('sendBtn').on.touchstart({ preventDefault() {} });
  if (now() !== was) throw new Error('touchstart acted: ' + was + ' to ' + now());
};
const lift = at => { document.elementFromPoint = () => at; $('sendBtn').on.touchend({ preventDefault() {}, changedTouches: [{ clientX: 1, clientY: 1 }] }); };
const tap = () => { press(); lift($('sendBtn')); };
// poll is pollQueue with these sessions, in its order.
const poll = list => { S.sessions = list; pruneDrafts(); if (S.current && !byName(S.current)) talkGone(false); if (S.talk) talkTick(); conductTick(); render(); };
const last = () => calls[calls.length - 1];
const noteText = () => NOTE ? NOTE.msg : '';
const sent = async () => { tap(); await advance(1800); const c = last(); c.ok({ ok: true }); await tick(); };
const out = {};
const finish = f => f().then(() => console.log(JSON.stringify(out)), e => { console.error(e); process.exit(1); });
`

func talkSource(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := string(webConductorJS) + string(webConvoJS) + string(webTalkJS) + fakeDOM + talkHarness
	src += placingSource(t, "goView", "parkDraft", "restoreDraft", "takeInput", "giveBack", "sendWithUndo", "note", "sendErr", "clearNote", "renderNote",
		"pruneDrafts", "unsentOther", "conductTick", "composerDraft", "outgoing", "awaitNewTick", "pendAt", "pendSend", "pendNow", "pendGo", "pendDrop", "pendSettle", "drawSends")
	return src + pageSlice(t, page, "// ---------- the conductor screen ----------", "// ---------- images in the composer ----------") +
		pageSlice(t, page, "// Return sends on the phone keyboard", "async function sendTyped(") +
		jsFunction(t, page, "sendTyped") + "\n" + talkDrive
}

// The screen is of the session marked as the conductor, whatever its name;
// with none it offers to start one, and with two it sends nothing.
func TestTalkWhichSession(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
const words = () => $('main').textContent, button = l => tags($('main'), 'button').find(b => b.textContent === l);
finish(async () => {
  S.sessions = [other]; S.view = 'voice'; S.viewByConductor = true; input.value = 'half a thought';
  openTalk();
  out.none = [S.talk, S.current, words().includes('not running'), shown('composer'), !!button('Start the conductor'), location.hash];
  out.parked = [input.value, S.drafts.get('voice')];
  const go = button('Start the conductor'); go.onclick(); go.onclick(); await tick();
  out.start = calls.map(c => [c.path, JSON.stringify(c.body)]);
  out.starting = [!!button('Start the conductor'), words().includes('Starting')];
  last().ok({ ok: true }); await tick(); talkTick(); render();
  out.waits = [S.current, words().includes('Starting')];
  add({ kind: 'text', text: 'hello', end: true }); show();
  out.listed = [S.current, shown('composer'), state(), location.hash];
  // Its name moves; the mark is what counts.
  S.sessions = [other, { ...session(), name: 'desk-2' }]; talkTick(); out.renamed = S.current;
  S.sessions = [other, session(), { ...session(), name: 'desk-2' }]; talkTick(); render();
  out.two = [S.current, words().includes('More than one'), shown('composer')];
  show();
  closeTalk(); out.back = [S.talk, S.current, S.viewByConductor, input.value, location.hash];
  // Failed starts.
  S.sessions = [other]; openTalk(); render();
  const fail = async (code, msg) => { button('Start the conductor').onclick(); await tick(); last().no(code, msg); await tick(); render(); return [words().includes(msg), !!button('Start the conductor')]; };
  out.busy = await fail('busy', 'a session is already starting');
  out.launch = await fail('launch', 'could not start it');
  out.maybe = await fail('unconfirmed', 'no answer');
  await advance(31000); render();
  out.slow = await fail('timeout', 'still starting');
  await advance(31000); render(); out.neverListed = [words().includes('isn’t listed'), !!button('Start the conductor')];
  // It goes while he writes: the words stay, and nothing takes them elsewhere.
  show(); type('yes'); talkGone(false); render(); out.gone = [S.talk, S.current, input.value, shown('composer')];
});
`)
	wantHarness(t, got, map[string]any{
		"none": []any{true, nil, true, false, true, "#conductor"}, "parked": []any{"", "half a thought"},
		"start":    []any{[]any{"/api/remote/voice", "{}"}},
		"starting": []any{false, true}, "waits": []any{nil, true},
		"listed": []any{"desk", true, "Ready", "#conductor"}, "renamed": "desk-2",
		"two":  []any{nil, true, false},
		"back": []any{false, "voice", true, "half a thought", ""},
		"busy": []any{true, true}, "launch": []any{true, true}, "maybe": []any{false, false}, "slow": []any{false, false},
		"neverListed": []any{true, true}, "gone": []any{true, nil, "yes", false},
	})
}

// What is drawn: the conversation with each item's own number and a button to
// hear each reply, a line of state, and none of a session's answers.
func TestTalkScreen(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
finish(async () => {
  reply('1. one\n1. two\n5. five\n\nOr:\n\n1. one\n1. two'); his('ok'); reply('done');
  S.sessions = [other, session()]; openTalk(); show();
  const li = tags($('main'), 'li').map(x => x.value);
  out.numbers = li;
  out.plays = classed($('main'), 'talk-play').map(b => b.attrs['aria-label']);
  out.answers = classed($('main'), 'decision').length + classed($('main'), 'sugg').length + classed($('main'), 'fixed').length;
  const card = CV.card; show(); out.sameCard = card === CV.card && $('main').childNodes.filter(n => n === card).length === 1;
  out.ready = [state(), $('sendBtn').disabled, shown('talkOpen')];
  show({ waiting: false, state: 'Working' }); out.working = [state(), $('sendBtn').disabled, shown('talkOpen')];
  show({ dialog: true, state: 'Asking' }); out.dialog = [state(), $('sendBtn').disabled, shown('talkOpen')];
  $('talkOpen').onclick(); out.opened = [opened, S.talk, S.current];
  openTalk(); show({ blocked: 'on a dialog' }); out.blocked = [shown('talkOpen'), $('sendBtn').disabled];
  S.online = false; show(); out.offline = [state(), $('sendBtn').disabled]; S.online = true;
  S.detailError = 'no answer'; show(); out.stale = [state().includes('no answer'), $('sendBtn').disabled]; S.detailError = '';
  extra = { conversation: { id: 'c', rev: 999 } }; show(); out.behind = $('sendBtn').disabled; extra = {};
  closeTalk(); goView('desk'); S.detail = { suggestions: { status: 'ok', items: [] }, session: session(), conversation: { id: 'c', rev: turn } }; CV.cv = { ...CV.cv, id: 'c', rev: turn, items }; render();
  out.normal = [classed($('main'), 'talk-play').length, tags($('main'), 'li').map(x => x.value === undefined)];
});
`)
	off := []any{true, true, true, true, true}
	wantHarness(t, got, map[string]any{
		"numbers": []any{1.0, 1.0, 5.0, 1.0, 2.0}, "plays": []any{"Hear this reply", "Hear this reply"}, "answers": 0.0, "sameCard": true,
		"ready": []any{"Ready", false, false}, "working": []any{"Working…", true, false},
		"dialog": []any{"The conductor has a question open.", true, true},
		"opened": []any{[]any{"desk"}, false, "desk"}, "blocked": []any{true, true},
		"offline": []any{"Offline", true}, "stale": []any{true, true}, "behind": true,
		"normal": []any{0.0, off},
	})
}

// A message answers the reply that was on screen when he began to write it.
func TestTalkSendsTheTurnHeSaw(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
finish(async () => {
  reply('Shall I?'); S.sessions = [other, session()]; openTalk(); show();
  type('go on'); tap(); out.held = [input.value, posts().length, state()];
  type('next'); tap(); out.oneAtATime = [input.value, posts().length]; type('');
  await advance(1800); out.post = posts()[0]; last().ok({ ok: true }); await tick();
  out.after = [input.value, noteText(), CV.pending.map(p => p.state)];
  // A read-back lands while he writes.
  his('go on'); reply('I will delete x. Yes?', { end: true }); show();
  type('yes'); reply('No: I will delete y. Yes?'); show();
  out.news = [input.value, state(), $('sendBtn').disabled];
  tap(); await advance(3000); out.firstTap = [posts().length, input.value, state()];
  tap(); tap(); await advance(1800); out.secondTap = posts().slice(1).map(p => [p.text, p.turn]); last().ok({}); await tick();
  // A double tap is one act.
  type('yes'); reply('And z?'); show(); tap(); await advance(1400); tap(); await advance(3000); out.doubleTap = [posts().length, input.value];
  // Return held down is not a second act.
  type(''); await advance(2000); type('yes'); reply('And w?'); show();
  const key = r => input.on.keydown({ key: 'Enter', repeat: r, preventDefault() {} });
  key(false); await advance(1600); key(true); await advance(3000); out.heldReturn = posts().length;
  // Text emptied for a moment, as dictation does, was still begun before.
  type(''); await advance(2000); type('yes'); reply('And v?'); show(); type(''); type('yes.'); tap(); await advance(3000); out.redictated = posts().length;
  // Begun while the conductor worked.
  type(''); await advance(2000); show({ waiting: false }); type('yes'); reply('Now q?'); show(); tap(); await advance(3000); out.early = posts().length;
  // The new reply is further down than he has read.
  type(''); await advance(2000); for (let i = 0; i < 30; i++) reply('line'); show(); CV.scroll.scrollTop = 40; convoScrolled();
  reply('And r?'); show(); type('yes'); out.unseen = [CV.fresh.hidden, state()];
  tap(); await advance(3000); out.unseenTap = [posts().length, CV.stick];
  // A finger that slides off sends nothing.
  type(''); await advance(2000); type('no'); press(); lift(el('div')); await advance(3000); out.slid = [posts().length, input.value];
  // It came while the phone was locked.
  type(''); await advance(2000); type('yes'); document.hidden = true; reply('And s?'); show(); document.hidden = false; show(); tap(); await advance(3000); out.hidden = posts().length;
});
`)
	news := "There is a new reply. Tap Send to go to it."
	again := "Read it, then tap Send."
	wantHarness(t, got, map[string]any{
		"held": []any{"", 0.0, "Sending…"}, "oneAtATime": []any{"next", 0.0},
		"post":  map[string]any{"name": "desk", "episode": "ep10", "turn": "@at-10", "text": "go on", "phone": true},
		"after": []any{"", "", []any{"sent"}},
		"news":  []any{"yes", news, false}, "firstTap": []any{1.0, "yes", again},
		"secondTap": []any{[]any{"yes", "@at-40"}}, "doubleTap": []any{2.0, "yes"},
		"heldReturn": 2.0, "redictated": 2.0, "early": 2.0,
		"unseen": []any{false, news}, "unseenTap": []any{2.0, true}, "hidden": 2.0, "slid": []any{2.0, "no"},
	})
}

// Whatever stops a message on its way puts it back in the box, with why, and
// keeps what was typed since. Nothing is replaced or dismissed at the desk.
func TestTalkRefusedMessage(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
const fresh = async () => { await advance(3000); clearNote('desk'); type(''); await advance(2000); reply('Shall I?'); show(); };
finish(async () => {
  reply('a'); S.sessions = [other, session()]; openTalk(); show();
  // The conductor begins during the two seconds of Undo.
  await fresh(); type('yes'); tap(); show({ waiting: false }); await advance(1800); out.began = [posts().length, input.value, noteText().includes('working')];
  // Another reply does.
  await fresh(); type('yes'); tap(); reply('Rather this?'); show(); await advance(1800); out.replied = [posts().length, input.value, noteText().includes('new reply')];
  tap(); await advance(3000); out.repliedTap = posts().length;
  // Undo.
  await fresh(); type('yes'); tap(); type('and more'); CV.pending.find(p => p.state === 'held').undo(); await advance(3000); out.undone = [posts().length, input.value, noteText()];
  // The lobby says no; he had typed on.
  await fresh(); type('yes'); tap(); await advance(1800); type('wait'); last().no('moved', 'the conductor is still working; nothing was sent'); await tick();
  out.moved = [input.value, noteText(), CV.pending.filter(p => p.state === 'sending').length];
  const at = posts().length; tap(); await advance(1800); out.retry = posts().slice(at).map(p => [p.text, p.turn === '@at-' + turn]); last().ok({}); await tick();
  for (const code of ['draft', 'dialog', 'blocked']) {
    await fresh(); type('yes'); tap(); await advance(1800); last().no(code, 'x'); await tick(); render();
    out[code] = [input.value, offers, noteText().includes('nothing was sent'), shown('talkOpen')];
  }
  // It may have landed: said so, and the words are kept.
  await fresh(); type('yes'); tap(); await advance(1800); last().no('unconfirmed', 'could not confirm'); await tick(); out.unconfirmed = [input.value, noteText(), CV.pending.some(p => p.state === 'unconfirmed')];
  // The phone slept through the two seconds.
  await fresh(); const n = posts().length; type('yes'); tap(); NOW += 60000; await advance(0); out.late = [posts().length - n, input.value];
  // Leaving within them.
  await fresh(); type('yes'); tap(); toasts.length = 0; closeTalk(); await advance(3000); out.left = [posts().length - n, S.drafts.size, TK.kept, toasts.length, input.value];
  openTalk(); show(); out.again = input.value; tap(); await advance(3000); out.againTap = posts().length - n;
  // A second conductor turns up.
  await fresh(); type('yes'); tap(); S.sessions.push({ ...session(), name: 'desk-2' }); await advance(1800); out.two = [posts().length - n, input.value];
});
`)
	wantHarness(t, got, map[string]any{
		"began": []any{0.0, "yes", true}, "replied": []any{0.0, "yes", true}, "repliedTap": 0.0,
		"undone": []any{0.0, "yes\nand more", ""},
		"moved":  []any{"yes\nwait", "the conductor is still working; nothing was sent", 0.0},
		"retry":  []any{[]any{"yes\nwait", true}},
		"draft":  []any{"yes", 0.0, true, true}, "dialog": []any{"yes", 0.0, true, true}, "blocked": []any{"yes", 0.0, true, true},
		"unconfirmed": []any{"yes", "could not confirm", true}, "late": []any{0.0, "yes"},
		"left": []any{0.0, 0.0, "yes", 1.0, ""}, "again": "yes", "againTap": 0.0, "two": []any{0.0, "yes"},
	})
}

// Only the answer to what he sent is read, in order, with reading aloud on.
func TestTalkReadsAloud(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
const ask = async text => { type(text); await sent(); his(text); show({ waiting: false }); };
const spoken = () => said.splice(0).join('|');
finish(async () => {
  reply('Old.'); S.sessions = [other, session()]; openTalk(); show();
  out.offAtFirst = $('talkRead').attrs['aria-checked'];
  await ask('one'); reply('Not aloud.'); show(); out.off = spoken();
  $('talkRead').onclick(); out.on = [$('talkRead').attrs['aria-checked'], kept['ondeck.remote.read-aloud'], spoken()];
  show(); reply('Unprompted.'); show(); out.unprompted = spoken();
  await ask('two'); out.unlock = spoken();
  reply('First part.', { end: false }); show({ waiting: false }); reply('Second.\nThird line.'); show();
  out.speaking = shown('talkStop'); heard(); heard(); heard(); out.order = spoken(); out.silent = [shown('talkStop'), said.length];
  reply('A notice.'); show(); out.notice = spoken();
  // Each stop. Cancelling fires an error, which is not a failure to speak.
  const speak = async () => { await ask('go'); reply('Long.\nLonger.'); show(); spoken(); };
  const cut = () => [spoken(), shown('talkStop'), shown('talkHear')];
  await speak(); $('talkStop').onclick(); out.stop = cut();
  // Stop between two parts is for the whole answer, but not for the play button, or the next.
  await ask('parts'); spoken(); reply('Part one.', { end: false }); show({ waiting: false }); out.part = spoken(); $('talkStop').onclick(); spoken();
  reply('Private part two.', { end: false }); show({ waiting: false }); out.partTwo = [spoken(), shown('talkStop')];
  classed($('main'), 'talk-play').pop().onclick(); out.partPlayed = spoken(); heard();
  reply('Part three.'); show(); out.partThree = spoken();
  await ask('next'); spoken(); reply('Next.'); show(); out.next = spoken(); heard();
  // Stop on another reply while his message waits out its Undo is for its answer too.
  type('later'); tap(); classed($('main'), 'talk-play')[0].onclick(); $('talkStop').onclick(); await advance(1800); last().ok({}); await tick();
  his('later'); reply('Later.'); spoken(); show(); out.later = spoken();
  // A page that was hidden reads on.
  await ask('hide'); reply('H one.', { end: false }); show({ waiting: false }); document.hidden = true; docOn.visibilitychange(); document.hidden = false; spoken();
  reply('H two.'); show(); out.readsOn = spoken(); heard();
  await speak(); type('new'); tap(); out.newSend = cut(); await advance(1800); last().ok({}); await tick();
  his('new'); reply('ok'); show(); $('talkStop').onclick();
  await speak(); document.hidden = true; docOn.visibilitychange(); out.hide = cut(); document.hidden = false;
  await speak(); winOn.pagehide(); out.pagehide = cut();
  await speak(); $('talkRead').onclick(); out.switchOff = cut(); $('talkRead').onclick(); spoken();
  await speak(); closeTalk(); out.leave = spoken(); openTalk(); show(); out.reopened = spoken();
  // The page slept while it came: read once it is looked at.
  await ask('three'); spoken(); document.hidden = true; reply('While away.'); show(); out.asleep = spoken(); document.hidden = false; show(); out.awake = spoken(); heard();
  // The play button works whatever the switch says.
  $('talkRead').onclick(); spoken(); classed($('main'), 'talk-play')[0].onclick(); out.play = spoken(); heard();
});
`)
	wantHarness(t, got, map[string]any{
		"offAtFirst": "false", "off": "", "on": []any{"true", "on", "(quiet)"}, "unprompted": "", "unlock": "(quiet)",
		"speaking": true, "order": "First part.|Second.\n|Third line.", "silent": []any{false, 0.0}, "notice": "",
		"part": "Part one.", "partTwo": []any{"", false}, "partPlayed": "Private part two.", "partThree": "", "next": "Next.", "later": "", "readsOn": "H two.",
		"stop": []any{"(cut)", false, false}, "newSend": []any{"(cut)|(quiet)", false, false}, "hide": []any{"(cut)", false, false},
		"pagehide": []any{"(cut)", false, false}, "switchOff": []any{"(cut)", false, false}, "leave": "(cut)", "reopened": "",
		"asleep": "", "awake": "While away.", "play": "Old.",
	})
}

// Speech that does not start, or breaks off, is offered on a tap, from where
// it stopped; and only a voice on the phone is used.
func TestTalkSpeechFails(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
const ask = async text => { type(text); await sent(); his(text); show({ waiting: false }); said.length = 0; };
const spoken = () => said.splice(0).join('|');
finish(async () => {
  reply('Old.'); S.sessions = [other, session()]; openTalk(); show(); $('talkRead').onclick();
  // Not allowed: iOS drops the call and says nothing.
  mute = true; await ask('one'); reply('Hear me.\nAnd me.'); show(); await advance(2900); const early = shown('talkHear'); await advance(200);
  out.never = [early, shown('talkHear'), shown('talkStop')]; mute = false; spoken();
  $('talkHear').onclick(); heard(); out.tapped = [spoken(), shown('talkHear')];
  speech.cur.onerror({ error: 'synthesis-failed' }); out.broke = shown('talkHear'); spoken(); $('talkHear').onclick(); heard(); out.rest = spoken();
  // A late event of one that was stopped changes nothing.
  await ask('two'); reply('Two.\nTwo b.'); show(); const u = speech.cur; $('talkStop').onclick(); spoken(); u.onend(); out.lateEnd = spoken();
  // Voices that load late.
  voices = []; await ask('three'); reply('Three.'); show(); out.noneYet = spoken(); voices = [{ lang: 'en-GB', localService: true }]; speech.onvoiceschanged(); out.loaded = spoken(); heard(); spoken();
  // None on the phone.
  voices = [{ lang: 'en-US', localService: false, default: true }]; await ask('four'); reply('Four.'); show(); await advance(4000);
  out.remote = [spoken(), shown('talkHear'), $('talkWhy').textContent.includes('no voice'), shown('talkWhy')];
  voices = []; await ask('five'); reply('Five.'); show(); await advance(4000); out.noVoices = [spoken(), $('talkWhy').textContent.includes('no voice')];
  window.speechSynthesis = undefined; await ask('six'); reply('Six.'); show(); out.noSpeech = [spoken(), $('talkWhy').textContent !== ''];
});
`)
	wantHarness(t, got, map[string]any{
		"never": []any{false, true, false}, "tapped": []any{"Hear me.\n|And me.", false},
		"broke": true, "rest": "And me.", "lateEnd": "", "noneYet": "", "loaded": "Three.",
		"remote": []any{"", false, true, true}, "noVoices": []any{"", true}, "noSpeech": []any{"", true},
	})
}

// #conductor opens the screen, beside #new and #token=, which work as before.
func TestTalkAddress(t *testing.T) {
	page := string(webRemoteHTML)
	got := runPageHarness(t, `
const load = hash => {
  const location = { hash, pathname: '/remote', search: '' }, kept = {}, urls = [];
  const history = { replaceState: (a, b, u) => urls.push(u) }, store = { get: () => null, set: (k, v) => { kept[k] = v; return true; } };
`+pageSlice(t, page, "const TOKEN_KEY =", "let token =")+`
  return [hashToken, wantNewSheet, wantTalk, urls];
};
const out = {};
for (const h of ['', '#token=abc', '#new', '#conductor', '#token=abc&conductor', '#new&token=abc', '#conductors', '#token=conductor']) out[h] = load(h);
console.log(JSON.stringify(out));
`)
	strip := []any{"/remote"}
	wantHarness(t, got, map[string]any{
		"": []any{"", false, false, []any{}}, "#token=abc": []any{"abc", false, false, strip}, "#new": []any{"", true, false, strip},
		"#conductor": []any{"", false, true, []any{}}, "#token=abc&conductor": []any{"abc", false, true, strip},
		"#new&token=abc": []any{"abc", true, false, strip}, "#conductors": []any{"", false, false, []any{}},
		"#token=conductor": []any{"conductor", false, false, strip},
	})
	for _, want := range []string{`id="talkBtn" aria-label="Talk to the conductor"`, `id="talkState" role="status"`, `id="talkRead" role="switch"`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}

// Conducting holds still while the screen is open, and goes on once it is closed.
func TestTalkHoldsConducting(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
finish(async () => {
  const wait = { ...other, since_unix: 5 }, now = () => [S.talk, S.current];
  S.conduct = true; S.queue = ['voice']; S.sessions = [wait, session()];
  openTalk(); poll([wait, session()]); poll([wait, session()]); out.open = now();
  poll([wait]); poll([wait]); out.none = now();
  poll([wait, session()]); closeTalk(); poll([wait, session()]); out.closed = now();
});
`)
	wantHarness(t, got, map[string]any{"open": []any{true, "desk"}, "none": []any{true, nil}, "closed": []any{false, "voice"}})
}

// Text left on the screen of a conductor that has ended is for the next one.
func TestTalkKeepsTextForTheNextConductor(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
const lost = () => toasts.filter(m => m.includes('unsent draft')).length;
const next = { ...session(), name: 'desk-2' };
finish(async () => {
  reply('Shall I?');
  // From the queue, and from another session.
  for (const from of [LOBBY, 'voice']) {
    poll([other, session()]); goView(from); openTalk(); show(); type('yes, but later');
    poll([other]); closeTalk(); const key = from === LOBBY ? 'Queue' : '';
    out['left' + key] = [S.current, input.value];
    poll([other]); poll([other]); poll([other, next]);
    out['elsewhere' + key] = [S.current, input.value, lost()];
    openTalk(); out['back' + key] = [S.current, input.value, TK.mine === ''];
    type(''); closeTalk(); goView(LOBBY);
  }
  // It ends after he has left.
  poll([other, session()]); openTalk(); show(); type('hm'); closeTalk(); poll([other]); poll([other, next]); openTalk(); out.after = [input.value, lost()];
  // The screen is open, on none, when the next one comes; and a draft of another session's still goes with it.
  type(''); closeTalk(); poll([other, session()]); openTalk(); show(); type('wait'); poll([other]); closeTalk(); poll([other]); openTalk(); poll([other, next]); out.comes = [S.current, input.value, TK.mine === ''];
  // Refused after he had left and it had ended, with the next one already listed.
  type(''); closeTalk(); poll([other, session()]); openTalk(); show(); type('late'); tap(); await advance(1800);
  poll([other]); closeTalk(); poll([other, next]); openTalk(); closeTalk(); last().no('gone', 'gone'); await tick(); poll([other, next]);
  openTalk(); out.refused = [input.value, lost(), TK.mine === '']; type(''); closeTalk();
  S.drafts.set('voice', 'mine'); poll([next]); out.others = [S.drafts.has('voice'), lost()];
});
`)
	back := []any{"desk-2", "yes, but later", true}
	wantHarness(t, got, map[string]any{
		"leftQueue": []any{nil, ""}, "elsewhereQueue": []any{nil, "", 0.0}, "backQueue": back,
		"left": []any{"voice", ""}, "elsewhere": []any{"voice", "", 0.0}, "back": back,
		"after": []any{"hm", 0.0}, "comes": []any{"desk-2", "wait", true}, "others": []any{false, 1.0}, "refused": []any{"late", 0.0, true},
	})
}

// The screen has nowhere to show an image, so it takes none.
func TestTalkTakesNoImages(t *testing.T) {
	page := string(webRemoteHTML)
	got := runPageHarness(t, talkSource(t)+"const IMAGE_TYPES = ['image/png'], IMAGE_BYTES = 10, IMAGE_MAX = 5; let up = 0; const startImage = () => ({ n: ++up });\n"+
		jsFunction(t, page, "noImages")+"\n"+jsFunction(t, page, "addImages")+`
finish(async () => {
  reply('a'); S.sessions = [other, session()]; openTalk(); show({ pane: true });
  addImages([{ type: 'image/png', size: 1 }]); out.talk = [up, noteText().includes('Images can’t be sent from here')];
  closeTalk(); goView('desk'); addImages([{ type: 'image/png', size: 1 }]); out.own = up;
});
`)
	wantHarness(t, got, map[string]any{"talk": []any{0.0, true}, "own": 1.0})
}

// micHarness is a phone's microphone: getUserMedia waits for an answer, every
// track and audio context is counted, and sound comes when mic.sound says so.
// The button is 300 by 50 at 10, 700.
const micHarness = `
const mic = { asks: [], tracks: [], ctxs: [], rate: 48000, broken: null, nodes: [] };
const live = () => mic.tracks.filter(t => t.readyState === 'live').length, open = () => mic.ctxs.filter(c => c.state !== 'closed').length;
window.isSecureContext = true;
navigator.mediaDevices = { getUserMedia: want => new Promise((ok, no) => mic.asks.push({ want, no: name => no(Object.assign(new Error('x'), { name })),
  ok: () => { const t = { readyState: 'live', stop() { this.readyState = 'ended'; } }; mic.tracks.push(t); ok({ getTracks: () => [t] }); } })) };
class AudioContext {
  constructor() { this.sampleRate = mic.rate; this.state = 'suspended'; this.destination = {}; mic.ctxs.push(this); this.audioWorklet = { addModule: async url => { this.url = url; if (mic.broken) throw mic.broken; } }; }
  async resume() { if (this.state === 'closed') throw new Error('closed'); this.state = 'running'; }
  async close() { this.state = 'closed'; }
  createMediaStreamSource() { return { connect() {}, disconnect() {} }; }
}
class AudioWorkletNode { constructor(ctx, name, o) { this.port = {}; mic.nodes.push(this); } connect() {} disconnect() {} }
window.AudioContext = AudioContext; window.AudioWorkletNode = AudioWorkletNode;
mic.sound = (ms, v) => { const n = mic.nodes[mic.nodes.length - 1]; if (n.port.onmessage) n.port.onmessage({ data: new Float32Array(mic.rate * ms / 1000).fill(v === undefined ? 0.1 : v) }); };
const hb = $('holdBtn');
hb.getBoundingClientRect = () => ({ left: 10, top: 700, right: 310, bottom: 750 });
S.hear = { ok: true };
const at = (x, y, id) => ({ preventDefault() {}, touches: [1], changedTouches: [{ identifier: id || 1, clientX: x, clientY: y }] });
const down = id => hb.on.touchstart(at(100, 720, id)), up = (x, y, id) => hb.on.touchend(at(x || 100, y || 720, id)), move = (x, y) => hb.on.touchmove(at(x, y));
const settle = async () => { for (let i = 0; i < 6; i++) await tick(); };
const talks = () => calls.filter(c => c.path === '/api/remote/talk'), warms = () => calls.filter(c => c.path === '/api/remote/talk/warm');
const why = () => $('holdWhy').textContent, label = () => $('holdText').textContent;
// speak holds for a second, with sound, and lets go.
const listen = async () => { down(); await settle(); mic.asks[mic.asks.length - 1].ok(); await settle(); mic.sound(500); await advance(1000); };
const speak = async () => { await listen(); up(); await advance(100); await settle(); };
const words = async t => { talks()[talks().length - 1].ok({ text: t }); await settle(); };
const begin = async first => { reply('Alpha is done.'); S.sessions = [other, session()]; openTalk(); show(); await settle(); HD.allowed = !first; };
const clear = async () => { await advance(3000); clearNote('desk'); type(''); await advance(2000); HD.why = ''; };
`

// Hold, speak, let go: the sound goes to the lobby and nowhere else, its words
// are shown for two seconds and go to the conductor. The microphone is on only
// in between.
func TestHoldToTalk(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
finish(async () => {
  await begin();
  out.warmed = [warms().length, hb.disabled, label(), why()];
  show(); show(); out.warmOnce = warms().length;
  down(); await settle(); out.asking = [HD.state, label(), warms().length, JSON.stringify(mic.asks[0].want.video)];
  const a = mic.asks[0].want.audio; out.want = [a.channelCount, a.echoCancellation];
  mic.asks[0].ok(); await settle(); out.granted = [HD.state, label(), live(), mic.ctxs[0].url];
  mic.sound(500); out.listening = [HD.state, label(), live()];
  await advance(1000); up(); out.released = [HD.state, live()];
  await advance(100); await settle(); out.posted = [talks().length, talks()[0].body instanceof Int16Array, talks()[0].body.length, open(), label()];
  const sound = talks()[0].body; out.heard = sound[4000] > 3000;
  await words('What is waiting?'); out.emptied = sound.every(x => x === 0);
  out.shown = [HD.state, posts().length, input.value, CV.pending.filter(p => p.state === 'held').map(p => p.text)];
  await advance(1800); out.post = posts()[0]; last().ok({ ok: true }); await tick();
  // Undo puts the words in the box.
  await clear(); reply('Next.'); show(); await speak(); await words('tell alpha to stop now'); CV.pending.find(p => p.state === 'held').undo(); await advance(3000);
  out.undone = [posts().length, input.value]; type('');
  // What was captured before he let go is still on its way for a moment.
  await clear(); await listen(); up(); mic.sound(250); await advance(100); await settle(); out.tail = [talks()[2].body.length, live()]; mic.sound(250); await words('who is next');
});
`)
	wantHarness(t, got, map[string]any{
		"warmed": []any{1.0, false, "Hold to talk", ""}, "warmOnce": 1.0,
		"asking": []any{"asking", "Starting the microphone…", 2.0, "false"}, "want": []any{1.0, true},
		"granted":   []any{"asking", "Starting the microphone…", 1.0, "/remote/talk-worklet.js"},
		"listening": []any{"listening", "Listening. Let go to send", 1.0}, "released": []any{"sending", 0.0},
		"posted": []any{1.0, true, 8000.0, 0.0, "Turning it into words…"}, "heard": true, "emptied": true,
		"shown":  []any{"idle", 0.0, "", []any{"What is waiting?"}},
		"post":   map[string]any{"name": "desk", "episode": "ep10", "turn": "@at-10", "text": "What is waiting?", "phone": true},
		"undone": []any{1.0, "tell alpha to stop now"}, "tail": []any{12000.0, 0.0},
	})
}

// Every way out turns the microphone off at once, and no sound is sent but
// after a release or the longest hold.
func TestHoldTurnsTheMicrophoneOff(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const ends = {
  slide: () => move(100, 600), cancel: () => hb.on.touchcancel(at(100, 720)), hide: () => { document.hidden = true; docOn.visibilitychange(); document.hidden = false; },
  pagehide: () => winOn.pagehide(), blur: () => winOn.blur(), leave: () => closeTalk(), gone: () => talkGone(false), two: () => { S.sessions = [other, session(), { ...session(), name: 'desk-2' }]; talkTick(); },
  renamed: () => { S.sessions = [other, { ...session(), name: 'desk-2' }]; talkTick(); },
  ended: () => { const t = mic.tracks[mic.tracks.length - 1]; t.readyState = 'ended'; t.onended(); }, muted: () => mic.tracks[mic.tracks.length - 1].onmute(),
  interrupted: () => { const c = mic.ctxs[mic.ctxs.length - 1]; c.state = 'interrupted'; c.onstatechange(); },
  noToken: () => { inside = false; return advance(300); }, noBox: () => { $('composer').classList.add('hidden'); return advance(300); },
};
finish(async () => {
  await begin();
  for (const [name, end] of Object.entries(ends)) {
    await listen(); const on = [HD.state, live()];
    await end(); out[name] = [...on, HD.state, live(), open()];
    up(); inside = true; await advance(3000); if (!S.talk) openTalk(); show(); await settle();
  }
  out.nothing = [talks().length, posts().length];
  // The same while it is asked for: a late yes turns nothing on.
  for (const [name, end] of Object.entries({ ...ends, lift: () => up() })) {
    if (['ended', 'muted', 'interrupted'].includes(name)) continue;
    down(); await settle(); await advance(500); await end(); const was = HD.state; mic.asks[mic.asks.length - 1].ok(); await settle(); out['late ' + name] = [was, HD.state, live(), open()];
    up(); inside = true; await advance(3000); if (!S.talk) openTalk(); show(); await settle();
  }
  out.stillNothing = [talks().length, posts().length];
  // A hand that shakes is not a slide, and another finger is not his.
  await listen(); move(315, 760); out.shake = HD.state; hb.on.touchend(at(100, 720, 9)); out.other = HD.state;
  up(500, 100); out.liftedOff = [HD.state, live(), talks().length];
  // A quick tap, with and without the microphone there.
  await clear(); down(); await settle(); await advance(200); up(); mic.asks[mic.asks.length - 1].ok(); await settle(); out.tap = [HD.state, live(), why()];
  await clear(); down(); await settle(); mic.asks[mic.asks.length - 1].ok(); await settle(); mic.sound(100); await advance(100); up(); await settle(); out.quick = [HD.state, live(), why(), talks().length];
  // Sixty seconds of sound, then the lobby gets it as it is.
  await clear(); await listen(); await advance(58700); out.near = HD.state; for (let i = 0; i < 130; i++) mic.sound(500); await advance(700); await settle();
  out.limit = [HD.state, live(), talks().length, talks()[0].body.length]; up(); await words('What is waiting?'); await advance(4000); out.afterLimit = [HD.state, posts().length, input.value, noteText()];
  // A tap sends them. The next press is as any other.
  tap(); await advance(1800); out.limitTap = posts().map(p => p.text); last().ok({}); await tick();
  his('What is waiting?'); reply('Nothing.'); await clear(); show(); await speak(); await words('What is waiting?'); await advance(4000); out.nextPress = posts().length;
  // Another reason not to send them does not hide that the time ran out.
  const long = async () => { last().ok({}); await tick(); his('x'); reply('Nothing.'); await clear(); show(); await listen(); await advance(59000); await advance(100); await settle(); };
  await long(); document.hidden = true; await words('What is waiting?'); document.hidden = false; out.limitHidden = noteText();
  await long(); closeTalk(); await words('What is waiting?'); out.limitLeft = toasts[toasts.length - 1]; openTalk(); show(); await settle();
  // A page that was held up sees him let go before its own timer has run.
  await clear(); await listen(); NOW += 60000; up(); await advance(100); await settle(); const n = posts().length; await words('What is waiting?'); await advance(4000); out.lateTimer = [posts().length - n, input.value, noteText()];
});
`)
	off := []any{"listening", 1.0, "idle", 0.0, 0.0}
	want := map[string]any{
		"nothing": []any{0.0, 0.0}, "stillNothing": []any{0.0, 0.0}, "shake": "listening", "other": "listening", "liftedOff": []any{"idle", 0.0, 0.0},
		"tap": []any{"idle", 0.0, "Hold to talk: keep your finger on the button while you speak."}, "quick": []any{"idle", 0.0, "Hold to talk: keep your finger on the button while you speak.", 0.0},
		"near": "listening", "limit": []any{"sending", 0.0, 1.0, 960000.0}, "afterLimit": []any{"idle", 0.0, "What is waiting?", "The 60 seconds ran out. Check the words, then tap Send."},
		"limitTap": []any{"What is waiting?"}, "nextPress": 2.0,
		"limitHidden": "Not sent. The 60 seconds ran out. The page was hidden.", "limitLeft": "The 60 seconds ran out. What you said was not sent. Your message is kept on the conductor screen.",
		"lateTimer": []any{0.0, "What is waiting?", "The 60 seconds ran out. Check the words, then tap Send."},
	}
	for _, name := range []string{"slide", "cancel", "hide", "pagehide", "blur", "leave", "gone", "two", "renamed", "ended", "muted", "interrupted", "noToken", "noBox"} {
		want[name] = off
	}
	for _, name := range []string{"slide", "cancel", "hide", "pagehide", "blur", "leave", "gone", "two", "renamed", "noToken", "noBox", "lift"} {
		want["late "+name] = []any{"idle", "idle", 0.0, 0.0}
	}
	wantHarness(t, got, want)
}

// Words that can't go now, that could be a yes, or that join a draft wait in
// the box for a tap on Send.
func TestHoldWordsThatWait(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const box = () => [posts().length, input.value, noteText()];
finish(async () => {
  await begin();
  await speak(); await words('Yeah.'); await advance(4000); out.yes = [...box(), NOTE.err];
  tap(); await advance(1800); out.yesTap = posts().map(p => [p.text, p.turn]); last().ok({}); await tick();
  // A read-back came while he spoke: his words answer the one before it.
  await clear(); await listen(); reply('Rather delete y?'); show(); up(); await advance(100); await settle(); await words('no, the other'); await advance(4000); out.news = [...box(), state()];
  tap(); await advance(3000); out.newsTap = posts().length; tap(); await advance(1800); out.newsTwo = posts().slice(1).map(p => p.text); last().ok({}); await tick();
  // It came between the release and the words.
  await clear(); await speak(); reply('Or z?'); show(); await words('neither'); await advance(4000); out.after = box();
  // The conductor began working.
  await clear(); show(); await speak(); show({ waiting: false }); await words('stop alpha'); await advance(4000); out.working = box(); show();
  // Said while it was working, before the read-back he has not heard.
  await clear(); show({ waiting: false }); await speak(); reply('Shall I run it?'); show(); await words('yes'); await advance(4000); out.early = box(); tap(); await advance(3000); out.earlyTap = posts().length;
  // A draft: added to it.
  await clear(); show(); type('tell alpha'); await speak(); await words('to stop'); await advance(4000); out.draft = box();
  // His last message is not out yet.
  await clear(); show(); type('first'); tap(); await speak(); await words('second'); out.second = [input.value, noteText()];
  await clear(); last().ok({}); await tick(); await clear();
  // The page was hidden when they came.
  show(); await speak(); document.hidden = true; await words('hidden words'); document.hidden = false; await advance(4000); out.hidden = [input.value, noteText()];
  // He had left, or the conductor had ended: they are kept.
  await clear(); show(); await speak(); closeTalk(); await words('left words'); out.left = [S.talk, TK.kept, S.drafts.size, input.value]; openTalk(); show(); out.back = input.value;
  await clear(); await speak(); poll([other]); await words('for the next'); closeTalk(); poll([other, { ...session(), name: 'desk-2' }]); openTalk(); out.next = [S.current, input.value];
});
`)
	wantHarness(t, got, map[string]any{
		"yes": []any{0.0, "Yeah.", "Check the words, then tap Send.", false}, "yesTap": []any{[]any{"Yeah.", "@at-10"}},
		"news":    []any{1.0, "no, the other", "Not sent. There is a new reply.", "There is a new reply. Tap Send to go to it."},
		"newsTap": 1.0, "newsTwo": []any{"no, the other"}, "after": []any{2.0, "neither", "Not sent. There is a new reply."},
		"working": []any{2.0, "stop alpha", "Not sent. The conductor is working."},
		"early":   []any{2.0, "yes", "Not sent. There is a new reply."}, "earlyTap": 2.0,
		"draft":  []any{2.0, "tell alpha to stop", "Added to your text. Check the words, then tap Send."},
		"second": []any{"second", "Not sent. Your last message is still on its way."},
		"hidden": []any{"hidden words", "Not sent. The page was hidden."},
		"left":   []any{false, "left words", 0.0, ""}, "back": "left words", "next": []any{"desk-2", "for the next"},
	})
}

// Where it can't work the button stays, off, with why beside it. What fails
// says so, keeps no sound, and can be tried again.
func TestHoldCannot(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const look = () => { show(); return [hb.disabled, why()]; };
finish(async () => {
  window.isSecureContext = false; await begin(); out.http = [hb.disabled, why().includes('HTTPS'), warms().length]; window.isSecureContext = true;
  const md = navigator.mediaDevices; navigator.mediaDevices = undefined; out.none = look(); navigator.mediaDevices = md;
  S.hear = { ok: false, why: 'earshot was not found' }; out.lobby = look(); down(); await settle(); out.offPress = mic.asks.length;
  S.hear = null; out.old = look()[0]; S.hear = { ok: true }; out.fine = look();
  // Only the lobby's start says that the models are missing. He can still try.
  await settle(); warms()[0].no('earshot', 'run earshot models once'); await settle(); out.models = look();
  await speak(); out.tried = talks().length; await words('stop'); out.cleared = why();
  await clear(); warms()[1].no('earshot', 'an old answer'); await settle(); out.stale = why();
  for (const [code, msg] of [['silence', 'no words were heard'], ['earshot', 'stopped'], ['cloudflare', 'not through Cloudflare']]) {
    await clear(); await speak(); const sound = talks()[talks().length - 1].body; talks()[talks().length - 1].no(code, msg); await settle(); out[code] = [HD.state, why(), input.value, hb.disabled, sound.every(x => x === 0)];
  }
  await clear(); await speak(); talks()[talks().length - 1].no('unconfirmed', 'Couldn’t confirm that reached the session'); await settle(); out.lost = why();
  await clear(); down(); await settle(); mic.asks[mic.asks.length - 1].ok(); await settle(); await advance(900); mic.sound(100); await advance(100); up(); await advance(100); await settle(); out.short = [HD.state, why()];
  await clear(); down(); await settle(); await advance(900); up(); out.noSound = [HD.state, why()];
  await clear(); mic.broken = Object.assign(new Error('x'), { name: 'AbortError' }); down(); await settle(); mic.asks[mic.asks.length - 1].ok(); await settle(); out.worklet = [HD.state, live(), open(), why(), hb.disabled]; mic.broken = null; up();
  await clear(); down(); await settle(); mic.asks[mic.asks.length - 1].no('NotFoundError'); await settle(); out.noMic = [HD.state, why(), hb.disabled]; up();
  await clear(); down(); await settle(); mic.asks[mic.asks.length - 1].no('NotAllowedError'); await settle(); up(); out.denied = [HD.state, why(), hb.disabled];
  // He may have allowed it in Settings.
  docOn.visibilitychange(); out.returned = look();
  // Let go to answer the phone's question.
  await clear(); down(); await settle(); hb.on.touchcancel(at(100, 720)); mic.asks[mic.asks.length - 1].ok(); await settle(); out.allowed = [HD.state, live(), why()];
});
`)
	wantHarness(t, got, map[string]any{
		"http": []any{true, true, 0.0}, "none": []any{true, "This browser gives the page no microphone."}, "lobby": []any{true, "earshot was not found"}, "offPress": 0.0,
		"old": true, "fine": []any{false, ""}, "models": []any{false, "run earshot models once"}, "tried": 1.0, "cleared": "", "stale": "",
		"silence": []any{"idle", "no words were heard", "", false, true}, "earshot": []any{"idle", "stopped", "", false, true}, "cloudflare": []any{"idle", "not through Cloudflare", "", false, true},
		"lost":    "The sound did not reach your computer. Hold the button and say it again.",
		"short":   []any{"idle", "That was too short. Speak once it says Listening."},
		"noSound": []any{"idle", "The microphone was not on yet. Speak once it says Listening."},
		"worklet": []any{"idle", 0.0, 0.0, "The microphone could not be started. Hold the button to try again.", false},
		"noMic":   []any{"idle", "This device has no microphone.", false},
		"denied":  []any{"idle", "The microphone is not allowed for this page. Allow it in the browser’s settings, then reload.", true}, "returned": []any{false, ""},
		"allowed": []any{"idle", 0.0, "The microphone is allowed now. Hold to talk."},
	})
}

// Speech stops at the press, stays off while the microphone is on, and is
// unlocked as he lets go, before the words are back.
func TestHoldAndSpeech(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const spoken = () => said.splice(0).join('|');
finish(async () => {
  await begin(); $('talkRead').onclick(); spoken();
  type('go'); await sent(); his('go'); spoken(); reply('Part one.', { end: false }); show({ waiting: false }); out.speaking = spoken();
  down(); out.press = [spoken(), shown('talkStop')]; await settle(); mic.asks[0].ok(); await settle(); mic.sound(500);
  reply('Part two.', { end: false }); show({ waiting: false }); reply('Part three.'); show(); $('talkRead').onclick(); $('talkRead').onclick();
  reply('Part four.'); classed($('main'), 'talk-play')[0].onclick(); await advance(4000); out.whileOn = [spoken(), live(), shown('talkHear')];
  up(); out.lift = [spoken(), live()];
  await advance(100); await settle(); talks()[0].no('silence', 'x'); await settle(); out.readsOn = spoken();
  // Not unlocked for nothing, with reading aloud off.
  $('talkRead').onclick(); spoken(); await speak(); out.off = spoken();
});
`)
	wantHarness(t, got, map[string]any{
		"speaking": "Part one.", "press": []any{"(cut)", false}, "whileOn": []any{"", 1.0, false}, "lift": []any{"(quiet)", 0.0},
		"readsOn": "Alpha is done.", "off": "",
	})
}

// A mouse and a keyboard hold it too, and a click that is no press, as a
// screen reader's is, says how.
func TestHoldByMouseAndKeyboard(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
let stopped = 0; const key = (k, o) => ({ key: k, preventDefault() { stopped++; }, ...o });
const go = async () => { await settle(); mic.asks[mic.asks.length - 1].ok(); await settle(); mic.sound(500); await advance(1000); };
finish(async () => {
  await begin();
  for (const k of [' ', 'Enter']) {
    hb.on.keydown(key(k)); hb.on.keydown(key(k, { repeat: true })); await go(); const on = HD.state; hb.on.keyup(key(k)); out['key' + k] = [on, HD.state, live(), mic.asks.length]; await advance(100); await settle(); await words('x'); await clear();
  }
  out.stopped = stopped;
  hb.on.keydown(key('Tab')); hb.on.keydown(key('Enter', { repeat: true })); out.notPressed = HD.state;
  hb.on.keydown(key(' ')); await go(); hb.on.keydown(key('Escape')); out.escape = [HD.state, live()];
  hb.on.keydown(key(' ')); await go(); hb.on.blur(); out.blur = [HD.state, live()];
  await clear(); const n = talks().length;
  hb.on.mousedown({ button: 0, preventDefault() {} }); await go(); winOn.mousemove({ clientX: 100, clientY: 720 }); winOn.mouseup({ clientX: 100, clientY: 720 }); out.mouse = HD.state; await advance(100); await settle(); out.mousePost = talks().length - n; hb.onclick({ detail: 1 }); out.noHint = why(); await words('x'); await clear();
  hb.on.mousedown({ button: 0, preventDefault() {} }); await go(); winOn.mousemove({ clientX: 100, clientY: 400 }); out.mouseOff = [HD.state, live()]; winOn.mouseup({ clientX: 100, clientY: 400 });
  hb.on.mousedown({ button: 2, preventDefault() {} }); out.rightButton = HD.state;
  await clear(); hb.onclick({ detail: 0 }); out.hint = [HD.state, why()];
});
`)
	wantHarness(t, got, map[string]any{
		"key ": []any{"listening", "sending", 0.0, 1.0}, "keyEnter": []any{"listening", "sending", 0.0, 2.0}, "stopped": 6.0,
		"notPressed": "idle", "escape": []any{"idle", 0.0}, "blur": []any{"idle", 0.0}, "mouse": "sending", "mousePost": 1.0, "noHint": "", "mouseOff": []any{"idle", 0.0},
		"rightButton": "idle", "hint": []any{"idle", "Hold to talk: keep the button pressed while you speak. With VoiceOver, double-tap and keep your finger down."},
	})
}

// Sound goes to the lobby as raw bytes in the body: not as a Blob, which a
// browser may put on disk, and with no trace in the address or the console.
func TestHoldSendsOnlyBytes(t *testing.T) {
	page := string(webRemoteHTML)
	got := runPageHarness(t, `
let token = 'tok', seen = null; const logs = [], API_TIMEOUT_MS = 10, POST_TIMEOUT_MS = 10, SIGNED_OUT_MSG = '';
class ApiError extends Error { constructor(s, code, m) { super(m); this.code = code; } }
console.error = (...a) => logs.push(a.join(' '));
const fetch = async (path, o) => { seen = { path, o }; if (path.includes('fail')) throw new Error('net'); return { ok: true, json: async () => ({ text: 'hi' }) }; };
`+jsFunction(t, page, "api")+`
(async () => {
  const pcm = Int16Array.of(1, 2, 12345), got = await api('/api/remote/talk', pcm);
  const out = { got: got.text, path: seen.path, same: seen.o.body === pcm, type: seen.o.headers['Content-Type'], auth: seen.o.headers.Authorization, method: seen.o.method };
  await api('/api/remote/fail', pcm).catch(e => { out.code = e.code; }); out.quiet = !logs.join().includes('12345');
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{"got": "hi", "path": "/api/remote/talk", "same": true, "type": "audio/l16", "auth": "Bearer tok", "method": "POST", "code": "unconfirmed", "quiet": true})
	for _, want := range []string{`id="holdBtn" aria-label="Hold to talk" aria-describedby="holdWhy holdHow"`, `id="holdWhy" role="status"`, "S.hear = q.talk"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	hold := pageSlice(t, page, "// ---- the talk button ----", "// ---- drawing ----")
	for _, banned := range []string{"store.", "localStorage", "indexedDB", "Blob", "console.", "MediaRecorder"} {
		if strings.Contains(hold, banned) {
			t.Errorf("hold to talk uses %s", banned)
		}
	}
}

// Text of another session, left in the box when that one ended, is not the
// conductor's: opening and closing the screen leaves it where it was.
func TestTalkLeavesOtherText(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
const next = { ...session(), name: 'desk-2' };
finish(async () => {
  reply('a'); poll([other, session()]); openTalk(); show(); closeTalk(); goView(LOBBY);
  poll([other]); input.value = 'for voice only'; openTalk(); render(); closeTalk(); out.closed = [input.value, S.drafts.size, TK.kept];
  poll([other]); out.polled = [input.value, S.drafts.size, TK.kept];
  // His own, when a second conductor hides the box.
  input.value = ''; poll([other, session()]); openTalk(); show(); type('mine'); poll([other, session(), next]); closeTalk(); out.mine = [input.value, S.drafts.size, TK.kept]; TK.kept = '';
  // What was kept waits for the screen, not for the conductor's ordinary view.
  S.drafts.clear(); poll([other, session()]); openTalk(); show(); type('kept'); poll([other]); closeTalk(); poll([other, next]);
  goView('desk-2'); type('typing here'); poll([other, next]); poll([other, next]); out.ordinary = [input.value, TK.kept];
  openTalk(); out.opened = [input.value, TK.kept, TK.mine === '', S.drafts.get('desk-2')];
});
`)
	wantHarness(t, got, map[string]any{
		"closed": []any{"for voice only", 0.0, ""}, "polled": []any{"for voice only", 0.0, ""}, "mine": []any{"", 0.0, "mine"},
		"ordinary": []any{"typing here", "kept"}, "opened": []any{"kept", "", true, "typing here"},
	})
}

// The conductor's ordinary view sends without looking at the place, so nothing
// of this screen may get into its box, nor its own text into this one's.
func TestTalkTextStaysOnItsScreen(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const told = () => toasts.filter(m => m.includes('kept on the conductor screen') || m.includes('kept on its screen')).length;
// own is what the ordinary view has, and what the screen gives back after it.
const own = () => { const l = [S.current, S.talk, input.value, S.drafts.size]; openTalk(); show(); l.push(input.value, TK.mine === '', TK.kept); type(''); TK.kept = ''; toasts.length = 0; return l; };
const opens = () => { goView(LOBBY); S.sessions = [other, session()]; openTalk(); show(); };
finish(async () => {
  await begin(); toasts.length = 0;
  type('yes'); $('talkOpen').onclick(); out.told = told(); out.open = own();
  type('yes'); goView('desk'); out.view = own();
  type('yes'); WIDE.matches = true; talkTick(); WIDE.matches = false; out.wide = own();
  // A session he started opens by itself.
  S.awaitNew = { name: 'voice', draft: 'yes', until: NOW + 9000 }; type('yes'); awaitNewTick(); out.started = [S.current, input.value, S.drafts.size, TK.kept]; goView('desk'); out.startedOwn = own();
  // Renamed under the screen: the text answers nothing the new name shows.
  type('yes'); poll([other, { ...session(), name: 'desk-2' }]); out.renamed = [S.current, input.value, TK.mine === '']; goView('desk-2'); out.renamedOwn = [input.value, S.drafts.size, TK.kept]; TK.kept = ''; opens();
  // Within the two seconds, and refused after he left.
  await clear(); show(); type('yes'); tap(); goView('desk'); await advance(3000); out.undone = own();
  await clear(); show(); type('yes'); tap(); await advance(1800); goView('desk'); last().no('moved', 'the conductor moved on'); await tick(); out.note = noteText(); out.refused = own();
  // Said, and turned into words after he left.
  await clear(); show(); await speak(); goView('desk'); await words('Yeah.'); out.said = own();
  // What the line said of the text goes with it.
  await clear(); show(); await speak(); await words('Yeah.'); out.line = [noteText()]; goView('desk'); out.line.push(noteText()); out.lineOwn = own();
  // Refused with something new in the box, then left: once each, in order.
  await clear(); show(); type('one'); tap(); await advance(1800); type('two'); goView('desk'); last().no('moved', 'x'); await tick(); openTalk(); show(); goView('desk'); openTalk(); goView(LOBBY); openTalk(); show(); out.both = [input.value.split('\n').sort().join(), TK.kept, S.drafts.size];
  // What he writes in the ordinary view stays there, on the way in and back, also when it is refused after he left.
  await clear(); goView('desk'); type('side'); openTalk(); show(); out.side = [input.value, S.drafts.get('desk')]; type('yes'); goView('desk'); out.sideOwn = input.value; openTalk(); show(); out.sideBack = [input.value, S.drafts.get('desk')];
  giveBack('desk', 'late side', []); out.late = [input.value, S.drafts.get('desk')]; goView('desk'); out.lateOwn = [input.value, S.drafts.size];
});
`)
	own := []any{"desk", false, "", 0.0, "yes", true, ""}
	wantHarness(t, got, map[string]any{
		"told": 1.0, "open": own, "view": own, "wide": own, "started": []any{"voice", "", 0.0, "yes"}, "startedOwn": own,
		"renamed": []any{"desk-2", "yes", true}, "renamedOwn": []any{"", 0.0, "yes"},
		"undone": own, "note": "the conductor moved on. Your message is kept on the conductor screen.", "refused": own, "said": []any{"desk", false, "", 0.0, "Yeah.", true, ""},
		"line": []any{"Check the words, then tap Send.", ""}, "lineOwn": []any{"desk", false, "", 0.0, "Yeah.", true, ""},
		"both": []any{"one,two", "", 0.0}, "side": []any{"", "side"}, "sideOwn": "side", "sideBack": []any{"yes", "side"},
		"late": []any{"yes", "late side\nside"}, "lateOwn": []any{"late side\nside", 0.0},
	})
}

// Only the last toast is seen, so one that says where text went must be it, or
// the text must be somewhere he finds it.
func TestTalkSaysWhereTextWent(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
const seen = () => toasts[toasts.length - 1] || '';
finish(async () => {
  reply('a');
  // The conductor ends with a draft in its ordinary view, seen by the queue first, or by the detail.
  for (const by of ['queue', 'detail']) {
    poll([other, session()]); goView('desk'); type('side'); openTalk(); show(); out[by + 'In'] = [input.value, S.drafts.get('desk')];
    if (by === 'detail') talkGone(false);
    poll([other]); out[by] = [seen(), S.drafts.size, input.value];
    goView('voice'); out[by + 'Next'] = [input.value, S.loose]; type(''); goView(LOBBY);
  }
  // An answer half written in its ordinary view goes the same way.
  poll([other, session()]); goView('desk'); OTHERS.set('q', { name: 'desk', open: true, node: { value: 'half' } }); openTalk(); show();
  poll([other]); out.half = [seen(), OTHERS.size, S.loose]; S.loose = '';
  // Text left on the queue does not go into the box of a conductor's ordinary view.
  goView(LOBBY); poll([other]); type('for later'); poll([other, session()]); goView('desk'); out.apart = [input.value, S.loose];
  goView('voice'); out.apartNext = [input.value, S.loose]; type(''); goView(LOBBY);
  // Left in the two seconds, with other text to give back.
  poll([other]); type('for later'); openTalk(); render(); poll([other, session()]); show(); type('hello'); tap(); await advance(2000); tap(); closeTalk();
  out.both = [seen(), input.value, TK.kept];
});
`)
	in, next := []any{"", "side"}, []any{"side", ""}
	wantHarness(t, got, map[string]any{
		"queueIn": in, "queue": []any{"The conductor ended; what you were writing in its own view is kept for the session you open next", 0.0, ""}, "queueNext": next,
		"detailIn": in, "detail": []any{"The conductor ended; what you were writing in its own view is kept for the session you open next", 0.0, ""}, "detailNext": next,
		"half":  []any{"The conductor ended; what you were writing in its own view is kept for the session you open next", 0.0, "half"},
		"apart": []any{"", "for later"}, "apartNext": []any{"for later", ""},
		"both": []any{"Not sent: you left the conductor. Your message is kept on the conductor screen. Your other text is kept; it goes into the box of the session you open next", "for later", "hello"},
	})
}

// Safari before 16.4 can't read a lookbehind, and one it can't read stops the
// whole script; before 17 and 15 it doesn't know the flags v and d.
func TestRemotePageReadsInOldSafari(t *testing.T) {
	flag := regexp.MustCompile(`[^\s<*/]/[gimsuy]*[vd][gimsuyvd]*([,;)]|\.(test|exec|source)\b)`)
	for name, src := range map[string]string{"page": string(webRemoteHTML), "worklet": string(webTalkWorkletJS)} {
		for i, line := range strings.Split(src, "\n") {
			if strings.Contains(line, "(?<=") || strings.Contains(line, "(?<!") || flag.MatchString(line) {
				t.Errorf("%s:%d: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
	if !flag.MatchString("s.match(/[a]/gv)") || !flag.MatchString("/a/d.exec(s)") {
		t.Error("the flags are not found")
	}
}

// Something the conductor asks him to agree to holds back all he says, from
// any part of its answer and past a notice.
func TestHoldWhileAsked(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const tell = async w => { await clear(); show(); await speak(); await words(w); await advance(4000); const n = posts().length; return [n, input.value, noteText()]; };
finish(async () => {
  await begin();
  out.go = await tell('Go.'); out.one = await tell('One.');
  his('stop alpha'); reply('I would stop alpha. Shall I?', { end: false }); reply('It is idle.');
  out.no = await tell('No.');
  add({ kind: 'prompt', text: 'delta waits', from: 'delta' }); reply('delta is waiting.'); out.notice = await tell('Tell alpha to run the tests again.');
  his('what else'); reply('Nothing else.', { short: true }); out.short = await tell('Tell alpha to run the tests again.');
  his('what else'); reply('Nothing else.');
  // His last message is further up than the page has loaded, and a question could be too.
  const whole = items; items = items.slice(-1); CV.cv.more = true; out.unread = await tell('Tell alpha to run the tests again.'); items = whole; CV.cv.more = false;
  out.free = (await tell('Tell alpha to run the tests again.'))[0];
});
`)
	check := "Check the words, then tap Send."
	wantHarness(t, got, map[string]any{
		"go": []any{0.0, "Go.", check}, "one": []any{0.0, "One.", check}, "no": []any{0.0, "No.", check},
		"notice": []any{0.0, "Tell alpha to run the tests again.", check}, "short": []any{0.0, "Tell alpha to run the tests again.", check}, "free": 1.0,
		"unread": []any{0.0, "Tell alpha to run the tests again.", check},
	})
}

// No hold is without an end: not one that never gives sound, nor one whose
// finger was lifted where the page could not see it.
func TestHoldEnds(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const look = () => [HD.state, live(), open(), why()], ask = () => mic.asks[mic.asks.length - 1];
finish(async () => {
  await begin(true);
  // The first grant came through a question, however fast; no finger is seen to lift.
  down(); await settle(); await advance(300); ask().ok(); await settle(); out.first = look(); if (mic.nodes.length) mic.sound(500); await advance(3000); out.firstLater = look(); up();
  await clear(); await listen(); out.second = HD.state; hb.on.touchcancel(at(100, 720));
  // Every grant takes over a second. The first grant of the page is told apart by itself. One later one may have been a question; the next is taken for the device's own delay.
  const slow = async () => { await clear(); down(); await settle(); await advance(1100); ask().ok(); await settle(); if (HD.state !== 'idle') { mic.sound(500); await settle(); } const l = [HD.state, live(), why()]; hb.on.touchcancel(at(100, 720)); return l; };
  const load = leave => { HD.allowed = false; HD.slow = false; HD.leave = leave; };
  out.slow = await slow(); out.slowAgain = await slow();
  load({ state: 'prompt' }); out.slowPrompt = [await slow(), await slow(), await slow()];
  load({ state: 'granted' }); out.slowGranted = [await slow(), await slow()];
  // His answer turns the browser's word to granted before the page gets the microphone.
  load({ state: 'prompt' }); await clear(); down(); await settle(); await advance(300); HD.leave.state = 'granted'; ask().ok(); await settle(); out.answered = look(); up();
  // Nor does one that came after he let go use up the one stop.
  load(null); HD.allowed = true; await clear(); down(); await settle(); await advance(1100); up(); ask().ok(); await settle(); out.slowUnused = [await slow(), await slow()];
  // A slow grant that comes after he let go starts nothing, now or ever.
  load(null); HD.allowed = HD.slow = true; await clear(); down(); await settle(); await advance(1100); up(); ask().ok(); await settle(); out.slowOff = look().slice(0, 3); HD.slow = false;
  // The browser says that it need not ask.
  HD.allowed = false; HD.leave = { state: 'granted' }; await clear(); await listen(); out.known = HD.state; hb.on.touchcancel(at(100, 720)); HD.leave = null;
  // Granted, and silent for good.
  await clear(); down(); await settle(); ask().ok(); await settle(); await advance(2000); out.waiting = [HD.state, live()]; await advance(4000); out.silent = look(); up();
  // Never answered.
  await clear(); down(); await settle(); await advance(59900); out.unanswered = HD.state; await advance(200); out.unansweredEnd = look().slice(0, 3); ask().ok(); await settle(); out.unansweredLate = live(); up();
  // Sound came late; still sixty seconds from the press.
  await clear(); const n = talks().length; down(); await settle(); ask().ok(); await settle(); await advance(3000); mic.sound(500); await advance(56900); out.near = [HD.state, live()]; await advance(100); out.end = [HD.state, live()]; await advance(100); await settle(); out.sent = talks().length - n;
});
`)
	allowed := []any{"idle", 0.0, 0.0, "The microphone is allowed now. Hold to talk."}
	gone, on := []any{"idle", 0.0, "The microphone is allowed now. Hold to talk."}, []any{"listening", 1.0, ""}
	wantHarness(t, got, map[string]any{
		"first": allowed, "firstLater": allowed, "second": "listening", "slow": gone, "known": "listening", "waiting": []any{"asking", 1.0},
		"silent":    []any{"idle", 0.0, 0.0, "The microphone could not be started. Hold the button to try again."},
		"slowAgain": on, "slowPrompt": []any{gone, gone, on}, "slowUnused": []any{gone, on}, "slowGranted": []any{on, on}, "answered": allowed, "slowOff": []any{"idle", 0.0, 0.0},
		"unanswered": "asking", "unansweredEnd": []any{"idle", 0.0, 0.0}, "unansweredLate": 0.0,
		"near": []any{"listening", 1.0}, "end": []any{"sending", 0.0}, "sent": 1.0,
	})
}

// What is said beside the button, and what a screen reader hears.
func TestHoldTells(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
finish(async () => {
  await begin();
  await speak(); down(); out.again = [HD.state, why(), mic.asks.length]; up(); await words('No.'); out.afterwards = why(); await advance(1800); last().ok({}); await tick();
  await clear(); show(); await listen(); const was = state(); show({ waiting: false }); note('desk', 'x', true); renderTalkBar(); out.held = [state() === was, $('note').textContent.includes('x')]; hb.on.touchcancel(at(100, 720)); out.told = [state(), $('note').textContent.includes('x')]; NOTE = null; HD.why = ''; show();
  location.hostname = '[::1]'; show(); out.v6 = [hb.disabled, why().includes('IPv6')]; location.hostname = '127.0.0.1'; show(); out.v4 = [hb.disabled, why()];
});
`)
	wantHarness(t, got, map[string]any{
		"again": []any{"sending", "Still working on what you said before.", 1.0}, "afterwards": "", "held": []any{true, false}, "told": []any{"Working…", true},
		"v6": []any{true, true}, "v4": []any{false, ""},
	})
}

// An answer that waited for the microphone is not begun only to be cut by the
// message that follows. Speech is unlocked at any tap that leads here or lands here.
func TestHoldSpeechQueueAndUnlock(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+micHarness+`
const spoken = () => said.splice(0).join('|');
const tapAt = (ev, n) => { if (docOn[ev]) docOn[ev]({ target: n || $('main') }); };
finish(async () => {
  await begin(); $('talkRead').onclick(); spoken();
  const wait = async () => { await clear(); show(); type('go'); await sent(); his('go'); show({ waiting: false }); await listen(); reply('Part.'); show(); up(); await advance(100); await settle(); spoken(); };
  await wait(); HD.h.mine = talkPlace(); await words('What is waiting?'); out.sent = spoken(); await clear();
  await wait(); await words('Yes.'); out.waits = spoken(); heard(); spoken();
  // Locked: iOS tells nothing of an utterance it dropped.
  SAY.open = false; closeTalk(); spoken(); tapAt('click'); out.elsewhere = spoken();
  $('talkBtn').onclick(); tapAt('click', $('talkBtn')); out.header = spoken(); show(); tapAt('touchend'); out.tap = spoken();
  classed($('main'), 'talk-play')[0].onclick(); spoken(); tapAt('touchend'); out.running = spoken(); heard();
  // The one that was heard: it is open from then on.
  SAY.open = false; tapAt('touchend'); spoken(); SAY.quiet.onstart && SAY.quiet.onstart(); tapAt('touchend'); tapAt('click'); out.open = spoken();
  SAY.open = false; $('talkRead').onclick(); spoken(); tapAt('touchend'); out.off = spoken();
});
`)
	wantHarness(t, got, map[string]any{
		"sent": "(quiet)", "waits": "Part.", "elsewhere": "", "header": "(quiet)", "tap": "(quiet)", "running": "", "open": "", "off": "",
	})
}

// Loose text of a session that ended is kept apart from a conductor that comes.
func TestTalkKeepsOtherTextApart(t *testing.T) {
	got := runPageHarness(t, talkSource(t)+`
finish(async () => {
  reply('a'); poll([other]); goView(LOBBY); input.value = 'for the old one'; openTalk(); render();
  poll([other, session()]); out.came = [S.current, input.value];
  type('for desk'); toasts.length = 0; closeTalk(); out.left = [input.value, TK.kept, toasts.some(m => m.includes('other text'))];
  // The conductor was there when he opened the screen.
  TK.kept = ''; openTalk(); show(); out.opened = [S.current, input.value];
  // Its own view is not the place for it either.
  $('talkOpen').onclick(); out.own = [S.current, S.talk, input.value]; toasts.length = 0; goView('voice'); out.next = [input.value, toasts.length];
});
`)
	wantHarness(t, got, map[string]any{
		"came": []any{"desk", ""}, "left": []any{"for the old one", "for desk", true}, "opened": []any{"desk", ""}, "own": []any{"desk", false, ""}, "next": []any{"for the old one", 1.0},
	})
}
