package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeVoiceTmux answers the calls voicetmux.go makes to resolve a command
// (list-commands, has-session, list-clients) the way tmux 3.8a does, and
// records every other call as a run.
type fakeVoiceTmux struct {
	mu      sync.Mutex
	panes   []voiceTarget
	clients []string          // "name\tpid\tlast session\tsession"
	modes   map[string]string // pane -> pane_in_mode, "0" when not set
	runs    [][]string
	out     voiceTmuxOut
	err     error
}

// voiceTestUsage is list-commands' text, verbatim from tmux 3.8a.
var voiceTestUsage = map[string]string{
	"send-keys":         "[-FHKlMRX] [-c target-client] [-N repeat-count] [-t target-pane] [key ...]",
	"kill-session":      "[-aCg] [-f filter] [-t target-session]",
	"kill-server":       "",
	"kill-window":       "[-a] [-f filter] [-t target-window]",
	"kill-pane":         "[-a] [-f filter] [-t target-pane]",
	"respawn-pane":      "[-Ek] [-c start-directory] [-e environment] [-t target-pane] [shell-command [argument ...]]",
	"set-option":        "[-aFgopqsuUw] [-t target-pane] option [value]",
	"run-shell":         "[-bCE] [-c start-directory] [-d delay] [-t target-pane] [shell-command [argument ...]]",
	"display-message":   "[-aCIjlNpv] [-c target-client] [-d delay] [-F format] [-t target-pane] [message]",
	"new-session":       "[-AdDEPX] [-c start-directory] [-e environment] [-F format] [-f flags] [-n window-name] [-s session-name] [-t target-session] [-x width] [-y height] [shell-command [argument ...]]",
	"new-window":        "[-abdEkPS] [-c start-directory] [-e environment] [-F format] [-n window-name] [-t target-window] [shell-command [argument ...]]",
	"move-window":       "[-abdkr] [-s src-window] [-t dst-window]",
	"swap-pane":         "[-dDUZ] [-s src-pane] [-t dst-pane]",
	"break-pane":        "[-abdPW] [-F format] [-n window-name] [-s src-pane] [-t dst-window] [-x width] [-y height] [-X x-position] [-Y y-position]",
	"switch-client":     "[-ElnprZ] [-c target-client] [-t target-session] [-T key-table] [-O order]",
	"detach-client":     "[-aP] [-E shell-command] [-s target-session] [-t target-client]",
	"resize-pane":       "[-MTZ] [-D lines] [-L columns] [-R columns] [-U lines] [-x width] [-y height] [-t target-pane]",
	"server-access":     "[-adglrw] [-t target-pane] [user|group]",
	"set-window-option": "[-aFgoqu] [-t target-window] option [value]",
	"select-pane":       "[-DdeLlMmRUZ] [-T title] [-t target-pane]",
	"send-prefix":       "[-2] [-t target-pane]",
	"pipe-pane":         "[-IOo] [-t target-pane] [shell-command]",
	"source-file":       "[-Fnqv] [-t target-pane] path ...",
	"if-shell":          "[-bF] [-t target-pane] shell-command command [command]",
	"bind-key":          "[-nr] [-T key-table] [-N note] key [command [argument ...]]",
	"paste-buffer":      "[-dprS] [-s separator] [-b buffer-name] [-t target-pane]",
	"list-sessions":     "[-r] [-F format] [-f filter] [-O order]",
	"list-windows":      "[-ar] [-F format] [-f filter] [-O order][-t target-session]",
	"list-panes":        "[-asr] [-F format] [-f filter] [-O order][-t target-window]",
	"list-clients":      "[-F format] [-f filter] [-O order][-t target-session]",
	"has-session":       "[-t target-session]",
	"show-options":      "[-AgHpqsvw] [-F format] [-t target-pane] [option]",
	"capture-pane":      "[-aCeFHIJLMNpPqRT] [-b buffer-name] [-E end-line] [-S start-line] [-t target-pane]",
	"set-hook":          "[-agpERTuw] [-B name:what:format] [-t target-pane] [hook] [command]",
	"set-environment":   "[-Fhgru] [-t target-session] variable [value]",
	"show-hooks":        "[-Bgpw] [-F format] [-t target-pane] [hook]",
	"load-buffer":       "[-b buffer-name] [-t target-client] path",
	"wait-for":          "[-L|-S|-U] channel", // as older versions write it
	"display-popup":     "[-BCEkN] [-b border-lines] [-c target-client] [-d start-directory] [-e environment] [-h height] [-s style] [-S border-style] [-t target-pane] [-T title] [-w width] [-x position] [-y position] [shell-command [argument ...]]",
	"set-buffer":        "[-aw] [-b buffer-name] [-n new-buffer-name] [-t target-client] [data]",
}

var voiceTestAliases = map[string]string{"send": "send-keys", "kill-ses": "kill-session", "set": "set-option", "detach": "detach-client"}

func newFakeVoiceTmux() *fakeVoiceTmux {
	return &fakeVoiceTmux{panes: []voiceTarget{
		{session: "api-2", sid: "$2", wid: "@2", winIndex: "0", winName: "main", pane: "%2", pid: "200", program: "claude"},
		{session: "web", sid: "$3", wid: "@3", winIndex: "0", winName: "main", pane: "%3", pid: "300", program: "claude"},
		{session: "voice", sid: "$4", wid: "@4", winIndex: "0", winName: "main", pane: "%4", pid: "400", program: "claude"},
		{session: "deck", sid: "$5", wid: "@5", winIndex: "0", winName: "main", pane: "%5", pid: "500", program: "ondeck-head"},
		{session: "web", sid: "$3", wid: "@3", winIndex: "0", winName: "main", pane: "%6", pid: "600", program: "fish"},
		{session: "web", sid: "$3", wid: "@7", winIndex: "1", winName: "logs", pane: "%7", pid: "700", program: "tail"},
	}, clients: []string{"/dev/ttys001\t9001\tapi-2\tweb", "/dev/ttys0011\t9002\t\tdeck"}}
}

func (f *fakeVoiceTmux) call(_ context.Context, args ...string) (voiceTmuxOut, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	missing := voiceTmuxOut{Err: "can't find it\n", Exit: 1}
	switch args[0] {
	case "list-commands":
		name := args[len(args)-1]
		if full, ok := voiceTestAliases[name]; ok {
			name = full
		}
		u, ok := voiceTestUsage[name]
		if !ok {
			return voiceTmuxOut{Err: "unknown command: " + name, Exit: 1}, nil
		}
		return voiceTmuxOut{Out: name + "\t" + u + "\n"}, nil
	case "has-session":
		if len(args) < 4 || args[3] != ";" {
			break
		}
		for _, p := range f.panes {
			for _, t := range []string{"=" + p.session + ":", "=" + p.session + ":=0", "=" + p.session + ":." + p.pane, p.sid + ":", p.sid + ":" + p.wid, p.wid, p.pane} {
				if t == args[2] {
					facts := []string{p.sid, p.wid, p.pane, p.pid, p.winIndex, p.winName, p.program, p.session}
					if strings.Contains(args[len(args)-1], "#{pane_in_mode}") {
						mode := f.modes[p.pane]
						if mode == "" {
							mode = "0"
						}
						facts = append(facts[:7:7], mode, p.session)
					}
					return voiceTmuxOut{Out: strings.Join(facts, "\t") + "\n"}, nil
				}
			}
		}
		return missing, nil
	case "show-options":
		if len(args) == 2 && args[1] == "-s" {
			return voiceTmuxOut{Out: "buffer-limit 50\ncommand-alias[0] split-pane=split-window\nescape-time 10\nprefix-timeout 0\nuser-keys\n@mine 1\n"}, nil
		}
	case "list-clients":
		if len(args) == 3 && args[1] == "-F" {
			return voiceTmuxOut{Out: strings.Join(f.clients, "\n") + "\n"}, nil
		}
	}
	f.runs = append(f.runs, args)
	return f.out, f.err
}

func (f *fakeVoiceTmux) ran() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.runs...)
}

func tmuxHub(t *testing.T, sessions ...swSession) (*remoteHub, http.Handler, *fakeVoiceTmux, *fakeRemote) {
	t.Helper()
	fr, ft := newFakeRemote(), newFakeVoiceTmux()
	hub, h, _ := voiceTestHub(t, nil, fr)
	hub.fleet.publish(swSnapshot{Lobby: "deck", Sessions: sessions}, RateLimits{}, false, nil, remoteT0)
	hub.tmuxFn = ft.call
	hub.spokeFn = func(time.Time) (bool, error) { return true, nil }
	return hub, h, ft, fr
}

func working(name, pane string) swSession {
	return swSession{Name: name, ClaudePane: pane, State: "Tool:Bash", Since: remoteT0}
}

