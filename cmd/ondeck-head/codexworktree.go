package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Cache only path attribution, never the transcript or prompt.
type codexSource struct {
	path, dir string
	size      int64
	modified  time.Time
	roots     []worktreeRoot
	tree      worktreeRoot
}

func codexWorktree(dir, pid string, prev codexSource) (worktreeRoot, codexSource) {
	if name := worktreeNameForCwd(dir); name != "" {
		return worktreeRoot{path: dir, name: name}, codexSource{}
	}
	roots := linkedWorktreeRoots(dir, time.Now())
	if len(roots) == 0 {
		return worktreeRoot{}, codexSource{}
	}
	thread, err := codexRolloutForPID(pid)
	if err != nil {
		return worktreeRoot{}, codexSource{}
	}
	return codexTreeFromFile(thread.path, dir, roots, prev)
}

func codexTreeFromFile(path, dir string, roots []worktreeRoot, prev codexSource) (worktreeRoot, codexSource) {
	f, err := os.Open(path)
	if err != nil {
		return worktreeRoot{}, codexSource{}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return worktreeRoot{}, codexSource{}
	}
	if path == prev.path && dir == prev.dir && info.Size() == prev.size && info.ModTime() == prev.modified && slices.Equal(roots, prev.roots) {
		return prev.tree, prev
	}
	buf := make([]byte, min(info.Size(), 2<<20))
	if _, err := f.ReadAt(buf, info.Size()-int64(len(buf))); err != nil {
		return worktreeRoot{}, codexSource{}
	}
	tree := codexToolTree(buf, dir, roots)
	return tree, codexSource{path: path, dir: dir, size: info.Size(), modified: info.ModTime(), roots: roots, tree: tree}
}

// Match tool inputs only. Listing worktrees, an assistant reply or a prompt
// mentioning a sibling must never set this session's branch or PR.
func codexToolTree(data []byte, dir string, roots []worktreeRoot) worktreeRoot {
	// Codex can reuse a stored shell helper across calls. Its workdir is
	// visible only when the helper is defined, so retain a longer fallback.
	const codexWindow = 100
	var commands []string
	for len(data) > 0 && len(commands) < codexWindow {
		i := bytes.LastIndexByte(data, '\n') + 1
		line := data[i:]
		data = data[:max(0, i-1)]
		var row struct {
			Type    string
			Payload struct{ Type, Name, Input, Arguments string }
		}
		if json.Unmarshal(line, &row) != nil || row.Type != "response_item" {
			continue
		}
		p := row.Payload
		var text string
		switch p.Type {
		case "custom_tool_call":
			if p.Name != "exec" && p.Name != "apply_patch" {
				continue
			}
			text = p.Input
		case "function_call":
			if p.Name != "exec_command" && p.Name != "shell_command" && p.Name != "shell" {
				continue
			}
			text = p.Arguments
		default:
			continue
		}
		commands = append(commands, text)
	}
	// Use full paths as identities, since sibling checkouts can have the same basename.
	var candidates []worktreeRoot
	for _, r := range roots {
		candidates = append(candidates, worktreeRoot{path: r.path, name: r.path})
		if rel, err := filepath.Rel(dir, r.path); err == nil && strings.Contains(rel, "/") {
			candidates = append(candidates, worktreeRoot{path: rel, name: r.path})
		}
	}
	winner := dominantWorktree(commands[:min(len(commands), worktreeCmdWindow)], candidates)
	if winner == "" && len(commands) > worktreeCmdWindow {
		winner = dominantWorktree(commands, candidates)
	}
	for _, r := range roots {
		if r.path == winner {
			return r
		}
	}
	return worktreeRoot{}
}
