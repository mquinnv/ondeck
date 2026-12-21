package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// errLingeringHeartbeat means a heartbeat for the transferred session id
// survived the close. Relaunching with -r would trip the account guard (or
// put two live agents on one transcript), so the transfer stops here.
var errLingeringHeartbeat = errors.New("a heartbeat for the source session id still exists after closing it")

// transferTmux is the tmuxRunner transfer uses; tests substitute a fake.
// Output is trimmed.
var transferTmux tmuxRunner = func(args ...string) (string, error) {
	out, err := execTmux(args...)
	return strings.TrimSpace(out), err
}

// pidAlive reports whether pid exists (signal 0). EPERM still means alive.
var pidAlive = func(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// transferPidPoll is the interval between pid-liveness polls.
const transferPidPoll = 100 * time.Millisecond

// closeForTransfer ends the source session without ever typing into it:
// clients are switched away, the pane pids noted, the session killed by tmux,
// the pids waited on (up to waitPids), and the heartbeat archived. It then
// refuses (errLingeringHeartbeat) if any heartbeat still carries sessionID.
func closeForTransfer(tmux tmuxRunner, hbDir, closedDir, name, sessionID string, waitPids time.Duration, sleep func(time.Duration)) error {
	target := "=" + name + ":"
	if out, err := tmux("list-clients", "-t", target, "-F", "#{client_name}"); err == nil {
		for _, client := range strings.Fields(out) {
			for _, args := range rescueSwitches(client) {
				if _, err := tmux(args...); err == nil {
					break
				}
			}
		}
	}

	var pids []int
	if out, err := tmux("list-panes", "-s", "-t", target, "-F", "#{pane_pid}"); err == nil {
		for _, f := range strings.Fields(out) {
			if pid, err := strconv.Atoi(f); err == nil && pid > 0 {
				pids = append(pids, pid)
			}
		}
	}

	if _, err := tmux("kill-session", "-t", "="+name); err != nil {
		return fmt.Errorf("kill-session %s: %w", name, err)
	}

	for waited := time.Duration(0); waited < waitPids && anyPidAlive(pids); waited += transferPidPoll {
		sleep(transferPidPoll)
	}

	if err := closeSessionRecord(hbDir, closedDir, name, time.Now()); err != nil {
		return fmt.Errorf("archiving heartbeat for %s: %w", name, err)
	}
	for _, l := range readSessionRecords(hbDir) {
		if l.Rec.SessionID == sessionID {
			return fmt.Errorf("%w (%s)", errLingeringHeartbeat, l.Rec.SessionName)
		}
	}
	return nil
}

func anyPidAlive(pids []int) bool {
	for _, p := range pids {
		if pidAlive(p) {
			return true
		}
	}
	return false
}