func TestVoiceTmuxProposeAndRun(t *testing.T) {
	for _, c := range []struct {
		args  []string
		lines []string
		run   []string // what tmux is given
	}{
		{[]string{"send", "-t", "web", "-l", "it's; rm"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", `COMMAND tmux send-keys -t web -l 'it'\''s; rm'`},
			[]string{"send-keys", "-t", "$3:@3.%3", "-l", "it's; rm"}},
		{[]string{"kill-ses", "-t", "=api-2"}, []string{
			"TARGET api-2 (api two), window 0 (main), pane %2 running claude", "COMMAND tmux kill-session -t =api-2"},
			[]string{"kill-session", "-t", "$2"}},
		{[]string{"kill-pane", "-t", "%6"}, []string{
			"TARGET web (web), window 0 (main), pane %6 running fish", "COMMAND tmux kill-pane -t %6"},
			[]string{"kill-pane", "-t", "$3:@3.%6"}},
		{[]string{"kill-window", "-t", "@2"}, []string{
			"TARGET api-2 (api two), window 0 (main), pane %2 running claude", "COMMAND tmux kill-window -t @2"},
			[]string{"kill-window", "-t", "$2:@2"}},
		{[]string{"send-keys", "-t", "$3", "--", "-t", "x"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", "COMMAND tmux send-keys -t '$3' -- -t x"},
			[]string{"send-keys", "-t", "$3:@3.%3", "--", "-t", "x"}},
		{[]string{"swap-pane", "-s", "web", "-t", "api-2:0"}, []string{
			"TARGET (source) web (web), window 0 (main), pane %3 running claude", "TARGET (destination) api-2 (api two), window 0 (main), pane %2 running claude",
			"COMMAND tmux swap-pane -s web -t api-2:0"},
			[]string{"swap-pane", "-s", "$3:@3.%3", "-t", "$2:@2.%2"}},
		{[]string{"new-window", "-t", "web"}, []string{
			"TARGET web (web), a new window at the next free index", "COMMAND tmux new-window -t web"},
			[]string{"new-window", "-t", "$3:"}},
		{[]string{"new-window", "-a", "-t", "web"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", "COMMAND tmux new-window -a -t web"},
			[]string{"new-window", "-a", "-t", "$3:0"}},
		{[]string{"new-window", "-k", "-t", "web:00"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", "COMMAND tmux new-window -k -t web:00"},
			[]string{"new-window", "-k", "-t", "$3:0"}},
		{[]string{"new-window", "-t", "web:007"}, []string{
			"TARGET web (web), window 7, not there yet", "COMMAND tmux new-window -t web:007"},
			[]string{"new-window", "-t", "$3:7"}},
		{[]string{"new-window", "-t", "@7"}, []string{
			"TARGET web (web), window 1 (logs), pane %7 running tail", "COMMAND tmux new-window -t @7"},
			[]string{"new-window", "-t", "$3:1"}},
		{[]string{"move-window", "-r", "-t", "web"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", "COMMAND tmux move-window -r -t web"},
			[]string{"move-window", "-r", "-t", "$3"}},
		{[]string{"send-keys", "-K", "-c", "/dev/ttys001", "C-b"}, []string{
			"TARGET terminal /dev/ttys001, on web", "COMMAND tmux send-keys -K -c /dev/ttys001 C-b"},
			[]string{"send-keys", "-K", "-c", "/dev/ttys001", "C-b"}},
		{[]string{"new-window", "-t", "web:7"}, []string{
			"TARGET web (web), window 7, not there yet", "COMMAND tmux new-window -t web:7"},
			[]string{"new-window", "-t", "$3:7"}},
		{[]string{"switch-client", "-c", "/dev/ttys001", "-t", "api-2"}, []string{
			"TARGET terminal /dev/ttys001, on web", "TARGET (destination) api-2 (api two), window 0 (main), pane %2 running claude",
			"COMMAND tmux switch-client -c /dev/ttys001 -t api-2"},
			[]string{"switch-client", "-c", "/dev/ttys001", "-t", "$2"}},
		{[]string{"detach", "-s", "web"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", "COMMAND tmux detach-client -s web"},
			[]string{"detach-client", "-s", "$3"}},
		{[]string{"resize-pane", "-D", "-t", "web"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", "COMMAND tmux resize-pane -D -t web"},
			[]string{"resize-pane", "-D", "-t", "$3:@3.%3"}},
		{[]string{"resize-pane", "-D", "5", "-t", "web"}, []string{
			"TARGET web (web), window 0 (main), pane %3 running claude", "COMMAND tmux resize-pane -D 5 -t web"},
			[]string{"resize-pane", "-D", "5", "-t", "$3:@3.%3"}},
		{[]string{"set", "-g", "mouse", "on"}, []string{"COMMAND tmux set-option -g mouse on", "WARN This changes it for every session."}, []string{"set-option", "-g", "mouse", "on"}},
		{[]string{"set-option", "-s", "escape-time", "0"}, []string{"COMMAND tmux set-option -s escape-time 0", "WARN This changes it for every session."}, []string{"set-option", "-s", "escape-time", "0"}},
		{[]string{"set-option", "-s", "user-keys[3]", "x"}, []string{"COMMAND tmux set-option -s 'user-keys[3]' x", "WARN This changes it for every session."}, []string{"set-option", "-s", "user-keys[3]", "x"}},
		{[]string{"set-option", "-s", "--", "@new", "x"}, []string{"COMMAND tmux set-option -s -- @new x", "WARN This changes it for every session."}, []string{"set-option", "-s", "--", "@new", "x"}},
		{[]string{"set-option", "-gs", "status-left", "x"}, []string{"COMMAND tmux set-option -gs status-left x", "WARN This changes it for every session."}, []string{"set-option", "-gs", "status-left", "x"}},
		{[]string{"set-hook", "-g", "alert-bell", "x"}, []string{"COMMAND tmux set-hook -g alert-bell x", "WARN This changes it for every session.", "WARN The commands in this may act on more than was read out."}, []string{"set-hook", "-g", "alert-bell", "x"}},
		{[]string{"new-window", "-S", "-k", "-n", "logs", "-t", "web"}, []string{
			"TARGET web (web), window logs if it exists, else a new one", "COMMAND tmux new-window -S -k -n logs -t web"},
			[]string{"new-window", "-S", "-k", "-n", "logs", "-t", "$3:"}},
		{[]string{"new-window", "-S", "-a", "-nlogs", "-t", "web"}, []string{
			"TARGET web (web), window logs if it exists, else a new one", "COMMAND tmux new-window -S -a -nlogs -t web"},
			[]string{"new-window", "-S", "-a", "-nlogs", "-t", "$3:"}},
		{[]string{"new-window", "-S", "-t", "web"}, []string{
			"TARGET web (web), a new window at the next free index", "COMMAND tmux new-window -S -t web"},
			[]string{"new-window", "-S", "-t", "$3:"}},
		{[]string{"run-shell", "echo a\necho $HOME"}, []string{`COMMAND tmux run-shell $'echo a\necho $HOME'`, "WARN The commands in this may act on more than was read out."}, []string{"run-shell", "echo a\necho $HOME"}},
		{[]string{"display-message", `a\;`}, []string{`COMMAND tmux display-message 'a\;'`}, []string{"display-message", `a\;`}},
		{[]string{"new-session", "-d", "-s", "fresh"}, []string{"COMMAND tmux new-session -d -s fresh"}, []string{"new-session", "-d", "-s", "fresh"}},
		{[]string{"switch-client", "-rl", "-c", "/dev/ttys001"}, []string{
			"TARGET terminal /dev/ttys001, on web", "TARGET (destination) api-2 (api two), window 0 (main), pane %2 running claude",
			"COMMAND tmux switch-client -rl -c /dev/ttys001"},
			[]string{"switch-client", "-t", "$2", "-r", "-c", "/dev/ttys001"}},
		{[]string{"switch-client", "-l", "-c", "/dev/ttys001"}, []string{
			"TARGET terminal /dev/ttys001, on web", "TARGET (destination) api-2 (api two), window 0 (main), pane %2 running claude",
			"COMMAND tmux switch-client -l -c /dev/ttys001"},
			[]string{"switch-client", "-t", "$2", "-c", "/dev/ttys001"}},
		{[]string{"switch-client", "-c", "/dev/ttys001", "-r"}, []string{
			"TARGET terminal /dev/ttys001, on web", "TARGET (destination) web (web), window 0 (main), pane %3 running claude",
			"COMMAND tmux switch-client -c /dev/ttys001 -r"},
			[]string{"switch-client", "-t", "$3", "-c", "/dev/ttys001", "-r"}},
		{[]string{"switch-client", "-c", "/dev/ttys001", "-n"}, []string{
			"TARGET terminal /dev/ttys001, on web", "COMMAND tmux switch-client -c /dev/ttys001 -n",
			"WARN tmux picks which session the terminal goes to: the next in its list."},
			[]string{"switch-client", "-c", "/dev/ttys001", "-n"}},
		{[]string{"switch-client", "-c", "/dev/ttys001", "-r", "-T", "root"}, []string{
			"TARGET terminal /dev/ttys001, on web", "COMMAND tmux switch-client -c /dev/ttys001 -r -T root"},
			[]string{"switch-client", "-c", "/dev/ttys001", "-r", "-T", "root"}},
		{[]string{"set-buffer", "x"}, []string{"COMMAND tmux set-buffer x"}, []string{"set-buffer", "x"}},
		{[]string{"load-buffer", "/tmp/x"}, []string{"COMMAND tmux load-buffer /tmp/x"}, []string{"load-buffer", "/tmp/x"}},
		{[]string{"load-buffer", "-w", "-t", "/dev/ttys001", "/tmp/x"}, []string{
			"TARGET terminal /dev/ttys001, on web", "COMMAND tmux load-buffer -w -t /dev/ttys001 /tmp/x"},
			[]string{"load-buffer", "-w", "-t", "/dev/ttys001", "/tmp/x"}},
		{[]string{"wait-for", "-S", "x"}, []string{"COMMAND tmux wait-for -S x"}, []string{"wait-for", "-S", "x"}},
		{[]string{"display-popup", "-c", "/dev/ttys001", "-t", "web", "top"}, []string{
			"TARGET terminal /dev/ttys001, on web", "TARGET web (web), window 0 (main), pane %3 running claude",
			"COMMAND tmux display-popup -c /dev/ttys001 -t web top"},
			[]string{"display-popup", "-c", "/dev/ttys001", "-t", "$3:@3.%3", "top"}},
		{[]string{"server-access", "-l"}, []string{"COMMAND tmux server-access -l"}, []string{"server-access", "-l"}},
	} {
		_, h, ft, _ := tmuxHub(t)
		ft.out = voiceTmuxOut{Out: "said\n"}
		id, lines := proposeID(t, h, "tmux", c.args...)
		if !reflect.DeepEqual(lines, c.lines) {
			t.Errorf("%q: lines\n%q\nwant\n%q", c.args, lines, c.lines)
		}
		if n := len(ft.ran()); n != 0 {
			t.Errorf("%q: proposing ran %q", c.args, ft.ran())
		}
		if code, r := runVoiceID(h, id); code != 200 || r != (voiceRunResult{Result: "done", Output: "said"}) {
			t.Errorf("%q: run %d %+v", c.args, code, r)
		}
		runVoiceID(h, id)
		if got := ft.ran(); len(got) != 1 || !reflect.DeepEqual(got[0], c.run) {
			t.Errorf("%q: ran %q, want once %q", c.args, got, c.run)
		}
	}
}

func TestVoiceTmuxRefusals(t *testing.T) {
	for _, c := range []struct {
		want string
		args []string
	}{
		{"bad request", nil},
		{"bad request", []string{""}},
		{"bad request", []string{"-L", "other", "kill-server"}},
		{"bad request", []string{"no-such-command"}},
		{"bad request", []string{"kill-session", "-Q", "-t", "web"}},
		{"bad request", []string{"kill-session", "-t"}},
		{"bad request", []string{"kill-session", "-t", "web", "-t", "api-2"}},
		{"bad request", []string{"send-keys", "-t", "web", "a\x00b"}},
		{"several", []string{"kill-session", "-t", "web", ";", "kill-server"}},
		{"several", []string{"send-keys", "-t", "web", "ls;"}},
		{"several", []string{"kill-server;"}},
		{"several", []string{"kill-session", "-t", "web;", "kill-server"}},
		{"no_target", []string{"kill-session"}},
		{"no_target", []string{"kill-session", "-a"}},
		{"no_target", []string{"send-keys", "y"}},
		{"no_target", []string{"send-keys", "--", "-t", "web"}},
		{"no_target", []string{"kill-session", "-tweb"}},
		{"no_target", []string{"kill-session", "-at", "web"}},
		{"no_target", []string{"set-option", "status", "off"}},
		{"no_target", []string{"swap-pane", "-t", "web"}},
		{"no_target", []string{"break-pane", "-t", "web:"}},
		{"no_target", []string{"switch-client", "-t", "web"}},
		{"no_target", []string{"detach-client", "-a"}},
		{"no_target", []string{"switch-client", "-l"}},
		{"no_target", []string{"switch-client", "-n"}},
		{"no_target", []string{"switch-client", "-c", "/dev/ttys001"}},
		{"no_target", []string{"switch-client", "-c", "/dev/ttys001", "-E"}},
		{"bad request", []string{"switch-client", "-c", "/dev/ttys001", "-l", "-t", "web"}},
		{"bad request", []string{"switch-client", "-c", "/dev/ttys001", "-n", "-t", "web"}},
		{"bad request", []string{"switch-client", "-c", "/dev/ttys001", "-p", "-t", "web"}},
		{"bad request", []string{"switch-client", "-c", "/dev/ttys001", "-T", "root", "-t", "web"}},
		{"bad request", []string{"switch-client", "-c", "/dev/ttys001", "-T", "root", "-l"}},
		{"bad request", []string{"switch-client", "-c", "/dev/ttys001", "-ln"}},
		{"gone", []string{"switch-client", "-c", "/dev/ttys0011", "-l"}}, // it has no last session
		{"no_target", []string{"set-buffer", "-w", "x"}},
		{"no_target", []string{"load-buffer", "-w", "/tmp/x"}},
		{"no_target", []string{"display-popup", "-t", "web", "top"}},
		// tmux would ignore the target, or read it another way than it reads out.
		{"bad request", []string{"new-window", "-t", "web:+2"}},
		{"bad request", []string{"new-window", "-t", "web:-"}},
		{"bad request", []string{"new-window", "-t", "web:{next}"}},
		{"bad request", []string{"link-window", "-s", "web:0", "-t", "web:+1"}},
		{"bad request", []string{"new-window", "-a", "-t", "web:+1"}},
		{"bad request", []string{"move-window", "-r", "-t", "web:0"}},
		{"bad request", []string{"move-window", "-r", "-s", "web", "-t", "web"}},
		{"bad request", []string{"swap-pane", "-D", "-s", "web", "-t", "api-2"}},
		{"bad request", []string{"set-option", "-g", "-t", "web", "mouse", "on"}},
		{"bad request", []string{"set-option", "-gs", "-t", "web", "escape-time", "0"}},
		{"bad request", []string{"set-hook", "-g", "-t", "web", "alert-bell", "x"}},
		{"bad request", []string{"set-hook", "-gw", "-t", "web", "window-resized", "x"}},
		{"bad request", []string{"set-environment", "-g", "-t", "web", "A", "1"}},
		{"bad request", []string{"show-hooks", "-g", "-t", "web", "alert-bell"}},
		// Without a target these act on the lobby's own session or pane.
		{"no_target", []string{"set-option", "-s", "status-left", "x"}},
		{"no_target", []string{"set-option", "-s", "escape", "0"}}, // not a whole name
		{"no_target", []string{"set-option", "-s"}},
		{"no_target", []string{"set-option", "-g", "-p", "@p", "x"}},
		{"no_target", []string{"set-option", "-gF", "@p", "#{pane_id}"}},
		{"no_target", []string{"set-option", "-gU", "@p"}},
		{"no_target", []string{"set-hook", "alert-bell", "x"}},
		{"no_target", []string{"set-hook", "-R", "alert-bell"}},
		{"no_target", []string{"set-hook", "-gR", "alert-bell"}},
		{"no_target", []string{"set-environment", "A", "1"}},
		{"no_target", []string{"set-environment", "-gF", "A", "#{pane_id}"}},
		{"no_target", []string{"show-options", "status-left"}},
		{"no_target", []string{"show-options", "-s", "status-left"}},
		{"no_target", []string{"show-hooks", "-g", "-p", "pane-died"}},
		{"bad request", []string{"send-keys", "-K", "-c", "/dev/ttys001", "-t", "web", "x"}},
		{"bad request", []string{"detach-client", "-s", "web", "-t", "/dev/ttys001"}},
		{"no_target", []string{"send-keys", "-K", "x"}},
		{"gone", []string{"new-window", "-a", "-t", "web:7"}},
		{"gone", []string{"new-window", "-t", "web:2147483648"}},
		{"gone", []string{"new-window", "-t", "web:99999999999999999999"}},
		{"gone", []string{"kill-session", "-t", "api"}}, // api-2 is alive
		{"gone", []string{"kill-session", "-t", "=api"}},
		{"gone", []string{"send-keys", "-t", "api:0", "y"}},
		{"gone", []string{"send-keys", "-t", "api:", "y"}},
		{"gone", []string{"kill-session", "-t", "ap*"}},
		{"gone", []string{"kill-session", "-t", ""}},
		{"gone", []string{"kill-session", "-t", "="}},
		{"gone", []string{"send-keys", "-t", ":0", "y"}},
		{"gone", []string{"send-keys", "-t", ".1", "y"}},
		{"gone", []string{"send-keys", "-t", "{last}", "y"}},
		{"gone", []string{"send-keys", "-t", "!", "y"}},
		{"gone", []string{"send-keys", "-t", "%99", "y"}},
		{"gone", []string{"send-keys", "-t", "web:9", "y"}},
		{"gone", []string{"new-window", "-t", "api:9"}},
		{"gone", []string{"run-shell", "-t", "api", "true"}},
		{"gone", []string{"detach-client", "-t", "/dev/ttys00"}},
		{"gone", []string{"switch-client", "-c", "/dev/ttys002", "-t", "web"}},
	} {
		_, h, ft, _ := tmuxHub(t)
		rec := postVoice(h, "propose", map[string]any{"kind": "tmux", "args": c.args})
		if got := voiceResultOf(rec.Code, rec.Body.Bytes()); rec.Code == 200 || got != c.want {
			t.Errorf("%q: %d %q, want %q", c.args, rec.Code, got, c.want)
		}
		if len(ft.ran()) != 0 {
			t.Errorf("%q ran %q", c.args, ft.ran())
		}
	}
}

// What is on the other end of the target between the read-back and the run.
func TestVoiceTmuxChanged(t *testing.T) {
	idle := func() swSession { return idleSess("web", "%3", remoteT0) }
	for _, c := range []struct {
		name   string
		sess   swSession
		args   []string
		before func(*fakeRemote)
		change func(*remoteHub, *fakeVoiceTmux, *fakeRemote)
		want   string
	}{
		{"nothing", idle(), nil, nil, func(*remoteHub, *fakeVoiceTmux, *fakeRemote) {}, "done"},
		{"another pane", idle(), nil, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) { ft.panes[1].pane = "%9" }, "changed"},
		{"another program", idle(), nil, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) { ft.panes[1].program = "fish" }, "changed"},
		{"the pane was restarted", idle(), nil, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) { ft.panes[1].pid = "301" }, "changed"},
		{"a new session under the name", idle(), nil, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) { ft.panes[1].sid = "$9" }, "changed"},
		{"the session ended", idle(), nil, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) {
			for i := range ft.panes {
				ft.panes[i].session = strings.Replace(ft.panes[i].session, "web", "web-2", 1)
			}
		}, "gone"},
		{"text was typed", idle(), nil, nil, func(_ *remoteHub, _ *fakeVoiceTmux, fr *fakeRemote) {
			fr.captureE["%3"] = readFixture(t, "prompt_draft.txt")
		}, "changed"},
		{"the text was edited", idle(), nil, func(fr *fakeRemote) { fr.captureE["%3"] = readFixture(t, "prompt_trydraft.txt") },
			func(_ *remoteHub, _ *fakeVoiceTmux, fr *fakeRemote) {
				fr.captureE["%3"] = strings.Replace(readFixture(t, "prompt_trydraft.txt"), `Try "`, `Try "now `, 1)
			}, "changed"},
		{"a suggestion appeared", idle(), nil, nil, func(_ *remoteHub, _ *fakeVoiceTmux, fr *fakeRemote) {
			fr.captureE["%3"] = readFixture(t, "prompt_suggestion.txt")
		}, "done"},
		{"a prompt came up while it worked", working("web", "%3"), nil, nil, func(_ *remoteHub, _ *fakeVoiceTmux, fr *fakeRemote) {
			fr.permitPane(t, "%3")
		}, "changed"},
		{"another prompt", waitingSess("web", "%3", remoteT0), nil, func(fr *fakeRemote) { fr.permitPane(t, "%3") },
			func(_ *remoteHub, _ *fakeVoiceTmux, fr *fakeRemote) { fr.commandPane(t, "%3", "rm -rf build") }, "changed"},
		{"another row picked", waitingSess("web", "%3", remoteT0), nil, func(fr *fakeRemote) { fr.permitPane(t, "%3") },
			func(_ *remoteHub, _ *fakeVoiceTmux, fr *fakeRemote) {
				fr.capture["%3"] = strings.NewReplacer(" ❯ 1. Yes", "   1. Yes", "   4. No", " ❯ 4. No").Replace(fr.capture["%3"])
			}, "changed"},
		{"the agent's prompt, another pane", working("web", "%3"), []string{"send-keys", "-t", "%6", "ls", "Enter"}, nil,
			func(_ *remoteHub, _ *fakeVoiceTmux, fr *fakeRemote) { fr.permitPane(t, "%3") }, "done"},
		{"the window now exists", idle(), []string{"new-window", "-k", "-t", "web:0"}, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) {
			ft.panes[1].wid = "@8"
		}, "changed"},
		{"the last session moved on", idle(), []string{"switch-client", "-c", "/dev/ttys001", "-l"}, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) {
			ft.clients[0] = "/dev/ttys001\t9001\tdeck\tweb"
		}, "changed"},
		{"a window was renamed", idle(), nil, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) { ft.panes[1].winName = "topic" }, "done"},
		{"another terminal under the name", idle(), []string{"detach-client", "-t", "/dev/ttys001"}, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) {
			ft.clients[0] = "/dev/ttys001\t9009\tapi-2\tweb"
		}, "changed"},
	} {
		hub, h, ft, fr := tmuxHub(t, c.sess)
		fr.idlePane(t, "%3", "Done.")
		if c.before != nil {
			c.before(fr)
		}
		args := c.args
		if args == nil {
			args = []string{"send-keys", "-t", "web", "Enter"}
		}
		id, _ := proposeID(t, h, "tmux", args...)
		c.change(hub, ft, fr)
		_, r := runVoiceID(h, id)
		ran := len(ft.ran())
		if r.Result != c.want || (ran == 1) != (c.want == "done") {
			t.Errorf("%s: %+v, ran %d, want %q", c.name, r, ran, c.want)
		}
		if c.want != "done" {
			if _, r := runVoiceID(h, id); r.Result != "expired" {
				t.Errorf("%s: a second run %+v, want expired", c.name, r)
			}
		}
	}
}

