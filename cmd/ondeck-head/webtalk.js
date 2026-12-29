// The phone's conductor screen: what it reads aloud, and when it may send.
// Spliced into webremote.html at its marker, after webconvo.js, which it uses
// (see webremote.go), and loaded directly by node for tests (webtalk_test.mjs).
//
// Pure functions: no DOM, no speech, no clock. They return new values and
// never change an argument.
//
// Only the answer to a message sent from the screen is read. st is one such
// wait, { open, last, convo, fresh, prompt, words, worked, was }:
//
//   last    the item he had seen when he sent, then the last one given
//   convo   the conversation it was sent in
//   fresh   it was sent to a conductor with no conversation yet
//   prompt  his message, once the conversation has it, and its words
//   worked  the conductor was seen working after that
//   was     the wait this one replaced, for a send that is refused
//
// The state the lobby publishes lags the conversation, and the page can sleep
// through any of it, so the conversation decides: the answer starts after his
// own message and ends at the text marked `end`, a turn's last words, at an
// item of kind `end`, a turn stopped short, or at a prompt that began another.
const WebTalk = (() => {
  const parse = (typeof WebConvo !== 'undefined' ? WebConvo : require('./webconvo.js')).markdown;

  // ---- words to speak ----

  // STAR and LINE stand in for a "*" or "_" that belongs to a path, a pattern
  // or a sum, so the parser does not take it for emphasis and drop it. BAR is a
  // "|" inside code, which would end a table's cell.
  const STAR = '\uE000', LINE = '\uE001', BAR = '\uE002';
  const isWord = (c) => /[A-Za-z0-9]/.test(c);
  function shield(src) {
    if (/[\uE000-\uE002]/.test(src)) return src;
    const bars = src.replace(/`[^`\n]+`/g, (code) => code.replace(/\\\||\|/g, (c) => (c === '|' ? BAR : c)));
    return bars.replace(/\*+|_+/g, (run, at) => {
      const prev = src[at - 1] || ' ', next = src[at + run.length] || ' ';
      if (/\s/.test(prev) || /\s/.test(next) || prev === '\\') return run;
      const ext = next === '.' && isWord(src[at + run.length + 1] || ' ');
      let keep = prev === '/' || prev === '=' || next === '/' || ext;
      if (run[0] === '*') {
        // Bold touches these more often than a pattern does: "**Yes**/**No**".
        if (run.length > 1) keep = prev === '/' && (next === '/' || ext);
        else keep = keep || (isWord(prev) && isWord(next));
      }
      return keep ? (run[0] === '*' ? STAR : LINE).repeat(run.length) : run;
    });
  }
  const unshield = (s) => s.replaceAll(STAR, '*').replaceAll(LINE, '_').replaceAll(BAR, '|');

  // flags puts the dashes that start a flag in words, since a voice may skip
  // them and he approves by ear: "--force" is "dash dash force". Code has flags
  // that start with a digit ("kill -9"); in prose that is a minus.
  function flags(s, code) {
    return s.replace(/(^|[\s"'`“‘([{=,;|&])(--?)(?!-)(?=(.?))/gu, (all, lead, dashes, next) => {
      const two = dashes === '--';
      if (two && /^$|[\s"'`”’)\]},.;:]/.test(next)) return lead + 'dash dash';
      const starts = /\p{L}/u.test(next) || (two ? /[\d<$[{]/.test(next)
        : code && (/[?@#<$]/.test(next) || (/\d/.test(next) && /^$|[\s"'`]/.test(lead))));
      return starts ? lead + (two ? 'dash dash ' : 'dash ') : all;
    });
  }

  function words(nodes) {
    return nodes.map((n, i) => {
      if (n.t === 'br') return '\n';
      if (n.t === 'code') return flags(n.v, true);
      if (n.t !== 's') return n.c ? words(n.c) : n.v;
      // The comma is where the struck part is heard to end.
      const on = nodes[i + 1];
      return 'struck out: ' + words(n.c) + (on && /^[^\S\n]/.test(on.v || '') ? ',' : '');
    }).join('');
  }

  function lines(blocks) {
    const out = [];
    for (const b of blocks) {
      if (b.t === 'code') out.push(flags((b.info ? b.info + '\n' : '') + b.text, true));
      else if (b.t === 'quote') out.push(lines(b.c));
      else if (b.t === 'table') for (const row of [b.head, ...b.rows]) out.push(row.map(words).filter((x) => x).join(', '));
      else if (b.t === 'list') {
        b.items.forEach((it, i) => {
          const number = b.ordered ? (it.n === undefined ? b.start + i : it.n) + '. ' : '';
          const task = it.task === null ? '' : it.task ? 'Done: ' : 'Not done: ';
          out.push(number + task + lines(it.c));
        });
      } else if (b.c) out.push(words(b.c));
    }
    return out.filter((x) => x).join('\n');
  }

  // speechText is a reply as words to speak: a line for each paragraph, list
  // item and table row, code as written but for the dashes of flags. No punctuation is added to end a
  // line, since it could be heard as part of a command; chunks pauses there.
  function speechText(markdown) {
    const src = markdown == null ? '' : String(markdown);
    const shielded = shield(src);
    const text = flags(lines(parse(shielded)), false);
    return (shielded === src ? text : unshield(text)).trim();
  }

  // speech is speechText of an item, or of an entry of take's say, and says so
  // when its words are not all there.
  function speech(it) {
    return speechText(it.text) + (it.cut || it.short ? '\nThat reply was cut off.' : '');
  }

  const PIECE = 200;

  // lastEnd is where the last match of re in s ends, 0 for none.
  function lastEnd(s, re) {
    let end = 0;
    for (const m of s.matchAll(re)) if (!/^\d+\.\s+$/.test(s.slice(0, m.index + m[0].length))) end = m.index + m[0].length;
    return end;
  }

  // chunks cuts text into pieces short enough for one utterance each: iOS can
  // stop inside a long one. A piece ends with its line, or, when that is too
  // long, after its last sentence, else comma, else space that fits.
  function chunks(text) {
    const out = [];
    for (let i = 0; i < text.length;) {
      const w = text.slice(i, i + PIECE);
      const line = /\n\s*/.exec(w);
      let n = line ? line.index + line[0].length : w.length;
      if (!line && i + n < text.length) {
        n = lastEnd(w, /[^\s.!?…][.!?…]+["'”’)\]]*\s+/g) || lastEnd(w, /\S,\s+/g) || lastEnd(w, /\S\s+/g) || PIECE;
        if (n === PIECE && /[\uD800-\uDBFF]/.test(w[n - 1])) n--;
      }
      out.push(text.slice(i, i + n));
      i += n;
    }
    return out;
  }

  // pickVoice is a voice for lang ("en-US") that the browser says runs on the
  // phone: one for the same region, else any, and of those a default one first
  // (WebKit calls every voice a default). null when there is none, and then
  // nothing may be spoken.
  function pickVoice(voices, lang) {
    const norm = (l) => String(l || '').toLowerCase().replaceAll('_', '-');
    const want = norm(lang), base = want.split('-')[0];
    const fit = (voices || []).filter((v) => v.localService === true && base && norm(v.lang).split('-')[0] === base);
    const near = fit.filter((v) => norm(v.lang) === want), from = near.length ? near : fit;
    return from.find((v) => v.default) || from[0] || null;
  }

  // ---- which items ----

  const create = () => ({ open: false, last: '', convo: '', fresh: false, prompt: '', words: '', worked: false, hushed: false, was: null });

  // after: whether item id a sits after b ("<offset>-<n>"); '' is before all.
  function after(a, b) {
    if (!b) return true;
    const [x, i] = a.split('-').map(Number), [y, j] = b.split('-').map(Number);
    return x !== y ? x > y : i > j;
  }

  // sent opens a wait in place of any other. lastId is the last item held and
  // convo the conversation's id, both as they were before the message went.
  // fresh: the lobby shows no conversation, so the answer comes in a new one.
  function sent(st, lastId, convo, fresh) {
    const was = st.open ? { ...st, was: null } : null;
    return { ...create(), open: true, last: fresh ? '' : lastId || '', convo: convo || '', fresh: !!fresh, was };
  }

  // refused takes back a sent whose message the lobby did not take: the answer
  // waited for before it, if any, is waited for again, from where it was.
  const refused = (st) => (st.hushed ? hush(st.was || create()) : st.was || create());

  // hush passes over the rest of the answer waited for. The next sent ends it.
  const hush = (st) => ({ ...st, hushed: true });

  // take gives what is new of the answer in items, the conversation convo.
  // busy is busy()'s answer. The wait closes at the end of the turn, or, for a
  // turn that has no marked end, when the conductor worked on
  // his message and is back. Until his message is there nothing is said: what
  // came before it is a turn that a notice started.
  function take(st, items, busy, convo) {
    const say = [];
    if (!st.open) return { st, say };
    convo = convo || '';
    let next = { ...st };
    if (st.fresh) {
      // Still none, or the page has yet to drop the one before.
      if (!convo || convo === st.convo) return { st, say };
      next = { ...next, convo, fresh: false };
    } else if (convo !== st.convo) {
      // None at all is a page between two answers; another is /clear's.
      return { st: convo ? { ...st, open: false } : st, say };
    }
    for (const it of items) {
      if (!after(it.id, next.last)) continue;
      if (!next.prompt) {
        if (it.kind === 'prompt' && it.phone) next = { ...next, prompt: it.id, last: it.id, words: it.text, was: null };
        continue;
      }
      // His own message can be written twice; any other that is no aside began
      // a turn of its own.
      const another = it.kind === 'prompt' && !it.aside && !(it.phone && it.text === next.words);
      if (another || it.kind === 'end') return { st: { ...next, open: false }, say };
      if (it.kind !== 'text') continue;
      if (!next.hushed) say.push({ id: it.id, text: it.text, ...((it.cut || it.short) && { cut: true }) });
      next.last = it.id;
      if (it.end) return { st: { ...next, open: false }, say };
    }
    if (next.prompt && busy === true) next.worked = true;
    if (next.worked && busy === false) next.open = false;
    return { st: next, say };
  }

  // ---- the conductor's state ----

  const dialogOpen = (session, detail) => session.dialog || !!(detail.focus && detail.focus.kind !== 'message');
  const atPrompt = (s) => s.waiting || !!s.resting;

  // holds: whether cv, the conversation held (WebConvo), has all that the
  // session view's stamp speaks of.
  const holds = (cv, stamp) => !!cv && cv.id === stamp.id && cv.rev >= stamp.rev;

  // busy: whether the conductor is at work or on a dialog, from the session
  // view detail. null while cv is behind it: "back at its prompt" must not close a wait whose last words are still
  // to be fetched.
  function busy(detail, cv) {
    const stamp = detail && detail.conversation;
    if (!stamp || !holds(cv, stamp)) return null;
    const s = detail.session;
    return !atPrompt(s) || !!s.blocked || dialogOpen(s, detail);
  }

  // place names where in the conversation a turn is: the part after the @. The
  // part before it is for one-tap replies (conductorTurn), and moves by itself.
  const place = (turn) => String(turn || '').split('@').slice(1).join('@');

  // halted is why the conductor needs its own view: something there has to be
  // answered or cleared. '' when nothing does.
  function halted(session, detail) {
    if (session.blocked) return 'The conductor is stopped ' + session.blocked + '.';
    if (dialogOpen(session, detail)) return 'The conductor has a question open.';
    if (/^Limited:/.test(session.state)) return 'The conductor has reached its usage limit.';
    return session.state === 'Error' ? 'The conductor stopped on an error.' : '';
  }

  const WORKING = 'The conductor is working.';

  // canSend: whether the conductor is at its prompt with nothing open, and
  // why not. While cv is behind, the turn he would answer is not the one he sees.
  // The lobby checks again, from the transcript.
  function canSend(session, detail, cv) {
    const no = (why) => ({ ok: false, why });
    if (!session) return no('The conductor is not running.');
    if (session.sleeping) return no('The conductor is asleep.');
    if (!detail) return no('Loading the conductor…');
    const halt = halted(session, detail);
    if (halt) return no(halt);
    // One just started has no conversation before its first message.
    const fresh = session.booting && !detail.conversation;
    if (!atPrompt(session) && !fresh) return no(session.booting ? 'The conductor is starting.' : WORKING);
    if (detail.conversation_error || !place(session.turn)) return no("Can't read the conductor's conversation.");
    if (detail.conversation && !holds(cv, detail.conversation)) return no('Loading the conversation…');
    return { ok: true, why: '' };
  }

  return { speechText, chunks, pickVoice, speech, create, sent, refused, hush, take, busy, place, halted, canSend, WORKING };
})();
if (typeof module !== 'undefined') module.exports = WebTalk;
