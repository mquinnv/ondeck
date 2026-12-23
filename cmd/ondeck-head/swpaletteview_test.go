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

// With a query the list area is the sessions it matches, as the lobby's own
// rows, then the matching actions under their divider.
func TestPaletteViewShowsSessionsThenActions(t *testing.T) {
	m := palTestModel("api", "remix", "web")
	m.width = 100
	m = palType(m, "re")
	lines := palViewLines(m)
	remix := palLineOf(lines, " remix ")
	reopen := palLineOf(lines, "Reopen a closed session")
	if remix < 0 || reopen < 0 || remix > reopen {
		t.Fatalf("remix at %d, Reopen at %d, want both, remix first:\n%s", remix, reopen, strings.Join(lines, "\n"))
	}
	if a := palLineOf(lines, "── actions"); a != remix+1 {
		t.Errorf("actions divider at %d, want right under remix (%d), the one match:\n%s", a, remix, strings.Join(lines, "\n"))
	}
	if s := palLineOf(lines, "› re▌"); s != remix-1 {
		t.Errorf("search line at %d, want right above remix (%d)", s, remix)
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

// The search line shows the query with its cursor, inside w, and keeps the
// query under a dialog, which takes the cursor; a failed run's error is on the
// status line, and nothing matching is said in the list.
func TestPaletteSearchLineShowsQuery(t *testing.T) {
	m := palTestModel("api", "remix", "web")
	m = palType(m, "re")
	if got := ansi.Strip(m.searchLine(100)); got != "› re▌" {
		t.Errorf("search line %q, want the query and cursor", got)
	}
	m = palType(m, "zzz")
	if l := palViewLines(m); palLineOf(l, "no matches") != palLineOf(l, "› rezzz▌")+1 {
		t.Errorf("want no matches under the search line:\n%s", strings.Join(l, "\n"))
	}
	m.pal.err = "no client to switch"
	if l := palViewLines(m); palLineOf(l, "no client to switch") != len(l)-2 {
		t.Errorf("want the error on the status line:\n%s", strings.Join(l, "\n"))
	}
	if w := lipgloss.Width(m.searchLine(8)); w > 8 {
		t.Errorf("search line %d wide, want at most 8", w)
	}
	m = palTestModel("api", "remix", "web")
	m = palType(m, "remix")
	m, _ = palPress(m, palRight)
	if l := palViewLines(m); palLineOf(l, "› remix") != 1 || strings.Contains(l[1], "▌") {
		t.Errorf("want the query, without a cursor, under the title:\n%s", strings.Join(l, "\n"))
	}
	m = palTestModel("api", "remix", "web")
	m = palType(m, "d ci")
	if m.pal.morph == nil || !m.deferring {
		t.Fatal("d and a space opened no defer morph")
	}
	l := palViewLines(m)
	if palLineOf(l, "› d") != 1 || strings.Contains(l[1], "▌") || palLineOf(dialogLines(m), "› ci▌") != 1 {
		t.Errorf("want the query under the title and the argument in the dialog:\n%s", strings.Join(l, "\n"))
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

// What a session is blocked on shows on its row, as in the lobby, whichever
// row is highlighted.
func TestPaletteViewShowsBlocker(t *testing.T) {
	m := palTestModel("api", "remix", "web")
	m.snap.Sessions[1].Deferred = true
	m.snap.Sessions[1].DeferReason = "waiting on ci"
	m = palType(m, "remix")
	for range m.palItems() {
		lines := palViewLines(m)
		if r := palLineOf(lines, " remix "); r < 0 || !strings.Contains(lines[r+1], "waiting on ci") {
			t.Fatalf("remix's row lacks its blocker:\n%s", strings.Join(lines, "\n"))
		}
		m, _ = palPress(m, palDown)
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
