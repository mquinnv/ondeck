package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var palDown = tea.KeyMsg{Type: tea.KeyDown}

// palViewLines is the lobby's View as plain lines.
func palViewLines(m swModel) []string {
	return strings.Split(ansi.Strip(m.View()), "\n")
}

// palLineOf is the index of the first line containing s, -1 for none.
func palLineOf(lines []string, s string) int {
	for i, l := range lines {
		if strings.Contains(l, s) {
			return i
		}
	}
	return -1
}

// With a query the list area is the palette's: sessions first, then
// actions, each group under its label, the highlighted session ending in a
// faint →.
func TestPaletteViewShowsSessionsThenActions(t *testing.T) {
	m := palTestModel("api", "remix", "web")
	m.width = 100
	m = palType(m, "re")
	lines := palViewLines(m)
	remix := palLineOf(lines, "remix")
	reopen := palLineOf(lines, "Reopen a closed session")
	if remix < 0 || reopen < 0 || remix > reopen {
		t.Fatalf("remix at %d, Reopen at %d, want both, remix first:\n%s", remix, reopen, strings.Join(lines, "\n"))
	}
	if s := palLineOf(lines, "Sessions"); s < 0 || s > remix {
		t.Errorf("Sessions label at %d, want above remix (%d)", s, remix)
	}
	if a := palLineOf(lines, "Actions"); a < remix || a > reopen {
		t.Errorf("Actions label at %d, want between remix (%d) and Reopen (%d)", a, remix, reopen)
	}
	if !strings.HasSuffix(strings.TrimRight(lines[remix], " "), "→") {
		t.Errorf("highlighted remix row %q does not end in →", lines[remix])
	}
	// The lobby's own rows are gone: remix is the one session row.
	if s, a := palLineOf(lines, "Sessions"), palLineOf(lines, "Actions"); a-s != 2 {
		t.Errorf("Sessions at %d, Actions at %d, want remix alone between:\n%s", s, a, strings.Join(lines, "\n"))
	}
	// The header stays.
	if !strings.Contains(lines[0], "ondeck switchboard") {
		t.Errorf("first line %q, want the title", lines[0])
	}
}

// With nothing typed the lobby draws as it always did: typing and clearing
// a query leaves no trace on the screen.
func TestPaletteViewEmptyQueryIsLobby(t *testing.T) {
	m := swTestModel()
	before := m.View()
	m = palType(m, "re")
	if m.View() == before {
		t.Fatal("typing changed nothing on screen")
	}
	m, _ = palPress(m, palEsc)
	if got := m.View(); got != before {
		t.Errorf("after esc:\n%s\nwant the lobby as before:\n%s", got, before)
	}
}

// The status line shows the query with its cursor, a panel's session before
// it, and a failed run's error after it, inside w.
func TestPaletteStatusShowsQuery(t *testing.T) {
	m := palTestModel("api", "remix", "web")
	m = palType(m, "re")
	if got := ansi.Strip(m.paletteStatus(100)); !strings.HasPrefix(got, "› re▌") {
		t.Errorf("status %q, want the query and cursor", got)
	}
	m = palType(m, "zzz")
	if got := ansi.Strip(m.paletteStatus(100)); !strings.Contains(got, "no match") {
		t.Errorf("status %q, want no match", got)
	}
	m.pal.err = "no client to switch"
	if got := ansi.Strip(m.paletteStatus(100)); !strings.Contains(got, "no client to switch") {
		t.Errorf("status %q, want the error", got)
	}
	if w := lipgloss.Width(m.paletteStatus(8)); w > 8 {
		t.Errorf("status %d wide, want at most 8", w)
	}
	m = palTestModel("api", "remix", "web")
	m = palType(m, "remix")
	m, _ = palPress(m, palRight)
	if got := ansi.Strip(m.paletteStatus(100)); !strings.HasPrefix(got, "remix › ▌") {
		t.Errorf("panel status %q, want remix › ▌", got)
	}
	// The status line is drawn in the View.
	if l := palViewLines(m); palLineOf(l, "remix › ▌") < 0 {
		t.Errorf("View lacks the panel's status line:\n%s", strings.Join(l, "\n"))
	}
}

// The preview box follows the highlighted session row, and stays on the
// lobby's selected row (the actions' target) when an action is highlighted.
func TestPalettePreviewFollowsHighlight(t *testing.T) {
	m := swPreviewModel() // api %2, web %5, scratch none; sel api
	m = palType(m, "web")
	if got := m.selectedPane(); got != "%5" {
		t.Errorf("pane %q with web highlighted, want %%5", got)
	}
	if !m.previewInFlight {
		t.Error("highlighting web requested no capture")
	}
	lines := palViewLines(m)
	if i := palLineOf(lines, "┌"); i < 0 || !strings.Contains(lines[i], "web") {
		t.Errorf("preview box title not web:\n%s", strings.Join(lines, "\n"))
	}
	m, _ = palPress(m, palEsc)
	m = palType(m, "reopen")
	if it, ok := m.palHighlighted(); !ok || !it.isAction {
		t.Fatalf("highlight %+v, want an action", it)
	}
	if got := m.selectedPane(); got != "%2" {
		t.Errorf("pane %q with an action highlighted, want api's %%2", got)
	}
}

// What the highlighted session is blocked on shows under the rows.
func TestPaletteViewShowsBlocker(t *testing.T) {
	m := palTestModel("api", "remix", "web")
	m.snap.Sessions[1].Deferred = true
	m.snap.Sessions[1].DeferReason = "waiting on ci"
	m = palType(m, "remix")
	lines := palViewLines(m)
	b, r := palLineOf(lines, "blocked on: waiting on ci"), palLineOf(lines, "remix")
	if b < 0 || b < r {
		t.Errorf("blocker at %d, remix at %d, want the blocker under it:\n%s", b, r, strings.Join(lines, "\n"))
	}
}

// However short the pane, the palette's view fits it with the highlight
// on screen.
func TestPaletteViewFitsHeight(t *testing.T) {
	for _, h := range []int{12, 16, 24, 40} {
		m := palTestModel("api", "remix", "web")
		m.height = h
		m = palType(m, "e")
		for range 6 {
			m, _ = palPress(m, palDown)
		}
		lines := palViewLines(m)
		if len(lines) > h {
			t.Errorf("height %d: %d lines:\n%s", h, len(lines), strings.Join(lines, "\n"))
		}
		it, _ := m.palHighlighted()
		if palLineOf(lines, it.title()) < 0 {
			t.Errorf("height %d: highlighted %q off screen:\n%s", h, it.title(), strings.Join(lines, "\n"))
		}
	}
}
