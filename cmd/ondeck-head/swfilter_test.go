package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// swAssertWidth fails on any line of raw wider than the pane.
func swAssertWidth(t *testing.T, m swModel, raw string) {
	t.Helper()
	for _, l := range strings.Split(raw, "\n") {
		if w := lipgloss.Width(l); w > m.width {
			t.Errorf("line %d wide, want at most %d: %q", w, m.width, ansi.Strip(l))
		}
	}
}

// Filtering keeps the lobby's order; the best match is highlighted wherever
// it falls in it.
func TestFilteredFleetKeepsLobbyOrder(t *testing.T) {
	m := palTestModel("zeta-api", "mid", "api")
	if got := swNames(swFilteredFleet(m.snap.Sessions, "api")); !slices.Equal(got, []string{"zeta-api", "api"}) {
		t.Errorf("api = %v, want zeta-api, api", got)
	}
	m = palType(m, "api")
	if got := palSelected(m); got != "api" {
		t.Errorf("selected %q, want api", got)
	}
}

// Tree lines are redrawn over what is left: a child whose parent is hidden
// is a top-level row, without the tag of a session whose parent is gone.
func TestFilteredFleetOrphanLosesTreeLines(t *testing.T) {
	fleet := swArrangeFamilies([]swSession{
		fam("root", 1, "", 0), fam("kid-a", 2, "root", 1), fam("kid-b", 3, "root", 1), fam("kid-lost", 4, "gone", 9),
	})
	before := slices.Clone(fleet)
	got := swFilteredFleet(fleet, "kid")
	if n := swNames(got); !slices.Equal(n, []string{"kid-a", "kid-b", "kid-lost"}) {
		t.Fatalf("kid = %v", n)
	}
	for _, s := range got[:2] {
		if s.TreePrefix != "" || s.DetailPrefix != "" || s.From != "" {
			t.Errorf("%s: tree %q detail %q from %q, want none", s.Name, s.TreePrefix, s.DetailPrefix, s.From)
		}
	}
	if got[2].From != "gone" {
		t.Errorf("kid-lost from %q, want its own tag kept", got[2].From)
	}
	if !slices.Equal(fleet, before) {
		t.Error("the input was changed")
	}
	// root and kid-b match by topic: kid-b is now the last child.
	for i := range fleet {
		if fleet[i].Name == "root" || fleet[i].Name == "kid-b" {
			fleet[i].Topic = "billing"
		}
	}
	got = swFilteredFleet(fleet, "billing")
	if n := swNames(got); !slices.Equal(n, []string{"root", "kid-b"}) {
		t.Fatalf("billing = %v", n)
	}
	if got[1].TreePrefix != "└ " {
		t.Errorf("kid-b prefix %q, want └", got[1].TreePrefix)
	}
}

// swFilterRowModel is a 120x40 lobby whose session parked has something in
// every column and on its detail line.
func swFilterRowModel() swModel {
	m := swTestModel()
	m.width, m.height = 120, 40
	m.snap.Sessions = swArrangeFamilies(append(m.snap.Sessions, swSession{
		Name: "parked", State: "Idle", Since: time.Now().Add(-3 * time.Hour), Context: 61,
		Topic: "invoice export", Summary: "exporting", Model: "claude-opus-4-7",
		Deferred: true, DeferReason: "waiting on the finance team to approve the new export format",
		PRRepo: "o/r", PRNumber: 311, PRStatus: PRStatus{State: "OPEN", Checks: prChecksPass}, PRStatusKnown: true,
	}))
	return m
}

// A filtered row is the lobby's own row, column for column.
func TestFilterDrawsLobbyRows(t *testing.T) {
	m := swFilterRowModel()
	row := func(m swModel) []string {
		lines := palViewLines(m)
		i := palLineOf(lines, " parked  ")
		if i < 0 {
			t.Fatalf("no parked row:\n%s", strings.Join(lines, "\n"))
		}
		return []string{strings.TrimRight(lines[i], " "), strings.TrimRight(lines[i+1], " ")}
	}
	want := row(m)
	if !strings.Contains(want[0], "#311") || !strings.Contains(want[1], "finance team") {
		t.Fatalf("the lobby's row lacks its PR or blocker: %q", want)
	}
	m = palType(m, "parked")
	if got := row(m); !slices.Equal(got, want) {
		t.Errorf("filtered row\n%q\nwant\n%q", got, want)
	}
	lines := palViewLines(m)
	for _, other := range []string{" web ", " scratch ", "build fixes"} {
		if i := palLineOf(lines, other); i >= 0 {
			t.Errorf("non-matching %q still drawn: %q", other, lines[i])
		}
	}
	// Compact, it is one line, as in the lobby.
	m.compact = true
	if l := palViewLines(m); palLineOf(l, "finance team") >= 0 {
		t.Errorf("compact row keeps its detail line:\n%s", strings.Join(l, "\n"))
	}
}

