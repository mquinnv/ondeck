package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// runSwitcher is the hidden `switcher` subcommand, kept only for tmux servers
// that still carry the old Cmd+S popup binding after a binary upgrade: until
// the launcher rebinds the key, it must not error. It does what the new
// binding does, switching the client to the switchboard, and starts the lobby
// as the binding's fallback does when it is absent. No popup opens.
func runSwitcher(args []string, stderr io.Writer) int {
	self, err := os.Executable()
	if err != nil {
		self = "ondeck-head"
	}
	return runSwitcherCompat(args, stderr, swTmux, self)
}

func runSwitcherCompat(args []string, stderr io.Writer, tmux func(ctx context.Context, args ...string) (string, error), self string) int {
	fs := flag.NewFlagSet("switcher", flag.ContinueOnError)
	fs.SetOutput(stderr)
	client := fs.String("client", "", "tmux client to switch")
	// The old binding's remaining flags parse and mean nothing now.
	fs.String("theme", "", "ignored")
	fs.Bool("open", false, "ignored")
	fs.String("prefix", "", "ignored")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	target := "=" + swLobbySession
	if _, err := tmux(ctx, "has-session", "-t", target); err != nil {
		quoted := "'" + strings.ReplaceAll(self, "'", `'\''`) + "'"
		if _, err := tmux(ctx, "new-session", "-d", "-s", swLobbySession, "exec "+quoted+" switchboard"); err != nil {
			fmt.Fprintf(stderr, "ondeck-head switcher: starting the switchboard: %v\n", switcherExecErr(err))
			return 1
		}
	}
	sw := []string{"switch-client", "-t", target}
	if *client != "" {
		sw = []string{"switch-client", "-c", *client, "-t", target}
	}
	if _, err := tmux(ctx, sw...); err != nil {
		fmt.Fprintf(stderr, "ondeck-head switcher: %v\n", switcherExecErr(err))
		return 1
	}
	return 0
}
