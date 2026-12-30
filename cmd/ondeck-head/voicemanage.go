package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// `voice propose sleep` and `voice propose transfer` close a session here, and
// so need his yes. `voice wake`, `defer`, `undefer` and `priority` lose nothing
// and do not. Each does what the lobby's own key does.

// voiceTransferWait is how long a run waits for its transfer before it says
// that it is still going. It counts from the start of the run, and must fit in
// voiceRunBudget. A variable for the tests.
var voiceTransferWait = 80 * time.Second

// voiceTransferActLimit is how long a transfer may hold off the lobby's restart,
// which would lose its outcome and voice's claim on the session: longer than
// swTransferRun lets one take.
const voiceTransferActLimit = swTransferTimeout + 30*time.Second

// voiceSleepWait is how long a run waits for the lobby's answer to a sleep, and
// voiceSleepActLimit how long the session is held for one that comes later.
// Variables for the tests.
var (
	voiceSleepWait     = remoteDeferTimeout
	voiceSleepActLimit = 2 * time.Minute
)

const voiceSleepLate = "the lobby did not answer in time; check the list before retrying"

// voicePrioritySettle is how long the lobby's list may still be without a
// priority mark that was just set: a poll or two, with room to spare.
const voicePrioritySettle = 15 * time.Second

// voiceUndeferNote: the lobby clears a sleeper's defer only once it is up.
const voiceUndeferNote = "its defer clears in a moment"

const (
	voiceSleepLine    = "SLEEP this closes the session; it can be woken later"
	voiceTransferLine = "TRANSFER to %s; this closes the session here and carries it on there"
)

// voiceNamed finds the session a command names. The conductor's own is never
// one to act on.
func (h *remoteHub) voiceNamed(name string) (s swSession, refused string) {
	if name == "" {
		return s, "bad request"
	}
	s, ok := h.lookup(name)
	switch {
	case !ok:
		return s, "gone"
	case s.VoiceConductor:
		return s, "desk"
	}
	return s, ""
}

// voiceReason is a blocker as the phone takes one, on one line, or the refusal.
func voiceReason(text string) (reason, refused string) {
	switch {
	case hasControlRunes(text):
		return "", "unsafe"
	case len([]rune(text)) > remoteDeferReasonMaxRunes:
		return "", "long"
	}
	return sanitizeDeferReason(text), ""
}

// proposeSleep is the "sleep" kind: one session, and maybe a reason.
func (h *remoteHub) proposeSleep(ctx context.Context, args []string) (voiceDraft, string) {
	if len(args) != 1 && len(args) != 2 {
		return voiceDraft{}, "bad request"
	}
	s, refused := h.voiceNamed(args[0])
	if refused == "" {
		refused = voiceSleepRefusal(s)
	}
	reason := ""
	if refused == "" && len(args) == 2 {
		reason, refused = voiceReason(args[1])
	}
	if refused != "" {
		return voiceDraft{}, refused
	}
	sid, refused := h.voiceSessionOf(ctx, s)
	if refused != "" {
		return voiceDraft{}, refused
	}
	lines := []string{voiceTargetLine(s), voiceSleepLine}
	now := h.nowFn()
	reason, when, timed := voiceUntil(reason, now)
	if reason != "" {
		lines = append(lines, "REASON "+stripControls(reason))
	}
	var warns []string
	if when != "" && !timed {
		warns = []string{"Its reason has " + when + "."}
	}
	prompt := h.readVoicePrompt(ctx, s)
	return voiceDraft{lines: voiceWarnLines(lines, append(warns, prompt.warnings()...)), run: func(ctx context.Context) voiceRunResult {
		return h.runVoiceSleep(ctx, s, sid, reason, prompt)
	}}, ""
}

// voiceUntil reads a blocker for a time it waits for. With one, the time comes
// back in it with its date, so that it stays what was said whenever the blocker
// is read again, and when says it. A blocker that starts with "until" and has
// none is only text, and when says that.
func voiceUntil(reason string, now time.Time) (dated, when string, timed bool) {
	if at, why, ok := untilInText(reason, now); ok {
		return joinUntil(at.Format("Mon Jan 2 3:04 PM"), why), "until " + untilClock(at, now) + ", " + untilIn(at, now), true
	}
	if _, _, ok := cutUntil(reason); ok {
		return reason, "no time that could be read, so it won't end by itself", false
	}
	return reason, "", false
}

// voiceSleepRefusal is why s may not sleep now, "" when it may. The lobby
// judges again.
func voiceSleepRefusal(s swSession) string {
	switch {
	case s.VoiceConductor:
		return "desk"
	case s.Sleeping:
		return "asleep"
	case sleepRefusal(s.State) != "":
		return "busy"
	}
	return ""
}

