package main

import (
	"strings"
	"time"
)

// Voice text for a session whose turn has ended while a monitor or a
// background task of its own still runs. The conductor, the phone and the
// glasses rightly take that for working: it does not wait on him. But its
// prompt is free, and "say" is him choosing to speak to it.

// voiceBackgroundSettle is how long a message to such a session keeps its
// episode from being answered again. Since is no help there: it is when the
// oldest task began, the same over many turns.
const voiceBackgroundSettle = 15 * time.Second

// voiceBackgroundSent is the last message voice sent to such a session.
type voiceBackgroundSent struct {
	episode string
	at      time.Time
}

// restsInBackground reports a published state of a turn that ended with
// background work running, or perhaps running.
func restsInBackground(state string) bool {
	kind, _, _ := strings.Cut(state, ":")
	return kind == "Background" || kind == "Unsure"
}

// voiceFreePrompt is d with "working" taken back when only background work
// runs and the prompt can take text. The state can be behind, so a turn that
// shows on screen leaves it.
func voiceFreePrompt(d remoteDetail, in remoteInputs) remoteDetail {
	if d.Kind != "idle" || d.Note != noteWorking || !restsInBackground(in.Sess.State) || claudeWorkingUp(in.Capture) {
		return d
	}
	d.Note = ""
	if !promptEmpty(in.CaptureE, in.VimMode) {
		d.Note = noteDraft
	}
	return d
}

// backgroundSent reports whether voice sent something in this episode moments
// ago, so that the lobby may not have caught up.
func (h *remoteHub) backgroundSent(session, episode string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.voiceBgSent[session]
	age := h.nowFn().Sub(s.at)
	return ok && s.episode == episode && age >= 0 && age < voiceBackgroundSettle
}

func (h *remoteHub) noteBackgroundSent(session, episode, result string) {
	switch result {
	case "sent", "unverified", "typed":
		h.mu.Lock()
		defer h.mu.Unlock()
		h.voiceBgSent[session] = voiceBackgroundSent{episode, h.nowFn()}
	}
}
