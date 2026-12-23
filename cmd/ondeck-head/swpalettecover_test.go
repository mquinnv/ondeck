package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// nextModel is a lobby with two idle sessions and the conductor's client on
// web, ready to run "Next waiting session" from the palette.
func nextModel(now time.Time) (swModel, swSnapshot) {
	m := swTestModel()
	snap := swSnapshot{
		Sessions: []swSession{{Name: "api", State: "Idle", Since: now.Add(-time.Minute), Context: -1},
			{Name: "web", State: "Idle", Since: now.Add(-2 * time.Minute), Context: -1}},
		Lobby:   "switchboard",
		Clients: map[string]string{"/dev/ttys001": "web"},
	}
	m.snap = snap
	m.cond.client = "/dev/ttys001"
	return m, snap
}

func runNextRow(t *testing.T, m swModel) swModel {
	t.Helper()
	m = palType(m, "next")
	if got := palSelected(m); got != "Next waiting session" {
		t.Fatalf("selected %q (%v)", got, palTitles(m))
	}
	m, _ = palPress(m, palEnter)
	return m
}

// Next waiting session, run from the palette, moves the client on at the
// next poll and only once.
func TestPaletteNextCarriesOut(t *testing.T) {
	now := time.Now()
	m, snap := nextModel(now)
	m = runNextRow(t, m)
	if m.nextReq != "/dev/ttys001" {
		t.Fatalf("nextReq %q, want the conductor's client", m.nextReq)
	}
	// The returned cmds switch clients on whatever tmux the suite runs under;
	// they are not run.
	next, _ := m.Update(swSnapshotMsg{at: now, snap: snap})
	m = next.(swModel)
	if m.cond.escortee != "api" || m.cond.phase != swEscorting || m.nextReq != "" {
		t.Fatalf("escortee %q phase %v pending %q", m.cond.escortee, m.cond.phase, m.nextReq)
	}
	// Without a new press, a later poll does not run it again.
	m.cond = newConductor()
	next, _ = m.Update(swSnapshotMsg{at: now, snap: snap})
	if next.(swModel).cond.escortee != "" {
		t.Error("an applied request must not run again")
	}
}

// When the conductor is not free, the client goes to the lobby instead.
func TestPaletteNextInStandbyGoesToLobby(t *testing.T) {
	now := time.Now()
	m, _ := nextModel(now)
	m = runNextRow(t, m)
	m.standby = true
	act, ok := m.applyNextRequest(now)
	if !ok || act.Target != "switchboard" || act.Client != "/dev/ttys001" {
		t.Errorf("act %+v ok %v, want the lobby", act, ok)
	}
	if m.nextReq != "" {
		t.Errorf("nextReq %q left pending", m.nextReq)
	}
}

// With no client to move, the row says so and sets nothing.
func TestPaletteNextWithoutClient(t *testing.T) {
	m, _ := nextModel(time.Now())
	m.cond.client = ""
	m = runNextRow(t, m)
	if m.pal.err != "no client to move on" || m.nextReq != "" {
		t.Errorf("err %q nextReq %q", m.pal.err, m.nextReq)
	}
}

// Stay arms for the current session's head, then cancels the arm.
func TestPaletteStayArmsThenCancels(t *testing.T) {
	m := palTestModel("api", "web")
	m.snap.Sessions[0].HeadPane = "%1"
	m.snap.Clients = map[string]string{"/dev/ttys001": "api"}
	m.cond.client = "/dev/ttys001"
	type call struct {
		pane, name string
		arm        bool
	}
	var calls []call
	m.stayFn = func(p, n string, arm bool) error { calls = append(calls, call{p, n, arm}); return nil }
	run := func(m swModel, want string) {
		t.Helper()
		m = palType(m, "stay")
		if got := palSelected(m); got != want {
			t.Fatalf("selected %q, want %q (%v)", got, want, palTitles(m))
		}
		_, cmd := palPress(m, palEnter)
		if cmd == nil {
			t.Fatal("no cmd")
		}
		cmd()
	}
	run(m, "Stay for api's next prompt")
	if len(calls) != 1 || calls[0] != (call{"%1", "api", true}) {
		t.Fatalf("arm: %+v", calls)
	}
	calls = nil
	m.stayArmed = map[string]bool{"%1": true}
	run(m, "Cancel stay")
	if len(calls) != 1 || calls[0] != (call{"%1", "api", false}) {
		t.Errorf("cancel: %+v", calls)
	}
}

