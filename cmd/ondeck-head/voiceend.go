package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// `voice propose end NAME [--force]`: End session, by the session's own head,
// after his yes. Without --force only a wrap-up that was proved clean is
// ended. With it the wrap-up is skipped, as with the phone's force, and what
// may be lost is read out first.

// voiceEndWait is how long a session gets to be gone once its head was asked:
// claude's exit, then the kill. voiceEndPoll is how often it is looked for.
// voiceEndCheckBudget bounds the look at its work before that, which runs git,
// and voiceEndRecheckBudget the last look at the session, on top of the pane
// captures' own limits. All of it must fit in voiceRunBudget. Variables for the
// tests.
var (
	voiceEndWait          = 45 * time.Second
	voiceEndPoll          = time.Second
	voiceEndCheckBudget   = voiceProposeBudget
	voiceEndRecheckBudget = 5 * time.Second
)

const (
	voiceEndClean  = "END its wrap-up finished clean; this closes the session"
	voiceEndForced = "END NOW without a finished wrap-up; this closes the session"
	// Forced though its wrap-up has finished: it is at work on something, or
	// the wrap-up proved nothing.
	voiceEndBusy      = "END NOW its wrap-up has finished; this closes the session and stops anything it still runs"
	voiceEndUnchecked = "END NOW its wrap-up ended without a check that its work is safe; this closes the session"

	voiceStillThere = "it is still there; check with list"
	voiceEndSilent  = briefTmuxSilent + "; check with list"

	voiceWorkUnknown = "Whether its work is committed and pushed couldn't be checked."
	voicePushUnknown = "Whether its commits are pushed couldn't be checked."
)

// proposeEnd is the "end" kind: one session, and maybe --force.
func (h *remoteHub) proposeEnd(ctx context.Context, args []string) (voiceDraft, string) {
	force := len(args) == 2 && args[1] == "--force"
	if len(args) != 1 && !force || args[0] == "" {
		return voiceDraft{}, "bad request"
	}
	s, ok := h.lookup(args[0])
	if !ok {
		return voiceDraft{}, "gone"
	}
	if refused := voiceEndRefusal(s, force); refused != "" {
		return voiceDraft{}, refused
	}
	sid, refused := h.voiceSessionOf(ctx, s)
	if refused != "" {
		return voiceDraft{}, refused
	}
	lines := []string{voiceTargetLine(s), voiceEndClean}
	if force {
		lines[1] = voiceForceLine(s)
	}
	// A wrap-up that finished clean has settled all but the prompt, and what
	// it may be asking in plain text: outside a worktree the gate opens on a
	// clean tree while /done waits for its answer.
	// The prompt is read before git runs, which in a large checkout can use
	// up all the time there is.
	prompt := h.readVoicePrompt(ctx, s)
	warns := prompt.warnings()
	if force {
		warns = h.endWarnings(ctx, s, prompt)
	}
	warns = append(warns, h.questionWarnings(s)...)
	side := h.voiceSide(s)
	return voiceDraft{lines: voiceWarnLines(lines, slices.Concat(warns, side.warnings())), run: func(ctx context.Context) voiceRunResult {
		return h.runVoiceEnd(ctx, s, sid, prompt, warns, side, force)
	}}, ""
}

// voiceForceLine is what a forced end of s does.
func voiceForceLine(s swSession) string {
	switch {
	case s.Closing != "ready":
		return voiceEndForced
	case s.ClosingUnchecked:
		return voiceEndUnchecked
	}
	return voiceEndBusy
}

// voiceTargetLine names the session a proposal would close.
func voiceTargetLine(s swSession) string {
	name := stripControls(s.Name)
	return fmt.Sprintf("TARGET %s (%s)", name, spokenName(name))
}

// voiceWarnLines is lines and then warns, as they are read out.
func voiceWarnLines(lines, warns []string) []string {
	for _, w := range warns {
		lines = append(lines, "WARN "+w)
	}
	return lines
}