// Commands with a scope flag that still act on, or read from, their target.
func TestVoiceTmuxScopedTargets(t *testing.T) {
	for _, args := range [][]string{
		{"set-hook", "-g", "-R", "-t", "web", "alert-bell"},
		{"set-hook", "-g", "-p", "-t", "web", "pane-died", "x"},
		{"set-option", "-s", "-t", "web", "status-left", "x"},
		{"set-option", "-s", "-t", "web", "escape-time", "1"},
		{"show-options", "-s", "-t", "web", "status-left"},
		{"show-options", "-g", "-p", "-t", "web", "@p"},
		{"set-option", "-g", "-p", "-t", "web", "@p", "x"},
		{"set-option", "-gF", "-t", "web", "@p", "x"},
		{"set-option", "-gU", "-t", "web", "@p"},
		{"set-environment", "-gF", "-t", "web", "A", "x"},
	} {
		_, h, ft, _ := tmuxHub(t)
		id, lines := proposeID(t, h, "tmux", args...)
		if !strings.HasPrefix(lines[0], "TARGET web (web),") {
			t.Errorf("%q: lines %q", args, lines)
		}
		if _, r := runVoiceID(h, id); r.Result != "done" || len(ft.ran()) != 1 {
			t.Errorf("%q: %+v ran %q", args, r, ft.ran())
		}
	}
}

