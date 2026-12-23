package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// `voice propose new PROJECT 'BRIEF'`: a new session, started the way the
// phone's New button starts one, and the brief typed into it once claude shows
// an empty prompt. When something is in the way, the brief stays under the
// proposal's ID for `voice brief ID`, which finishes the action he approved.
//
// The brief is submitted at most once and only to the session the launch
// made: that session's tmux ID is kept, since its name can pass to another.
// Nothing but the brief is ever typed, so a question on the screen stays for
// him to answer.

const (
	// voiceBriefMax caps a brief, in characters, without the sentence below.
	voiceBriefMax = 4000
	// voiceBriefRule ends every brief, and is read back with it.
	voiceBriefRule = "Stop and ask before any merge, deploy or production write."
	// voiceBriefWait is how long a new session gets to show an empty prompt,
	// and voiceBriefPoll how often it is looked at.
	voiceBriefWait = 60 * time.Second
	voiceBriefPoll = time.Second
	// bootOpLabel is what bin/ondeck has the boot screen say while the
	// project's 1Password environment waits for approval.
	bootOpLabel = "Unlocking 1Password environment"
	// voiceIdentifyTries is how often tmux is asked for the new session's ID
	// when it does not answer, voiceBriefPoll apart.
	voiceIdentifyTries = 3
	// voiceOpCheckBudget bounds the look for a 1Password wait. It is on top
	// of voiceRunBudget, and still within what the client waits.
	voiceOpCheckBudget = 3 * time.Second

	briefTmuxSilent = "tmux did not answer"
)

// voiceBrief is an approved brief on its way to a new session. Whoever holds
// the claim on it (voiceBriefs) may use its fields.
type voiceBrief struct {
	text string
	name string    // the session the launch made
	sid  string    // its tmux ID
	pane string    // its claude pane, once claude was seen there
	at   time.Time // when it was approved; never changes
	busy bool      // claimed; guarded by voiceBriefs.mu
}

// voiceBriefs holds the briefs not yet sent, by their proposal's ID. Unlike a
// proposal, one is not replaced by the next: what is in the way may itself
// take a proposal to clear. The zero value is ready to use.
type voiceBriefs struct {
	mu sync.Mutex
	m  map[string]*voiceBrief
}

// add keeps text under id, claimed by the caller.
func (bs *voiceBriefs) add(id, text string, now time.Time) *voiceBrief {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if bs.m == nil {
		bs.m = map[string]*voiceBrief{}
	}
	for k, b := range bs.m {
		if !b.busy && b.expired(now) {
			delete(bs.m, k)
		}
	}
	b := &voiceBrief{text: text, at: now.Round(0), busy: true}
	bs.m[id] = b
	return b
}

// claim gives the brief under id to one caller at a time. The refusal is
// "busy" while another has it, and "expired" for one that is unknown, sent or
// too old.
func (bs *voiceBriefs) claim(id string, now time.Time) (*voiceBrief, string) {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	b := bs.m[id]
	switch {
	case b == nil:
		return nil, "expired"
	case b.busy:
		return nil, "busy"
	case b.expired(now):
		delete(bs.m, id)
		return nil, "expired"
	}
	b.busy = true
	return b, ""
}

// release ends a claim, and forgets the brief unless it is to be kept.
func (bs *voiceBriefs) release(id string, keep bool) {
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if !keep {
		delete(bs.m, id)
	} else if b := bs.m[id]; b != nil {
		b.busy = false
	}
}

// expired is a proposal's rule (voiceProposals.liveLocked).
func (b *voiceBrief) expired(now time.Time) bool {
	age := now.Round(0).Sub(b.at)
	return age < 0 || age >= voiceProposalLife
}

// matchVoiceProjects are the projects given names: the one with exactly that
// path, or all with that name in any case. One whose name or path would not
// read back as it is written is never offered.
func matchVoiceProjects(projects []remoteProject, given string) []remoteProject {
	var out []remoteProject
	for _, p := range projects {
		if strings.ContainsFunc(p.Path, unreadableRune) {
			continue
		}
		if p.Path == given {
			return []remoteProject{p}
		}
		if strings.EqualFold(p.Name, given) {
			out = append(out, p)
		}
	}
	return out
}

