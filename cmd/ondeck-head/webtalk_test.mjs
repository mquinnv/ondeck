// Node tests for webtalk.js: what the phone's conductor screen reads aloud,
// and when it may send. All text here is invented.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { speechText, chunks, pickVoice, create, sent, take, refused, speech, busy, place, halted, canSend, agrees, mayGo, resample, hold } = require('./webtalk.js');

// ---- speechText ----

test('speechText: plain words, no markup', () => {
  assert.equal(speechText('## Status\n\nThe **build** is *green*, ~~not~~ red.'), 'Status\nThe build is green, struck out: not, red.');
  assert.equal(speechText('one\ntwo\n\n---\n\n> three'), 'one\ntwo\nthree');
  assert.equal(speechText(''), '');
  assert.equal(speechText(undefined), '');
});

test('speechText: links by their text, a bare address as it is', () => {
  assert.equal(speechText('See [the run](https://example.com/r/1) or https://example.com/a_b_c.'), 'See the run or https://example.com/a_b_c.');
  assert.equal(speechText('[file](notes/a.md)'), '[file](notes/a.md)');
});

test('speechText: a line for each list item, numbers kept', () => {
  assert.equal(speechText('- one\n- two\n  - deep'), 'one\ntwo\ndeep');
  assert.equal(speechText('3. three\n4. four'), '3. three\n4. four');
  assert.equal(speechText('1. a\n3. b\n4. c\n4. d'), '1. a\n3. b\n4. c\n4. d');
  assert.equal(speechText('2. a\n2. b\n5. c'), '2. a\n2. b\n5. c');
  assert.equal(speechText('1. a\n1. b\n1. c'), '1. a\n2. b\n3. c');
  assert.equal(speechText('1. a'), '1. a');
  assert.equal(speechText('- [x] built\n- [ ] sent'), 'Done: built\nNot done: sent');
});

test('speechText: tables cell by cell', () => {
  assert.equal(speechText('| Name | State |\n|---|---|\n| api | `idle` |\n| web | |'), 'Name, State\napi, idle\nweb');
  assert.equal(speechText('| Name | Runs |\n|---|---|\n| a\\|b | `ps | grep x` |'), 'Name, Runs\na|b, ps | grep x');
});

test('speechText: a read-back is complete and exact', () => {
  const cmd = 'tmux kill-session -t api --force -- "a  b" 2>&1 | tee /tmp/__out__/x_*.log';
  const heard = 'tmux kill-session dash t api dash dash force dash dash "a  b" 2>&1 | tee /tmp/__out__/x_*.log';
  const text = speechText('I will run:\n\n```sh\n' + cmd + '\nsecond --line=2\n```\n\n**WARN** it has 3 unsaved files in `~/src/_new_/a*b*.go`.\nWARN: port 7474 closes.\n\nSay yes to run it.');
  assert.equal(text, 'I will run:\n' + heard + '\nsecond dash dash line=2\nWARN it has 3 unsaved files in ~/src/_new_/a*b*.go.\nWARN: port 7474 closes.\nSay yes to run it.');
  assert.equal(chunks(text).join(''), text);
});

test('speechText: inline code word for word', () => {
  assert.equal(speechText('Run `git push --force-with-lease origin HEAD:main`, then `**x** [a](b)`.'), 'Run git push dash dash force-with-lease origin HEAD:main, then **x** [a](b).');
  assert.equal(speechText('- `rm -rf --no-preserve-root ./out`'), 'rm dash rf dash dash no-preserve-root ./out');
});

test('speechText: the dashes that start a flag are words', () => {
  for (const [s, want] of [
    ['I will run git push --force --dry-run -n origin main.', 'I will run git push dash dash force dash dash dry-run dash n origin main.'],
    ['--force is on', 'dash dash force is on'],
    ['with **--force** and (-t) or "-x"', 'with dash dash force and (dash t) or "dash x"'],
    ['git checkout -- notes.txt', 'git checkout dash dash notes.txt'],
    ['`git checkout --`', 'git checkout dash dash'],
    ['`kill -9 41` then `head -n5`', 'kill dash 9 41 then head dash n5'],
    ['```\nssh -p 22 \\\n  --opts=-v,-w\n```', 'ssh dash p 22 \\\n  dash dash opts=dash v,dash w'],
    ['`--<name> --$X`', 'dash dash <name> dash dash $X'],
  ]) assert.equal(speechText(s), want);
});

test('speechText: other dashes stay', () => {
  for (const s of [
    'it is -5 degrees, or -$3',
    'from 1.5 to 2,000 - about 3x',
    'lines 10-20 and 10 - 20',
    'a well-known, re-used `x`-ray',
    'the pane <api> at 2026-12-29',
    'yes — or no – maybe',
  ]) assert.equal(speechText(s), s.replaceAll('`', ''));
  assert.equal(speechText('a\n\n---\n\n- b'), 'a\nb');
  assert.equal(speechText('`a[-1] x=-1 y->z a-b ---`'), 'a[-1] x=-1 y->z a-b ---');
});

