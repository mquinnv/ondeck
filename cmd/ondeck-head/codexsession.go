package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// A cwd, a title and even the latest rollout can all belong to a sibling.
// Only trust the one rollout held open by this pane's Codex process.
var rolloutID = regexp.MustCompile("/rollout-[^/]*-([a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12})\\.jsonl$")

type codexRollout struct{ id, path string }

func openCodexRollout(files string) (codexRollout, error) {
	var result codexRollout
	for _, line := range strings.Split(files, "\n") {
		if !strings.HasPrefix(line, "n/") {
			continue
		}
		if m := rolloutID.FindStringSubmatch(line); m != nil {
			if result.path != "" && result.path != line[1:] {
				return codexRollout{}, errors.New("multiple Codex threads open")
			}
			result = codexRollout{id: m[1], path: line[1:]}
		}
	}
	if result.id == "" {
		return codexRollout{}, errors.New("no open Codex thread found")
	}
	return result, nil
}

func codexRolloutForPID(pid string) (codexRollout, error) {
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 {
		return codexRollout{}, errors.New("invalid Codex PID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-p", pid, "-Fn").Output()
	if err != nil {
		return codexRollout{}, fmt.Errorf("cannot identify Codex thread: %w", err)
	}
	return openCodexRollout(string(out))
}

// Use the cursor row, not a previous user message echoed above the box.
// Codex shows the empty composer's suggestion in faint text at column 2.
func codexBox(screen string, row int, expected string) bool {
	lines := strings.Split(screen, "\n")
	if row < 0 || row >= len(lines) {
		return false
	}
	// A draft can start with a blank line and the cursor at its start.
	if row+1 < len(lines) && strings.TrimSpace(ansi.Strip(lines[row+1])) != "" {
		return false
	}
	line := lines[row]
	plain := strings.TrimSpace(ansi.Strip(line))
	if expected != "" {
		return strings.TrimRight(ansi.Strip(line), " ") == "› "+expected
	}
	if plain == "›" {
		return true
	}
	before, _, dim := strings.Cut(line, "\x1b[2m")
	return dim && strings.TrimSpace(ansi.Strip(before)) == "›"
}

func checkCodexBox(run tmuxRunner, s swSession, expected string) (string, error) {
	pane := s.ClaudePane
	out, err := run("display-message", "-p", "-t", pane, "#{pane_id}\t#{session_name}\t#{session_created}\t#{pane_pid}\t#{cursor_y}\t#{cursor_x}\t#{pane_title}")
	f := strings.SplitN(out, "\t", 7)
	if err != nil || len(f) != 7 || f[0] != pane || f[1] != s.Name || f[2] != strconv.FormatInt(s.Created, 10) {
		return "", errors.New("Codex pane changed")
	}
	if parseCodexTitle(f[6]).state.Kind != StateIdle {
		return "", errors.New("wait for Codex to be ready")
	}
	row, e := strconv.Atoi(f[4])
	screen, err := run("capture-pane", "-ep", "-t", pane)
	if e != nil || err != nil || f[5] != strconv.Itoa(2+len(expected)) || !codexBox(screen, row, expected) {
		return "", errors.New("check the Codex input box")
	}
	return f[3], nil
}

const codexDonePrompt = "Use $done to wrap up this session."

func codexWrap(run tmuxRunner, s swSession, pause func(time.Duration)) error {
	pid, err := checkCodexBox(run, s, "")
	if err != nil {
		return err
	}
	if _, err = run("send-keys", "-t", s.ClaudePane, "-l", "--", codexDonePrompt); err != nil {
		return err
	}
	pause(codexSubmitDelay)
	if current, e := checkCodexBox(run, s, codexDonePrompt); e != nil || current != pid {
		return errors.New("check Codex, Enter withheld")
	}
	_, err = run("send-keys", "-t", s.ClaudePane, "Enter")
	return err
}

func sleepCodex(s swSession, reason string, link deferLink, ev deferEvent, wait bool) any {
	fail := func(err error) sleepFailedMsg { return sleepFailedMsg{name: s.Name, err: err} }
	pid, err := checkCodexBox(execTmux, s, "")
	if err != nil {
		return fail(err)
	}
	thread, err := codexRolloutForPID(pid)
	if err != nil {
		return fail(err)
	}
	out, err := sleepHeadTmux(s.ClaudePane)
	if err != nil {
		return fail(err)
	}
	hb, created, parent, ok := mergeSleepTmux(sessionRecord{SessionID: thread.id}, out)
	if !ok || hb.SessionName != s.Name || created != s.Created || !dirExists(hb.LaunchDir) {
		return fail(errors.New("cannot verify Codex session"))
	}
	s.ParentCreated = parent
	rec := sleepRecordFor(hb, s, thread.id, reason, link, ev, wait, sleepNowFn())
	rec.Codex = true
	if current, e := checkCodexBox(execTmux, s, ""); e != nil || current != pid {
		return fail(errors.New("Codex pane changed"))
	}
	return sleepCmd(rec, s.ClaudePane)()
}