// voiceSessionOf is the tmux ID of the session s in the lobby's list. That list
// is as old as its last poll: after a rename its head can be that of another
// session than the one now of this name, which is "changed".
func (h *remoteHub) voiceSessionOf(ctx context.Context, s swSession) (sid, refused string) {
	sid, refused = h.findSession(ctx, s.Name)
	if refused != "" || s.HeadPane == "" {
		return sid, refused
	}
	head, found, err := h.voiceTmuxFacts(ctx, s.HeadPane)
	switch {
	case err != nil:
		teardownLogf("remote: voice looking up the head of %s: %v", s.Name, err)
		return "", "error"
	case !found || head.sid != sid:
		return "", "changed"
	}
	return sid, ""
}

// voiceEndRefusal is why s is not one to end, "" when it is. It judges the
// published state as the phone's End does (handleEnd); the head judges again.
func voiceEndRefusal(s swSession, force bool) string {
	kind, known := publishedStateKind(s.State)
	switch {
	case s.Sleeping:
		return "asleep"
	// A Codex session's head takes no end requests, and without a head there
	// is nobody to ask.
	case s.VoiceConductor, s.Codex, s.HeadPane == "":
		return "desk"
	case force && (s.Closing == "exiting" || !known || !remoteForceAllowed(kind)):
		return "busy"
	case !force && (s.Closing != "ready" || s.ClosingUnchecked || !known || !remoteEndAllowed(kind)):
		return "not_ready"
	}
	return ""
}

// endWarnings says what ending s without a finished wrap-up may lose or cut
// off. What can't be checked is said to be unknown.
func (h *remoteHub) endWarnings(ctx context.Context, s swSession, prompt voicePrompt) []string {
	return slices.Concat(endStateWarnings(s), h.endWorkWarnings(ctx, s), prompt.warnings())
}

// endStateWarnings says what s is in the middle of.
func endStateWarnings(s swSession) []string {
	warns := voiceStateWarnings(s)
	switch {
	case s.Closing != "ready":
		warns = append(warns, "Its wrap-up has not finished.")
	case s.ClosingUnchecked:
		warns = append(warns, "Its wrap-up did not check that its work is safe.")
	}
	return warns
}

// voiceStateWarnings says what state s is in, nothing when it is idle.
func voiceStateWarnings(s swSession) []string {
	if state := stripControls(spokenState(s.State)); state != "idle" {
		return []string{"It is " + state + "."}
	}
	return nil
}

// endWorkWarnings says what of the work in s is not committed, pushed or
// merged. It runs git.
func (h *remoteHub) endWorkWarnings(ctx context.Context, s swSession) []string {
	warns := h.voiceWorkWarnings(ctx, s)
	if s.PRNumber > 0 {
		switch prStateWord(s.PRStatus, s.PRStatusKnown) {
		case "merged", "closed":
		case "":
			warns = append(warns, fmt.Sprintf("Whether its pull request %d is merged is unknown.", s.PRNumber))
		default: // open, or a draft
			warns = append(warns, fmt.Sprintf("Its pull request %d is still open.", s.PRNumber))
		}
	}
	return warns
}

// voicePrompt is what the prompt of a session held when it was looked at. The
// text is only for comparing: it is his, and goes into no line and no log.
type voicePrompt struct {
	text   string
	unread bool // it couldn't be read
}

func (h *remoteHub) readVoicePrompt(ctx context.Context, s swSession) voicePrompt {
	_, text, refused := h.readVoiceDraft(ctx, s.Name)
	if refused != "" {
		return voicePrompt{unread: true}
	}
	return voicePrompt{text: text}
}