test('speechText: struck text says so', () => {
  assert.equal(speechText('~~api~~'), 'struck out: api');
  assert.equal(speechText('stop ~~api~~ web'), 'stop struck out: api, web');
});

test('speechText: a command on the fence line is spoken', () => {
  assert.equal(speechText('```tmux kill-session -t api\n```'), 'tmux kill-session dash t api');
  assert.equal(speechText('```sh\nls\n```'), 'ls');
});

test('speech: a reply that was cut off says so', () => {
  assert.equal(speech({ text: 'Say yes' }), 'Say yes');
  for (const k of ['short', 'cut']) assert.equal(speech({ text: 'Say `x', [k]: true }), 'Say `x\nThat reply was cut off.');
});

test('speechText: a path or pattern in prose is not emphasis', () => {
  for (const s of [
    'open tests/__init__.py and __init__.py',
    'the path /srv/_old_/logs',
    'rm src/*/lib/*.js',
    'cp a/**/b c/**/d',
    'kill foo*bar* now',
    '2*3*4 is 24',
    'set name=*tmp* and x=_y_',
    '{*.ts,*.js}',
  ]) assert.equal(speechText(s), s);
  // and emphasis next to punctuation still is
  assert.equal(speechText('**WARN**: (*really*) **Yes**/**No**, **a**—b _so_.'), 'WARN: (really) Yes/No, a—b so.');
  assert.equal(speechText('a\\_b \\*c\\*'), 'a_b *c*');
});

// ---- chunks ----

const fits = (text) => {
  const c = chunks(text);
  assert.equal(c.join(''), text);
  for (const x of c) assert.ok(x.length > 0 && x.length <= 200, 'a piece of ' + x.length);
  return c;
};

test('chunks: short text is one piece, none for none', () => {
  assert.deepEqual(chunks('Hello there. All good.'), ['Hello there. All good.']);
  assert.deepEqual(chunks(''), []);
});

test('chunks: each line is its own piece', () => {
  assert.deepEqual(fits('one\ntwo\n\n  three'), ['one\n', 'two\n\n  ', 'three']);
});

test('chunks: cut at a sentence end, then a comma, then a space, then anywhere', () => {
  const w = (n) => 'word '.repeat(n);
  assert.deepEqual(fits(w(20) + 'end. ' + w(10) + 'x, ' + w(30)).map((x) => x.slice(-5)), ['end. ', 'd x, ', 'word ']);
  assert.ok(fits(w(20) + 'x, ' + w(30))[0].endsWith('x, '));
  assert.ok(fits(w(60))[0].endsWith('word '));
  assert.equal(fits('x'.repeat(450)).length, 3);
});

test('chunks: a dot or comma inside a word is no end', () => {
  const c = fits('see v1.2.3 and 1,000 of a.b/c.go ' + 'word '.repeat(50));
  assert.equal(c[0].length, 198);
  // nor is a dot that stands alone, or a list number
  assert.ok(fits('1. git add . ' + 'word '.repeat(50))[0].length > 150);
});

test('chunks: a character is not split in two', () => {
  const c = fits('x' + '\u{1F600}'.repeat(150));
  for (const x of c) assert.ok(x.isWellFormed());
});

test('chunks: a long text takes no long time', () => {
  fits('word, '.repeat(9000));
  fits('x'.repeat(50000));
  fits('\n'.repeat(50000));
});

test('hush: the rest of the answer is passed over, not the next one', () => {
  const { hush } = require('./webtalk.js');
  const a = [mine('200-0'), text('300-0', 'one')], b = [...a, text('400-0', 'two', true)];
  const first = take(sent(create(), '', 'c'), a, true, 'c');
  assert.equal(first.say.length, 1);
  const rest = take(hush(first.st), b, true, 'c');
  assert.deepEqual([rest.say, rest.st.open], [[], false]);
  assert.equal(take(sent(rest.st, '400-0', 'c'), [...b, mine('500-0'), text('600-0', 'three', true)], true, 'c').say.length, 1);
  // A message the lobby refused brings the hushed answer back, still hushed.
  assert.deepEqual(take(refused(sent(hush(first.st), '300-0', 'c')), b, true, 'c').say, []);
  assert.deepEqual(take(refused(hush(sent(first.st, '300-0', 'c'))), b, true, 'c').say, []);
});

// ---- pickVoice ----

