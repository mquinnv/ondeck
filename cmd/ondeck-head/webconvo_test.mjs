// Node tests for webconvo.js: the markdown parser behind the web remote's
// conversation view. Source text in, plain objects out; no DOM, so the tests
// compare structures. All text here is invented.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const { markdown } = require('./webconvo.js');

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
