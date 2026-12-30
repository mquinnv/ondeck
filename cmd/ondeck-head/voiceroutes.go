package main

import (
	"context"
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"
)

// The /remote/voice/ routes: what the voice conductor session drives other
// sessions through. They sit behind the same tailnet guard and bearer token
// as the glasses' routes, keep their own place in the queue (h.voice), and
// enforce the voice policy here, server-side: every detail they show or
// answer against is voiceDetail's, so the answer route can never press a broad
// option or approve a privileged command, whatever the caller sends. The way
// to those is a proposal of the exact key (voicepropose.go), run only after
// the user has spoken.

const (
	// voiceDeferReason is the blocker recorded for a defer by voice that gave
	// none.
	voiceDeferReason = "deferred by voice"
	// voiceTextMax caps free text spoken into an idle prompt, in runes.
	voiceTextMax = 1000
)

// voiceNextView is remoteNextView plus every session voice has passed to the
// desk that is still waiting there. It is stateless: each call lists them
// all, so a reader that polls (watch) cannot consume another's report.
type voiceNextView struct {
	remoteNextView
	DeskWaiting []voiceDeskWaiting `json:"desk_waiting"`
	// Closing says how far the shown session's wrap-up has got
	// (voiceClosingText).
	Closing string `json:"closing,omitempty"`
	// Cut says that the shown body is only the end of a longer message.
	Cut bool `json:"cut,omitempty"`
}

// voiceDetailOf builds sess's detail narrowed by the voice policy, from the
// same capture the detail was built from.
func (h *remoteHub) voiceDetailOf(sess swSession) (remoteDetail, error) {
	d, in, err := h.detail(sess)
	if err != nil {
		return d, err
	}
	return voiceFreePrompt(voiceDetail(d, parsePaneDialog(in.Capture), sess.Since), in), nil
}

// voiceView is what voice is shown for sess: the policy's detail, a desk
// detail when the pane cannot be read, or nothing to press when sess was
// answered in this episode already.
func (h *remoteHub) voiceView(sess swSession, sent bool) remoteDetail {
	d, err := h.voiceDetailOf(sess)
	switch {
	case err != nil:
		teardownLogf("remote: voice reading %s: %v", sess.Name, err)
		return remoteDeskDetail(sess, noteCannotRead)
	case sent:
		return remoteSentDetail(d, sess.Since)
	}
	return d
}

func remoteWorking(sessions []swSession) int {
	n := 0
	for _, s := range sessions {
		if !isWaiting(s.State) {
			n++
		}
	}
	return n
}

// serveVoiceNext shows the head of voice's queue. A session only the desk can
// answer (a desk-kind detail, other than a pane it could not read) does not
// hold voice up: its priority mark is set so it leads the desk's queue, it is
// hidden from voice until its waiting episode moves, and the next session is
// picked. A session answered in this episode is passed over too, rather than
// offered again with nothing to press. A pane voice could not read is shown
// with that note, so the caller can say so and skip it: a transient read
// error must not hide a session for its whole episode. Each pass hides or
// passes one session, so the loop ends within the fleet's length.
func (h *remoteHub) serveVoiceNext(w http.ResponseWriter, r *http.Request) {
	sessions, taken := h.fleet.remoteSnapshot()
	sessions = h.clearVoiceDesk(sessions)
	now := time.Now()
	v := voiceNextView{remoteNextView: remoteNextView{TakenAt: webTime(taken), Working: remoteWorking(sessions)}}
	h.mu.Lock()
	h.voice.prune(swSnapshot{Sessions: sessions}, now)
	h.pruneAnsweredLocked(sessions)
	h.mu.Unlock()
	passed := map[string]bool{}
	for range len(sessions) + 1 {
		h.mu.Lock()
		sess, pos, total, ok := h.voice.pick(voiceUnpassed(sessions, passed), now)
		sent := ok && h.answeredLocked(sess)
		h.mu.Unlock()
		if !ok {
			break
		}
		if sent {
			passed[sess.Name] = true
			continue
		}
		d := h.voiceView(sess, false)
		if d.Kind == "desk" && d.Note != noteCannotRead {
			if !h.moveToDesk(sess, d) {
				passed[sess.Name] = true
			}
			continue
		}
		v.Queue = remoteQueue{Pos: pos, Total: total}
		v.Detail = &d
		v.Closing, v.Cut = h.voiceClosing(sess), d.cut
		break
	}
	h.mu.Lock()
	v.DeskWaiting = h.voice.deskWaiting(sessions)
	h.mu.Unlock()
	writeRemoteJSON(w, http.StatusOK, v)
}