test('pickVoice: only a local voice in the language, his region first', () => {
  const v = (name, lang, localService, def) => ({ name, lang, localService, default: !!def });
  const cloud = v('cloud', 'en-US', false, true), us = v('us', 'en-US', true), gb = v('gb', 'en_GB', true), de = v('de', 'de-DE', true, true);
  assert.equal(pickVoice([cloud, de, gb, us], 'en-US'), us);
  assert.equal(pickVoice([cloud, de, gb, us], 'en-AU'), gb);
  // WebKit calls every voice a default.
  const au = v('au', 'en-AU', true, true);
  assert.equal(pickVoice([au, us], 'en-US'), us);
  assert.equal(pickVoice([au, us, v('us2', 'en-US', true, true)], 'en-US').name, 'us2');
  assert.equal(pickVoice([gb, au], 'en-US'), au);
  assert.equal(pickVoice([cloud, de], 'en-US'), null);
  assert.equal(pickVoice([v('unsaid', 'en-US', undefined)], 'en-US'), null);
  assert.equal(pickVoice([v('fil', 'fil-PH', true)], 'fi'), null);
  assert.equal(pickVoice([], 'en'), null);
  assert.equal(pickVoice(undefined, undefined), null);
});

// ---- what is read ----

const text = (id, t, end) => ({ id, kind: 'text', text: t, ...(end ? { end: true } : {}) });
const tool = (id) => ({ id, kind: 'tool', tool: 'Bash', text: 'ls' });
const mine = (id) => ({ id, kind: 'prompt', text: 'hello', phone: true });

// run gives take each step's items and busy in turn, and returns what was said.
function run(st, steps) {
  const said = [];
  for (const [items, b, convo = 'c1'] of steps) {
    const r = take(st, items, b, convo);
    st = r.st;
    said.push(r.say.map((x) => x.text).join('|'));
  }
  return { st, said };
}
const OLD = [text('100-0', 'old', true)];
const opened = () => sent(create(), '100-0', 'c1');

test('take: nothing before a send', () => {
  assert.deepEqual(take(create(), OLD, false, 'c1').say, []);
});

test('take: a reply in three parts, each once and in order', () => {
  const a = [...OLD, mine('200-0')], b = [...a, text('300-0', 'one'), tool('400-0')];
  const c = [...b, text('1000-0', 'two')], d = [...c, text('1000-1', 'three', true)];
  const { st, said } = run(opened(), [[a, true], [b, true], [b, true], [c, true], [d, true], [d, false]]);
  assert.deepEqual(said, ['', 'one', '', 'two', 'three', '']);
  assert.equal(st.open, false);
  assert.deepEqual(take(opened(), d, false, 'c1').say, [{ id: '300-0', text: 'one' }, { id: '1000-0', text: 'two' }, { id: '1000-1', text: 'three' }]);
});

test('take: its arguments are left alone', () => {
  const st = Object.freeze(opened());
  const items = Object.freeze([mine('200-0'), text('300-0', 'one', true)].map(Object.freeze));
  take(st, items, true, 'c1');
  assert.equal(st.open, true);
});

test('take: a turn a notice started is not read after the reply ended', () => {
  const a = [...OLD, mine('200-0'), text('300-0', 'answer', true)], b = [...a, text('400-0', 'a session waits', true)];
  assert.deepEqual(run(opened(), [[a, false], [b, true], [b, false]]).said, ['answer', '', '']);
  // the page slept through all of it
  assert.deepEqual(run(opened(), [[OLD, false], [b, false]]).said, ['', 'answer']);
});

test('take: a notice turn between his look and his message is not the answer', () => {
  const b = [...OLD, text('150-0', 'a session waits', true)];
  assert.deepEqual(run(opened(), [[b, true], [b, false], [[...b, mine('200-0'), text('300-0', 'answer', true)], false]]).said, ['', '', 'answer']);
});

test('take: a state still at rest after the send closes nothing', () => {
  const a = [...OLD, mine('200-0')], b = [...a, text('300-0', 'one')], c = [...b, tool('400-0'), text('500-0', 'two', true)];
  assert.deepEqual(run(opened(), [[OLD, false], [a, false], [b, false], [b, false], [b, true], [c, true]]).said, ['', '', 'one', '', '', 'two']);
});

const stop = (id) => ({ id, kind: 'end' });

test('take: an interrupted turn is over, whatever comes after it', () => {
  const a = [...OLD, mine('200-0'), text('300-0', 'partial'), stop('400-0')];
  const desk = { id: '500-0', kind: 'prompt', text: 'at the desk' };
  const late = [...a, desk, text('600-0', 'to the desk', true), text('700-0', 'unprompted', true)];
  assert.deepEqual(run(opened(), [[late, false]]).said, ['partial']); // asleep
  assert.deepEqual(run(opened(), [[a.slice(0, 3), false], [a, false], [late, false]]).said, ['partial', '', '']); // between polls
  assert.equal(run(opened(), [[[mine('200-0'), stop('300-0')], false]]).st.open, false);
  // one that ended the turn before his message says nothing of his
  assert.deepEqual(run(opened(), [[[stop('150-0'), mine('200-0'), text('300-0', 'yes', true)], false]]).said, ['yes']);
});

