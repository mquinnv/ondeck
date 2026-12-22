package main

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// The switcher's blocker line: what the highlighted session is blocked on,
// drawn under the list. Under it rather than inside it, because a line that
// opened below the highlighted row would push the rows around as the cursor
// moves, and the list cannot grow to make up for it. Its room is reserved
// whenever any session has a blocker to show, so the list keeps its size
// whichever row is highlighted.

// switcherBlockerMax is the most lines one blocker may take; the rest is cut
// with an ellipsis.
const switcherBlockerMax = 3

// switcherBlockerLines is a recorded blocker wrapped to w, worded as the
// lobby's sleeper preview words it; nil for an empty one.
func switcherBlockerLines(reason string, w int) []string {
	text := blockerText(reason)
	if text == "" || w <= 0 {
		return nil
	}
	lines := strings.Split(ansi.Wrap("blocked on: "+text, w, ""), "\n")
	if len(lines) > switcherBlockerMax {
		lines = lines[:switcherBlockerMax]
		last := strings.TrimRight(lines[switcherBlockerMax-1], " ")
		lines[switcherBlockerMax-1] = ansi.Truncate(last, w-1, "") + "…"
	}
	return lines
}