func (h *remoteHub) runVoiceSleep(ctx context.Context, was swSession, sid, reason string, prompt voicePrompt) voiceRunResult {
	if !h.claimPane(was) {
		return voiceRunResult{Result: "busy"}
	}
	release := sync.OnceFunc(func() { h.releaseAnswer(was) })
	held := false // for longer than the run
	defer func() {
		if !held {
			release()
		}
	}()
	h.mu.Lock()
	sleep := h.sleepSessionFn
	h.mu.Unlock()
	if sleep == nil {
		return voiceRunResult{Result: "error"}
	}
	now, refused := h.checkVoiceClose(ctx, was, sid, prompt, voiceSleepRefusal)
	if refused != "" {
		return voiceRunResult{Result: refused}
	}
	if reason == "" && now.Deferred {
		// The lobby's prompt starts from the blocker there is. An empty one
		// would wipe it.
		reason = sanitizeDeferReason(now.DeferReason)
	}
	// A lobby that is late still carries it out. Until it has answered, voice
	// must not type into the session or close it.
	done := make(chan error, 1)
	acted := h.beginVoiceActFor(voiceSleepActLimit)
	limit := time.AfterFunc(voiceSleepActLimit, release)
	held = true
	go func() {
		err := sleep(was.Name, reason, false)
		limit.Stop()
		release()
		acted()
		if err == nil {
			h.grants.revoke(was.Name, h.nowFn())
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return voiceLobbyFailure(err)
		}
	case <-time.After(voiceSleepWait):
		return voiceRunResult{Result: "not confirmed", Note: voiceSleepLate}
	}
	// The lobby does not report a kill that failed.
	look, cancel := context.WithTimeout(ctx, tmuxCallTimeout)
	defer cancel()
	switch gone, known := h.sessionGone(look, sid); {
	case gone:
		return voiceRunResult{Result: "asleep now"}
	case known:
		return voiceRunResult{Result: "not confirmed", Note: voiceStillThere}
	}
	return voiceRunResult{Result: "not confirmed", Note: voiceEndSilent}
}

// voiceLobbyFailure is how a sleep or a wake that the lobby answered with err
// ended. After a timeout it may still happen.
func voiceLobbyFailure(err error) voiceRunResult {
	var le *remoteLobbyError
	if errors.As(err, &le) && le.code == "timeout" {
		return voiceRunResult{Result: "not confirmed", Note: le.msg}
	}
	return voiceRunResult{Result: "failed", Note: err.Error()}
}

// proposeTransfer is the "transfer" kind: one session and the account it goes
// to, or codex.
func (h *remoteHub) proposeTransfer(ctx context.Context, args []string) (voiceDraft, string) {
	// `ondeck transfer` would read a name that starts with a dash as a flag,
	// and what follows it as the session.
	if len(args) != 2 || strings.HasPrefix(args[0], "-") {
		return voiceDraft{}, "bad request"
	}
	s, refused := h.voiceNamed(args[0])
	if refused == "" {
		refused = voiceTransferRefusal(s)
	}
	if refused != "" {
		return voiceDraft{}, refused
	}
	choice, choices := h.voiceTransferChoice(s, args[1])
	if choice == "" {
		var lines []string
		for _, c := range choices {
			lines = append(lines, "ACCOUNT "+swTransferLabel(c))
		}
		return voiceDraft{lines: lines}, "which_account"
	}
	sid, refused := h.voiceSessionOf(ctx, s)
	if refused != "" {
		return voiceDraft{}, refused
	}
	lines := []string{voiceTargetLine(s), fmt.Sprintf(voiceTransferLine, args[1])}
	prompt := h.readVoicePrompt(ctx, s)
	// On another account it is the same Claude session, and the phone keeps
	// what it holds for it. Codex starts a new one.
	var side voiceSide
	if choice == codexChoice {
		side = h.voiceSide(s)
	}
	warns := slices.Concat(voiceStateWarnings(s), prompt.warnings(), side.warnings())
	return voiceDraft{lines: voiceWarnLines(lines, warns), run: func(ctx context.Context) voiceRunResult {
		return h.runVoiceTransfer(ctx, s, sid, args[1], prompt, side)
	}}, ""
}

// voiceTransferRefusal is why s can't be transferred, "" when it can as far as
// the lobby's list tells. A busy one can, as at the desk, after a warning.
func voiceTransferRefusal(s swSession) string {
	switch {
	case s.VoiceConductor:
		return "desk"
	case s.Sleeping:
		return "asleep"
	case s.Codex:
		return "codex"
	}
	return ""
}

// voiceTransferChoice is the target that account names for s, "" when it names
// none of choices.
func (h *remoteHub) voiceTransferChoice(s swSession, account string) (choice string, choices []string) {
	choices = swTransferChoices(h.claude, h.claude.SessionAccount(s.Account))
	if i := slices.IndexFunc(choices, func(c string) bool { return swTransferLabel(c) == account }); i >= 0 {
		choice = choices[i]
	}
	return choice, choices
}

