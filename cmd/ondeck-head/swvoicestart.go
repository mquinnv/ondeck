package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

// The palette's "Start voice conductor": `ondeck-head voice start` from the
// lobby, then on to the session, where the user types /voice call.

// swVoiceMsg is the start's outcome. done is set when the web remote asked.
type swVoiceMsg struct {
	err  error
	done chan error
}

// swVoiceStart is what the row runs, swapped out by tests.
var swVoiceStart = lobbyVoiceStart

// palVoiceActions is the start row, absent while the conductor is listed: its
// own row is what "voice" should find then.
func (m swModel) palVoiceActions() []switcherAction {
	if slices.ContainsFunc(m.snap.Sessions, func(s swSession) bool { return s.VoiceConductor }) {
		return nil
	}
	return []switcherAction{{kind: swActVoice, label: "Start voice conductor",
		match: []string{"Start voice conductor", "voice", "conductor", "call"}}}
}

// startVoice launches the conductor, one launch at a time like New and Reopen.
func (m *swModel) startVoice() tea.Cmd {
	if m.createBusy {
		m.pal.err = swLaunchInFlight
		return nil
	}
	m.claimClient()
	return m.launchVoiceCmd(nil)
}

// launchVoiceCmd is the launch itself, for the row and the web remote; the
// caller has checked createBusy.
func (m *swModel) launchVoiceCmd(done chan error) tea.Cmd {
	m.createBusy, m.voiceBusy = true, true
	m.createErr, m.createErrReopen = "", false
	start := swVoiceStart
	return func() tea.Msg { return swVoiceMsg{err: start(), done: done} }
}

// voiceStarted lands the start: on to the session, or the reason on the
// status line. A start from the web remote is answered there too, and moves
// no terminal.
func (m swModel) voiceStarted(msg swVoiceMsg) (tea.Model, tea.Cmd) {
	m.createBusy, m.voiceBusy = false, false
	if msg.err != nil {
		m.createErr, m.createErrReopen = "voice conductor: "+msg.err.Error(), true
		if msg.done != nil {
			msg.done <- &remoteLobbyError{code: "launch", msg: m.createErr}
		}
		return m, nil
	}
	m.createErr, m.createErrReopen = "", false
	if msg.done != nil {
		msg.done <- nil
		return m, nil
	}
	return m, m.arriveCmd(voiceSessionName)
}

// lobbyVoiceStart is voiceStart for the lobby: nothing printed, since the
// lobby owns the terminal, and bounded, so a stuck launcher cannot leave the
// lobby waiting on it.
func lobbyVoiceStart() error {
	dir, err := voiceStateDir()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), swLaunchTimeout)
	defer cancel()
	return voiceStart(dir, io.Discard,
		func(name string, args ...string) error { return voiceRunCtx(ctx, name, args...) },
		func(name string, args ...string) (string, error) {
			b, err := exec.CommandContext(ctx, name, args...).Output()
			return string(b), err
		})
}

// voiceRunCtx is execRun until ctx ends. As in runLauncher, a child that keeps
// the pipes open after a successful exit is not a failure.
func voiceRunCtx(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = swLaunchWaitDelay
	err := cmd.Run()
	switch {
	case err == nil || errors.Is(err, exec.ErrWaitDelay):
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("timed out; the session may still have started: %w", ctx.Err())
	}
	if detail := swLastLine(out.String()); detail != "" {
		return errors.New(detail)
	}
	return err
}
