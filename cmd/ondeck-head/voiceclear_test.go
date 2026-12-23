package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	boxRule   = "────────────────────────────────────────"
	boxFooter = "\n\x1b[39m  \x1b[38;5;246m-- INSERT --\x1b[39m ⏵⏵ auto mode on\x1b[38;5;246m (shift+tab to cycle)\x1b[39m\n"
)

// boxScreen draws claude's input box around rows as they are given.
func boxScreen(rows ...string) string {
	return "⏺ Done.\n\n" + boxRule + "\n" + strings.Join(rows, "\n") + "\n" + boxRule + "\n" + boxFooter
}

func testCapture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPromptDraft(t *testing.T) {
	for _, c := range []struct {
		name, raw, text string
		ok              bool
	}{
		{"bare", testCapture(t, "prompt_bare.txt"), "", true},
		{"placeholder", testCapture(t, "prompt_empty.txt"), "", true},
		{"suggestion", testCapture(t, "prompt_suggestion.txt"), "", true},
		{"grey suggestion", testCapture(t, "prompt_suggestion_grey.txt"), "", true},
		{"agent panel", testCapture(t, "prompt_agentpanel.txt"), "", true},
		{"draft", testCapture(t, "prompt_draft.txt"), "please look at the half typed draft", true},
		{"draft like the placeholder", testCapture(t, "prompt_trydraft.txt"), `Try "something`, true},
		{"command with its menu", testCapture(t, "prompt_exit_typed.txt"), "/exit", true},
		{"two rows", boxScreen("❯\u00a0first", "  second"), "first\nsecond", true},
		{"indent and blank rows kept", boxScreen("❯\u00a0if x {", "", "    go()", "  }", ""), "if x {\n\n  go()\n}\n", true},
		// As tmux captures them.
		{"wrapped suggestion", boxScreen("❯\u00a0\x1b[2mmerge both and install", "\x1b[0m  \x1b[2mthem now\x1b[0m"), "", true},
		{"wrapped suggestion, one style", boxScreen("❯\u00a0\x1b[2mmerge both and install", "  them now\x1b[0m"), "", true},
		{"wrapped grey suggestion", boxScreen("❯\u00a0\x1b[38;5;246mmerge both", "\x1b[39m  \x1b[38;5;246mthem\x1b[39m"), "", true},
		{"dim run in a draft", boxScreen("❯\u00a0\x1b[2mmerge\x1b[0m both and", "\x1b[0m  \x1b[2mthem now\x1b[0m"), "merge both and\nthem now", true},
		{"typed row under a dim one", boxScreen("❯\u00a0\x1b[2mmerge both", "\x1b[0m  them now"), "merge both\nthem now", true},
		{"dim row under a typed one", boxScreen("❯\u00a0merge both", "  \x1b[2mthem now\x1b[0m"), "merge both\nthem now", true},
		{"dim ended by 22", boxScreen("❯\u00a0\x1b[2mmerge", "  \x1b[22mthem"), "merge\nthem", true},
		{"another colour", boxScreen("❯\u00a0\x1b[38;5;153mmerge", "  them\x1b[39m"), "merge\nthem", true},
		{"a colour with a 2 in it", boxScreen("❯\u00a0\x1b[38;2;2;2;2mmerge\x1b[39m"), "merge", true},
		// More rows than claude shows: it scrolls them and says so on a rule.
		{"tall, cursor at the end", testCapture(t, "prompt_tall_end.txt"), "", false},
		{"tall, cursor in the middle", testCapture(t, "prompt_tall_mid.txt"), "", false},
		{"tall, cursor at the top", testCapture(t, "prompt_tall_top.txt"), "", false},
		{"tall, below an old rule and prompt", boxRule + "\n❯ old prompt\n\n" + testCapture(t, "prompt_tall_end.txt"), "", false},
		{"tall, a full-width mark", boxScreen("❯\u00a0one", "  two") + boxRule + " ↓ 15 more ─\n", "", false},
		{"tall, in a named session", "─── ↑ 7 more ────────── web ─\n  two\n" + boxRule + "\n" + boxFooter, "", false},
		{"dim start, typed end", boxScreen("❯\u00a0\x1b[2mmerge\x1b[0m both"), "merge both", true},
		// A divider in the draft is taken for the top rule. What is under it
		// is not the whole draft, even when it looks like the prompt.
		{"tall, a divider in it", "─── ↑ 15 more ─────────────\n  one\n  ────────────────\n  ❯ two\n" + boxRule + "\n" + boxFooter, "", false},
		{"a divider in it", boxScreen("❯\u00a0one", "  ────────────────", "  ❯ two"), "", false},
		{"dialog", testCapture(t, "prompt_asking.txt"), "", false},
		{"permission", testCapture(t, "dialog_permit_bash_ansi.txt"), "", false},
		{"question", testCapture(t, "dialog_ask_single_ansi.txt"), "", false},
		{"plan", testCapture(t, "dialog_plan_ansi.txt"), "", false},
		{"no box", "$ ls\nfile\n$ ", "", false},
		{"no prompt mark", boxScreen("! ls"), "", false},
		{"nothing between the rules", "a\n" + boxRule + "\n" + boxRule + "\n", "", false},
		{"blank", "", "", false},
	} {
		if text, ok := promptDraft(c.raw); text != c.text || ok != c.ok {
			t.Errorf("%s: %q %v, want %q %v", c.name, text, ok, c.text, c.ok)
		}
	}
}

