package main

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// untilHarness opens the page's own sheet at a fixed moment, in a zone that is
// not UTC, and works it as a person would.
const untilHarness = `
const NOW = Date.UTC(2026, 11, 29, 20, 15, 30); // Tue Dec 29, 3:15:30 PM in New York
Date.now = () => NOW;
const at = (...a) => Date.UTC(...a) / 1000;
const TOMORROW9 = at(2026, 11, 30, 14, 0), JAN5 = at(2027, 0, 5, 14, 0);
let pickers = 0;
N.prototype.setSelectionRange = () => {};
N.prototype.showPicker = () => { pickers++; };
const host = $('confirmHost'), input = $('input'), autosize = () => {};
const box = () => host.querySelector('textarea'), field = () => host.querySelector('input');
const btn = label => host.querySelectorAll('button').find(b => b.textContent === label);
const chipsOf = () => { const row = host.querySelector('.until-chips'); return row ? row.children : []; };
const chips = () => chipsOf().map(b => b.textContent + (b.attrs['aria-pressed'] === 'true' ? '*' : ''));
const errText = () => host.querySelector('.reason-err').textContent;
const typeAt = v => { field().value = v; field().on.input({}); };
const key = (n, key, o) => { const e = { key, preventDefault() { this.defaultPrevented = true; }, ...o }; n.on.keydown(e); return !!e.defaultPrevented; };
const flush = () => new Promise(r => setImmediate(r));
let got = [];
const sheet = until => { got = []; reasonSheet({ title: 't', body: 'b', goLabel: 'g', until }, 'why', (...a) => { got.push(a.filter(x => typeof x !== 'function')); return true; }); };
const submit = async () => { await btn('g').onclick(); return got; };
`

// untilSource is the page's own sheet over boardSource, with the names in own
// taken from the page in place of the harness's stand-ins.
func untilSource(t *testing.T, own bool) string {
	t.Helper()
	page := string(webRemoteHTML)
	src := boardSource(t)
	if own {
		for _, name := range []string{"deferSession", "editBlocker", "sleepSession", "undeferSleeper", "editSleeperBlocker"} {
			re := regexp.MustCompile(`(const |, )` + name + ` = (\([^)]*\)|n) => note\([^;]*?\)(, |;)`)
			m := re.FindStringSubmatch(src)
			if m == nil {
				t.Fatalf("boardHarness no longer stubs %s", name)
			}
			with := m[1]
			if m[3] == ";" {
				with = ";"
			}
			src = strings.Replace(src, m[0], with, 1)
		}
		src = strings.Replace(src, "const ;", "", 1)
		src += jsFunction(t, page, "deferSession") + "\n"
		for _, f := range []string{"undeferWithNote", "editBlocker", "sleepFailure", "sleepSession", "undeferSleeper", "editSleeperBlocker"} {
			src += jsWhole(t, page, f) + "\n"
		}
	}
	for _, f := range []string{"blockerParts", "localStamp", "untilRow", "reasonSheet"} {
		src += jsWhole(t, page, f) + "\n"
	}
	return "process.env.TZ = 'America/New_York';\n" + src + "const DEFER_REASON_MAX = 200;\n" + untilHarness
}

