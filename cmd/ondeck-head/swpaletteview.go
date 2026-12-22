package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The palette as the lobby draws it. While a query is typed or a → panel is
// open, the list area holds the palette's rows instead of the lobby's:
// sessions, then actions, each under a faint label, drawn as the Cmd+S
// popup drew them, with what the highlighted session is blocked on under
// them. The title, meters, preview box, status line and footer stay; the
// status line carries the query.
//
// The row helpers here are shared with the popup (switchertui.go) until it
// goes.

// switcherCols is the layout one render's rows share. prW is the PR column's
// width, 0 when it is not drawn; nameW is the width names pad to so the
// column lines up, used only with it.
type switcherCols struct{ nameW, prW int }

var swFaint = lipgloss.NewStyle().Faint(true)

// palWidth is the width the palette draws to: the pane's, or the popup's
// fallback before the first resize.
func (m swModel) palWidth() int {
	if m.width > 0 {
		return m.width
	}
	return 80
}

// paletteStatus is the status line while the palette is active: the query
// with its cursor (a panel's session before it), then a failed run's error,
// or "no match" when nothing does. Cut to w when w > 0.
func (m swModel) paletteStatus(w int) string {
	lead := "› "
	if m.pal.panel != "" {
		lead = m.pal.panel + " › "
	}
	s := lead + m.pal.query + "▌"
	if m.pal.morph != nil {
		s = m.morphStatus()
	}
	switch {
	case m.pal.err != "":
		s += "  " + swWaitStyle.Render(m.pal.err)
	case m.pal.morph == nil && len(m.palItems()) == 0:
		s += swWaitStyle.Render("  no match")
	}
	if w > 0 {
		s = ansi.Truncate(s, w, "…")
	}
	return s
}

// paletteBody is the palette's rows at width w, group labels included, and
// the line the highlighted row is on.
func (m swModel) paletteBody(w int, now time.Time) (body []string, selLine int) {
	items := m.palItems()
	if len(items) == 0 {
		msg := "no matches"
		if m.pal.panel != "" {
			msg = "no actions"
		}
		return []string{swFaint.Render(msg)}, 0
	}
	cols := m.columns(now, w)
	for i, it := range items {
		if m.pal.panel == "" && (i == 0 || it.isAction != items[i-1].isAction) {
			label := "Sessions"
			if it.isAction {
				label = "Actions"
			}
			body = append(body, swFaint.Render(label))
		}
		if i == m.pal.sel {
			selLine = len(body)
		}
		if it.isAction {
			body = append(body, m.renderAction(it.act, i == m.pal.sel, w))
		} else {
			body = append(body, m.renderRow(i, it.sess, i == m.pal.sel, now, w, cols))
		}
	}
	return body, selLine
}

// paletteWant is the lines the palette's list area wants at width w: its
// rows and the blocker area.
func (m swModel) paletteWant(w int) int {
	if m.pal.morph != nil {
		return len(m.morphRows(w, 0))
	}
	body, _ := m.paletteBody(w, time.Now())
	return len(body) + len(m.palBlockerArea(w))
}

// paletteRows is the palette's list area in at most h lines (h <= 0 for no
// cap): a window of rows that holds the highlighted one, then the blocker
// area, which gives way when the rows do not all fit and it would leave
// fewer than three of them.
func (m swModel) paletteRows(w, h int) []string {
	if m.pal.morph != nil {
		return m.morphRows(w, h)
	}
	body, selLine := m.paletteBody(w, time.Now())
	blocker := m.palBlockerArea(w)
	if h > 0 && len(body)+len(blocker) > h && h-len(blocker) < 3 {
		blocker = nil
	}
	first, last := 0, len(body)
	if h > 0 {
		budget := max(h-len(blocker), 1)
		if last > budget {
			first = max(selLine-budget+1, 0)
			last = first + budget
		}
	}
	out := make([]string, 0, last-first+len(blocker))
	out = append(out, body[first:last]...)
	return append(out, blocker...)
}

