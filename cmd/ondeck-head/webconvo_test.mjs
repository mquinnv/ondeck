// Node tests for webconvo.js: the markdown parser behind the web remote's
// conversation view. Source text in, plain objects out; no DOM, so the tests
// compare structures. All text here is invented.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const WebConvo = require('./webconvo.js');
const { markdown, create, apply, rows, heldBack, openPlan, pickView, setManual, settlePending, shownSends, workingLine, viewport } = WebConvo;

const T = (v) => ({ t: 'text', v });
const P = (...c) => ({ t: 'p', c });

// flat joins every v, text, lang and href in a parse: the words a reader sees.
function flat(x) {
  if (Array.isArray(x)) return x.map(flat).join(' ');
  if (x && typeof x === 'object') {
    let out = '';
    for (const k of Object.keys(x)) {
      if (k === 'v' || k === 'text' || k === 'lang' || k === 'href') out += ' ' + x[k];
      else out += ' ' + flat(x[k]);
    }
    return out;
  }
  return '';
}

// depth is how deep blocks and inlines nest: every array of children counts.
function depth(x) {
  if (Array.isArray(x)) return 1 + Math.max(0, ...x.map(depth));
  if (x && typeof x === 'object') return Math.max(0, ...Object.values(x).map(depth));
  return 0;
}

test('paragraph and blank-line separation', () => {
  assert.deepEqual(markdown('hello world'), [P(T('hello world'))]);
  assert.deepEqual(markdown('one\n\ntwo'), [P(T('one')), P(T('two'))]);
  assert.deepEqual(markdown(''), []);
  assert.deepEqual(markdown('\n  \n'), []);
});

test('a single newline in a paragraph is a br', () => {
  assert.deepEqual(markdown('one\ntwo'), [P(T('one'), { t: 'br' }, T('two'))]);
  assert.deepEqual(markdown('one\r\ntwo'), [P(T('one'), { t: 'br' }, T('two'))]);
});

test('headings', () => {
  for (let n = 1; n <= 6; n++) {
    assert.deepEqual(markdown('#'.repeat(n) + ' Title'), [{ t: 'h', level: n, c: [T('Title')] }]);
  }
  assert.deepEqual(markdown('## Closed ##'), [{ t: 'h', level: 2, c: [T('Closed')] }]);
  assert.deepEqual(markdown('####### seven'), [P(T('####### seven'))]);
  assert.deepEqual(markdown('#hash'), [P(T('#hash'))]);
  assert.deepEqual(markdown('# a *b*'), [{ t: 'h', level: 1, c: [T('a '), { t: 'i', c: [T('b')] }] }]);
});

test('fenced code', () => {
  assert.deepEqual(markdown('```go\nfunc main() {}\n\nx := 1\n```\nafter'), [
    { t: 'code', lang: 'go', text: 'func main() {}\n\nx := 1' },
    P(T('after')),
  ]);
  assert.deepEqual(markdown('~~~\nplain\n~~~'), [{ t: 'code', lang: '', text: 'plain' }]);
  assert.deepEqual(markdown('````\n```\ninner\n```\n````'), [{ t: 'code', lang: '', text: '```\ninner\n```' }]);
  // markup inside a fence is not parsed
  assert.deepEqual(markdown('```\n# no *heading*\n```'), [{ t: 'code', lang: '', text: '# no *heading*' }]);
});

test('an unclosed fence runs to the end of the text', () => {
  assert.deepEqual(markdown('```js\nlet a = 1;\n\nlet b = 2;'), [
    { t: 'code', lang: 'js', text: 'let a = 1;\n\nlet b = 2;' },
  ]);
});

test('lists, nested and ordered', () => {
  assert.deepEqual(markdown('- one\n- two'), [
    { t: 'list', ordered: false, start: 1, items: [
      { task: null, c: [P(T('one'))] },
      { task: null, c: [P(T('two'))] },
    ] },
  ]);
  assert.deepEqual(markdown('3. three\n4. four'), [
    { t: 'list', ordered: true, start: 3, items: [
      { task: null, c: [P(T('three'))] },
      { task: null, c: [P(T('four'))] },
    ] },
  ]);
  assert.deepEqual(markdown('- a\n  - b\n    - c\n- d'), [
    { t: 'list', ordered: false, start: 1, items: [
      { task: null, c: [P(T('a')), { t: 'list', ordered: false, start: 1, items: [
        { task: null, c: [P(T('b')), { t: 'list', ordered: false, start: 1, items: [
          { task: null, c: [P(T('c'))] },
        ] }] },
      ] }] },
      { task: null, c: [P(T('d'))] },
    ] },
  ]);
  // an ordered list holding a bullet list indented under its number
  const r = markdown('1. step\n   - sub\n2. next');
  assert.equal(r.length, 1);
  assert.equal(r[0].items.length, 2);
  assert.equal(r[0].items[0].c[1].t, 'list');
  // blank lines between items keep one list; a different kind starts another
  assert.equal(markdown('- a\n\n- b').length, 1);
  assert.equal(markdown('- a\n1. b').length, 2);
});

test('task lists', () => {
  assert.deepEqual(markdown('- [ ] todo\n- [x] done\n- [X] also\n- plain'), [
    { t: 'list', ordered: false, start: 1, items: [
      { task: false, c: [P(T('todo'))] },
      { task: true, c: [P(T('done'))] },
      { task: true, c: [P(T('also'))] },
      { task: null, c: [P(T('plain'))] },
    ] },
  ]);
});

test('a fence inside a list item stays in the item', () => {
  const r = markdown('1. run it:\n\n   ```sh\n   make test\n\n   make ship\n   ```\n2. done');
  assert.equal(r.length, 1);
  assert.equal(r[0].items.length, 2);
  assert.deepEqual(r[0].items[0].c[1], { t: 'code', lang: 'sh', text: 'make test\n\nmake ship' });
});

test('block quotes, nested', () => {
  assert.deepEqual(markdown('> quoted\n> more\n\nafter'), [
    { t: 'quote', c: [P(T('quoted'), { t: 'br' }, T('more'))] },
    P(T('after')),
  ]);
  assert.deepEqual(markdown('> a\n>\n> > b'), [
    { t: 'quote', c: [P(T('a')), { t: 'quote', c: [P(T('b'))] }] },
  ]);
});

test('horizontal rules', () => {
  for (const s of ['---', '***', '___', '- - -', '*****']) assert.deepEqual(markdown(s), [{ t: 'hr' }], s);
  assert.deepEqual(markdown('a\n\n---\n\nb'), [P(T('a')), { t: 'hr' }, P(T('b'))]);
});

test('tables, with alignment and inline code', () => {
  const r = markdown('| name | n | note |\n|:--|--:|:-:|\n| `x` | 1 | **ok** |\n| y | 2 | a \\| b |');
  assert.deepEqual(r, [{
    t: 'table',
    align: ['left', 'right', 'center'],
    head: [[T('name')], [T('n')], [T('note')]],
    rows: [
      [[{ t: 'code', v: 'x' }], [T('1')], [{ t: 'b', c: [T('ok')] }]],
      [[T('y')], [T('2')], [T('a | b')]],
    ],
  }]);
  // no outer pipes; a short row is padded
  assert.deepEqual(markdown('a | b\n--- | ---\n1 |'), [{
    t: 'table', align: [null, null],
    head: [[T('a')], [T('b')]],
    rows: [[[T('1')], []]],
  }]);
});