// runVoiceTransfer transfers was, if it is still what was read out, and waits
// for it as long as a run may. The transfer itself has no part in ctx: it goes
// on whatever becomes of the run.
func (h *remoteHub) runVoiceTransfer(ctx context.Context, was swSession, sid, account string, prompt voicePrompt, side voiceSide) voiceRunResult {
	ctx, stop := context.WithTimeout(ctx, voiceTransferWait)
	defer stop()
	if !h.claimPane(was) {
		return voiceRunResult{Result: "busy"}
	}
	now, refused := h.checkVoiceClose(ctx, was, sid, prompt, voiceTransferRefusal)
	choice := ""
	if refused == "" {
		choice, _ = h.voiceTransferChoice(now, account)
		// It is on that account by now, or doing what he was not told of.
		if choice == "" || voiceStateNews(was, now) || choice == codexChoice && side.news(h.voiceSide(now)) {
			refused = "changed"
		}
	}
	if refused != "" {
		h.releaseAnswer(was)
		return voiceRunResult{Result: refused}
	}
	codex := choice == codexChoice
	if codex {
		choice = ""
	}
	done := make(chan voiceRunResult, 1)
	acted := h.beginVoiceActFor(voiceTransferActLimit)
	// Held until the transfer is over, not only the run, so that voice does
	// not type into the session or close it meanwhile. One started anywhere
	// else is refused by the transfer's own record (beginInFlight).
	go func() {
		line, err := h.transferFn(was.Name, choice, codex, "")
		res := voiceTransferResult(line, err)
		if res.Result == "transferred" {
			h.grants.revoke(was.Name, h.nowFn())
		}
		teardownLogf("remote: voice transfer of %s to %s: %s %s", was.Name, account, res.Result, res.Note)
		h.releaseAnswer(was)
		acted()
		done <- res
	}()
	select {
	case res := <-done:
		return res
	case <-ctx.Done():
		return voiceRunResult{Result: "started"}
	}
}

// voiceStateNews reports whether now is in a state that the one read out, was,
// did not warn of. A turn goes from thinking to a tool and back all the time,
// and is one thing to cut off.
func voiceStateNews(was, now swSession) bool {
	return voiceUnwarned(voiceStateWarnings(was), voiceStateWarnings(now)) && !(voiceInTurn(was.State) && voiceInTurn(now.State))
}

// voiceInTurn reports whether a published state is that of a turn in progress.
func voiceInTurn(state string) bool {
	kind, _, _ := strings.Cut(state, ":")
	return kind == "Thinking" || kind == "Tool" || kind == "Compacting"
}

// voiceTransferResult is how a transfer ended (swTransferResult). With both a
// line and an error it was moved, and something after that failed.
func voiceTransferResult(line string, err error) voiceRunResult {
	switch {
	case err == nil:
		return voiceRunResult{Result: "transferred", Note: line}
	case line != "":
		return voiceRunResult{Result: "transferred", Note: line + ", but " + err.Error()}
	}
	return voiceRunResult{Result: "failed", Note: err.Error()}
}

func (h *remoteHub) serveVoiceWake(w http.ResponseWriter, r *http.Request) {
	h.serveVoiceSession(w, r, "wake", h.voiceWake)
}

func (h *remoteHub) serveVoiceUndefer(w http.ResponseWriter, r *http.Request) {
	h.serveVoiceSession(w, r, "undefer", h.voiceUndefer)
}

// serveVoiceSession answers a request that names one session and may wake it.
func (h *remoteHub) serveVoiceSession(w http.ResponseWriter, r *http.Request, what string, do func(ctx context.Context, s swSession) voiceRunResult) {
	var req remoteSessionReq
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	s, refused := h.voiceNamed(req.Session)
	if refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	allowVoiceTime(w, remoteWakeWriteDeadline)
	res := do(r.Context(), s)
	teardownLogf("remote: voice %s %s: %s %s", what, req.Session, res.Result, res.Note)
	writeVoiceRun(w, res)
}

func (h *remoteHub) voiceWake(_ context.Context, s swSession) voiceRunResult {
	if !s.Sleeping {
		return voiceRunResult{Result: "awake"}
	}
	return h.wakeSleeper(s, false)
}

// wakeSleeper has the lobby wake s, and with undefer clear its defer.
func (h *remoteHub) wakeSleeper(s swSession, undefer bool) voiceRunResult {
	h.mu.Lock()
	wake := h.wakeSessionFn
	h.mu.Unlock()
	if wake == nil {
		return voiceRunResult{Result: "error"}
	}
	defer h.beginVoiceAct()()
	if err := wake(s.Name, "", undefer); err != nil {
		return voiceLobbyFailure(err)
	}
	return voiceRunResult{Result: "woken"}
}

