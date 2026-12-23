package main

import (
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// webKeyMapBody is the source of one of the page's key maps, from its
// declaration to the closing "];" at the start of a line.
func webKeyMapBody(t *testing.T, page, name string) string {
	t.Helper()
	start := strings.Index(page, "const "+name+" = [")
	if start < 0 {
		t.Fatalf("page does not define %s", name)
	}
	end := strings.Index(page[start:], "\n];")
	if end < 0 {
		t.Fatalf("%s has no closing ];", name)
	}
	return page[start : start+end]
}

// webFooterKeys reads a footer constant ('? keys · j/k select · ...') and
// returns the event keys its entries name, as the key maps spell them.
func webFooterKeys(t *testing.T, page, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`const ` + name + ` = '([^']*)'`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("page does not define %s", name)
	}
	named := map[string]string{"space": " ", "esc": "Escape", "tab": "Tab"}
	var keys []string
	for _, entry := range strings.Split(m[1], " · ") {
		tok := strings.Fields(entry)[0]
		alts := []string{tok}
		if tok != "1-9" && strings.Contains(tok, "/") && len(tok) > 1 {
			alts = strings.Split(tok, "/")
		}
		for _, k := range alts {
			if v, ok := named[k]; ok {
				k = v
			}
			keys = append(keys, k)
		}
	}
	return keys
}

// TestWebRemoteKeyMapsMirrorTerminal: the session view dispatches its keys
// through one map, which with the chords has every key its footer advertises. (The
// switchboard's keys are the palette's: webremotepalette_page_test.go.)
func TestWebRemoteKeyMapsMirrorTerminal(t *testing.T) {
	page := string(webRemoteHTML)
	body := webKeyMapBody(t, page, "SESSION_KEYS") + webKeyMapBody(t, page, "CHORD_HELP")
	for _, k := range append(webFooterKeys(t, page, "SV_FOOTER"), "S", "o") {
		if !strings.Contains(body, "'"+k+"'") {
			t.Errorf("neither SESSION_KEYS nor CHORD_HELP has %q", k)
		}
	}
	if keys := webFooterKeys(t, page, "SV_FOOTER"); keys[0] != "⌘K" {
		t.Errorf("the session footer starts with %q, want the palette", keys[0])
	}
	for _, stale := range []string{"Skip to the next waiting session", "when pinned", "const HELP = [", "SWITCHBOARD_KEYS"} {
		if strings.Contains(page, stale) {
			t.Errorf("page still has the old %q", stale)
		}
	}
}

// keysHarness drives the page's real onShortcut in node against a stub
// session view: each case prints what the key reached.
const keysHarness = `
class Element {} class HTMLElement extends Element {}
const calls = [];
const hidden = () => ({ classList: { contains: c => c === 'hidden' } });
const els = { newSheet: hidden(), sheet: hidden(), confirmHost: { childNodes: [], textContent: '', querySelector: () => null } };
const $ = id => els[id];
const WIDE = { matches: true }, inside = true, SW = { input: null };
let sw = false; const swShown = () => sw;
const KEYS = { restart: null };
const SESSION_KEYS = ['X', 'j', 'c', 's', 'Escape'].map(k => [[k], '', () => { calls.push(k); }]);
const swKey = e => calls.push('board ' + e.key);
const restartGo = fresh => { KEYS.restart = null; calls.push(fresh ? 'fresh' : 'resume'); };
const render = () => {}, openNewSheet = () => calls.push('new'), closeNewSheet = () => {};
const paletteOpen = () => false, closePalette = () => {};
function key(k, repeat, more) {
  calls.length = 0;
  onShortcut({ key: k, repeat: !!repeat, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, isComposing: false,
    target: null, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...more });
  return calls.join(',');
}
const out = {};
out.X = key('X'); out.Xrepeat = key('X', true);
out.jrepeat = key('j', true); out.srepeat = key('s', true);
out.alt = key('s', false, { altKey: true }); out.composing = key('s', false, { isComposing: true });
KEYS.restart = { name: 'a' }; out.crepeatArmed = key('c', true); out.armedStill = !!KEYS.restart;
out.cArmed = key('c');
out.chord = key('n', false, { metaKey: true }); out.chordHeld = key('n', true, { metaKey: true });
els.confirmHost.childNodes = [1]; out.dialog = key('s'); out.dialogEsc = key('Escape'); els.confirmHost.childNodes = [];
sw = true; out.board = key('X'); els.confirmHost.childNodes = [1]; out.boardDialog = key('X');
console.log(JSON.stringify(out));
`