// seen is p for the head, which looks once more before it clears the prompt. was
// is the session as it was read out.
func (p voicePrompt) seen(was swSession) endSeen {
	kind, _ := publishedStateKind(was.State)
	seen := endSeen{known: true, prompt: endSeenEmpty, dialog: teardownAwaitingAnswer(kind)}
	switch {
	case p.unread:
		seen.prompt = endSeenUnread
	case p.text != "":
		seen.prompt = endSeenHash(p.text)
	}
	return seen
}

// warnings says what closing the session would do to unsent text in its
// prompt, nothing when the prompt is empty.
func (p voicePrompt) warnings() []string {
	switch {
	case p.unread:
		return []string{"Its prompt couldn't be read, so any unsent text in it will be lost."}
	case p.text != "":
		return []string{"It has unsent text in its prompt, which will be lost."}
	}
	return nil
}

// voiceWorkWarnings says what is not committed and pushed where s works,
// nothing when all of it is.
func (h *remoteHub) voiceWorkWarnings(ctx context.Context, s swSession) []string {
	dir, also := h.voiceWorkDir(s)
	if dir == "" {
		return []string{voiceWorkUnknown}
	}
	warns := voicePlaceWarnings(ctx, dir, voiceItself)
	for _, dir := range also {
		// A worktree that is gone has nothing left to lose.
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}
		name := stripControls(filepath.Base(dir))
		p := voicePlace{has: "The other checkout it works in, " + name + ", has", branch: "The branch of " + name + ", which it also works in,", work: "the work in " + name}
		if voiceNoCheckout(dir) {
			warns = append(warns, p.workUnknown())
			continue
		}
		warns = append(warns, voicePlaceWarnings(ctx, dir, p)...)
	}
	return warns
}

// voicePlace is how a directory where a session works is spoken of.
type voicePlace struct{ has, branch, work string }

// voiceItself is the one the session sits in.
var voiceItself = voicePlace{has: "It has", branch: "Its branch", work: "its work"}

func (p voicePlace) workUnknown() string {
	return "Whether " + p.work + " is committed and pushed couldn't be checked."
}

func (p voicePlace) pushUnknown() string {
	if p == voiceItself {
		return voicePushUnknown
	}
	return "Whether " + p.work + " is pushed couldn't be checked."
}

// voicePlaceWarnings says what is not committed and pushed in the checkout dir.
func voicePlaceWarnings(ctx context.Context, dir string, p voicePlace) []string {
	reason := gitCleanReason(ctx, dir)
	if reason != "dirty tree" {
		return voicePushWarnings(ctx, reason, p.workUnknown(), p)
	}
	// It stops at the first reason, and there may be commits to lose as well.
	return append([]string{p.has + " uncommitted changes."},
		voicePushWarnings(ctx, gitPushReason(ctx, dir), p.pushUnknown(), p)...)
}

// voicePushWarnings is a reason of gitPushReason's in words, unknown for any
// that is no answer.
func voicePushWarnings(ctx context.Context, reason, unknown string, p voicePlace) []string {
	switch {
	case reason == "":
		return nil
	case reason == "unpushed":
		return []string{p.has + " commits that aren't pushed."}
	// Out of time, git fails in the way that is taken for no upstream.
	case reason == "no upstream" && ctx.Err() == nil:
		return []string{p.branch + " has no upstream, so whether its commits are pushed is unknown."}
	}
	return []string{unknown}
}

