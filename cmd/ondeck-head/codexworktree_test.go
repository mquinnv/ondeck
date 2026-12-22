package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestCodexWorktreeFromSessionOnly(t *testing.T) {
	roots := []worktreeRoot{{path: "/repo/.claude/worktrees/controls", name: "controls"}, {path: "/other", name: "other"}}
	call := func(kind, name, text string) string {
		b, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]string{"type": kind, "name": name, "input": text, "arguments": text}})
		return string(b) + "\n"
	}
	other := call("function_call", "exec_command", `{"workdir":"/other"}`)
	here := call("custom_tool_call", "exec", "cd .claude/worktrees/controls && go test .")
	messages := strings.Repeat(call("message", "exec", "/other"), 12)
	for _, tc := range []struct{ data, want string }{
		{messages + here, ""},
		{messages + strings.Repeat(here, 3), "controls"},
		{strings.Repeat(here+other, 3), ""},
		{strings.Repeat(other, 3), "other"},
		{strings.Repeat(here, 3) + strings.Repeat(call("custom_tool_call", "exec", "runHelper()"), 35), "controls"},
	} {
		if got := codexToolTree([]byte(tc.data), "/repo", roots); got.name != tc.want {
			t.Fatalf("got %q want %q", got.name, tc.want)
		}
	}
	f := filepath.Join(t.TempDir(), "rollout.jsonl")
	if err := os.WriteFile(f, []byte(strings.Repeat(here, 3)), 0600); err != nil {
		t.Fatal(err)
	}
	tree, src := codexTreeFromFile(f, "/repo", roots, codexSource{})
	if tree != roots[0] {
		t.Fatal(tree)
	}
	if got, _ := codexTreeFromFile(f, "/repo", roots[1:], src); got.name != "" {
		t.Fatal("removed worktree still shown")
	}
}

func TestCodexWorktreeChip(t *testing.T) {
	r := codexRepo{project: "ondeck", branch: "worktree-controls", tree: "controls", pr: " · PR #17 OPEN"}
	rows := ansi.Strip(codexRows(parseCodexTitle("Ready | GPT-6 medium"), r, time.Second, "", "", 120, 4))
	for _, part := range []string{"⌂ controls", "worktree-controls", "PR #17"} {
		if !strings.Contains(rows, part) {
			t.Fatal(rows)
		}
	}
}
