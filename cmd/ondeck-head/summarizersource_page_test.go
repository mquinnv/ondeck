package main

import "testing"

// The phone page says why suggestions are off, in the server's words, and
// switches them on from its own polls when the key arrives: no reload.
func TestWebRemoteSaysWhySuggestionsAreOff(t *testing.T) {
	page := string(webRemoteHTML)
	src := string(webConvoJS) + fakeDOM
	for _, f := range []string{"inlineNodes", "mdNodes", "convoStale", "askNodes", "termButton", "termNote", "renderDecision", "answerNodes", "atPrompt",
		"offeredQuestion", "dialogFocusQuestion", "suggestionChip", "liveChips"} {
		src += jsWhole(t, page, f) + "\n"
	}
	src += jsBlock(t, page, "const DEC = {") + "\n" + jsFunction(t, page, "pollQueue") + `
const CUT_MSG = '', showView = () => {}, sendWithUndo = () => {}, loadIntoComposer = () => {}, attachLongPress = () => {};
const WIDE = { matches: false };
const S = { replies: [], suggestOn: true, suggestOff: '', detailError: '', current: '' };
const CV = { cv: WebConvo.create('a'), view: { view: 'chat' } };
const WebConductor = { bannerStyle: b => b };
let queueTimer = null, queueSeq = 0, reply = null;
const inside = true;
document.hidden = true;
globalThis.setTimeout = () => 0;
const api = async () => reply;
const applyPriorityHolds = () => {}, renderMeters = () => {}, setSignedOut = () => {}, forgetStale = () => {}, pruneDrafts = () => {},
  settleEndPending = () => {}, awaitNewTick = () => {}, conductTick = () => {}, render = () => {}, byName = () => null, sessionVanished = () => {};
const pageError = e => { throw e; };
const ds = { name: 'a', episode: 'e', waiting: true };
// One queue poll and one session poll, then the Suggested section's text.
const shown = async (q, suggestions) => {
  reply = { sessions: [], queue: [], ...q };
  await pollQueue();
  const node = renderDecision(ds, { session: ds, screen: 'x', focus: { kind: 'message', text: 'hi' }, suggestions }).node;
  return classed(node, 'suggestions')[0].textContent;
};
(async () => {
  const off = { status: 'off' };
  const out = {};
  out.disabled = await shown({ suggest: false, suggest_off: 'REASON ONE' }, off);
  out.unreadable = await shown({ suggest: false, suggest_off: 'REASON TWO' }, off);
  out.older = await shown({ suggest: false }, off);
  out.between = await shown({ suggest: true }, off);
  out.on = await shown({ suggest: true }, { status: 'ready', items: [{ label: 'Go on', text: 'go on' }] });
  console.log(JSON.stringify(out));
})();
`
	got := runPageHarness(t, src)
	wantHarness(t, got, map[string]any{
		"disabled":   "Suggestions are off: REASON ONE.",
		"unreadable": "Suggestions are off: REASON TWO.",
		"older":      "Suggestions are off.",
		"between":    "Suggestions appear once the session loads.",
	})
	if s, _ := got["on"].(string); s == "" || s == "Suggestions are off." {
		t.Errorf("with the key there = %q, want the drafted reply", s)
	}
}