test('a malformed table is a paragraph, nothing lost', () => {
  const r = markdown('| a | b | c |\n|---|---|\n| 1 | 2 | 3 |');
  assert.ok(r.every((b) => b.t === 'p'));
  assert.ok(flat(r).includes('3'));
});

test('inline: bold, italic, strike, code, nesting', () => {
  assert.deepEqual(markdown('**b** *i* _j_ __c__ ~~s~~ `k`'), [P(
    { t: 'b', c: [T('b')] }, T(' '), { t: 'i', c: [T('i')] }, T(' '), { t: 'i', c: [T('j')] }, T(' '),
    { t: 'b', c: [T('c')] }, T(' '), { t: 's', c: [T('s')] }, T(' '), { t: 'code', v: 'k' },
  )]);
  assert.deepEqual(markdown('***both***'), [P({ t: 'i', c: [{ t: 'b', c: [T('both')] }] })]);
  assert.deepEqual(markdown('**bold *and italic* too**'), [P(
    { t: 'b', c: [T('bold '), { t: 'i', c: [T('and italic')] }, T(' too')] },
  )]);
  assert.deepEqual(markdown('``a ` b``'), [P({ t: 'code', v: 'a ` b' })]);
  assert.deepEqual(markdown('`*not em*`'), [P({ t: 'code', v: '*not em*' })]);
  // unmatched delimiters stay text
  assert.deepEqual(markdown('2 * 3 * 4'), [P(T('2 * 3 * 4'))]);
  assert.deepEqual(markdown('a **b'), [P(T('a **b'))]);
  assert.deepEqual(markdown('`open'), [P(T('`open'))]);
});

test('an underscore inside a word is not emphasis', () => {
  assert.deepEqual(markdown('use snake_case_name here'), [P(T('use snake_case_name here'))]);
  assert.deepEqual(markdown('__init__ and a_b_'), [P({ t: 'b', c: [T('init')] }, T(' and a_b_'))]);
});

test('backslash escapes', () => {
  assert.deepEqual(markdown('\\*lit\\* a\\b'), [P(T('*lit* a\\b'))]);
});

test('links', () => {
  assert.deepEqual(markdown('see [the docs](https://example.com/a?b=1) now'), [P(
    T('see '), { t: 'a', href: 'https://example.com/a?b=1', c: [T('the docs')] }, T(' now'),
  )]);
  assert.deepEqual(markdown('[`code` **x**](http://example.com/(p))'), [P(
    { t: 'a', href: 'http://example.com/(p)', c: [{ t: 'code', v: 'code' }, T(' '), { t: 'b', c: [T('x')] }] },
  )]);
  assert.deepEqual(markdown('[t](https://example.com "A title")'), [P(
    { t: 'a', href: 'https://example.com', c: [T('t')] },
  )]);
});

test('bare http(s) addresses become links without trailing punctuation', () => {
  assert.deepEqual(markdown('go to https://example.com/x.'), [P(
    T('go to '), { t: 'a', href: 'https://example.com/x', c: [T('https://example.com/x')] }, T('.'),
  )]);
  assert.deepEqual(markdown('(see http://example.com/a/b?c=d), ok'), [P(
    T('(see '), { t: 'a', href: 'http://example.com/a/b?c=d', c: [T('http://example.com/a/b?c=d')] }, T('), ok'),
  )]);
  assert.deepEqual(markdown('x https://example.com/a;:!?'), [P(
    T('x '), { t: 'a', href: 'https://example.com/a', c: [T('https://example.com/a')] }, T(';:!?'),
  )]);
  // not inside a word, not a bare scheme, not inside a link label
  assert.deepEqual(markdown('nothttps://example.com'), [P(T('nothttps://example.com'))]);
  assert.deepEqual(markdown('https:// alone'), [P(T('https:// alone'))]);
  const r = markdown('[https://example.com](https://example.org)');
  assert.deepEqual(r, [P({ t: 'a', href: 'https://example.org', c: [T('https://example.com')] })]);
  // emphasis around an address does not swallow its closer
  assert.deepEqual(markdown('**https://example.com**'), [P(
    { t: 'b', c: [{ t: 'a', href: 'https://example.com', c: [T('https://example.com')] }] },
  )]);
});

test('a link whose scheme is not http or https becomes its source text', () => {
  for (const href of ['javascript:alert(1)', 'data:text/html,z', 'ftp://example.com', '/relative', 'mailto:a@example.com', 'HTTPX://example.com']) {
    const r = markdown(`[label](${href})`);
    assert.ok(!JSON.stringify(r).includes('"href"'), href);
    assert.equal(flat(r).trim(), `[label](${href})`);
  }
  // text on both sides of the link appears once, in place
  assert.deepEqual(markdown('see the docs [x](ftp://a.com) for more'), [P(T('see the docs [x](ftp://a.com) for more'))]);
  assert.deepEqual(markdown('a **b [x](javascript:1) c** d'), [P(
    T('a '), { t: 'b', c: [T('b [x](javascript:1) c')] }, T(' d'),
  )]);
  assert.deepEqual(markdown('mail [m](mailto:a@example.com) now'), [P(T('mail [m](mailto:a@example.com) now'))]);
  assert.deepEqual(markdown('go to [r](/docs/x) then'), [P(T('go to [r](/docs/x) then'))]);
  assert.deepEqual(markdown('one [a](ftp://a.com) two [b](/b) three'), [P(T('one [a](ftp://a.com) two [b](/b) three'))]);
  assert.deepEqual(markdown('one [a](ftp://a.com) two [b](https://example.com/b) three'), [P(
    T('one [a](ftp://a.com) two '), { t: 'a', href: 'https://example.com/b', c: [T('b')] }, T(' three'),
  )]);
  // the scheme test is case-insensitive for the real ones
  assert.equal(markdown('[l](HTTPS://example.com)')[0].c[0].t, 'a');
});

test('HTML tags are ordinary text', () => {
  assert.deepEqual(markdown('a <b>bold</b> <script>x</script>'), [P(T('a <b>bold</b> <script>x</script>'))]);
  assert.deepEqual(markdown('<div>\nhi\n</div>'), [P(T('<div>'), { t: 'br' }, T('hi'), { t: 'br' }, T('</div>'))]);
});

test('hostile input stays text', () => {
  const s = JSON.stringify(markdown('<img src=x onerror=alert(1)> [x](javascript:alert(1)) [y](data:text/html,z)'));
  assert.ok(!s.includes('"href"'));
  assert.ok(s.includes('<img src=x onerror=alert(1)>'));
});

