package main

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// What the palette's rows are drawn with: the filtered list has the lobby's
// list area (swfilter.go), and a → list or a morph is a dialog over it
// (swdialog.go).

var swFaint = lipgloss.NewStyle().Faint(true)

// palWidth is the width the palette draws to: the pane's, or the popup's
// fallback before the first resize.
func (m swModel) palWidth() int {
	if m.width > 0 {
		return m.width
	}
	return 80
}

// previewSel is the session the preview box shows, in the lobby below any
// dialog: the highlighted session row, or, with an action highlighted or
// nothing typed, the lobby's selected row (the actions' target).
func (m swModel) previewSel() int {
	m = m.underDialog()
	if it, ok := m.palHighlighted(); ok && !it.isAction {
		for i, s := range m.snap.Sessions {
			if s.Name == it.sess.Name {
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
