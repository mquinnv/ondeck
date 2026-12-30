package main

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Standing permission: his yes, given once, for text typed at one session's
// Claude prompt until a set time. It is granted through a proposal of its own
// (`propose allow`), so only words he said after hearing it can grant it. What
// it covers is an allow-list (voiceStanding): whatever is not on it, other
// kinds of proposal included, still needs a yes each time.
//
// It is held in memory only: a lobby that restarts has none.

// voiceGrantMax is the longest a standing permission may last.
const voiceGrantMax = 12 * time.Hour

// voiceGrant is one standing permission. sid, pane and pid are what the name
// meant when he allowed it, so a later session of that name is not covered.
type voiceGrant struct {
	session        string
	sid, pane, pid string
	at, until      time.Time
	// began keeps the monotonic clock, so that setting the clock back does not
	// add time.
	began time.Time
	// typed is the text last typed under it, without spaces: a lone Enter is
	// covered only while the prompt holds that and nothing else.
	typed string
}

// voiceGrants are the standing permissions by session name. The zero value is
// ready to use.
type voiceGrants struct {
	mu      sync.Mutex
	by      map[string]voiceGrant
	revokes int // how often anything was asked to be withdrawn
}

// mark is what put needs to notice a revoke that came in between.
func (gs *voiceGrants) mark() int {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	return gs.revokes
}

// put grants g, unless something was withdrawn since mark.
func (gs *voiceGrants) put(g voiceGrant, mark int) bool {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if gs.revokes != mark {
		return false
	}
	if gs.by == nil {
		gs.by = map[string]voiceGrant{}
	}
	gs.by[g.session] = g
	return true
}

// stands reports whether g itself is still in force.
func (gs *voiceGrants) stands(g voiceGrant, now time.Time) bool {
	cur, ok := gs.live(g.session, now)
	return ok && cur.at.Equal(g.at)
}

// live returns the permission for exactly that session. One made after now
// means the clock was set back, so how long it has left is unknown.
func (gs *voiceGrants) live(session string, now time.Time) (voiceGrant, bool) {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	g, ok := gs.by[session]
	over := now.Sub(g.began) >= g.until.Sub(g.at)
	if now = now.Round(0); !ok || over || now.Before(g.at) || !now.Before(g.until) {
		delete(gs.by, session)
		return voiceGrant{}, false
	}
	return g, true
}

// list is every live permission, by name.
func (gs *voiceGrants) list(now time.Time) []voiceGrant {
	gs.mu.Lock()
	var names []string
	for n := range gs.by {
		names = append(names, n)
	}
	gs.mu.Unlock()
	slices.Sort(names)
	var out []voiceGrant
	for _, n := range names {
		if g, ok := gs.live(n, now); ok {
			out = append(out, g)
		}
	}
	return out
}

// revoke withdraws the permission for session, or all of them for "", and
// reports whether there was one.
func (gs *voiceGrants) revoke(session string, now time.Time) bool {
	gs.mu.Lock()
	gs.revokes++
	gs.mu.Unlock()
	had := false
	for _, g := range gs.list(now) {
		if session == "" || g.session == session {
			had = true
			gs.mu.Lock()
			delete(gs.by, g.session)
			gs.mu.Unlock()
		}
	}
	return had
}

// drop forgets g, if it still stands, and not one granted since.
func (gs *voiceGrants) drop(g voiceGrant) {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if cur, ok := gs.by[g.session]; ok && cur.at.Equal(g.at) {
		delete(gs.by, g.session)
	}
}

// noteTyped records what a covered run typed, if g still stands.
func (gs *voiceGrants) noteTyped(g voiceGrant, text string) {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if cur, ok := gs.by[g.session]; ok && cur.at.Equal(g.at) {
		cur.typed = voiceNoSpace(text)
		gs.by[g.session] = cur
	}
}

// voiceNoSpace is text without white space: the input box wraps lines.
func voiceNoSpace(text string) string { return strings.Join(strings.Fields(text), "") }