test('nesting stops at 20 levels, the rest is text', () => {
  const q = markdown('> '.repeat(40) + 'deepest');
  assert.ok(depth(q) <= 24, 'quote depth ' + depth(q));
  assert.ok(flat(q).includes('deepest'));
  const l = markdown('- '.repeat(40) + 'bottom');
  assert.ok(depth(l) <= 48, 'list depth ' + depth(l));
  assert.ok(flat(l).includes('bottom'));
  const kinds = [['*', '*'], ['__', '__'], ['~~', '~~']];
  let open = '', close = '';
  for (let i = 0; i < 45; i++) { const [o, c] = kinds[i % 3]; open += o + 'w '; close = ' w' + c + close; }
  const e = markdown(open + 'END' + close);
  assert.ok(depth(e) <= 24, 'emphasis depth ' + depth(e));
  assert.ok(flat(e).includes('END'));
});

const SAMPLES = [
  '## Plan\n\nThree things matter:\n\n1. Parse the *transcript* first.\n   - Keep `blocks` small\n   - Never build HTML from text\n2. Render with **textContent**.\n   1. Headings\n   2. Lists\n3. Ship it.',
  'Results by tool:\n\n| Tool | Calls | Notes |\n|------|------:|-------|\n| `grep` | 12 | fast |\n| `read` | 40 | cached `hits` |\n\nSee https://example.com/report for the full table.',
  '1. Build the binary:\n\n   ```bash\n   go build ./cmd/widget\n   ./widget --version\n   ```\n\n2. Check the output matches the release notes.\n3. Tag the commit.',
  '# Release notes\n\n## What *changed* in **version two**\n\n### Fixes\n\nThe ~~old~~ parser handled snake_case_names badly; it now keeps them.',
  '- [x] write the parser\n- [ ] write the renderer\n- [ ] ask for review\n  - [x] sketch the layout',
  '| alpha | beta | gamma |\n|-------|------|\n| one | two | three |\n\nThat table lost a column, but the words remain.',
  '> Careful: the cache is cold.\n> Rebuild before measuring.\n\nAnd then, plainly, the next paragraph continues here\nacross two lines, with a [link](https://example.com/docs) and `inline code`.',
  'Before the link [odd](ftp://files.example.com/x) and after it, **bold [rel](/relative/path) tail** end.',
  'Final summary\n\n---\n\nEverything above passed; nothing else is pending.\n\n```\nunclosed fence with words inside',
];

// hrefExtra: a link's href is also counted by flat, so words that sit in a
// link's address may legitimately appear once more than in the visible text.
const hrefExtra = (src, w) => (src.match(/https?:\/\/[^\s)]*/g) || []).filter((u) => u.includes(w)).length;

test('no text is lost', () => {
  for (const src of SAMPLES) {
    // every word appears in the parse exactly as often as in the source
    const count = (text) => {
      const m = new Map();
      for (const w of text.match(/[A-Za-z0-9]{3,}/g) || []) m.set(w, (m.get(w) || 0) + 1);
      return m;
    };
    const want = count(src), got = count(flat(markdown(src)));
    for (const [w, c] of want) assert.ok((got.get(w) || 0) >= c, 'lost ' + w);
    for (const [w, c] of got) if (want.has(w)) assert.ok(c <= want.get(w) + hrefExtra(src, w), 'repeated ' + w);
  }
});

test('long input is quick', () => {
  for (const src of ['*'.repeat(50000), '['.repeat(50000), '`'.repeat(50001), 'a'.repeat(50000), '> '.repeat(25000)]) {
    const t = performance.now(); markdown(src); assert.ok(performance.now() - t < 500);
  }
});

test('other long and hostile shapes stay quick', () => {
  const shapes = [
    '- '.repeat(25000), '[a](' .repeat(12500), '[a](<'.repeat(10000), '*a'.repeat(25000), '*_'.repeat(25000),
    '`a``'.repeat(12500), '| a '.repeat(10000) + '\n' + '|-'.repeat(10000), '\n'.repeat(50000),
    '- a\n\n\n'.repeat(1) + '\n'.repeat(50000) + '- b', 'x\n'.repeat(25000), '[a ['.repeat(12500) + ']',
    'https://'.repeat(6000), '- a\n'.repeat(12500), '```\n'.repeat(12500), '# a\n'.repeat(12500),
    '~~a '.repeat(12500), '_a*'.repeat(16000),
  ];
  for (const src of shapes) {
    const t = performance.now(); markdown(src); assert.ok(performance.now() - t < 500, src.slice(0, 12));
  }
});

test('non-strings do not throw', () => {
  assert.deepEqual(markdown(undefined), []);
  assert.deepEqual(markdown(null), []);
});

// ---- conversation logic ----
// Pure functions over invented transcript pages: no DOM, no clock.

const frozen = (x) => { // deep-freeze, so a mutation throws (the test files are modules, so strict)
  if (x && typeof x === 'object' && !Object.isFrozen(x)) { Object.freeze(x); Object.values(x).forEach(frozen); }
  return x;
};
const pr = (id, text) => ({ id, kind: 'prompt', text });
const tx = (id, text) => ({ id, kind: 'text', text });
const tl = (id, tool, text) => ({ id, kind: 'tool', tool, text });
const qn = (id, tool_id, answer) => ({ id, kind: 'question', tool_id, qa: [{ question: 'Which?', ...(answer ? { answer } : {}) }] });
const pl = (id, tool_id, text) => ({ id, kind: 'plan', tool_id, text });
const pg = (o) => ({ id: 'c1', rev: 100, start: 0, more: false, items: [], ...o });
const ids = (cv) => cv.items.map((i) => i.id);

test('create starts empty and named', () => {
  assert.deepEqual(create('alpha'), { name: 'alpha', id: '', rev: 0, start: 0, more: false, items: [], open: [], queued: [] });
});

test('apply: a first load takes the whole page', () => {
  const cv = frozen(create('alpha'));
  const page = frozen(pg({ rev: 40, start: 10, more: true, items: [pr('10-0', 'hi'), tx('20-0', 'yo')], open: ['t1'], queued: ['later'] }));
  assert.deepEqual(apply(cv, { name: 'alpha', id: '' }, page), {
    name: 'alpha', id: 'c1', rev: 40, start: 10, more: true, items: [pr('10-0', 'hi'), tx('20-0', 'yo')], open: ['t1'], queued: ['later'],
  });
});

test('apply: missing optional fields read as empty', () => {
  const out = apply(create('alpha'), { name: 'alpha', id: '' }, { id: 'c1', rev: 5, start: 0, more: false, items: [{ id: '1-0', kind: 'tool', tool: 'Read' }] });
  assert.deepEqual(out.open, []);
  assert.deepEqual(out.queued, []);
  assert.deepEqual(out.items, [{ id: '1-0', kind: 'tool', tool: 'Read' }]);
});

test('apply: an answer for another session changes nothing', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ items: [pr('1-0', 'a')] })));
  const late = pg({ id: 'c9', reset: true, items: [pr('2-0', 'zzz')] });
  assert.equal(apply(cv, { name: 'beta', id: 'c1', after: 100 }, late), cv);
});