// voiceWorkDir is the directory s works in, by its head's heartbeat, "" when
// that can't be told or is not a checkout any more. One that is gone altogether
// is left to git, which fails there. also are the others it works in.
//
// The session can have moved since: into a worktree from a main checkout that is
// clean. So an old record says nothing, and the directory must be the one that
// the transcript is filed under, or one inside it, since a session that enters a
// worktree can leave its transcript with the main checkout.
func (h *remoteHub) voiceWorkDir(s swSession) (dir string, also []string) {
	stale := time.Now().Add(-sessionRecordStale).Unix()
	for _, r := range readSessionRecords(heartbeatDirFn()) {
		// A record outlives a session that was killed, and may be of an
		// earlier one of this name.
		if r.Rec.SessionName == s.Name && r.Rec.LastSeen >= s.Created {
			if r.Rec.LastSeen < stale {
				return "", nil
			}
			// "" from an older head, whose ClaudeCwd can be the main checkout
			// of a worktree session with nothing to tell.
			dir, also = r.Rec.WorkDir, r.Rec.WorkAlso
			break
		}
	}
	if dir == "" || s.ClaudePane == "" {
		return "", nil
	}
	path, ok := h.transcriptFn(s.ClaudePane)
	filed := filepath.Base(filepath.Dir(path))
	if !ok || !slices.ContainsFunc(ancestors(dir), func(d string) bool { return claudeProjectDirName(d) == filed }) {
		return "", nil
	}
	if voiceNoCheckout(dir) {
		return "", nil
	}
	return dir, also
}

// voiceNoCheckout reports whether dir is in a worktree that was removed. That
// can leave its directory behind, and git would then answer for the main
// checkout around it.
func voiceNoCheckout(dir string) bool {
	const worktrees = "/.claude/worktrees/"
	if repo, rest, ok := strings.Cut(dir, worktrees); ok {
		name, _, _ := strings.Cut(rest, "/")
		_, err := os.Stat(filepath.Join(repo+worktrees+name, ".git"))
		return err != nil
	}
	return false
}

// findSession is the tmux ID ("$3") of the session with exactly this name. The
// refusal is "gone", or "error" when tmux did not answer.
func (h *remoteHub) findSession(ctx context.Context, name string) (sid, refused string) {
	t, refused := h.resolveVoiceTarget(ctx, "session", "="+name+":", useThing)
	if refused == "" && t.session != name {
		refused = "gone"
	}
	if refused != "" {
		return "", refused
	}
	return t.sid, ""
}

// sessionID is findSession for a caller that need not know why there is none.
func (h *remoteHub) sessionID(ctx context.Context, name string) (string, bool) {
	sid, refused := h.findSession(ctx, name)
	return sid, refused == ""
}

// sessionGone reports whether tmux says that it has no session of ID sid.
// known is false when it said neither that nor that it has one: no answer, or
// no server, proves nothing.
func (h *remoteHub) sessionGone(ctx context.Context, sid string) (gone, known bool) {
	out, err := h.tmuxFn(ctx, "has-session", "-t", sid)
	switch {
	case err != nil:
		return false, false
	case out.Exit == 0:
		return false, true
	case strings.HasPrefix(out.Err, "can't find session"):
		return true, true
	}
	return false, false
}

// sessionChanged is why the session name is not the one of ID sid any more, ""
// when it still is: "changed" when either has moved on, "gone" when both have
// gone, "error" when tmux did not answer.
func (h *remoteHub) sessionChanged(ctx context.Context, name, sid string) string {
	now, refused := h.findSession(ctx, name)
	switch {
	case refused == "gone":
		switch gone, known := h.sessionGone(ctx, sid); {
		case !known:
			return "error"
		case !gone:
			return "changed" // renamed
		}
		return "gone"
	case refused != "":
		return refused
	case now != sid:
		return "changed"
	}
	return ""
}