// voiceUnpassed is sessions less those named in passed.
func voiceUnpassed(sessions []swSession, passed map[string]bool) []swSession {
	if len(passed) == 0 {
		return sessions
	}
	out := make([]swSession, 0, len(sessions))
	for _, s := range sessions {
		if !passed[s.Name] {
			out = append(out, s)
		}
	}
	return out
}

// moveToDesk puts sess first in the desk's queue and hides it from voice
// until its waiting episode moves. A priority the user set already is left
// as theirs; otherwise voice sets it with its own mark, so it can take it
// back later. When that write fails sess is not hidden, so the next call
// tries again, and false is returned.
func (h *remoteHub) moveToDesk(sess swSession, d remoteDetail) bool {
	if !sess.Priority {
		if _, err := h.markVoiceDesk(sess, true); err != nil {
			teardownLogf("remote: voice prioritizing %s: %v", sess.Name, err)
			return false
		}
	}
	h.mu.Lock()
	h.voice.markDesk(d, sess.Since)
	h.mu.Unlock()
	return true
}

// clearVoiceDesk takes back the priority marks voice set (those carrying
// voiceDeskOption) whose session stopped waiting or moved to a new waiting
// episode, and returns sessions as they read after it. A priority mark
// without the option is the user's own and is never touched.
func (h *remoteHub) clearVoiceDesk(sessions []swSession) []swSession {
	for i, s := range sessions {
		if s.VoiceDesk == "" {
			continue
		}
		since, err := time.Parse(time.RFC3339Nano, s.VoiceDesk)
		if err == nil && isWaiting(s.State) && since.Equal(s.Since) {
			continue
		}
		his, err := h.markVoiceDesk(s, false)
		if err != nil {
			teardownLogf("remote: voice clearing priority on %s: %v", s.Name, err)
			continue
		}
		sessions[i].Priority, sessions[i].VoiceDesk = his, ""
	}
	return sessions
}

// markVoiceDesk sets (on) or clears voice's own priority mark on s, or leaves
// alone one that he has just made his (voicePriorityHis), and says so.
func (h *remoteHub) markVoiceDesk(s swSession, on bool) (his bool, err error) {
	h.markMu.Lock()
	defer h.markMu.Unlock()
	if h.voicePriorityHis(s.Name) {
		return true, nil
	}
	return false, h.voiceDeskFn(s, on)
}

// setVoiceDesk is the hub's live voiceDeskFn: one tmux call that sets (on)
// or clears both the priority mark and voiceDeskOption on s's session.
func setVoiceDesk(s swSession, on bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	_, err := swTmux(ctx, voiceDeskArgs(swDeferTarget(s), s.Since, on)...)
	return switcherExecErr(err)
}

// voiceDeskArgs is the tmux argv for setVoiceDesk: priorityArgs, then the
// voice desk option set to since or unset, as one command list.
func voiceDeskArgs(target string, since time.Time, on bool) []string {
	args := append(priorityArgs(target, on), ";")
	if on {
		return append(args, "set-option", "-t", target, voiceDeskOption, since.Format(time.RFC3339Nano))
	}
	return append(args, "set-option", "-t", target, "-u", voiceDeskOption)
}

// serveVoiceShow is voice's view of one named session, without moving the
// cursor or the session: a desk-only one is shown as such, not moved.
func (h *remoteHub) serveVoiceShow(w http.ResponseWriter, r *http.Request) {
	sessions, taken := h.fleet.remoteSnapshot()
	sess, ok := swSnapshot{Sessions: sessions}.session(r.URL.Query().Get("session"))
	if !ok {
		writeRemoteJSON(w, http.StatusNotFound, remoteResult{"gone"})
		return
	}
	now := time.Now()
	h.mu.Lock()
	sent := h.answeredLocked(sess)
	queue := swSnapshot{Sessions: h.voice.offered(sessions)}.waitingQueue(h.voice.skips, now)
	desk := h.voice.deskWaiting(sessions)
	h.mu.Unlock()
	v := voiceNextView{remoteNextView: remoteNextView{
		TakenAt: webTime(taken),
		Queue:   remoteQueue{Total: len(queue)},
		Working: remoteWorking(sessions),
	}, DeskWaiting: desk}
	for i, q := range queue {
		if q.Name == sess.Name {
			v.Queue.Pos = i + 1
		}
	}
	d := h.voiceView(sess, sent)
	if restsInBackground(sess.State) && d.Kind == "idle" && d.Note == "" {
		if h.backgroundSent(sess.Name, d.Episode) {
			d = remoteSentDetail(d, sess.Since)
		} else {
			d.Note = spokenState(sess.State)
		}
	}
	v.Detail = &d
	v.Closing, v.Cut = h.voiceClosing(sess), d.cut
	writeRemoteJSON(w, http.StatusOK, v)
}