func TestCutFrom(t *testing.T) {
	for _, c := range []struct {
		was, now string
		want     bool
	}{
		{"abc", "abc", true}, {"abc", "ab", true}, {"abc", "bc", true}, {"abc", "ac", true}, {"abc", "", true},
		{"one two\nthree", "one\ntwo three", true}, // wrapped anew
		{"aa", "a", true},
		{"abc", "abcd", false}, {"abc", "abd", false}, {"abc", "x", false}, {"abcde", "ace", false}, {"", "a", false},
	} {
		if got := cutFrom(c.was, c.now); got != c.want {
			t.Errorf("cutFrom(%q, %q) = %v", c.was, c.now, got)
		}
	}
}

// fakeBox is claude's input box as its docs describe the keys: C-k cuts to
// the end of the line, C-u to its start and, from there, the line break.
type fakeBox struct {
	rows   []string
	r, c   int // the cursor
	keys   []string
	screen string              // shown instead of the box when set
	after  func(key string)    // called once a key has landed
	dead   bool                // keys do nothing
	sendTo string              // the pane the keys were sent to
	onRead func(reads int)     // called before each capture
	reads  int                 // captures so far
	mode   string              // pane_in_mode
	sendFn func() (int, error) // the exit status of send-keys
}

func (b *fakeBox) key(k string) {
	b.keys = append(b.keys, k)
	row := b.rows[b.r]
	switch {
	case b.dead:
	case k == "C-k":
		b.rows[b.r] = row[:b.c]
	case k == "C-u" && b.c > 0:
		b.rows[b.r], b.c = row[b.c:], 0
	case k == "C-u" && b.r > 0:
		b.c = len(b.rows[b.r-1])
		b.rows[b.r-1] += row
		b.rows = append(b.rows[:b.r:b.r], b.rows[b.r+1:]...)
		b.r--
	case k == "Down" && b.r < len(b.rows)-1:
		b.r++
		b.c = min(b.c, len(b.rows[b.r]))
	}
	if b.after != nil {
		b.after(k)
	}
}

func (b *fakeBox) gather(s swSession) (remoteInputs, error) {
	b.reads++
	if b.onRead != nil {
		b.onRead(b.reads)
	}
	raw := b.screen
	if raw == "" {
		raw = boxScreen("❯\u00a0" + strings.Join(b.rows, "\n  "))
	}
	return remoteInputs{Sess: s, Capture: stripLines(raw), CaptureE: raw, VimMode: true}, nil
}

