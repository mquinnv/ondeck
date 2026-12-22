package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The lobby's transfer key (`t`): move the selected Claude session to another
// account or to Codex through `ondeck-head transfer` (transfer.go). The
// picker is one line on the status row — the choices are few and the
// session is already selected — and the transfer itself runs as a tea.Cmd in
// a child process, so a transfer that waits out its 30s liveness check never
// blocks the lobby.

// swTransferTimeout bounds the child: the target's liveness wait is 30s, and
// a rollback reopen can follow it.
const swTransferTimeout = 3 * time.Minute

const swTransferCodexRefusal = "Codex sessions can't be transferred yet"

// swTransferPicker is the picker's state; nil on the model means closed.
type swTransferPicker struct {
	name    string
	choices []string
	cursor  int
}

// swTransferMsg is one finished transfer: line is the success line
// ("transferred x → y (acct)"), err the failure.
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

// swTransferRun runs the transfer and returns its success line; a var so
// tests stub it. The child is this binary, so the lobby needs no launcher on
// its PATH and the transfer's own refusals (caller inside the source,
// maxed accounts) come back as its last stderr line.
var swTransferRun = func(name, account string, codex bool) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	args := []string{"transfer", name}
	if codex {
		args = append(args, "--codex")
	} else {
		args = append(args, "-a", account)
	}
	ctx, cancel := context.WithTimeout(context.Background(), swTransferTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = swLaunchWaitDelay
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", errors.New("transfer timed out; check the fleet before retrying")
		}
		if detail := swLastLine(stderr.String()); detail != "" {
			return "", errors.New(detail)
		}
		return "", err
	}
	return swLastLine(stdout.String()), nil
}

// swTransferCmd runs one transfer off the UI goroutine.
func swTransferCmd(name, account string, codex bool) tea.Cmd {
	return func() tea.Msg {
		line, err := swTransferRun(name, account, codex)
		return swTransferMsg{name: name, line: line, err: err}
	}
}

// openTransferPicker handles `t`: opens the picker on the selected session,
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

// transferKey handles keys while the picker is open.
func (m swModel) transferKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	p := m.transfer
	n := len(p.choices)
	switch msg.String() {
	case "ctrl+c", "esc":
		m.transfer = nil
	case "tab", "j", "down":
		p.cursor = (p.cursor + 1) % n
	case "shift+tab", "k", "up":
		p.cursor = (p.cursor - 1 + n) % n
	case "enter":
		choice := p.choices[p.cursor]
		m.transfer = nil
		m.createBusy, m.transferBusy = true, true
		m.createErr, m.createErrReopen = "", false
		if choice == codexChoice {
			return m, swTransferCmd(p.name, "", true)
		}
		return m, swTransferCmd(p.name, choice, false)
	}
	return m, nil
}

// transferStatus is the picker's status line: the session and the targets
// with the cursor's marked.
func (m swModel) transferStatus() string {
	p := m.transfer
	s := "transfer " + p.name + " →"
	for i, c := range p.choices {
		label := c
		if c == codexChoice {
			label = "codex"
		}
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
		return m
	}
	m.createErr, m.createErrReopen = "", false
	m.undeferNote = msg.line
	if msg.line == "" {
		m.undeferNote = "transferred " + msg.name
	}
	return m
}
