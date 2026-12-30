package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// `voice wrap NAME`: a session's own head types its wrap-up command and
// watches it, as `x` does at the desk. The lobby writes the request and reports
// what the head made of it. It needs no yes: the wrap-up asks before it deletes
// anything, and the session stays until someone ends it.

// voiceWrapWait is how long the head gets to answer: it reads requests about
// once a second and shows the new phase on its next tick. voiceWrapPoll is how
// often its answer is looked for. Variables for the tests.
var (
	voiceWrapWait = 8 * time.Second
	voiceWrapPoll = 500 * time.Millisecond
)

const (
	voiceNoHeadNote   = "it has no status pane to ask"
	voiceWrapCodex    = "Codex sessions are wrapped up at the desk"
	voiceHeadSilent   = "its status pane did not answer; check with list"
	voiceNotAskedNote = "tmux did not take the request"
)

func (h *remoteHub) serveVoiceWrap(w http.ResponseWriter, r *http.Request) {
	var req remoteSessionReq
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.Session == "" {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	// The pane captures behind the prompt check have limits of their own on
	// top of voiceProposeBudget, hence twice that.
	allowVoiceTime(w, 2*voiceProposeBudget+voiceWrapWait)
	res := h.voiceWrap(r.Context(), req.Session)
	teardownLogf("remote: voice wrap %s: %s %s", req.Session, res.Result, res.Note)
	writeVoiceRun(w, res)
}

// voiceWrap asks the head of the session name to wrap it up, and waits for its
// answer for as long as ctx and voiceWrapWait allow. "wrapping up" means that
// the head took the request, not that the command is in: its typing can still
// fail, up to teardownSubmitTimeout later. The head publishes that as a failed
// verdict, which is reported only when it is there by the time of the answer.
func (h *remoteHub) voiceWrap(ctx context.Context, name string) voiceRunResult {
	failed := func(note string) voiceRunResult { return voiceRunResult{Result: "failed", Note: note} }
	sess, ok := h.lookup(name)
	switch {
	case !ok:
		return voiceRunResult{Result: "gone"}
	case sess.Sleeping:
		return voiceRunResult{Result: "asleep"}
	case sess.VoiceConductor:
		return voiceRunResult{Result: "desk"}
	case sess.Codex:
		return failed(voiceWrapCodex)
	case sess.HeadPane == "":
		return failed(voiceNoHeadNote)
	}
	// Held until the head has answered, so that no other voice or glasses
	// command types into the prompt the wrap-up is about to use.
	if !h.claimPane(sess) {
		return voiceRunResult{Result: "busy"}
	}
	defer h.releaseAnswer(sess)

	check, cancel := context.WithTimeout(ctx, voiceProposeBudget)
	defer cancel()
	// The head clears the prompt before it types.
	_, text, refused := h.readVoiceDraft(check, name)
	switch {
	case refused != "":
		return voiceRunResult{Result: refused}
	case text != "":
		return voiceRunResult{Result: "draft"}
	}
	// Read live, not from the snapshot, which is as old as the lobby's last
	// poll: what is there now is not an answer.
	closing, err := h.headOption(check, sess.HeadPane, closingOption)
	if err != nil {
		teardownLogf("remote: voice wrap %s: reading its phase: %v", name, err)
		return failed(briefTmuxSilent)
	}

	defer h.beginVoiceAct()()
	wait, stop := context.WithTimeout(ctx, voiceWrapWait)
	defer stop()
	stamp, err := h.requestEnd(wait, sess.HeadPane, endVerbWrapClean, endSeen{})
	if err != nil {
		teardownLogf("remote: voice wrap %s: asking its head: %v", name, err)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			// tmux may have taken it before it was cut off.
			return voiceRunResult{Result: "not confirmed", Note: voiceHeadSilent}
		}
		return failed(voiceNotAskedNote)
	}
	tick := time.NewTicker(voiceWrapPoll)
	defer tick.Stop()
	for {
		taken := false
		if now, err := h.headOption(wait, sess.HeadPane, closingOption); err == nil {
			taken, closing = voiceWrapTaken(closing, now), now
		}
		// Read after the phase, and it wins: the head may have taken the
		// request and then failed to type.
		if _, reason, ok := h.endVerdictFor(wait, sess.HeadPane, stamp); ok {
			return failed(reason)
		}
		if taken {
			return voiceRunResult{Result: "wrapping up"}
		}
		select {
		case <-wait.Done():
			// Also a head from before the verb, which drops it unread.
			return voiceRunResult{Result: "not confirmed", Note: voiceHeadSilent}
		case <-tick.C:
		}
	}
}