// clearHub is a voice hub whose session web shows a box holding rows, with
// the cursor at the end.
func clearHub(t *testing.T, rows ...string) (*remoteHub, http.Handler, *fakeVoiceTmux, *fakeBox, string) {
	t.Helper()
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	hub, h, ft, _ := tmuxHub(t, idle("web", "%3"))
	b := &fakeBox{rows: append([]string{}, rows...), r: len(rows) - 1, mode: "0"}
	b.c = len(rows[b.r])
	hub.gather = b.gather
	hub.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		switch args[0] {
		case "send-keys":
			if len(args) != 4 || args[1] != "-t" {
				t.Errorf("sent %q", args)
			}
			b.sendTo = args[2]
			b.key(args[3])
			if b.sendFn != nil {
				exit, err := b.sendFn()
				return voiceTmuxOut{Exit: exit}, err
			}
			return voiceTmuxOut{}, nil
		case "display-message":
			return voiceTmuxOut{Out: b.mode + "\n"}, nil
		}
		return ft.call(ctx, args...)
	}
	return hub, h, ft, b, filepath.Join(state, "ondeck", "voice", "cleared")
}

func idle(name, pane string) swSession {
	return swSession{Name: name, ClaudePane: pane, State: "Idle", Since: remoteT0}
}

// copies are the saved drafts, by file name.
func copies(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func TestVoiceClearPropose(t *testing.T) {
	const target = "TARGET web (web), window 0 (main), pane %3 running claude"
	for _, c := range []struct {
		rows, lines []string
	}{
		{[]string{"rm -rf build"}, []string{target, "DRAFT 1 lines", "| rm -rf build"}},
		{[]string{"one", "", "WARN two"}, []string{target, "DRAFT 3 lines", "| one", "| ", "| WARN two"}},
		{[]string{"see [Pasted text #1 +20 lines]"}, []string{target, "DRAFT 1 lines", "| see [Pasted text #1 +20 lines]", "WARN " + voicePasteWarning}},
		{[]string{"see [Pasted", "text #1 +20 lines]"}, []string{target, "DRAFT 2 lines", "| see [Pasted", "| text #1 +20 lines]", "WARN " + voicePasteWarning}},
		{[]string{"[Image #2] what is it"}, []string{target, "DRAFT 1 lines", "| [Image #2] what is it", "WARN " + voicePasteWarning}},
	} {
		_, h, _, b, dir := clearHub(t, c.rows...)
		if _, lines := proposeID(t, h, "clear", "web"); !reflect.DeepEqual(lines, c.lines) {
			t.Errorf("%q: %q, want %q", c.rows, lines, c.lines)
		}
		if len(b.keys) != 0 || len(copies(t, dir)) != 0 {
			t.Errorf("proposing pressed %q and saved %v", b.keys, copies(t, dir))
		}
	}
}

func TestVoiceClearRefusals(t *testing.T) {
	hub, h, _, b, _ := clearHub(t, "text")
	refused := func(want string, args ...string) {
		t.Helper()
		rec := postVoice(h, "propose", map[string]any{"kind": "clear", "args": args})
		if got := voiceResultOf(rec.Code, rec.Body.Bytes()); rec.Code == 200 || got != want {
			t.Errorf("%q: %d %q, want %q", args, rec.Code, got, want)
		}
	}
	publish := func(s ...swSession) {
		hub.fleet.publish(swSnapshot{Lobby: "deck", Sessions: s}, RateLimits{}, false, nil, remoteT0)
	}
	refused("bad request")
	refused("bad request", "")
	refused("bad request", "web", "api-2")
	refused("gone", "we") // tmux would take it for web
	for _, screen := range []string{"prompt_asking.txt", "dialog_permit_bash_ansi.txt", "dialog_plan_ansi.txt", "prompt_normal.txt"} {
		b.screen = testCapture(t, screen)
		refused("unreadable", "web")
	}
	// A draft in vim normal mode: the keys would be commands.
	b.screen = strings.Replace(boxScreen("❯\u00a0text"), "-- INSERT --", "", 1)
	refused("unreadable", "web")
	for _, tall := range []string{"prompt_tall_top.txt", "prompt_tall_mid.txt", "prompt_tall_end.txt"} {
		b.screen = boxRule + "\n❯ old prompt\n\n" + testCapture(t, tall)
		refused("unreadable", "web")
	}
	b.screen = "$ "
	refused("unreadable", "web")
	for _, screen := range []string{"prompt_bare.txt", "prompt_empty.txt", "prompt_suggestion_grey.txt"} {
		b.screen = testCapture(t, screen)
		refused("empty", "web")
	}
	b.screen = ""
	b.mode = "1" // scrolled back: tmux would take the keys itself
	refused("unreadable", "web")
	b.mode = "0"

	codex := idle("web", "%3")
	codex.Codex = true
	publish(codex)
	refused("unreadable", "web")
	asleep := idle("web", "")
	asleep.Sleeping = true
	publish(asleep)
	refused("asleep", "web")
	publish(idle("web", ""))
	refused("gone", "web")
	publish(idle("web", "%2")) // api-2's pane by now
	refused("gone", "web")
	publish(idle("web", "%99"))
	refused("gone", "web")
	publish(idle("web", "%3"))
	hub.gather = func(swSession) (remoteInputs, error) { return remoteInputs{}, errors.New("no") }
	refused("unreadable", "web")
	if len(b.keys) != 0 {
		t.Errorf("pressed %q", b.keys)
	}
}

func TestVoiceClearRun(t *testing.T) {
	for _, c := range []struct {
		name string
		rows []string
		r, c int
	}{
		{"one row", []string{"half a thought"}, 0, 14},
		{"cursor in the middle", []string{"half a thought"}, 0, 5},
		{"cursor at the start", []string{"half a thought"}, 0, 0},
		{"rows above", []string{"one", "two", "three"}, 2, 5},
		{"rows below", []string{"one", "two", "three", "four"}, 0, 0},
		{"rows around", []string{"one", "two", "", "three", "four"}, 1, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, h, _, b, dir := clearHub(t, c.rows...)
			b.r, b.c = c.r, c.c
			text := strings.Join(c.rows, "\n")
			b.after = func(string) {
				if len(copies(t, dir)) != 1 {
					t.Error("a key went in before the copy was saved")
				}
			}
			id, _ := proposeID(t, h, "clear", "web")
			_, r := runVoiceID(h, id)
			if r.Result != "cleared" || !reflect.DeepEqual(b.rows, []string{""}) {
				t.Fatalf("%+v, box %q, keys %q", r, b.rows, b.keys)
			}
			for _, k := range b.keys {
				if k != "C-k" && k != "C-u" && (k != "Down" || len(c.rows) == 1) {
					t.Errorf("pressed %q", b.keys)
				}
			}
			if b.sendTo != "$3:@3.%3" {
				t.Errorf("sent to %s", b.sendTo)
			}
			for name, saved := range copies(t, dir) {
				if saved != text || !strings.HasSuffix(name, "-web.txt") || !strings.Contains(r.Note, filepath.Join(dir, name)) {
					t.Errorf("copy %s %q, note %q", name, saved, r.Note)
				}
				if strings.Contains(r.Note, "wrapped") != (len(c.rows) > 1) {
					t.Errorf("%d rows, note %q", len(c.rows), r.Note)
				}
			}
		})
	}
}