// A target read out may not be all that changes. tmux keeps some options for
// the whole server, whatever flags they are set with, and takes the beginning
// of a name for the name.
func TestVoiceTmuxWideWarning(t *testing.T) {
	const (
		wide  = "This can change it for every session, not only web."
		every = "This changes it for every session."
		runs  = "The commands in this may act on more than was read out."
	)
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"set-option", "-s", "-t", "web", "escape-time", "9"}, []string{wide}},
		{[]string{"set-option", "-s", "-t", "web", "@x", "5"}, []string{wide}},
		{[]string{"set", "-sp", "-t", "web", "@x", "5"}, []string{wide}},
		{[]string{"set-option", "-gp", "-t", "web", "history-limit", "77"}, []string{wide}},
		{[]string{"set-option", "-gsF", "-t", "web", "@x", "5"}, []string{wide}},
		{[]string{"set-hook", "-gR", "-t", "web", "alert-bell"}, []string{wide, runs}},
		{[]string{"set-environment", "-gF", "-t", "web", "A", "x"}, []string{wide}},
		{[]string{"set-option", "-t", "web", "escape-time", "9"}, []string{wide}},
		{[]string{"set-option", "-p", "-t", "web", "escape-time", "9"}, []string{wide}},
		{[]string{"set-option", "-w", "-t", "web", "escape-time", "9"}, []string{wide}},
		{[]string{"set-option", "-u", "-t", "web", "escape-time"}, []string{wide}},
		{[]string{"set-option", "-a", "-t", "web", "user-keys[3]", "x"}, []string{wide}},
		{[]string{"set-option", "-t", "web", "escape-t", "9"}, []string{wide}},
		{[]string{"set-option", "-t", "web", "--", "buffer-l", "9"}, []string{wide}},
		{[]string{"set-option", "-t", "web", "command-al[9]", "x=y"}, []string{wide}},
		{[]string{"set-option", "-t", "web", "#{l:escape-time}", "9"}, []string{wide}},
		{[]string{"set-window-option", "-t", "web:0", "escape-time", "9"}, []string{wide}},
		{[]string{"set-window-option", "-t", "web:0", "escape-t", "9"}, []string{wide}},
		{[]string{"set-window-option", "-t", "web:0", "mode-keys", "vi"}, nil},
		{[]string{"set-option", "-t", "web", "status", "off"}, nil},
		{[]string{"set-option", "-t", "web", "prefix", "C-a"}, nil}, // not short for prefix-timeout
		{[]string{"set-option", "-t", "web", "prefix-", "9"}, []string{wide}},
		{[]string{"set-option", "-t", "web", "@mine", "5"}, nil},
		{[]string{"set-option", "-p", "-t", "web", "@x", "5"}, nil},
		{[]string{"show-options", "-t", "web", "escape-time"}, nil},
		{[]string{"show-options", "-gp", "-t", "web", "@x"}, nil},
		{[]string{"show-options", "-s", "-t", "web", "@x"}, nil},
		{[]string{"show-options", "-g", "mouse"}, nil},
		// Without a target.
		{[]string{"set-option", "-g", "mouse", "on"}, []string{every}},
		{[]string{"set-window-option", "-g", "mode-keys", "vi"}, []string{every}},
		{[]string{"set-environment", "-g", "A", "1"}, []string{every}},
		{[]string{"set-hook", "-g", "alert-bell", "x"}, []string{every, runs}},
	} {
		_, h, _, _ := tmuxHub(t)
		_, lines := proposeID(t, h, "tmux", c.args...)
		if got := voiceWarns(lines); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: warnings %q, want %q", c.args, got, c.want)
		}
	}
}