// voiceWrapTaken reports whether a head's phase going from was to now shows
// that it took a wrapclean. It takes one only with nothing under way or from an
// open gate, so a wrap-up that was running already and moves on is no answer.
func voiceWrapTaken(was, now string) bool {
	if from, _ := parseClosing(was); from != "" && from != "ready" || now == was {
		return false
	}
	now, _ = parseClosing(now)
	return now == "wrapup" || now == "blocked" || now == "ready"
}

// requestEnd writes one end request for the head in headPane, with what was read
// out before it, and returns the stamp its verdict will carry. A context error
// means that it may have been written all the same.
func (h *remoteHub) requestEnd(ctx context.Context, headPane string, verb endVerb, seen endSeen) (stamp string, err error) {
	now := time.Now()
	args, ok := endRequestSeenArgs(headPane, verb, now, seen)
	if !ok {
		return "", errors.New("no head pane")
	}
	out, err := h.tmuxFn(ctx, args...)
	if err == nil && out.Exit != 0 {
		err = fmt.Errorf("exit status %d: %s", out.Exit, strings.TrimSpace(out.Err))
	}
	if err != nil {
		return "", err
	}
	return endRequestStamp(now), nil
}

// endVerdictFor is the verdict the head in headPane has published on the
// request stamped stamp, false while there is none.
func (h *remoteHub) endVerdictFor(ctx context.Context, headPane, stamp string) (endVerdict, string, bool) {
	v, err := h.headOption(ctx, headPane, endResultOption)
	if err != nil {
		return "", "", false
	}
	at, verdict, reason, ok := parseEndResult(v)
	if !ok || at != stamp {
		return "", "", false
	}
	return verdict, reason, true
}

// headOption reads a session option as it is now through the session's head
// pane, "" when it is unset. For a pane that is gone tmux 3.8a says the same,
// so only a write tells that apart.
func (h *remoteHub) headOption(ctx context.Context, headPane, option string) (string, error) {
	out, err := h.tmuxFn(ctx, "show-options", "-qv", "-t", headPane, option)
	if err != nil {
		return "", err
	}
	if out.Exit != 0 {
		return "", fmt.Errorf("exit status %d: %s", out.Exit, strings.TrimSpace(out.Err))
	}
	return strings.TrimSpace(out.Out), nil
}

// voiceClosingText says a head's published phase (closingPublished) to
// someone who is not at the desk, "" when nothing is closing. state is the
// session's published state, question whether its last message may hold one.
func voiceClosingText(closing, state string, question bool) string {
	// A wrap-up resting on its own question is published as blocked in a
	// worktree and as wrapup outside one.
	if swCloseAsking(closing, state) {
		return "its wrap-up is asking something"
	}
	// On one in plain text it is blocked as well, or ready where the tree is
	// already clean. That one is a guess (mayAsk).
	switch {
	case question && closing == closingUnchecked:
		return "its wrap-up may be asking something, and its work was not checked; show says what"
	case question:
		return "its wrap-up may be asking something; show says what"
	}
	switch closing {
	case "":
		return ""
	case "wrapup":
		return "wrapping up"
	case "blocked":
		return "its wrap-up stopped before it was clean; show says why"
	case "ready":
		return "wrap-up finished, ready to end"
	case closingUnchecked:
		return "its wrap-up ended without a check that its work is safe; wrap it up to check"
	case "exiting":
		return "ending"
	case "direct":
		return "waiting for a second X at the desk"
	}
	return "closing"
}
