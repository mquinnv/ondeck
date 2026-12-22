package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

// fakeFollowTmux keeps enough tmux state to say where each client ends up.
type fakeFollowTmux struct {
	clients  map[string]string // client -> session
	sessions map[string]bool
	last     map[string]string // client -> what `switch-client -l` returns it to
	deny     map[string]bool   // "<client> <session>" switches that fail
	shown    map[string]string // client -> last display-message text
	calls    []string
	noList   bool     // list-clients fails
	windows  []string // sessions given a new window
}

func newFakeFollowTmux(clients map[string]string, sessions ...string) *fakeFollowTmux {
	f := &fakeFollowTmux{clients: clients, sessions: map[string]bool{},
		last: map[string]string{}, deny: map[string]bool{}, shown: map[string]string{}}
	for _, s := range sessions {
		f.sessions[s] = true
	}
	return f
}

func (f *fakeFollowTmux) run(args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	flag := func(name string) string {
		if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	switch args[0] {
	case "list-clients":
		if f.noList {
			return "", errors.New("tmux busy")
		}
		var lines []string
		for c, s := range f.clients {
			lines = append(lines, c+"\t"+s)
		}
		slices.Sort(lines)
		return strings.Join(lines, "\n"), nil
	case "has-session":
		if !f.sessions[strings.TrimPrefix(flag("-t"), "=")] {
			return "", errors.New("no such session")
		}
	case "new-session":
		f.sessions[flag("-s")] = true
	case "kill-session":
		delete(f.sessions, strings.TrimPrefix(flag("-t"), "="))
	case "new-window":
		if args[len(args)-1] != flag("-t") {
			return "", fmt.Errorf("window runs a command: %q", args)
		}
		f.windows = append(f.windows, flag("-t"))
	case "switch-client":
		c := flag("-c")
		dest := f.last[c]
		if !slices.Contains(args, "-l") {
			var exact bool
			dest, exact = strings.CutPrefix(flag("-t"), "=")
			if !exact {
				return "", fmt.Errorf("inexact target %q", flag("-t"))
			}
		}
		if !f.sessions[dest] || f.deny[c+" "+dest] {
			return "", errors.New("can't switch")
		}
		f.clients[c] = dest
	case "display-message":
		if args[len(args)-2] != "--" {
			return "", fmt.Errorf("the message could be read as a flag: %q", args)
		}
		f.shown[flag("-c")] = args[len(args)-1]
	}
	return "", nil
}

func (f *fakeFollowTmux) wantAt(t *testing.T, client, session string) {
	t.Helper()
	if got := f.clients[client]; got != session {
		t.Errorf("%s on %q, want %q (calls %q)", client, got, session, f.calls)
	}
}

func tempMovingSession() string { return fmt.Sprintf("ondeck-moving-%d", os.Getpid()) }

func TestFollowParksInLobbyThenLands(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src"}, "src", "switchboard", "dst")
	fl := newTransferFollow(f.run, "src", nil)
	fl.park()
	f.wantAt(t, "c1", "switchboard")
	fl.land("dst", nil)
	f.wantAt(t, "c1", "dst")
	if len(f.shown) != 0 {
		t.Errorf("messages on success: %q", f.shown)
	}
}

func TestFollowLeavesClientThatMovedOn(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src"}, "src", "switchboard", "dst", "other")
	fl := newTransferFollow(f.run, "src", nil)
	fl.park()
	f.clients["c1"] = "other"
	fl.land("dst", nil)
	f.wantAt(t, "c1", "other")
}

func TestFollowTakesExtraFromLobby(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src", "c2": "switchboard"}, "src", "switchboard", "dst")
	fl := newTransferFollow(f.run, "src", []string{"c2"})
	fl.park()
	fl.land("dst", nil)
	f.wantAt(t, "c1", "dst")
	f.wantAt(t, "c2", "dst")
}

func TestFollowFailureLeavesExtra(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src", "c2": "switchboard"}, "src", "switchboard")
	fl := newTransferFollow(f.run, "src", []string{"c2"})
	fl.park()
	fl.failed = true
	fl.land("src", errors.New("no #room at 5%\nsecond line"))
	f.wantAt(t, "c1", "src")
	f.wantAt(t, "c2", "switchboard")
	// The second line does not fit the message, so it says where that went.
	log, _ := warnLogPath()
	if got, want := f.shown["c1"], "no ##room at 5%% (full text in "+tmuxMessageLiteral(log)+")"; got != want {
		t.Errorf("c1 shown %q, want %q", got, want)
	}
	if data, err := os.ReadFile(log); err != nil || !strings.Contains(string(data), "no #room at 5% | second line") {
		t.Errorf("full text not in %s (%v)", log, err)
	}
	if _, ok := f.shown["c2"]; ok {
		t.Errorf("extra was shown the error: %q", f.shown)
	}
}

func TestFollowFailureTellsClientThatMovedOn(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src"}, "src", "switchboard", "other")
	fl := newTransferFollow(f.run, "src", nil)
	fl.park()
	f.clients["c1"] = "other"
	fl.failed = true
	fl.land("src", errors.New("boom"))
	f.wantAt(t, "c1", "other")
	if f.shown["c1"] != "boom" {
		t.Errorf("shown %q", f.shown)
	}
}

func TestFollowRefusalShowsErrorOnSource(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src", "c2": "switchboard", "c3": "other"}, "src", "switchboard", "other")
	fl := newTransferFollow(f.run, "src", []string{"c2"})
	fl.failed = true
	fl.land("", errors.New("refused"))
	f.wantAt(t, "c1", "src")
	f.wantAt(t, "c2", "switchboard")
	if len(f.shown) != 1 || f.shown["c1"] != "refused" {
		t.Errorf("shown %q", f.shown)
	}
}

func TestFollowPartialSuccessLandsAndShowsError(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src", "c2": "switchboard"}, "src", "switchboard", "dst")
	fl := newTransferFollow(f.run, "src", []string{"c2"})
	fl.park()
	fl.land("dst", errors.New("prompt not sent"))
	for _, c := range []string{"c1", "c2"} {
		f.wantAt(t, c, "dst")
		if f.shown[c] != "prompt not sent" {
			t.Errorf("%s shown %q", c, f.shown[c])
		}
	}
}

func TestFollowNoLobbyUsesTemporarySession(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src"}, "src", "dst")
	fl := newTransferFollow(f.run, "src", nil)
	fl.park()
	temp := tempMovingSession()
	f.wantAt(t, "c1", temp)
	fl.land("dst", nil)
	f.wantAt(t, "c1", "dst")
	if f.sessions[temp] {
		t.Error("temporary session not killed")
	}
}

func TestFollowKeepsTemporarySessionWithClients(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src"}, "src")
	fl := newTransferFollow(f.run, "src", nil)
	fl.park()
	delete(f.sessions, "src")
	fl.failed = true
	fl.land("", errors.New("gone"))
	temp := tempMovingSession()
	f.wantAt(t, "c1", temp)
	if !f.sessions[temp] {
		t.Error("temporary session killed with a client on it")
	}
	if f.shown["c1"] != "gone" {
		t.Errorf("shown %q", f.shown)
	}
	// Its sleep ends and would take the session, and the terminal, with it.
	if !slices.Equal(f.windows, []string{"=" + temp + ":"}) {
		t.Errorf("windows opened in %q, want one shell in %s", f.windows, temp)
	}
}

// With tmux not saying where anyone is, nobody can be shown to still be
// waiting, so nobody is moved.
func TestFollowFailedListingsMoveNobody(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src"}, "src", "switchboard", "dst")
	fl := newTransferFollow(f.run, "src", nil)
	// park still sees c1 on the source; its read-back and land's do not.
	fl.onPark = func([]string) { f.noList = true }
	fl.park()
	f.wantAt(t, "c1", "switchboard")
	fl.land("dst", nil)
	f.wantAt(t, "c1", "switchboard")
}

// One client that cannot be switched to the lobby falls back to its last
// session, and does not stop the others.
func TestFollowFallsBackToLastSession(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src", "c2": "src"}, "src", "switchboard", "dst", "prev")
	f.deny["c1 switchboard"] = true
	f.last["c1"] = "prev"
	fl := newTransferFollow(f.run, "src", nil)
	fl.park()
	f.wantAt(t, "c1", "prev")
	f.wantAt(t, "c2", "switchboard")
	fl.land("dst", nil)
	f.wantAt(t, "c1", "dst")
	f.wantAt(t, "c2", "dst")
}

func TestFollowOnParkRunsBeforeAnySwitch(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src", "c2": "switchboard"}, "src", "switchboard")
	fl := newTransferFollow(f.run, "src", []string{"c2"})
	var got []string
	fl.onPark = func(clients []string) {
		got = clients
		f.wantAt(t, "c1", "src")
	}
	fl.park()
	if !slices.Equal(got, []string{"c1", "c2"}) {
		t.Errorf("onPark got %q", got)
	}
}

func TestTmuxMessageLiteral(t *testing.T) {
	for in, want := range map[string]string{
		"a #{b} %H": "a ##{b} %%H",
		"ends in ;": `ends in \;`,
	} {
		if got := tmuxMessageLiteral(in); got != want {
			t.Errorf("tmuxMessageLiteral(%q) = %q, want %q", in, got, want)
		}
	}
}

// Clearing the target must not take a client out of the session it went to
// while waiting, though it too was moved earlier.
func TestFollowParkOffTargetLeavesClientThatMovedOn(t *testing.T) {
	f := newFakeFollowTmux(map[string]string{"c1": "src", "c2": "src"}, "src", "switchboard", "dst", "other")
	fl := newTransferFollow(f.run, "src", nil)
	var held []string
	fl.onPark = func(clients []string) { held = clients }
	fl.park()
	f.clients["c1"], f.clients["c2"] = "other", "dst"
	fl.parkOff("dst")
	f.wantAt(t, "c2", "switchboard")
	if !slices.Equal(held, []string{"c1", "c2"}) {
		t.Errorf("onPark got %q", held)
	}
	fl.failed = true
	fl.land("src", errors.New("boom"))
	f.wantAt(t, "c1", "other")
	f.wantAt(t, "c2", "src")
}
