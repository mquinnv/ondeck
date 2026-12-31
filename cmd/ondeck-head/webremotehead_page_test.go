package main

import (
	"strings"
	"testing"
)

// headHarness is what the page's header functions need around them: a phone
// with one open session, and a browser that keeps the fold in kept.
const headHarness = `
const WIDE = { matches: false };
const ids = {}, $ = id => ids[id] = ids[id] || el('div');
let kept = {}, broken = false;
const localStorage = {
  getItem(k) { if (broken) throw new Error('no'); return k in kept ? kept[k] : null; },
  setItem(k, v) { if (broken) throw new Error('no'); kept[k] = v; },
};
let inside = true;
const S = { sessions: [], current: 'a', online: true, queue: ['b', 'c', 'd'], detail: null, conduct: true, viewByConductor: true, accounts: [], accessUrl: '', accessAsked: false };
const row = { name: 'a', emoji: '📞', state: 'Awaiting', state_emoji: '🙋', waiting: true, since: new Date(Date.now() - 5000).toISOString(), topic: 'the topic', summary: 'the work',
  prompt: 'the prompt', description: 'the project', parent: 'boss', children: ['kid'], pr: '#7', pr_url: 'https://example.com/7', pr_state: 'open', model: 'opus', context_pct: 42 };
let rows = { a: row, kid: { name: 'kid' } };
const byName = n => rows[n] || null, openSession = () => {};
const KEYS = {}, swRowState = () => ['', 'waiting', 'wait'], swDuration = () => '5s', swAccountColor = () => '', swThreshold = () => '';
const meterNode = (l, w) => el('span', 'meter', l + w.used_pct + '%');
const swMeterBar = () => el('span'), swMeterRow = () => el('div');
const WebConductor = { isSnoozed: () => false };
$('headInfo').append($('headSwatch'), $('headAbout'));
$('headBtns').append($('listBtn'), $('headMore'));
$('actions').append($('viewBtn'));
const shown = n => !n.hidden && !n.classList.contains('hidden');
const measureHead = () => {};
let headResized = () => {};
class ResizeObserver { constructor(f) { headResized = f; } observe() {} }
const out = {};
`

// headSource is the page's own header code over headHarness; HEAD is made by
// the call to open, as on a page load.
func headSource(t *testing.T) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := fakeDOM + headHarness
	for _, f := range []string{"storedHead", "typing", "headOpen", "setHeadOpen", "closeHead", "foldHead", "voiceListed", "aboutLine", "headRows", "headAbout", "budgetFor", "renderHead", "sessionInfo", "fillKept", "svTop", "makeSvTop", "svHead",
		"familyLine", "prChip", "stateWord", "stateText", "voiceIdle", "stateClass", "swatch", "ago", "blockerGlyph"} {
		src += jsWhole(t, page, f) + "\n"
	}
	return src + jsLine(t, page, "PR_CHECKS") + "\n" + jsLine(t, page, "FIT") + "\n" + jsBlock(t, page, "const store = {") + jsLine(t, page, "HEAD_KEY") + "\n" +
		jsBlock(t, page, "const HEAD = {") + `
const load = () => { HEAD.open = storedHead(); };
const both = () => [false, true].map(w => { WIDE.matches = w; const o = headOpen(); WIDE.matches = false; return o; });
`
}

