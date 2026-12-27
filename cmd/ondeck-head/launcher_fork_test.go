package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const forkFailed = "respawn pane failed: fork failed: Device not configured"

// runWithFakeTmux runs script after sourcing the named functions out of the
// launcher, under its own shell options, with a tmux on PATH that logs each
// call and then runs fake. It returns the calls, one per line.
func runWithFakeTmux(t *testing.T, funcs []string, script, fake string) (calls []string, stdout, stderr string, code int) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "calls")
	body := "#!/bin/sh\necho \"$*\" >> '" + log + "'\nn=$(($(wc -l < '" + log + "')))\n" + fake + "\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "set -euo pipefail\n"
	for _, fn := range funcs {
		src += `eval "$(sed -n '/^` + fn + `()/,/^}/p' "$1")"` + "\n"
	}
	cmd := exec.Command("bash", "-c", src+script, "bash", launcherPath)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TMUX_FORK_DELAY=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	var exit *exec.ExitError
	if err := cmd.Run(); errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(log)
	if s := strings.TrimSuffix(string(data), "\n"); s != "" {
		calls = strings.Split(s, "\n")
	}
	return calls, out.String(), errb.String(), code
}

func tmuxFork(t *testing.T, fake string) (calls []string, stdout, stderr string, code int) {
	t.Helper()
	return runWithFakeTmux(t, []string{"tmux_fork"}, `tmux_fork split-window -P`, fake)
}

func TestTmuxForkRetriesForkFailure(t *testing.T) {
	calls, out, errs, code := tmuxFork(t,
		`if [ $n -le 2 ]; then echo partial; echo '`+forkFailed+`' >&2; exit 1; fi; echo %5`)
	if code != 0 || out != "%5\n" || errs != "" || len(calls) != 3 {
		t.Errorf("code %d, stdout %q, stderr %q, calls %q", code, out, errs, calls)
	}
}

func TestTmuxForkGivesUp(t *testing.T) {
	calls, out, errs, code := tmuxFork(t, `echo '`+forkFailed+`' >&2; exit 7`)
	if code != 7 || out != "" || errs != forkFailed+"\n" || len(calls) != 5 {
		t.Errorf("code %d, stdout %q, stderr %q, calls %q", code, out, errs, calls)
	}
}

func TestTmuxForkOtherErrorNotRetried(t *testing.T) {
	calls, _, errs, code := tmuxFork(t, `echo "can't find pane: %9" >&2; exit 1`)
	if code != 1 || errs != "can't find pane: %9\n" || len(calls) != 1 {
		t.Errorf("code %d, stderr %q, calls %q", code, errs, calls)
	}
}

// A call that worked can still have something to say.
func TestTmuxForkKeepsStderrOfSuccess(t *testing.T) {
	_, out, errs, code := tmuxFork(t, `echo careful >&2; exit 0`)
	if code != 0 || out != "" || errs != "careful\n" {
		t.Errorf("code %d, stdout %q, stderr %q", code, out, errs)
	}
}

func TestLauncherEndsOnlyItsHalfBuiltSession(t *testing.T) {
	for _, c := range []struct {
		id   string
		want []string
		code int
	}{
		{"$7", []string{"kill-session -t $7"}, 1},
		{"", nil, 0},
	} {
		calls, out, errs, code := runWithFakeTmux(t, []string{"end_half_built_session"},
			`HALF_BUILT_SESSION='`+c.id+`'; end_half_built_session`, `echo noise; echo noise >&2; exit 1`)
		if strings.Join(calls, "\n") != strings.Join(c.want, "\n") || out != "" || errs != "" || code != c.code {
			t.Errorf("id %q: calls %q, stdout %q, stderr %q, code %d", c.id, calls, out, errs, code)
		}
	}
}

// launchWithTmux runs `ondeck -d` for a fresh directory against a tmux that
// only logs and then runs fake; nothing reaches the real server.
func launchWithTmux(t *testing.T, fake string) (calls, stdout, stderr string, err error) {
	t.Helper()
	h := newHermeticLauncher(t, "#!/bin/sh\n"+
		`[ "$1 $2" = "account resolve" ] && printf 'work\t\tdefault\n'; exit 0`+"\n")
	bin := strings.TrimPrefix(h.env[0], "PATH=")
	for _, tool := range []string{"sleep", "wc"} {
		real, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(h.marks, "calls")
	body := "#!/bin/sh\necho \"$*\" >> '" + log + "'\n" + fake + "\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", launcherPath, "-d", t.TempDir())
	cmd.Env = append(h.env, "TMUX_FORK_DELAY=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	data, _ := os.ReadFile(log)
	return string(data), out.String(), errb.String(), err
}

const buildingTmux = `case "$1" in
has-session) exit 1 ;;
new-session) echo '$7' ;;
split-window | display-message) echo %1 ;;
esac`

func TestLauncherBuildKeepsTheSessionItFinished(t *testing.T) {
	calls, out, errs, err := launchWithTmux(t, buildingTmux)
	if err != nil || strings.Contains(calls, "kill-session") || out == "" || strings.Contains(out, "$7") {
		t.Errorf("err %v, stdout %q, stderr %q, calls:\n%s", err, out, errs, calls)
	}
}

// The lobby reports the last line of stderr, so it has to stay tmux's.
func TestLauncherBuildFailureEndsTheSession(t *testing.T) {
	for _, step := range []string{"split-window", "respawn-pane", "set-hook"} {
		calls, _, errs, err := launchWithTmux(t,
			`[ "$1" = `+step+` ] && { echo '`+forkFailed+`' >&2; exit 1; }`+"\n"+buildingTmux)
		if err == nil || strings.Count(calls, "kill-session -t $7\n") != 1 || !strings.HasSuffix(errs, forkFailed+"\n") {
			t.Errorf("%s: err %v, stderr %q, calls:\n%s", step, err, errs, calls)
		}
	}
}

// Every tmux call that starts a process has to go through tmux_fork.
func TestLauncherForkingCallsRetry(t *testing.T) {
	src, err := os.ReadFile(launcherPath)
	if err != nil {
		t.Fatal(err)
	}
	bare := regexp.MustCompile(`\btmux (new-session|split-window|respawn-pane)\b`)
	for i, line := range strings.Split(string(src), "\n") {
		if code := strings.TrimSpace(line); !strings.HasPrefix(code, "#") && bare.MatchString(code) {
			t.Errorf("%s:%d calls tmux directly; use tmux_fork: %s", launcherPath, i+1, code)
		}
	}
}
