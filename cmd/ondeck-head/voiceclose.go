package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// `voice propose close NAME...`: End session for one or more sessions, on one
// yes. That yes is to a list, so nothing on the list may need a word of its
// own: only a session whose wrap-up was proved clean, and that has nothing to
// warn of, is on it. Any other is left out, with the reason, and the rest go
// on. `propose end` is there for one with something to warn of. Each is ended as
// `propose end` does it, looked at once more by itself and then by its own head.

const (
	voiceCloseLine = "CLOSE their wrap-ups finished clean; this closes "
	// voiceCloseSome is a run that ended some sessions, while others are still
	// open or not confirmed.
	voiceCloseSome = "not all ended"
)

// voiceCloseItem is one session on the list, as it was read out.
type voiceCloseItem struct {
	sess swSession
	sid  string
}

// proposeClose is the "close" kind: the names of one or more sessions.
func (h *remoteHub) proposeClose(ctx context.Context, args []string) (voiceDraft, string) {
	if len(args) == 0 || slices.ContainsFunc(args, func(a string) bool { return a == "" || strings.HasPrefix(a, "-") }) {
		return voiceDraft{}, "bad request"
	}
	var names []string
	for _, a := range args {
		if !slices.Contains(names, a) {
			names = append(names, a)
		}
	}
	var items []voiceCloseItem
	var lines, left []string
	refused := ""
	for _, name := range names {
		it, no, why := h.voiceCloseItem(ctx, name)
		if no != "" {
			if refused != "" && refused != no {
				no = "not_ready" // no one word fits them all
			}
			refused = no
			name = stripControls(name)
			left = append(left, fmt.Sprintf("LEFT OUT %s (%s): %s", name, spokenName(name), why))
			continue
		}
		items = append(items, it)
		lines = append(lines, voiceTargetLine(it.sess))
	}
	if len(items) == 0 {
		return voiceDraft{lines: left}, refused
	}
	n := "1 session"
	if len(items) > 1 {
		n = fmt.Sprintf("%d sessions", len(items))
	}
	return voiceDraft{lines: slices.Concat(lines, []string{voiceCloseLine + n}, left), run: func(ctx context.Context) voiceRunResult {
		return h.runVoiceClose(ctx, items)
	}}, ""
}

// voiceCloseItem is the session name when it may be on the list. When not,
// refused is the word for it and why says it.
func (h *remoteHub) voiceCloseItem(ctx context.Context, name string) (it voiceCloseItem, refused, why string) {
	s, ok := h.lookup(name)
	if !ok {
		return it, "gone", voiceCloseWhy("gone")
	}
	if refused = voiceEndRefusal(s, false); refused == "not_ready" {
		return it, refused, h.voiceNotClean(s)
	}
	sid := ""
	if refused == "" {
		sid, refused = h.voiceSessionOf(ctx, s)
	}
	switch refused {
	case "":
	case "changed": // there is no read-back yet
		return it, refused, "it has changed; check with list"
	case "gone": // the lobby still lists it, and tmux may only have failed to answer
		return it, refused, "tmux doesn't find it; check with list"
	default:
		return it, refused, voiceCloseWhy(refused)
	}
	if holds := slices.Concat(h.readVoicePrompt(ctx, s).holds(), h.questionWarnings(s), h.voiceSide(s).holds()); len(holds) > 0 {
		return it, "not_ready", strings.Join(holds, " ")
	}
	return voiceCloseItem{sess: s, sid: sid}, "", ""
}

// holds is warnings for a session that stays open, and so loses nothing.
func (p voicePrompt) holds() []string {
	switch {
	case p.unread:
		return []string{"Its prompt couldn't be read."}
	case p.text != "":
		return []string{"It has unsent text in its prompt."}
	}
	return nil
}