// Folded or open is kept for the phone, and anything but a choice in the
// store, or no store, is folded. A wide screen's head does not fold: what is
// stored for either, or was by an older page, changes nothing there.
func TestWebRemoteHeadChoice(t *testing.T) {
	got := runPageHarness(t, headSource(t)+`
load(); out.fresh = both();
setHeadOpen(true); out.opened = both(); out.kept = { ...kept }; load(); out.reloaded = both();
setHeadOpen(false); out.folded = both(); out.keptFolded = { ...kept };
kept = { 'ondeck.remote.head.phone': 'true' }; load(); out.junk = both();
broken = true; load(); out.broken = both();
// What cannot be kept still holds until the page goes.
setHeadOpen(true); renderHead(row); out.brokenOpened = [both(), shown($('headExtra'))];
broken = false;
// The wide head is the same whatever is stored, and none of it is an expander.
const wideHead = store => { kept = store; load(); WIDE.matches = true; renderHead(row); const top = svTop(row, document.createDocumentFragment());
  const l = [top.textContent, top.all(n => n === $('headMore')).length, shown($('headExtra'))]; WIDE.matches = false; return l; };
const plain = wideHead({});
out.wide = [plain.slice(1), ...['folded', 'open'].map(v => JSON.stringify(wideHead({ 'ondeck.remote.head.wide': v, 'ondeck.remote.head.phone': v })) === JSON.stringify(plain))];
kept = { 'ondeck.remote.head.phone': 'open' }; load(); renderHead(row); out.phoneAfter = [shown($('headExtra')), $('headMore').parentNode === $('headBtns'), { ...kept }];
console.log(JSON.stringify(out));
`)
	phone := "ondeck.remote.head.phone"
	folded, open := []any{false, false}, []any{true, false}
	wantHarness(t, got, map[string]any{
		"fresh": folded, "opened": open, "kept": map[string]any{phone: "open"}, "reloaded": open,
		"folded": folded, "keptFolded": map[string]any{phone: "folded"},
		"junk": folded, "broken": folded, "brokenOpened": []any{open, true},
		"wide": []any{[]any{0.0, false}, true, true}, "phoneAfter": []any{true, true, map[string]any{phone: "open"}},
	})
}