// The Until row: what each choice sends, and what it refuses.
func TestWebUntilRow(t *testing.T) {
	got := runPageHarness(t, untilSource(t, false)+`
(async () => {
  sheet(undefined); out.none = [chips(), field(), await submit()];

  sheet({ at: 0 }); out.open = [chips(), field().hidden, document.activeElement === box()]; out.noTime = await submit();

  sheet({ at: 0 }); btn('In 1 hour').onclick();
  out.hour = [chips(), field().hidden, field().value, host.querySelector('.until-left').textContent, await submit()];
  sheet({ at: 0 }); btn('Tomorrow 9 AM').onclick();
  out.tomorrow = [field().value, await submit()];

  sheet({ at: JAN5 }); out.set = [chips(), field().hidden, field().value, host.querySelector('.until-left').textContent, pickers, await submit()];
  sheet({ at: JAN5 }); btn('No time').onclick(); out.cleared = [chips(), field().hidden, await submit()];
  sheet({ at: JAN5 }); btn('Pick…').onclick(); out.kept = [field().value, pickers, document.activeElement === field()];
  btn('No time').onclick(); out.focusBack = document.activeElement === box();

  pickers = 0; N.prototype.showPicker = () => { pickers++; throw new Error('needs a tap'); };
  sheet({ at: 0, pick: true }); out.pick = [chips(), field().value, pickers, await submit()];
  delete N.prototype.showPicker;
  sheet({ at: 0, pick: true }); out.noPicker = field().value;

  sheet({ at: 0, pick: true }); typeAt(''); await submit();
  out.empty = [errText(), host.querySelector('.until-left').textContent, got.length, host.childNodes.length];
  typeAt('2026-12-29T15:15'); out.errGone = errText(); await submit();
  out.past = [errText(), got.length];
  btn('In 1 hour').onclick(); out.errGone2 = errText();
  typeAt('2027-01-05T09:00'); out.typed = [chips(), await submit()];
  console.log(JSON.stringify(out));
})();
`)
	const tomorrow9, jan5 = 1798639200.0, 1799157600.0
	all := func(sel int) []any {
		c := []any{"No time", "In 1 hour", "Tomorrow 9 AM", "Pick…"}
		c[sel] = c[sel].(string) + "*"
		return c
	}
	sent := func(at float64) []any { return []any{[]any{"why", at}} }
	wantHarness(t, got, map[string]any{
		"none":      []any{[]any{}, nil, []any{[]any{"why"}}},
		"open":      []any{all(0), true, true},
		"noTime":    sent(0),
		"hour":      []any{all(1), false, "2026-12-29T16:16", "in 1h0m", sent(1798578960)},
		"tomorrow":  []any{"2026-12-30T09:00", sent(tomorrow9)},
		"set":       []any{all(3), false, "2027-01-05T09:00", "in 6d17h", 0.0, sent(jan5)},
		"cleared":   []any{all(0), true, sent(0)},
		"kept":      []any{"2027-01-05T09:00", 1.0, true},
		"focusBack": true,
		"pick":      []any{all(3), "2026-12-30T09:00", 1.0, sent(tomorrow9)},
		"noPicker":  "2026-12-30T09:00",
		"empty":     []any{"Pick a date and time, or No time.", "", 0.0, 1.0},
		"errGone":   "",
		"past":      []any{"That time has passed.", 0.0},
		"errGone2":  "",
		"typed":     []any{all(3), sent(jan5)},
	})
}

// Enter and Escape in the field are the text box's, and a tapped chip leaves
// the focus, and so Enter, where it was.
func TestWebUntilKeys(t *testing.T) {
	got := runPageHarness(t, untilSource(t, false)+`
(async () => {
  sheet({ at: JAN5 });
  out.held = [key(field(), 'Enter', { repeat: true }), got.length];
  out.enter = [key(field(), 'Enter'), got.length]; await flush(); out.closed = host.childNodes.length;
  sheet({ at: JAN5 }); out.escape = [key(field(), 'Escape'), got.length, host.childNodes.length];
  sheet({ at: 0 }); let kept = 0;
  chipsOf().forEach(b => b.on.mousedown({ preventDefault() { kept++; } }));
  btn('In 1 hour').onclick(); out.chip = [kept, document.activeElement === box()];
  key(box(), 'Enter'); out.boxEnter = got.length;
  console.log(JSON.stringify(out));
})();
`)
	wantHarness(t, got, map[string]any{
		"held": []any{true, 0.0}, "enter": []any{true, 1.0}, "closed": 0.0,
		"escape": []any{true, 0.0, 0.0}, "chip": []any{4.0, true}, "boxEnter": 1.0,
	})
}

// blockerParts takes the time off by the pattern the glyph goes by, and only
// where there is a time.
func TestWebUntilBlockerParts(t *testing.T) {
	page := string(webRemoteHTML)
	reasons := []string{"until Tue Jan 5 9:00 AM · on Ana", "until Tue Jan 5 9:00 AM", "until 9:00 AM · a · b", "on Ana", "until Ana is back"}
	got := runPageHarness(t, untilSource(t, false)+`
const parts = (at, r) => { const p = blockerParts({ defer_until: at, defer_reason: r }); return [p.at, p.reason]; };
out.timed = `+jsStrings(reasons)+`.map(r => parts(JAN5, r)[1]);
out.at = parts(JAN5, 'until Tue Jan 5 9:00 AM')[0];
out.untimed = parts(undefined, 'until Tue Jan 5 9:00 AM · on Ana');
out.bare = parts(undefined, undefined);
console.log(JSON.stringify(out));
`)
	var want []any
	for _, r := range reasons {
		want = append(want, afterUntilText(r))
	}
	wantHarness(t, got, map[string]any{
		"timed": want, "at": 1799157600.0,
		"untimed": []any{0.0, "until Tue Jan 5 9:00 AM · on Ana"}, "bare": []any{0.0, ""},
	})
	re := regexp.MustCompile(`\^until .*?\|\$\)`)
	if a, b := re.FindString(jsWhole(t, page, "blockerGlyph")), re.FindString(jsWhole(t, page, "blockerParts")); a == "" || a != b {
		t.Errorf("blockerParts strips %q, blockerGlyph marks %q", b, a)
	}
}

func jsStrings(ss []string) string { return `["` + strings.Join(ss, `","`) + `"]` }

