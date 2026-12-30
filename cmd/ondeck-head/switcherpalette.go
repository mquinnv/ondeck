package main

import (
	"slices"
	"sort"
	"strings"
	"unicode"
)

// The switcher is a command palette: whatever the user types narrows one list
// that holds both sessions and actions, the way Cmd+K does in most apps. The
// keys that used to be commands (n, N, j, k, digits, /) are query text now,
// so the actions they ran are rows the query finds instead: `n` turns up
// "New session" at the top. This file is the matching and the actions; the
// keys are the lobby's (swpalettekeys.go), and so is the drawing
// (swfilter.go, and swdialog.go for the dialogs).

// Fuzzy-match weights. Every matched rune scores swFuzzyHit; one that starts a
// word (or follows a lower-to-upper case change) adds swFuzzyWordStart, more
// at the very start of the text; one right after the previous match adds
// swFuzzyRun. So "nse" prefers "New session" (two word starts and a run)
// over the same letters scattered inside one word.
const (
	swFuzzyHit       = 1
	swFuzzyWordStart = 8
	swFuzzyTextStart = 4
	swFuzzyRun       = 6
)

// swFuzzyScore matches pattern against text as a case-insensitive
// subsequence, ignoring whitespace in the pattern, and scores the best
// alignment, not just the leftmost one: "sw" in "s-w swap" scores the run in
// "swap". ok=false when pattern is not a subsequence of text. An empty
// pattern matches everything with score 0.
func swFuzzyScore(pattern, text string) (score int, ok bool) {
	var p []rune
	for _, r := range pattern {
		if !unicode.IsSpace(r) {
			p = append(p, unicode.ToLower(r))
		}
	}
	if len(p) == 0 {
		return 0, true
	}
	t := []rune(text)
	if len(p) > len(t) {
		return 0, false
	}
	lower := make([]rune, len(t))
	for i, r := range t {
		lower[i] = unicode.ToLower(r)
	}
	// best[j] is the best score of the pattern so far with its last rune
	// matched at text position j; none where it cannot be.
	const none = -1 << 30
	best := make([]int, len(t))
	next := make([]int, len(t))
	for j := range best {
		best[j] = none
		if lower[j] == p[0] {
			best[j] = swFuzzyHit + swFuzzyBonus(t, j)
		}
	}
	for i := 1; i < len(p); i++ {
		// before is the best of best[0..j-2]: an earlier match with a gap.
		before := none
		for j := range t {
			next[j] = none
			if j >= 2 && best[j-2] > before {
				before = best[j-2]
			}
			if lower[j] != p[i] {
				continue
			}
			prev := before
			if j >= 1 && best[j-1] != none && best[j-1]+swFuzzyRun > prev {
				prev = best[j-1] + swFuzzyRun
			}
			if prev == none {
				continue
			}
			next[j] = prev + swFuzzyHit + swFuzzyBonus(t, j)
		}
		best, next = next, best
	}
	score = none
	for _, s := range best {
		score = max(score, s)
	}
	return score, score != none
}

// swFuzzyBonus is what matching at t[j] is worth beyond the hit itself.
func swFuzzyBonus(t []rune, j int) int {
	if j == 0 {
		return swFuzzyWordStart + swFuzzyTextStart
	}
	prev, cur := t[j-1], t[j]
	if !unicode.IsLetter(prev) && !unicode.IsDigit(prev) {
		return swFuzzyWordStart
	}
	if unicode.IsLower(prev) && unicode.IsUpper(cur) {
		return swFuzzyWordStart
	}
	return 0
}

// Session scores. A fuzzy name match is worth swNameBase plus its fuzzy
// score; a topic or last-prompt substring swTextScore, below any name match,
// so a session called what you typed outranks one that only mentions it. A
// PR number outranks everything: "311" means that PR, not a name with a 3
// and two 1s in it.
const (
	swNameBase     = 10
	swTextScore    = 5
	swPRExactScore = 1000
	swPRPrefixScr  = 900
	// swActionKeyScore is an action whose key was typed (switcherAction.keys):
	// ahead of any name match, so a session starting with x cannot take `x`
	// from End. One more letter and it is a search again.
	swActionKeyScore = 500
	// swPrefixScore is added to a fuzzy score when the query is a prefix of
	// the text or of one of its words, so "new" finds New session ahead of
	// Next waiting session, whose word starts happen to spell n-e-w.
	swPrefixScore = 200
	// swWholeWordScore is added on top when the query equals a whole word.
	swWholeWordScore = 100
)

// swWords splits text into lower-cased words on space, - _ . / an em dash and an ellipsis or ellipsis.
func swWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return strings.ContainsRune(" -_./—…", r)
	})
}