// runVoiceEnd asks the head of was to end its session, if it is still the
// session that was read out and no more would be lost, and waits for it to go.
func (h *remoteHub) runVoiceEnd(ctx context.Context, was swSession, sid string, prompt voicePrompt, warned []string, side voiceSide, force bool) voiceRunResult {
	// Held to the end, so that no other voice or glasses command types into a
	// prompt that is about to take /exit.
	if !h.claimPane(was) {
		return voiceRunResult{Result: "busy"}
	}
	defer h.releaseAnswer(was)

	if refused := h.checkVoiceEnd(ctx, was, sid, prompt, warned, side, force); refused != "" {
		return voiceRunResult{Result: refused}
	}
	verb := endVerbEndClean
	if force {
		verb = endVerbForce
	}
	wait, stop := context.WithTimeout(ctx, voiceEndWait)
	defer stop()
	stamp, err := h.requestEnd(wait, was.HeadPane, verb, prompt.seen(was))
	if err != nil {
		teardownLogf("remote: voice end %s: asking its head: %v", was.Name, err)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			// tmux may have taken it before it was cut off.
			return voiceRunResult{Result: "not confirmed", Note: voiceEndSilent}
		}
		return voiceRunResult{Result: "failed", Note: voiceNotAskedNote}
	}
	tick := time.NewTicker(voiceEndPoll)
	defer tick.Stop()
	note := voiceEndSilent
	for {
		gone, known := h.sessionGone(wait, sid)
		switch {
		case gone:
			h.grants.revoke(was.Name, h.nowFn())
			return voiceRunResult{Result: "ended"}
		case known:
			note = voiceStillThere
		case wait.Err() == nil:
			note = voiceEndSilent
		}
		if _, reason, ok := h.endVerdictFor(wait, was.HeadPane, stamp); ok {
			return voiceRunResult{Result: "failed", Note: reason}
		}
		select {
		case <-wait.Done():
			// Also a head from before endclean, which drops it unread.
			return voiceRunResult{Result: "not confirmed", Note: note}
		case <-tick.C:
		}
	}
}

// checkVoiceEnd is why the end that was read out is not to be carried out, ""
// when nothing has changed that he should hear first. What takes time comes
// first: /exit clears the prompt and closes a question, so those are read last,
// directly before the request, and on time of their own.
func (h *remoteHub) checkVoiceEnd(ctx context.Context, was swSession, sid string, prompt voicePrompt, warned []string, side voiceSide, force bool) string {
	var warns []string
	if force {
		now, ok := h.lookup(was.Name)
		if !ok {
			// Its work can't be looked at.
			look, cancel := context.WithTimeout(ctx, voiceEndRecheckBudget)
			defer cancel()
			if refused := h.sessionChanged(look, was.Name, sid); refused != "" {
				return refused
			}
			return "changed"
		}
		slow, cancel := context.WithTimeout(ctx, voiceEndCheckBudget)
		warns = h.endWorkWarnings(slow, now)
		cancel()
	}
	now, refused := h.checkVoiceClose(ctx, was, sid, prompt, func(s swSession) string { return voiceEndRefusal(s, force) })
	if refused != "" {
		return refused
	}
	if force {
		warns = append(warns, endStateWarnings(now)...)
	}
	warns = append(warns, h.questionWarnings(now)...)
	if voiceUnwarned(warned, warns) || side.news(h.voiceSide(now)) {
		return "changed"
	}
	return ""
}

// checkVoiceClose is the last look at a session before something closes it:
// that it is the one read out, that refuse still has nothing against it, and
// that its prompt is empty or holds what it held then. now is the session as the
// lobby has it.
func (h *remoteHub) checkVoiceClose(ctx context.Context, was swSession, sid string, prompt voicePrompt, refuse func(swSession) string) (now swSession, refused string) {
	ctx, cancel := context.WithTimeout(ctx, voiceEndRecheckBudget)
	defer cancel()
	if refused := h.sessionChanged(ctx, was.Name, sid); refused != "" {
		return now, refused
	}
	held := h.readVoicePrompt(ctx, was)
	now, ok := h.lookup(was.Name)
	if !ok || now.HeadPane != was.HeadPane {
		return now, "changed"
	}
	if refused := refuse(now); refused != "" {
		return now, refused
	}
	if held != (voicePrompt{}) && held != prompt {
		return now, "changed"
	}
	return now, ""
}

// voiceUnwarned reports whether warns has one that is not in warned, what was
// read out.
func voiceUnwarned(warned, warns []string) bool {
	return slices.ContainsFunc(warns, func(w string) bool { return !slices.Contains(warned, w) })
}