// filterActionRows is the drawn action rows: those between the divider and
// the blank line after the list.
func filterActionRows(t *testing.T, m swModel) (divider int, rows []string) {
	t.Helper()
	lines := palViewLines(m)
	divider = palLineOf(lines, "── actions")
	if divider < 0 {
		t.Fatalf("no actions divider:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range lines[divider+1:] {
		if strings.TrimSpace(l) == "" {
			break
		}
		rows = append(rows, l)
	}
	return divider, rows
}

// The matching actions follow the sessions under their divider, five at a
// time, scrolling with the highlight.
func TestFilterActionsBelowDivider(t *testing.T) {
	m := palTestModel("def-one", "web", "def-two")
	m.width, m.height = 120, 40
	m = palType(m, "def")
	div, rows := filterActionRows(t, m)
	if last := palLineOf(palViewLines(m), "def-two"); last < 0 || last > div {
		t.Errorf("last session at %d, divider at %d, want the divider below", last, div)
	}
	if len(rows) == 0 || len(rows) > swActionRowsMax {
		t.Errorf("%d action rows, want 1 to %d", len(rows), swActionRowsMax)
	}
	// "e" has far more than five actions; walk through them all.
	m, _ = palPress(m, palEsc)
	m = palType(m, "e")
	items := m.palItems()
	acts := 0
	for _, it := range items {
		if it.isAction {
			acts++
		}
	}
	if acts <= swActionRowsMax {
		t.Fatalf("only %d actions match e", acts)
	}
	for range items {
		m, _ = palPress(m, palDown)
		_, rows := filterActionRows(t, m)
		if len(rows) != swActionRowsMax {
			t.Fatalf("%d action rows, want %d", len(rows), swActionRowsMax)
		}
		if it, _ := m.palHighlighted(); it.isAction && palLineOf(rows, it.act.label) < 0 {
			t.Errorf("highlighted %q off screen: %q", it.act.label, rows)
		}
	}
}

// A highlight on an action does not scroll the sessions away, however many
// match.
func TestFilterActionHighlightKeepsSessions(t *testing.T) {
	m := swBigFleetModel(30)
	m.previewPinned = false
	m.width, m.height = 120, 24
	m = palType(m, "s")
	for {
		if it, ok := m.palHighlighted(); !ok || it.isAction {
			break
		}
		m, _ = palPress(m, palDown)
	}
	it, ok := m.palHighlighted()
	if !ok {
		t.Fatal("nothing highlighted")
	}
	raw := m.View()
	lines := palViewLines(m)
	if palLineOf(lines, "sess-00") < 0 || palLineOf(lines, it.act.label) < 0 {
		t.Errorf("want sess-00 and %q on screen:\n%s", it.act.label, strings.Join(lines, "\n"))
	}
	if palLineOf(lines, "↓ ") < 0 {
		t.Errorf("nothing says more sessions match:\n%s", strings.Join(lines, "\n"))
	}
	swAssertFits(t, m, raw)
	swAssertWidth(t, m, raw)
}

// However small the pane, and whatever is highlighted, the filtered view
// fits it with the highlight on screen.
func TestFilterFitsAnyPane(t *testing.T) {
	for _, h := range []int{6, 7, 8, 9, 10, 11, 12, 14, 18, 24, 60} {
		for _, compact := range []bool{false, true} {
			m := swBigFleetModel(12)
			m.previewPinned = false
			for i := range m.snap.Sessions {
				m.snap.Sessions[i].Summary = "working on it"
				m.snap.Sessions[i].Deferred = i >= 6
				if i >= 9 {
					m.snap.Sessions[i].Sleeping = true
				}
			}
			m.snap.Sessions = swArrangeFamilies(m.snap.Sessions)
			m.compact = compact
			m.width, m.height = 40, h
			m.restore = nil
			if h >= 7 {
				m.restore = &swRestoreOffer{}
			}
			m = palType(m, "s")
			for range m.palItems() {
				m, _ = palPress(m, palDown)
				raw := m.View()
				swAssertFits(t, m, raw)
				swAssertWidth(t, m, raw)
				it, _ := m.palHighlighted()
				name := ansi.Truncate(it.title(), 20, "")
				if palLineOf(palViewLines(m), name) < 0 {
					t.Fatalf("height %d compact %v: highlighted %q off screen:\n%s", h, compact, name, ansi.Strip(raw))
				}
			}
		}
	}
	// Before the first resize nothing is known of the pane: all of it draws.
	m := swBigFleetModel(12)
	m.width, m.height = 0, 0
	m = palType(m, "sess")
	if l := palViewLines(m); palLineOf(l, "sess-00") < 0 || palLineOf(l, "sess-11") < 0 {
		t.Errorf("unknown size: rows missing:\n%s", strings.Join(l, "\n"))
	}
}

// The search line sits above the list, always; the status line is the
// conductor's, typing or not.
func TestSearchLineOnTop(t *testing.T) {
	m := palTestModel("def-one", "web")
	m.width = 120
	status := ansi.Strip(m.cond.statusLine(m.snap, time.Now()))
	check := func(search string) {
		t.Helper()
		lines := palViewLines(m)
		s, row := palLineOf(lines, search), palLineOf(lines, " def-one ")
		if s < 0 || row < 0 || s > row {
			t.Errorf("%q at %d, first session at %d, want it above:\n%s", search, s, row, strings.Join(lines, "\n"))
		}
		if l := lines[len(lines)-2]; status == "" || !strings.Contains(l, status) {
			t.Errorf("status line %q, want %q", l, status)
		}
	}
	check("› ▌")
	n := len(palViewLines(m))
	m = palType(m, "def")
	check("› def▌")
	m.pal.err = "no client to switch"
	if l := palViewLines(m); !strings.Contains(l[len(l)-2], "no client to switch") {
		t.Errorf("status line %q, want the error", l[len(l)-2])
	}
	// It took the blank row's place, so the pane holds no fewer sessions.
	m, _ = palPress(m, palEsc)
	if got := len(palViewLines(m)); got != n {
		t.Errorf("%d lines after esc, want %d", got, n)
	}
}

// The search line is one line that fits, the end being typed in view.
func TestSearchLineStaysOneLine(t *testing.T) {
	m := palTestModel("api")
	for _, q := range []string{"", "de", strings.Repeat("long ", 40) + "END", strings.Repeat("漢", 60), "a\nb\tc"} {
		m.pal.query = q
		for _, w := range []int{1, 8, 40} {
			l := m.searchLine(w)
			if strings.ContainsAny(l, "\n\t") || lipgloss.Width(l) > w {
				t.Errorf("w %d query %.10q: %q is %d wide", w, q, l, lipgloss.Width(l))
			}
			if w > 1 && !strings.Contains(l, "▌") {
				t.Errorf("w %d query %.10q: cursor cut off: %q", w, q, l)
			}
		}
	}
	m.pal.query = strings.Repeat("long ", 40) + "END"
	if l := ansi.Strip(m.searchLine(20)); !strings.HasPrefix(l, "› ") || !strings.HasSuffix(l, "END▌") {
		t.Errorf("long query drawn %q, want its end", l)
	}
}

// A highlighted session that leaves the fleet hands the highlight to the
// best match left; with none, the list says so.
func TestFilterSurvivesFleetChange(t *testing.T) {
	m := palTestModel("zeta-qqx", "qqx", "qqx-two")
	m = palType(m, "qqx")
	if got := palSelected(m); got != "qqx" {
		t.Fatalf("selected %q, want qqx", got)
	}
	apply := func(names ...string) string {
		snap := m.snap
		snap.Sessions = swRows(names...)
		next, _ := m.Update(swSnapshotMsg{snap: snap, at: time.Now()})
		m = next.(swModel)
		return ansi.Strip(m.View())
	}
	apply("zeta-qqx", "qqx-two")
	if got := palSelected(m); got != "qqx-two" {
		t.Errorf("selected %q, want the best match left, qqx-two", got)
	}
	if v := apply("other"); !strings.Contains(v, "no matches") || strings.Contains(v, "── actions") {
		t.Errorf("no match: view\n%s", v)
	}
	if v := apply(); !strings.Contains(v, "no matches") {
		t.Errorf("empty fleet: view\n%s", v)
	}
	// Between the snapshot changing and palReselect, a stale highlight.
	m.snap.Sessions, m.pal.sel = swRows("qqx"), 7
	_ = m.View()
}

// The rows on screen are palItems' rows in order, so Alt+digit, which counts
// those, opens the row it points at. A deferred child whose active parent is
// hidden moves under its own group's divider in both.
func TestFilterItemsMatchScreen(t *testing.T) {
	m := swTestModel()
	m.snap.Sessions = swArrangeFamilies([]swSession{
		fam("root", 1, "", 0), withDefer(fam("kid-parked", 2, "root", 1)), fam("kid-live", 3, "", 0),
	})
	m = palType(m, "kid")
	var items []string
	for _, it := range m.palItems() {
		if !it.isAction {
			items = append(items, it.sess.Name)
		}
	}
	if want := []string{"kid-live", "kid-parked"}; !slices.Equal(items, want) {
		t.Fatalf("items %v, want %v", items, want)
	}
	lines := palViewLines(m)
	live, rule, parked := palLineOf(lines, " kid-live "), palLineOf(lines, swDividerLabel), palLineOf(lines, " kid-parked ")
	if live < 0 || live > rule || rule > parked {
		t.Errorf("kid-live at %d, divider at %d, kid-parked at %d:\n%s", live, rule, parked, strings.Join(lines, "\n"))
	}
}
