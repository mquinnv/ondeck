package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	// errTransferAccountDialog: the target is sitting on the account dialog,
	// so it is not usable however its published state reads.
	errTransferAccountDialog = errors.New("target shows the account dialog")
	// errTransferNotLive: the target never reached an accepted state in time.
	errTransferNotLive = errors.New("target did not become live")
)

const transferPollInterval = 500 * time.Millisecond

// waitTransferState polls the target session until its published state
// satisfies accept. It fails at once if any pane shows the account dialog,
// and with errTransferNotLive (naming the last state seen) at the timeout.
func waitTransferState(tmux tmuxRunner, name string, timeout time.Duration, now func() time.Time, sleep func(time.Duration), accept func(state string) bool) error {
	deadline := now().Add(timeout)
	target := "=" + name + ":"
	var last string
	for {
		out, err := tmux("show-options", "-t", target, "-qv", statePublishOption)
		if err == nil {
			last = strings.TrimSpace(out)
		}
		panes, err := tmux("list-panes", "-s", "-t", target, "-F", "#{pane_id}")
		if err == nil {
			for _, id := range strings.Fields(panes) {
				if cap, err := tmux("capture-pane", "-p", "-t", id); err == nil && quietDialogOn(cap) == quietAccountDialog {
					return fmt.Errorf("%w: %s", errTransferAccountDialog, name)
				}
			}
		}
		if last != "" && accept(last) {
			return nil
		}
		if !now().Before(deadline) {
			return fmt.Errorf("%w: %s (last state %q after %s)", errTransferNotLive, name, last, timeout)
		}
		sleep(transferPollInterval)
	}
}

// waitTransferLive accepts any published state except Starting, Error and
// Blocked:*.
func waitTransferLive(tmux tmuxRunner, name string, timeout time.Duration, now func() time.Time, sleep func(time.Duration)) error {
	return waitTransferState(tmux, name, timeout, now, sleep, func(s string) bool {
		return s != "Starting" && s != "Error" && !strings.HasPrefix(s, blockedPublishPrefix)
	})
}

// restampDependents repoints everything linked to oldName at newName: the
// live tmux links of sessions parented to or deferred on it
// (relinkDependents), and the sleep records in sleepDir of sleepers
// deferred on or parented to it. Both are stamped with newName's creation
// time, so a sleeper's watch sees its blocker moved, not closed.
func restampDependents(tmux tmuxRunner, sleepDir, oldName, newName string) error {
	out, err := tmux("display-message", "-p", "-t", "="+newName+":", "#{session_created}")
	if err != nil {
		return fmt.Errorf("read %s created: %w", newName, err)
	}
	created := strings.TrimSpace(out)
	c, err := strconv.ParseInt(created, 10, 64)
	if err != nil {
		return fmt.Errorf("read %s created: %q", newName, created)
	}
	var errs []error
	if err := relinkDependents(tmux, oldName, newName, created); err != nil {
		errs = append(errs, err)
	}
	if err := relinkSleepers(sleepDir, oldName, newName, c); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// relinkSleepers rewrites the sleep records in dir that defer on, or are
// parented to, oldName to point at newName with creation time created. The
// old blocker's seen flag does not carry over (as in
// relinkRestoredSleepRecords).
func relinkSleepers(dir, oldName, newName string, created int64) error {
	var errs []error
	for _, r := range readSleepRecords(dir) {
		if r.SessionName == oldName || r.SessionName == newName {
			continue
		}
		changed := false
		if r.DeferOn == oldName {
			r.DeferOn = newName
			r.DeferOnCreated = strconv.FormatInt(created, 10)
			r.DeferOnSeen = false
			changed = true
		}
		if r.Parent == oldName {
			r.Parent = newName
			r.ParentCreated = created
			changed = true
		}
		if !changed {
			continue
		}
		if err := writeSleepRecord(dir, r); err != nil {
			errs = append(errs, fmt.Errorf("relink sleeper %s: %w", r.SessionName, err))
		}
	}
	return errors.Join(errs...)
}

// relinkDependents repoints the live tmux links of sessions parented to, or
// deferred on, oldName at newName, whose #{session_created} is created.
func relinkDependents(tmux tmuxRunner, oldName, newName, created string) error {
	out, err := tmux("list-sessions", "-F", "#{session_name}\t#{"+parentOption+"}\t#{"+deferOnOption+"}")
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	var errs []error
	// Each link is written in one tmux invocation so no head observes a
	// mismatched pair. The old blocker's seen flag must not carry over.
	run := func(s string, args ...string) {
		if _, err := tmux(args...); err != nil {
			errs = append(errs, fmt.Errorf("relink %s: %w", s, err))
		}
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 3 || f[0] == "" {
			continue
		}
		t := "=" + f[0] + ":"
		if f[2] == oldName {
			run(f[0], "set-option", "-t", t, deferOnOption, newName, ";",
				"set-option", "-t", t, deferOnCreatedOption, created, ";",
				"set-option", "-u", "-t", t, deferOnSeenOption)
		}
		if f[1] == oldName {
			run(f[0], "set-option", "-t", t, parentOption, newName, ";",
				"set-option", "-t", t, parentCreatedOption, created)
		}
	}
	return errors.Join(errs...)
}
