package main

import (
	"net/http"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The web remote's "Start voice conductor": the lobby's own action
// (swvoicestart.go), asked for by the page. As with a wake from the page, no
// terminal is moved.

// remoteVoiceTimeout is the page's wait: the launch's own budget and a margin.
// It is under the page's NEW_TIMEOUT_MS, so the page hears the lobby's answer.
const remoteVoiceTimeout = swLaunchTimeout + 5*time.Second

// remoteVoiceMsg asks the lobby's Update to start the conductor. done is
// buffered and answered once.
type remoteVoiceMsg struct{ done chan error }

// remoteVoiceVia is webRemote's voiceFn in the lobby. After a timeout the
// start itself carries on.
func remoteVoiceVia(send func(tea.Msg), timeout time.Duration) func() error {
	return func() error {
		done := make(chan error, 1)
		return remoteLobbyAwait(send, remoteVoiceMsg{done: done}, done, timeout,
			"the voice conductor is still starting; check the list in a moment")
	}
}

// setVoiceFn installs the lobby's start, as setLobbyFns does sleep and wake.
func (r *webRemote) setVoiceFn(start func() error) {
	if r == nil {
		return
	}
	r.lobbyMu.Lock()
	defer r.lobbyMu.Unlock()
	r.voiceFn = start
}

// handleVoice is POST /api/remote/voice, with an empty object as its body. It
// answers with the conductor's session name, also when it was already running.
func (r *webRemote) handleVoice(w http.ResponseWriter, req *http.Request) {
	if !decodeRemote(w, req, &struct{}{}) {
		return
	}
	r.lobbyMu.Lock()
	start := r.voiceFn
	r.lobbyMu.Unlock()
	if start == nil {
		remoteError(w, http.StatusServiceUnavailable, "nolobby", "only the lobby can start the voice conductor")
		return
	}
	// Longer than the server's write timeout, as in handleNew.
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(remoteVoiceTimeout + 5*time.Second)); err != nil {
		teardownLogf("remote: can't extend the write deadline for a voice start, so the response may be cut at the server's timeout: %v", err)
	}
	if err := start(); err != nil {
		remoteLobbyFailure(w, "voice start", voiceSessionName, err)
		return
	}
	teardownLogf("remote: voice conductor started")
	remoteJSON(w, struct {
		Name string `json:"name"`
	}{voiceSessionName})
}

// remoteVoice is Update's handling of remoteVoiceMsg.
func (m *swModel) remoteVoice(msg remoteVoiceMsg) tea.Cmd {
	if m.createBusy {
		msg.done <- &remoteLobbyError{code: "busy", msg: swLaunchInFlight}
		return nil
	}
	return m.launchVoiceCmd(msg.done)
}