test('take: a later prompt that begins a turn ends the wait', () => {
  const a = [...OLD, mine('200-0'), text('300-0', 'one')];
  const p = (over) => [...a, { id: '400-0', kind: 'prompt', text: 'x', ...over }, text('500-0', 'two', true)];
  assert.deepEqual(run(opened(), [[p(), false]]).said, ['one']);
  assert.deepEqual(run(opened(), [[p({ from: 'api' }), false]]).said, ['one']);
  assert.deepEqual(run(opened(), [[p({ phone: true }), false]]).said, ['one']); // another device's
  // one taken into the running turn is answered with his
  assert.deepEqual(run(opened(), [[p({ aside: true }), false]]).said, ['one|two']);
  // his own, written twice
  assert.deepEqual(run(opened(), [[p({ phone: true, text: 'hello' }), false]]).said, ['one|two']);
  // his message itself taken into a turn
  assert.deepEqual(run(opened(), [[[{ ...mine('200-0'), aside: true }, text('300-0', 'yes', true)], false]]).said, ['yes']);
});

test('take: a reply cut off is marked', () => {
  const items = [mine('200-0'), { ...text('300-0', 'Say', true), short: true }];
  assert.deepEqual(take(opened(), items, false, 'c1').say, [{ id: '300-0', text: 'Say', cut: true }]);
});

test('refused: the answer still waited for is waited for again', () => {
  const a = [...OLD, mine('200-0'), text('300-0', 'one')], b = [...a, text('400-0', 'two', true)];
  const { st, said } = run(sent(run(opened(), [[a, true]]).st, '300-0', 'c1'), [[b, false]]);
  assert.deepEqual(said, ['']);
  assert.deepEqual(run(refused(st), [[b, false]]).said, ['two']);
  assert.equal(refused(sent(create(), '', 'c1')).open, false);
  assert.equal(refused(create()).open, false);
});

test('take: a turn with no marked end closes once the conductor worked and is back', () => {
  const a = [...OLD, mine('200-0'), text('300-0', 'one')], late = [...a, text('400-0', 'unprompted', true)];
  assert.deepEqual(run(opened(), [[a, true], [a, false], [late, false]]).said, ['one', '', '']);
  // stopped before a word
  assert.equal(run(opened(), [[a.slice(0, 2), true], [a.slice(0, 2), false]]).st.open, false);
  // working before his message was there is another turn's work
  assert.equal(run(opened(), [[OLD, true], [a, false]]).st.open, true);
  // and a state the page can't place says nothing
  assert.equal(run(opened(), [[a, true], [a, null]]).st.open, true);
});

test('take: an old page, a grown item and an earlier page add nothing', () => {
  const a = [...OLD, mine('200-0'), text('300-0', 'one')];
  const grown = [text('50-0', 'older'), ...OLD, mine('200-0'), text('300-0', 'one and more')];
  assert.deepEqual(run(opened(), [[a, true], [OLD, true], [grown, true]]).said, ['one', '', '']);
});

test('take: ids sort by number', () => {
  const st = sent(create(), '999-0', 'c1');
  assert.deepEqual(run(st, [[[text('999-0', 'old'), mine('1000-0'), text('1100-2', 'a'), text('1100-10', 'b', true)], false]]).said, ['a|b']);
});

test('take: another conversation is never read', () => {
  const other = [mine('5000-0'), text('6000-0', 'old answer', true)];
  const { st, said } = run(opened(), [[[], null, ''], [other, false, 'c2'], [other, false, 'c1']]);
  assert.deepEqual(said, ['', '', '']);
  assert.equal(st.open, false);
});

test('take: the first message to a fresh conductor', () => {
  const now = [mine('10-0'), text('20-0', 'hello', true)];
  assert.deepEqual(run(sent(create(), '', '', true), [[[], false, ''], [now, false, 'c2']]).said, ['', 'hello']);
  // the page still holds the conversation from before /clear
  const old = [mine('200-0'), text('300-0', 'old answer', true)];
  assert.deepEqual(run(sent(create(), '300-0', 'c1', true), [[old, false, 'c1'], [now, true, 'c2']]).said, ['', 'hello']);
  assert.deepEqual(run(sent(create(), '', 'c1', true), [[old, false, 'c1']]).said, ['']);
});

test('sent: a new message drops what was left of the last reply', () => {
  const a = [...OLD, mine('200-0'), text('300-0', 'one')];
  const { st } = run(opened(), [[a, true]]);
  const next = [...a, text('400-0', 'two', true), mine('500-0'), text('600-0', 'three', true)];
  assert.deepEqual(run(sent(st, '400-0', 'c1'), [[next, true]]).said, ['three']);
});