// An origin that went to sleep is as gone as one that ended: mergeSleepers
// keeps it as a Sleeping row, but there is no session to switch back to.
func TestBackForgetsAnOriginThatSleeps(t *testing.T) {
	now := time.Now()
	m := swTestModel()
	m.snap.Sessions = []swSession{
		{Name: "api", State: "Idle", Since: now.Add(-time.Minute), Context: -1},
		{Name: "remix", State: "Thinking", Since: now, Context: -1},
	}
	m.snap.Clients = map[string]string{"/dev/ttys001": "remix"}
	m.cond.phase = swPaused
	arrived := m.snap
	arrived.Clients = map[string]string{"/dev/ttys001": "switchboard"}
	arrived.ClientLast = map[string]string{"/dev/ttys001": "remix"}
	next, _ := m.Update(swSnapshotMsg{at: now, snap: arrived})
	m = next.(swModel)
	if m.arrivedFrom != "remix" {
		t.Fatalf("arrivedFrom %q, want remix", m.arrivedFrom)
	}
	asleep := arrived
	asleep.Sessions = []swSession{arrived.Sessions[0], {Name: "remix", Sleeping: true, Context: -1}}
	next, _ = m.Update(swSnapshotMsg{at: now, snap: asleep})
	m = next.(swModel)
	if m.arrivedFrom != "" {
		t.Errorf("arrivedFrom %q after its session slept, want empty", m.arrivedFrom)
	}
	for _, a := range m.palActions() {
		if a.kind == swActBack {
			t.Errorf("Back row %q still offered", a.label)
		}
	}
}

// The PR column lines up down the filtered rows, and stands where it does
// with the whole fleet listed, however wide the PRs a query hides.
func TestPalettePRColumnAligned(t *testing.T) {
	m := palTestModel()
	m.snap.Sessions = swPRRows()
	m.width, m.height = 120, 40
	// column is where each listed session's PR starts, checked to be one.
	column := func(m swModel, names ...string) int {
		t.Helper()
		lines, col := palViewLines(m), -1
		for _, s := range m.snap.Sessions {
			if s.PRNumber == 0 || !slices.Contains(names, s.Name) {
				continue
			}
			row := palLineOf(lines, " "+s.Name+" ")
			if row < 0 {
				t.Fatalf("no row for %q:\n%s", s.Name, strings.Join(lines, "\n"))
			}
			before, _, ok := strings.Cut(lines[row], fmt.Sprintf("#%d", s.PRNumber))
			if !ok {
				t.Fatalf("row %q lacks its PR: %q", s.Name, lines[row])
			}
			if c := ansi.StringWidth(before); col < 0 {
				col = c
			} else if c != col {
				t.Errorf("PR at column %d, want %d: %q", c, col, lines[row])
			}
		}
		return col
	}
	whole := column(m, "billing-service", "api", "docs", "web", "fresh")
	if got := column(palType(m, "e"), "billing-service", "web", "fresh"); got != whole {
		t.Errorf("filtered PR column %d, want the lobby's %d", got, whole)
	}
}

// A filtered row keeps its PR and its name at any width the lobby's does,
// and a fleet with no PRs has no column.
func TestPalettePRColumnWhenNarrow(t *testing.T) {
	for _, w := range []int{200, 120, 80, 60, 45, 40} {
		m := palTestModel()
		m.snap.Sessions = swPRRows()
		m.width, m.height = w, 40
		row := func(m swModel) string {
			lines := palViewLines(m)
			return strings.TrimRight(lines[palLineOf(lines, " billing-service ")], " ")
		}
		want := row(m)
		if got := row(palType(m, "311")); got != want || !strings.Contains(got, "#311") {
			t.Errorf("width %d: row %q, want the lobby's %q with its PR", w, got, want)
		}
	}
	m := palTestModel("c", "a-much-longer-name", "b")
	m = palType(m, "a-m")
	if v := ansi.Strip(m.View()); m.rowCols().prW != 0 || strings.Contains(v, "#") {
		t.Errorf("no PRs: prW %d:\n%s", m.rowCols().prW, v)
	}
}
