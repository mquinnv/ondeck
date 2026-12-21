package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestCodexStates(t *testing.T) {
	for title, want := range map[string]StateKind{"Starting": StateWaiting, "Ready": StateIdle, "Working": StateThinking, "Waiting for approval": StateBlocked, "": StateWaiting, "unknown": StateWaiting, "Exited": StateError} {
		if got := codexState(title).Kind; got != want {
			t.Errorf("%q: got %v want %v", title, got, want)
		}
	}
}

func TestCodexPicker(t *testing.T) {
	m := swModel{creating: true, createInput: "my project"}
	m.newPick.account = "work"
	m, _ = m.newPickKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	if !m.newPick.codex || m.newPickAccountLine(time.Now()) != "" || !strings.Contains(m.newPickFooter(), "Claude") {
		t.Fatal("Codex toggle failed")
	}
	if got := codexLaunchArgs("-my project"); !reflect.DeepEqual(got, []string{"--codex", "-n", "-d", "--", "-my project"}) {
		t.Fatal(got)
	}
	m, _ = m.newPickKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	if m.newPick.codex || m.newPick.account != "work" || m.createInput != "my project" {
		t.Fatal("lost Claude selection")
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
