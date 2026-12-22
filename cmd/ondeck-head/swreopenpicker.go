package main

import (
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The lobby's "undo close session" picker (`u`): the recently closed
// sessions of every project, newest first; enter reopens one through the
// launcher (swReopenCmd). m.reopen != nil means the picker is open and holds
// the conductor, the poll-driven restart and the preview off, like m.creating.

// swReopenPicker is the picker's state; nil on the model means closed.
type swReopenPicker struct {
	recs []loadedRecord
	// query narrows recs to the rows shown (shown), typed in the dialog;
	// "" shows them all. cursor indexes the shown rows.
	query  string
	cursor int
}

// filterLiveClosed drops closed records whose conversation is live in a pane
// right now (liveIDs): reopening one would run the same conversation twice.
func filterLiveClosed(recs []loadedRecord, liveIDs map[string]bool) []loadedRecord {
	var out []loadedRecord
	for _, r := range recs {
		if r.Rec.SessionID != "" && liveIDs[r.Rec.SessionID] {
			continue
		}
		out = append(out, r)
	}
	return out
}

// shown is the records the query matches, in order: its words each found,
// case-insensitive, in the session's name, project dir or topic.
func (p *swReopenPicker) shown() []loadedRecord {
	words := strings.Fields(strings.ToLower(p.query))
	if len(words) == 0 {
		return p.recs
	}
	var out []loadedRecord
	for _, r := range p.recs {
		hay := strings.ToLower(r.Rec.SessionName + " " + filepath.Base(r.Rec.LaunchDir) + " " + r.Rec.Topic)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, r)
		}
	}
	return out
}

// openReopenPicker reads the closed records and opens the picker on them.
func (m *swModel) openReopenPicker(now time.Time) {
	var panes []string
	for _, s := range m.snap.Sessions {
		if s.ClaudePane != "" {
			panes = append(panes, s.ClaudePane)
		}
	}
	recs := filterLiveClosed(readClosedRecords(closedDirFn(), now), liveSessionIDs(paneMapDir(), panes, 0))
	m.reopen = &swReopenPicker{recs: recs}
}

// reopenKey handles keys while the picker is open.
func (m swModel) reopenKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	p := m.reopen
	switch msg.String() {
	case "ctrl+c", "esc", "u", "q":
		m.reopen = nil
	case "j", "down":
		if p.cursor < len(p.shown())-1 {
			p.cursor++
		}
	case "k", "up":
		if p.cursor > 0 {
			p.cursor--
		}
	case "enter":
		return m.reopenAt(p.cursor)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		// The switcher's digit shortcut: the n-th row, without moving there.
		return m.reopenAt(int(msg.String()[0] - '1'))
	}
	return m, nil
}

// reopenAt closes the picker and reopens its i-th shown record; out of
// range is a no-op that leaves the picker open.
func (m swModel) reopenAt(i int) (swModel, tea.Cmd) {
	recs := m.reopen.shown()
	if i < 0 || i >= len(recs) {
		return m, nil
	}
	rec := recs[i]
	live := map[string]bool{}
	for _, s := range m.snap.Sessions {
		live[s.Name] = true
	}
	m.reopen = nil
	m.createBusy = true
	m.reopenBusy = true
	m.createErr = ""
	m.createErrReopen = false
	return m, swReopenCmd(rec, m.claude, live)
}

// swReopenRecText is a closed record's text: the session, its project dir, its topic and how long ago it closed.
func swReopenRecText(r loadedRecord, now time.Time) string {
	l := r.Rec.SessionName + "  " + filepath.Base(r.Rec.LaunchDir)
	if r.Rec.Topic != "" {
		l += "  " + r.Rec.Topic
	}
	return l + "  closed " + swSleepAge(now.Sub(time.Unix(r.Rec.ClosedAt, 0))) + " ago"
}

// swBoxFrame draws a dialog's border around body, its title in it and each
// line fitted to inner cells, a blank column on either side.
func swBoxFrame(title string, body []string, inner int) []string {
	w := inner + 2
	title = ansi.Truncate(title, w, "…")
	bar := swDialogStyle.Render("│")
	out := []string{swDialogStyle.Render("┌") + swDialogStyle.Bold(true).Render(title) +
		swDialogStyle.Render(strings.Repeat("─", max(w-ansi.StringWidth(title), 0))+"┐")}
	for _, l := range body {
		l = ansi.Truncate(l, inner, "…")
		if pad := inner - ansi.StringWidth(l); pad > 0 {
			l += strings.Repeat(" ", pad)
		}
		out = append(out, bar+" "+l+"\x1b[0m "+bar)
	}
	return append(out, swDialogStyle.Render("└"+strings.Repeat("─", w)+"┘"))
}

// swOverlayCenter draws box centered over base (a rendered screen of width
// x height cells), keeping base's cells on either side of each box line.
func swOverlayCenter(base string, box []string, width, height int) string {
	lines := strings.Split(base, "\n")
	for len(lines) < height {
		lines = append(lines, "")
	}
	if height > 0 {
		// A lobby taller than its pane would push the box's top off it.
		lines = lines[:height]
	}
	boxW := 0
	for _, l := range box {
		boxW = max(boxW, ansi.StringWidth(l))
	}
	x := max((width-boxW)/2, 0)
	y := max((len(lines)-len(box))/2, 0)
	if height > 0 {
		y = max((height-len(box))/2, 0)
	}
	for i, bl := range box {
		row := y + i
		if row >= len(lines) {
			lines = append(lines, "")
		}
		under := lines[row]
		left := ansi.Truncate(under, x, "")
		if pad := x - ansi.StringWidth(left); pad > 0 {
			left += strings.Repeat(" ", pad)
		}
		right := ""
		if room := ansi.StringWidth(under) - (x + boxW); room > 0 {
			// A cut inside a wide rune leaves a cell too many: cut on, and
			// fill the gap.
			right = ansi.TruncateLeft(under, x+boxW, "")
			for cut := x + boxW + 1; ansi.StringWidth(right) > room; cut++ {
				right = ansi.TruncateLeft(under, cut, "")
			}
			right = strings.Repeat(" ", room-ansi.StringWidth(right)) + right
		}
		lines[row] = left + "\x1b[0m" + bl + "\x1b[0m" + right
	}
	return strings.Join(lines, "\n")
}
