package main

import (
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// What the palette puts in the lobby's list area: the filtered list
// (swfilter.go) while a query is typed, or a → panel's actions, or a morph's
// rows (swmorph.go). The title, meters, preview box, status line and footer
// stay; what is typed shows on the search line above the list (searchLine).

var swFaint = lipgloss.NewStyle().Faint(true)

// palWidth is the width the palette draws to: the pane's, or the popup's
// fallback before the first resize.
func (m swModel) palWidth() int {
	if m.width > 0 {
		return m.width
	}
	return 80
}

// paletteWant is the lines the palette's list area wants at width w.
func (m swModel) paletteWant(w int) int {
	switch {
	case m.filtering():
		return m.filterWant()
	case m.pal.morph != nil:
		return len(m.morphRows(w, 0))
	}
	return max(len(m.palItems()), 1) // 1: "no actions"
}

// paletteRows is the palette's list area in at most h lines (h <= 0 for no
// cap), the highlighted row among them.
func (m swModel) paletteRows(w, h int) []string {
	switch {
	case m.filtering():
		return m.filterLines(h, time.Now())
	case m.pal.morph != nil:
		return m.morphRows(w, h)
	}
	return m.panelRows(w, h)
}

// panelRows is a → panel's actions, a window of them that holds the
// highlighted one.
func (m swModel) panelRows(w, h int) []string {
	items := m.palItems()
	if len(items) == 0 {
		return []string{swFaint.Render("no actions")}
	}
	first, last := swMorphWindow(len(items), m.pal.sel, h)
	out := make([]string, 0, last-first)
	for i := first; i < last; i++ {
		out = append(out, palRenderAction(items[i].act, i == m.pal.sel, w))
	}
	return out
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