test('apply: a late before after /clear is ignored, even carrying reset', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ id: 'c2', rev: 7, items: [pr('5-0', 'new')] })));
  const late = frozen(pg({ id: 'c1', reset: true, start: 0, items: [pr('1-0', 'old')] }));
  assert.equal(apply(cv, { name: 'alpha', id: 'c1', before: 5 }, late), cv);
});

test('apply: reset or a new id replaces everything on an after answer', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ items: [pr('1-0', 'a')], open: ['t'], queued: ['q'] })));
  const r = apply(cv, { name: 'alpha', id: 'c1', after: 100 }, frozen(pg({ reset: true, rev: 9, start: 3, more: true, items: [tx('3-0', 'b')] })));
  assert.deepEqual(r, { name: 'alpha', id: 'c1', rev: 9, start: 3, more: true, items: [tx('3-0', 'b')], open: [], queued: [] });
  const n = apply(cv, { name: 'alpha', id: 'c1', after: 100 }, frozen(pg({ id: 'c2', rev: 2, items: [tx('2-0', 'c')] })));
  assert.equal(n.id, 'c2');
  assert.deepEqual(ids(n), ['2-0']);
});

test('apply: an empty id means no conversation and empties the view', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ items: [pr('1-0', 'a')] })));
  assert.deepEqual(apply(cv, { name: 'alpha', id: 'c1', after: 100 }, { id: '', rev: 0, start: 0, more: false, items: [] }), create('alpha'));
});

test('apply: after appends, skips held ids, and leaves start and more alone', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ rev: 10, start: 4, more: true, items: [pr('4-0', 'a'), tx('9-0', 'b')], open: ['t1'], queued: ['q1'] })));
  const r = apply(cv, { name: 'alpha', id: 'c1', after: 10 }, frozen(pg({ rev: 30, start: 0, more: false, items: [tx('9-0', 'b'), tx('20-0', 'c')], open: [], queued: ['q2'] })));
  assert.deepEqual(ids(r), ['4-0', '9-0', '20-0']);
  assert.equal(r.rev, 30);
  assert.equal(r.start, 4);
  assert.equal(r.more, true);
  assert.deepEqual(r.open, []);
  assert.deepEqual(r.queued, ['q2']);
});

test('apply: before prepends, skips held ids, and leaves rev, open and queued alone', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ rev: 50, start: 20, more: true, items: [pr('20-0', 'a'), tx('30-0', 'b')], open: ['t1'], queued: ['q1'] })));
  const r = apply(cv, { name: 'alpha', id: 'c1', before: 20 }, frozen(pg({ rev: 99, start: 5, more: false, items: [pr('5-0', 'x'), tx('20-0', 'a')], open: ['zz'], queued: ['zz'] })));
  assert.deepEqual(ids(r), ['5-0', '20-0', '30-0']);
  assert.equal(r.rev, 50);
  assert.equal(r.start, 5);
  assert.equal(r.more, false);
  assert.deepEqual(r.open, ['t1']);
  assert.deepEqual(r.queued, ['q1']);
});

test('apply: a newer question wins over a held one with the same tool_id, in its place and id', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ items: [pr('1-0', 'a'), qn('2-0', 'tq'), tx('3-0', 'b')] })));
  const r = apply(cv, { name: 'alpha', id: 'c1', after: 100 }, frozen(pg({ rev: 200, items: [qn('8-0', 'tq', 'Red'), tx('9-0', 'c')] })));
  assert.deepEqual(r.items, [pr('1-0', 'a'), { ...qn('2-0', 'tq', 'Red') }, tx('3-0', 'b'), tx('9-0', 'c')]);
});

test('apply: a newer question wins even when its answer text is empty', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ items: [qn('2-0', 'tq', 'Red')] })));
  const r = apply(cv, { name: 'alpha', id: 'c1', after: 100 }, frozen(pg({ rev: 200, items: [qn('8-0', 'tq')] })));
  assert.equal(r.items.length, 1);
  assert.equal(r.items[0].id, '2-0');
  assert.equal(r.items[0].qa[0].answer, undefined);
});

test('apply: before keeps the held newer question, at the older copy\'s place and id', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ start: 20, more: true, items: [tx('20-0', 'k'), qn('25-0', 'tq', 'Red'), tx('30-0', 'b')] })));
  const r = apply(cv, { name: 'alpha', id: 'c1', before: 20 }, frozen(pg({ start: 5, items: [pr('5-0', 'a'), qn('6-0', 'tq'), tx('7-0', 'm')] })));
  assert.deepEqual(r.items, [pr('5-0', 'a'), { ...qn('6-0', 'tq', 'Red') }, tx('7-0', 'm'), tx('20-0', 'k'), tx('30-0', 'b')]);
});

test('apply: does not mutate its inputs', () => {
  const cv = frozen(apply(create('alpha'), { name: 'alpha', id: '' }, pg({ items: [qn('2-0', 'tq')], open: ['tq'] })));
  const page = frozen(pg({ rev: 200, items: [qn('8-0', 'tq', 'Red'), tx('9-0', 'c')], open: [], queued: ['q'] }));
  assert.doesNotThrow(() => apply(cv, { name: 'alpha', id: 'c1', after: 100 }, page));
  assert.doesNotThrow(() => apply(cv, { name: 'alpha', id: 'c1', before: 2 }, page));
});

test('rows: consecutive tools fold into one row, id of the first, so an open run stays open', () => {
  const items = frozen([pr('1-0', 'go'), tl('2-0', 'Read', 'a.go'), tl('2-1', 'Edit', 'a.go'), tx('3-0', 'done')]);
  const out = rows(items);
  assert.deepEqual(out.map((r) => [r.id, r.kind]), [['1-0', 'prompt'], ['2-0', 'tools'], ['3-0', 'text']]);
  assert.deepEqual(out[0].item, items[0]);
  assert.deepEqual(out[1].items, [items[1], items[2]]);
  const grown = rows([...items.slice(0, 3), tl('2-2', 'Bash', 'ls'), items[3]]);
  assert.equal(grown[1].id, '2-0');
  assert.equal(grown[1].items.length, 3);
});

test('rows: labels count steps and name distinct tools in first-seen order', () => {
  assert.equal(rows([tl('1-0', 'Read')])[0].label, '1 step · Read');
  const six = [tl('1-0', 'Read'), tl('1-1', 'Edit'), tl('1-2', 'Read'), tl('1-3', 'Bash'), tl('1-4', 'Edit'), tl('1-5', 'Bash')];
  assert.equal(rows(six)[0].label, '6 steps · Read, Edit, Bash');
});

test('rows: past four distinct names the label ends in an ellipsis', () => {
  const five = ['A', 'B', 'C', 'D', 'E'].map((n, i) => tl('1-' + i, n));
  assert.equal(rows(five)[0].label, '5 steps · A, B, C, D, …');
  const four = ['A', 'B', 'C', 'D'].map((n, i) => tl('1-' + i, n));
  assert.equal(rows(four)[0].label, '4 steps · A, B, C, D');
});