// voiceUndefer clears the defer of s and tells the session nothing. A sleeper
// can only lose its defer by waking.
func (h *remoteHub) voiceUndefer(ctx context.Context, s swSession) voiceRunResult {
	switch {
	case s.Sleeping:
		res := h.wakeSleeper(s, true)
		if res.Result == "woken" {
			res.Note = voiceUndeferNote
		}
		return res
	case !s.Deferred:
		return voiceRunResult{Result: "not_deferred"}
	}
	return h.voiceMark(ctx, s, "undeferred", deferArgs(swDeferTarget(s), false, ""))
}

// voiceMark writes a mark of the session s with one tmux command, and says
// done once tmux has taken it.
func (h *remoteHub) voiceMark(ctx context.Context, s swSession, done string, args []string) voiceRunResult {
	ctx, cancel := context.WithTimeout(ctx, tmuxCallTimeout)
	defer cancel()
	out, err := h.tmuxFn(ctx, args...)
	noteTmuxWrite()
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		// tmux may have taken it before it was cut off.
		return voiceRunResult{Result: "not confirmed", Note: briefTmuxSilent}
	case err != nil || out.Exit != 0:
		teardownLogf("remote: voice marking %s: %v, exit status %d: %s", s.Name, err, out.Exit, strings.TrimSpace(out.Err))
		return voiceRunResult{Result: "failed", Note: voiceNotAskedNote}
	}
	return voiceRunResult{Result: done}
}

// serveVoiceDefer defers a session with a reason, read as the phone's defer
// reads it (remoteDeferArgs), or voiceDeferReason without one. Without one, a
// session that is deferred already keeps what it waits on.
func (h *remoteHub) serveVoiceDefer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		Reason  string `json:"reason"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	s, refused := h.voiceNamed(req.Session)
	if refused == "" && s.Sleeping {
		refused = "asleep" // no tmux session to hold the mark
	}
	reason := ""
	if refused == "" {
		reason, refused = voiceReason(req.Reason)
	}
	if refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	target, now := swDeferTarget(s), h.nowFn()
	_, when, _ := voiceUntil(reason, now)
	var args []string
	switch {
	case reason != "":
		args = remoteDeferArgs(target, true, reason, now)
	case s.Deferred:
		// Only the mark, as it is: the lobby's list may be a poll old, and
		// the defer gone since.
		value, _ := sleepEditMark(s)
		args = []string{"set-option", "-t", target, deferOption, value}
	default:
		args = remoteDeferArgs(target, true, voiceDeferReason, now)
	}
	res := h.voiceMark(r.Context(), s, "deferred", args)
	if res.Result == "deferred" {
		res.Note = when
		h.mu.Lock()
		h.voice.release(s.Name)
		h.mu.Unlock()
	}
	teardownLogf("remote: voice defer %s: %s %s", s.Name, res.Result, res.Note)
	writeVoiceRun(w, res)
}

// serveVoicePriority puts a session first in line, or with off takes it out.
func (h *remoteHub) serveVoicePriority(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		Off     bool   `json:"off"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	s, refused := h.voiceNamed(req.Session)
	if refused == "" && s.Sleeping {
		refused = "asleep" // it has no place in the queue
	}
	if refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	res := h.voicePriority(r.Context(), s, !req.Off)
	teardownLogf("remote: voice priority=%v for %s: %s %s", !req.Off, s.Name, res.Result, res.Note)
	writeVoiceRun(w, res)
}

// voicePriority sets or clears the priority mark of s as his own: without
// voiceDeskOption, which would let voice take it back.
func (h *remoteHub) voicePriority(ctx context.Context, s swSession, on bool) voiceRunResult {
	target, done := swDeferTarget(s), "not first in line"
	if on {
		done = "first in line"
	}
	h.markMu.Lock()
	defer h.markMu.Unlock()
	res := h.voiceMark(ctx, s, done, append(priorityArgs(target, on), ";", "set-option", "-t", target, "-u", voiceDeskOption))
	switch {
	case res.Result == "failed": // nothing changed
	case on:
		h.askedFirst[s.Name] = time.Now()
	default:
		delete(h.askedFirst, s.Name)
	}
	return res
}

// voicePriorityHis reports whether he had voice put the session name first so
// recently that the lobby's list may not show it yet, and may still show
// voice's own mark there. The caller holds markMu.
func (h *remoteHub) voicePriorityHis(name string) bool {
	at, ok := h.askedFirst[name]
	if ok && time.Since(at) >= voicePrioritySettle {
		delete(h.askedFirst, name)
		return false
	}
	return ok
}
