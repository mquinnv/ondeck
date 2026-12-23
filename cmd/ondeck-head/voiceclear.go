package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// `voice propose clear NAME`: the unsent text in a session's prompt, read out
// and, after a yes, saved and cleared.
//
// Only C-k, C-u and Down are ever sent. In Claude Code (seen on 2.1.357, in
// vim's insert mode) C-u and C-k clear the cursor's row of the screen, back to
// its start and on to its end, also when the row is part of a longer line;
// C-u pressed again at the start goes on to the row above. Escape and C-c
// would clear faster, but can also rewind, interrupt or exit. The box is read
// before every key, so none goes to a dialog that came up meanwhile, or to
// words he has typed since.

const (
	// voiceClearSettle is how long claude gets to draw what a key did.
	voiceClearSettle = 100 * time.Millisecond
	// voiceClearedNameMax caps a session's name in a copy's file name.
	voiceClearedNameMax = 60

	voicePasteWarning = "Pasted text and images show only as placeholders, so the copy will not have what was pasted."
)

// voicePasteRe finds a placeholder in a draft without its whitespace: the box
// may have wrapped inside one.
var voicePasteRe = regexp.MustCompile(`\[(?:Pastedtext|Image|\.\.\.Truncatedtext)`)

// promptMoreRe finds the mark claude puts on a rule of the box when the draft
// has more rows than it shows: "─── ↑ 15 more ───" on the top one, with "↓" on
// the bottom one. isRuleLine does not take such a line for a rule.
var promptMoreRe = regexp.MustCompile(`^\s*─+ (?:.* )?[↑↓] \d+ more (?:.* )?─+\s*$`)

// promptDraft is the unsent text in claude's input box in a capture-pane -e
// (raw, escapes kept): every row of the box, without the "❯" and the two
// columns claude indents the rows below it by, joined by newlines. Ghost text
// is "". A line claude wrapped reads as two: the screen does not tell. ok is
// false when a dialog is up, there is no such box, or it shows only part of
// the draft.
func promptDraft(raw string) (text string, ok bool) {
	if plain := stripLines(raw); accountDialogUp(plain) || remoteDialogUp(plain) {
		return "", false
	}
	rawLines, top, bottom := promptBoxBounds(raw)
	if top < 0 || bottom-top < 2 {
		return "", false
	}
	// A marked rule is not one of the two found, so they may be an older rule
	// and the box's other one. The mark is then between or below them.
	for _, l := range rawLines[top:] {
		if promptMoreRe.MatchString(ansi.Strip(l)) {
			return "", false
		}
	}
	box := rawLines[top+1 : bottom]
	rows := make([]string, len(box))
	for i, l := range box {
		row := strings.TrimRightFunc(stripControls(ansi.Strip(l)), unicode.IsSpace)
		if i > 0 {
			rows[i] = strings.TrimPrefix(row, "  ")
			continue
		}
		// Only at the very start of the row. A "❯" further in is his own, on
		// a row under a divider that was taken for the top rule.
		row, found := strings.CutPrefix(row, "❯")
		if !found {
			return "", false
		}
		if after, found := strings.CutPrefix(row, "\u00a0"); found {
			row = after
		} else {
			row = strings.TrimPrefix(row, " ")
		}
		rows[i] = row
	}
	if ghostRows(box, rawLines[bottom+1:]) {
		return "", true
	}
	return strings.Join(rows, "\n"), true
}

var sgrRe = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// ghostRows is ghostOnly for a box of any height, since a long suggestion
// wraps: whether every character after the "❯" is dim or in the footer's muted
// colour. tmux sets a style again on each row or lets it run on from the last,
// so the style is followed from row to row.
func ghostRows(box, footer []string) bool {
	muted := strings.TrimSuffix(strings.TrimPrefix(footerMuted(footer), "\x1b["), "m")
	dim, colour, some := false, "", false
	for i, row := range box {
		at := 0
		// ghost takes the text up to the next style, and reports whether it
		// may be ghost text.
		ghost := func(end int) bool {
			text := ansi.Strip(row[at:end])
			if i == 0 && !some {
				text = strings.Replace(text, "❯", "", 1)
			}
			if strings.TrimSpace(text) == "" {
				return true
			}
			some = true
			return dim || muted != "" && colour == muted
		}
		for _, m := range sgrRe.FindAllStringSubmatchIndex(row, -1) {
			if !ghost(m[0]) {
				return false
			}
			at = m[1]
			dim, colour = sgrApply(row[m[2]:m[3]], dim, colour)
		}
		if !ghost(len(row)) {
			return false
		}
	}
	return some
}