// The phone's line: the open session's name and state and the bare count, or
// ondeck and what the count means. What it folds has the rest of the session,
// and a sleeping one's is in main instead.
func TestWebRemoteHeadLine(t *testing.T) {
	got := runPageHarness(t, headSource(t)+`
const line = () => [$('headName').textContent, shown($('headState')) ? $('headState').textContent : null, $('count').textContent, shown($('viewBtn')), shown($('headMore'))];
load(); renderHead(row); out.session = line(); out.folded = shown($('headExtra'));
out.aria = $('headMore').attrs['aria-expanded'];
setHeadOpen(true); out.ariaOpen = $('headMore').attrs['aria-expanded'];
const info = $('headInfo').textContent;
out.info = ['#7', 'the topic', 'the work', 'boss', 'kid', 'opus', 'ctx 42%'].filter(x => !info.includes(x));
// Nothing the line above it says, and no description beside the session's own words.
out.twice = [classed($('headInfo'), 'sess-name').length, ...['Awaiting', 'the project', 'the prompt'].map(x => info.includes(x))];
renderHead({ ...row, topic: '', summary: '', prompt: '' }); out.onlyProject = $('headInfo').textContent.includes('the project');
// A name the line cuts is whole here, with its PR.
$('headName').scrollWidth = 200; $('headName').clientWidth = 90; renderHead(row);
out.cutName = classed($('headInfo'), 'sess-name').map(n => n.textContent); $('headName').scrollWidth = 90; renderHead(row);
// The conductor screen's line has no name of its session, so this has it.
S.talk = true; renderHead(row); out.talkName = [$('headName').textContent, ...classed($('headInfo'), 'sess-name').map(n => n.textContent)]; S.talk = false; renderHead(row);
renderHead(null); out.none = [line(), shown($('headInfo'))];
S.queue = []; renderHead(null); out.clear = $('count').textContent; renderHead(row); out.zero = $('count').textContent;
const asleep = { ...row, sleeping: true, slept_at: new Date(Date.now() - 7500000).toISOString(), deferred: true, defer_reason: 'the review' };
S.queue = ['b']; S.online = false;
out.offline = [row, asleep, null].map(s => { renderHead(s); return [$('count').textContent, $('count').classList.contains('hot')]; });
S.online = true; renderHead(row); out.onlineAgain = $('count').textContent;
// The line cuts a long state, so the whole of it is in what opens.
$('headState').scrollWidth = 200; $('headState').clientWidth = 90;
renderHead({ ...row, state: 'Tool:AskUserQuestion', state_emoji: '🔧' }); out.wholeState = $('headInfo').textContent.includes('🔧 Tool:AskUserQuestion'); $('headState').scrollWidth = 90;
out.wholeSleep = sessionInfo(asleep).map(n => n.textContent).join(' ').includes('SLEEP · 2h05');
// The newest detail answer is what is shown.
S.detail = { session: { ...row, topic: 'a newer topic' } }; renderHead(row); out.newer = $('headInfo').textContent.includes('a newer topic');
S.detail = { session: { ...row, name: 'z', topic: 'another' } }; renderHead(row); out.other = $('headInfo').textContent.includes('another');
// The queue's row says whether it sleeps, as for the view under the header.
S.detail = { session: asleep }; renderHead(row); out.notYetAsleep = [$('headState').textContent, shown($('viewBtn'))]; S.detail = null;
renderHead(asleep); out.sleeping = [$('headState').textContent, $('headState').className, shown($('viewBtn')), shown($('headInfo'))];
const about = sessionInfo(asleep).map(n => n.textContent).join(' ');
out.sleepInfo = ['the topic', 'the work', 'the prompt', 'the review', 'opus'].filter(x => !about.includes(x));
// On a wide screen the terminal switch is the first of the key chips.
$('actions').append($('skipBtn'));
WIDE.matches = true; renderHead(row); out.wide = [$('actions').firstChild === $('viewBtn'), shown($('viewBtn'))];
WIDE.matches = false; renderHead(row); out.back = $('headBtns').childNodes.indexOf($('viewBtn')) === $('headBtns').childNodes.indexOf($('headMore')) - 1;
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"session": []any{"📞 a", "Awaiting", "3", true, true}, "folded": false, "aria": "false", "ariaOpen": "true",
		"info": []any{}, "twice": []any{0.0, false, false, false}, "onlyProject": true, "cutName": []any{"📞 a#7"}, "talkName": []any{"Conductor", "📞 a#7"},
		"none":  []any{[]any{"ondeck", nil, "3 waiting", false, true}, false},
		"clear": "all clear", "zero": "0", "onlineAgain": "1", "notYetAsleep": []any{"Awaiting", true}, "wholeState": true, "wholeSleep": true,
		"offline": []any{[]any{"offline", false}, []any{"offline", false}, []any{"offline", false}}, "newer": true, "other": false,
		"sleeping": []any{"SLEEP · 2h05", "pill sleep", false, false}, "sleepInfo": []any{},
		"wide": []any{true, true}, "back": true,
	})
}

// Under the phone's name line is one line, what the session is about: its topic,
// else what it is doing, else your last prompt, else the project. An open header
// says it whole, so the line goes; over the keyboard, which folds that, it stays.
func TestWebRemoteHeadAbout(t *testing.T) {
	got := runPageHarness(t, headSource(t)+`
const sub = $('headSub');
const look = s => { renderHead(s); return shown(sub) ? sub.children.map(n => n.textContent) : null; };
load();
out.all = look(row); out.titles = sub.children.map(n => n.title);
const noTopic = { ...row, topic: '  \n' }, noWork = { ...noTopic, summary: '' }, noPrompt = { ...noWork, prompt: '' };
out.order = [noTopic, noWork, noPrompt, { ...noPrompt, description: '' }].map(look);
out.folded = look({ ...noWork, prompt: ' a\n\nb ' });
// The newest detail answer is what is shown.
S.detail = { session: { ...row, topic: 'a newer topic' } }; out.newer = look(row); S.detail = null;
// A poll with the same words leaves the line alone.
look(row); const was = sub.children[0]; look({ ...row, context_pct: 50 }); out.same = was === sub.children[0];
setHeadOpen(true); out.opened = [look(row), shown($('headExtra'))];
FIT.chat = FIT.kb = true;
out.keyboard = [look(row), shown($('headExtra'))];
FIT.chat = FIT.kb = false; setHeadOpen(false); out.closed = shown(sub);
out.none = look(null);
out.sleeping = look({ ...row, sleeping: true, slept_at: row.since });
WIDE.matches = true; out.wide = look(row);
console.log(JSON.stringify(out));
`)
	topic := []any{"the topic"}
	wantHarness(t, got, map[string]any{
		"all": topic, "titles": topic,
		"order":  []any{[]any{"now ❯ the work"}, []any{"last ❯ the prompt"}, []any{"the project"}, nil},
		"folded": []any{"last ❯ a b"}, "newer": []any{"a newer topic"}, "same": true,
		"opened": []any{nil, true}, "keyboard": []any{topic, false}, "closed": true,
		"none": nil, "sleeping": topic, "wide": nil,
	})
}

// A poll leaves an open header open and every button in it, and the expander,
// where they were, and so every link in a wide screen's: a tap or the focus on one is not lost. Only what changed is
// drawn again.
func TestWebRemoteHeadKeepsThroughPolls(t *testing.T) {
	got := runPageHarness(t, headSource(t)+`
let moves = 0;
[$('headMore'), $('viewBtn')].forEach(n => { const was = n.remove; n.remove = function () { moves++; was.call(this); }; });
load(); renderHead(row); setHeadOpen(true); moves = 0;
const btns = r => tags(r, 'button').concat(tags(r, 'a'));
const a = btns($('headInfo'));
const later = { ...row, since: new Date(Date.now() - 9000).toISOString(), context_pct: 43 };
renderHead(later);
const same = (x, y) => x.length > 0 && x.length === y.length && x.every((n, i) => n === y[i]);
out.phone = [shown($('headExtra')), same(a, btns($('headInfo'))), moves, $('headInfo').textContent.includes('ctx 43%')];
renderHead({ ...later, topic: 'changed', parent: '' }); out.changed = [$('headInfo').textContent.includes('changed'), $('headInfo').textContent.includes('boss')];

WIDE.matches = true; renderHead(row);
const main = el('div'); LIVE = main;
const bar = () => { const f = document.createDocumentFragment(), b = el('div', 'banner', 'Refresh failed'); f.append(b); return f; };
const top = svTop(row, bar()); main.append(top); moves = 0;
const w = btns(top);
renderHead(later); out.wideSame = [svTop(later, bar()) === top, same(w, btns(top)), moves];
out.wide = [classed(top, 'banner').length, classed(top, 'sv-name').length];
console.log(JSON.stringify(out));
`)
	wantHarness(t, got, map[string]any{
		"phone": []any{true, true, 0.0, true}, "changed": []any{true, false},
		"wideSame": []any{true, true, 0.0}, "wide": []any{1.0, 1.0},
	})
}

// The phone's Voice button, beside New in the opened header: there while no
// conductor is listed, as polls go. A tap folds the header, for now only, and
// asks the lobby once; the session opens when it is listed.
func TestWebRemoteHeadVoice(t *testing.T) {
	page := string(webRemoteHTML)
	src := headSource(t)
	for _, l := range []string{"voiceStarting", "NEW_TIMEOUT_MS"} {
		src += jsLine(t, page, l) + "\n"
	}
	src += jsFunction(t, page, "startVoice") + "\n" + jsWhole(t, page, "sleepFailure") + "\n" + jsWhole(t, page, "awaitNewTick") + "\n" + jsWhole(t, page, "parkDraft") + "\n"
	i := strings.Index(page, "\n$('voiceBtn').onclick")
	if i < 0 {
		t.Fatal("the Voice button does nothing")
	}
	line, _, _ := strings.Cut(page[i+1:], "\n")
	got := runPageHarness(t, src+line+`
const said = [], took = () => said.splice(0), toast = m => said.push(m);
const pollQueue = () => {}, handleWriteFailure = () => false, palHolds = () => false, outgoing = () => false, autosize = () => {}, closeSheet = () => {};
const goView = v => { S.view = S.current = v; };
let answer; const api = (path, body) => { said.push(path + ' ' + JSON.stringify(body)); return new Promise((ok, no) => { answer = e => { e ? no(e) : ok({ name: 'voice' }); }; }); };
const done = async e => { answer(e); for (let i = 0; i < 5; i++) await null; };
const voice = { ...row, name: 'voice', voice: true }, b = $('voiceBtn');
const poll = (...l) => { S.sessions = l; rows = Object.fromEntries(l.map(s => [s.name, s])); awaitNewTick(); renderHead(byName(S.current)); };
(async () => {
  Object.assign(S, { view: 'a', drafts: new Map(), awaitNew: null, viewByConductor: false });
  load(); setHeadOpen(true);
  out.shown = [[row], [row, voice], [row], [{ ...row, name: 'voice' }]].map(l => { poll(...l); return shown(b); });
  goView('a'); poll(row); $('input').value = 'a draft';
  b.onclick(); out.tap = [took(), shown($('headExtra')), { ...kept }];
  setHeadOpen(true); b.onclick(); out.second = took();
  await done(); poll(row); out.up = [took(), S.view];
  poll(row, voice); out.opened = [took(), S.view, S.drafts.get('a'), $('input').value, shown(b)];
  goView('a'); poll(row); b.onclick(); took(); await done({ code: 'launch', message: 'voice conductor: why' }); poll(row); out.failed = [took(), S.view, shown(b)];
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"shown":  []any{true, false, true, true},
		"tap":    []any{[]any{"Starting the voice conductor…", "/api/remote/voice {}"}, false, map[string]any{"ondeck.remote.head.phone": "open"}},
		"second": []any{"Already starting the voice conductor…"},
		"up":     []any{[]any{"Voice conductor started; opening it…"}, "a"},
		"opened": []any{[]any{"Your draft is kept with a. Type /voice call in the voice session to start the call"}, "voice", "a draft", "", false},
		"failed": []any{[]any{"voice conductor: why"}, "a", true},
	})
}

// A PR is a link only to the web, and never hands the new page this one.
func TestWebRemotePRLink(t *testing.T) {
	got := runPageHarness(t, headSource(t)+`
const chip = url => { const c = prChip({ ...row, pr_url: url }, true); return [c.tag, c.href || '', c.rel || '', c.target || '', c.textContent, c.className]; };
out.web = chip('https://example.com/7'); out.plain = chip('http://example.com/7');
out.script = chip('javascript:alert(1)'); out.hidden = chip(' javascript:alert("https://example.com")'); out.none = chip('');
console.log(JSON.stringify(out));
`)
	link := func(url string) any {
		return []any{"a", url, "noopener noreferrer", "_blank", "#7", "prchip pr-open"}
	}
	text := []any{"span", "", "", "", "#7", "prchip pr-open"}
	wantHarness(t, got, map[string]any{
		"web": link("https://example.com/7"), "plain": link("http://example.com/7"),
		"script": text, "hidden": text, "none": text,
	})
}

// The Cloudflare sign-in link: shown once inside when the lobby gives an
// access_url and this page is not already served from that host, in the
// opened header on a phone and on the header line when wide; never for an
// unusable address.
func TestWebRemoteCloudflareLink(t *testing.T) {
	page := string(webRemoteHTML)
	src := headSource(t) + jsWhole(t, page, "accessLinkHref") + "\n" + jsFunction(t, page, "loadAccessUrl") + `
let answer = {}, host = 'tail.example.ts.net', asked = 0;
const location = { get hostname() { return host; } };
const api = async path => { asked++; if (path !== '/api/remote/access') throw new Error(path); if (answer instanceof Error) throw answer; return answer; };
console.error = () => {};
(async () => {
  load();
  const cf = $('cfLink');
  const look = () => ({ shown: shown(cf), href: shown(cf) ? cf.href : '', in: cf.parentNode === $('headActs') ? 'acts' : cf.parentNode === $('headBtns') ? 'btns' : '?' });
  const ask = async (a, h, wide) => {
    S.accessUrl = ''; S.accessAsked = false; answer = a; host = h; asked = 0; WIDE.matches = wide; inside = true;
    await loadAccessUrl(); await loadAccessUrl();
    return [look(), asked];
  };
  out.phone = await ask({ control: true, access_url: 'https://fleet.example.com/remote' }, 'tail.example.ts.net', false);
  out.wide = await ask({ control: true, access_url: 'https://fleet.example.com/remote' }, 'tail.example.ts.net', true);
  out.sameHost = await ask({ control: true, access_url: 'https://fleet.example.com/remote' }, 'fleet.example.com', false);
  out.empty = await ask({ control: true }, 'tail.example.ts.net', false);
  out.script = await ask({ control: true, access_url: 'javascript:alert(1)' }, 'tail.example.ts.net', false);
  out.failed = await ask(new Error('offline'), 'tail.example.ts.net', false);
  // Not inside: no link, even with an address on hand.
  S.accessUrl = 'https://fleet.example.com/remote'; inside = false; renderHead(null); out.outside = look().shown;
  console.log(JSON.stringify(out));
})();
`
	link := map[string]any{"shown": true, "href": "https://fleet.example.com/remote"}
	with := func(in string) any { return []any{map[string]any{"shown": true, "href": link["href"], "in": in}, 1.0} }
	none := func(in string) any { return []any{map[string]any{"shown": false, "href": "", "in": in}, 1.0} }
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"phone": with("acts"), "wide": with("btns"),
		"sameHost": none("acts"), "empty": none("acts"), "script": none("acts"), "failed": none("acts"),
		"outside": false,
	})
}
