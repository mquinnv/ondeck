package main

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func headTransferModel() model {
	return model{ready: true, width: 200, height: 4, selfPane: "%1", transferTargets: []string{"work", codexChoice}}
}

func headPress(t *testing.T, m model, keys ...tea.KeyMsg) (model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		var next tea.Model
		next, cmd = m.Update(k)
		m = next.(model)
	}
	return m, cmd
}

// headStubTmux answers the head's tmux calls and records them; no test here
// may reach the real server.
func headStubTmux(t *testing.T, session string, runErr error) *[][]string {
	t.Helper()
	var calls [][]string
	orig := transferTmux
	transferTmux = func(args ...string) (string, error) {
		calls = append(calls, args)
		if args[0] == "run-shell" {
			return "", runErr
		}
		return session, nil
	}
	t.Cleanup(func() { transferTmux = orig })
	return &calls
}

// Both layouts share deferChipText, so both must show the picker.
func headBars(m model) []string {
	now := time.Now()
	return []string{ansi.Strip(renderStateLine(m, now)), ansi.Strip(renderStatusbar(m, now, ""))}
}

func TestHeadTOpensTransferPicker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("TMUX_PANE", "%1")
	cfg := defaultConfig()
	cfg.Claude = ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{
		"home": {}, "work": {ConfigDir: "/nowhere/work"}, "alt": {ConfigDir: "/nowhere/alt"},
	}}
	m := newModel(cfg, "", "", false)
	m.width, m.height = 200, 4
	m, cmd := headPress(t, m, swRunes("t"))
	if cmd != nil || m.transfer == nil {
		t.Fatalf("picker %+v cmd %v, want it open and nothing run", m.transfer, cmd != nil)
	}
	if want := []string{"alt", "work", codexChoice}; !slices.Equal(m.transfer.choices, want) {
		t.Errorf("choices %q, want %q", m.transfer.choices, want)
	}
	for _, bar := range headBars(m) {
		if !strings.Contains(bar, "transfer → [alt] work codex") {
			t.Errorf("bar %q", bar)
		}
	}
	m, _ = headPress(t, m, tea.KeyMsg{Type: tea.KeyTab})
	if m.transfer == nil || m.transfer.cursor != 1 {
		t.Errorf("tab: picker %+v", m.transfer)
	}

	if m, _ := headPress(t, model{transferTargets: []string{codexChoice}}, swRunes("t")); m.transfer != nil {
		t.Error("outside tmux: the picker opened")
	}
}

// With one account there is no badge, and the account must still be left out:
// Codex is the only place to go.
func TestHeadTransferSingleAccountOffersCodex(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	one := ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{"home": {}}}
	for name, cc := range map[string]ClaudeConfig{"implicit": {}, "one configured": one} {
		cfg := defaultConfig()
		cfg.Claude = cc
		if got := newModel(cfg, "", "", false).transferTargets; !slices.Equal(got, []string{codexChoice}) {
			t.Errorf("%s: targets %q, want only Codex", name, got)
		}
	}
}

func TestHeadBangOpensShell(t *testing.T) {
	if _, cmd := headPress(t, model{shellSplitSize: "30%"}, swRunes("!")); cmd != nil {
		t.Error("outside tmux: want no command")
	}
	// A retry clears a stale failure, so the chip doesn't outlive it.
	m := model{selfPane: "%1", shellSplitSize: "30%", shellSplitNote: "shell split failed", shellSplitNoteAt: time.Now()}
	m, cmd := headPress(t, m, swRunes("!"))
	if cmd == nil {
		t.Fatal("inside tmux: want a split command")
	}
	if m.shellSplitNote != "" || m.transfer != nil {
		t.Errorf("note %q, picker %+v", m.shellSplitNote, m.transfer)
	}
}

func TestHeadTransferEscCancels(t *testing.T) {
	for _, k := range []tea.KeyMsg{{Type: tea.KeyEsc}, {Type: tea.KeyCtrlC}} {
		m, cmd := headPress(t, headTransferModel(), swRunes("t"), k)
		if m.transfer != nil || cmd != nil || m.transferNote != "" {
			t.Errorf("%s: picker %+v cmd %v note %q", k, m.transfer, cmd != nil, m.transferNote)
		}
	}
}