test('rows: hidden ids are not drawn, and a missing hidden set draws all', () => {
  const items = frozen([pr('1-0', 'a'), qn('2-0', 'tq'), tx('3-0', 'b')]);
  assert.deepEqual(rows(items, new Set(['2-0'])).map((r) => r.id), ['1-0', '3-0']);
  assert.deepEqual(rows(items).map((r) => r.id), ['1-0', '2-0', '3-0']);
  assert.deepEqual(rows([]), []);
});

test('rows: /color is not drawn and does not split a tool run', () => {
  const p = (id, text, from) => ({ id, kind: 'prompt', text, ...(from ? { from } : {}) });
  const t = (id) => ({ id, kind: 'tool', tool: 'Bash' });
  assert.deepEqual(rows([p('1-0', '/color purple'), p('2-0', '/color'), p('3-0', '/color red\n')]), []);
  assert.deepEqual(rows([t('1-0'), p('2-0', '/color red'), t('3-0')]).map((r) => r.items.length), [2]);
  // Anything else that mentions it is a message like any other.
  const kept = [p('1-0', '/colors'), p('2-0', '/color is broken here'), p('3-0', 'use /color red'),
    p('4-0', '/color red', 'sess'), p('5-0', '/review'), { id: '6-0', kind: 'text', text: '/color red' }];
  assert.deepEqual(rows(kept).map((r) => r.id), kept.map((i) => i.id));
});

test('settlePending: a /color sent from the page still settles, though it is not drawn', () => {
  const cv = { ...create('s'), id: 'c', rev: 20, items: [{ id: '10-0', kind: 'prompt', text: '/color red' }] };
  const sent = { key: 1, name: 's', text: '/color red', id: 'c', rev: 5, state: 'sent', at: 0 };
  assert.equal(settlePending([sent], cv, 1000)[0].state, 'seen');
  assert.deepEqual(rows(cv.items), []);
});

test('heldBack: while a dialog is open, the open question and plan items', () => {
  const cv = frozen({ ...create('a'), open: ['tq', 'tp'], items: [qn('1-0', 'tq'), pl('2-0', 'tp', 'x'), qn('3-0', 'old'), tx('4-0', 'k')] });
  assert.deepEqual([...heldBack(cv, true)].sort(), ['1-0', '2-0']);
  assert.equal(heldBack(cv, true) instanceof Set, true);
});

test('heldBack: nothing when no dialog is open', () => {
  const cv = frozen({ ...create('a'), open: ['tq'], items: [qn('1-0', 'tq')] });
  assert.equal(heldBack(cv, false).size, 0);
});

test('openPlan: the open plan\'s text, empty when none or empty', () => {
  const cv = (open, items) => frozen({ ...create('a'), open, items });
  assert.equal(openPlan(cv(['tp'], [pl('1-0', 'tp', '# Steps\n1. go')])), '# Steps\n1. go');
  assert.equal(openPlan(cv([], [pl('1-0', 'tp', 'x')])), '');
  assert.equal(openPlan(cv(['tp'], [pl('1-0', 'tp')])), '');
  assert.equal(openPlan(cv(['tp'], [pl('1-0', 'other', 'x')])), '');
  assert.equal(openPlan(cv(['t1', 't2'], [pl('1-0', 't1', 'old'), pl('2-0', 't2', 'newer')])), 'newer');
});

const inp = (o) => ({ name: 'alpha', loaded: true, blocked: '', dialog: false, focus: null, hasConvo: true, ...o });
const ask = { kind: 'ask', text: 'Which?', options: [{ n: 1, label: 'Red' }] };
const permit = { kind: 'permit', text: 'Run?', block: 'go test ./...' };

test('pickView: chat when nothing is wrong', () => {
  assert.deepEqual(pickView(null, inp()), { name: 'alpha', view: 'chat', reason: '', manual: null, misses: 0 });
});

test('pickView: blocked gives the terminal at once', () => {
  const r = pickView(null, inp({ blocked: "on Claude Code's account dialog" }));
  assert.equal(r.reason, 'blocked');
  assert.equal(r.view, 'term');
});

test('pickView: a dialog with options or a block is readable', () => {
  assert.equal(pickView(null, inp({ dialog: true, focus: ask })).reason, '');
  assert.equal(pickView(null, inp({ dialog: true, focus: permit })).reason, '');
});

test('pickView: unreadable needs two polls in a row', () => {
  const a = pickView(null, inp({ dialog: true, focus: null }));
  assert.deepEqual([a.reason, a.view, a.misses], ['', 'chat', 1]);
  const b = pickView(a, inp({ dialog: true, focus: null }));
  assert.deepEqual([b.reason, b.view, b.misses], ['unreadable', 'term', 2]);
});

test('pickView: one unreadable poll between two good ones stays chat', () => {
  let r = pickView(null, inp({ dialog: true, focus: ask }));
  r = pickView(r, inp({ dialog: true, focus: null }));
  assert.equal(r.view, 'chat');
  r = pickView(r, inp({ dialog: true, focus: ask }));
  assert.deepEqual([r.view, r.misses], ['chat', 0]);
  r = pickView(r, inp({ dialog: true, focus: null }));
  assert.equal(r.view, 'chat');
});

test('pickView: a message focus, or none, with a dialog open is unreadable; one without block or options too', () => {
  for (const focus of [undefined, { kind: 'message', text: 'hello' }, { kind: 'dialog', text: 'x' }, { kind: 'ask', text: 'x', options: [] }]) {
    let r = pickView(null, inp({ dialog: true, focus }));
    r = pickView(r, inp({ dialog: true, focus }));
    assert.equal(r.reason, 'unreadable', JSON.stringify(focus));
  }
});

test('pickView: no dialog means focus is never unreadable', () => {
  let r = pickView(null, inp({ focus: { kind: 'message', text: 'hi' } }));
  r = pickView(r, inp({ focus: { kind: 'message', text: 'hi' } }));
  assert.equal(r.reason, '');
});

test('pickView: no conversation gives the terminal', () => {
  const r = pickView(null, inp({ hasConvo: false }));
  assert.deepEqual([r.reason, r.view], ['none', 'term']);
});

test('pickView: reasons rank blocked, then unreadable, then none', () => {
  let r = pickView(null, inp({ hasConvo: false, dialog: true }));
  r = pickView(r, inp({ hasConvo: false, dialog: true }));
  assert.equal(r.reason, 'unreadable');
  assert.equal(pickView(r, inp({ hasConvo: false, dialog: true, blocked: 'x' })).reason, 'blocked');
});

test('pickView: before loaded there is no reason and no unreadable count', () => {
  const r = pickView(null, inp({ loaded: false, blocked: 'x', hasConvo: false, dialog: true }));
  assert.deepEqual(r, { name: 'alpha', view: 'chat', reason: '', manual: null, misses: 0 });
});

test('pickView: a manual choice holds while the reason stays', () => {
  let r = pickView(null, inp({ hasConvo: false }));
  r = setManual(r, 'chat');
  assert.equal(r.view, 'chat');
  r = pickView(r, inp({ hasConvo: false }));
  assert.deepEqual([r.view, r.manual, r.reason], ['chat', 'chat', 'none']);
});

