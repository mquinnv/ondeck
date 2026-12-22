package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Actions on one session. → on a session row opens that session's own
// action list in a dialog over the lobby (swPanelDialog): ← or esc returns
// to the main list with the query as it was. The dialog's list is filtered
// by typing like the main one. The session the client is on also gets the
// common ones at the top level ("Defer this session…", "Wrap up this
// session"), one query away without the →.
//
// Each action is a key the lobby or the head already has, and goes through
// the code path that key uses, to whoever owns the state:
//   - defer, blocker and sleep prompts live in the lobby: the palette opens
//     the prompt there (palOpenPrompt) with the session selected;
//   - wrap-up and end are the head's `x`, which the head must decide (it
//     knows whether claude is resting, a dialog is open, the gate has
//     opened): an end request on the session (endRequestOption), the one
//     the phone remote uses, with endVerbWrap for the first `x`;
//   - first in line is the priority mark the lobby's `p` writes, written
//     the same way (priorityArgs);
//   - the stay is the head's armed stay (stayarm.go);
//   - transfer opens the lobby's transfer picker (swtransfer.go) on the
//     session, which runs `ondeck-head transfer` in a child.

// The per-session action kinds. Each takes the session's name as its arg.
const (
	swActPriority switcherActionKind = iota + 100
	swActDefer
	swActDeferEdit
	swActSleep
	swActSleepEdit
	swActWake
	swActWrap
	swActEnd
	swActOpenPR
	swActCopyPR
	swActDeferToday
	swActDeferAt
	// swActTransfer opens the transfer target picker (swtransfer.go) on
	// the session: another account, or Codex.
	swActTransfer
)

// switcherEndValid reports whether "End session" would be taken: the head's
// final `x` from a ready gate with claude at rest, the same gate the phone's
// End button and the head itself apply (handleEnd, remoteEndAllowed).
func switcherEndValid(s swSession) bool {
	if s.HeadPane == "" || s.Closing != "ready" {
		return false
	}
	kind, ok := publishedStateKind(s.State)
	return ok && remoteEndAllowed(kind)
}

// switcherAct is an action on s, found by its label, words and keys.
func switcherAct(s swSession, kind switcherActionKind, keys, label string, words ...string) switcherAction {
	return switcherAction{kind: kind, label: label, arg: s.Name, keys: keys, match: append([]string{label}, words...)}
}

// sleepKeys are the keys Sleep answers to: `S` is its own row when there is
// a blocker to edit, and plain sleep when there is none.
func sleepKeys(s swSession) string {
	if s.Deferred {
		return "s"
	}
	return "sS"
}

// switcherWrapOffered reports whether "Wrap up" is offered: the session has
// a head to ask, and no teardown is under way. Whether it is taken (claude
// blocked on a dialog, still starting) is the head's call.
func switcherWrapOffered(s swSession) bool {
	return s.HeadPane != "" && s.Closing == ""
}

// switcherTransferOffered reports whether "Transfer…" is offered: the lobby
// runs it, and only an awake Claude session can move (a sleeper has no pane
// to close, and Codex sessions can't be transferred yet).
func switcherTransferOffered(c switcherCtx, s swSession) bool {
	return c.live && !s.Sleeping && !s.Codex
}

// switcherCtx is what the action lists read besides the session itself:
// whether a lobby is live to carry out the requests that need one, the armed
// stays, the sleepers and whether a clipboard is at hand. The lobby builds it
// from its own state (swModel.palCtx).
type switcherCtx struct {
	live      bool
	stayArmed map[string]bool
	sleepers  []string
	clipboard bool
}

// sessionActions is the → panel for s, in display order.
func (c switcherCtx) sessionActions(s swSession) []switcherAction {
	act := func(kind switcherActionKind, keys, label string, words ...string) switcherAction {
		return switcherAct(s, kind, keys, label, words...)
	}
	var out []switcherAction
	if s.Priority {
		out = append(out, act(swActPriority, "p", "Not first in line", "priority", "unpin"))
	} else {
		out = append(out, act(swActPriority, "p", "First in line", "priority", "pin"))
	}
	if c.live {
		if s.Deferred {
			out = append(out, act(swActDefer, "d", "Undefer…", "unblock"),
				act(swActDeferEdit, "D", "Edit blocker…", "reason", "defer"))
		} else {
			out = append(out, act(swActDefer, "d", "Defer…", "block", "later"))
		}
		out = append(out, act(swActDeferToday, "", "Defer until later today…", "time", "snooze"),
			act(swActDeferAt, "", "Defer until a date and time…", "schedule", "snooze"))
	}
	if s.HeadPane != "" {
		out = append(out, c.stayAction(s, "Stay for its next prompt"))
	}
	if c.live {
		out = append(out, act(swActSleep, sleepKeys(s), "Sleep…", "park"))
		if s.Deferred {
			out = append(out, act(swActSleepEdit, "S", "Sleep, edit blocker…", "park", "reason"))
		}
	}
	if switcherTransferOffered(c, s) {
		out = append(out, act(swActTransfer, "t", "Transfer to another account…", "move", "account", "codex"))
	}
	if switcherWrapOffered(s) {
		out = append(out, act(swActWrap, "x", "Wrap up (/done)", "done", "finish", "close"))
	}
	if switcherEndValid(s) {
		out = append(out, act(swActEnd, "x", "End session", "close", "quit", "exit"))
	}
	if prURL(s.PRRepo, s.PRNumber) != "" {
		out = append(out, act(swActOpenPR, "", "Open PR in browser", "pull request", "github"))
		if c.clipboard {
			out = append(out, act(swActCopyPR, "", "Copy PR link", "pull request", "url"))
		}
	}
	return out
}

