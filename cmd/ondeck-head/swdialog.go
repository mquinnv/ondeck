package main

import (
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The lobby's dialog: every action that needs more than its Enter (a morph,
// swmorph.go) and the → action list draw as one titled box centered over the
// lobby, which is dimmed with its search as it was. What a dialog says is
// read from the model's state, so a picker or prompt draws the same however
// it was opened.

// swDialogStyle is a dialog's border and title, brighter than the frame of
// the preview box behind it.
var swDialogStyle = lipgloss.NewStyle().Foreground(swBannerAccent(""))

// swDialog is one dialog's text.
type swDialog struct {
	title    string // the action and its target
	input    string // what is typed, without its cursor
	hasInput bool
	note     string // a warning or an error; "" for none
	rows     []string
	footer   string // the key hints
}

// swDialogOps is how one kind of dialog fills its swDialog.
type swDialogOps struct {
	title func(m swModel) string
	input func(m swModel) string // nil: nothing to type
	// rows is the list in at most h lines, the highlighted row among them.
	rows func(m swModel, w, h int) []string
	// area is the lines the list has when there is room, blank ones
	// included, so the box holds still while its input is typed. Nil for
	// swDialogRows.
	area   func(m swModel) int
	footer func(m swModel) string
}

const (
	// swDialogMaxInner is the widest a dialog's text gets.
	swDialogMaxInner = 72
	// swDialogRows is the list area of a dialog that has a list.
	swDialogRows = 10
	// swDialogMarginW and swDialogMarginH are the cells of lobby left
	// showing around the box; a pane too short to spare them gives them up.
	swDialogMarginW = 4
	swDialogMarginH = 2
	// swDialogFrameW is the cells the border and the blank column inside it
	// take from a box's width.
	swDialogFrameW = 4
)

// dialogOps is the open dialog's, the innermost when one was opened from
// another; false when none is open.
func (m swModel) dialogOps() (swDialogOps, bool) {
	switch {
	case m.pal.morph != nil:
		return swMorphOpsOf(m.pal.morph.act).dialog, true
	case m.creating:
		return swNewMorph().dialog, true
	case m.reopen != nil:
		return swMorphTable[swActReopen].dialog, true
	case m.transfer != nil:
		return swMorphTable[swActTransfer].dialog, true
	case m.deferring:
		return swDeferMorph().dialog, true
	case m.pal.panel != "":
		return swPanelDialog(), true
	}
	return swDialogOps{}, false
}

// dialog is the open dialog's text for a box inner cells wide, its list in
// at most maxRows lines (maxRows <= 0 for all of its area); false when none
// is open.
func (m swModel) dialog(inner, maxRows int) (swDialog, bool) {
	ops, ok := m.dialogOps()
	if !ok {
		return swDialog{}, false
	}
	d := swDialog{title: ops.title(m), note: m.dialogNote(), footer: ops.footer(m)}
	if ops.input != nil {
		d.input, d.hasInput = ops.input(m), true
	}
	h := swDialogRows
	if ops.area != nil {
		h = ops.area(m)
	}
	if maxRows > 0 {
		h = min(h, maxRows)
	}
	d.rows = ops.rows(m, inner, h)
	for len(d.rows) < h {
		d.rows = append(d.rows, "")
	}
	return d, true
}

// dialogNote is what stands in the open dialog's way: why its Enter was
// refused, or will be, or what a second Enter confirms.
func (m swModel) dialogNote() string {
	switch {
	case m.creating && m.newPick.maxedAsk:
		return "⚠ " + m.claude.Label(m.newPick.askAccount) + " is maxed. Enter again to launch"
	case m.sleepRefused != "":
		return "can't sleep: " + m.sleepRefused
	case m.pal.err != "":
		return m.pal.err
	case m.transfer != nil:
		return m.transfer.result
	case m.deferring && m.deferClearing && !m.deferWaking:
		// Not for one asleep: an empty line cannot undefer it either.
		if sess, ok := m.snap.session(m.deferName); ok && !sess.Sleeping {
			if why := undeferBlocked(sess.State, sess.ClaudePane); why != "" {
				return "can't send: " + why + " · enter on an empty line undefers silently"
			}
		}
	}
	return ""
}

// dialogBox is the open dialog's box, fitted to the pane; nil when none is
// open.
func (m swModel) dialogBox() []string {
	maxW, maxH := 0, 0
	if m.width > 0 {
		maxW = max(m.width-swDialogMarginW, swDialogFrameW+1)
	}
	if m.height > 0 {
		maxH = m.height
		if maxH > swDialogRows {
			maxH -= swDialogMarginH
		}
	}
	inner := swDialogInner(maxW)
	d, ok := m.dialog(inner, 0)
	if !ok {
		return nil
	}
	if over := swDialogHeight(d, inner) - maxH; maxH > 0 && over > 0 {
		// Drawn again rather than cut, so the highlighted row stays.
		d, _ = m.dialog(inner, max(len(d.rows)-over, 1))
	}
	return swDialogBox(d, maxW, maxH)
}

// swDialogInner is the cells of text across a box at most maxW wide
// (0 for no limit).
func swDialogInner(maxW int) int {
	if maxW <= 0 {
		return swDialogMaxInner
	}
	return max(min(swDialogMaxInner, maxW-swDialogFrameW), 1)
}

// swDialogNote is d's note as drawn, wrapped to inner cells.
func swDialogNote(d swDialog, inner int) []string {
	if d.note == "" {
		return nil
	}
	return strings.Split(ansi.Wrap(d.note, inner, ""), "\n")
}

// swDialogHeight is the lines d takes with its border, the blank one above
// the key hints left out.
func swDialogHeight(d swDialog, inner int) int {
	h := 2 + len(swDialogNote(d, inner)) + len(d.rows) + 1
	if d.hasInput {
		h++
	}
	return h
}

// swDialogBox draws d as a box no wider than maxW and no taller than maxH (0
// for no limit). Short of height the blank line above the key hints goes
// first, then rows, then the note, which then ends in "…"; the input and the
// key hints stay.
func swDialogBox(d swDialog, maxW, maxH int) []string {
	inner := swDialogInner(maxW)
	note, rows := swDialogNote(d, inner), d.rows
	over := 0
	if maxH > 0 {
		over = swDialogHeight(d, inner) - maxH
	}
	if over > 0 {
		cut := min(over, len(rows))
		rows = rows[:len(rows)-cut]
		if keep := max(len(note)-(over-cut), 0); keep < len(note) {
			if note = note[:keep]; keep > 0 {
				note[keep-1] = ansi.Truncate(strings.TrimRight(note[keep-1], " ")+"…", inner, "…")
			}
		}
	}
	var body []string
	if d.hasInput {
		const lead, cursor = "› ", "▌"
		body = append(body, lead+swKeepEnd(swOneLine(d.input), inner-lipgloss.Width(lead+cursor))+cursor)
	}
	for _, l := range note {
		body = append(body, swWaitStyle.Render(l))
	}
	body = append(body, rows...)
	if maxH <= 0 || over < 0 {
		body = append(body, "")
	}
	body = append(body, swFaint.Render(ansi.Truncate(d.footer, inner, "…")))
	return swBoxFrame(" "+d.title+" ", body, inner)
}

// swDimmed is a rendered view as it shows under a dialog: its text, faint
// and without its colours.
func swDimmed(view string) string {
	lines := strings.Split(ansi.Strip(view), "\n")
	for i, l := range lines {
		if l != "" {
			lines[i] = swFaint.Render(l)
		}
	}
	return strings.Join(lines, "\n")
}

// underDialog is the lobby below the open dialog: no picker, prompt or →
// list, and the search as it was. The lobby itself when none is open.
func (m swModel) underDialog() swModel {
	if _, ok := m.dialogOps(); !ok {
		return m
	}
	m.creating, m.reopen, m.transfer, m.deferring = false, nil, nil, false
	m.pal.morph = nil
	m.pal.err = "" // the dialog shows it (dialogNote)
	if m.pal.panel != "" {
		m.palClosePanel()
	}
	m.underlay = true
	return m
}

// swOneLine is s without its line breaks and tabs, which a paste may carry.
var swOneLine = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace

// swPanelDialog is the → dialog: a session's actions, narrowed by what is
// typed, under what it is blocked on. Its keys are paletteKey's.
func swPanelDialog() swDialogOps {
	blocker := func(m swModel) string {
		s, _ := m.palSession(m.pal.panel)
		if !s.Deferred && !s.Sleeping {
			return ""
		}
		return swOneLine(s.DeferReason)
	}
	return swDialogOps{
		title: func(m swModel) string { return "Actions for " + m.pal.panel },
		input: func(m swModel) string { return m.pal.query },
		rows: func(m swModel, w, h int) []string {
			var out []string
			if b := blocker(m); b != "" && h > 1 {
				out = append(out, swDeferStyle.Render(ansi.Truncate("◆ "+b, w, "…")))
			}
			items := m.palItems()
			if len(items) == 0 {
				return append(out, swFaint.Render("no actions"))
			}
			return append(out, swActionRows(items, m.pal.sel, w, h-len(out))...)
		},
		area: func(m swModel) int {
			if blocker(m) != "" {
				return swDialogRows + 1
			}
			return swDialogRows
		},
		footer: func(swModel) string { return "enter run · esc back · ↑↓ select" },
	}
}

// swActionRows is a dialog's list of actions, a window of h lines that holds
// the highlighted one.
func swActionRows(items []switcherItem, sel, w, h int) []string {
	var out []string
	first, last := swMorphWindow(len(items), sel, h)
	for i := first; i < last; i++ {
		text := items[i].act.label
		if hint := items[i].act.hint; hint != "" {
			text += "  " + swFaint.Render(hint)
		}
		out = append(out, swMorphRow(text, i == sel, w))
	}
	return out
}

// deferTitle names the defer, blocker, sleep or wake prompt that is open.
func (m swModel) deferTitle() string {
	switch {
	case m.deferWaking:
		return "Wake " + m.deferName
	case m.deferClearing:
		return "Undefer " + m.deferName
	case m.deferSleeperEdit:
		return "Edit " + m.deferName + "'s sleep blocker"
	case m.deferSleeping && m.deferUntil.open:
		return "Sleep " + m.deferName + " until"
	case m.deferSleeping:
		return "Sleep " + m.deferName
	case m.deferUntil.open:
		return "Defer " + m.deferName + " until"
	case m.deferEditing:
		return "Edit " + m.deferName + "'s blocker"
	}
	return "Defer " + m.deferName
}

// swBlockerRows is the completions a blocker prompt shows, and
// swBlockerHintRows the lines above them for its hints.
const (
	swBlockerRows     = 5
	swBlockerHintRows = 2
)

// deferArea is the open prompt's list area. What unblocked a session is free
// text: one line says so, with nothing to complete.
func (m swModel) deferArea() int {
	if m.deferClearing {
		return 1
	}
	return swBlockerHintRows + swBlockerRows
}

// blockerHint is what a blocker prompt says about its input: that it links,
// the time it waits for, on an empty line how to complete it; or, while it is
// open, the time selector.
func (m swModel) blockerHint() string {
	now := time.Now()
	if m.deferUntil.open {
		hint := m.deferUntil.when(now)
		if m.deferUntil.reason == "" {
			hint += " · type a reason"
		}
		return hint
	}
	_, link, ev := deferSubmit(m.deferInput, m.deferName, fleetFromSnapshot(m.snap.Sessions), now)
	return strings.TrimSpace(withPresetHints(promptHints(m.deferInput, link.set() || ev.set()), m.deferInput, m.deferPresets))
}

// deferFooter is the key hints of a defer, blocker, sleep or wake prompt.
func (m swModel) deferFooter() string {
	switch {
	case m.deferWaking:
		// A sleeper has no pane yet: the note waits for it (pendingWake).
		return "enter wake + undefer · esc back · an empty line undefers silently"
	case m.deferClearing:
		return "enter undefer · esc back"
	}
	keys := "enter defer · esc back"
	switch {
	case m.deferSleeping:
		keys = "enter sleep · esc back"
	case m.deferEditing:
		keys = "enter save · esc back"
	}
	if m.deferUntil.open {
		return keys + " · " + m.deferUntil.arrowKeys()
	}
	return keys + " · tab session · ^T later today · ^D date/time"
}