// serveVoiceAnswer answers a session by option or by free text, exactly one.
// An option must be offered by the voice-filtered detail; the sender's own
// re-check rebuilds that same filtered detail, so a dialog that changes
// between the check and the key cannot slip a broad or privileged option
// through. Free text goes only into the empty prompt of a session
// that is idle, or has only background work running (voicebackground.go).
func (h *remoteHub) serveVoiceAnswer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		Episode string `json:"episode"`
		Option  string `json:"option"`
		Text    string `json:"text"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.Session == "" || req.Episode == "" || (req.Option == "") == (req.Text == "") {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	if req.Text != "" {
		if unsafeNudgeLabel(req.Text, true) {
			writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"unsafe"})
			return
		}
		if utf8.RuneCountInString(req.Text) > voiceTextMax {
			writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"long"})
			return
		}
	}
	sess, ok := h.lookup(req.Session)
	if !ok || sess.ClaudePane == "" {
		writeRemoteJSON(w, http.StatusNotFound, remoteResult{"gone"})
		return
	}
	if sess.VoiceConductor {
		// The conductor would be answering itself, and what is typed to it
		// counts as his yes (voiceyes.go).
		writeRemoteJSON(w, http.StatusConflict, remoteResult{"desk"})
		return
	}
	background := restsInBackground(sess.State)
	if refused := h.claimAnswer(sess); refused != "" {
		writeRemoteJSON(w, http.StatusConflict, remoteResult{refused})
		return
	}
	defer h.releaseAnswer(sess)
	if background && h.backgroundSent(sess.Name, req.Episode) {
		writeRemoteJSON(w, http.StatusConflict, remoteResult{"changed"})
		return
	}

	// sess is fixed for the whole answer, as in serveAnswer.
	pane := sess.ClaudePane
	rio := h.rio(pane, func() (remoteDetail, error) { return h.voiceDetailOf(sess) })
	var err error
	if req.Option != "" {
		if code, result := h.voiceOptionCheck(sess, req.Episode, req.Option); result != "" {
			writeRemoteJSON(w, code, remoteResult{result})
			return
		}
		err = sendRemoteAnswer(pane, req.Episode, req.Option, rio)
	} else {
		err = sendRemoteText(pane, req.Episode, req.Text, rio)
	}
	code, result := remoteAnswerStatus(err)
	if code == http.StatusInternalServerError {
		teardownLogf("remote: voice answering %s: %v", sess.Name, err)
	}
	if background {
		h.noteBackgroundSent(sess.Name, req.Episode, result)
	} else {
		h.noteAnswer(sess, result, &h.voice.remoteCursor)
	}
	writeRemoteJSON(w, code, remoteResult{result})
}

// voiceOptionCheck says why voice may not press optionID in episode, with
// result "" when the sender may go ahead. "desk" means only the desk may
// answer: the session is desk-only under the policy, or the option is offered
// but not to voice (a broad one). "changed" means the caller's view is stale.
func (h *remoteHub) voiceOptionCheck(sess swSession, episode, optionID string) (int, string) {
	d, in, err := h.detail(sess)
	if err != nil {
		teardownLogf("remote: voice checking %s: %v", sess.Name, err)
		return remoteAnswerStatus(fmt.Errorf("rebuild: %w", err))
	}
	vd := voiceDetail(d, parsePaneDialog(in.Capture), sess.Since)
	switch {
	case vd.Kind == "desk":
		return http.StatusConflict, "desk"
	case vd.Episode != episode:
		return http.StatusConflict, "changed"
	case hasRemoteOption(vd, optionID):
		return 0, ""
	case hasRemoteOption(d, optionID):
		return http.StatusConflict, "desk"
	}
	return http.StatusConflict, "changed"
}

func hasRemoteOption(d remoteDetail, id string) bool {
	for _, o := range d.Options {
		if o.ID == id {
			return true
		}
	}
	return false
}

func (h *remoteHub) serveVoiceSkip(w http.ResponseWriter, r *http.Request) {
	h.skip(w, r, &h.voice.remoteCursor)
}