// swPrefixMatch reports whether the trimmed, case-folded query is a prefix of
// text or of any word in it.
func swPrefixMatch(query, text string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(text), q) {
		return true // a multi-word query such as "new s" prefixes the whole text
	}
	for _, w := range swWords(text) {
		if strings.HasPrefix(w, q) {
			return true
		}
	}
	return false
}

// swWholeWordMatch reports whether the trimmed, case-folded query equals a
// whole word of text.
func swWholeWordMatch(query, text string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	return q != "" && slices.Contains(swWords(text), q)
}

// swPrefixBonus is the tier bonus for query against text: swPrefixScore for a
// prefix, plus swWholeWordScore when the query is a whole word, so "pr" finds
// "Open PR in browser" ahead of "priority". 0 when query is no prefix.
func swPrefixBonus(query, text string) int {
	if !swPrefixMatch(query, text) {
		return 0
	}
	if swWholeWordMatch(query, text) {
		return swPrefixScore + swWholeWordScore
	}
	return swPrefixScore
}

// switcherSessionScore scores s against query; -1 for no match.
func switcherSessionScore(s swSession, query string) int {
	switch swFindPRRank(s.PRNumber, query) {
	case 0:
		return swPRExactScore
	case 1:
		return swPRPrefixScr
	case 3: // a bare "#": every session with a PR, none ahead of another
		return swTextScore
	}
	if f, ok := swFuzzyScore(query, s.Name); ok {
		f += swPrefixBonus(query, s.Name)
		return swNameBase + f
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q != "" && (strings.Contains(strings.ToLower(s.Topic), q) || strings.Contains(strings.ToLower(s.Prompt), q)) {
		return swTextScore
	}
	return -1
}

// switcherFilter keeps the sessions query matches, best first, the
// last-attached order standing among equals (rows come in that order). An
// empty query returns rows unchanged.
func switcherFilter(rows []swSession, query string) []swSession {
	if query == "" {
		return rows
	}
	type scored struct {
		s     swSession
		score int
	}
	var hits []scored
	for _, r := range rows {
		if sc := switcherSessionScore(r, query); sc >= 0 {
			hits = append(hits, scored{r, sc})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := make([]swSession, len(hits))
	for i, h := range hits {
		out[i] = h.s
	}
	return out
}

// switcherActionKind is what an action row does when chosen.
type switcherActionKind int

const (
	swActBack switcherActionKind = iota
	swActNew
	swActNewAccounts
	swActReopen
	swActSwitchboard
	swActConduct
	// swActEmit emits the event its arg names (switcherevents.go).
	swActEmit
	// swActStay arms the stay on the session its arg names, or cancels it
	// when the arm is already waiting (stayarm.go).
	swActStay
	// swActNext asks the lobby to move the client on to the next waiting
	// session.
	swActNext
	// swActRestart asks the lobby to restart every head.
	swActRestart
	// The lobby's own former one-letter keys, offered only in the lobby
	// (swModel.palActions): v, c, ?, q and R.
	swActPreview
	swActCompact
	swActHelp
	swActQuit
	swActReload
	// swActForget forgets the sleeper its arg names, after a confirming
	// Enter (the old X X).
	swActForget
	// The reboot restore strip's choices, offered while it shows: its old
	// r, s and x (r retries what a finished one left).
	swActRestoreAll
	swActRestorePick
	swActRestoreRetry
	swActRestoreDismiss
	// swActVoice starts the voice conductor (swvoicestart.go).
	swActVoice
)

// switcherAction is one action row: the label it shows and the words the
// query is matched against (the label among them, unless the label names
// something the query would rather find as itself: see actions).
type switcherAction struct {
	kind  switcherActionKind
	label string
	match []string
	// arg is what the action acts on, for the kinds that take one: the
	// event an Emit row emits.
	arg string
	// hint is drawn faint after the label: who an emit releases.
	hint string
	// keys are the letters that run this action in the lobby or the head.
	// A query that is exactly one of them selects the action, so the keys
	// the user already knows work here too. Case counts, as it does there:
	// d defers, D edits the blocker.
	keys string
	// wordOnly rows (Quit, Restart switchboard) are found only by their
	// exact key or by a query of two or more characters that prefixes one
	// of their match words: a stray letter must never rank them.
	wordOnly bool
}

// switcherNewActions are the actions that start or bring back a session.
func switcherNewActions() []switcherAction {
	return []switcherAction{
		{kind: swActNew, label: "New session", keys: "n", match: []string{"New session", "create", "project"}},
		{kind: swActNewAccounts, label: "New session — choose account", keys: "N", match: []string{"New session — choose account", "account"}},
		{kind: swActReopen, label: "Reopen a closed session", keys: "u", match: []string{"Reopen a closed session", "restore", "undo"}},
	}
}

// switcherLobbyActions are the actions only a live lobby carries out.
func switcherLobbyActions() []switcherAction {
	return []switcherAction{
		// Not matched on its whole label: "new session" would find it as
		// readily as New session itself.
		{kind: swActNext, label: "Next waiting session", match: []string{"Next waiting", "skip", "waiting"}},
		{kind: swActRestart, label: "Restart all heads", match: []string{"Restart all heads", "reload", "heads"}},
	}
}

// switcherConductAction is the conduct toggle, worded for the way it flips
// from a mode that is conducting (on) or not.
func switcherConductAction(on bool) switcherAction {
	label := "Resume conducting"
	if on {
		label = "Pause conducting"
	}
	return switcherAction{kind: swActConduct, label: label, match: []string{label, "conduct", "standby", "pause", "resume"}}
}

// stayAction is the stay toggle for s: armLabel while nothing is armed,
// "Cancel stay" while an arm waits for its prompt.
func (c switcherCtx) stayAction(s swSession, armLabel string) switcherAction {
	if c.stayArmed[s.HeadPane] {
		return switcherAction{kind: swActStay, label: "Cancel stay", arg: s.Name,
			match: []string{"Cancel stay", "unstay", "#stay"}}
	}
	return switcherAction{kind: swActStay, label: armLabel, arg: s.Name,
		match: []string{armLabel, "#stay", "hold", "keep"}}
}

// switcherActionScore is a's best fuzzy score over its match words, on the
// name scale so actions and sessions compare; -1 for no match. Typing
// exactly one of a's keys beats any name.
func switcherActionScore(a switcherAction, query string) int {
	if len(query) == 1 && strings.Contains(a.keys, query) {
		return swActionKeyScore
	}
	if a.wordOnly && len([]rune(strings.TrimSpace(query))) < 2 {
		return -1
	}
	best := -1
	for _, w := range a.match {
		if a.wordOnly && !swPrefixMatch(query, w) {
			continue
		}
		if f, ok := swFuzzyScore(query, w); ok {
			f += swPrefixBonus(query, w)
			best = max(best, swNameBase+f)
		}
	}
	return best
}

// switcherItem is one selectable row: a session, or an action when isAction.
type switcherItem struct {
	sess     swSession
	act      switcherAction
	isAction bool
	score    int
}

// title is the row's identity as the user reads it: a session's name or an
// action's label.
func (it switcherItem) title() string {
	if it.isAction {
		return it.act.label
	}
	return it.sess.Name
}

// key identifies the row across refreshes, so the cursor can follow it.
func (it switcherItem) key() string {
	if it.isAction {
		return "a:" + it.act.label
	}
	return "s:" + it.sess.Name
}

// switcherList is the main list for query: rows, already filtered and in
// order, then the actions and events query matches, best first. With no
// query it is the rows alone.
func switcherList(rows []swSession, query string, actions []switcherAction, events []swEvent) []switcherItem {
	var out []switcherItem
	for _, s := range rows {
		sc := 0
		if query != "" {
			sc = switcherSessionScore(s, query)
		}
		out = append(out, switcherItem{sess: s, score: sc})
	}
	if query == "" {
		return out
	}
	var acts []switcherItem
	for _, a := range actions {
		if sc := switcherActionScore(a, query); sc >= 0 {
			acts = append(acts, switcherItem{act: a, isAction: true, score: sc})
		}
	}
	acts = append(acts, switcherEventItems(query, events)...)
	sort.SliceStable(acts, func(i, j int) bool { return acts[i].score > acts[j].score })
	return append(out, acts...)
}

// switcherPanelList is a → panel's list: the session's actions, all of them
// in order with no query, else the matches best first.
func switcherPanelList(actions []switcherAction, query string) []switcherItem {
	var out []switcherItem
	for _, a := range actions {
		sc := 0
		if query != "" {
			if sc = switcherActionScore(a, query); sc < 0 {
				continue
			}
		}
		out = append(out, switcherItem{act: a, isAction: true, score: sc})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].score > out[j].score })
	return out
}

// switcherBest is where the cursor goes after the query changes: the
// highest-scoring row, the earliest among equals (so a session beats an
// action it ties with), skipping the current session, where Enter does
// nothing. 0 when nothing else is listed.
func switcherBest(items []switcherItem, current string) int {
	best, bestScore := -1, 0
	for i, it := range items {
		if !it.isAction && it.sess.Name == current {
			continue
		}
		if best < 0 || it.score > bestScore {
			best, bestScore = i, it.score
		}
	}
	return max(best, 0)
}