// holds is warnings for a session that stays open, and so loses nothing.
func (v voiceSide) holds() []string {
	said := voiceSide{questions: v.questions}.warnings()
	switch n := len(v.messages); {
	case n == 1:
		said = append(said, "A message from the phone is still waiting to go to it.")
	case n > 1:
		said = append(said, fmt.Sprintf("%d messages from the phone are still waiting to go to it.", n))
	}
	return said
}

// voiceNotClean says why the wrap-up of s doesn't count as finished and clean.
func (h *remoteHub) voiceNotClean(s swSession) string {
	switch {
	case s.Closing == "":
		return "it has not been wrapped up"
	case s.Closing == "ready" && !s.ClosingUnchecked: // but not at rest
		return "it is " + stripControls(spokenState(s.State))
	}
	return h.voiceClosing(s)
}

// voiceCloseWhy is a refusal in words, for a list that has no room for a table.
func voiceCloseWhy(refused string) string {
	switch refused {
	case "gone":
		return "there is no session of that name"
	case "asleep":
		return "it is asleep"
	case "desk":
		return "it can only be closed at the desk"
	case "changed":
		return "something new came up since the read-back"
	case "not_ready":
		return "it is at work again, or its wrap-up is not finished and clean any more"
	case "busy":
		return "something else is being sent there"
	}
	return "it could not be checked"
}

// runVoiceClose ends every session on the list that is still as it was read
// out. They go side by side: each may take voiceEndWait, and all of it must fit
// in voiceRunBudget. One that is gone already is closed, though not by this, and
// is named apart; with nothing else on the list the run is refused as "gone".
func (h *remoteHub) runVoiceClose(ctx context.Context, items []voiceCloseItem) voiceRunResult {
	results := make([]voiceRunResult, len(items))
	var wg sync.WaitGroup
	for i, it := range items {
		wg.Go(func() {
			results[i] = h.runVoiceEnd(ctx, it.sess, it.sid, voicePrompt{}, nil, voiceSide{}, false)
			switch results[i].Result {
			case "ended", "not confirmed", "error", "gone":
				return
			}
			// It may have gone while it was looked at, and is not open then.
			look, cancel := context.WithTimeout(ctx, tmuxCallTimeout)
			defer cancel()
			switch gone, known := h.sessionGone(look, it.sid); {
			case gone:
				results[i].Result = "gone"
			case !known && results[i].Result == "changed": // or only unanswered
				results[i].Result = "error"
			}
		})
	}
	wg.Wait()

	var ended, open, unsure, gone []string
	for i, r := range results {
		name := stripControls(items[i].sess.Name)
		switch {
		case r.Result == "ended":
			ended = append(ended, name)
		case r.Result == "not confirmed":
			unsure = append(unsure, fmt.Sprintf("%s (%s)", name, r.Note))
		case r.Result == "error": // it may be gone or not
			unsure = append(unsure, fmt.Sprintf("%s (%s)", name, voiceCloseWhy(r.Result)))
		case r.Result == "gone":
			gone = append(gone, name)
		case r.Result == "failed":
			open = append(open, fmt.Sprintf("%s (%s)", name, r.Note))
		default:
			open = append(open, fmt.Sprintf("%s (%s)", name, voiceCloseWhy(r.Result)))
		}
	}
	done := len(open)+len(unsure) == 0
	if len(gone) == len(items) {
		return voiceRunResult{Result: "gone"}
	}
	endedWord := "ended "
	if done {
		endedWord = "" // the result says it
	}
	var parts []string
	for _, p := range []struct {
		what  string
		names []string
	}{{endedWord, ended}, {"still open: ", open}, {"not confirmed: ", unsure}, {"already gone: ", gone}} {
		if len(p.names) > 0 {
			parts = append(parts, p.what+strings.Join(p.names, ", "))
		}
	}
	res := voiceRunResult{Result: voiceCloseSome, Note: strings.Join(parts, "; ")}
	switch {
	case done:
		res.Result = "ended"
	case len(ended) > 0:
	case len(unsure) > 0:
		res.Result = "not confirmed"
	default:
		res.Result = "failed"
	}
	return res
}