// parseVoiceUntil reads when a standing permission ends: a length ("90m",
// "2h") or a time ("6:30pm", "tomorrow 7am"), with or without "until". It must
// be ahead and within voiceGrantMax.
func parseVoiceUntil(text string, now time.Time) (time.Time, bool) {
	text = strings.TrimSpace(text)
	if len(text) > 6 && strings.EqualFold(text[:6], "until ") {
		text = text[6:]
	}
	var at time.Time
	if d, err := time.ParseDuration(strings.ReplaceAll(text, " ", "")); err == nil {
		at = now.Add(d)
	} else if t, ok := parseUntil(text, now); ok {
		at = t
	} else {
		return time.Time{}, false
	}
	at = at.Round(0)
	if d := at.Sub(now.Round(0)); d <= 0 || d > voiceGrantMax {
		return time.Time{}, false
	}
	return at, true
}

// voiceGrantTarget resolves the Claude pane a permission for name is bound to.
func (h *remoteHub) voiceGrantTarget(ctx context.Context, name string) (voiceTarget, string) {
	sess, ok := h.lookup(name)
	switch {
	case ok && sess.Sleeping:
		return voiceTarget{}, "asleep"
	case !ok || sess.ClaudePane == "":
		return voiceTarget{}, "gone"
	case sess.VoiceConductor || sess.Codex || name == h.fleet.lobbySession():
		return voiceTarget{}, "not_allowed"
	}
	t, refused := h.resolveVoiceTarget(ctx, "pane", sess.ClaudePane, useThing)
	switch {
	case refused != "":
		return t, refused
	case t.session != name || !voiceRunsClaude(t):
		return t, "gone"
	}
	return t, ""
}

func voiceRunsClaude(t voiceTarget) bool {
	return t.program == swClaudeCommand || t.program == swClaudeShimCommand
}

// proposeAllow is the "allow" kind: a session's name, then when it ends.
func (h *remoteHub) proposeAllow(ctx context.Context, args []string) (voiceDraft, string) {
	if len(args) < 2 || args[0] == "" {
		return voiceDraft{}, "bad request"
	}
	name, now := args[0], h.nowFn()
	until, ok := parseVoiceUntil(strings.Join(args[1:], " "), now)
	if !ok {
		return voiceDraft{}, "bad_time"
	}
	was, refused := h.voiceGrantTarget(ctx, name)
	if refused != "" {
		return voiceDraft{}, refused
	}
	shown := stripControls(name)
	lines := []string{
		fmt.Sprintf("ALLOW %s (%s) until %s, %s", shown, spokenName(shown), untilClock(until, now), untilIn(until, now)),
		"COVERS typing text and Enter at its Claude prompt, with no new yes",
		"NEVER another session, a permission prompt or question, a slash command, or ending the session",
	}
	if g, ok := h.grants.live(name, now); ok {
		lines = append(lines, "REPLACES the one until "+untilClock(g.until, now))
	}
	return voiceDraft{lines: lines, run: func(ctx context.Context) voiceRunResult {
		mark := h.grants.mark()
		t, refused := h.voiceGrantTarget(ctx, name)
		if refused != "" {
			return voiceRunResult{Result: refused}
		}
		began := h.nowFn()
		at := began.Round(0)
		if t.sid != was.sid || t.pane != was.pane || t.pid != was.pid || !at.Before(until) {
			return voiceRunResult{Result: "changed"}
		}
		if !h.grants.put(voiceGrant{session: name, sid: t.sid, pane: t.pane, pid: t.pid, at: at, until: until, began: began}, mark) {
			return voiceRunResult{Result: "changed"} // he withdrew it meanwhile
		}
		return voiceRunResult{Result: "allowed", Note: fmt.Sprintf("%s until %s", shown, untilClock(until, at))}
	}}, ""
}

// voiceStandingFn says whether his standing permission covers a proposal now.
// ok is false when none stands for its session. why is what keeps the
// proposal out of it, "" when it is covered.
type voiceStandingFn func(ctx context.Context) (g voiceGrant, why string, ok bool)

// voiceMaybeKey matches text that tmux could take for a key without -l: "C-c",
// "^C", and "0x3" or "User 4", which it takes for a character code and a user
// key whatever follows. runVoiceStanding types with -l whatever was proposed,
// but his own yes to the same command would not.
var voiceMaybeKey = regexp.MustCompile(`^(?:\^|0[xX]|[CMScms]-|(?i:user)\s*[+-]?\d)`)