// switcherWho is how the top-level per-session actions name their session:
// lead starts the priority labels, name sits inside the rest, and stay is the
// stay toggle's arm label.
type switcherWho struct{ lead, name, stay string }

// switcherThisSession names the session the popup's client is on.
var switcherThisSession = switcherWho{lead: "This session", name: "this session", stay: "Stay here for the next prompt"}

// switcherWhoNamed names a session by its name, as the lobby's palette does
// for the row the cursor was on ("Defer remix-3…").
func switcherWhoNamed(name string) switcherWho {
	return switcherWho{lead: name, name: name, stay: "Stay for " + name + "'s next prompt"}
}

// currentActions are the top-level actions on s: the common per-session
// ones, worded with who.
func (c switcherCtx) currentActions(s swSession, who switcherWho) []switcherAction {
	act := func(kind switcherActionKind, keys, label string, words ...string) switcherAction {
		return switcherAct(s, kind, keys, label, words...)
	}
	n := who.name
	var out []switcherAction
	if s.Priority {
		out = append(out, act(swActPriority, "p", who.lead+": not first in line", "not first", "unpin"))
	} else {
		out = append(out, act(swActPriority, "p", who.lead+": first in line", "first in line", "priority", "pin"))
	}
	if c.live {
		if s.Deferred {
			out = append(out, act(swActDefer, "d", "Undefer "+n+"…", "unblock"),
				act(swActDeferEdit, "D", "Edit "+n+"'s blocker…", "edit blocker", "reason"))
		} else {
			out = append(out, act(swActDefer, "d", "Defer "+n+"…", "block", "later"))
		}
		out = append(out, act(swActDeferToday, "", "Defer "+n+" until later today…", "until", "time", "snooze"),
			act(swActDeferAt, "", "Defer "+n+" until a date and time…", "until", "schedule", "snooze"))
	}
	if s.HeadPane != "" {
		out = append(out, c.stayAction(s, who.stay))
	}
	if c.live {
		out = append(out, act(swActSleep, sleepKeys(s), "Sleep "+n+"…", "park"))
		if s.Deferred {
			out = append(out, act(swActSleepEdit, "S", "Sleep "+n+", edit blocker…"))
		}
	}
	if switcherTransferOffered(c, s) {
		out = append(out, act(swActTransfer, "t", "Transfer "+n+" to another account…", "transfer", "move", "account", "codex"))
	}
	if switcherWrapOffered(s) {
		out = append(out, act(swActWrap, "x", "Wrap up "+n, "done", "wrap", "finish", "close"))
	}
	if switcherEndValid(s) {
		out = append(out, act(swActEnd, "x", "End "+n, "end", "close", "quit", "exit"))
	}
	return out
}

// wakeActions is one "Wake name…" per sleeper: a sleeper is no tmux session,
// so it has no row in the popup, but its wake prompt is one query away. The
// lobby's `s` on a sleeper is the wake prompt.
func (c switcherCtx) wakeActions() []switcherAction {
	if !c.live {
		return nil
	}
	var out []switcherAction
	for _, n := range c.sleepers {
		label := "Wake " + n + "…"
		out = append(out, switcherAction{kind: swActWake, label: label, arg: n, match: []string{label, "sleeping"}})
	}
	return out
}

// switcherEndRequest is the default endFn: the end request the phone remote
// writes (endRequestArgs), which the session's head reads on its next poll
// and decides. The popup closes at once; a refusal shows on the head's chip.
func switcherEndRequest(pane string, verb endVerb) error {
	args, ok := endRequestArgs(pane, verb, time.Now())
	if !ok {
		return fmt.Errorf("no status pane to ask")
	}
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	_, err := swTmux(ctx, args...)
	return switcherExecErr(err)
}

// switcherOpenURL is the default openFn: the platform's opener.
func switcherOpenURL(url string) error {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, opener, url).Run()
}

// switcherCopy is the default copyFn: pbcopy.
func switcherCopy(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pbcopy")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

// switcherHasClipboard reports whether Copy PR link can work here: pbcopy is
// on PATH (macOS). Elsewhere the action is left out rather than failing.
func switcherHasClipboard() bool {
	_, err := exec.LookPath("pbcopy")
	return err == nil
}

// switcherExecErr puts tmux's own explanation (its stderr, on one line) in
// front of a bare "exit status 1"; other errors pass through unchanged.
func switcherExecErr(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	msg := strings.Join(strings.Fields(string(ee.Stderr)), " ")
	if msg == "" {
		return err
	}
	return fmt.Errorf("%s (%w)", msg, err)
}
