package main

import "testing"

// A usage-limited state never reaches the remote's screen raw
// ("Limited:<unix>"): the phone header, the wide session head and the
// switchboard rows all say when the limit lifts, when that is known.
func TestRemoteLimitedStateInWords(t *testing.T) {
	page := string(webRemoteHTML)
	src := `
const at = new Date(); at.setHours(12, 0, 0, 0);
const st = sec => ({ name: 'l', state: 'Limited:' + sec, state_emoji: 'E' });
`
	for _, f := range []string{"voiceIdle", "stateWord", "stateText", "swRowState"} {
		src += jsWhole(t, page, f) + "\n"
	}
	got := runPageHarness(t, src+`
const lim = st(at.getTime() / 1000), word = stateWord(lim);
console.log(JSON.stringify({
  words: /^Limited · until /.test(word) && !/\d{6}/.test(word),
  text: stateText(lim) === 'E ' + word,
  row: swRowState(lim, false, 0)[1] === word,
  unknown: [stateWord(st('0')), stateWord(st(''))],
  other: [stateWord({ state: 'Idle' }), stateWord({})],
}));
`)
	wantHarness(t, got, map[string]any{
		"words": true, "text": true, "row": true,
		"unknown": []any{"Limited", "Limited"}, "other": []any{"Idle", ""},
	})
}
