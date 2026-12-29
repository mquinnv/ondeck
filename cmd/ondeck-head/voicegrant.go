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
	// typed is the text last typed under it, without spaces: a lone Enter is
	// covered only while the prompt holds that and nothing else.
	typed string
}

// voiceGrants are the standing permissions by session name. The zero value is
// ready to use.
type voiceGrants struct {
	mu sync.Mutex
	by map[string]voiceGrant
}

func (gs *voiceGrants) put(g voiceGrant) {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if gs.by == nil {
		gs.by = map[string]voiceGrant{}
	}
	gs.by[g.session] = g
}

// live returns the permission for exactly that session. One made after now
// means the clock was set back, so how long it has left is unknown.
func (gs *voiceGrants) live(session string, now time.Time) (voiceGrant, bool) {
	gs.mu.Lock()
	defer gs.mu.Unlock()
	g, ok := gs.by[session]
	if now = now.Round(0); !ok || now.Before(g.at) || !now.Before(g.until) {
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
		t, refused := h.voiceGrantTarget(ctx, name)
		if refused != "" {
			return voiceRunResult{Result: refused}
		}
		at := h.nowFn().Round(0)
		if t.sid != was.sid || t.pane != was.pane || t.pid != was.pid || !at.Before(until) {
			return voiceRunResult{Result: "changed"}
		}
		h.grants.put(voiceGrant{session: name, sid: t.sid, pane: t.pane, pid: t.pid, at: at, until: until})
		return voiceRunResult{Result: "allowed", Note: fmt.Sprintf("%s until %s", shown, untilClock(until, at))}
	}}, ""
}

// voiceStandingFn says whether his standing permission covers a proposal now.
// ok is false when none stands for its session. why is what keeps the
// proposal out of it, "" when it is covered.
type voiceStandingFn func(ctx context.Context) (g voiceGrant, why string, ok bool)

// voiceMaybeKey matches text that tmux could take for a key without -l: "C-c",
// "^C", and "0x3", which it reads as a character code whatever follows.
var voiceMaybeKey = regexp.MustCompile(`^(?:\^|0[xX]|[CMScms]-)`)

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

// voiceStandingLine is what a proposal says of the permission that stands for
// its session, "" when none does.
func voiceStandingLine(ctx context.Context, standing voiceStandingFn, now time.Time) string {
	if standing == nil {
		return ""
	}
	g, why, ok := standing(ctx)
	switch {
	case !ok:
		return ""
	case why != "":
		return "ASK his standing permission doesn't cover this: " + why
	}
	return fmt.Sprintf("STANDING no new yes needed: he allowed %s until %s", stripControls(g.session), untilClock(g.until, now))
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
}

func (h *remoteHub) serveVoiceAllowed(w http.ResponseWriter, _ *http.Request) {
	v := voiceAllowedView{Allowed: []voiceAllowed{}}
	for _, g := range h.grants.list(h.nowFn()) {
		v.Allowed = append(v.Allowed, voiceAllowed{g.session, g.until})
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
		fmt.Fprintf(&b, "ALLOWED %s (%s) until %s\n", name, spokenName(name), untilClock(a.Until.Local(), now))
	}
	return b.String()
}