// Commands that run other commands, which nobody has checked.
func TestVoiceTmuxRunsOthersWarning(t *testing.T) {
	const runs = "The commands in this may act on more than was read out."
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"source-file", "/tmp/x.conf"}, []string{"This runs the commands in a file, which was not read back. They may act on anything."}},
		{[]string{"run-shell", "tmux kill-server"}, []string{runs}},
		{[]string{"if-shell", "true", "kill-server"}, []string{runs}},
		{[]string{"bind-key", "x", "kill-server"}, []string{runs}},
		{[]string{"set-hook", "-t", "web", "alert-bell", "kill-server"}, []string{runs}},
		{[]string{"set-hook", "-u", "-t", "web", "alert-bell"}, nil},
		{[]string{"display-message", "hello"}, nil},
	} {
		_, h, _, _ := tmuxHub(t)
		_, lines := proposeID(t, h, "tmux", c.args...)
		if got := voiceWarns(lines); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: warnings %q, want %q", c.args, got, c.want)
		}
	}
}

const unknownDialogWarning = "Teach auto mode about your environment? ❯ 1. Yes 2. Not now 3. Don't show again enter to confirm · esc to cancel"

// A screen that is neither a dialog the parser knows nor claude's prompt.
func TestVoiceTmuxUnknownScreen(t *testing.T) {
	const (
		idleS = "Idle"
		keys  = "web shows something other than an empty prompt, and keys may go to it: "
		vim   = "The prompt of web is in vim's normal mode, so typed text would run as vim commands."
	)
	dialog := readFixture(t, "dialog_unknown_automode.txt")
	oldPrompt := strings.Replace(dialog, "  ⏵⏵ auto mode on", "❯ an old prompt\n  ⏵⏵ auto mode on", 1)
	rule := strings.Repeat("─", 40)
	send := []string{"send-keys", "-t", "web", "Yes please", "Enter"}
	for _, c := range []struct {
		name, screen, state string
		args                []string
		want                string // the only warning, or its beginning when it ends in "..."
	}{
		{"dialog", dialog, idleS, send, keys + "..."},
		{"dialog under an old prompt", oldPrompt, idleS, send, keys + "..."},
		{"dialog, pasted into", dialog, idleS, []string{"paste-buffer", "-t", "web"}, keys + "..."},
		{"dialog in a session still starting", dialog, "Starting", send, keys + "..."},
		{"dialog, nothing typed", dialog, idleS, []string{"kill-session", "-t", "web"}, "web shows something other than an empty prompt: ..."},
		{"dialog, typed into another pane", dialog, idleS, []string{"send-keys", "-t", "%6", "ls"}, ""},
		{"dialog, its state still working", dialog, "Thinking", send, keys + "..."},
		{"working", "* Thinking (3s · esc to interrupt)\n", "Thinking", send, ""},
		{"blank", "", idleS, send, "web shows something other than an empty prompt, and keys may go to it."},
		{"part of a draft", readFixture(t, "prompt_tall_mid.txt"), idleS, send, keys + "..."},
		{"part of a draft, session ended", readFixture(t, "prompt_tall_mid.txt"), idleS, []string{"kill-session", "-t", "web"}, "web shows something other than an empty prompt: ..."},
		{"whole draft", readFixture(t, "prompt_trydraft.txt"), idleS, send, `The prompt of web already holds unsent text: Try "something`},
		{"vim", normalFooterScreen(""), idleS, send, vim},
		{"vim, working", normalFooterScreen(""), "Thinking", send, vim},
		{"vim, nothing typed", normalFooterScreen(""), idleS, []string{"kill-window", "-t", "web:0"}, ""},
		{"empty", "out\n" + rule + "\n❯ \n" + rule + "\n  -- INSERT --\n", idleS, send, ""},
	} {
		sess := idleSess("web", "%3", remoteT0)
		sess.State, sess.HeadPane = c.state, "" // a head has a warning of its own
		_, h, _, fr := tmuxHub(t, sess)
		fr.captureE["%3"], fr.capture["%3"] = c.screen, stripLines(c.screen)
		_, lines := proposeID(t, h, "tmux", c.args...)
		got := voiceWarns(lines)
		begins, cut := strings.CutSuffix(c.want, "...")
		switch {
		case c.want == "" && len(got) == 0:
		case len(got) == 1 && (got[0] == c.want || cut && strings.HasPrefix(got[0], begins) && len(got[0]) > len(begins)):
		default:
			t.Errorf("%s: warnings %q, want %q", c.name, got, c.want)
		}
		if strings.HasPrefix(c.name, "dialog") && len(got) == 1 && !strings.HasSuffix(got[0], unknownDialogWarning) {
			t.Errorf("%s: the dialog is not quoted: %q", c.name, got[0])
		}
		if strings.Contains(strings.Join(got, ""), "──") {
			t.Errorf("%s: rules are read out: %q", c.name, got)
		}
	}
}

func TestVoiceTmuxUnknownScreenChanged(t *testing.T) {
	dialog := readFixture(t, "dialog_unknown_automode.txt")
	for _, c := range []struct {
		name, state, from, to string
		want                  string
	}{
		{"the same dialog", "Idle", dialog, dialog, "done"},
		{"another row picked", "Idle", dialog, strings.NewReplacer("❯ 1.", "  1.", "  2. Not", "❯ 2. Not").Replace(dialog), "changed"},
		{"it came up", "Idle", idleScreen("") + "  -- INSERT --\n", dialog, "changed"},
		{"it went", "Idle", dialog, idleScreen("") + "  -- INSERT --\n", "changed"},
		{"vim's normal mode was entered", "Idle", idleScreen("") + "  -- INSERT --\n", idleScreen(""), "changed"},
		{"a spinner while it works", "Thinking", "* Thinking (3s · esc to interrupt)\n", "+ Thinking (4s · esc to interrupt)\n", "done"},
		{"it came up while working", "Thinking", idleScreen("") + "  -- INSERT --\n", dialog, "changed"},
	} {
		sess := idleSess("web", "%3", remoteT0)
		sess.State = c.state
		_, h, ft, fr := tmuxHub(t, sess)
		fr.capture["%3"], fr.captureE["%3"] = c.from, c.from
		id, _ := proposeID(t, h, "tmux", "send-keys", "-t", "web", "Enter")
		fr.capture["%3"], fr.captureE["%3"] = c.to, c.to
		if _, r := runVoiceID(h, id); r.Result != c.want || (len(ft.ran()) == 1) != (c.want == "done") {
			t.Errorf("%s: %+v, ran %q, want %q", c.name, r, ft.ran(), c.want)
		}
	}
}