test('pickView: a manual choice holds with no reason at all', () => {
  const r = pickView(setManual(pickView(null, inp()), 'term'), inp());
  assert.deepEqual([r.view, r.manual], ['term', 'term']);
});

test('pickView: a reason that was not there before clears manual', () => {
  let r = setManual(pickView(null, inp()), 'term');
  r = pickView(r, inp({ blocked: 'x' }));
  assert.deepEqual([r.view, r.manual, r.reason], ['term', null, 'blocked']);
  r = setManual(r, 'chat');
  r = pickView(r, inp({ hasConvo: false }));
  assert.deepEqual([r.manual, r.reason], [null, 'none']);
});

test('pickView: a new name starts over', () => {
  const prev = frozen(setManual(pickView(pickView(null, inp({ dialog: true })), inp({ dialog: true })), 'chat'));
  const r = pickView(prev, inp({ name: 'beta', dialog: true }));
  assert.deepEqual(r, { name: 'beta', view: 'chat', reason: '', manual: null, misses: 1 });
});

test('setManual: records the choice and shows it, leaving the rest', () => {
  const prev = frozen({ name: 'a', view: 'term', reason: 'none', manual: null, misses: 0 });
  assert.deepEqual(setManual(prev, 'chat'), { name: 'a', view: 'chat', reason: 'none', manual: 'chat', misses: 0 });
});

const ent = (o) => ({ name: 'alpha', text: 'run the tests', id: 'c1', rev: 100, state: 'sending', at: 1000, ...o });
const cvOf = (o) => frozen({ ...create('alpha'), id: 'c1', ...o });
// shown is what the page draws of a result, every session's.
const shown = (r) => r.filter((p) => shownSends(r, p.name).includes(p));

test('settlePending: stays while nothing matches', () => {
  const p = frozen([ent()]);
  assert.deepEqual(settlePending(p, cvOf({ items: [pr('50-0', 'run the tests')] }), 2000), p);
});

test('settlePending: a prompt past rev with the same text settles it, whitespace collapsed', () => {
  const p = frozen([ent({ text: '  run   the\ntests ' })]);
  const r = settlePending(p, cvOf({ items: [pr('150-0', 'run the  tests')] }), 2000);
  assert.deepEqual(shown(r), []);
  assert.deepEqual([r[0].state, r[0].seen], ['seen', { id: 'c1', off: 150 }]);
});

test('settlePending: a prompt at or below rev does not settle it', () => {
  const p = frozen([ent()]);
  assert.equal(shown(settlePending(p, cvOf({ items: [pr('100-0', 'run the tests')] }), 2000)).length, 1);
});

test('settlePending: in another transcript than it was sent from, rev says nothing', () => {
  const p = frozen([ent({ text: '/clear' })]);
  assert.deepEqual(shown(settlePending(p, cvOf({ id: 'c2', items: [pr('5-0', '/clear')] }), 2000)), []);
  assert.equal(shown(settlePending(p, cvOf({ id: 'c2', items: [pr('5-0', 'other')] }), 2000)).length, 1);
});

test('settlePending: only prompts settle; other kinds with the same text do not', () => {
  const p = frozen([ent()]);
  assert.equal(shown(settlePending(p, cvOf({ items: [tx('150-0', 'run the tests')] }), 2000)).length, 1);
});

test('settlePending: a queued message with the same text hides it, at any rev, until it leaves the queue', () => {
  const p = frozen([ent({ state: 'sent' })]);
  const q = settlePending(p, cvOf({ queued: ['run the tests'] }), 2000);
  assert.deepEqual(shown(q), []);
  // Still queued long after: never unconfirmed while it waits.
  assert.deepEqual(shown(settlePending(frozen(q), cvOf({ queued: ['run the tests'] }), 60000)), []);
  // Its prompt turns up: seen.
  assert.equal(settlePending(frozen(q), cvOf({ items: [pr('150-0', 'run the tests')] }), 60000)[0].state, 'seen');
  // Out of the queue with no prompt: drawn again, and its 30 s start over, so
  // it is not flagged in the moment before its prompt is written.
  const back = settlePending(frozen(q), cvOf(), 60000);
  assert.deepEqual(shown(back).map((x) => [x.state, x.at]), [['sent', 60000]]);
  assert.equal(settlePending(frozen(back), cvOf(), 89999)[0].state, 'sent');
  assert.equal(settlePending(frozen(back), cvOf({ items: [pr('150-0', 'run the tests')] }), 89999)[0].state, 'seen');
  // Pulled back for good: not seen 30 s after it left the queue.
  assert.deepEqual(shown(settlePending(frozen(back), cvOf(), 90000)).map((x) => x.state), ['unconfirmed']);
  // An unloaded conversation says nothing: it stays queued.
  assert.deepEqual(shown(settlePending(frozen(q), frozen(create('alpha')), 60000)), []);
});

test('settlePending: an unconfirmed entry seen in the queue arrived: it is sent again, with 30 s once it leaves', () => {
  // Its POST timed out, so it started unconfirmed; then Claude Code queued it.
  const q = settlePending(frozen([ent({ state: 'unconfirmed' })]), cvOf({ queued: ['run the tests'] }), 2000);
  assert.deepEqual([q[0].state, q[0].queued], ['sent', true]);
  assert.deepEqual(shown(q), []);
  // Out of the queue with no prompt: sent, not "Not seen", for 30 s more.
  const back = settlePending(frozen(q), cvOf(), 60000);
  assert.deepEqual(shown(back).map((x) => [x.state, x.at]), [['sent', 60000]]);
  assert.equal(settlePending(frozen(back), cvOf(), 89999)[0].state, 'sent');
  assert.equal(settlePending(frozen(back), cvOf(), 90000)[0].state, 'unconfirmed');
  // Queued again while unconfirmed and still marked queued (pendSettle ran
  // after the match): it leaves the queue as sent.
  const late = frozen([ent({ state: 'unconfirmed', queued: true })]);
  assert.deepEqual(settlePending(late, cvOf(), 60000).map((x) => [x.state, x.at, x.queued]), [['sent', 60000, undefined]]);
});

test('settlePending: with keepQueued, a queued entry with no prompt for it stays queued, however old', () => {
  const q = settlePending(frozen([ent({ state: 'sent', at: 1000 })]), cvOf({ queued: ['run the tests'] }), 2000);
  assert.equal(q[0].queued, true);
  // The transcript being left, its queue emptied: 60 s on it is still queued
  // and sent, not unconfirmed, and not drawn.
  const kept = settlePending(frozen(q), cvOf({ queued: [] }), 61000, { keepQueued: true });
  assert.deepEqual(kept, q);
  assert.deepEqual(shown(kept), []);
  // Its prompt in that transcript still settles it.
  assert.equal(settlePending(frozen(q), cvOf({ items: [pr('150-0', 'run the tests')] }), 61000, { keepQueued: true })[0].state, 'seen');
  // Without the option it leaves the queue.
  assert.equal(settlePending(frozen(q), cvOf({ queued: [] }), 61000)[0].queued, undefined);
});

