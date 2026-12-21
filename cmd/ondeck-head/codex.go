package main

import (
	"fmt"
	"os"
	"strings"
	"time"
)

func codexLaunchArgs(query string) []string {
	return append([]string{"--codex"}, launchArgs(query, "")...)
}

// The launcher requests only the Codex status in the terminal title.
// Never infer idle from a missing signal, or publish arbitrary pane text.
func codexState(title string) State {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "ready", "idle":
		return State{Kind: StateIdle}
	case "working", "thinking", "running":
		return State{Kind: StateThinking}
	case "waiting for approval", "approval needed", "waiting for input", "needs input", "waiting", "approval", "input needed":
		return State{Kind: StateBlocked, ToolName: "Codex"}
	case "exited", "error":
		return State{Kind: StateError}
	default:
		return State{Kind: StateWaiting}
	}
}

// Keep Codex out of Claude's transcript, hook and account paths. The lobby
// consumes the same state and timestamp as it does for a Claude head.
func runCodexHead(self, pane string) {
	if !paneIDRE.MatchString(self) || !paneIDRE.MatchString(pane) || self == pane {
		fmt.Fprintln(os.Stderr, "Codex head requires two tmux panes")
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	last := ""
	var since time.Time
	for ; ; <-ticker.C {
		raw, err := execTmux("display-message", "-p", "-t", pane, "#{pane_id}\t#{pane_dead}\t#{pane_title}")
		if err != nil {
			continue
		}
		fields := strings.SplitN(strings.TrimSuffix(raw, "\n"), "\t", 3)
		if len(fields) != 3 || fields[0] != pane || fields[1] == "1" {
			return
		}
		state := codexState(fields[2])
		value := statePublishValue(state)
		if value != last {
			since = time.Now()
			args, _ := statePublishArgs(self, value, since, false)
			args = append(args, ";", "set-option", "-t", self, infoModelOption, "Codex")
			if _, err := execTmux(args...); err != nil {
				continue
			}
			last = value
		}
		fmt.Printf("\033[H\033[2J  Codex  ·  %s  ·  %s\r\n", state.Label(), time.Since(since).Round(time.Second))
	}
}