// sgrApply is the dim flag and the text colour, as its parameters, after an
// SGR escape with these parameters.
func sgrApply(params string, dim bool, colour string) (bool, string) {
	p := strings.Split(params, ";")
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case "", "0":
			dim, colour = false, ""
		case "2":
			dim = true
		case "22":
			dim = false
		case "39":
			colour = ""
		case "38", "48", "58": // a colour of 256, or of red, green and blue
			end := i + 1
			if end < len(p) && p[end] == "5" {
				end += 2
			} else {
				end += 4
			}
			end = min(end, len(p))
			if p[i] == "38" {
				colour = strings.Join(p[i:end], ";")
			}
			i = end - 1
		default:
			if n := len(p[i]); n == 2 && (p[i][0] == '3' || p[i][0] == '9') {
				colour = p[i]
			}
		}
	}
	return dim, colour
}

// readVoiceDraft reads the unsent text of the session with exactly this name,
// "" when there is none, and which pane it is in. It refuses whatever keys
// must not be sent to.
func (h *remoteHub) readVoiceDraft(ctx context.Context, name string) (t voiceTarget, text, refused string) {
	sess, ok := h.lookup(name)
	switch {
	case ok && sess.Sleeping:
		return t, "", "asleep"
	case !ok || sess.ClaudePane == "":
		return t, "", "gone"
	case sess.Codex:
		return t, "", "unreadable" // its prompt is not claude's
	}
	if t, refused = h.resolveVoiceTarget(ctx, "pane", sess.ClaudePane, useThing); refused != "" {
		return t, "", refused
	}
	if t.session != sess.Name {
		return t, "", "gone"
	}
	// In copy mode tmux takes the keys itself, and the capture still shows
	// the box.
	mode, err := h.tmuxFn(ctx, "display-message", "-p", "-t", t.pin, "#{pane_in_mode}")
	if err != nil || mode.Exit != 0 || strings.TrimSpace(mode.Out) != "0" {
		return t, "", "unreadable"
	}
	in, err := h.gather(sess)
	if err != nil {
		teardownLogf("remote: voice reading the prompt of %s: %v", sess.Name, err)
		return t, "", "unreadable"
	}
	// The plain capture is the later of the two, so a dialog may be in it
	// alone.
	if accountDialogUp(in.Capture) || remoteDialogUp(in.Capture) {
		return t, "", "unreadable"
	}
	switch _, code := remotePromptState(in.CaptureE, in.VimMode); code {
	case "", "draft":
	default: // vim's normal mode, or no box
		return t, "", "unreadable"
	}
	if text, ok = promptDraft(in.CaptureE); !ok {
		return t, "", "unreadable"
	}
	return t, text, ""
}

// proposeClear is the "clear" kind: one session's unsent text.
func (h *remoteHub) proposeClear(ctx context.Context, args []string) (voiceDraft, string) {
	if len(args) != 1 || args[0] == "" {
		return voiceDraft{}, "bad request"
	}
	name := args[0]
	t, text, refused := h.readVoiceDraft(ctx, name)
	if refused != "" {
		return voiceDraft{}, refused
	}
	if text == "" {
		return voiceDraft{}, "empty"
	}
	rows := strings.Split(text, "\n")
	lines := []string{t.line(""), fmt.Sprintf("DRAFT %d lines", len(rows))}
	for _, r := range rows {
		lines = append(lines, "| "+r)
	}
	if voicePasteRe.MatchString(strings.Join(strings.Fields(text), "")) {
		lines = append(lines, "WARN "+voicePasteWarning)
	}
	return voiceDraft{lines: lines, run: func(ctx context.Context) voiceRunResult {
		return h.runVoiceClear(ctx, name, t, text)
	}}, ""
}

// claimPane keeps the voice and glasses answers out of a session while its
// prompt is being cleared. Unlike claimAnswer it does not mind that the
// session was answered already.
func (h *remoteHub) claimPane(sess swSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy[sess.Name] {
		return false
	}
	h.busy[sess.Name] = true
	return true
}

