// Node tests for webpalette.js: what the web remote's palette matches and
// which row it picks. The scores themselves are compared with the lobby's in
// webpalette_test.go. All names here are invented.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { fuzzy, sessionScore, actionScore, list, best, keyOf } = require('./webpalette.js');

const S = (name, extra) => ({ name, ...extra });
const A = (id, label, keys, ...more) => ({ id, label, keys, match: [label, ...more], run() {} });
const newSession = A('new', 'New session', 'n', 'create', 'project');
const nextWaiting = { id: 'next', label: 'Next waiting session', keys: '', match: ['Next waiting', 'skip', 'waiting'] };

const pick = (sessions, actions, q, current) => best(list(sessions, actions, q), q, current);

test('the exact key beats a session starting with it', () => {
  assert.equal(pick([S('next-gen')], [nextWaiting, newSession], 'n'), 'a:new');
});

test('a prefix finds New session, and a session wins a tie', () => {
  assert.equal(pick([], [newSession, nextWaiting], 'ne'), 'a:new');
  assert.equal(pick([], [nextWaiting, newSession], 'new'), 'a:new');
  assert.equal(pick([S('next-gen')], [newSession], 'ne'), 's:next-gen');
});

test('case tells keys apart', () => {
  const actions = [A('defer', 'Defer', 'd'), A('blocker', 'Edit blocker', 'D')];
  assert.equal(pick([], actions, 'd'), 'a:defer');
  assert.equal(pick([], actions, 'D'), 'a:blocker');
});

test('a PR number outranks a name with its digits', () => {
  const sessions = [S('a3-1-1'), S('other', { pr: '#311' })];
  assert.equal(pick(sessions, [], '311'), 's:other');
  assert.equal(pick(sessions, [], '#31'), 's:other');
});

test('best never picks the current session', () => {
  const sessions = [S('alpha'), S('alpine')];
  assert.equal(pick(sessions, [], 'al', 'alpha'), 's:alpine');
  assert.equal(pick([S('alpha')], [], 'al', 'alpha'), '');
  assert.equal(pick(sessions, [], '', 'alpha'), 's:alpine');
  assert.equal(pick([], [], 'al'), '');
});

test('an empty query keeps everything in the order given', () => {
  const sessions = [S('zeta'), S('alpha')];
  const actions = [nextWaiting, newSession];
  assert.deepEqual(list(sessions, actions, ''), { rows: sessions, acts: actions });
});

test('rows keep list order while best is a later row, actions come best first', () => {
  const sessions = [S('api-refactor'), S('nothing'), S('refunds')];
  const actions = [A('a', 'Open PR in browser', ''), A('b', 'Refresh', ''), A('c', 'Sleep', ''), A('d', 'Refresh', '')];
  const out = list(sessions, actions, 'ref');
  assert.deepEqual(out.rows.map(keyOf), ['s:api-refactor', 's:refunds']);
  assert.deepEqual(out.acts.map(keyOf), ['a:b', 'a:d']); // equals stay in order
  assert.equal(pick(sessions, [], 'ref'), 's:refunds');
});

test('topic and last prompt match by substring only', () => {
  const s = S('box', { topic: 'Billing webhooks', prompt: 'retry the queue' });
  assert.equal(sessionScore(s, 'webhook'), 5);
  assert.equal(sessionScore(s, 'the que'), 5);
  assert.equal(sessionScore(s, 'bllng'), -1);
});

test('no match is -1, and matching goes by code point', () => {
  assert.equal(fuzzy('zz', 'abc'), -1);
  assert.equal(fuzzy('', 'abc'), 0);
  assert.equal(actionScore(newSession, 'zzz'), -1);
  assert.equal(fuzzy('b', '\u{1F680}b'), fuzzy('b', ' b'));
  assert.equal(fuzzy('i', '\u0130b'), fuzzy('i', 'Ib')); // İ lowers to i, as in Go
});