func unreadableRune(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == utf8.RuneError || unicode.Is(unicode.Cf, r)
}

// voiceNewArgs is the launcher's argv for a project: launchArgs, with -w for
// a git checkout.
func voiceNewArgs(path string, git bool) []string {
	args := []string{"-n", "-d"}
	if git {
		args = append(args, "-w")
	}
	return append(args, "--", path)
}

// proposeNew is the "new" kind: a project and the brief for its new session.
func (h *remoteHub) proposeNew(_ context.Context, args []string) (voiceDraft, string) {
	if len(args) != 2 || args[0] == "" {
		return voiceDraft{}, "bad request"
	}
	// Checked as given: trimming first would hide a line break at its end.
	brief := strings.TrimSpace(args[1])
	if unsafeNudgeLabel(args[1], true) || utf8.RuneCountInString(brief) > voiceBriefMax {
		return voiceDraft{}, "bad request"
	}
	found := matchVoiceProjects(listRemoteProjects(h.projectDirs), args[0])
	var lines []string
	for _, p := range found {
		lines = append(lines, "PROJECT "+p.Name+" "+p.Path)
	}
	switch len(found) {
	case 0:
		return voiceDraft{}, "no_project"
	case 1:
	default:
		return voiceDraft{lines: lines}, "which_project"
	}
	path, git, text := found[0].Path, isGitCheckout(found[0].Path), brief+" "+voiceBriefRule
	return voiceDraft{lines: append(lines, "BRIEF "+text), run: func(ctx context.Context) voiceRunResult {
		return h.runVoiceNew(ctx, path, git, text)
	}}, ""
}

// runVoiceNew starts a session in path and gives it the brief.
func (h *remoteHub) runVoiceNew(ctx context.Context, path string, git bool, text string) voiceRunResult {
	if len(matchVoiceProjects(listRemoteProjects(h.projectDirs), path)) != 1 || isGitCheckout(path) != git {
		return voiceRunResult{Result: "changed"}
	}
	id := voiceRunID(ctx)
	// Kept from before the launch, so that a `voice brief` meanwhile hears
	// "busy" and not "expired".
	b, keep := h.briefs.add(id, text, h.nowFn()), false
	defer func() { h.briefs.release(id, keep) }()

	name, failed := h.launchVoiceNew(ctx, path, git)
	if failed != nil {
		return *failed
	}
	b.name = name
	t, found, err := h.voiceTmuxFacts(ctx, "="+name+":")
	for try := 1; err != nil && try < voiceIdentifyTries; try++ {
		h.sleepFn(voiceBriefPoll)
		t, found, err = h.voiceTmuxFacts(ctx, "="+name+":")
	}
	if err != nil || !found || t.session != name {
		// Without its ID it could not be told from a later one of its name.
		teardownLogf("remote: voice new: %s is not there after its launch: %v", name, err)
		return voiceRunResult{Result: "brief not sent", Session: name, Note: "the new session could not be found, so look before trying again"}
	}
	b.sid = t.sid
	var res voiceRunResult
	res, keep = h.deliverBrief(ctx, b)
	res.Session = name
	return res
}

// launchVoiceNew runs the launcher, unless it or the phone's New button is
// starting a session already, and returns the new session's name.
func (h *remoteHub) launchVoiceNew(ctx context.Context, path string, git bool) (string, *voiceRunResult) {
	if !h.launchMu.TryLock() {
		return "", &voiceRunResult{Result: "busy"}
	}
	defer h.launchMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, swLaunchTimeout)
	defer cancel()
	name, err := h.launchFn(ctx, voiceNewArgs(path, git))
	if err == nil {
		return name, nil
	}
	teardownLogf("remote: voice new session for %q failed: %v", path, err)
	// As in handleNew: only a launcher that never ran leaves no doubt.
	note := voiceOneLine(err.Error(), 200)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		note = "the launch timed out; a session may still have started, so look before trying again"
	case errors.Is(err, errLauncherNotRun):
		note = "the lobby " + note
	default:
		note += "; a session may still have started, so look before trying again"
	}
	return "", &voiceRunResult{Result: "failed", Note: note}
}

