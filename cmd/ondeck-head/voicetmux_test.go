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
	clients []string // "name\tpid\tsession"
	runs    [][]string
	out     voiceTmuxOut
	err     error
}

// voiceTestUsage is list-commands' text, verbatim from tmux 3.8a.
var voiceTestUsage = map[string]string{
	"send-keys":       "[-FHKlMRX] [-c target-client] [-N repeat-count] [-t target-pane] [key ...]",
	"kill-session":    "[-aCg] [-f filter] [-t target-session]",
	"kill-server":     "",
	"kill-window":     "[-a] [-f filter] [-t target-window]",
	"kill-pane":       "[-a] [-f filter] [-t target-pane]",
	"respawn-pane":    "[-Ek] [-c start-directory] [-e environment] [-t target-pane] [shell-command [argument ...]]",
	"set-option":      "[-aFgopqsuUw] [-t target-pane] option [value]",
	"run-shell":       "[-bCE] [-c start-directory] [-d delay] [-t target-pane] [shell-command [argument ...]]",
	"display-message": "[-aCIjlNpv] [-c target-client] [-d delay] [-F format] [-t target-pane] [message]",
	"new-session":     "[-AdDEPX] [-c start-directory] [-e environment] [-F format] [-f flags] [-n window-name] [-s session-name] [-t target-session] [-x width] [-y height] [shell-command [argument ...]]",
	"new-window":      "[-abdEkPS] [-c start-directory] [-e environment] [-F format] [-n window-name] [-t target-window] [shell-command [argument ...]]",
	"move-window":     "[-abdkr] [-s src-window] [-t dst-window]",
	"swap-pane":       "[-dDUZ] [-s src-pane] [-t dst-pane]",
	"break-pane":      "[-abdPW] [-F format] [-n window-name] [-s src-pane] [-t dst-window] [-x width] [-y height] [-X x-position] [-Y y-position]",
	"switch-client":   "[-ElnprZ] [-c target-client] [-t target-session] [-T key-table] [-O order]",
	"detach-client":   "[-aP] [-E shell-command] [-s target-session] [-t target-client]",
	"resize-pane":     "[-MTZ] [-D lines] [-L columns] [-R columns] [-U lines] [-x width] [-y height] [-t target-pane]",
	"server-access":   "[-adglrw] [-t target-pane] [user|group]",
	"paste-buffer":    "[-dprS] [-s separator] [-b buffer-name] [-t target-pane]",
	"list-sessions":   "[-r] [-F format] [-f filter] [-O order]",
	"list-windows":    "[-ar] [-F format] [-f filter] [-O order][-t target-session]",
	"list-panes":      "[-asr] [-F format] [-f filter] [-O order][-t target-window]",
	"list-clients":    "[-F format] [-f filter] [-O order][-t target-session]",
	"has-session":     "[-t target-session]",
	"show-options":    "[-AgHpqsvw] [-F format] [-t target-pane] [option]",
	"capture-pane":    "[-aCeFHIJLMNpPqRT] [-b buffer-name] [-E end-line] [-S start-line] [-t target-pane]",
	"set-buffer":      "[-aw] [-b buffer-name] [-n new-buffer-name] [-t target-client] [data]",
}

var voiceTestAliases = map[string]string{"send": "send-keys", "kill-ses": "kill-session", "set": "set-option", "detach": "detach-client"}