// previewSel is the session the preview box shows: the highlighted session
// row, the → panel's session, or, with an action highlighted or no palette,
// the lobby's selected row (the actions' target).
func (m swModel) previewSel() int {
	name := m.pal.panel
	if name == "" {
		if it, ok := m.palHighlighted(); ok && !it.isAction {
			name = it.sess.Name
		}
	}
	if name != "" {
		for i, s := range m.snap.Sessions {
			if s.Name == name {
				return i
			}
		}
	}
	return m.sel
}

// palBlocker is the named session's blocker: a deferred session's, or a
// sleeper's from its record. "" for none.
func (m swModel) palBlocker(name string) string {
	if s, ok := m.palSession(name); ok && (s.Deferred || s.Sleeping) {
		return s.DeferReason
	}
	return ""
}

// palSelectedBlocker is the blocker for the highlighted row: the session's
// own, or, on an action about one session (its → panel, its per-session
// actions), that session's.
func (m swModel) palSelectedBlocker() string {
	if m.pal.panel != "" {
		return m.palBlocker(m.pal.panel)
	}
	it, ok := m.palHighlighted()
	switch {
	case !ok:
		return ""
	case !it.isAction:
		return m.palBlocker(it.sess.Name)
	case it.act.kind >= swActPriority || it.act.kind == swActStay:
		return m.palBlocker(it.act.arg) // these kinds' arg is a session
	}
	return ""
}

// palBlockerArea is the blocker area as the popup drew it: a blank line and
// room for the longest blocker any session has, always that tall so the
// rows hold still as the highlight moves; nil when none has one.
func (m swModel) palBlockerArea(w int) []string {
	n := 0
	for _, s := range m.snap.Sessions {
		n = max(n, len(switcherBlockerLines(m.palBlocker(s.Name), w)))
	}
	if n == 0 {
		return nil
	}
	out := make([]string, n+1)
	for i, l := range switcherBlockerLines(m.palSelectedBlocker(), w) {
		out[i+1] = swDeferStyle.Render(l)
	}
	return out
}

// columns lays out the palette's PR column over the whole fleet.
func (m swModel) columns(now time.Time, w int) switcherCols {
	return palColumns(m.snap.Sessions, func(s swSession) string { return s.Name }, now, w)
}

// renderRow draws palette session row i. The lobby is never a row, so no
// row is "(here)".
func (m swModel) renderRow(i int, s swSession, selected bool, now time.Time, w int, cols switcherCols) string {
	return palRenderRow(i, s, s.Name, false, selected, now, w, cols)
}

// renderAction draws a palette action row.
func (m swModel) renderAction(a switcherAction, selected bool, w int) string {
	return palRenderAction(a, selected, w)
}

// palRenderAction draws an action row, its label lined up with the session
// names above it and its hint faint.
func palRenderAction(a switcherAction, selected bool, w int) string {
	// bar, digit column, emoji cell, space: as a session row's lead.
	text := " " + "  " + swPad("›", emojiCellW) + " " + a.label
	if a.hint != "" {
		text += "  " + swFaint.Render(a.hint)
	}
	line := ansi.Truncate(text, w, "…")
	if selected {
		return swHighlightRow(line, w)
	}
	return line
}

// switcherStateAge is a row's state cell: the lobby's state text, the defer
// mark, and how long it has been in that state.
func switcherStateAge(s swSession, now time.Time) string {
	return switcherStateCell(s, now, false)
}

// switcherStateCell is switcherStateAge with the defer mark optionally
// coloured; the width is the same either way. A sleeper's is the lobby's
// "asleep" cell.
func switcherStateCell(s swSession, now time.Time, colorDefer bool) string {
	if s.Sleeping {
		text, _ := swRowState(s, now, false)
		return text
	}
	state := swStateText(s.State)
	if mark := switcherDeferMark(s); mark != "" {
		if colorDefer {
			mark = swDeferStyle.Render(mark)
		}
		state += " " + mark
	}
	if !s.Since.IsZero() {
		state += " " + formatDuration(now.Sub(s.Since))
	}
	return state
}

