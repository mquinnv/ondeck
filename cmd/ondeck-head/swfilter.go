package main

import (
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The lobby's list while a query is typed: the sessions it matches, drawn as
// the lobby's own rows in the lobby's own order (View's sessionLines), then
// the matching actions under a divider. The actions keep their place below
// however many sessions match; the sessions scroll in the room above them.

// swActionRowsMax is the most action rows drawn at once.
const swActionRowsMax = 5

// swFilterMinSessions is the lines the sessions keep before the actions
// give up any of theirs: one two-line row and the "more" line.
const swFilterMinSessions = 3

// swFilteredFleet is the sessions of all that query matches, in lobby order.
// The families are arranged again over what is left, so no tree line leads to
// a hidden row: a child whose parent does not match is a top-level row in
// its own group. From is kept from all, where it means the parent is gone,
// not hidden. It returns a new slice and leaves the input alone.
func swFilteredFleet(all []swSession, query string) []swSession {
	var hits []swSession
	from := map[string]string{}
	for _, s := range all {
		if switcherSessionScore(s, query) >= 0 {
			hits = append(hits, s)
			from[s.Name] = s.From
		}
	}
	out := swArrangeFamilies(hits)
	for i := range out {
		out[i].From = from[out[i].Name]
	}
	return out
}

// filtering reports whether the list area is the filtered list: a query is
// typed, and no → panel or morph has the area instead.
func (m swModel) filtering() bool {
	return m.pal.query != "" && m.pal.panel == "" && m.pal.morph == nil
}

// filterSplit is palItems parted into its sessions and its actions, with the
// highlighted one's index in each, -1 in the other.
func (m swModel) filterSplit() (sessions []swSession, acts []switcherAction, selSess, selAct int) {
	selSess, selAct = -1, -1
	for i, it := range m.palItems() {
		if it.isAction {
			if i == m.pal.sel {
				selAct = len(acts)
			}
			acts = append(acts, it.act)
			continue
		}
		if i == m.pal.sel {
			selSess = len(sessions)
		}
		sessions = append(sessions, it.sess)
	}
	return sessions, acts, selSess, selAct
}

// swActionBlock is the lines n matching actions take when there is room: the
// divider and up to swActionRowsMax of them.
func swActionBlock(n int) int {
	if n == 0 {
		return 0
	}
	return 1 + min(n, swActionRowsMax)
}

// filterWant is the lines the filtered list needs to show every session it
// matches.
func (m swModel) filterWant() int {
	sessions, acts, _, _ := m.filterSplit()
	_, want := m.sessionRows(sessions)
	return max(want+swActionBlock(len(acts)), 1) // 1: "no matches"
}

// filterLines is the filtered list in at most h lines (h <= 0 for no cap).
// Short of room the sessions are windowed around the highlighted one, from
// the top while an action is highlighted, and only once they are down to
// swFilterMinSessions lines does the actions block shrink. The highlighted
// row is always drawn, on a pane too short for both lists alone.
func (m swModel) filterLines(h int, now time.Time) []string {
	sessions, acts, selSess, selAct := m.filterSplit()
	if len(sessions)+len(acts) == 0 {
		return []string{swFaint.Render("no matches")}
	}
	rows, want := m.sessionRows(sessions)
	room, block := want, swActionBlock(len(acts))
	if h > 0 && want+block > h {
		block = min(block, max(h-min(want, swFilterMinSessions), 0))
		if block <= 1 {
			// No room for the divider and a row: the highlighted action
			// alone, or no actions.
			block = 0
			if selAct >= 0 {
				block = 1
			}
		}
		room = min(want, h-block)
	}
	out := m.filterSessionLines(sessions, rows, room, selSess, now)
	n := block
	if block > 1 {
		out = append(out, m.dividerLine(swActionsDividerLabel))
		n--
	}
	first := max(selAct-n+1, 0)
	for i := first; i < first+n; i++ {
		out = append(out, palRenderAction(acts[i], i == selAct, m.palWidth()))
	}
	return out
}

// filterSessionLines is the filtered sessions in room lines, rows being each
// one's line count and sel the highlighted one, -1 for none.
func (m swModel) filterSessionLines(sessions []swSession, rows []int, room, sel int, now time.Time) []string {
	if room <= 0 {
		return nil
	}
	total := 0
	for _, r := range rows {
		total += r
	}
	start, end, budget := 0, len(rows), total
	more := ""
	if total > room {
		// A line goes to saying what is off screen, unless that would leave
		// less than a whole row.
		budget = room
		if room >= swFilterMinSessions {
			budget--
		}
		start, end = swListWindow(rows, budget, sel, 0)
		if budget < room {
			more = swMoreText(start, len(rows)-end)
		}
	}
	cols := m.rowCols()
	var out []string
	for i := start; i < end; i++ {
		lines := m.sessionLines(sessions, i, sel, cols, now)
		// One row taller than the whole budget: its divider goes first, then
		// its detail line.
		if len(lines) > budget && swDividerAt(sessions, i) != "" {
			lines = lines[1:]
		}
		out = append(out, lines[:min(len(lines), budget)]...)
	}
	if more != "" {
		out = append(out, m.moreLine(more))
	}
	return out
}

// searchLine is the line under the title and meters that everything typed
// in the lobby goes to: the query with its cursor, a → panel's session
// before it, or a morph's own line. Always exactly one line, cut to w when
// w > 0; a query too long for it gives up its start, so the end being typed
// stays in view.
func (m swModel) searchLine(w int) string {
	// A paste may carry line breaks and tabs.
	oneLine := strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace
	var s string
	if m.pal.morph != nil {
		s = oneLine(m.morphStatus())
	} else {
		lead := "› "
		if m.pal.panel != "" {
			lead = m.pal.panel + " › "
		}
		query := oneLine(m.pal.query)
		if w > 0 {
			query = swKeepEnd(query, w-lipgloss.Width(lead+"▌"))
		}
		s = lead + query + "▌"
		if !m.pal.active() {
			s += swFaint.Render(" search sessions and actions")
		}
	}
	if w > 0 {
		s = clipLine(s, w)
	}
	return s
}

// swKeepEnd cuts the start off s, an ellipsis in its place, when it is wider
// than w cells.
func swKeepEnd(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	if w < 1 {
		return ""
	}
	// A cut inside a wide rune may leave a cell too many: cut on until it
	// fits.
	for cut := lipgloss.Width(s) - w + 1; ; cut++ {
		if out := "…" + ansi.TruncateLeft(s, cut, ""); lipgloss.Width(out) <= w {
			return out
		}
	}
}
