// The web remote's conversation view: what turns a session's transcript into
// page text. Spliced into webremote.html at its marker (see webremote.go) and
// loaded directly by node for tests (webconvo_test.mjs).
//
// markdown(src) is the parser: GitHub-style markdown in, plain objects out.
// It makes no HTML and touches no DOM; the page builds nodes from the result
// with textContent, so nothing a reply says can become markup. Only http and
// https links become links; every other construct, tags and odd schemes
// included, stays text.
//
//   block:  {t:'p', c} | {t:'h', level, c} | {t:'code', lang, info?, text}
//         | {t:'list', ordered, start, items:[{task, n?, c:block[]}]}
//         | {t:'quote', c:block[]} | {t:'hr'}
//         | {t:'table', align, head:inline[][], rows:inline[][][]}
//   inline: {t:'text', v} | {t:'code', v} | {t:'b'|'i'|'s', c} | {t:'a', href, c}
//         | {t:'br'}
//
// info is a fence's whole first line, when it has more than the language. n is
// an ordered item's own number, when counting up from start does not give it.
//
// The rest are the page's decisions, as pure functions: create, apply,
// rows, heldBack, openPlan, pickView, setManual, settlePending, shownSends,
// workingLine and viewport. They take what the server sent (convoPage, remoteSession,
// remoteFocus) and return new values, never changing an argument. Time comes
// in as `now` in milliseconds; nothing reads a clock or the DOM.
//
// Two rules shape the markdown code. Nothing is dropped: whatever a construct does not
// claim comes out as text. And the run time is linear: a scanner, never a
// regex with nested quantifiers, and every search that can fail is cached or
// capped so hostile input cannot make it quadratic.
const WebConvo = (() => {
  // MAXD caps nesting (quotes, list items, emphasis); past it the rest is text.
  const MAXD = 20;
  const MAXDEST = 2000;

  const isSpace = (c) => c === ' ' || c === '\t' || c === '\n' || c === '\r' || c === '\f' || c === '\v';
  const isAlnum = (c) => (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z');
  const isAsciiPunct = (c) => c.length === 1 && '!"#$%&\'()*+,-./:;<=>?@[\\]^_`{|}~'.includes(c);
  const PUNCT = /[\p{P}\p{S}]/u;
  const isPunct = (c) => c !== '' && PUNCT.test(c);

  // ---- inline ----

  // bracketMatches maps each '[' in s to its ']' (-1 when it has none), in one
  // pass, so a link search never rescans.
  function bracketMatches(s) {
    const m = new Int32Array(s.length).fill(-1);
    const st = [];
    for (let i = 0; i < s.length; i++) {
      const c = s[i];
      if (c === '\\') i++;
      else if (c === '[') st.push(i);
      else if (c === ']' && st.length) m[st.pop()] = i;
    }
    return m;
  }

  // linkDest reads "(dest "title")" with p just past the '('. It returns
  // {href, end} with end at the ')', or null. Reads stop at whitespace or
  // MAXDEST so a run of "[a](" cannot rescan the tail.
  function linkDest(s, p) {
    const n = s.length;
    while (p < n && s[p] === ' ') p++;
    let href = '';
    const stop = Math.min(n, p + MAXDEST);
    if (s[p] === '<') {
      let q = p + 1;
      while (q < stop && s[q] !== '>' && s[q] !== '\n' && s[q] !== '<') q++;
      if (s[q] !== '>') return null;
      href = s.slice(p + 1, q);
      p = q + 1;
    } else {
      let q = p, nest = 0;
      for (; q < stop && !isSpace(s[q]); q++) {
        if (s[q] === '(') nest++;
        else if (s[q] === ')') { if (nest === 0) break; nest--; }
      }
      href = s.slice(p, q);
      p = q;
    }
    while (p < n && s[p] === ' ') p++;
    if (s[p] === '"' || s[p] === "'") {
      const e = s.indexOf(s[p], p + 1);
      if (e < 0 || e - p > MAXDEST) return null;
      p = e + 1;
      while (p < n && s[p] === ' ') p++;
    }
    if (s[p] !== ')' || href === '') return null;
    return { href, end: p };
  }

  const isHttp = (h) => {
    const l = h.slice(0, 8).toLowerCase();
    return (l.startsWith('http://') && h.length > 7) || (l.startsWith('https://') && h.length > 8);
  };

  // bareURL reads an http(s) address at i: it runs to whitespace or one of
  // < > ` *, minus trailing .,;:!?) . Returns its end, or -1.
  function bareURL(s, i) {
    const l = s.slice(i, i + 8).toLowerCase();
    const hl = l.startsWith('https://') ? 8 : l.startsWith('http://') ? 7 : 0;
    if (!hl) return -1;
    let e = i + hl;
    while (e < s.length && !isSpace(s[e]) && '<>`*'.indexOf(s[e]) < 0) e++;
    while (e > i + hl && '.,;:!?)'.includes(s[e - 1])) e--;
    return e > i + hl ? e : -1;
  }

  // inline parses s into inline nodes. Emphasis is found in two passes: the
  // scan lays out text, finished nodes and delimiter runs; the matching pass
  // pairs runs with one stack per delimiter, which is linear.
  function inline(s, depth, inLink) {
    const n = s.length;
    const items = [];
    const brk = s.indexOf('[') >= 0 ? bracketMatches(s) : null;
    const noTick = {}; // backtick-run lengths with no closer left in s
    let buf = '', from = 0, i = 0;
    const flush = (to) => { buf += s.slice(from, to); };
    const emitText = () => { if (buf) { items.push({ k: 't', v: buf }); buf = ''; } };
    const emit = (node) => { emitText(); items.push({ k: 'n', node }); };

    while (i < n) {
      const c = s[i];
      if (c === '\\') {
        if (s[i + 1] === '\n') { flush(i); emit({ t: 'br' }); i += 2; from = i; }
        else if (i + 1 < n && isAsciiPunct(s[i + 1])) { flush(i); i++; from = i; i++; }
        else i++;
      } else if (c === '\n') {
        flush(i); emit({ t: 'br' }); i++; from = i;
      } else if (c === '`') {
        let k = 1;
        while (s[i + k] === '`') k++;
        let close = -1;
        if (!noTick[k]) {
          let p = i + k;
          while (p < n) {
            const q = s.indexOf('`', p);
            if (q < 0) break;
            let r = q + 1;
            while (s[r] === '`') r++;
            if (r - q === k) { close = q; break; }
            p = r;
          }
          if (close < 0) noTick[k] = true;
        }
        if (close < 0) { i += k; continue; }
        flush(i);
        let v = s.slice(i + k, close).replace(/\n/g, ' ');
        if (v.length > 2 && v[0] === ' ' && v[v.length - 1] === ' ' && v.trim() !== '') v = v.slice(1, -1);
        emit({ t: 'code', v });
        i = close + k; from = i;
      } else if (c === '*' || c === '_' || c === '~') {
        let k = 1;
        while (s[i + k] === c) k++;
        const prev = i > 0 ? s[i - 1] : '', next = i + k < n ? s[i + k] : '';
        const ws0 = prev === '' || isSpace(prev), ws1 = next === '' || isSpace(next);
        const p0 = isPunct(prev), p1 = isPunct(next);
        const left = !ws1 && (!p1 || ws0 || p0);
        const right = !ws0 && (!p0 || ws1 || p1);
        let open = left, close = right;
        if (c === '_') { open = left && (!right || p0); close = right && (!left || p1); }
        if ((c === '~' && k < 2) || (!open && !close)) { i += k; continue; }
        flush(i); emitText();
        items.push({ k: 'd', ch: c, n: k, open, close });
        i += k; from = i;
      } else if (c === '[' && !inLink && brk && brk[i] >= 0 && s[brk[i] + 1] === '(') {
        const j = brk[i];
        const d = linkDest(s, j + 2);
        if (!d) { i++; continue; }
        flush(i);
        if (isHttp(d.href)) {
          emit({ t: 'a', href: d.href, c: inline(s.slice(i + 1, j), depth + 1, true) });
          i = d.end + 1; from = i;
        } else {
          // the whole construct stays as source text; flush(i) already took
          // what came before it
          buf += s.slice(i, d.end + 1);
          i = d.end + 1; from = i;
        }
      } else if ((c === 'h' || c === 'H') && !inLink && (i === 0 || !isAlnum(s[i - 1])) && bareURL(s, i) > 0) {
        const e = bareURL(s, i);
        flush(i);
        const href = s.slice(i, e);
        emit({ t: 'a', href, c: [{ t: 'text', v: href }] });
        i = e; from = i;
      } else i++;
    }
    flush(n); emitText();
    return emphasis(items, depth);
  }

  // emphasis pairs the delimiter runs in items and builds the node tree.
  function emphasis(items, depth) {
    const stacks = { '*': [], _: [], '~': [] };
    const all = [stacks['*'], stacks._, stacks['~']];
    for (let k = 0; k < items.length; k++) {
      const it = items[k];
      if (it.k !== 'd') continue;
      it.rem = it.n; it.cl = []; it.op = []; it.idx = k;
      const st = stacks[it.ch];
      const min = it.ch === '~' ? 2 : 1;
      if (it.close) {
        while (it.rem >= min && st.length) {
          const o = st[st.length - 1];
          if (o.rem < min) { st.pop(); continue; }
          const use = o.rem >= 2 && it.rem >= 2 ? 2 : 1;
          if (use < min) break;
          o.op.push(use); it.cl.push(use);
          o.rem -= use; it.rem -= use;
          // whatever opened between o and here can no longer match
          for (const a of all) while (a.length && a[a.length - 1].idx > o.idx) a.pop();
          if (o.rem <= 0) st.pop();
        }
      }
      if (it.open && it.rem >= min) st.push(it);
    }

    const limit = MAXD - depth;
    const frames = [{ c: [], trans: false, chars: '' }];
    const cur = () => frames[frames.length - 1].c;
    const text = (v) => {
      if (!v) return;
      const a = cur(), l = a[a.length - 1];
      if (l && l.t === 'text') l.v += v; else a.push({ t: 'text', v });
    };
    const kind = (ch, use) => (ch === '~' ? 's' : use === 2 ? 'b' : 'i');
    for (const it of items) {
      if (it.k === 't') text(it.v);
      else if (it.k === 'n') cur().push(it.node);
      else {
        for (const use of it.cl) {
          if (frames.length < 2) { text(it.ch.repeat(use)); continue; }
          const f = frames.pop();
          if (f.trans) text(f.chars);
          else cur().push({ t: kind(it.ch, use), c: f.c });
        }
        text(it.ch.repeat(it.rem));
        for (let k = it.op.length - 1; k >= 0; k--) {
          const chars = it.ch.repeat(it.op[k]);
          if (frames.length > limit) { frames.push({ c: cur(), trans: true, chars }); text(chars); }
          else frames.push({ c: [], trans: false, chars });
        }
      }
    }
    while (frames.length > 1) { // not reached when matching is sound; never lose text
      const f = frames.pop();
      text(f.chars);
      if (!f.trans) for (const x of f.c) cur().push(x);
    }
    return frames[0].c;
  }

  // ---- blocks ----

  const indentOf = (l) => { let k = 0; while (l[k] === ' ') k++; return k; };
  const isBlank = (l) => l.trim() === '';

  // fenceAt reads an opening fence: {ch, len, ind, lang} or null.
  function fenceAt(l) {
    const ind = indentOf(l);
    if (ind > 3) return null;
    const ch = l[ind];
    if (ch !== '`' && ch !== '~') return null;
    let k = ind;
    while (l[k] === ch) k++;
    const len = k - ind;
    if (len < 3) return null;
    const info = l.slice(k).trim();
    if (ch === '`' && info.includes('`')) return null;
    return { ch, len, ind, lang: info.split(' ')[0], info };
  }
  function closesFence(l, f) {
    const t = l.trim();
    if (t.length < f.len) return false;
    for (let k = 0; k < t.length; k++) if (t[k] !== f.ch) return false;
    return true;
  }

  function headingAt(l) {
    const ind = indentOf(l);
    if (ind > 3 || l[ind] !== '#') return null;
    let k = ind;
    while (l[k] === '#') k++;
    const level = k - ind;
    if (level > 6 || (k < l.length && l[k] !== ' ' && l[k] !== '\t')) return null;
    let t = l.slice(k).trim();
    let e = t.length;
    while (e > 0 && t[e - 1] === '#') e--;
    if (e < t.length && (e === 0 || t[e - 1] === ' ')) t = t.slice(0, e).trim();
    return { level, text: t };
  }

  function isHr(l) {
    if (indentOf(l) > 3) return false;
    const t = l.trim();
    const ch = t[0];
    if (ch !== '-' && ch !== '*' && ch !== '_') return false;
    let cnt = 0;
    for (let k = 0; k < t.length; k++) {
      if (t[k] === ch) cnt++;
      else if (t[k] !== ' ' && t[k] !== '\t') return false;
    }
    return cnt >= 3;
  }

  // markerAt reads a list marker: {ordered, start, ind, w, rest} where w is
  // the content column, or null.
  function markerAt(l) {
    const ind = indentOf(l);
    if (ind > 3) return null;
    const c = l[ind];
    let k = ind, ordered = false, start = 1;
    if (c === '-' || c === '*' || c === '+') k++;
    else if (c >= '0' && c <= '9') {
      while (l[k] >= '0' && l[k] <= '9') k++;
      if (k - ind > 9 || (l[k] !== '.' && l[k] !== ')')) return null;
      ordered = true; start = parseInt(l.slice(ind, k), 10); k++;
    } else return null;
    if (k < l.length && l[k] !== ' ' && l[k] !== '\t') return null;
    let sp = 0;
    while (l[k + sp] === ' ') sp++;
    if (sp > 4 || k + sp >= l.length) sp = 1;
    return { ordered, start, ind, w: k + sp, rest: l.slice(k + sp) };
  }

  const isQuote = (l) => indentOf(l) <= 3 && l[indentOf(l)] === '>';

  // splitRow splits a table row into cell sources.
  function splitRow(l) {
    let t = l.trim();
    if (t[0] === '|') t = t.slice(1);
    const cells = [];
    let cur = '';
    for (let k = 0; k < t.length; k++) {
      const c = t[k];
      if (c === '\\' && t[k + 1] === '|') { cur += '|'; k++; }
      else if (c === '|') { cells.push(cur); cur = ''; }
      else cur += c;
    }
    if (cur.trim() !== '' || !t.endsWith('|')) cells.push(cur);
    return cells.map((x) => x.trim());
  }
  const alignOf = (c) => {
    if (c.length < 1 || c.indexOf('-') < 0) return false;
    const a = c[0] === ':', b = c[c.length - 1] === ':';
    const mid = c.slice(a ? 1 : 0, b && c.length > 1 ? -1 : undefined);
    if (mid === '') return false;
    for (let k = 0; k < mid.length; k++) if (mid[k] !== '-') return false;
    return a && b ? 'center' : a ? 'left' : b ? 'right' : null;
  };
  // tableAt: a '|' row over a delimiter row with as many cells.
  function tableAt(lines, i) {
    if (i + 1 >= lines.length || !lines[i].includes('|') || !lines[i + 1].includes('-')) return null;
    const head = splitRow(lines[i]), delim = splitRow(lines[i + 1]);
    if (head.length !== delim.length) return null;
    const align = [];
    for (const d of delim) {
      const a = alignOf(d);
      if (a === false) return null;
      align.push(a);
    }
    return { head, align };
  }

  function startsBlock(lines, j) {
    const l = lines[j];
    return fenceAt(l) || headingAt(l) || isHr(l) || isQuote(l) || markerAt(l) || tableAt(lines, j);
  }

  // blocks parses lines (already split, tabs expanded) into block nodes.
  function blocks(lines, depth) {
    if (depth >= MAXD) {
      const t = lines.map((l) => l.trim()).filter((l) => l).join('\n');
      return t ? [{ t: 'p', c: textLines(t) }] : [];
    }
    const out = [];
    const n = lines.length;
    let i = 0;
    while (i < n) {
      const l = lines[i];
      if (isBlank(l)) { i++; continue; }

      const f = fenceAt(l);
      if (f) {
        const body = [];
        i++;
        while (i < n && !closesFence(lines[i], f)) {
          let x = lines[i];
          const strip = Math.min(indentOf(x), f.ind);
          body.push(x.slice(strip));
          i++;
        }
        if (i < n) i++; // the closing fence
        out.push({ t: 'code', lang: f.lang, ...(f.info !== f.lang && { info: f.info }), text: body.join('\n') });
        continue;
      }
      const h = headingAt(l);
      if (h) { out.push({ t: 'h', level: h.level, c: inline(h.text, 0, false) }); i++; continue; }
      if (isHr(l)) { out.push({ t: 'hr' }); i++; continue; }

      if (isQuote(l)) {
        const body = [];
        while (i < n && isQuote(lines[i])) {
          const x = lines[i], k = indentOf(x) + 1;
          body.push(x.slice(x[k] === ' ' ? k + 1 : k));
          i++;
        }
        out.push({ t: 'quote', c: blocks(body, depth + 1) });
        continue;
      }

      const m = markerAt(l);
      if (m) { i = list(lines, i, m, depth, out); continue; }

      const tb = tableAt(lines, i);
      if (tb) {
        const w = tb.head.length;
        const rows = [];
        i += 2;
        while (i < n && !isBlank(lines[i]) && lines[i].includes('|')) {
          const cells = splitRow(lines[i]).map((c) => inline(c, 0, false));
          while (cells.length < w) cells.push([]);
          rows.push(cells);
          i++;
        }
        out.push({ t: 'table', align: tb.align, head: tb.head.map((c) => inline(c, 0, false)), rows });
        continue;
      }

      const para = [l.trim()];
      i++;
      while (i < n && !isBlank(lines[i]) && !startsBlock(lines, i)) { para.push(lines[i].trim()); i++; }
      out.push({ t: 'p', c: inline(para.join('\n'), 0, false) });
    }
    return out;
  }

  // textLines is text with a br at each newline, for blocks past the depth cap.
  function textLines(t) {
    const out = [];
    t.split('\n').forEach((x, k) => { if (k) out.push({ t: 'br' }); out.push({ t: 'text', v: x }); });
    return out;
  }

  // list reads the list starting at lines[i] into out and returns the index
  // after it. An item owns the lines indented under its marker (a little less
  // indent is forgiven), the blank lines between them, a fence to its end, and
  // an unindented line that just continues its paragraph.
  function list(lines, i, first, depth, out) {
    const n = lines.length;
    const items = [];
    let m = first;
    for (;;) {
      const thresh = Math.min(m.w, 2);
      const body = [m.rest];
      let fence = fenceAt(m.rest);
      i++;
      while (i < n) {
        const x = lines[i];
        if (fence) {
          const y = x.slice(Math.min(indentOf(x), m.w));
          if (closesFence(y, fence)) fence = null;
          body.push(y); i++;
        } else if (isBlank(x)) {
          let k = i;
          while (k < n && isBlank(lines[k])) k++;
          if (k >= n || indentOf(lines[k]) < thresh) break;
          while (i < k) { body.push(''); i++; }
        } else if (indentOf(x) >= thresh) {
          const y = x.slice(Math.min(indentOf(x), m.w));
          fence = fenceAt(y);
          body.push(y); i++;
        } else if (!isBlank(body[body.length - 1]) && !startsBlock(lines, i)) {
          body.push(x.trim()); i++;
        } else break;
      }
      let task = null;
      const b = body[0];
      if (b.length >= 3 && b[0] === '[' && b[2] === ']' && (b[1] === ' ' || b[1] === 'x' || b[1] === 'X') && (b.length === 3 || b[3] === ' ')) {
        task = b[1] !== ' ';
        body[0] = b.slice(4);
      }
      const counted = !m.ordered || m.start === first.start + items.length;
      items.push({ task, ...(!counted && { n: m.start }), c: blocks(body, depth + 1) });
      let k = i;
      while (k < n && isBlank(lines[k])) k++;
      const nm = k < n ? markerAt(lines[k]) : null;
      if (!nm || nm.ordered !== first.ordered) break;
      m = nm; i = k;
    }
    // One number repeated throughout is markdown's way to have them counted.
    if (items.slice(1).every((it) => it.n === first.start)) items.forEach((it) => { delete it.n; });
    out.push({ t: 'list', ordered: first.ordered, start: first.start, items });
    return i;
  }

  // markdown parses src into blocks. Never throws; anything it does not
  // recognise comes out as text.
  function markdown(src) {
    if (typeof src !== 'string') src = src == null ? '' : String(src);
    const lines = src.replace(/\r\n?/g, '\n').split('\n').map((l) => {
      let k = 0;
      while (l[k] === '\t' || l[k] === ' ') k++;
      return k && l.indexOf('\t') >= 0 && l.indexOf('\t') < k ? l.slice(0, k).replace(/\t/g, '    ') + l.slice(k) : l;
    });
    return blocks(lines, 0);
  }

  // ---- the conversation as the page holds it ----
  //
  // cv = { name, id, rev, start, more, items, open, queued } is one session's
  // conversation. Item ids are "<byte offset where the line starts>-<n>";
  // they sort by position when the numeric prefix is compared.

  const create = (name) => ({ name, id: '', rev: 0, start: 0, more: false, items: [], open: [], queued: [] });

  // merge joins the items of `have` with the new ones of `add`, which sit
  // after them (atEnd) or before. Ids already held are skipped. A question
  // with a tool_id already held is the same dialog seen twice: the copy from
  // the newer part of the transcript wins whatever its answer says, and takes
  // the older copy's place and id, so a newer copy appended at the end does
  // not jump or re-key the row (one from a Load-earlier page moves the held
  // row up to its own place and takes the older id).
  function merge(have, add, atEnd) {
    const out = have.slice();
    const ids = new Set(have.map((x) => x.id));
    const at = new Map();
    out.forEach((x, i) => { if (x.kind === 'question' && x.tool_id) at.set(x.tool_id, i); });
    const fresh = [];
    for (const it of add) {
      if (ids.has(it.id)) continue;
      ids.add(it.id);
      const i = it.kind === 'question' && it.tool_id ? at.get(it.tool_id) : undefined;
      if (i === undefined) { fresh.push(it); continue; }
      if (atEnd) { out[i] = { ...it, id: out[i].id }; continue; }
      // The held copy is the newer one: it moves to the older copy's place.
      fresh.push({ ...out[i], id: it.id });
      out[i] = null;
      at.delete(it.tool_id);
    }
    return atEnd ? out.concat(fresh) : fresh.concat(out.filter(Boolean));
  }

  // apply folds a server answer into cv. req is the request as it was sent:
  // { name, id, after? , before? }. An answer for another session, or a
  // `before` answer for a conversation that is no longer the one held (after
  // /clear), changes nothing; the next poll fetches again. An empty page id
  // means the session has no conversation.
  function apply(cv, req, page) {
    if (!req || req.name !== cv.name) return cv;
    const before = req.before !== undefined && req.before !== null;
    if (before && page.id !== cv.id) return cv;
    if (!page.id) return create(cv.name);
    const items = page.items || [];
    if (before) {
      return { ...cv, start: page.start, more: !!page.more, items: merge(cv.items, items, false) };
    }
    if (page.reset || page.id !== cv.id || cv.id === '') {
      return { name: cv.name, id: page.id, rev: page.rev, start: page.start, more: !!page.more, items: merge([], items, true), open: page.open || [], queued: page.queued || [] };
    }
    return { ...cv, rev: page.rev, items: merge(cv.items, items, true), open: page.open || [], queued: page.queued || [] };
  }

  // colorCommand: whether item is the /color command, which the launcher sends
  // at every start and resume. It is housekeeping, so rows leaves it out; it
  // stays in cv.items, where settlePending finds one sent from the page.
  const colorCommand = (item) => item.kind === 'prompt' && !item.from && /^\/color(\s+\S+)?\s*$/.test(item.text || '');

  // rows folds consecutive tool items into one row, keyed by its first item so
  // a run the reader opened stays open as it grows. Items in `hidden` (a Set
  // of ids), /color commands and `end` marks (an interrupted turn) are left
  // out first.
  function rows(items, hidden) {
    const out = [];
    let run = null;
    for (const item of items) {
      if ((hidden && hidden.has(item.id)) || item.kind === 'end' || colorCommand(item)) continue;
      if (item.kind !== 'tool') { run = null; out.push({ id: item.id, kind: item.kind, item }); continue; }
      if (run) { run.items.push(item); continue; }
      run = { id: item.id, kind: 'tools', items: [item], label: '' };
      out.push(run);
    }
    for (const r of out) if (r.kind === 'tools') r.label = toolLabel(r.items);
    return out;
  }

  // toolLabel is "6 steps · Read, Edit, Bash": distinct names in first-seen
  // order, at most 4, then an ellipsis.
  function toolLabel(items) {
    const names = [];
    for (const it of items) if (it.tool && !names.includes(it.tool)) names.push(it.tool);
    const head = items.length + (items.length === 1 ? ' step' : ' steps');
    if (!names.length) return head;
    return head + ' · ' + names.slice(0, 4).join(', ') + (names.length > 4 ? ', …' : '');
  }

  // heldBack is the ids of the question and plan items an open dialog is
  // asking right now: the dialog's own card shows them, so the thread waits.
  function heldBack(cv, dialogOpen) {
    const held = new Set();
    if (!dialogOpen) return held;
    const open = new Set(cv.open || []);
    for (const it of cv.items) if ((it.kind === 'question' || it.kind === 'plan') && open.has(it.tool_id)) held.add(it.id);
    return held;
  }

  // openPlan is the text of the plan awaiting approval, the newest if there
  // are several; '' when there is none or it has no text.
  function openPlan(cv) {
    const open = new Set(cv.open || []);
    for (let i = cv.items.length - 1; i >= 0; i--) {
      const it = cv.items[i];
      if (it.kind === 'plan' && open.has(it.tool_id)) return it.text || '';
    }
    return '';
  }

  // ---- chat or terminal ----

  // unreadable: whether an open dialog is one the page cannot show itself: a
  // message focus or none (a subagent's permission prompt, for one), or a
  // focus with neither a block nor options. False when no dialog is open.
  function unreadable(inp) {
    if (!inp.dialog) return false;
    const f = inp.focus;
    if (!f || f.kind === 'message') return true;
    return !f.block && !(f.options && f.options.length);
  }

  // pickView decides chat or terminal. prev is the last result (or null) and
  // inp = { name, loaded, blocked, dialog, focus, hasConvo }. Reasons, in
  // order: blocked; unreadable, which needs two polls in a row so one odd
  // capture does not flip the page; none, no conversation. A reason that was
  // not there on the last call takes back a manual choice. A new name starts
  // over. Before loaded there is no reason: the page does not know yet.
  function pickView(prev, inp) {
    if (!prev || prev.name !== inp.name) prev = { name: inp.name, view: 'chat', reason: '', manual: null, misses: 0 };
    let reason = '';
    let misses = 0;
    if (inp.loaded) {
      misses = unreadable(inp) ? prev.misses + 1 : 0;
      if (inp.blocked) reason = 'blocked';
      else if (misses >= 2) reason = 'unreadable';
      else if (!inp.hasConvo) reason = 'none';
    }
    const manual = reason && reason !== prev.reason ? null : prev.manual;
    return { name: inp.name, view: manual || (reason ? 'term' : 'chat'), reason, manual, misses };
  }

  // setManual records the reader's own choice of view.
  function setManual(prev, view) {
    return { ...prev, manual: view, view };
  }

  // ---- sends not yet in the transcript ----

  const squash = (s) => String(s == null ? '' : s).replace(/\s+/g, ' ').trim();
  const QUEUED_CAP = 500;
  // bare is a prompt without its image marks, which Claude Code numbers and
  // the page can't foretell: how a send with images is matched.
  const IMAGE_MARK = /\[Image #\d+\]|\[image\]/g;
  const bare = (s) => squash(String(s == null ? '' : s).replace(IMAGE_MARK, ' '));
  const hasImage = (s) => String(s == null ? '' : s).search(IMAGE_MARK) !== -1;
  const UNCONFIRMED_AFTER_MS = 30 * 1000;
  const UNCONFIRMED_MS = 10 * 60 * 1000;
  const UNCONFIRMED_KEEP = 3;
  const SHOWN = new Set(['held', 'sending', 'sent', 'unconfirmed']); // the states drawn

  // queuedForm is text on the basis the server lists a queued message: trimmed
  // and cut to QUEUED_CAP code points (Go runes), and only then squashed, as
  // the queue's side is.
  const queuedForm = (s) => squash(Array.from(String(s == null ? '' : s).trim()).slice(0, QUEUED_CAP).join(''));

  // covers says whether cv, loaded for p's session, holds where p's prompt
  // would be: past p.rev in the transcript p was sent from, or, for another
  // transcript (or one sent before any was loaded), all of cv's.
  function covers(cv, p) {
    if (!cv.id || p.name !== cv.name) return false;
    return p.id === cv.id ? cv.start <= Math.max(p.rev, 0) : !cv.more && cv.start === 0;
  }

  // asTyped says whether text, a prompt squashed, is p's own text (want) with
  // the words the lobby types with it (sideNote, answerText and lateAnswer in
  // webremoteside.go). The page has them only from the send's reply, which may
  // have been lost.
  const STILL_OPEN = /^ \(Your (?:question ".*" is still open\. I'll answer it separately, so don't assume an answer|questions ".*" are still open\. I'll answer them separately, so don't assume answers)\.\)$/;
  function asTyped(text, want, p) {
    if (p.side) return text.startsWith(want) && STILL_OPEN.test(text.slice(want.length));
    if (!p.answers || !p.answers.length) return false;
    const said = p.answers.map((a) => '": ' + squash(a));
    if (!(said.length > 1 ? /^Answering your earlier questions: - "/ : /^Answering your (?:earlier )?question "/).test(text)) return false;
    let at = 0;
    return text.endsWith(said[said.length - 1]) && said.every((a) => {
      const i = text.indexOf(a, at);
      at = i + a.length;
      return i !== -1;
    });
  }

  // settlePending returns pending brought up to date with cv: the page keeps
  // the result, and draws what shownSends picks from it. pending is [{ name,
  // text, images, id, rev, state, at, seen, queued, side, answers }]; id and
  // rev are cv's when the text was sent, or '' and -1 when no conversation was
  // held. state is 'held' (not sent yet: undoable, or waiting for its images),
  // 'sending' (the POST is out), 'sent', 'seen' (its prompt is in the
  // conversation) or 'unconfirmed'; queued is set while the message waits in
  // Claude Code's queue. side is set on what is sent from the message box, and
  // answers, one a question, on one sent as an answer: the lobby may have added
  // words to those (asTyped).
  //
  // An entry of cv's session is seen once a prompt item past that offset
  // (anywhere, in another transcript: the offset is of the one it was sent
  // from) carries the same text, whitespace runs collapsed, or that text as the
  // lobby typed it (asTyped). seen records that prompt's { id, off }, so no
  // other entry takes it on a later call. An entry is queued while a queued
  // message matches it; the server lists those trimmed and cut to 500 runes, so
  // they are compared on that basis, and on the exact text only: one the lobby
  // added words to, unknown here as the reply was lost, settles when its prompt
  // appears. A queued entry still goes on to take its prompt; one that leaves
  // the queue with no prompt for it, in its session's loaded conversation, is
  // not queued any more, and its `at` restarts, so it has 30 s more for its
  // prompt to turn up (Claude Code takes it out of the queue a moment before it
  // writes the prompt). Being queued proves the send arrived, so an
  // `unconfirmed` entry (its POST timed out) that is seen in the queue is
  // `sent` again. With opts.keepQueued, a queued entry with no prompt for it
  // stays as it is: for a cv that is being left, whose queue says nothing of
  // where the entry is now. Each prompt and each queued message settles one
  // entry, oldest first, so two identical sends settle one each.
  //
  // A `sent` entry becomes `unconfirmed` only when, 30 s after `at`, cv is its
  // own session's conversation, loaded, holding where its prompt would be
  // (covers), with no prompt or queued message for it. It still settles if the
  // prompt turns up later; until then the page draws it as not seen yet, until
  // the user dismisses it or newer ones of the same session push it out (at
  // most 3 drawn ones stay per session, the newest; a queued one is not drawn
  // and not counted). Every entry but a `sending` one goes once it is 10
  // minutes old.
  function settlePending(pending, cv, now, opts) {
    const keepQueued = !!(opts && opts.keepQueued);
    const taken = new Set();
    for (const p of pending) if (p.seen && p.seen.id === cv.id) taken.add(p.seen.off);
    const prompts = [];
    for (const it of cv.items) {
      if (it.kind !== 'prompt') continue;
      const off = parseInt(it.id, 10);
      prompts.push({ off, text: squash(it.text), used: taken.has(off) });
    }
    const queued = (cv.queued || []).map((q) => ({ text: squash(q), long: Array.from(String(q)).length >= QUEUED_CAP, used: false }));
    const out = [];
    for (const p of pending) {
      if (p.state !== 'held' && p.state !== 'sending' && now - p.at >= UNCONFIRMED_MS) continue;
      if (p.state === 'held' || p.state === 'seen' || p.name !== cv.name) {
        out.push(p);
        continue;
      }
      const want = p.images ? bare(p.text) : squash(p.text);
      const same = (x) => p.images ? hasImage(x.text) && bare(x.text) === want : x.text === want;
      const hit = prompts.find((x) => !x.used && (p.id !== cv.id || x.off > p.rev)
        && (same(x) || asTyped(p.images && hasImage(x.text) ? bare(x.text) : x.text, want, p)));
      if (hit) {
        hit.used = true;
        out.push({ ...p, state: 'seen', seen: { id: cv.id, off: hit.off } });
        continue;
      }
      const qWant = queuedForm(p.text);
      // The marks count towards the queue's cut, so how much of the text is
      // left of a cut one isn't known: a prefix will do.
      const cut = (x) => x.long && hasImage(x.text) && want.startsWith(bare(x.text));
      const q = queued.find((x) => !x.used && (p.images ? same(x) || cut(x) : x.text === qWant));
      if (q) {
        q.used = true;
        // Being in the queue proves the send arrived: an entry whose POST
        // could not be confirmed is sent after all.
        out.push(p.queued && p.state !== 'unconfirmed' ? p
          : { ...p, queued: true, state: p.state === 'unconfirmed' ? 'sent' : p.state });
        continue;
      }
      // Not loaded yet: what it was, queued or not, holds until it is.
      if (!cv.id) {
        out.push(p);
        continue;
      }
      let n = p;
      if (n.queued) {
        if (keepQueued) {
          out.push(n);
          continue;
        }
        // Out of the queue with no prompt for it: on its way to the prompt,
        // or pulled back. Its 30 s start again from here, as a sent entry
        // (it was seen in the queue, so it did arrive).
        const { queued: _, ...rest } = n;
        n = { ...rest, at: now, state: rest.state === 'unconfirmed' ? 'sent' : rest.state };
      }
      if (n.state === 'sent' && now - n.at >= UNCONFIRMED_AFTER_MS && covers(cv, n)) n = { ...n, state: 'unconfirmed' };
      out.push(n);
    }
    // At most UNCONFIRMED_KEEP drawn unconfirmed entries stay per session: the
    // newest. A queued one is not drawn, so it neither counts nor goes.
    const drawnUnconfirmed = (p) => p.state === 'unconfirmed' && !p.queued;
    const left = new Map();
    for (const p of out) if (drawnUnconfirmed(p)) left.set(p.name, (left.get(p.name) || 0) + 1);
    return out.filter((p) => {
      if (!drawnUnconfirmed(p)) return true;
      const n = left.get(p.name);
      left.set(p.name, n - 1);
      return n <= UNCONFIRMED_KEEP;
    });
  }

  // shownSends is what of pending the page draws for session name: the
  // entries neither seen nor queued (the queue is drawn on its own).
  function shownSends(pending, name) {
    return pending.filter((p) => p.name === name && !p.queued && SHOWN.has(p.state));
  }

  // ---- the working line ----

  // age is how long, in the page's own style: 45s, 2m, 1h05m.
  function age(sec) {
    sec = Math.max(0, Math.floor(sec));
    if (sec < 60) return sec + 's';
    if (sec < 3600) return Math.floor(sec / 60) + 'm';
    return Math.floor(sec / 3600) + 'h' + String(Math.floor(sec % 3600 / 60)).padStart(2, '0') + 'm';
  }

  // workingLine is "Working · 2m · Bash: go test" while the session is
  // mid-turn: not waiting, blocked, asleep or booting. '' otherwise.
  function workingLine(session, cv, now) {
    if (!session || session.waiting || session.blocked || session.sleeping || session.booting) return '';
    const parts = ['Working'];
    if (session.since_unix > 0) parts.push(age((now - session.since_unix * 1000) / 1000));
    const last = cv.items[cv.items.length - 1];
    if (last && last.kind === 'tool' && last.tool) parts.push(last.tool + (last.text ? ': ' + last.text : ''));
    return parts.join(' · ');
  }

  // ---- the on-screen keyboard ----

  // viewport reads the visual viewport: v = { inner, height, offsetTop, scale },
  // the window's height, which must not change with a pinch zoom (on iOS
  // innerHeight does), and visualViewport's height, offsetTop and scale. A
  // zoom shrinks what is visible and pans over it; the answer is what would be
  // visible without it, so a pinch alone is never a keyboard, and one while
  // the keyboard is up leaves it open. zoomed says there is one.
  //
  // The keyboard is open when the visible part is over 80 short of the window.
  // kb is how much of the window the keyboard and what sits above it cover
  // below the visible part. top is where that part starts: only the open
  // keyboard moves it, and an offset iOS leaves behind after closing does not
  // count.
  function viewport(v) {
    const scale = v.scale === undefined ? 1 : v.scale;
    const zoomed = Math.abs(scale - 1) > 0.01;
    const height = zoomed ? Math.round(v.height * scale) : v.height;
    const open = v.inner - height > 80;
    const top = open && !zoomed ? v.offsetTop : 0;
    return { open, zoomed, kb: Math.max(0, v.inner - height - top), top, height };
  }

  return { markdown, create, apply, rows, heldBack, openPlan, pickView, setManual, settlePending, shownSends, workingLine, viewport };
})();
if (typeof module !== 'undefined') module.exports = WebConvo;
