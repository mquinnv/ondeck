// The phone's conductor screen: what it reads aloud, when it may send, and what
// it does with the sound of a press of the talk button.
// Spliced into webremote.html at its marker, after webconvo.js, which it uses
// (see webremote.go), and loaded directly by node for tests (webtalk_test.mjs).
//
// Pure functions: no DOM, no speech, no clock. They return new values and
// never change an argument.
//
// Only the answer to a message sent from the screen is read. st is one such
// wait, { open, last, convo, fresh, prompt, words, worked, hushed, was }:
//
//   last    the item he had seen when he sent, then the last one given
//   convo   the conversation it was sent in
//   fresh   it was sent to a conductor with no conversation yet
//   prompt  his message, once the conversation has it, and its words
//   worked  the conductor was seen working after that
//   hushed  he pressed Stop: the rest of the answer is passed over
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

  // ---- hold to talk ----

  // hold is the state after event. asking lasts from the press to the first
  // sound (granted), so listening is never shown too early. The microphone is on in
  // asking and listening only; sending is the lobby turning sound into words.
  // An event that means nothing in a state leaves it as it is.
  const HOLD = {
    idle: { press: 'asking' },
    asking: { granted: 'listening', denied: 'idle', release: 'idle', slideOff: 'idle', hidden: 'idle', limit: 'idle', failed: 'idle' },
    listening: { release: 'sending', limit: 'sending', denied: 'idle', slideOff: 'idle', hidden: 'idle', failed: 'idle' },
    sending: { done: 'idle', failed: 'idle' },
  };
  const hold = (state, event) => (Object.hasOwn(HOLD[state], event) ? HOLD[state][event] : state);

  // plain is text as words between single spaces, compared without case,
  // apostrophes and doubled letters ("yesss").
  const undouble = (s) => s.replace(/(.)\1+/gu, '$1');
  const plain = (s) => ' ' + undouble(s.normalize('NFKC').toLowerCase().replace(/(\p{L})['’](?=\p{L})/gu, '$1')).replace(/[^\p{L}\p{N}]+/gu, ' ').trim() + ' ';
  const has = (said, list) => list.some((x) => said.includes(x));

  // agrees: whether spoken words hold any that the conductor could take as a
  // yes, or as the choice of something it offered. Text with nothing to go by,
  // or in another script, counts as one.
  const YES = ['yes', 'yeah', 'yea', 'yeh', 'yah', 'ya', 'yep', 'yeap', 'yup', 'yessir', 'aye', 'ok', 'o k', 'okay', 'okey', 'kay', 'k', 'sure', 'surely', 'alright', 'right',
    'correct', 'true', 'good', 'great', 'fine', 'cool', 'perfect', 'exactly', 'totally', 'absolutely', 'definitely', 'certainly', 'affirmative', 'indeed', 'of course', 'by all means', 'roger', 'copy that',
    'agree', 'agreed', 'accept', 'accepted', 'approve', 'approved', 'approval', 'confirm', 'confirmed', 'proceed', 'permission', 'allow', 'allowed', 'grant', 'granted', 'you bet', 'be my guest',
    'go', 'goahead', 'lets', 'please', 'carry on', 'continue', 'do it', 'do that', 'do so', 'do both', 'do them', 'do this', 'run it', 'run that', 'send', 'ship it', 'merge', 'delete',
    'make it so', 'you can', 'you may', 'that works', 'works for me', 'why not', 'no problem', 'no worries', 'no objection', 'no objections', 'no doubt', 'no reason not', 'no question', 'knock yourself out', 'what i want', 'uh huh', 'uhhuh', 'mm', 'hm', 'mhm', 'mmhmm',
    'si', 'sí', 'oui', 'ja', 'da', 'sim', 'claro',
    'one', 'two', 'three', 'four', 'five', 'six', 'seven', 'eight', 'nine', 'ten', 'eleven', 'twelve', 'first', 'second', 'third', 'fourth', 'fifth', 'last', 'both', 'all', 'option', 'number'].map(plain);
  function agrees(text) {
    if (typeof text !== 'string') return true;
    const said = plain(text);
    if (!/\p{L}/u.test(said) || /(?!\p{Script=Latin})\p{L}/u.test(said) || / \p{N}+(st|nd|rd|th)? /u.test(said)) return true;
    return has(said, YES);
  }

  // asks: whether the conductor's words ask him to agree to something. Any
  // question does but a plain open one ("Which session?"). null is a reply not known whole.
  const ASK = ['shall i', 'shall we', 'should i', 'should we', 'want me to', 'like me to', 'may i', 'can i', 'could i', 'ok to', 'okay to', 'ok if', 'okay if', 'how about', 'what about', 'what if', 'why dont i', 'why dont we',
    'does that sound', 'sound good', 'is that right', 'is this right', 'is that correct', 'is this correct', 'yes or no', 'say yes', 'a yes', 'your yes', 'go ahead', 'your ok', 'your okay', 'your word', 'say the word', 'just say',
    'let me know', 'do i', 'do we', 'yes to', 'say go', 'your answer', 'your go', 'wait for your', 'wait on your', 'awaiting your', 'y n', 'yes no', 'confirm', 'approve', 'approval', 'permission', 'up to you', 'your call', 'are you sure'].map(plain);
  // "Why not merge it?" and "What next: merge it?" are not open ones.
  const OPEN = /^ (what|whats|which|who|whos|whose|where|wheres|when|why(?! not )|how) /;
  const MORE = /[,;:()–—/[\]|"“”]|(?:^|[^\p{L}])['‘’]|['‘’](?!\p{L})|\s-|-\s|\s(or|and|but|then|if)\s/iu;
  // "What should I tell it?" asks for words. "What do you think should I merge?" and
  // "When should I merge?" ask for a yes. Words here are as plain writes them, without their doubles.
  const WORDS = /^ (what|which|who|where|how)( (?!(do|does|did|is|are|was|think|say|lok|loks|mean|means|sem|sems|fel|fels|sound|sounds|about|if) )[^ ]+){0,3} should (i|we) (?!do (?!((next|now|first|here|there) )*((with|about|for|in|on) |$)))/;
  const REPLY = / (reply|say|type|answer) ([^ ]+ ){0,3}((yes|yep|yeah|ok|okay|sure|y) |go ((and|to|then|if|when|for|or|so) |$))/;

  // waits: whether "waiting for your ..." is said to him. It always is, but for
  // "Alpha is still waiting for your answer": a subject that is a session, not
  // the conductor and not what it would do, and nothing else in between. Text is as in asks.
  const WAITS = / waiting (for|on) your /g;
  // As plain writes them: ben is been, stil is still.
  const OTHER = / (is|are|has ben|have ben)( (stil|now|also|just|already|curently))* waiting (for|on) your (answer|decision|reply|input) /g;
  const MINE = / (i|we|im|ive|il|id|were|weve|wel|wed) /;
  const THING = / (and|or|but|it|this|that|which|merge|pr|push|deploy|deployment|release|migration|deletion|proposal|command|change|commit|branch)( \p{N}+)? $/u;
  function waits(text) {
    let left = (plain(text).match(WAITS) || []).length;
    if (!left) return false;
    // Lines run on, but not into a new item or past an empty line.
    const clauses = text.replace(/\n[ \t]*(?=[\n\-*•>]|\d+[.)])/g, ';').split(/[.!?。;:,()–—]|\s-\s/);
    for (const c of clauses) {
      const said = plain(c);
      if (MINE.test(said)) continue;
      for (const m of said.matchAll(OTHER)) if (m.index > 0 && !THING.test(said.slice(Math.max(0, m.index - 40), m.index) + ' ')) left--;
    }
    return left > 0;
  }

  function asks(reply) {
    if (typeof reply !== 'string') return true;
    // The marks in code end and ask nothing.
    const text = reply.normalize('NFKC').replace(/`[^`\n]*`/g, (code) => code.replace(/[^\p{L}\p{N}'’]+/gu, ' '));
    if (waits(text) || REPLY.test(plain(text))) return true;
    // One pass over the ends of sentences: a pattern that looks for each start would take minutes on a long text.
    const rest = [], END = /[.!?。\n]|$/g;
    for (let from = 0; from <= text.length;) {
      END.lastIndex = from;
      const at = END.exec(text).index, q = text.slice(from, at), said = plain(q);
      if (REPLY.test(said)) return true;
      // The mark in an address asks nothing, and of several in a row the first counts.
      const mark = text[at] === '?' && !/^[\p{L}\p{N}=&/]/u.test(text.slice(at + 1, at + 3)) && !(at === from && text[at - 1] === '?');
      if (mark && (!OPEN.test(said) || MORE.test(q.replace(/^[^\p{L}\p{N}]+/u, '')))) return true;
      rest.push(mark && WORDS.test(said) ? said.replace(/ should (i|we) /, ' ') : said);
      from = at + 1;
    }
    // waits has judged these.
    return has(plain(rest.join(' ')).replace(/ waiting (for|on) your answer(?= )/g, ' waiting'), ASK);
  }

  // mayGo: whether spoken words may go to the conductor without a tap on Send.
  // reply is what it wrote since his last message. The transcriber now and then
  // writes "Yeah." for "No.", and the lobby takes anything he says after a
  // proposal for an answer, so what could be a yes, or is too short to tell,
  // waits; and so does everything while something is asked, a refusal too.
  function mayGo(text, reply) {
    if (agrees(text) || asks(reply)) return false;
    const refuses = /^ (no|nope|stop|dont|do not|cancel|wait) /.test(plain(text));
    return refuses || /\?["'”’)]*\s*$/.test(text) || text.split(/[^\p{L}\p{N}'’]+/u).filter((w) => w).length > 4;
  }

  // resample turns the microphone's sound, chunks of Float32 at rate, into
  // 16 kHz Int16. Each sample out is a weighted mean of those around its
  // moment (a windowed sinc). The weights pass up to about 6 kHz and are down to nothing at 8,
  // or what is above would be heard as speech below it. They repeat after a
  // whole number of samples, so each set is worked out once.
  const TO = 16000;
  function resample(chunks, rate) {
    let size = 0;
    for (const c of chunks) size += c.length;
    const all = new Float32Array(size);
    let at = 0;
    for (const c of chunks) { all.set(c, at); at += c.length; }
    rate = Math.round(rate);
    const gcd = (a, b) => (b ? gcd(b, a % b) : a), g = gcd(rate, TO), step = rate / g, sets = TO / g;
    const cut = 0.4375 * Math.min(rate, TO) / rate, half = Math.ceil(22 * Math.max(1, rate / TO)), weights = [];
    // weigh is for a moment part of the way from one sample to the next; the
    // first weight is of the sample half - 1 before it.
    const weigh = (part) => {
      const w = new Float32Array(2 * half);
      let sum = 0;
      for (let i = 0; i < w.length; i++) {
        const x = i - half + 1 - part, t = x / half;
        const sinc = x === 0 ? 2 * cut : Math.sin(2 * Math.PI * cut * x) / (Math.PI * x);
        w[i] = Math.abs(t) > 1 ? 0 : sinc * (0.42 + 0.5 * Math.cos(Math.PI * t) + 0.08 * Math.cos(2 * Math.PI * t));
        sum += w[i];
      }
      return w.map((v) => v / sum);
    };
    const out = new Int16Array(Math.floor(size * TO / rate));
    for (let n = 0; n < out.length; n++) {
      const pos = n * step, set = pos % sets, first = (pos - set) / sets - half + 1;
      const w = weights[set] || (weights[set] = weigh(set / sets));
      let v = 0;
      for (let i = Math.max(0, -first), end = Math.min(w.length, size - first); i < end; i++) v += w[i] * all[first + i];
      out[n] = Math.max(-32768, Math.min(32767, Math.round(v * 32768))) || 0;
    }
    return out;
  }

  return { hold, agrees, mayGo, resample, speechText, chunks, pickVoice, speech, create, sent, refused, hush, take, busy, place, halted, canSend, WORKING };
})();
if (typeof module !== 'undefined') module.exports = WebTalk;
