package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func TestCodexStates(t *testing.T) {
	for title, want := range map[string]StateKind{"Starting": StateWaiting, "Ready": StateIdle, "Working": StateThinking, "Waiting for approval": StateBlocked, "": StateWaiting, "unknown": StateWaiting, "Exited": StateError} {
		if got := codexState(title).Kind; got != want {
			t.Errorf("%q: got %v want %v", title, got, want)
		}
	}
}

func TestCodexPicker(t *testing.T) {
	m := swPickModel(t, labelled(t))
	m, _ = swPickPress(t, m, swRunes("n"), palEnter, swRunes("api"), tea.KeyMsg{Type: tea.KeyLeft})
	if m.newPick.account != codexChoice || m.newPickAccountLine(time.Now()) != "account: ChatGPT" || m.createInput != "api" {
		t.Fatal("ChatGPT selection failed")
	}
	if got := codexLaunchArgs("-my project"); !reflect.DeepEqual(got, []string{"--codex", "-n", "-d", "--", "-my project"}) {
		t.Fatal(got)
	}
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyRight})
	if m.newPick.account != "" || m.createInput != "api" {
		t.Fatal("lost filter or failed to wrap")
	}
}

func TestCodexMixedLobby(t *testing.T) {
	row := func(name string) string { return name + "\tIdle" + strings.Repeat("\t", 10) }
	s := buildSwSnapshot(row("a")+"\n"+row("b"), "a\t%1\tondeck-head\ta\na\t%2\tclaude\ta\nb\t%3\tondeck-head\tb\nb\t%4\tcodex\tb", "", "")
	if len(s.Sessions) != 2 || s.Sessions[0].ClaudePane != "%2" || s.Sessions[1].ClaudePane != "%4" {
		t.Fatalf("%+v", s.Sessions)
	}
}

func TestCodexLauncherRejectsClaudeFlags(t *testing.T) {
	for _, args := range [][]string{{"-a", "work"}, {"-w"}, {"-r", "--last"}} {
		h := newHermeticLauncher(t, "#!/bin/sh\nexit 1\n")
		out, err := h.run(append([]string{"--codex"}, args...)...)
		if err == nil || !strings.Contains(string(out), "ondeck:") || h.ran(t) != "" {
			t.Fatalf("unsafe launch %v: %v %s", args, err, out)
		}
	}
}

func TestCodexTelemetry(t *testing.T) {
	v := parseCodexTitle("Working | GPT-6.3-Astra medium | Context 53% used | 5h 80% left | weekly 96% left | Fix picker | next")
	if v.state.Kind != StateThinking || v.model != "GPT-6.3-Astra medium" || v.context != "53" || v.task != "Fix picker | next" || !strings.Contains(v.limits, "96% left") {
		t.Fatalf("%+v", v)
	}
	old := parseCodexTitle("Ready")
	if old.state.Kind != StateIdle || old.context != "" || old.limits != "" {
		t.Fatal(old)
	}
	if parseCodexTitle("Ready | GPT-6 medium | Context 0% used | weekly 96% left").limits != "weekly 96% left" {
		t.Fatal("invented quota")
	}
}

func TestCodexHeadRows(t *testing.T) {
	v := parseCodexTitle("Needs approval | GPT-6 medium | Context 40% used | weekly 90% left | Test\x1b task")
	r := codexRepo{project: "ondeck", branch: "feature", pr: " · PR #42 OPEN"}
	rows := ansi.Strip(codexRows(v, r, time.Minute, "1", "review", 120, 4))
	for _, part := range []string{"ondeck", "approval", "feature", "PR #42 OPEN", "GPT-6 medium", "Context", "40% used", "weekly", "90% left", "Test task", "DEFERRED", "review"} {
		if !strings.Contains(rows, part) {
			t.Errorf("missing %q from %q", part, rows)
		}
	}
	if strings.Count(rows, "\n") != 3 || strings.Contains(rows, "\x1b") {
		t.Fatal(rows)
	}
	if strings.Count(codexRows(v, r, 0, "", "", 20, 2), "\n") != 1 {
		t.Fatal("height overflow")
	}
	if !isWaiting(statePublishValue(parseCodexTitle("Waiting for input | GPT-6").state)) {
		t.Fatal("question not queued")
	}
}

func TestCodexMeterWidths(t *testing.T) {
	v := parseCodexTitle("Ready | GPT-6.3-Astra medium | Context 53% used | 5h 80% left | weekly 96% left | Review")
	for _, w := range []int{60, 80, 120, 214} {
		line := ansi.Strip(codexMeters(v, w))
		if ansi.StringWidth(line) > w || !strings.Contains(line, "53%") || !strings.Contains(line, "20%") || !strings.Contains(line, "4%") || !strings.ContainsAny(line, "█░") {
			t.Errorf("width %d: %q", w, line)
		}
	}
	v = parseCodexTitle("Ready | GPT-6 medium | Context 0% used | weekly 96% left")
	if line := ansi.Strip(codexMeters(v, 120)); strings.Contains(line, "5h") || !strings.Contains(line, "96% left") {
		t.Fatal(line)
	}
}

// Claude uses t for transfer. Codex has no outbound transfer, so both
// its t shortcut and the shared ! shortcut open a terminal.
func TestCodexTerminalKeys(t *testing.T) {
	h := &codexHead{pane: "%1"}
	for _, key := range []string{"t", "!"} {
		if h.key(swRunes(key), time.Now()) == nil {
			t.Fatalf("%q did not request a terminal", key)
		}
	}
}

func TestCodexSwitchboardModel(t *testing.T) {
	m := swTestModel()
	m.snap.Sessions[1].Codex = true
	m.snap.Sessions[1].Model = "Codex GPT-6.3-Astra medium"
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "6.3 Astra") || !strings.Contains(view, "opus 4.7") || strings.Contains(view, "GPT-") {
		t.Fatalf("unexpected model labels:\n%s", view)
	}
}

func TestCodexApprovalOverridesWorkingTitle(t *testing.T) {
	const menu = "  Would you like to run the following command?\n\n› 1. Yes, proceed (y)\n  2. Yes, and don't ask again\n  3. No, and tell Codex what to do differently (esc)\n\n  Press enter to confirm or esc to cancel\n\n"
	screen := menu
	run := func(args ...string) (string, error) {
		if strings.Join(args, " ") != "capture-pane -p -J -t %94" {
			t.Fatal(args)
		}
		return screen, nil
	}
	title := "Working | GPT-6.3-Astra medium | Context 50% used"
	v := codexPaneView(run, "%94", title)
	if got := statePublishValue(v.state); got != "Blocked:approval" || !isWaiting(got) || v.context != "50" {
		t.Fatal(v)
	}
	screen = strings.Replace(strings.Replace(menu, "› 1.", "  1.", 1), "  3.", "› 3.", 1)
	if !isWaiting(statePublishValue(codexPaneView(run, "%94", title).state)) {
		t.Fatal("selection moved")
	}
	for _, s := range []string{menu + "• Working (1s • esc to interrupt)\n› Ask Codex to do anything", "Press enter to confirm or esc to cancel", strings.ReplaceAll(menu, "›", " ")} {
		screen = s
		if got := codexPaneView(run, "%94", title); got.state.Kind != StateThinking {
			t.Fatal("stale or quoted menu", got)
		}
	}
}