// voiceReachesOut matches text about driving other sessions, or ondeck. A
// session asked to do that could do what the permission never covers.
var voiceReachesOut = regexp.MustCompile(`(?i)\btmux\b|\bondeck-head\b`)

// voiceExitWords end Claude Code when they are all there is in the prompt.
var voiceExitWords = []string{"exit", "quit", ":q", ":q!", ":wq", ":wq!"}

// voiceTyped reads c as text typed at a prompt: the text, "" for a lone Enter.
// why says what makes it anything else.
func voiceTyped(c voiceTmuxCmd) (text, why string) {
	const only = "it covers only typing text or Enter at that prompt"
	if c.name != "send-keys" || len(c.targets) != 1 || c.targets[0].flag != 't' || c.targets[0].from != "" {
		return "", only
	}
	for f, on := range c.set {
		if on && f != 't' && f != 'l' {
			return "", only
		}
	}
	words, literal := c.args[min(c.first, len(c.args)):], c.set['l']
	if n := len(words); n > 0 && !literal && words[n-1] == "Enter" {
		if words = words[:n-1]; len(words) == 0 {
			return "", ""
		}
	}
	if len(words) != 1 {
		return "", "it covers one text at a time, in one argument"
	}
	text = words[0]
	if !literal && (!strings.ContainsRune(text, ' ') || voiceMaybeKey.MatchString(text)) {
		return "", "tmux may read that as a key; type it with -l"
	}
	if strings.HasSuffix(text, `\;`) {
		text = strings.TrimSuffix(text, `\;`) + ";" // as tmux types it
	}
	switch {
	case unsafeNudgeLabel(text, true):
		return "", "it does not cover commands or control characters"
	case slices.Contains(voiceExitWords, strings.ToLower(strings.TrimSpace(text))):
		return "", "it never covers ending a session"
	case utf8.RuneCountInString(text) > voiceTextMax:
		return "", fmt.Sprintf("the text is over %d characters", voiceTextMax)
	}
	if voiceReachesOut.MatchString(text) {
		return "", "the text names tmux or ondeck-head, which reach other sessions"
	}
	if reason, ok := privilegedCommand(text); ok {
		return "", "the text names " + reason
	}
	return text, ""
}

// voiceStanding is the tmux kind's voiceStandingFn. It reads the prompt anew
// each time, and covers nothing it cannot read.
func (h *remoteHub) voiceStanding(ctx context.Context, c voiceTmuxCmd, targets []voiceTarget) (g voiceGrant, why string, ok bool) {
	for _, t := range targets {
		if g, ok = h.grants.live(t.session, h.nowFn()); ok {
			break
		}
	}
	if !ok {
		return g, "", false
	}
	text, why := voiceTyped(c)
	if why != "" {
		return g, why, true
	}
	if targets[0].pane != g.pane {
		return g, "it covers only that session's Claude prompt", true
	}
	now, refused := h.voiceGrantTarget(ctx, g.session)
	if refused != "" || now.sid != g.sid || now.pane != g.pane || now.pid != g.pid {
		return g, "that is not the session he allowed any more", true
	}
	if why := h.voiceClosingWhy(ctx, g.session); why != "" {
		return g, why, true
	}
	// With synchronize-panes on, tmux types into every pane of the window.
	sync, err := h.tmuxFn(ctx, "display-message", "-p", "-t", now.pin, "#{pane_synchronized}")
	if err != nil || sync.Exit != 0 || strings.TrimSpace(sync.Out) != "0" {
		return g, "its window may type into every pane at once", true
	}
	_, draft, refused := h.readVoiceDraft(ctx, g.session)
	switch {
	case refused != "":
		return g, "its prompt can't be read, or a dialog is up", true
	case text == "" && (draft == "" || voiceNoSpace(draft) != g.typed):
		return g, "Enter would send something that was not typed under it", true
	case text != "" && draft != "":
		return g, "its prompt already holds unsent text", true
	}
	return g, "", true
}

