package main

import (
	"fmt"
	"net/http"
	"time"
	"unicode/utf8"
)

// The /remote/voice/ routes: what the voice conductor session drives other
// sessions through. They sit behind the same tailnet guard and bearer token
// as the glasses' routes, keep their own place in the queue (h.voice), and
// enforce the voice policy here, server-side: every detail they show or
// answer against is voiceDetail's, so a broad option or a privileged command
// can never be pressed by voice, whatever the caller sends.

const (
	// voiceDeferReason is the blocker recorded for a defer by voice.
	voiceDeferReason = "deferred by voice"
	// voiceTextMax caps free text spoken into an idle prompt, in runes.
	voiceTextMax = 1000
)

// voiceDeskMoved reports a session voice passed over because only the desk
// can answer it; its priority mark was set so it leads the desk's queue.
type voiceDeskMoved struct {
	Session string `json:"session"`
	Title   string `json:"title"`
	Note    string `json:"note"`
}

// voiceNextView is remoteNextView plus the sessions this call moved to the
// desk. Each is reported once: it stays hidden from voice until its waiting
// episode moves.
type voiceNextView struct {
	remoteNextView
	DeskMoved []voiceDeskMoved `json:"desk_moved,omitempty"`
}

// voiceDetailOf builds sess's detail narrowed by the voice policy, from the
// same capture the detail was built from.
func (h *remoteHub) voiceDetailOf(sess swSession) (remoteDetail, error) {
	d, in, err := h.detail(sess)
	if err != nil {
		return d, err
	}
	return voiceDetail(d, parsePaneDialog(in.Capture), sess.Since), nil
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
// answer (any desk-kind detail) does not hold voice up: its priority mark is
// set so it leads the desk's queue, it is hidden from voice until its waiting
// episode moves, it is reported in desk_moved, and the next session is
// picked. Each pass hides one session, so the loop ends within the fleet's
// length.
func (h *remoteHub) serveVoiceNext(w http.ResponseWriter, r *http.Request) {
	sessions, taken := h.fleet.remoteSnapshot()
	now := time.Now()
	v := voiceNextView{remoteNextView: remoteNextView{TakenAt: webTime(taken), Working: remoteWorking(sessions)}}
	h.mu.Lock()
	h.voice.prune(swSnapshot{Sessions: sessions}, now)
	h.pruneAnsweredLocked(sessions)
	h.mu.Unlock()
	for range len(sessions) + 1 {
		h.mu.Lock()
		sess, pos, total, ok := h.voice.pick(sessions, now)
		sent := ok && h.answeredLocked(sess)
		h.mu.Unlock()
		if !ok {
			break
		}
		d := h.voiceView(sess, sent)
		if d.Kind == "desk" && !sent {
			h.moveToDesk(sess)
			v.DeskMoved = append(v.DeskMoved, voiceDeskMoved{Session: d.Session, Title: d.Title, Note: d.Note})
			continue
		}
		v.Queue = remoteQueue{Pos: pos, Total: total}
		v.Detail = &d
		break
	}
	writeRemoteJSON(w, http.StatusOK, v)
}

// moveToDesk puts sess first in the desk's queue and hides it from voice
// until its waiting episode moves.
func (h *remoteHub) moveToDesk(sess swSession) {
	if !sess.Priority {
		if err := h.priorityFn(sess, true); err != nil {
			teardownLogf("remote: voice prioritizing %s: %v", sess.Name, err)
		}
	}
	h.mu.Lock()
	h.voice.markDesk(sess.Name, sess.Since)
	h.mu.Unlock()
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
	h.mu.Unlock()
	v := voiceNextView{remoteNextView: remoteNextView{
		TakenAt: webTime(taken),
		Queue:   remoteQueue{Total: len(queue)},
		Working: remoteWorking(sessions),
	}}
	for i, q := range queue {
		if q.Name == sess.Name {
			v.Queue.Pos = i + 1
		}
	}
	d := h.voiceView(sess, sent)
	v.Detail = &d
	writeRemoteJSON(w, http.StatusOK, v)
}

// serveVoiceAnswer answers a session by option or by free text, exactly one.
// An option must be offered by the voice-filtered detail; the sender's own
// re-check rebuilds that same filtered detail, so a dialog that changes
// between the check and the key cannot slip a broad or privileged option
// through. Free text goes only into an idle session's empty prompt.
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
	if refused := h.claimAnswer(sess); refused != "" {
		writeRemoteJSON(w, http.StatusConflict, remoteResult{refused})
		return
	}
	defer h.releaseAnswer(sess)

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
	h.noteAnswer(sess, result, &h.voice.remoteCursor)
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

func (h *remoteHub) serveVoiceDefer(w http.ResponseWriter, r *http.Request) {
	h.deferSession(w, r, &h.voice.remoteCursor, voiceDeferReason)
}