// Clearing one's own words must not leave them in the log.
func TestVoiceRunLogText(t *testing.T) {
	_, h, _, _, _ := clearHub(t, "my secret", "[Image #1]")
	_, lines := proposeID(t, h, "clear", "web")
	want := "TARGET web (web), window 0 (main), pane %3 running claude; DRAFT 2 lines"
	if got := voiceRunLogText(voiceProposal{Kind: "clear", Lines: lines}); got != want {
		t.Errorf("clear: %q", got)
	}
	if got := voiceRunLogText(voiceProposal{Kind: "tmux", Lines: []string{"TARGET web", "COMMAND tmux x", "WARN The prompt of web already holds unsent text: secret"}}); got != "TARGET web; COMMAND tmux x" {
		t.Errorf("tmux: %q", got)
	}
}

// A clear that worked is confirmed though a long suggestion takes its place.
func TestVoiceClearThenSuggestion(t *testing.T) {
	_, h, _, b, _ := clearHub(t, "text")
	b.after = func(string) {
		if b.rows[0] == "" {
			b.screen = boxScreen("❯\u00a0\x1b[2mmerge both and install", "\x1b[0m  \x1b[2mthem now\x1b[0m")
		}
	}
	id, _ := proposeID(t, h, "clear", "web")
	if _, r := runVoiceID(h, id); r.Result != "cleared" {
		t.Errorf("%+v", r)
	}
}