// voiceClosingWhy is why a permission does not cover the session name while it
// closes, "" when nothing says that it does. A wrap-up asks before it deletes
// the worktree and the branch, and that answer is always his. The lobby's list
// is as old as its last poll, so the head's own word counts too, and is needed:
// with no head to ask, nothing is covered. A head that has stopped watching a
// wrap-up (Esc or R at its pane, a new transcript) says nothing of it.
func (h *remoteHub) voiceClosingWhy(ctx context.Context, name string) string {
	const closing = "the session is wrapping up or closing, and he answers that himself"
	s, ok := h.lookup(name)
	switch {
	case !ok:
		return "that session is not in the list any more"
	case s.Closing != "":
		return closing
	}
	phase, ok := h.headPhase(ctx, s.HeadPane)
	switch {
	case !ok:
		return "whether the session is wrapping up couldn't be checked"
	case phase != "":
		return closing
	}
	return ""
}

// headPhase is the phase that the head in headPane publishes now, "" for none.
// ok is false when there is no such pane, or tmux did not answer. The pane is
// asked for its own ID, as tmux has no error for one that is gone.
func (h *remoteHub) headPhase(ctx context.Context, headPane string) (phase string, ok bool) {
	if headPane == "" {
		return "", false
	}
	out, err := h.tmuxFn(ctx, "display-message", "-p", "-t", headPane, headPhaseFormat)
	if err != nil || out.Exit != 0 {
		return "", false
	}
	pane, phase, _ := strings.Cut(strings.TrimSpace(out.Out), " ")
	return phase, pane == headPane
}

const headPhaseFormat = "#{pane_id} #{" + closingOption + "}"

// How long a covered text gets to show in the prompt before Enter.
const (
	voiceEchoPolls = 10
	voiceEchoPoll  = 200 * time.Millisecond
)

// runVoiceStanding does what c does, under g. It types the text with -l and in
// small pieces, as say does, and presses Enter only once the prompt holds
// exactly that text: a dialog that comes up meanwhile gets no Enter, nor does a
// session that began to wrap up.
func (h *remoteHub) runVoiceStanding(ctx context.Context, c voiceTmuxCmd, was []voiceTarget, g voiceGrant) voiceRunResult {
	text, why := voiceTyped(c)
	if why != "" || len(was) != 1 {
		return voiceRunResult{Result: "changed"} // never: voiceStanding covered it
	}
	sess := swSession{Name: g.session}
	if !h.claimPane(sess) {
		return voiceRunResult{Result: "busy"}
	}
	defer h.releaseAnswer(sess)
	if refused := h.checkVoiceTargets(ctx, c, was); refused != "" {
		return voiceRunResult{Result: refused}
	}
	if !h.grants.stands(g, h.nowFn()) {
		return voiceRunResult{Result: "changed"}
	}
	send := func(args []string) *voiceRunResult {
		ctx, cancel := context.WithTimeout(ctx, voiceTmuxTimeout)
		defer cancel()
		out, err := h.tmuxFn(ctx, args...)
		switch {
		case err != nil:
			return &voiceRunResult{Result: "failed", Note: voiceOneLine(err.Error(), voiceNoteMax)}
		case out.Exit != 0:
			r := voiceTmuxFailed(out)
			return &r
		}
		return nil
	}
	pin := was[0].pin
	enter := []string{"send-keys", "-t", pin, "Enter"}
	if text == "" {
		if h.voiceClosingWhy(ctx, g.session) != "" {
			return voiceRunResult{Result: "changed"}
		}
		if failed := send(enter); failed != nil {
			return *failed
		}
		return voiceRunResult{Result: "done"}
	}
	h.grants.noteTyped(g, text)
	for i, piece := range nudgePieces(text) {
		if i > 0 {
			h.sleepFn(nudgePieceGap)
			// A dialog that came up since would take the next piece for its answer.
			if _, _, refused := h.readVoiceDraft(ctx, g.session); refused != "" || !h.grants.stands(g, h.nowFn()) {
				return voiceRunResult{Result: "typed, not submitted", Note: "only part of the text went in: the prompt changed, or the permission ended"}
			}
		}
		args, _ := sendLiteralArgs(pin, piece)
		if failed := send(args); failed != nil {
			return *failed
		}
	}
	if c.set['l'] || c.args[len(c.args)-1] != "Enter" {
		return voiceRunResult{Result: "done"}
	}
	for range voiceEchoPolls {
		h.sleepFn(voiceEchoPoll)
		if !h.grants.stands(g, h.nowFn()) {
			break
		}
		t, draft, refused := h.readVoiceDraft(ctx, g.session)
		if refused != "" || t.pane != g.pane || t.pid != g.pid || voiceNoSpace(draft) != voiceNoSpace(text) {
			continue
		}
		if why := h.voiceClosingWhy(ctx, g.session); why != "" {
			return voiceRunResult{Result: "typed, not submitted", Note: why}
		}
		if failed := send(enter); failed != nil {
			return *failed
		}
		return voiceRunResult{Result: "done"}
	}
	return voiceRunResult{Result: "typed, not submitted", Note: "the prompt did not show just that text, so Enter was not pressed"}
}