// Keys to a pane that takes them another way than he would think.
func TestVoiceTmuxTypingWarnings(t *testing.T) {
	const (
		ondeck    = "This types into ondeck itself."
		conductor = "This types into the voice conductor's own prompt, where it would count as something you typed."
	)
	copying := func(name, program string) string {
		return name + " is in tmux's copy mode, so the keys go to that, not to " + program + "."
	}
	voice := swSession{Name: "voice", ClaudePane: "%4", State: "Idle", VoiceConductor: true}
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"send-keys", "-t", "deck", "q"}, []string{ondeck}},
		{[]string{"paste-buffer", "-t", "deck"}, []string{ondeck}},
		{[]string{"send-prefix", "-t", "deck"}, []string{ondeck}},
		{[]string{"pipe-pane", "-I", "-t", "deck", "echo q"}, []string{ondeck}},
		{[]string{"pipe-pane", "-t", "deck", "cat"}, nil},
		{[]string{"send-keys", "-K", "-c", "/dev/ttys0011", "q"}, []string{ondeck}},
		{[]string{"send-keys", "-K", "-c", "/dev/ttys001", "q"}, nil},
		{[]string{"select-pane", "-t", "deck"}, nil},
		{[]string{"send-keys", "-t", "voice", "yes", "Enter"}, []string{conductor}},
		{[]string{"paste-buffer", "-t", "%4"}, []string{conductor}},
		{[]string{"send-keys", "-t", "%8", "ls"}, nil}, // its shell
		{[]string{"send-keys", "-t", "web", "y"}, []string{copying("web", "claude")}},
		{[]string{"send-keys", "-t", "%6", "y"}, []string{copying("web", "fish")}},
		{[]string{"send-keys", "-X", "-t", "web", "cancel"}, nil}, // meant for copy mode
		{[]string{"paste-buffer", "-t", "web"}, nil},              // goes past it
		{[]string{"select-pane", "-t", "web"}, nil},
	} {
		_, h, ft, fr := tmuxHub(t, idleSess("web", "%3", remoteT0), voice)
		ft.panes = append(ft.panes, voiceTarget{session: "voice", sid: "$4", wid: "@4", winIndex: "0", winName: "main", pane: "%8", pid: "800", program: "fish"})
		ft.modes = map[string]string{"%3": "1", "%6": "1"}
		fr.idlePane(t, "%3", "Done.")
		fr.idlePane(t, "%4", "")
		_, lines := proposeID(t, h, "tmux", c.args...)
		if got := voiceWarns(lines); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: warnings %q, want %q", c.args, got, c.want)
		}
	}

	// Copy mode entered after the read-back matters to keys, and to them only.
	for _, c := range []struct {
		want string
		args []string
	}{{"changed", []string{"send-keys", "-t", "%6", "y"}}, {"done", []string{"select-pane", "-t", "%6"}}} {
		_, h, ft, _ := tmuxHub(t)
		id, _ := proposeID(t, h, "tmux", c.args...)
		ft.modes = map[string]string{"%6": "1"}
		if _, r := runVoiceID(h, id); r.Result != c.want {
			t.Errorf("%q, then copy mode: %+v, want %q", c.args, r, c.want)
		}
	}
}

