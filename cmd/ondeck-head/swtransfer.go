package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The lobby's Transfer action (palette row, `t`): move the selected Claude session to another
// account or to Codex through `ondeck-head transfer` (transfer.go). The
// picker is one line on the status row — the choices are few and the
// session is already selected — and the transfer itself runs as a tea.Cmd in
// a child process, so a transfer that waits out its 30s liveness check never
// blocks the lobby.

// swTransferTimeout bounds the child: the target's liveness wait is 30s, and
// a rollback reopen can follow it.
const swTransferTimeout = 3 * time.Minute

const swTransferCodexRefusal = "Codex sessions can't be transferred yet"

// swTransferPicker is the picker's state; nil on the model means closed. name
// is "" in the head, where the session is the one on screen.
type swTransferPicker struct {
	name    string
	choices []string
	cursor  int
}

// swTransferMsg is one finished transfer: line is the success line
// ("transferred x → y (acct)"), err the failure. Both set is a partial
// success: the target is live, and what came after the move failed.
type swTransferMsg struct {
	name string
	line string
	err  error
}

// swTransferChoices is the target cycle for a session on account source:
// every configured account but its own, then Codex.
func swTransferChoices(cc ClaudeConfig, source string) []string {
	var choices []string
	for _, n := range cc.Names() {
		if n != source {
			choices = append(choices, n)
		}
	}
	return append(choices, codexChoice)
}

// swTransferArgs is the child's argv. client, "" for none, is the lobby's own
// client: it is not on the source, so the transfer has to be told to take it
// to the new session.
func swTransferArgs(name, account string, codex bool, client string) []string {
	args := []string{"transfer", name}
	if codex {
		args = append(args, "--codex")
	} else {
		args = append(args, "-a", account)
	}
	if client != "" {
		args = append(args, "--follow", client)
	}
	return args
}

// swTransferChild is the transfer's process, in a terminal session of its
// own: in the lobby's it would be hung up when the lobby's pane closes, and
// once the source is closed that leaves no agent at all. ctx still kills it.
func swTransferChild(ctx context.Context, exe string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}

// swTransferRun runs the transfer and returns its success line, with the
// error when it failed (see swTransferResult); a var so tests stub it. The
// child is this binary, so the lobby needs no launcher on its PATH and the
// transfer's own refusals (caller inside the source, maxed accounts) come
// back on its stderr.
var swTransferRun = func(name, account string, codex bool, client string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), swTransferTimeout)
	defer cancel()
	cmd := swTransferChild(ctx, exe, swTransferArgs(name, account, codex, client))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = swLaunchWaitDelay
	err = cmd.Run()
	if err != nil && ctx.Err() != nil {
		return "", errors.New("transfer timed out; check the fleet before retrying")
	}
	return swTransferResult(stdout.String(), stderr.String(), err)
}

// swTransferResult reads a finished `ondeck-head transfer`. Success: the
// last stdout line. Failure with a "transferred" line on stdout is a partial
// success: that line, and the first stderr line (the rest is detail such as
// the Codex prompt) as the error. Plain failure: the last stderr line.
func swTransferResult(stdout, stderr string, runErr error) (string, error) {
	if runErr == nil {
		return swLastLine(stdout), nil
	}
	line := ""
	for _, l := range strings.Split(stdout, "\n") {
		if s := strings.TrimSpace(l); strings.HasPrefix(s, "transferred ") {
			line = s
		}
	}
	if line != "" {
		first := ""
		for _, l := range strings.Split(stderr, "\n") {
			if first = strings.TrimSpace(l); first != "" {
				break
			}
		}
		first = strings.TrimPrefix(first, "ondeck transfer: ")
		if first == "" {
			first = runErr.Error()
		}
		return line, errors.New(first)
	}
	if detail := swLastLine(stderr); detail != "" {
		return "", errors.New(detail)
	}
	return "", runErr
}

// swTransferCmd runs one transfer off the UI goroutine.
func swTransferCmd(name, account string, codex bool, client string) tea.Cmd {
	return func() tea.Msg {
		line, err := swTransferRun(name, account, codex, client)
		return swTransferMsg{name: name, line: line, err: err}
	}
}