// hasVoiceConductor reports whether a conductor is running.
func (h *remoteHub) hasVoiceConductor() bool {
	sessions, _ := h.fleet.remoteSnapshot()
	return slices.ContainsFunc(sessions, func(s swSession) bool { return s.VoiceConductor })
}

// voiceStandingLine is what a proposal says of the permission that stands for
// its session, "" when none does, and whether that covers it.
func voiceStandingLine(ctx context.Context, standing voiceStandingFn, now time.Time) (line string, covered bool) {
	if standing == nil {
		return "", false
	}
	g, why, ok := standing(ctx)
	switch {
	case !ok:
		return "", false
	case why != "":
		return "ASK his standing permission doesn't cover this: " + why, false
	}
	return fmt.Sprintf("STANDING no new yes needed: he allowed %s until %s", stripControls(g.session), untilClock(g.until, now)), true
}

// serveVoiceRevoke withdraws a standing permission, or all of them. It only
// ever takes away, so it needs no yes. A proposal still waiting goes too: the
// words that withdrew the permission must not pass for a yes to it.
func (h *remoteHub) serveVoiceRevoke(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		All     bool   `json:"all"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if (req.Session == "") != req.All {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	had := h.grants.revoke(req.Session, h.nowFn())
	h.proposals.drop(time.Now())
	res := "nothing allowed"
	if had {
		res = "withdrawn"
	}
	teardownLogf("remote: voice revoke %q (all %v): %s", req.Session, req.All, res)
	writeRemoteJSON(w, http.StatusOK, remoteResult{res})
}

// voiceAllowedView is GET /remote/voice/allowed.
type voiceAllowedView struct {
	Allowed []voiceAllowed `json:"allowed"`
}

type voiceAllowed struct {
	Session string    `json:"session"`
	Until   time.Time `json:"until"`
	// Idle is why it covers nothing at the moment, "" when it does.
	Idle string `json:"idle,omitempty"`
}

// serveVoiceAllowed lists the permissions that stand, also one whose session
// can't be typed to at the moment. One whose Claude has been replaced never
// covers anything again, and is dropped.
func (h *remoteHub) serveVoiceAllowed(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), voiceProposeBudget)
	defer cancel()
	v := voiceAllowedView{Allowed: []voiceAllowed{}}
	for _, g := range h.grants.list(h.nowFn()) {
		idle := ""
		switch t, refused := h.voiceGrantTarget(ctx, g.session); {
		case refused == "asleep":
			idle = "the session is asleep"
		case refused == "gone":
			idle = "its Claude can't be found"
		case refused != "":
			idle = "the session couldn't be checked"
		case t.sid != g.sid || t.pane != g.pane || t.pid != g.pid:
			h.grants.drop(g)
			continue
		}
		v.Allowed = append(v.Allowed, voiceAllowed{g.session, g.until, idle})
	}
	writeRemoteJSON(w, http.StatusOK, v)
}

// renderAllowed is one line per standing permission.
func renderAllowed(v voiceAllowedView, now time.Time) string {
	if len(v.Allowed) == 0 {
		return "NOTHING ALLOWED\n"
	}
	var b strings.Builder
	for _, a := range v.Allowed {
		name := stripControls(a.Session)
		fmt.Fprintf(&b, "ALLOWED %s (%s) until %s", name, spokenName(name), untilClock(a.Until.Local(), now))
		if a.Idle != "" {
			fmt.Fprintf(&b, ", not usable now: %s", a.Idle)
		}
		b.WriteByte('\n')
	}
	return b.String()
}