test('settlePending: queued text is compared as the server lists it, trimmed and cut to 500 code points', () => {
  const long = 'x'.repeat(700);
  const p = frozen([ent({ text: long })]);
  assert.deepEqual(shown(settlePending(p, cvOf({ queued: ['x'.repeat(500)] }), 2000)), []);
  assert.equal(shown(settlePending(p, cvOf({ queued: ['x'.repeat(499) + 'y'] }), 2000)).length, 1);
  // Emoji are one code point but two UTF-16 units, and the cut comes before
  // whitespace runs are squashed: the server's 500 runes of the trimmed text.
  const text = '  ' + 'a😀   b '.repeat(300) + 'end';
  const server = Array.from(text.trim()).slice(0, 500).join('');
  const e = frozen([ent({ text })]);
  assert.deepEqual(shown(settlePending(e, cvOf({ queued: [server] }), 2000)), []);
  assert.equal(shown(settlePending(e, cvOf({ queued: [Array.from(text.trim()).slice(0, 497).join('') + 'x'] }), 2000)).length, 1);
  // Squashing first and cutting 500 UTF-16 units, as before, would miss it.
  const sq = (s) => s.replace(/\s+/g, ' ').trim();
  assert.notEqual(sq(text).slice(0, 500), sq(server));
});

test('settlePending: a sent entry turns unconfirmed after 30 seconds against its loaded conversation; a sending one never does', () => {
  const sent = frozen([ent({ state: 'sent', at: 1000 })]);
  assert.equal(settlePending(sent, cvOf(), 30999)[0].state, 'sent');
  const late = settlePending(sent, cvOf(), 31000);
  assert.equal(late.length, 1);
  assert.equal(late[0].state, 'unconfirmed');
  assert.equal(late[0].text, 'run the tests');
  const sending = frozen([ent({ state: 'sending', at: 1000 })]);
  assert.equal(settlePending(sending, cvOf(), 10 ** 9)[0].state, 'sending');
});

test('settlePending: a delivered send never turns unconfirmed against an unloaded or other conversation', () => {
  const sent = frozen([ent({ state: 'sent', at: 1000 })]);
  const seen = settlePending(sent, cvOf({ items: [pr('150-0', 'run the tests')] }), 2000);
  assert.equal(seen[0].state, 'seen');
  // 31 s on: a session switched away and back (create(name)), another
  // session's conversation, the page before any: none brings it back.
  for (const cv of [create('alpha'), cvOf({ name: 'beta' }), create(''), cvOf()]) {
    assert.deepEqual(shown(settlePending(frozen(seen), frozen(cv), 32000)), []);
  }
  // Nor is an unmatched sent one judged on a conversation that is not its
  // session's, or not loaded, or not holding where its prompt would be.
  assert.equal(settlePending(sent, frozen(create('alpha')), 32000)[0].state, 'sent');
  assert.equal(settlePending(sent, cvOf({ name: 'beta' }), 32000)[0].state, 'sent');
  assert.equal(settlePending(sent, cvOf({ start: 200, more: true }), 32000)[0].state, 'sent');
  assert.equal(settlePending(sent, cvOf({ start: 50, more: true }), 32000)[0].state, 'unconfirmed');
  // Sent from another transcript (or before one loaded): only one held whole.
  const elsewhere = frozen([ent({ state: 'sent', id: '', rev: -1 })]);
  assert.equal(settlePending(elsewhere, cvOf({ start: 40, more: true }), 32000)[0].state, 'sent');
  assert.equal(settlePending(elsewhere, cvOf(), 32000)[0].state, 'unconfirmed');
});

test('settlePending: a prompt a seen entry took settles no other identical send', () => {
  const p = frozen([ent({ state: 'sent', at: 1 })]);
  const seen = settlePending(p, cvOf({ items: [pr('150-0', 'run the tests')] }), 2000);
  const two = frozen([...seen, ent({ state: 'sent', at: 3 })]);
  const r = settlePending(two, cvOf({ items: [pr('150-0', 'run the tests')] }), 40000);
  assert.deepEqual(r.map((x) => x.state), ['seen', 'unconfirmed']);
});

test('settlePending: an unconfirmed entry settles when its prompt turns up; all but sending go after 10 minutes', () => {
  const p = frozen([ent({ state: 'unconfirmed', at: 1000 })]);
  assert.equal(settlePending(p, cvOf(), 1000 + 599999).length, 1);
  assert.deepEqual(settlePending(p, cvOf(), 1000 + 600000), []);
  assert.deepEqual(shown(settlePending(p, cvOf({ items: [pr('150-0', 'run the tests')] }), 5000)), []);
  for (const state of ['sent', 'seen']) assert.deepEqual(settlePending(frozen([ent({ state })]), cvOf(), 1000 + 600000), []);
  assert.equal(settlePending(frozen([ent({ state: 'sending' })]), cvOf(), 1000 + 600000).length, 1);
});

test('settlePending: at most three unconfirmed entries stay per session, the newest', () => {
  const p = frozen([1, 2, 3, 4].map((n) => ent({ state: 'unconfirmed', at: 1000 + n, text: 't' + n })));
  assert.deepEqual(settlePending(p, cvOf(), 5000).map((x) => x.text), ['t2', 't3', 't4']);
  const mixed = frozen([
    ...[1, 2, 3].map((n) => ent({ state: 'unconfirmed', at: 1000 + n, text: 'a' + n })),
    ...[1, 2].map((n) => ent({ name: 'beta', state: 'unconfirmed', at: 1000 + n, text: 'b' + n })),
    ent({ state: 'seen', at: 1010, text: 'a-seen', seen: { id: 'c1', off: 5 } }),
    ent({ state: 'sent', at: 1011, text: 'a-sent' }),
  ]);
  assert.deepEqual(settlePending(mixed, cvOf(), 5000).map((x) => x.text), ['a1', 'a2', 'a3', 'b1', 'b2', 'a-seen', 'a-sent']);
  // A queued unconfirmed one is not drawn: it neither counts toward the three
  // nor is pushed out by them.
  const withQueued = frozen([
    ent({ state: 'unconfirmed', at: 1001, text: 'q', queued: true }),
    ...[2, 3, 4].map((n) => ent({ state: 'unconfirmed', at: 1000 + n, text: 't' + n })),
  ]);
  assert.deepEqual(settlePending(withQueued, cvOf({ queued: ['q'] }), 5000).map((x) => x.text), ['q', 't2', 't3', 't4']);
});

test('settlePending: two identical messages in a row each settle once', () => {
  const p = frozen([ent({ at: 1 }), ent({ at: 2 })]);
  const one = settlePending(p, cvOf({ items: [pr('150-0', 'run the tests')] }), 2000);
  assert.deepEqual(shown(one), [p[1]]);
  assert.equal(one[0].state, 'seen');
  const two = settlePending(p, cvOf({ items: [pr('150-0', 'run the tests'), pr('160-0', 'run the tests')] }), 2000);
  assert.deepEqual(shown(two), []);
  assert.deepEqual(two.map((x) => x.seen.off), [150, 160]);
  const q = settlePending(p, cvOf({ items: [pr('150-0', 'run the tests')], queued: ['run the tests'] }), 2000);
  assert.deepEqual(shown(q), []);
});

