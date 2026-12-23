// The web remote's palette matching: what a typed query matches and how well,
// ranked as the terminal lobby ranks it. A port of switcherpalette.go and
// swFindPRRank (swfind.go), constants included; a change there belongs here
// too (webpalette_test.go compares the scores). Spliced into webremote.html at
// its marker (see webremote.go) and loaded directly by node for tests
// (webpalette_test.mjs).
//
//   session: {name, pr ('#123'), topic, prompt}
//   action:  {id, label, match: string[], keys: string, run()}
//            keys is a string of single letters, case significant.
//
// Pure functions: no DOM, no clock, no argument changed. Text is walked by
// code point, as Go walks runes.
const WebPalette = (() => {
  // Fuzzy-match weights: every matched character, one that starts a word, the
  // extra at the start of the text, one right after the previous match.
  const HIT = 1;
  const WORD_START = 8;
  const TEXT_START = 4;
  const RUN = 6;

  // Session and action scores.
  const NAME_BASE = 10;
  const TEXT_SCORE = 5;
  const PR_EXACT = 1000;
  const PR_PREFIX = 900;
  const ACTION_KEY = 500;
  const PREFIX = 200;
  const WHOLE_WORD = 100;

  // lower folds one code point at a time, keeping the original where the
  // lower case is not one code point, so positions still line up.
  const lowerPoint = (c) => {
    const l = c.toLowerCase();
    return Array.from(l).length === 1 ? l : c;
  };
  const lower = (s) => Array.from(s, lowerPoint).join('');
  const trim = (s) => s.replace(/^\p{White_Space}+|\p{White_Space}+$/gu, '');
  const fold = (s) => lower(trim(s));

  // bonus is what matching at t[j] is worth beyond the hit itself.
  function bonus(t, j) {
    if (j === 0) return WORD_START + TEXT_START;
    const prev = t[j - 1];
    if (!/[\p{L}\p{Nd}]/u.test(prev)) return WORD_START;
    if (/\p{Ll}/u.test(prev) && /\p{Lu}/u.test(t[j])) return WORD_START;
    return 0;
  }

  // fuzzy scores pattern as a case-insensitive subsequence of text, ignoring
  // whitespace in the pattern, over the best alignment; -1 when it is none.
  function fuzzy(pattern, text) {
    const p = Array.from(pattern).filter((c) => !/\p{White_Space}/u.test(c)).map(lowerPoint);
    if (!p.length) return 0;
    const t = Array.from(text);
    if (p.length > t.length) return -1;
    const low = t.map(lowerPoint);
    // best[j] is the best score of the pattern so far with its last character
    // matched at text position j; NONE where it cannot be.
    const NONE = -Infinity;
    let best = t.map((_, j) => (low[j] === p[0] ? HIT + bonus(t, j) : NONE));
    for (let i = 1; i < p.length; i++) {
      // before is the best of best[0..j-2]: an earlier match with a gap.
      let before = NONE;
      best = t.map((_, j) => {
        if (j >= 2) before = Math.max(before, best[j - 2]);
        if (low[j] !== p[i]) return NONE;
        const prev = j >= 1 ? Math.max(before, best[j - 1] + RUN) : before;
        return prev + HIT + bonus(t, j);
      });
    }
    const score = best.reduce((a, b) => Math.max(a, b), NONE);
    return score === NONE ? -1 : score;
  }

  // prefixBonus is the tier bonus when the query is a prefix of text or of one
  // of its words, more when it is a whole word; 0 otherwise.
  function prefixBonus(query, text) {
    const q = fold(query);
    if (q === '') return 0;
    const whole = lower(text);
    const words = whole.split(/[ \-_./—…]/).filter(Boolean);
    if (!whole.startsWith(q) && !words.some((w) => w.startsWith(q))) return 0;
    return words.includes(q) ? PREFIX + WHOLE_WORD : PREFIX;
  }

  // prRank: 0 the exact number, 1 a prefix of it, 3 a bare "#" (any PR),
  // -1 no match. A leading "#" is optional.
  function prRank(pr, query) {
    const n = (pr || '').replace(/^#/, '');
    if (!(Number(n) > 0) || query === '') return -1;
    const q = query.replace(/^#/, '');
    if (q === '') return 3;
    if (!/^[0-9]+$/.test(q)) return -1;
    if (n === q) return 0;
    return n.startsWith(q) ? 1 : -1;
  }

  // named is the score of a name or match word the query is a subsequence of.
  function named(query, text) {
    const f = fuzzy(query, text);
    return f < 0 ? -1 : NAME_BASE + f + prefixBonus(query, text);
  }

  function sessionScore(s, query) {
    switch (prRank(s.pr, query)) {
      case 0: return PR_EXACT;
      case 1: return PR_PREFIX;
      case 3: return TEXT_SCORE;
    }
    const n = named(query, s.name);
    if (n >= 0) return n;
    const q = fold(query);
    const has = (text) => lower(text || '').includes(q);
    return q !== '' && (has(s.topic) || has(s.prompt)) ? TEXT_SCORE : -1;
  }

  // actionScore is a's best score over its match words; typing exactly one of
  // its keys beats any name.
  function actionScore(a, query) {
    if (query.length === 1 && (a.keys || '').includes(query)) return ACTION_KEY;
    return a.match.reduce((best, w) => Math.max(best, named(query, w)), -1);
  }

  // list is what the query leaves: the matching sessions in the order given,
  // then the matching actions best first, equals in the order given. With no
  // query it is all of both.
  function list(sessions, actions, query) {
    if (query === '') return { rows: sessions, acts: actions };
    const acts = actions
      .map((a) => ({ a, score: actionScore(a, query) }))
      .filter((h) => h.score >= 0)
      .sort((x, y) => y.score - x.score)
      .map((h) => h.a);
    return { rows: sessions.filter((s) => sessionScore(s, query) >= 0), acts };
  }

  // keyOf identifies a row across refreshes. Only actions have an id.
  const keyOf = (item) => (item.id === undefined ? 's:' + item.name : 'a:' + item.id);

  // best is the key to select after the query changes: the highest score, the
  // earlier row among equals (so a session beats an action it ties with),
  // never the current session. '' when nothing qualifies.
  function best({ rows, acts }, query, current) {
    let key = '';
    let top = -Infinity;
    const take = (item, score) => {
      if (score > top) {
        key = keyOf(item);
        top = score;
      }
    };
    for (const s of rows) if (s.name !== current) take(s, query === '' ? 0 : sessionScore(s, query));
    for (const a of acts) take(a, query === '' ? 0 : actionScore(a, query));
    return key;
  }

  return { fuzzy, sessionScore, actionScore, list, best, keyOf };
})();
if (typeof module !== 'undefined') module.exports = WebPalette;