func voiceWarns(lines []string) []string {
	var out []string
	for _, l := range lines {
		if s, ok := strings.CutPrefix(l, "WARN "); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestVoiceTmuxWarnings(t *testing.T) {
	voice := swSession{Name: "voice", ClaudePane: "%4", State: "Thinking", VoiceConductor: true}
	codex, conductor := wrapSess(), wrapSess()
	codex.Codex, conductor.VoiceConductor = true, true
	for _, c := range []struct {
		name string
		web  swSession
		pane func(*fakeRemote)
		args []string
		want []string
	}{
		{"idle, no head", idle("web", "%3"), nil, []string{"kill-session", "-t", "web"}, nil},
		{"idle, with a head", wrapSess(), nil, []string{"kill-session", "-t", "web"},
			[]string{"End session is the ordinary way to close this. kill-session skips its checks."}},
		{"codex, with a head", codex, nil, []string{"kill-session", "-t", "web"}, nil},
		{"the conductor, with a head", conductor, nil, []string{"kill-session", "-t", "web"},
			[]string{"web is the voice conductor: this can end this call."}},
		{"with a head, alerts only", wrapSess(), nil, []string{"kill-session", "-C", "-t", "web"}, nil},
		{"with a head, a pane", wrapSess(), nil, []string{"kill-pane", "-t", "web"}, nil},
		{"kill-server", working("web", "%3"), nil, []string{"kill-server"},
			[]string{"This ends every session, the lobby and this call. One of them is still working."}},
		{"all but one", working("web", "%3"), nil, []string{"kill-session", "-a", "-t", "api-2"},
			[]string{"This ends every session except api-2, with the lobby and this call. One of them is still working."}},
		{"all but the conductor", idleSess("web", "%3", remoteT0), nil, []string{"kill-session", "-a", "-t", "voice"},
			[]string{"This ends every session except voice, with the lobby."}},
		{"the conductor", idleSess("web", "%3", remoteT0), nil, []string{"kill-session", "-t", "voice"},
			[]string{"voice is the voice conductor: this can end this call."}},
		{"the lobby", idleSess("web", "%3", remoteT0), nil, []string{"kill-pane", "-t", "deck"},
			[]string{"deck is the lobby: this can end it, and voice with it."}},
		{"working", working("web", "%3"), nil, []string{"kill-session", "-t", "web"},
			[]string{"web is not finished (running Bash), and this ends it."}},
		{"working, restarted", working("web", "%3"), nil, []string{"respawn-pane", "-k", "-t", "web"},
			[]string{"web is not finished (running Bash), and this ends it."}},
		{"working, its shell pane", working("web", "%3"), nil, []string{"kill-pane", "-t", "%6"}, nil},
		{"working, its own window", working("web", "%3"), nil, []string{"kill-window", "-t", "web:0"},
			[]string{"web is not finished (running Bash), and this ends it."}},
		{"working, another window", working("web", "%3"), nil, []string{"kill-window", "-t", "@7"}, nil},
		{"working, all other windows", working("web", "%3"), nil, []string{"kill-window", "-a", "-t", "@7"},
			[]string{"This ends every window of web except the target.", "web is not finished (running Bash), and this ends it."}},
		{"working, all but its window", working("web", "%3"), nil, []string{"kill-window", "-a", "-t", "web:0"},
			[]string{"This ends every window of web except the target."}},
		{"working, a new window in place of its own", working("web", "%3"), nil, []string{"new-window", "-k", "-t", "web:00"},
			[]string{"web is not finished (running Bash), and this ends it."}},
		{"working, a new window beside its own", working("web", "%3"), nil, []string{"new-window", "-k", "-a", "-t", "web:0"},
			[]string{"web is not finished (running Bash), and this can end it."}},
		{"working, its own window selected", working("web", "%3"), nil, []string{"new-window", "-S", "-k", "-n", "x", "-t", "web:0"}, nil},
		{"working, a new window", working("web", "%3"), nil, []string{"new-window", "-k", "-t", "web"}, nil},
		{"working, its pane not known", working("web", ""), nil, []string{"kill-window", "-t", "web:0"},
			[]string{"web is not finished (running Bash), and this can end it."}},
		{"alerts only", working("web", "%3"), nil, []string{"kill-session", "-C", "-t", "web"}, nil},
		{"working, typed into", working("web", "%3"), nil, []string{"send-keys", "-t", "web", "y"}, nil},
		{"a permission prompt", waitingSess("web", "%3", remoteT0), func(f *fakeRemote) { f.commandPane(t, "%3", "gh pr merge 7") },
			[]string{"send-keys", "-t", "web", "1"},
			[]string{"web shows a permission prompt: Bash command gh pr merge 7 Create empty marker file Do you want to proceed?"}},
		{"unsent text", idleSess("web", "%3", remoteT0), func(f *fakeRemote) { f.captureE["%3"] = readFixture(t, "prompt_trydraft.txt") },
			[]string{"send-keys", "-t", "web", "Enter"}, []string{`The prompt of web already holds unsent text: Try "something`}},
	} {
		_, h, _, fr := tmuxHub(t, c.web, voice)
		fr.idlePane(t, "%3", "Done.")
		fr.idlePane(t, "%4", "")
		if c.pane != nil {
			c.pane(fr)
		}
		_, lines := proposeID(t, h, "tmux", c.args...)
		if got := voiceWarns(lines); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: warnings\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
}

func TestVoiceLook(t *testing.T) {
	for _, c := range []struct {
		args []string
		run  []string // nil: refused with want
		want string
	}{
		{[]string{"list-sessions"}, []string{"list-sessions"}, ""},
		{[]string{"list-windows", "-a"}, []string{"list-windows", "-a"}, ""},
		{[]string{"list-windows", "-t", "web"}, []string{"list-windows", "-t", "$3"}, ""},
		{[]string{"list-panes", "-s", "-t", "web"}, []string{"list-panes", "-s", "-t", "$3:@3"}, ""},
		{[]string{"list-clients"}, []string{"list-clients"}, ""},
		{[]string{"list-clients", "-t", "web"}, []string{"list-clients", "-t", "$3"}, ""},
		{[]string{"has-session", "-t", "web"}, []string{"has-session", "-t", "$3"}, ""},
		{[]string{"show-options", "-g", "-v", "mouse"}, []string{"show-options", "-g", "-v", "mouse"}, ""},
		{[]string{"show-options", "-t", "web", "@claudemux_state"}, []string{"show-options", "-t", "$3:@3.%3", "@claudemux_state"}, ""},
		{[]string{"show-options", "-s", "-t", "web", "status-left"}, []string{"show-options", "-s", "-t", "$3:@3.%3", "status-left"}, ""},
		{[]string{"show-options", "-s", "-v", "escape-time"}, []string{"show-options", "-s", "-v", "escape-time"}, ""},
		{[]string{"show-options", "-g", "update-environment[2]"}, []string{"show-options", "-g", "update-environment[2]"}, ""},
		{[]string{"capture-pane", "-p", "-J", "-S", "-50", "-E", "-", "-t", "web"}, []string{"capture-pane", "-p", "-J", "-S", "-50", "-E", "-", "-t", "$3:@3.%3"}, ""},

		{nil, nil, "bad request"},
		{[]string{"list-sessions", "-F", "#(touch x)"}, nil, "needs_yes"},
		{[]string{"list-sessions", "-f", "#(touch x)"}, nil, "needs_yes"},
		{[]string{"list-sessions", "-t", "web"}, nil, "needs_yes"},
		{[]string{"list-windows", "-aF", "x"}, nil, "needs_yes"},
		{[]string{"list-panes", "-as"}, nil, "needs_yes"},
		{[]string{"list-panes", "x"}, nil, "needs_yes"},
		{[]string{"list-panes", "--", "x"}, nil, "needs_yes"},
		{[]string{"ls"}, nil, "needs_yes"},
		{[]string{"list-keys"}, nil, "needs_yes"},
		{[]string{"display-message", "-p", "#(touch x)"}, nil, "needs_yes"},
		{[]string{"show-options", "-g", "mouse", "status"}, nil, "needs_yes"},
		{[]string{"show-options", "-g", "mouse", "-F"}, nil, "needs_yes"},
		{[]string{"show-options", "-H"}, nil, "needs_yes"},
		{[]string{"show-options", "-g", "#(touch x)"}, nil, "needs_yes"},
		{[]string{"show-options", "-g", "#{l:mouse}"}, nil, "needs_yes"},
		{[]string{"show-options", "-g", "mouse\n#(x)"}, nil, "needs_yes"},
		{[]string{"show-options", "-g", ""}, nil, "needs_yes"},
		{[]string{"capture-pane", "-p", "-t", "web", "-S", "#(touch x)"}, nil, "bad request"},
		{[]string{"capture-pane", "-t", "web"}, nil, "needs_yes"}, // it would fill a buffer
		{[]string{"capture-pane", "-p", "-b", "x", "-t", "web"}, nil, "needs_yes"},
		{[]string{"kill-server"}, nil, "needs_yes"},
		{[]string{"-L", "x"}, nil, "needs_yes"},
		{[]string{"show-options", "status-left"}, nil, "no_target"},
		{[]string{"show-options", "-s", "status-left"}, nil, "no_target"},
		{[]string{"show-options", "-g", "-p", "@p"}, nil, "no_target"},
		{[]string{"show-options", "-g", "-t", "web", "mouse"}, nil, "bad request"},
		{[]string{"list-sessions", ";", "kill-server"}, nil, "several"},
		{[]string{"show-options", "-g", "mouse;", "kill-server"}, nil, "several"},
		{[]string{"capture-pane", "-p"}, nil, "no_target"},
		{[]string{"has-session"}, nil, "no_target"},
		{[]string{"capture-pane", "-p", "-t"}, nil, "bad request"},
		{[]string{"has-session", "-t", "web", "-t", "voice"}, nil, "bad request"},
		{[]string{"has-session", "-t", "api"}, nil, "gone"},
	} {
		_, h, ft, _ := tmuxHub(t)
		ft.out = voiceTmuxOut{Out: "one\x1b[31m\ntwo\n\n"}
		rec := postVoice(h, "look", map[string]any{"args": c.args})
		if c.run == nil {
			if got := voiceResultOf(rec.Code, rec.Body.Bytes()); rec.Code == 200 || got != c.want || len(ft.ran()) != 0 {
				t.Errorf("%q: %d %q ran %q, want %q", c.args, rec.Code, got, ft.ran(), c.want)
			}
			continue
		}
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"output":"one[31m\ntwo"`) {
			t.Errorf("%q: %d %s", c.args, rec.Code, rec.Body)
		}
		if got := ft.ran(); len(got) != 1 || !reflect.DeepEqual(got[0], c.run) {
			t.Errorf("%q ran %q, want %q", c.args, got, c.run)
		}
	}
}

func TestVoiceTmuxOutcomes(t *testing.T) {
	for _, c := range []struct {
		name string
		out  voiceTmuxOut
		err  error
		want voiceRunResult
	}{
		{"quiet", voiceTmuxOut{}, nil, voiceRunResult{Result: "done"}},
		{"failed", voiceTmuxOut{Out: "partly\n", Err: "no space\x1b for\nnew pane\n", Exit: 1}, nil,
			voiceRunResult{Result: "failed", Note: "exit status 1: no space for new pane", Output: "partly"}},
		{"timed out", voiceTmuxOut{Out: "so far"}, context.DeadlineExceeded, voiceRunResult{Result: "started", Output: "so far"}},
		{"not run", voiceTmuxOut{}, exec.ErrNotFound, voiceRunResult{Result: "failed", Note: exec.ErrNotFound.Error()}},
		{"warned", voiceTmuxOut{Out: "out", Err: "aside"}, nil, voiceRunResult{Result: "done", Output: "out\naside"}},
	} {
		_, h, ft, _ := tmuxHub(t)
		ft.out, ft.err = c.out, c.err
		id, _ := proposeID(t, h, "tmux", "run-shell", "x")
		if code, r := runVoiceID(h, id); code != 200 || r != c.want {
			t.Errorf("%s: %d %+v, want %+v", c.name, code, r, c.want)
		}
	}
}

func TestVoiceTmuxOutput(t *testing.T) {
	got := voiceTmuxText(strings.Repeat("é", 5000), "", false)
	if n := len([]rune(got)); n != voiceOutputMax || !strings.HasSuffix(got, "\n(output cut)") {
		t.Errorf("%d characters, ending %q", n, got[len(got)-20:])
	}
	if got := voiceTmuxText("a", "", true); got != "a\n(output cut)" {
		t.Errorf("cut while reading: %q", got)
	}
	if got := voiceTmuxText("a\r\nb\x07\u009b1m\tc  \n\n\n", "", false); got != "a\nb1m c" {
		t.Errorf("cleaned: %q", got)
	}
}

func TestVoiceShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"":            "''",
		"plain-1.2/x": "plain-1.2/x",
		"a b":         "'a b'",
		"$HOME":       "'$HOME'",
		"it's":        `'it'\''s'`,
		"é":           "'é'",
		"a\nWARN b":   `$'a\nWARN b'`,
		"\x1b[A\\'":   `$'\x1b[A\\\''`,
		"\x01a":       `$'\x01'$'a'`,
		"a\u202eb":    `$'a\u202e'$'b'`,
		"\xff":        `$'\xff'`,
	} {
		if got := voiceShellQuote(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// The whole path against a tmux server of its own.
func TestVoiceTmuxReal(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	sock := fmt.Sprintf("ondeck-voice-%d", time.Now().UnixNano())
	real := voiceTmuxOn("-L", sock, "-f", "/dev/null")
	tm := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := real(ctx, args...)
		if err != nil || out.Exit != 0 {
			t.Fatalf("tmux %q: %+v %v", args, out, err)
		}
		return strings.TrimSpace(out.Out)
	}
	tm("new-session", "-d", "-s", "api-2", "sleep 600")
	path := tm("display-message", "-p", "#{socket_path}")
	t.Cleanup(func() {
		exec.Command("tmux", "-L", sock, "kill-server").Run()
		os.Remove(path) // tmux leaves it behind
	})
	// claude's own window is named after its version, which "2" begins.
	tm("new-session", "-d", "-s", "web", "-n", "2.1.357", "cat")
	tm("split-window", "-d", "-t", "=web:", "sleep 600")

	hub, h, _, _ := tmuxHub(t)
	hub.tmuxFn = real
	refused := func(want string, args ...string) {
		t.Helper()
		rec := postVoice(h, "propose", map[string]any{"kind": "tmux", "args": args})
		if got := voiceResultOf(rec.Code, rec.Body.Bytes()); rec.Code == 200 || got != want {
			t.Errorf("propose %q: %d %q, want %q", args, rec.Code, got, want)
		}
	}
	run := func(want voiceRunResult, args ...string) {
		t.Helper()
		id, lines := proposeID(t, h, "tmux", args...)
		if _, r := runVoiceID(h, id); r != want {
			t.Errorf("%q (%q): %+v, want %+v", args, lines, r, want)
		}
	}
	for _, target := range []string{"api", "=api", "api:", "api:0", "ap*", "web:7", "web:0.9", "web:nope", "web:2", "web:=2", "web:2.0", "web:2.1.357", "web:2.*", "web:0.x", "%99", "@99", "$99", "$1x", "", ":", "{last}", "="} {
		refused("gone", "send-keys", "-t", target, "x")
		refused("gone", "kill-session", "-t", target)
	}
	refused("bad request", "list")
	refused("bad request", "nope")

	// Names that look like an index or one of tmux's own words.
	tm("new-window", "-d", "-t", "=web:1", "-n", "9", "sleep 600")
	tm("new-window", "-d", "-t", "=web:3", "-n", "{lasting", "sleep 600")
	tm("new-window", "-d", "-t", "=web:4", "-n", "^hat", "sleep 600")
	for _, target := range []string{"web:9", "web:=9", "web:{last", "web:^h", "web:+4x"} {
		refused("gone", "kill-window", "-t", target)
	}
	run(voiceRunResult{Result: "done"}, "new-window", "-d", "-t", "web:9", "sleep 600")
	for _, w := range []string{"1", "3", "4", "9"} {
		run(voiceRunResult{Result: "done"}, "kill-window", "-t", "web:"+w)
	}
	run(voiceRunResult{Result: "done"}, "wait-for", "-S", "ondeck-test")

	reads := func(want string, args ...string) {
		t.Helper()
		id, lines := proposeID(t, h, "tmux", args...)
		if !strings.HasPrefix(lines[0], want) {
			t.Errorf("%q reads %q, want %q", args, lines[0], want)
		}
		if _, r := runVoiceID(h, id); r.Result != "done" {
			t.Errorf("%q: %+v", args, r)
		}
	}
	// tmux passes over these scope flags and changes its current session or
	// pane, so without a target they are not taken.
	refused("no_target", "set-option", "-s", "status-left", "x")
	refused("no_target", "set-option", "-g", "-p", "@p", "x")
	reads("TARGET web (web),", "set-option", "-s", "-t", "web", "status-left", "x")
	if got := tm("show-options", "-v", "-t", "=web:", "status-left"); got != "x" {
		t.Errorf("web's status-left is %q", got)
	}
	run(voiceRunResult{Result: "done"}, "set-option", "-s", "escape-time", "7")
	run(voiceRunResult{Result: "done"}, "set-option", "-s", "@mine", "7")
	if got := tm("show-options", "-sv", "escape-time") + tm("show-options", "-sv", "@mine"); got != "77" {
		t.Errorf("server options %q", got)
	}

	for _, args := range [][]string{{"set-option", "-t", "web", "escape-t", "8"}, {"set-window-option", "-t", "web:0", "escape-time", "8"}} {
		_, lines := proposeID(t, h, "tmux", args...)
		if got := voiceWarns(lines); len(got) != 1 || got[0] != "This can change it for every session, not only web." {
			t.Errorf("%q: warnings %q", args, got)
		}
	}
	tm("copy-mode", "-t", "=web:0.0")
	if _, lines := proposeID(t, h, "tmux", "send-keys", "-t", "web:0.0", "x"); len(voiceWarns(lines)) != 1 {
		t.Errorf("copy mode: %q", lines)
	}
	tm("copy-mode", "-q", "-t", "=web:0.0")

	// What is read out is the window that goes.
	tm("new-session", "-d", "-s", "win", "-n", "a", "sleep 600")
	tm("new-window", "-d", "-t", "=win:2", "-n", "b", "sleep 600")
	tm("new-window", "-d", "-t", "=win:5", "-n", "c", "sleep 600")
	windows := func(want string) {
		t.Helper()
		if got := strings.ReplaceAll(tm("list-windows", "-t", "=win:", "-F", "#{window_index}#{window_name}"), "\n", " "); got != want {
			t.Errorf("windows %q, want %q", got, want)
		}
	}
	reads("TARGET win (win), window 2 (b),", "new-window", "-d", "-k", "-n", "B", "-t", "win:02", "sleep 600")
	windows("0a 2B 5c")
	refused("bad request", "new-window", "-d", "-k", "-t", "win:+2", "sleep 600")
	reads("TARGET win (win), window 5 (c),", "new-window", "-d", "-k", "-n", "C", "-t", "win:$", "sleep 600")
	windows("0a 2B 5C")
	reads("TARGET win (win), window 2 (B),", "new-window", "-d", "-a", "-n", "after", "-t", "win:2", "sleep 600")
	windows("0a 2B 3after 5C")
	refused("gone", "move-window", "-d", "-a", "-s", "win:3", "-t", "win:7")
	reads("TARGET win (win), a new window at the next free index", "new-window", "-d", "-k", "-n", "free", "-t", "win", "sleep 600")
	windows("0a 1free 2B 3after 5C")
	reads("TARGET win (win), window free if it exists, else a new one", "new-window", "-S", "-k", "-n", "free", "-t", "win", "sleep 600")
	reads("TARGET win (win), window 0 (a),", "new-window", "-S", "-k", "-n", "x", "-t", "win:0", "sleep 600")
	windows("0a 1free 2B 3after 5C")
	// One window at two indexes: the one named, not the first.
	tm("link-window", "-d", "-s", "=win:1", "-t", "=win:8")
	reads("TARGET win (win), window 8 (free),", "unlink-window", "-t", "win:8")
	windows("0a 1free 2B 3after 5C")
	reads("TARGET win (win), window 0 (a),", "move-window", "-r", "-t", "win")
	windows("0a 1free 2B 3after 4C")
	run(voiceRunResult{Result: "done"}, "kill-session", "-t", "win")
	run(voiceRunResult{Result: "done"}, "set-buffer", "x")
	run(voiceRunResult{Result: "done"}, "load-buffer", "/dev/null")

	id, lines := proposeID(t, h, "tmux", "send", "-t", "web:0.0", "-l", "hello there")
	if pane := tm("display-message", "-p", "-t", "=web:0.0", "#{pane_id}"); lines[0] != "TARGET web (web), window 0 (2.1.357), pane "+pane+" running cat" ||
		lines[1] != "COMMAND tmux send-keys -t web:0.0 -l 'hello there'" {
		t.Errorf("lines %q", lines)
	}
	if _, r := runVoiceID(h, id); r.Result != "done" {
		t.Fatalf("send: %+v", r)
	}
	typed := false
	for deadline := time.Now().Add(5 * time.Second); !typed && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		rec := postVoice(h, "look", map[string]any{"args": []string{"capture-pane", "-p", "-t", "web:0.0"}})
		typed = strings.Contains(rec.Body.String(), "hello there")
	}
	if !typed {
		t.Error("the text did not reach the pane")
	}

	run(voiceRunResult{Result: "failed", Note: "exit status 3", Output: "hi\n'echo hi; exit 3' returned 3"}, "run-shell", "echo hi; exit 3")
	run(voiceRunResult{Result: "done", Output: "a;"}, "display-message", "-p", `a\;`)
	run(voiceRunResult{Result: "done"}, "new-window", "-d", "-t", "web:7", "sleep 600")
	run(voiceRunResult{Result: "done"}, "new-window", "-d", "-t", "web", "sleep 600")
	if got := tm("list-windows", "-t", "=web:", "-F", "#{window_index}"); got != "0\n1\n7" {
		t.Errorf("windows %q", got)
	}
	run(voiceRunResult{Result: "done"}, "swap-window", "-d", "-s", "web:1", "-t", "web:7")
	run(voiceRunResult{Result: "done"}, "kill-window", "-t", "web:7")
	run(voiceRunResult{Result: "done"}, "resize-pane", "-D", "-t", "web:0.0")

	// A session that ends and leaves a longer name behind is not swapped for it.
	tm("new-session", "-d", "-s", "api", "sleep 600")
	id, _ = proposeID(t, h, "tmux", "kill-session", "-t", "api")
	tm("kill-session", "-t", "=api")
	if _, r := runVoiceID(h, id); r.Result != "gone" {
		t.Errorf("run after api ended: %+v", r)
	}
	tm("has-session", "-t", "=api-2")
	// Nor is a new session under the same name.
	tm("new-session", "-d", "-s", "api", "sleep 600")
	id, _ = proposeID(t, h, "tmux", "kill-session", "-t", "api")
	tm("kill-session", "-t", "=api")
	tm("new-session", "-d", "-s", "api", "sleep 600")
	if _, r := runVoiceID(h, id); r.Result != "changed" {
		t.Errorf("run on a new api: %+v", r)
	}
	run(voiceRunResult{Result: "done"}, "kill-session", "-t", "api")
	if got := tm("list-sessions", "-F", "#{session_name}"); got != "api-2\nweb" {
		t.Errorf("sessions %q", got)
	}

	old := voiceTmuxTimeout
	voiceTmuxTimeout = 300 * time.Millisecond
	t.Cleanup(func() { voiceTmuxTimeout = old })
	run(voiceRunResult{Result: "started"}, "run-shell", "sleep 5")
}