// switcherDeferMark is the defer word a row's state cell carries, "" for none.
func switcherDeferMark(s swSession) string {
	switch {
	case s.Deferred && s.DeferWait:
		return "WAIT"
	case s.Deferred:
		return "DEFER"
	}
	return ""
}

// palColumns lays out the PR column for w-wide rows: after the name, as in
// the lobby, and as wide as the widest PR cell (swPRCellText). It is
// fleet-wide, over all and not just the filtered sessions, so the column
// does not shift while the user types. It takes no room when no session has
// a PR, and it is dropped whole, not cut, when with it the longest name and
// state would no longer fit: those say which session a row is, the PR only
// helps. name is a row's name as drawn.
func palColumns(all []swSession, name func(swSession) string, now time.Time, w int) switcherCols {
	var c switcherCols
	stateW := 0
	for _, s := range all {
		c.prW = max(c.prW, lipgloss.Width(swPRCellText(s)))
		c.nameW = max(c.nameW, lipgloss.Width(name(s)))
		stateW = max(stateW, lipgloss.Width(switcherStateAge(s, now)))
	}
	// bar, digit and space, emoji, space, name, PR column, gap, state
	if c.prW == 0 || 1+2+emojiCellW+1+c.nameW+1+c.prW+2+stateW > w {
		return switcherCols{}
	}
	return c
}

// palRenderRow draws session row i (its digit when i < 9) at width w. name
// is the name as drawn; here dims the row whole, as the popup drew the
// session its client was on.
func palRenderRow(i int, s swSession, name string, here, selected bool, now time.Time, w int, cols switcherCols) string {
	num := "  "
	if i < 9 {
		num = fmt.Sprintf("%d ", i+1)
	}
	detail := s.Topic
	if detail == "" {
		detail = s.Prompt
	}
	// Plain-text prefix first so truncation by display width is exact; the bar
	// is styled separately because it carries the project color.
	lead := num + emojiCell(s.Emoji) + " "
	// The defer mark takes the lobby's defer colour, so a parked row stands
	// out here as it does there. The current row stays plain: it is dimmed
	// whole, and a styled span would end the dimming early.
	rest := "  " + switcherStateCell(s, now, !here)
	if detail != "" {
		rest += "  " + detail
	}
	text := lead + name + rest
	bar := swNameStyle(s.Color, false).Render("▌")
	if cols.prW > 0 {
		// The PR cell keeps its colours, so the dimmed current row is
		// dimmed around it; ansi.Truncate keeps the styles it cuts through.
		pre, post := lead+swPad(name, cols.nameW)+" ", rest
		if here {
			pre, post = swFaint.Render(pre), swFaint.Render(post)
		}
		line := bar + ansi.Truncate(pre+swPRCell(s, cols.prW)+post, w-1, "…")
		if selected {
			return swHighlightRow(switcherArrowHint(line, w), w)
		}
		return line
	}
	text = ansi.Truncate(text, w-1, "…")
	line := bar + text
	if here {
		line = bar + swFaint.Render(text)
	}
	if selected {
		return swHighlightRow(switcherArrowHint(line, w), w)
	}
	return line
}

// switcherArrowHint ends a highlighted session row with a faint → at the
// right edge, the sign that → opens its actions. The row is cut to make
// room when it would reach the arrow.
func switcherArrowHint(line string, w int) string {
	if w < 4 {
		return line
	}
	if lipgloss.Width(line) > w-3 {
		line = ansi.Truncate(line, w-3, "…")
	}
	return line + strings.Repeat(" ", w-2-lipgloss.Width(line)) + swFaint.Render("→")
}
