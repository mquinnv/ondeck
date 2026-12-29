package main

import (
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
		"pruneDrafts", "conductTick", "composerDraft", "outgoing", "pendAt", "pendSend", "pendNow", "pendGo", "pendDrop", "pendSettle", "drawSends")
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
  out.running = await fail('running', 'already running');
  await advance(31000); render(); out.neverListed = [words().includes('isn’t listed'), !!button('Start the conductor')];
  // It goes while he writes: the words stay, and nothing takes them elsewhere.
  show(); type('yes'); talkGone(false); render(); out.gone = [S.talk, S.current, input.value, shown('composer')];
});
`)
	wantHarness(t, got, map[string]any{
		"none": []any{true, nil, true, false, true, "#conductor"}, "parked": []any{"", "half a thought"},
		"start":    []any{[]any{"/api/remote/conductor/start", "{}"}},
		"starting": []any{false, true}, "waits": []any{nil, true},
		"listed": []any{"desk", true, "Ready", "#conductor"}, "renamed": "desk-2",
		"two":  []any{nil, true, false},
		"back": []any{false, "voice", true, "half a thought", ""},
		"busy": []any{true, true}, "launch": []any{true, true}, "running": []any{false, false},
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
  await fresh(); type('yes'); tap(); toasts.length = 0; closeTalk(); await advance(3000); out.left = [posts().length - n, S.drafts.get('desk'), toasts.length, input.value];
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
		"left": []any{0.0, "yes", 1.0, ""}, "again": "yes", "againTap": 0.0, "two": []any{0.0, "yes"},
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