// openTransferPicker runs the Transfer action (palRun): opens the picker on the selected session,
// or says why it can't.
func (m *swModel) openTransferPicker() {
	if m.sel >= len(m.snap.Sessions) {
		return
	}
	s := m.snap.Sessions[m.sel]
	if s.Sleeping {
		return
	}
	if s.Codex {
		m.undeferNote = swTransferCodexRefusal
		return
	}
	m.transfer = &swTransferPicker{name: s.Name, choices: swTransferChoices(m.claude, m.claude.SessionAccount(s.Account))}
}

// key applies one key to the picker, for the lobby and the head (headtransfer.go)
// alike. closed means the picker is done with; choice is what Enter picked, ""
// when it was cancelled.
func (p *swTransferPicker) key(k string) (choice string, closed bool) {
	n := len(p.choices)
	switch k {
	case "ctrl+c", "esc":
		return "", true
	case "tab", "j", "down":
		p.cursor = (p.cursor + 1) % n
	case "shift+tab", "k", "up":
		p.cursor = (p.cursor - 1 + n) % n
	case "enter":
		return p.choices[p.cursor], true
	}
	return "", false
}

// transferKey handles keys while the picker is open.
func (m swModel) transferKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	p := m.transfer
	choice, closed := p.key(msg.String())
	if closed {
		m.transfer = nil
	}
	if choice == "" {
		return m, nil
	}
	m.claimClient()
	m.createBusy, m.transferBusy = true, true
	m.createErr, m.createErrReopen = "", false
	if choice == codexChoice {
		return m, swTransferCmd(p.name, "", true, m.transferFollower())
	}
	return m, swTransferCmd(p.name, choice, false, m.transferFollower())
}

// transferFollower is the client a transfer started here takes along: the
// conductor's, while it is on the lobby. One elsewhere did not press the key.
func (m swModel) transferFollower() string {
	if c := m.cond.client; c != "" && m.snap.Lobby != "" && m.snap.Clients[c] == m.snap.Lobby {
		return c
	}
	return ""
}

// transferHolds reports whether the conductor's client is waiting for a
// running transfer, which will switch it itself. The client is the one step
// would drive, so one it would adopt and dispatch in the same tick counts
// too; the copy keeps step's own view of the change intact.
func (m swModel) transferHolds() bool {
	c := m.cond
	c.resolveClient(m.snap)
	return c.client != "" && slices.ContainsFunc(m.transfers, func(t inFlightTransfer) bool {
		return slices.Contains(t.Clients, c.client)
	})
}

// transfersStatus is the status line while transfers run.
func (m swModel) transfersStatus() string {
	parts := make([]string, len(m.transfers))
	for i, t := range m.transfers {
		parts[i] = "transferring " + t.Source + " → " + t.Target + "…"
	}
	return strings.Join(parts, " · ")
}

// swTransferLabel is how a target reads on screen.
func swTransferLabel(choice string) string {
	if choice == codexChoice {
		return "codex"
	}
	return choice
}

// line is the picker on one line: the session, when it is named, and the
// targets with the cursor's marked.
func (p swTransferPicker) line() string {
	s := "transfer "
	if p.name != "" {
		s += p.name + " "
	}
	s += "→"
	for i, c := range p.choices {
		label := swTransferLabel(c)
		if i == p.cursor {
			label = "[" + label + "]"
		}
		s += " " + label
	}
	return s + "  tab/j/k cycle · enter go · esc cancel"
}

// transferDone shows a finished transfer on the status row.
func (m swModel) transferDone(msg swTransferMsg) swModel {
	m.createBusy, m.transferBusy = false, false
	if msg.err != nil {
		// createErrReopen only means "createErr is a complete line, show it as is".
		m.createErr, m.createErrReopen = msg.err.Error(), true
		if msg.line != "" {
			// Partial success: the target is live; say so before the error.
			moved := strings.TrimPrefix(msg.line, "transferred ")
			if i := strings.LastIndex(moved, " ("); i > 0 {
				moved = moved[:i]
			}
			m.createErr = moved + " live; " + msg.err.Error()
		}
		return m
	}
	m.createErr, m.createErrReopen = "", false
	m.undeferNote = msg.line
	if msg.line == "" {
		m.undeferNote = "transferred " + msg.name
	}
	return m
}