// deliverBrief waits for b's session to show an empty prompt and types the
// brief there. The caller holds the claim on b. keep reports that nothing was
// typed and another try may do better.
func (h *remoteHub) deliverBrief(ctx context.Context, b *voiceBrief) (res voiceRunResult, keep bool) {
	began, why := h.nowFn(), ""
	for {
		got, now := h.tryBrief(ctx, b)
		// Out of time, tmux calls fail whatever is on the screen.
		if why == "" || ctx.Err() == nil || now != briefTmuxSilent {
			why = now
		}
		switch got {
		case briefSent:
			return voiceRunResult{Result: "brief sent"}, false
		case briefTyped:
			return voiceRunResult{Result: "brief typed, not submitted"}, false
		case briefGone:
			return voiceRunResult{Result: "brief not sent", Note: why}, false
		case briefBlocked:
			return voiceRunResult{Result: "brief not sent", Note: why}, true
		}
		if waited := h.nowFn().Sub(began); ctx.Err() != nil || waited >= voiceBriefWait {
			if b.pane == "" && h.waitsForOnePassword(ctx, b.sid) {
				why = "it is waiting for 1Password to be approved"
			}
			return voiceRunResult{Result: "brief not sent", Note: fmt.Sprintf("it was not ready in %d seconds: %s", int(waited.Seconds()), why)}, true
		}
		h.sleepFn(voiceBriefPoll)
	}
}

// briefTry is how one try to type a brief ended.
type briefTry int

const (
	briefNotYet  briefTry = iota // nothing typed; it may pass by itself
	briefBlocked                 // nothing typed; a question waits for him
	briefGone                    // nothing typed, and nothing ever can be
	briefTyped                   // typed, not known to be submitted
	briefSent
)

