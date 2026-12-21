package main

import (
	"errors"
	"fmt"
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

// relinkDependents repoints sessions parented to, or deferred on, oldName at
// newName. A defer link is stamped with the target's creation time, so the
// new session's is read and written alongside.
func relinkDependents(tmux tmuxRunner, oldName, newName string) error {
	out, err := tmux("list-sessions", "-F", "#{session_name}\t#{"+parentOption+"}\t#{"+deferOnOption+"}")
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	created, err := tmux("display-message", "-p", "-t", "="+newName+":", "#{session_created}")
	if err != nil {
		return fmt.Errorf("read %s created: %w", newName, err)
	}
	created = strings.TrimSpace(created)
	var errs []error
	set := func(s, opt, val string) {
		if _, err := tmux("set-option", "-t", "="+s+":", opt, val); err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", s, opt, err))
		}
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 3 || f[0] == "" {
			continue
		}
		if f[2] == oldName {
			set(f[0], deferOnOption, newName)
			set(f[0], deferOnCreatedOption, created)
		}
		if f[1] == oldName {
			set(f[0], parentOption, newName)
		}
	}
	return errors.Join(errs...)
}