// runVoiceClear saves draft and clears it from the prompt of name, if the
// pane and the text are still what was read back.
func (h *remoteHub) runVoiceClear(ctx context.Context, name string, was voiceTarget, draft string) voiceRunResult {
	sess := swSession{Name: name}
	if !h.claimPane(sess) {
		return voiceRunResult{Result: "busy"}
	}
	defer h.releaseAnswer(sess)

	read := func() (text, refused string) {
		t, text, refused := h.readVoiceDraft(ctx, name)
		if refused == "" && !t.same(was) {
			refused = "changed"
		}
		return text, refused
	}
	check := func() string {
		text, refused := read()
		if refused == "" && text != draft {
			refused = "changed"
		}
		return refused
	}
	if refused := check(); refused != "" {
		return voiceRunResult{Result: refused}
	}
	path, err := saveClearedDraft(name, draft, time.Now())
	if err != nil {
		teardownLogf("remote: voice saving the draft of %s: %v", name, err)
		return voiceRunResult{Result: "failed", Note: "the copy could not be saved, so nothing was cleared"}
	}
	// Saving took time, and the first key needs the whole draft to be there.
	if refused := check(); refused != "" {
		_ = os.Remove(path) // nothing was cleared, so it is a copy of nothing
		return voiceRunResult{Result: refused}
	}

	ended := func(result, why string) *voiceRunResult {
		if why != "" {
			why += "; "
		}
		return &voiceRunResult{Result: result, Note: why + "a copy is in " + path}
	}
	sleep := h.rio(was.pane, nil).Sleep
	last := draft // what the box held when last read
	// look reads the box and says how the run ended, nil to go on.
	look := func() *voiceRunResult {
		if ctx.Err() != nil {
			return ended("not confirmed", "it took too long")
		}
		text, refused := read()
		switch {
		case refused != "":
			return ended("not confirmed", "the prompt could not be read any more")
		case text == "":
			if strings.Contains(draft, "\n") {
				return ended("cleared", "wrapped lines are saved as separate lines")
			}
			return ended("cleared", "")
		case !cutFrom(last, text):
			return ended("not confirmed", "the text changed by itself, so the rest was left")
		}
		last = text
		return nil
	}
	press := func(key string) *voiceRunResult {
		if out, err := h.tmuxFn(ctx, "send-keys", "-t", was.pin, key); err != nil || out.Exit != 0 {
			teardownLogf("remote: voice clearing %s: %s: %v %s", name, key, err, out.Err)
			return ended("not confirmed", "tmux did not take a key")
		}
		sleep(voiceClearSettle)
		return look()
	}
	for left := 3*(strings.Count(draft, "\n")+1) + 5; left > 0; left-- {
		before := last
		for _, key := range []string{"C-k", "C-u"} {
			if end := press(key); end != nil {
				return *end
			}
		}
		if last != before || !strings.Contains(last, "\n") || strings.TrimSpace(last) == "" {
			continue
		}
		// Nothing left on this row or before it, so the text is below. A
		// slow redraw looks the same, and Down in an empty prompt would
		// leave it, so look once more first.
		sleep(teardownKeyDelay)
		if end := look(); end != nil {
			return *end
		}
		if last != before {
			continue
		}
		if end := press("Down"); end != nil {
			return *end
		}
	}
	if strings.TrimSpace(last) == "" {
		return *ended("not confirmed", "only blank lines are left in the prompt")
	}
	return *ended("not confirmed", "text is still in the prompt")
}

// cutFrom reports whether now is was with at most one stretch taken out,
// which is all that a C-k and a C-u can do. Anything else is someone typing.
// Whitespace does not count: the box wraps anew as it shrinks.
func cutFrom(was, now string) bool {
	a, b := []rune(strings.Join(strings.Fields(was), "")), []rune(strings.Join(strings.Fields(now), ""))
	if len(b) > len(a) {
		return false
	}
	head := 0
	for head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	return head+tail == len(b)
}

var voiceUnsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// saveClearedDraft writes text to a new private file under the voice state
// directory, named for the time and the session, and returns its path.
func saveClearedDraft(session, text string, now time.Time) (string, error) {
	root, err := voiceStateDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "cleared")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil { // it may have been there
		return "", err
	}
	name := voiceUnsafeName.ReplaceAllString(session, "-")
	name = strings.Trim(name[:min(len(name), voiceClearedNameMax)], "-")
	if name == "" {
		name = "session"
	}
	path := filepath.Join(dir, now.Format("20060102-150405.000")+"-"+name+".txt")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}