// tryBrief looks at b's session once, and types the brief if claude shows an
// empty prompt there. why says what is in the way.
func (h *remoteHub) tryBrief(ctx context.Context, b *voiceBrief) (got briefTry, why string) {
	const (
		gone     = "the new session is gone, or is not the same any more"
		starting = "it is still starting"
		silent   = briefTmuxSilent
		tooOld   = "the brief has expired: ten minutes have passed"
	)
	if b.expired(h.nowFn()) {
		return briefGone, tooOld
	}
	t, found, err := h.voiceTmuxFacts(ctx, "="+b.name+":")
	if err != nil {
		return briefNotYet, silent
	}
	if !found || t.sid != b.sid || t.session != b.name {
		return briefGone, gone
	}
	// The lobby's list can lag: it may lack the session, or still have an
	// earlier one of its name.
	sess, ok := h.lookup(b.name)
	if !ok || sess.ClaudePane == "" || sess.Codex {
		return briefNotYet, starting
	}
	if b.pane != "" && sess.ClaudePane != b.pane {
		return briefGone, gone
	}
	if t, found, err = h.voiceTmuxFacts(ctx, sess.ClaudePane); err != nil {
		return briefNotYet, silent
	}
	if !found || t.sid != b.sid || t.pane != sess.ClaudePane {
		return briefNotYet, starting
	}
	// Keeps other answers out from the look to the last key.
	if !h.claimPane(sess) {
		return briefNotYet, "something else is being sent to it"
	}
	defer h.releaseAnswer(sess)
	in, err := h.gather(sess)
	if err != nil {
		teardownLogf("remote: voice brief: reading %s: %v", b.name, err)
		return briefNotYet, "its screen could not be read"
	}
	_, prompt := remotePromptState(in.CaptureE, in.VimMode)
	login := prompt == "unrecognized" && strings.Contains(strings.ToLower(in.Capture), "select login method")
	dialog := remoteDialogUp(in.Capture)
	// While claude boots, the lobby may take another pane for its own: a
	// shell running node. So the pane is only the brief's once it shows
	// something of claude's. An "Esc to cancel" alone can be any program's.
	known := parsePaneDialog(in.Capture).Kind
	if prompt != "unrecognized" || login || trustDialogUp(in.Capture) || accountDialogUp(in.Capture) ||
		known != dialogNone && known != dialogUnknown || dialog && t.program == swClaudeCommand {
		b.pane = t.pane
	}
	switch {
	case trustDialogUp(in.Capture):
		return briefBlocked, "it is asking whether to trust the folder"
	case accountDialogUp(in.Capture):
		return briefBlocked, "it says the session belongs to another account"
	case dialog && b.pane == "":
		return briefNotYet, starting
	case dialog:
		return briefBlocked, "it is showing a question or permission prompt"
	case login:
		return briefBlocked, "it is asking him to log in"
	// A fresh session reads Starting until its first prompt.
	case sess.State == "":
		return briefNotYet, starting
	case sess.State != "Idle" && !isBooting(sess.State) || claudeWorkingUp(in.Capture):
		return briefNotYet, "it is working, or waiting for an answer"
	case prompt == "draft":
		return briefNotYet, "there is unsent text in its prompt"
	case prompt == "vim_normal":
		return briefNotYet, "its prompt is in vim's normal mode"
	case prompt != "":
		return briefNotYet, "it shows no empty prompt yet"
	}
	// In copy mode tmux takes the keys itself, and the capture still shows
	// the prompt.
	mode, err := h.tmuxFn(ctx, "display-message", "-p", "-t", b.pane, "#{pane_in_mode}")
	if err != nil || mode.Exit != 0 {
		return briefNotYet, silent
	}
	if strings.TrimSpace(mode.Out) != "0" {
		return briefNotYet, "its screen is being scrolled"
	}
	// Looking took time, and the Mac may have slept.
	if b.expired(h.nowFn()) {
		return briefGone, tooOld
	}
	result := ""
	switch h.rio(b.pane, nil).Nudge(b.pane, b.text) {
	case nudgeSent:
		got, result = briefSent, "sent"
	case nudgeTyped:
		got, result = briefTyped, "typed"
	default: // the prompt filled in the meantime
		return briefNotYet, "its prompt was not empty"
	}
	h.noteAnswer(sess, result, &h.voice.remoteCursor)
	return got, ""
}

// waitsForOnePassword reports whether a pane of the session shows the
// launcher's 1Password wait, which runs where claude will.
// It is asked when the wait is over, so it has time of its own.
func (h *remoteHub) waitsForOnePassword(ctx context.Context, sid string) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), voiceOpCheckBudget)
	defer cancel()
	panes, err := h.tmuxFn(ctx, "list-panes", "-s", "-t", sid+":", "-F", "#{pane_id}")
	if err != nil || panes.Exit != 0 {
		return false
	}
	for _, pane := range strings.Fields(panes.Out) {
		if out, err := h.tmuxFn(ctx, "capture-pane", "-p", "-t", pane); err == nil && strings.Contains(out.Out, bootOpLabel) {
			return true
		}
	}
	return false
}

// serveVoiceBrief tries again to send an approved brief. It asks for no new
// yes: it is the rest of an action that had one.
func (h *remoteHub) serveVoiceBrief(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.ID == "" {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	b, refused := h.briefs.claim(req.ID, h.nowFn())
	if refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	defer h.beginVoiceAct()()
	keep := false
	defer func() { h.briefs.release(req.ID, keep) }()
	allowVoiceTime(w, voiceRunClientTimeout)
	// As for a run: hanging up must not stop it between text and Enter.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), voiceRunBudget)
	defer cancel()
	var res voiceRunResult
	res, keep = h.deliverBrief(ctx, b)
	teardownLogf("remote: voice brief %s to %s: %s %s", req.ID, b.name, res.Result, res.Note)
	writeVoiceRun(w, res)
}