// It stops at the first read that shows the box empty.
func TestVoiceClearStopsWhenEmpty(t *testing.T) {
	_, h, _, b, _ := clearHub(t, "text")
	b.c = 0
	id, _ := proposeID(t, h, "clear", "web")
	if _, r := runVoiceID(h, id); r.Result != "cleared" || !reflect.DeepEqual(b.keys, []string{"C-k"}) {
		t.Errorf("%+v after %q", r, b.keys)
	}
}

func TestVoiceClearChanged(t *testing.T) {
	for _, c := range []struct {
		name, want string
		do         func(hub *remoteHub, ft *fakeVoiceTmux, b *fakeBox)
	}{
		{"edited", "changed", func(_ *remoteHub, _ *fakeVoiceTmux, b *fakeBox) { b.rows[0] += "!" }},
		{"emptied", "changed", func(_ *remoteHub, _ *fakeVoiceTmux, b *fakeBox) { b.rows, b.c = []string{""}, 0 }},
		{"another process", "changed", func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeBox) { ft.panes[1].pid = "301" }},
		{"another program", "changed", func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeBox) { ft.panes[1].program = "fish" }},
		{"another pane", "changed", func(hub *remoteHub, _ *fakeVoiceTmux, _ *fakeBox) {
			hub.fleet.publish(swSnapshot{Lobby: "deck", Sessions: []swSession{idle("web", "%6")}}, RateLimits{}, false, nil, remoteT0)
		}},
		{"session closed", "gone", func(hub *remoteHub, _ *fakeVoiceTmux, _ *fakeBox) {
			hub.fleet.publish(swSnapshot{Lobby: "deck"}, RateLimits{}, false, nil, remoteT0)
		}},
		{"dialog", "unreadable", func(_ *remoteHub, _ *fakeVoiceTmux, b *fakeBox) {
			b.screen = testCapture(t, "dialog_permit_bash_ansi.txt")
		}},
		{"answer in flight", "busy", func(hub *remoteHub, _ *fakeVoiceTmux, _ *fakeBox) { hub.busy["web"] = true }},
		// Between the check and the first key, with the copy already made.
		{"edited late", "changed", func(_ *remoteHub, _ *fakeVoiceTmux, b *fakeBox) {
			start := b.reads
			b.onRead = func(n int) {
				if n == start+2 {
					b.rows[0] += "!"
				}
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			hub, h, ft, b, dir := clearHub(t, "text")
			id, _ := proposeID(t, h, "clear", "web")
			c.do(hub, ft, b)
			if _, r := runVoiceID(h, id); r.Result != c.want {
				t.Errorf("%+v, want %s", r, c.want)
			}
			if len(b.keys) != 0 || len(copies(t, dir)) != 0 {
				t.Errorf("pressed %q, saved %v", b.keys, copies(t, dir))
			}
			if _, r := runVoiceID(h, id); r.Result != "expired" {
				t.Errorf("a second run: %+v", r)
			}
		})
	}
}

func TestVoiceClearSaveFails(t *testing.T) {
	_, h, _, b, _ := clearHub(t, "text")
	id, _ := proposeID(t, h, "clear", "web")
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", file)
	if _, r := runVoiceID(h, id); r.Result != "failed" || !strings.Contains(r.Note, "nothing was cleared") || len(b.keys) != 0 {
		t.Errorf("%+v, pressed %q", r, b.keys)
	}
}

