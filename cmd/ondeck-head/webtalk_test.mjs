// Node tests for webtalk.js: what the phone's conductor screen reads aloud,
// and when it may send. All text here is invented.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { speechText, chunks, pickVoice, create, sent, take, busy, canSend } = require('./webtalk.js');

// ---- speechText ----

test('speechText: plain words, no markup', () => {
  assert.equal(speechText('## Status\n\nThe **build** is *green*, ~~not~~ red.'), 'Status\nThe build is green, not red.');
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
  assert.equal(speechText('- [x] built\n- [ ] sent'), 'Done: built\nNot done: sent');
});

test('speechText: tables cell by cell', () => {
  assert.equal(speechText('| Name | State |\n|---|---|\n| api | `idle` |\n| web | |'), 'Name, State\napi, idle\nweb');
});

test('speechText: a read-back is complete and exact', () => {
  const cmd = 'tmux kill-session -t api --force -- "a  b" 2>&1 | tee /tmp/__out__/x_*.log';
  const text = speechText('I will run:\n\n```sh\n' + cmd + '\nsecond --line=2\n```\n\n**WARN** it has 3 unsaved files in `~/src/_new_/a*b*.go`.\nWARN: port 7474 closes.\n\nSay yes to run it.');
  assert.equal(text, 'I will run:\n' + cmd + '\nsecond --line=2\nWARN it has 3 unsaved files in ~/src/_new_/a*b*.go.\nWARN: port 7474 closes.\nSay yes to run it.');
  assert.equal(chunks(text).join(''), text);
});

test('speechText: inline code word for word', () => {
  assert.equal(speechText('Run `git push --force-with-lease origin HEAD:main`, then `**x** [a](b)`.'), 'Run git push --force-with-lease origin HEAD:main, then **x** [a](b).');
  assert.equal(speechText('- `rm -rf --no-preserve-root ./out`'), 'rm -rf --no-preserve-root ./out');
});

test('speechText: a command in prose keeps its flags and dashes', () => {
  for (const s of [
    'I will run git push --force --dry-run -n origin main.',
    '--force is on',
    'git checkout -- notes.txt',
    'from 1.5 to 2,000 - about 3x',
    'the pane <api> at 2026-12-29',
  ]) assert.equal(speechText(s), s);
});

test('speechText: a path or pattern in prose is not emphasis', () => {
  for (const s of [
    'open tests/__init__.py and __init__.py',
    'the path /srv/_old_/logs',
    'rm src/*/lib/*.js',
    'cp a/**/b c/**/d',
    'kill foo*bar* now',
    '2*3*4 is 24',
    'set --name=*tmp* and --x=_y_',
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

// ---- pickVoice ----

test('pickVoice: only a local voice in the language, the default first', () => {
  const v = (name, lang, localService, def) => ({ name, lang, localService, default: !!def });
  const cloud = v('cloud', 'en-US', false, true), us = v('us', 'en-US', true), gb = v('gb', 'en_GB', true), de = v('de', 'de-DE', true, true);
  assert.equal(pickVoice([cloud, de, gb, us], 'en-US'), us);
  assert.equal(pickVoice([cloud, de, gb, us], 'en-AU'), gb);
  assert.equal(pickVoice([us, v('d', 'en-GB', true, true)], 'en-US').name, 'd');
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

test('canSend: at its prompt, waiting or resting', () => {
  assert.deepEqual(canSend(S(), D(S())), { ok: true, why: '' });
  const r = S({ waiting: false, resting: true, state: 'Background:1' });
  assert.equal(canSend(r, D(r)).ok, true);
});

test('canSend: a conductor just started', () => {
  const f = S({ waiting: false, booting: true, state: 'Starting', turn: '@new' });
  const none = { conversation: undefined };
  assert.equal(canSend(f, D(f, none)).ok, true);
  assert.equal(canSend({ ...f, turn: '' }, D(f, none)).ok, false);
  assert.equal(canSend(f, D(f)).ok, false);
  assert.equal(canSend(f, D(f, { conversation: undefined, conversation_error: "can't read it" })).ok, false);
});

test('canSend: says why not', () => {
  const no = (over, re, d) => {
    const s = S(over), r = canSend(s, D(s, d));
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
  no({ turn: '' }, /conversation/);
  no({}, /conversation/, { conversation_error: "can't read it" });
  assert.equal(canSend(S(), D(S(), { focus: { kind: 'message', text: 'hi' } })).ok, true);
  assert.match(canSend(null, null).why, /not running/);
  assert.match(canSend(S(), null).why, /loading/i);
});