// Each sheet starts from the time already set, with the reason alone, sends
// both, and stays open when the time is refused. The Undefer sheets ask for no
// time.
func TestWebUntilSheets(t *testing.T) {
	got := runPageHarness(t, untilSource(t, true)+`
const timed = { deferred: true, defer_until: JAN5, defer_reason: 'until Tue Jan 5 9:00 AM · on Ana' };
S.sessions = [row('api'), row('late', timed), row('zed', { ...timed, sleeping: true })];
const ways = {
  defer: () => deferSession('api'), deferPick: () => deferSession('api', { pick: true }),
  edit: () => editBlocker('late'), editNew: () => editBlocker('api', { pick: true }),
  sleep: () => sleepSession('late', true), sleepPlain: () => sleepSession('late', false), sleepPick: () => sleepSession('api', false, { pick: true }),
  editAsleep: () => editBlocker('zed'),
  undefer: () => deferSession('late', { ask: true }), undeferAsleep: () => undeferSleeper('zed'),
};
let refuse = false;
api = async (path, body) => {
  if (refuse) throw Object.assign(new Error('that time has passed'), { code: 'when' });
  calls.push([path, body.reason, body.until]);
};
(async () => {
  for (const [k, go] of Object.entries(ways)) {
    S.view = WebConductor.LOBBY; go();
    const open = [box().value, chips().filter(c => c.endsWith('*')).join()];
    if (k.startsWith('undefer')) { out[k] = [...open, chips().length]; continue; }
    const save = host.querySelector('.cbtn.go');
    refuse = true; await save.onclick(); const refused = [errText(), host.childNodes.length];
    refuse = false; calls.length = 0; await save.onclick();
    out[k] = [...open, ...refused, calls[0], calls.at(-1), host.childNodes.length];
  }
  // The composer's text is the reason, and the time set stays.
  S.view = 'late'; $('input').value = 'typed'; sleepSession('late', true);
  out.composer = [box().value, field().value];
  console.log(JSON.stringify(out));
})();
`)
	const tomorrow9, jan5 = 1798639200.0, 1799157600.0
	row := func(reason, chip, said, path string, until float64, toast string) []any {
		return []any{reason, chip, said + ": that time has passed", 1.0, []any{path, reason, until}, toast, 0.0}
	}
	const deferAPI, sleepAPI = "/api/remote/defer", "/api/remote/sleep"
	wantHarness(t, got, map[string]any{
		"defer":         row("", "No time*", "Not deferred", deferAPI, 0, "toast Deferred api"),
		"deferPick":     row("", "Pick…*", "Not deferred", deferAPI, tomorrow9, "toast Deferred api"),
		"edit":          row("on Ana", "Pick…*", "Not saved", deferAPI, jan5, "toast Saved late’s blocker"),
		"editNew":       row("", "Pick…*", "Not saved", deferAPI, tomorrow9, "toast Saved api’s blocker"),
		"sleep":         row("on Ana", "Pick…*", "Not slept", sleepAPI, jan5, "toast Put late to sleep: on Ana"),
		"sleepPlain":    row("on Ana", "Pick…*", "Not slept", sleepAPI, jan5, "toast Put late to sleep: on Ana"),
		"sleepPick":     row("", "Pick…*", "Not slept", sleepAPI, tomorrow9, "toast Put api to sleep"),
		"editAsleep":    row("on Ana", "Pick…*", "Not saved", deferAPI, jan5, "toast Saved zed’s blocker"),
		"undefer":       []any{"", "", 0.0},
		"undeferAsleep": []any{"", "", 0.0},
		"composer":      []any{"typed", "2027-01-05T09:00"},
	})
	if reflect.DeepEqual(got["defer"], got["deferPick"]) {
		t.Error("opts.pick changes nothing")
	}
}

// The s key keeps a time already set, or the session would sleep past it and
// never wake; a blocker with no time is still asked for afresh.
func TestWebUntilPlainSleepKeepsTime(t *testing.T) {
	got := runPageHarness(t, untilSource(t, true)+`
S.sessions = [row('late', { deferred: true, defer_until: JAN5, defer_reason: 'until Tue Jan 5 9:00 AM · on Ana' }), row('held', { deferred: true, defer_reason: 'on Bo' })];
api = async (path, body) => { calls.push([path, body.name, body.reason, body.until]); };
const slept = async (name, draft) => {
  S.view = draft ? name : WebConductor.LOBBY; $('input').value = draft; calls.length = 0;
  sleepSession(name, false); await host.querySelector('.cbtn.go').onclick();
  return calls[0];
};
(async () => {
  out.timed = await slept('late', ''); out.composer = await slept('late', 'typed'); out.untimed = await slept('held', '');
  console.log(JSON.stringify(out));
})();
`)
	const path, jan5 = "/api/remote/sleep", 1799157600.0
	wantHarness(t, got, map[string]any{
		"timed":    []any{path, "late", "on Ana", jan5},
		"composer": []any{path, "late", "typed", jan5},
		"untimed":  []any{path, "held", "", 0.0},
	})
}