func TestHeadTransferPickerSwallowsKeys(t *testing.T) {
	m, _ := headPress(t, headTransferModel(), swRunes("t"))
	for _, k := range []string{"x", "X", "q", "c", "d", "s", "!", "t", "r", "?"} {
		var cmd tea.Cmd
		m, cmd = headPress(t, m, swRunes(k))
		if cmd != nil || m.transfer == nil || m.teardown != teardownIdle || m.claudeRestartArmed || m.deferPrompting || m.tabPinned || m.helpVisible {
			t.Fatalf("%q acted while the picker was open", k)
		}
	}
}

// The lobby's fleet restart types R into every head.
func TestHeadTransferPickerRestartsOnR(t *testing.T) {
	m, cmd := headPress(t, headTransferModel(), swRunes("t"), swRunes("R"))
	if !m.restart || cmd == nil {
		t.Errorf("restart %v cmd %v, want the head re-executed", m.restart, cmd != nil)
	}
}

func TestHeadTransferIgnoredDuringTeardown(t *testing.T) {
	calls := headStubTmux(t, "api", nil)
	m := headTransferModel()
	m.teardown = teardownSent
	if m, _ := headPress(t, m, swRunes("t")); m.transfer != nil {
		t.Error("the picker opened during a teardown")
	}
	// The lobby or the phone can start one while the picker is open.
	m, _ = headPress(t, headTransferModel(), swRunes("t"))
	m.teardown = teardownExiting
	m, cmd := headPress(t, m, swEnter)
	if cmd != nil || m.transfer != nil || len(*calls) != 0 {
		t.Errorf("enter during a teardown: cmd %v picker %+v calls %q", cmd != nil, m.transfer, *calls)
	}
	if got := ansi.Strip(m.deferChipText()); !strings.Contains(got, "transfer failed: ") {
		t.Errorf("chip %q does not say why nothing happened", got)
	}
}

func TestHeadTransferEnterStarts(t *testing.T) {
	for _, c := range []struct {
		keys        []tea.KeyMsg
		chip, flags string
	}{
		{nil, "⇄ transferring → work…", " -a 'work' "},
		{[]tea.KeyMsg{{Type: tea.KeyTab}}, "⇄ transferring → codex…", " --codex "},
	} {
		calls := headStubTmux(t, "api", nil)
		m, _ := headPress(t, headTransferModel(), swRunes("t"))
		m, cmd := headPress(t, m, append(c.keys, swEnter)...)
		if cmd == nil || m.transfer != nil {
			t.Fatalf("cmd %v picker %+v", cmd != nil, m.transfer)
		}
		for _, bar := range headBars(m) {
			if !strings.Contains(bar, c.chip) {
				t.Errorf("bar %q, want %q", bar, c.chip)
			}
		}
		next, _ := m.Update(cmd())
		m = next.(model)
		if len(*calls) != 2 {
			t.Fatalf("calls %q", *calls)
		}
		if want := []string{"display-message", "-p", "-t", "%1", "#{session_name}"}; !slices.Equal((*calls)[0], want) {
			t.Errorf("name read with %q", (*calls)[0])
		}
		if line := (*calls)[1][2]; !strings.Contains(line, " transfer 'api'"+c.flags) {
			t.Errorf("line %q", line)
		}
		// A start that worked leaves the chip; the transfer reports its own end.
		if got := ansi.Strip(m.deferChipText()); got != c.chip {
			t.Errorf("after the start: chip %q", got)
		}
		old := m
		old.transferNoteAt = time.Now().Add(-teardownNoteTTL)
		if got := old.deferChipText(); got != "" {
			t.Errorf("expired chip %q", got)
		}
		if m, _ = headPress(t, m, swRunes("j")); m.deferChipText() != "" {
			t.Errorf("a key left the chip %q", m.deferChipText())
		}
	}
}

