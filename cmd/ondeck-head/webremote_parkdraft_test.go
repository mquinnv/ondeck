package main

import "testing"

// parkDraftHarness drives the page's real awaitNewTick, goView and draft
// helpers against a stub composer.
const parkDraftHarness = `
const LOBBY = WebConductor.LOBBY;
const els = { input: { value: '' } };
const $ = id => els[id];
const PAL = { q: '' }, KEYS = {}, TK = { name: '', kept: '' };
const swShown = () => S.view === LOBBY;
let palOpen = false; const paletteOpen = () => palOpen;
let S, toasts = [];
const byName = n => S.sessions.find(s => s.name === n);
const toast = m => toasts.push(m);
const outgoing = () => S.sending, renderThumbs = () => {}, autosize = () => {}, pollDetail = () => {}, closeSheet = () => {}, openConvo = () => {};
function start(view, atLaunch, now, extra) {
  toasts = [];
  els.input.value = now;
  S = { view, drafts: new Map(), images: new Map(), sending: !!(extra && extra.sending), headless: [],
    get current() { return this.view === LOBBY ? null : this.view; },
    sessions: [{ name: 'old' }, { name: 'other' }, { name: 'new' }],
    awaitNew: { name: 'new', draft: atLaunch, until: Date.now() + 30000 } };
  awaitNewTick();
}
const out = {};
start('old', 'half', 'half');
out.opened = S.view; out.newBox = els.input.value; out.told = toasts.length === 1 && toasts[0].includes('old');
goView('other'); out.otherBox = els.input.value;
goView('old'); out.oldBox = els.input.value; out.left = S.drafts.size;

start('old', 'half', 'half more');
out.typingView = S.view; out.typingBox = els.input.value;
start('old', undefined, 'half');
out.wokenView = S.view;
start('old', 'half', 'half', { sending: true });
out.sendingView = S.view; out.sendingBox = els.input.value;
start(LOBBY, 'loose', 'loose');
out.lobbyView = S.view; out.lobbyBox = els.input.value; out.lobbyTold = toasts.length;

// Nor does it break into a search on the switchboard, until that is over.
PAL.q = 'do'; start(LOBBY, '', ''); out.searchView = S.view === LOBBY && PAL.q === 'do';
PAL.q = ''; awaitNewTick(); out.searchedView = S.view;
// Nor into the palette over a session.
palOpen = true; start('old', '', ''); out.paletteView = S.view; palOpen = false; awaitNewTick(); out.closedView = S.view;

// A carried draft is never overwritten by a parked one.
start('old', 'half', 'half');
els.input.value = 'carried'; goView('old');
out.carriedBox = els.input.value; out.stillParked = S.drafts.get('old');

// The session ended: its name may be reused, so the draft must not wait there.
start('old', 'half', 'half');
S.sessions = [{ name: 'new' }]; S.headless = ['old']; toasts = []; pruneDrafts();
out.headlessKept = S.drafts.size;
S.headless = []; pruneDrafts();
out.endedLeft = S.drafts.size; out.endedQuoted = toasts.length === 1 && toasts[0].includes('half');
console.log(JSON.stringify(out));
`

// TestWebRemoteNewSessionOpensOverDraft: a session started from the phone
// opens even with unsent text in the composer. The text stays with the
// session it was written for and returns with it. Text typed since Start, a
// send in flight, and a woken sleeper still hold the view.
func TestWebRemoteNewSessionOpensOverDraft(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConductorJS) + "\n"
	for _, f := range []string{"goView", "parkDraft", "restoreDraft", "pruneDrafts", "unsentOther", "talkKeep", "palHolds", "awaitNewTick"} {
		src += jsFunction(t, page, f) + "\n"
	}
	wantHarness(t, runPageHarness(t, src+parkDraftHarness), map[string]any{
		"opened": "new", "newBox": "", "told": true,
		"otherBox": "", "oldBox": "half", "left": 0.0,
		"typingView": "old", "typingBox": "half more",
		"wokenView": "old", "sendingView": "old", "sendingBox": "half",
		"lobbyView": "new", "lobbyBox": "loose", "lobbyTold": 1.0,
		"searchView": true, "searchedView": "new", "paletteView": "old", "closedView": "new",
		"carriedBox": "carried", "stillParked": "half",
		"headlessKept": 1.0, "endedLeft": 0.0, "endedQuoted": true,
	})
}