func newFakeVoiceTmux() *fakeVoiceTmux {
	return &fakeVoiceTmux{panes: []voiceTarget{
		{session: "api-2", sid: "$2", wid: "@2", pane: "%2", pid: "200", program: "claude"},
		{session: "web", sid: "$3", wid: "@3", pane: "%3", pid: "300", program: "claude"},
		{session: "voice", sid: "$4", wid: "@4", pane: "%4", pid: "400", program: "claude"},
		{session: "deck", sid: "$5", wid: "@5", pane: "%5", pid: "500", program: "ondeck-head"},
		{session: "web", sid: "$3", wid: "@3", pane: "%6", pid: "600", program: "fish"},
	}, clients: []string{"/dev/ttys001\t9001\tweb", "/dev/ttys0011\t9002\tdeck"}}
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
			for _, t := range []string{"=" + p.session + ":", "=" + p.session + ":0", "=" + p.session + ":." + p.pane, p.sid + ":", p.wid, p.pane} {
				if t == args[2] {
					return voiceTmuxOut{Out: strings.Join([]string{p.sid, p.wid, p.pane, p.pid, p.program, p.session}, "\t") + "\n"}, nil
				}
			}
		}
		return missing, nil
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
			"TARGET web (web), pane %3 running claude", `COMMAND tmux send-keys -t web -l 'it'\''s; rm'`},
			[]string{"send-keys", "-t", "$3:@3.%3", "-l", "it's; rm"}},
		{[]string{"kill-ses", "-t", "=api-2"}, []string{
			"TARGET api-2 (api two), pane %2 running claude", "COMMAND tmux kill-session -t =api-2"},
			[]string{"kill-session", "-t", "$2"}},
		{[]string{"kill-pane", "-t", "%6"}, []string{
			"TARGET web (web), pane %6 running fish", "COMMAND tmux kill-pane -t %6"},
			[]string{"kill-pane", "-t", "$3:@3.%6"}},
		{[]string{"kill-window", "-t", "@2"}, []string{
			"TARGET api-2 (api two), pane %2 running claude", "COMMAND tmux kill-window -t @2"},
			[]string{"kill-window", "-t", "$2:@2"}},
		{[]string{"send-keys", "-t", "$3", "--", "-t", "x"}, []string{
			"TARGET web (web), pane %3 running claude", "COMMAND tmux send-keys -t '$3' -- -t x"},
			[]string{"send-keys", "-t", "$3:@3.%3", "--", "-t", "x"}},
		{[]string{"swap-pane", "-s", "web", "-t", "api-2:0"}, []string{
			"TARGET web (web), pane %3 running claude", "TARGET api-2 (api two), pane %2 running claude",
			"COMMAND tmux swap-pane -s web -t api-2:0"},
			[]string{"swap-pane", "-s", "$3:@3.%3", "-t", "$2:@2.%2"}},
		{[]string{"new-window", "-t", "web"}, []string{
			"TARGET web (web), pane %3 running claude", "COMMAND tmux new-window -t web"},
			[]string{"new-window", "-t", "$3:"}},
		{[]string{"new-window", "-t", "web:7"}, []string{
			"TARGET web (web), window 7, not there yet", "COMMAND tmux new-window -t web:7"},
			[]string{"new-window", "-t", "$3:7"}},
		{[]string{"switch-client", "-c", "/dev/ttys001", "-t", "api-2"}, []string{
			"TARGET terminal /dev/ttys001, on web", "TARGET api-2 (api two), pane %2 running claude",
			"COMMAND tmux switch-client -c /dev/ttys001 -t api-2"},
			[]string{"switch-client", "-c", "/dev/ttys001", "-t", "$2"}},
		{[]string{"detach", "-s", "web"}, []string{
			"TARGET web (web), pane %3 running claude", "COMMAND tmux detach-client -s web"},
			[]string{"detach-client", "-s", "$3"}},
		{[]string{"resize-pane", "-D", "-t", "web"}, []string{
			"TARGET web (web), pane %3 running claude", "COMMAND tmux resize-pane -D -t web"},
			[]string{"resize-pane", "-D", "-t", "$3:@3.%3"}},
		{[]string{"resize-pane", "-D", "5", "-t", "web"}, []string{
			"TARGET web (web), pane %3 running claude", "COMMAND tmux resize-pane -D 5 -t web"},
			[]string{"resize-pane", "-D", "5", "-t", "$3:@3.%3"}},
		{[]string{"set", "-g", "mouse", "on"}, []string{"COMMAND tmux set-option -g mouse on"}, []string{"set-option", "-g", "mouse", "on"}},
		{[]string{"set-option", "-s", "escape-time", "0"}, []string{"COMMAND tmux set-option -s escape-time 0"}, []string{"set-option", "-s", "escape-time", "0"}},
		{[]string{"run-shell", "echo a\necho $HOME"}, []string{`COMMAND tmux run-shell $'echo a\necho $HOME'`}, []string{"run-shell", "echo a\necho $HOME"}},
		{[]string{"display-message", `a\;`}, []string{`COMMAND tmux display-message 'a\;'`}, []string{"display-message", `a\;`}},
		{[]string{"new-session", "-d", "-s", "fresh"}, []string{"COMMAND tmux new-session -d -s fresh"}, []string{"new-session", "-d", "-s", "fresh"}},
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
			ft.panes[1].session, ft.panes[4].session = "web-2", "web-2"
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
		{"another terminal under the name", idle(), []string{"detach-client", "-t", "/dev/ttys001"}, nil, func(_ *remoteHub, ft *fakeVoiceTmux, _ *fakeRemote) {
			ft.clients[0] = "/dev/ttys001\t9009\tweb"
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
	for _, c := range []struct {
		name string
		web  swSession
		pane func(*fakeRemote)
		args []string
		want []string
	}{
		{"idle", idleSess("web", "%3", remoteT0), nil, []string{"kill-session", "-t", "web"}, nil},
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
		{[]string{"capture-pane", "-t", "web"}, nil, "needs_yes"}, // it would fill a buffer
		{[]string{"capture-pane", "-p", "-b", "x", "-t", "web"}, nil, "needs_yes"},
		{[]string{"kill-server"}, nil, "needs_yes"},
		{[]string{"-L", "x"}, nil, "needs_yes"},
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
	tm("new-session", "-d", "-s", "web", "cat")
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
	for _, target := range []string{"api", "=api", "api:", "api:0", "ap*", "web:7", "web:0.9", "web:nope", "web:ca", "web:c*", "%99", "@99", "$99", "$1x", "", ":", "{last}", "="} {
		refused("gone", "send-keys", "-t", target, "x")
		refused("gone", "kill-session", "-t", target)
	}
	refused("bad request", "list")
	refused("bad request", "nope")

	id, lines := proposeID(t, h, "tmux", "send", "-t", "web:0.0", "-l", "hello there")
	if pane := tm("display-message", "-p", "-t", "=web:0.0", "#{pane_id}"); lines[0] != "TARGET web (web), pane "+pane+" running cat" ||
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