func TestHeadTransferStartFailureShows(t *testing.T) {
	for name, c := range map[string]struct {
		session string
		err     error
		want    string
	}{
		"run-shell": {"api", errors.New("boom"), "transfer failed: boom"},
		"no name":   {"", nil, "transfer failed: "},
	} {
		headStubTmux(t, c.session, c.err)
		m, cmd := headPress(t, headTransferModel(), swRunes("t"), swEnter)
		next, _ := m.Update(cmd())
		if got := ansi.Strip(next.(model).deferChipText()); !strings.Contains(got, c.want) {
			t.Errorf("%s: chip %q, want %q", name, got, c.want)
		}
	}
}

// The transfer's parser reads a leading "-" as a flag, and nobody sees its
// usage line.
func TestHeadTransferRefusesDashName(t *testing.T) {
	calls := headStubTmux(t, "-scratch", nil)
	m, cmd := headPress(t, headTransferModel(), swRunes("t"), swEnter)
	next, _ := m.Update(cmd())
	want := `transfer failed: can't transfer a session whose name starts with "-"`
	if got := ansi.Strip(next.(model).deferChipText()); got != want {
		t.Errorf("chip %q, want %q", got, want)
	}
	for _, c := range *calls {
		if c[0] == "run-shell" {
			t.Errorf("started anyway: %q", c)
		}
	}
}

func TestHeadTransferArgs(t *testing.T) {
	got := headTransferArgs("/b in/ondeck-head", "it's #1", "acct")
	want := []string{"run-shell", "-b", `env -u TMUX_PANE '/b in/ondeck-head' transfer 'it'\''s ##1' -a 'acct' >/dev/null 2>&1 || true`}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestHeadTransferArgsCodex(t *testing.T) {
	got := headTransferArgs("/bin/ondeck-head", "api", codexChoice)
	want := []string{"run-shell", "-b", `env -u TMUX_PANE '/bin/ondeck-head' transfer 'api' --codex >/dev/null 2>&1 || true`}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

// Hostile names reach the transfer as they are. The line is undoubled the way
// tmux does it (a run of #s before [ is kept whole, being a style; any other
// ## is one #), and a real sh splits it, with printf in the transfer's place.
func TestHeadTransferArgsHostileNames(t *testing.T) {
	undouble := func(line string) string {
		var b strings.Builder
		for i := 0; i < len(line); {
			n := 0
			for i+n < len(line) && line[i+n] == '#' {
				n++
			}
			switch {
			case n == 0:
				b.WriteByte(line[i])
				i++
			case i+n < len(line) && line[i+n] == '[':
				b.WriteString(line[i : i+n])
				i += n
			case n%2 != 0:
				t.Fatalf("an unpaired # is left for tmux to expand: %q", line)
			default:
				b.WriteString(line[i : i+n/2])
				i += n
			}
		}
		return b.String()
	}
	for _, name := range []string{
		"$(touch x)", "`touch x`", "a; touch x", "a\ntouch x", "#{pane_id}", "#(touch x)", "a'b", `a\`, "%H",
		"a#[b", "##[b", "a#", "#'[b",
	} {
		line := headTransferArgs("/usr/bin/printf", name, name)[2]
		// printf's format is the word "transfer"; print the argv instead.
		script, ok := strings.CutSuffix(undouble(line), " >/dev/null 2>&1 || true")
		if !ok {
			t.Fatalf("line %q", line)
		}
		script = strings.Replace(script, "'/usr/bin/printf' transfer ", `/usr/bin/printf '%s|' `, 1)
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Dir = t.TempDir()
		out, err := cmd.Output()
		if want := name + "|-a|" + name + "|"; err != nil || string(out) != want {
			t.Errorf("name %q: got %q err %v, want %q", name, out, err, want)
		}
	}
}

func TestHeadHelpListsTransferAndShell(t *testing.T) {
	text := ansi.Strip(renderHeadHelp(200, 20, 0))
	for _, want := range []string{"t Transfer to another account or Codex", "! Open shell"} {
		if !strings.Contains(text, want) {
			t.Errorf("help is missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "t Open shell") {
		t.Error("help still gives t to the shell")
	}
}