// TestWebRemoteKeyRepeat: a held key repeats only j/k in the session view, so
// a held X or c can never arm and fire, nor a held chord open its sheet again.
func TestWebRemoteKeyRepeat(t *testing.T) {
	page := string(webRemoteHTML)
	src := jsLine(t, page, "MODIFIER_KEYS") + "\n" + jsLine(t, page, "REPEAT_KEYS") + "\n" +
		jsFunction(t, page, "overlayOpen") + "\n" + jsFunction(t, page, "onShortcut") + "\n" + keysHarness
	wantHarness(t, runPageHarness(t, src), map[string]any{
		"X": "X", "Xrepeat": "", "jrepeat": "j", "srepeat": "", "alt": "", "composing": "", "crepeatArmed": "", "armedStill": true,
		"cArmed": "resume", "chord": "new", "chordHeld": "", "dialog": "", "dialogEsc": "", "board": "board X", "boardDialog": "",
	})
}

// TestWebUndeferMessageMatchesLobby: the d key's note is what the lobby
// types (deferpub.go undeferMessage).
func TestWebUndeferMessageMatchesLobby(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	cases := [][2]string{{"waiting on CI", "CI is green"}, {"", "Ana replied"}, {"x", "/done"}}
	src := jsFunction(t, string(webRemoteHTML), "undeferMessage") + "\nconsole.log(JSON.stringify(" +
		`[["waiting on CI", "CI is green"], ["", "Ana replied"], ["x", "/done"]].map(([b, t]) => undeferMessage(b, t))));`
	out, err := exec.Command(node, "-e", src).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for i, c := range cases {
		if want := undeferMessage(c[0], c[1]); got[i] != want {
			t.Errorf("undeferMessage(%q, %q) = %q, want %q", c[0], c[1], got[i], want)
		}
	}
}

// TestWebRemoteKeyParityRulings: d asks before undeferring, and the c prompt
// arms only where it shows.
func TestWebRemoteKeyParityRulings(t *testing.T) {
	page := string(webRemoteHTML)
	if !strings.Contains(webKeyMapBody(t, page, "SESSION_KEYS"), "deferSession(s.name, { ask: true })") {
		t.Error("SESSION_KEYS d must ask what unblocked it")
	}
	rk := jsFunction(t, page, "restartKey")
	for _, want := range []string{"S.detail.session.name !== s.name", "querySelector('.sv-prompt')", "'loading…'"} {
		if !strings.Contains(rk, want) {
			t.Errorf("restartKey lacks %q", want)
		}
	}
}

// An event wait reads differently from free text on the web too: both pages'
// blockerGlyph says ⧗ exactly when eventInText finds an @event, and every
// place they draw a blocker asks it.
func TestWebBlockerGlyphMatchesEventInText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	cases := []string{"@beejax-roll", "@beejax-roll clean up", "@Bad", "waiting on CI", "", "@", "@a\tb", "email@x",
		"until 3:30 PM", "until Mon Dec 21 9:00 AM · roll", "until Ana replies", "until 5pm ET"}
	in, _ := json.Marshal(cases)
	re := regexp.MustCompile(`function blockerGlyph\(reason, other\) \{.*\}`)
	for _, p := range []struct {
		name, page string
		calls      int
	}{{"webpage.html", string(webPageHTML), 2}, {"webremote.html", string(webRemoteHTML), 3}} {
		fn := re.FindString(p.page)
		if fn == "" {
			t.Fatalf("%s has no blockerGlyph", p.name)
		}
		if n := strings.Count(p.page, "blockerGlyph(") - 1; n != p.calls {
			t.Errorf("%s calls blockerGlyph %d times, want %d (every blocker it draws)", p.name, n, p.calls)
		}
		out, err := exec.Command(node, "-e", fn+"\nconsole.log(JSON.stringify("+string(in)+".map(r => blockerGlyph(r, 'x'))));").CombinedOutput()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, out)
		}
		var got []string
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		for i, c := range cases {
			want := "x"
			if waitsByItself(c) {
				want = "⧗"
			}
			if got[i] != want {
				t.Errorf("%s: blockerGlyph(%q) = %q, want %q", p.name, c, got[i], want)
			}
		}
	}
}
