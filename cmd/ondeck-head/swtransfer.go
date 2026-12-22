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
// picker is a dialog (swMorphTable) that stays open while the transfer runs
// and shows a failure; the transfer itself runs as a tea.Cmd in a child
// process, so one that waits out its 30s liveness check never blocks the
// lobby.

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
	// running is from Enter until the result; result is what went wrong
	// then, "" until it did. A success closes the picker.
	running bool
	result  string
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
		// Killed, the child leaves no word of its own.
		warnLogf("transfer %s: timed out after %s", name, swTransferTimeout)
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

// openTransferPicker opens the picker on the selected session, or says why
// it can't.
func (m *swModel) openTransferPicker() {
	if m.sel >= len(m.snap.Sessions) {
		return
	}
	s := m.snap.Sessions[m.sel]
	if s.Sleeping {
		return
	}
	if s.Codex {
		m.pal.err = swTransferCodexRefusal
		return
	}
	m.transfer = &swTransferPicker{name: s.Name, choices: swTransferChoices(m.claude, m.claude.SessionAccount(s.Account))}
}

// closeTransfer closes the dialog. A failure it was showing goes to the
// status line until the next key: the one that closed it may have been
// pressed as the failure came.
func (m *swModel) closeTransfer() {
	if m.transfer != nil && m.transfer.result != "" {
		m.setRunErr(m.transfer.result, false)
	}
	m.transfer = nil
}

// key applies one key to the choice of target, for the lobby's dialog and the
// head's one line (headtransfer.go) alike. closed means the choosing is over;
// choice is what Enter picked, "" when it was cancelled.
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

// transferKey is a key in the dialog. Once Enter has started the transfer
// there is nothing to choose, and only esc, ctrl+c or ⌫ (morphKey's) does
// anything: they hide the dialog, and the transfer goes on. The same keys or
// Enter close a failure. An Enter held or bounced from the last one
// (enterQuiet) does nothing.
func (m swModel) transferKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	key := msg.String()
	switch {
	case key == "ctrl+c" || key == "esc":
		m.closeTransfer()
		return m, nil
	case key == "enter" && !m.enterQuiet:
		return m, nil
	}
	// A copy, so the edits below never reach a model already handed back.
	p := *m.transfer
	if p.running {
		return m, nil
	}
	if p.result != "" {
		if key == "enter" {
			m.closeTransfer()
		}
		return m, nil
	}
	m.transfer = &p
	choice, _ := p.key(key)
	if choice == "" {
		return m, nil
	}
	// Before the follower is read: the claim can change the client, and knows
	// it is on the lobby when the snapshot does not yet.
	follow := m.claimClient()
	if follow == "" {
		follow = m.transferFollower()
	}
	p.running, m.transferClient = true, follow
	m.createBusy, m.transferBusy = true, true
	m.createErr, m.createErrReopen = "", false
	if choice == codexChoice {
		return m, swTransferCmd(p.name, "", true, m.transferClient)
	}
	return m, swTransferCmd(p.name, choice, false, m.transferClient)
}

// transferFollower is the client a transfer started here takes along: the
// conductor's, while the snapshot has it on the lobby. One elsewhere did not
// press the key.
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

// line is the head's picker, on one line: the targets with the cursor's
// marked. The lobby's is a dialog (transferRows).
func (p swTransferPicker) line() string {
	s := "transfer →"
	for i, c := range p.choices {
		label := swTransferLabel(c)
		if i == p.cursor {
			label = "[" + label + "]"
		}
		s += " " + label
	}
	return s + "  tab/j/k cycle · enter go · esc cancel"
}

// transferRows is the dialog's targets, each account with its usage; while
// the transfer runs, the one it goes to; none once it has failed.
func (m swModel) transferRows(w, h int) []string {
	p := m.transfer
	if p.result != "" {
		return nil
	}
	now := time.Now()
	row := func(i int) string {
		text := "Codex"
		if p.choices[i] != codexChoice {
			text = m.accountChoiceText(p.choices[i], now)
		}
		return swMorphRow(text, i == p.cursor, w)
	}
	if p.running {
		return []string{"transferring…", row(p.cursor)}[:min(h, 2)]
	}
	var out []string
	if h > 1 { // the one line is the highlighted row's
		out = append(out, "Move this session to:")
	}
	first, last := swMorphWindow(len(p.choices), p.cursor, h-len(out))
	for i := first; i < last; i++ {
		out = append(out, row(i))
	}
	return out
}

// transferArea is the lines transferRows has when there is room, the same
// while it runs so the box holds still.
func (m swModel) transferArea() int {
	if m.transfer.result != "" {
		return 0
	}
	return 1 + len(m.transfer.choices)
}

// transferFooter is the dialog's key hints.
func (m swModel) transferFooter() string {
	switch {
	case m.transfer.running:
		return "esc hide · the transfer goes on"
	case m.transfer.result != "":
		return "enter close · esc back"
	}
	return "enter transfer · esc back · ↑↓ select"
}

// transferLeft clears up, on a poll read at at, once a transfer has ended and
// the client it was to take along is off the lobby: switched to the new
// session, or gone elsewhere by itself. Nobody is there to read a failure or
// to clear the search the dialog was opened from, and either would hold the
// conductor. A failure goes to the status line, for when someone is back. A
// prompt opened since holds the user's own text and is left open. A poll from
// before the end cannot tell: the client may have reached the lobby after it.
func (m *swModel) transferLeft(at time.Time) {
	c := m.transferClient
	if c == "" || m.transferBusy || m.snap.Lobby == "" || !at.After(m.transferEnded) {
		return
	}
	failed := m.transfer != nil && m.transfer.result != ""
	if m.snap.Clients[c] == m.snap.Lobby {
		// It stayed. What it does from here on is not the transfer's, once
		// the failure is read.
		if !failed {
			m.transferClient = ""
		}
		return
	}
	m.transferClient = ""
	if failed {
		m.closeTransfer()
		m.runErrUnread = true // the dialog showed it to nobody
	} else if m.pal.morph != nil {
		return
	}
	m.palClear()
}

// transferDone reports a finished transfer: a failure in the dialog that ran
// it, everything else, and a failure whose dialog was hidden, on the status
// line, that failure until esc or enter. Any other dialog open by then is
// left alone. A success may come after the client has been switched to the new
// session; the dialog goes all the same.
func (m swModel) transferDone(msg swTransferMsg) swModel {
	m.createBusy, m.transferBusy = false, false
	m.transferEnded = time.Now()
	m.createErr, m.createErrReopen = "", false
	shown := m.transfer != nil && m.transfer.running && m.transfer.name == msg.name
	if msg.err != nil {
		text := msg.err.Error()
		if msg.line != "" {
			// Partial success: the target is live; say so before the error.
			moved := strings.TrimPrefix(msg.line, "transferred ")
			if i := strings.LastIndex(moved, " ("); i > 0 {
				moved = moved[:i]
			}
			text = moved + " live; " + text
		}
		if shown {
			p := *m.transfer
			p.running, p.result = false, text
			m.transfer = &p
			return m
		}
		m.setRunErr(text, true)
		return m
	}
	if shown {
		m.transfer = nil
		m.palClear()
	}
	m.undeferNote = msg.line
	if msg.line == "" {
		m.undeferNote = "transferred " + msg.name
	}
	return m
}
