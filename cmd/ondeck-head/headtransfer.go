package main

import (
	"errors"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// `t` in a session's head: move this session to another account or to Codex,
// with the lobby's picker (swtransfer.go) in the defer chip's slot. The
// transfer kills the session it moves, this head included, so the tmux server
// runs it rather than the head. It takes whoever is watching along, and shows
// them its own errors.

// headTransferMsg reports whether the transfer was started, not how it ended.
type headTransferMsg struct{ err error }

// openHeadTransfer opens the picker. No-op outside tmux, where there is no
// session to move, and during a teardown, which is already closing it.
func (m model) openHeadTransfer() model {
	if m.selfPane != "" && m.teardown == teardownIdle {
		m.transfer = &swTransferPicker{choices: m.transferTargets}
	}
	return m
}

// headTransferKey handles every key while the picker is open. `R` keeps its
// meaning, as in claudeRestartArmedKey: the lobby types it for a fleet
// restart, and only the cursor's place is lost. (The defer prompt cannot do
// the same: there an R is text.) `q` is swallowed, not a quit, since
// quitting closes the pane.
func (m model) headTransferKey(k string) (model, tea.Cmd) {
	if k == "R" {
		m.restart = true
		return m, tea.Quit
	}
	choice, closed := m.transfer.key(k)
	if closed {
		m.transfer = nil
	}
	if choice == "" {
		return m, nil
	}
	if m.teardown != teardownIdle {
		// The lobby or the phone started one while the picker was open.
		return m.transferFailed(errors.New("the session is closing")), nil
	}
	m.transferNote = "⇄ transferring → " + swTransferLabel(choice) + "…"
	m.transferNoteAt = time.Now()
	return m, headTransferCmd(m.selfPane, choice)
}

func (m model) transferFailed(err error) model {
	m.transferNote, m.transferNoteAt = "transfer failed: "+err.Error(), time.Now()
	return m
}

// headTransferChip is the picker, or the note after it. The note expires: a
// transfer that is refused leaves this head running, and it is not told.
func (m model) headTransferChip(now time.Time) string {
	if m.transfer != nil {
		return swDeferStyle.Render(m.transfer.line())
	}
	if m.transferNote != "" && now.Sub(m.transferNoteAt) < teardownNoteTTL {
		return swDeferStyle.Render(m.transferNote)
	}
	return ""
}

// headTransferCmd starts the transfer. The session's name is read now, from
// the head's own pane, since a rename may not have reached a poll yet.
func headTransferCmd(selfPane, choice string) tea.Cmd {
	return func() tea.Msg {
		exe, err := os.Executable()
		if err != nil {
			return headTransferMsg{err}
		}
		name, err := transferTmux("display-message", "-p", "-t", selfPane, "#{session_name}")
		if err == nil && name == "" {
			err = errors.New("empty session name")
		}
		// The transfer would read it as a flag, and its usage line is discarded.
		if err == nil && strings.HasPrefix(name, "-") {
			err = errors.New(`can't transfer a session whose name starts with "-"`)
		}
		if err == nil {
			_, err = transferTmux(headTransferArgs(exe, name, choice)...)
		}
		return headTransferMsg{err}
	}
}

// headTransferArgs is the tmux command that starts the transfer. The job
// inherits whatever TMUX_PANE the server was started with, which the transfer
// would take for its caller, so it is unset. tmux shows a job's output, or its
// failed exit, in a pane, hence the redirect and the `|| true`.
func headTransferArgs(exe, session, choice string) []string {
	target := "--codex"
	if choice != codexChoice {
		target = "-a " + runShellQuote(choice)
	}
	line := "env -u TMUX_PANE " + runShellQuote(exe) + " transfer " + runShellQuote(session) + " " + target + " >/dev/null 2>&1 || true"
	return []string{"run-shell", "-b", tmuxFormatLiteral(line)}
}

// runShellQuote quotes s for sh inside a run-shell line whose #s are doubled
// afterwards. tmux turns ## back into #, except right before a [, where it
// takes the run for an escaped style and keeps every #. Closing and reopening
// the quotes between the two keeps them apart. (tmux 3.8a)
func runShellQuote(s string) string {
	return strings.ReplaceAll(shQuote(s), "#[", "#''[")
}
