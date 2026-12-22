package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

// The hidden `switcher` subcommand only switches the client to the lobby: it
// never opens a popup, and starts the lobby when it is absent.
func TestSwitcherCompatSwitchesToLobby(t *testing.T) {
	var calls []string
	tmux := func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		return "", nil
	}
	var stderr bytes.Buffer
	if code := runSwitcherCompat([]string{"--open", "--client", "/dev/ttys001", "--theme", "dark"}, &stderr, tmux, "/x/ondeck-head"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	want := []string{"has-session -t =switchboard", "switch-client -c /dev/ttys001 -t =switchboard"}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls %q, want %q", calls, want)
	}
	for _, c := range calls {
		if strings.Contains(c, "popup") {
			t.Errorf("opened a popup: %q", c)
		}
	}
}

func TestSwitcherCompatStartsAbsentLobby(t *testing.T) {
	var calls []string
	tmux := func(_ context.Context, args ...string) (string, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[0] == "has-session" {
			return "", errors.New("no session")
		}
		return "", nil
	}
	var stderr bytes.Buffer
	if code := runSwitcherCompat([]string{"--client", "c1"}, &stderr, tmux, "/x/ondeck-head"); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if len(calls) != 3 || calls[1] != "new-session -d -s switchboard exec '/x/ondeck-head' switchboard" || calls[2] != "switch-client -c c1 -t =switchboard" {
		t.Errorf("calls %q", calls)
	}
}

func TestSwitcherIsStillAKnownSubcommand(t *testing.T) {
	for _, s := range knownSubcommands {
		if s == "switcher" {
			return
		}
	}
	t.Error("switcher left knownSubcommands")
}

// A switch-client that fails is reported with exit 1, not swallowed.
func TestSwitcherCompatReportsSwitchFailure(t *testing.T) {
	tmux := func(_ context.Context, args ...string) (string, error) {
		if args[0] == "switch-client" {
			return "", errors.New("exit status 1")
		}
		return "", nil
	}
	var stderr bytes.Buffer
	if code := runSwitcherCompat([]string{"--client", "c1"}, &stderr, tmux, "/x/ondeck-head"); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "exit status 1") {
		t.Errorf("stderr %q does not report the failure", stderr.String())
	}
}