test('settlePending: a late answer for another session settles nothing of this one', () => {
  const p = frozen([ent({ name: 'beta' })]);
  assert.deepEqual(settlePending(p, cvOf({ items: [pr('150-0', 'run the tests')], queued: ['run the tests'] }), 2000), p);
});

test('shownSends: one session\'s sending, sent and unconfirmed entries, not seen or queued ones', () => {
  const p = frozen([ent({ text: 'a' }), ent({ state: 'sent', text: 'b' }), ent({ state: 'unconfirmed', text: 'c' }),
    ent({ state: 'seen', text: 'd' }), ent({ state: 'sent', queued: true, text: 'e' }), ent({ name: 'beta', text: 'f' })]);
  assert.deepEqual(shownSends(p, 'alpha').map((x) => x.text), ['a', 'b', 'c']);
});

const sess = (o) => ({ name: 'alpha', state: 'working', waiting: false, blocked: '', sleeping: false, booting: false, since_unix: 1000, ...o });
const NOW = 1000 * 1000 + 120000;

test('workingLine: working, elapsed, and the last tool with its label', () => {
  const cv = frozen({ ...create('alpha'), items: [pr('1-0', 'go'), tl('2-0', 'Bash', 'go test')] });
  assert.equal(workingLine(sess(), cv, NOW), 'Working · 2m · Bash: go test');
});

test('workingLine: a tool with no label shows its name alone', () => {
  assert.equal(workingLine(sess(), frozen({ ...create('a'), items: [tl('2-0', 'Read')] }), NOW), 'Working · 2m · Read');
});

test('workingLine: no tool at the end leaves just the elapsed time', () => {
  assert.equal(workingLine(sess(), frozen({ ...create('a'), items: [tl('2-0', 'Read'), tx('3-0', 'ok')] }), NOW), 'Working · 2m');
  assert.equal(workingLine(sess(), create('a'), NOW), 'Working · 2m');
});

test('workingLine: elapsed is written like the page\'s other ages', () => {
  const at = (s) => workingLine(sess(), create('a'), 1000 * 1000 + s * 1000);
  assert.equal(at(45), 'Working · 45s');
  assert.equal(at(0), 'Working · 0s');
  assert.equal(at(59), 'Working · 59s');
  assert.equal(at(60), 'Working · 1m');
  assert.equal(at(3599), 'Working · 59m');
  assert.equal(at(3900), 'Working · 1h05m');
  assert.equal(at(7200), 'Working · 2h00m');
});

test('workingLine: empty unless mid-turn', () => {
  for (const o of [{ waiting: true }, { blocked: 'on a dialog' }, { sleeping: true }, { booting: true }]) {
    assert.equal(workingLine(sess(o), create('a'), NOW), '', JSON.stringify(o));
  }
  assert.equal(workingLine(null, create('a'), NOW), '');
});

test('an ordered item keeps a number that counting would not give', () => {
  const n = (src) => markdown(src)[0].items.map((it) => it.n);
  assert.deepEqual(n('1. a\n3. b\n4. c'), [undefined, 3, 4]);
  assert.deepEqual(n('2. a\n3. b'), [undefined, undefined]);
  assert.deepEqual(n('2. a\n2. b\n5. c'), [undefined, 2, 5]);
  assert.ok(!('n' in markdown('1. a\n2. b')[0].items[1]));
  assert.ok(!('n' in markdown('- a\n- b')[0].items[1]));
});

test('an ordered list that repeats one number is counted from it', () => {
  for (const src of ['1. a', '1. a\n1. b\n1. c', '4. a\n\n4. b']) {
    const list = markdown(src)[0];
    assert.equal(list.start, Number(src[0]));
    assert.ok(list.items.every((it) => !('n' in it)), src);
  }
  // Each list by itself.
  assert.ok(!('n' in markdown('1. a\n   1. x\n   1. y\n3. b')[0].items[0].c[1].items[1]));
});

test('a fence keeps what follows its language', () => {
  assert.deepEqual(markdown('```tmux kill-session -t api\nx\n```'), [{ t: 'code', lang: 'tmux', info: 'tmux kill-session -t api', text: 'x' }]);
});

test('rows: the mark of a turn that was stopped is not drawn', () => {
  const r = rows([{ id: '1-0', kind: 'tool', tool: 'Bash' }, { id: '2-0', kind: 'end' }, { id: '3-0', kind: 'text', text: 'a' }], new Set());
  assert.deepEqual(r.map((x) => x.kind), ['tools', 'text']);
});

test('viewport: open when the visual viewport is over 80 short of the layout one, unzoomed', () => {
  assert.deepEqual(viewport({ inner: 844, height: 500, offsetTop: 0, scale: 1 }), { open: true, zoomed: false, kb: 344, top: 0, height: 500 });
  assert.equal(viewport({ inner: 844, height: 764, offsetTop: 0, scale: 1 }).open, false);
  assert.equal(viewport({ inner: 844, height: 763, offsetTop: 0, scale: 1 }).open, true);
  assert.equal(viewport({ inner: 844, height: 500, offsetTop: 0, scale: 1.005 }).open, true);
});

test('viewport: a pinch zoom is not a keyboard', () => {
  assert.equal(viewport({ inner: 844, height: 422, offsetTop: 0, scale: 2 }).open, false);
});

test('viewport: zoomed, it is what would be visible unzoomed', () => {
  // The numbers iOS gives: the window's height is the layout's, and only the
  // visual viewport shrinks and pans.
  assert.deepEqual(viewport({ inner: 714, height: 357, offsetTop: 200, scale: 2 }), { open: false, zoomed: true, kb: 0, top: 0, height: 714 });
  assert.deepEqual(viewport({ inner: 714, height: 190, offsetTop: 90, scale: 2 }), { open: true, zoomed: true, kb: 334, top: 0, height: 380 });
  assert.equal(viewport({ inner: 714, height: 238.1, offsetTop: 0, scale: 3 }).height, 714);
  assert.equal(viewport({ inner: 714, height: 714, offsetTop: 0 }).zoomed, false);
});

test('viewport: closed, an offset left over is not followed', () => {
  assert.deepEqual(viewport({ inner: 714, height: 714, offsetTop: 24, scale: 1 }), { open: false, zoomed: false, kb: 0, top: 0, height: 714 });
  assert.equal(viewport({ inner: 714, height: 645, offsetTop: 24, scale: 1 }).kb, 69);
});

test('viewport: kb is what is left under the visible part, never negative', () => {
  assert.equal(viewport({ inner: 844, height: 500, offsetTop: 100, scale: 1 }).kb, 244);
  assert.equal(viewport({ inner: 844, height: 500, offsetTop: 100, scale: 1 }).top, 100);
  assert.equal(viewport({ inner: 700, height: 800, offsetTop: 0, scale: 1 }).kb, 0);
});