// ---- busy ----

const S = (over) => ({ name: 'c', state: 'Idle', waiting: true, dialog: false, booting: false, turn: 'x@y', ...over });
const D = (session, over) => ({ session, conversation: { id: 'c1', rev: 300 }, ...over });

test('busy: from a state no newer than the conversation held', () => {
  const cv = { id: 'c1', rev: 300 };
  assert.equal(busy(D(S()), cv), false);
  assert.equal(busy(D(S({ waiting: false, resting: true })), cv), false);
  assert.equal(busy(D(S({ waiting: false, state: 'Thinking' })), cv), true);
  assert.equal(busy(D(S({ dialog: true, state: 'Asking' })), cv), true);
  assert.equal(busy(D(S({ blocked: 'on a dialog' })), cv), true);
  assert.equal(busy(D(S()), { id: 'c1', rev: 299 }), null);
  assert.equal(busy(D(S()), { id: 'c0', rev: 900 }), null);
  assert.equal(busy(D(S(), { conversation: undefined }), { id: '', rev: 0 }), null);
  assert.equal(busy(null, cv), null);
});

// ---- canSend ----

const CV = { id: 'c1', rev: 300 };

test('canSend: at its prompt, waiting or resting', () => {
  assert.deepEqual(canSend(S(), D(S()), CV), { ok: true, why: '' });
  const r = S({ waiting: false, resting: true, state: 'Background:1' });
  assert.equal(canSend(r, D(r), CV).ok, true);
});

test('canSend: a conductor just started', () => {
  const f = S({ waiting: false, booting: true, state: 'Starting', turn: '@new' });
  const none = { conversation: undefined };
  assert.equal(canSend(f, D(f, none), CV).ok, true);
  assert.equal(canSend({ ...f, turn: '' }, D(f, none), CV).ok, false);
  assert.equal(canSend(f, D(f), CV).ok, false);
  assert.equal(canSend(f, D(f, { conversation: undefined, conversation_error: "can't read it" }), CV).ok, false);
});

