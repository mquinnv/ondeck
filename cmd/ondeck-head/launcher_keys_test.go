package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// bindLobbyKeys runs the launcher's bind_lobby_keys for head on the rig.
func bindLobbyKeys(t *testing.T, r *launchRig, head string) {
	t.Helper()
	script := `eval "$(sed -n -e '/^tmux_quote()/,/^}/p' -e '/^bind_lobby_keys()/,/^}/p' "$1")"; bind_lobby_keys "$2"`
	cmd := exec.Command("bash", "-c", script, "bash", launcherPath, head)
	cmd.Env = r.env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bind_lobby_keys: %v: %s", err, out)
	}
}

// bind_lobby_keys owns prefix S (Cmd+S) for the lobby: it binds the key when
// it is free, takes it over from the old ondeck binding (a jump to the
// switchboard), the switcher popup's or its own, and leaves a binding the
// user made alone. M-S follows the same rule and stays an alias.
func TestBindLobbyKeys(t *testing.T) {
	r := newLaunchRig(t)
	r.tmux("-f", "/dev/null", "new-session", "-d", "-s", "keys", "sleep 600")
	bind := func(t *testing.T) {
		t.Helper()
		bindLobbyKeys(t, r, "/opt/on deck/ondeck-head")
	}
	binding := func(table, key string) string {
		for _, line := range strings.Split(r.tmux("list-keys", "-T", table), "\n") {
			f := strings.Fields(line)
			// bind-key [-r] -T table key command…
			for i := 0; i+2 < len(f); i++ {
				if f[i] == "-T" && f[i+1] == table && f[i+2] == key {
					return strings.Join(f[i+3:], " ")
				}
			}
		}
		return ""
	}
	const ours = "send-keys -t =switchboard Down"
	for _, c := range []struct {
		name     string
		existing []string // a bind-key argv, nil for unbound
		wantOurs bool
	}{
		{"unbound", nil, true},
		{"old ondeck switchboard jump", []string{"bind-key", "S", "switch-client", "-t", "=switchboard"}, true},
		{"the switcher popup's", []string{"bind-key", "S", "run-shell", "-b", "/old/ondeck-head switcher --open --client=x"}, true},
		{"already ours", []string{"bind-key", "S", "if-shell", "-F", "#{==:#{session_name},switchboard}", "send-keys -t =switchboard Down", "display-message old"}, true},
		{"the user's own", []string{"bind-key", "S", "display-message", "mine"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			exec.Command(r.tmuxBin, "-S", r.sock, "unbind-key", "-T", "prefix", "S").Run()
			exec.Command(r.tmuxBin, "-S", r.sock, "unbind-key", "-n", "M-S").Run()
			if c.existing != nil {
				r.tmux(c.existing...)
			}
			bind(t)
			got := binding("prefix", "S")
			if c.wantOurs != strings.Contains(got, ours) {
				t.Errorf("prefix S = %q, want ours %v", got, c.wantOurs)
			}
			if !c.wantOurs && !strings.Contains(got, "mine") {
				t.Errorf("the user's binding was replaced: %q", got)
			}
			if ms := binding("root", "M-S"); !strings.Contains(ms, ours) {
				t.Errorf("M-S = %q, want the lobby alias", ms)
			}
			if c.wantOurs && got != binding("root", "M-S") {
				t.Errorf("prefix S %q and M-S %q differ", got, binding("root", "M-S"))
			}
		})
	}
	// A user's own M-S is left alone too.
	exec.Command(r.tmuxBin, "-S", r.sock, "unbind-key", "-n", "M-S").Run()
	r.tmux("bind-key", "-n", "M-S", "display-message", "mine")
	bind(t)
	if ms := binding("root", "M-S"); !strings.Contains(ms, "mine") {
		t.Errorf("the user's M-S was replaced: %q", ms)
	}
}

// With no lobby running, the key's fallback starts one whose pane runs the
// head, however awkward the head's path: the path goes through two levels of
// tmux quoting and a shell.
func TestBindLobbyKeysStartsMissingLobby(t *testing.T) {
	r := newLaunchRig(t)
	r.tmux("-f", "/dev/null", "new-session", "-d", "-s", "keys", "sleep 600")
	dir := filepath.Join(t.TempDir(), "on deck #1 $HOME")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "marker")
	head := filepath.Join(dir, "ondeck-head")
	if err := os.WriteFile(head, []byte("#!/bin/sh\necho \"$@\" > '"+marker+"'\nexec sleep 600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	bindLobbyKeys(t, r, head)
	// The bound command, run outside the lobby and with no client: the
	// fallback creates the lobby, and its switch-client finds no client.
	var cmdline string
	for _, line := range strings.Split(r.tmux("list-keys", "-T", "prefix"), "\n") {
		// bind-key -T prefix S <command>, columns padded with spaces.
		f := strings.Fields(line)
		if len(f) > 3 && f[1] == "-T" && f[2] == "prefix" && f[3] == "S" {
			cmdline = line[strings.Index(line, " if-shell ")+1:]
		}
	}
	if cmdline == "" {
		t.Fatalf("prefix S not bound:\n%s", r.tmux("list-keys", "-T", "prefix"))
	}
	conf := filepath.Join(t.TempDir(), "key.conf")
	if err := os.WriteFile(conf, []byte(cmdline+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exec.Command(r.tmuxBin, "-S", r.sock, "source-file", conf).Run()
	if !rigWaitFor(func() bool {
		b, err := os.ReadFile(marker)
		return err == nil && strings.TrimSpace(string(b)) == "switchboard"
	}) {
		b, _ := os.ReadFile(marker)
		t.Fatalf("lobby head not run: marker %q; sessions:\n%s", b, r.tmux("list-sessions"))
	}
}