func TestVoiceClearNotConfirmed(t *testing.T) {
	for _, c := range []struct {
		name, note string
		rows       []string
		keys       int // how many go in, at most
		do         func(b *fakeBox)
	}{
		// 3 rounds a row and 5 more, of two keys; one row has none below it.
		{"keys ignored", "still in the prompt", []string{"text"}, 16, func(b *fakeBox) { b.dead = true }},
		{"keys ignored, two rows", "still in the prompt", []string{"a", "b"}, 33, func(b *fakeBox) { b.dead = true }},
		{"a dialog comes up", "could not be read", []string{"a", "b"}, 1, func(b *fakeBox) {
			b.after = func(string) { b.screen = testCapture(t, "dialog_permit_bash_ansi.txt") }
		}},
		{"the box starts to scroll", "could not be read", []string{"a", "b"}, 1, func(b *fakeBox) {
			b.after = func(string) { b.screen = boxRule + "\n❯ old prompt\n\n" + testCapture(t, "prompt_tall_end.txt") }
		}},
		{"he types", "changed by itself", []string{"a", "b"}, 1, func(b *fakeBox) {
			b.after = func(string) { b.rows[0] = "new words" }
		}},
		{"tmux fails", "tmux", []string{"a", "b"}, 1, func(b *fakeBox) {
			b.dead, b.sendFn = true, func() (int, error) { return 1, nil }
		}},
		{"tmux times out", "tmux", []string{"a", "b"}, 1, func(b *fakeBox) {
			b.dead, b.sendFn = true, func() (int, error) { return 0, context.DeadlineExceeded }
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, h, _, b, dir := clearHub(t, c.rows...)
			id, _ := proposeID(t, h, "clear", "web")
			c.do(b)
			code, r := runVoiceID(h, id)
			if code != 200 || r.Result != "not confirmed" || !strings.Contains(r.Note, c.note) {
				t.Errorf("%d %+v", code, r)
			}
			if len(b.keys) != c.keys {
				t.Errorf("pressed %d keys %q, want %d", len(b.keys), b.keys, c.keys)
			}
			saved := copies(t, dir)
			for name, text := range saved {
				if text != strings.Join(c.rows, "\n") || !strings.Contains(r.Note, name) {
					t.Errorf("copy %q, note %q", saved, r.Note)
				}
			}
			if len(saved) != 1 {
				t.Errorf("saved %v", saved)
			}
		})
	}
}

// Blank rows are left rather than chased: Down belongs to text.
func TestVoiceClearNoDownWithoutText(t *testing.T) {
	_, h, _, b, _ := clearHub(t, "a", "", "")
	b.r, b.c = 0, 0
	id, _ := proposeID(t, h, "clear", "web")
	if _, r := runVoiceID(h, id); r.Result != "not confirmed" || !strings.Contains(r.Note, "only blank lines are left") {
		t.Errorf("%+v", r)
	}
	for _, k := range b.keys {
		if k == "Down" {
			t.Fatalf("pressed %q", b.keys)
		}
	}
}

// The budget ends a clear that is getting nowhere.
func TestVoiceClearOutOfTime(t *testing.T) {
	hub, _, _, b, _ := clearHub(t, "text")
	d, refused := hub.proposeClear(context.Background(), []string{"web"})
	if refused != "" {
		t.Fatal(refused)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.dead, b.after = true, func(string) { cancel() }
	if r := d.run(ctx); r.Result != "not confirmed" || len(b.keys) != 1 {
		t.Errorf("%+v after %q", r, b.keys)
	}
}

func TestSaveClearedDraft(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root, err := voiceStateDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "cleared")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 23, 17, 35, 28, 0, time.Local)
	for i, c := range []struct{ session, want string }{
		{"web", "web"}, {"../../etc/passwd", "etc-passwd"}, {"/", "session"}, {"..", "session"}, {"", "session"},
		{"a b\x00\n.c", "a-b-c"}, {"é", "session"}, {strings.Repeat("x", 300), strings.Repeat("x", 60)},
	} {
		path, err := saveClearedDraft(c.session, "a\nb", now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Errorf("%q: %v", c.session, err)
			continue
		}
		if want := filepath.Join(dir, fmt.Sprintf("20261223-1735%02d.000-%s.txt", 28+i, c.want)); path != want {
			t.Errorf("%q: %s, want %s", c.session, path, want)
		}
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", path, fi, err)
		}
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("directory %v %v", fi, err)
	}
	// An earlier copy is never written over.
	if _, err := saveClearedDraft("web", "other", now); err == nil {
		t.Error("wrote over a copy")
	}
}