test('canSend: says why not', () => {
  const no = (over, re, d) => {
    const s = S(over), r = canSend(s, D(s, d), CV);
    assert.equal(r.ok, false);
    assert.match(r.why, re);
  };
  no({ waiting: false, state: 'Thinking' }, /working/);
  no({ waiting: false, state: 'Limited:1795198200' }, /usage limit/);
  no({ waiting: false, state: 'Error' }, /error/);
  no({ waiting: false, sleeping: true }, /asleep/);
  no({ dialog: true, state: 'Asking' }, /question/);
  no({}, /question/, { focus: { kind: 'permit', text: 'x' } });
  no({ blocked: "on Claude Code's account dialog" }, /on Claude Code's account dialog/);
  for (const turn of ['', '1a2b', '1a2b@', '@']) no({ turn }, /conversation/);
  no({}, /conversation/, { conversation_error: "can't read it" });
  assert.equal(canSend(S(), D(S(), { focus: { kind: 'message', text: 'hi' } }), CV).ok, true);
  assert.match(canSend(null, null).why, /not running/);
  assert.match(canSend(S(), null).why, /loading/i);
});

test('canSend: not before the page holds the newest reply', () => {
  const at = (cv) => canSend(S(), D(S()), cv);
  for (const cv of [{ id: 'c1', rev: 299 }, { id: '', rev: 0 }, { id: 'c0', rev: 900 }, undefined]) {
    assert.deepEqual(at(cv), { ok: false, why: 'Loading the conversation…' });
  }
  assert.equal(at({ id: 'c1', rev: 300 }).ok, true);
  assert.equal(at({ id: 'c1', rev: 301 }).ok, true);
});

test('place: the part of a turn that names the reply', () => {
  assert.equal(place('ab12@log-1f-900'), 'log-1f-900');
  assert.equal(place('@new'), 'new');
  assert.equal(place('ab12@a@b'), 'a@b');
  for (const none of ['ab12', '', undefined, 'ab12@']) assert.equal(place(none), '');
});

test('halted: only what has to be cleared in its own view', () => {
  const at = (over, d) => halted(S(over), D(S(over), d));
  assert.equal(at({}), '');
  assert.equal(at({ waiting: false }), '');
  assert.match(at({ blocked: 'on a dialog' }), /stopped/);
  assert.match(at({ dialog: true }), /question/);
  assert.match(at({}, { focus: { kind: 'permit' } }), /question/);
  assert.match(at({ state: 'Error' }), /error/);
  assert.match(at({ state: 'Limited:0' }), /limit/);
});

// ---- hold to talk ----

test('hold: every state and event', () => {
  const events = ['press', 'granted', 'denied', 'release', 'slideOff', 'hidden', 'limit', 'done', 'failed'];
  const want = {
    idle: ['asking', 'idle', 'idle', 'idle', 'idle', 'idle', 'idle', 'idle', 'idle'],
    // Let go before there was any sound: nothing was recorded, so nothing is sent.
    asking: ['asking', 'listening', 'idle', 'idle', 'idle', 'idle', 'idle', 'asking', 'idle'],
    listening: ['listening', 'listening', 'idle', 'sending', 'idle', 'idle', 'sending', 'listening', 'idle'],
    // The microphone is off by now, so nothing about the finger or the page matters.
    sending: ['sending', 'sending', 'sending', 'sending', 'sending', 'sending', 'sending', 'idle', 'idle'],
  };
  for (const [state, row] of Object.entries(want)) events.forEach((e, i) => assert.equal(hold(state, e), row[i], state + ' + ' + e));
  assert.equal(hold('listening', 'constructor'), 'listening');
});

test('agrees: words the conductor could take as a yes', () => {
  for (const yes of ['Yes', 'yes.', 'YEAH!', 'Yep', 'yup', 'Ok', 'okay,', 'O.K.', 'Sure.', 'go ahead', 'Go  ahead!', 'Do it.', 'go for it', 'approve', 'Approved.',
    'I confirm', 'confirmed', 'Sounds good', 'Correct.', "That's right", 'Please do.', 'Uh-huh.', 'mm-hmm', 'Yeah, no.', 'No. Yes.', "don't do it", 'Wait, yes, that one',
    'yesss', 'Okaaay', '“Yes”', 'yes—now', 'Alright', 'all right', 'Absolutely', 'of course', 'proceed', 'run it', 'Sí', 'ja', 'Do that.', 'Go.', 'One.', "Let's go", 'Goahead', 'Yeap', 'Mm', 'Uhhuh', 'Roger', 'Please', 'Cool', 'You bet', 'Granted', 'Be my guest',
    'Option 1', 'Number one', 'The first one', 'Both', 'All of them', 'Merge it', 'Delete it', 'Send', 'the second session', 'number 7', 'The last.']) {
    assert.equal(agrees(yes), true, yes);
  }
  for (const no of ['No.', 'Nope', 'What is waiting?', 'Yesterday it failed', 'Tell alpha to run the tests again.', 'The bright side', 'Stop', 'not now', 'Read me the surefire log', 'Who is next?']) {
    assert.equal(agrees(no), false, no);
  }
  // Nothing it can read: it can't tell, so it is a yes.
  for (const odd of ['', '   ', '...', '👍', '1', 'Да', 'はい', undefined, null, 7]) assert.equal(agrees(odd), true, String(odd));
});

const READBACK = '`tmux send-keys -t %12 \'make test > out.log\' Enter`. In api two\'s fish pane, that runs make test, sends its output to the file `out.log`, replacing what was there, and presses Enter. Shall I?';

test('mayGo: what goes by itself, with nothing asked', () => {
  const plain = 'Two sessions are waiting. Alpha failed its build.';
  for (const w of ['What is waiting?', 'Why?', 'No.', 'Stop.', "Don't.", 'Don’t', 'Cancel that.', 'Wait.', 'No, leave it.', 'Tell alpha to run the tests again.',
    'Ask the payments session why its build failed.', 'Read me what alpha wrote.']) {
    assert.equal(mayGo(w, plain), true, w);
    assert.equal(mayGo(w, ''), true, w + ' (a new conductor)');
  }
  for (const w of ['Go.', 'One.', "Let's go", 'Goahead', 'Yeap', 'Mm', 'Uhhuh', 'Roger', 'Please', 'Cool', 'You bet', 'Granted', 'Be my guest', 'Option 1', 'Number one', 'The first one',
    'Both', 'All of them', 'Merge it', 'Delete it', 'Send', 'Yeah.', 'Go?', 'Send?', 'No. Go.', 'Wait, yes.', 'What is waiting', 'Kill alpha', 'Restart alpha now please', 'Tell alpha yes, run the tests again.',
    'Alpha', 'The tests failed again', 'No doubt about it.', 'No reason not to.', 'No question.', 'No problem.', 'No doubt.', 'Knock yourself out, my friend.', 'That is what I want.', '', undefined]) assert.equal(mayGo(w, plain), false, String(w));
});

test('mayGo: while he is asked to go ahead, everything waits', () => {
  const said = ['No.', 'Stop.', 'What does it do?', 'Tell alpha to run the tests again.', 'That is what I want.', 'Knock yourself out, my friend.', 'No doubt about it.', 'No reason not to.'];
  for (const reply of [READBACK, 'I would delete x.\nShall I?', 'Shall I? It takes a minute.', 'SHALL  I?', 'Should I go on?', 'Do you want me to stop alpha?', 'Want me to merge?', 'May I?', 'Can I go ahead', 'OK to run it?', 'Okay to run it.',
    'You mean alpha. Is that right?', 'Delete it, yes?', 'Ready?', 'Merge it?', 'Would you like me to try?', 'How about I restart it?', 'Say yes and I will run it.', 'I need your go-ahead.', 'It is alpha, right?', 'Which one, and shall I merge it?', undefined, null,
    'Reply yes to run it.', 'Say go.', 'Do I run it.', 'Waiting for your answer.', 'Merge it (y/n)', 'Merge it？', 'When you\'re ready, do I run it?', 'Why not merge it now?', 'What next: merge it?',
    'Which is it, alpha?', 'Which one: alpha?', 'Which one - alpha?', 'What now — merge it?', 'Which one, alpha or beta?', 'Which one or neither?', 'When it is done and pushed?', 'What now； merge it？']) {
    for (const w of said) assert.equal(mayGo(w, reply), false, w + ' to ' + reply);
  }
  for (const reply of ['What would you like next?', 'Which session do you mean?', 'Which session？', 'Alpha is done. What is next?', 'Why did it stop?', 'Nothing is waiting.', 'Alpha is at `ls?`, it says.', 'See https://example.com/a?b=c for it.']) {
    assert.equal(mayGo('Tell alpha to run the tests again.', reply), true, reply);
  }
});

// Both list every line that is wrong, not only the first.
const goes = 'Tell alpha to run the tests again.';
test('mayGo: what the conductor says of a session, and open questions, ask him nothing', () => {
  const held = ['Alpha is waiting for your answer.', 'Two sessions wait. Alpha is waiting on your answer.', 'Alpha has been waiting for your decision since noon.', 'What should I tell it?', 'Alpha is done. What should I tell it?',
    '**What should I tell it?**', 'Which session should I open?', 'How should I put it？', 'Who should we ask?', 'What should I tell it? Alpha is waiting for your answer.', 'What is it??', 'He can type go build there.', 'What does `a, b.c?` do?',
    'Alpha is still waiting for your reply.', 'Alpha and beta are now waiting on your input.', 'Two sessions have been waiting for your answer.', 'Status: Alpha is waiting\nfor your answer.', '- I merged it\n- alpha is waiting for your answer\n- beta is waiting for your decision',
    'Which of the two should I open?', "What's next?", 'What should I do about alpha?', 'What should I do next?',
  ].filter((reply) => !mayGo(goes, reply));
  assert.deepEqual(held, []);
});

test('mayGo: other ways to ask him to go ahead', () => {
  const went = ['Waiting for your answer.', 'It is ready. Waiting on your answer.', 'Still waiting for your decision.', "I'm waiting for your answer.", 'I am waiting on your decision.', 'Nothing runs yet, and I’m still waiting for your answer.', '- **Waiting for your** answer', 'I need your answer.', 'Alpha is waiting for your yes.',
    'Should I tell it?', 'Alpha is done. Should I merge?', 'What next: should I merge?', 'What next, should I merge?', 'What should I tell it, and should I merge?', 'What should I do? Should I merge?', 'What should I do? Shall I merge?', 'What should I merge or delete?',
    'What should I tell it', 'Tell me what is next and whether I should merge, should I?', 'Why should I not merge?', 'When should I merge?', 'What if I should merge?', 'What should I say yes to?',
    "Reply 'yes' to merge.", 'Reply “yes” to merge.', 'Reply yes and I will merge.', 'Say "go" and I merge.', 'Type yes to merge.', 'Type `go` to merge.', 'Answer yes and it runs.', 'Answer with go to merge.', 'Reply go and I merge.', 'Just reply "go".', 'Reply yes\nand I will merge.',
    'What is it?! Merge it?', 'Merge it??', "What should I do 'now'?", "What is next 'merge it?",
    "I'm paused, waiting for your go.", "I've been waiting for your answer on the merge.", "I'm ready and waiting for your decision.", "I'll be waiting for your answer.", "I'm waiting for\nyour go.", 'Waiting for\nyour answer.', 'Ready to merge PR 56, waiting for your go.',
    'Status: Waiting for your go.', 'Currently waiting for your decision.', 'The merge is ready and waiting for your go.', 'PR 56 is waiting for your go.', 'PR 56 is waiting for your answer.', 'Alpha is waiting for your go-ahead.', 'Alpha is waiting for your word.', 'Alpha is waiting for your ok.',
    'Alpha is waiting for your approval.', 'Alpha is waiting for your answer before I merge.', 'Alpha is waiting for your answer, and I am waiting for your decision.', "`I'm waiting for your go`", 'Waiting for *your* go', "I'll wait for your go.", 'Awaiting your decision.', 'It’s waiting for your answer.',
    'What do you think should I merge it?', 'What do you say should we merge?', 'How does this look should I merge?', 'Which means should I merge?', 'What should I do [merge it]?', 'What should I do / merge?', 'What should I do/merge?', 'What should I do "merge it"?', 'What should I do “merge it”?', "What should I do 'merge it'?", 'What should I do ‘merge it’?', 'What should I do now merge it?',
    'Reply with a simple yes and I merge.', 'Reply yes, then I merge.', 'Reply yes if you want it merged.', 'Reply go when ready.', 'Reply: yes.', 'Reply\ngo to merge.', 'Reply ok and I merge.',
  ].filter((reply) => mayGo(goes, reply));
  assert.deepEqual(went, []);
});

test('mayGo: a very long reply takes no time', () => {
  const N = 200000, long = (s) => s.repeat(Math.ceil(N / s.length));
  const slow = [], wrong = [];
  for (const [name, reply, go] of [['one word', long('a'), true], ['no full stop', long('word '), true], ['a question at the end', long('word ') + 'merge it?', false], ['marks', long('?'), false], ['marks in addresses', long('a?b=c&'), true],
    ['open questions', long('What should I tell it? '), true], ['spaces', long(' '), true], ['ticks', long('`'), true], ['ticks and lines', long('`a\n'), true], ['marks after a tick', '`' + long('a?b'), true], ['sentences', long('Alpha is waiting for your answer. '), true], ['sentences without an end', long('Alpha is waiting for your answer '), true], ['adverbs', long('is still now '), true], ['lines', long('\n  '), true], ['quotes', long("'"), true], ['waiting', long('waiting '), true], ['say', long('say with '), true]]) {
    // Its own time, not the clock's: the machine may be busy.
    const from = process.cpuUsage(), went = mayGo(goes, reply), ms = process.cpuUsage(from).user / 1000;
    if (ms >= 1000) slow.push(name + ' ' + ms);
    if (went !== go) wrong.push(name);
  }
  assert.deepEqual([slow, wrong], [[], []]);
});

const RATE = 16000;
// sine is seconds of a tone in chunks of size, as the microphone gives it.
function sine(hz, rate, seconds, size, amp = 0.5) {
  const all = Float32Array.from({ length: Math.round(rate * seconds) }, (_, i) => amp * Math.sin(2 * Math.PI * hz * i / rate));
  const out = [];
  for (let i = 0; i < all.length; i += size) out.push(all.slice(i, i + size));
  return out;
}
// level is the loudness of the middle of pcm, 1 for a full square wave.
function level(pcm) {
  const mid = pcm.slice(800, -800);
  return Math.sqrt(mid.reduce((a, x) => a + (x / 32768) ** 2, 0) / mid.length);
}

test('resample: a tone keeps its pitch, loudness and length', () => {
  for (const rate of [44100, 48000, 16000, 8000, 24000, 96000]) {
    const pcm = resample(sine(1000, rate, 1, 512), rate);
    assert.ok(pcm instanceof Int16Array);
    assert.equal(pcm.length, RATE, rate + ' length');
    let worst = 0;
    for (let i = 800; i < pcm.length - 800; i++) worst = Math.max(worst, Math.abs(pcm[i] / 32768 - 0.5 * Math.sin(2 * Math.PI * 1000 * i / RATE)));
    assert.ok(worst < 0.005, rate + ' is off by ' + worst);
  }
});

test('resample: what speech has is kept, and what would fold into it is not', () => {
  for (const rate of [44100, 48000]) {
    const at = hz => level(resample(sine(hz, rate, 0.5, 512), rate)) / (0.5 / Math.SQRT2);
    for (const hz of [100, 300, 3000, 6000]) assert.ok(Math.abs(at(hz) - 1) < 0.02, rate + ': ' + hz + ' Hz at ' + at(hz));
    for (const hz of [9000, 10000, 12000, 15000, 20000]) assert.ok(at(hz) < 0.001, rate + ': ' + hz + ' Hz at ' + at(hz));
  }
});

test('resample: chunks of any size are one sound, loud sound is clipped, and none is none', () => {
  const a = resample(sine(700, 48000, 0.2, 128), 48000), b = resample(sine(700, 48000, 0.2, 9600), 48000);
  assert.deepEqual(a, b);
  const loud = resample([new Float32Array(4800).fill(3)], 48000), low = resample([new Float32Array(4800).fill(-3)], 48000);
  assert.equal(loud[800], 32767);
  assert.equal(low[800], -32768);
  assert.equal(resample([], 48000).length, 0);
  assert.equal(resample([new Float32Array(0)], 48000).length, 0);
  assert.deepEqual([...resample([new Float32Array(480).fill(NaN)], 48000)], new Array(160).fill(0));
});
