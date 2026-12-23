package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// dialogTestModel is a 100x30 lobby: work awake, parked deferred on a
// blocker and nap asleep (its record on disk), the cursor on work, with a
// project and a closed session to pick.
func dialogTestModel(t *testing.T) swModel {
	t.Helper()
	reopenModel(t, recentClosed("oldie", "i1", time.Minute)) // the closed dir
	m := newSwModelFor("%9", swPickAccounts())
	m.width, m.height = 100, 30
	m.cond.client = "/dev/ttys001"
	m.projectDirs = []string{swPickRoot(t, "acme", "beta")}
	rec := testSleepRecord("nap", "sid-1")
	if err := writeSleepRecord(useSleepDir(t), rec); err != nil {
		t.Fatal(err)
	}
	m.sleepers = map[string]sleepRecord{"nap": rec}
	m.snap.Sessions = []swSession{
		{Name: "work", HeadPane: "%1", ClaudePane: "%11", State: "Idle", Context: -1},
		{Name: "parked", HeadPane: "%2", ClaudePane: "%12", State: "Idle", Context: -1, Deferred: true, DeferReason: "waiting on Ana"},
		sleeperSession(rec),
	}
	return m
}

// dialogCase opens one dialog from the search, as the user does.
type dialogCase struct {
	name   string
	row    string // the row the cursor is on
	query  string // what is typed, up to the key that opens it
	key    tea.KeyMsg
	title  string
	footer string // how its key hints begin
	input  bool
}

var dialogCases = []dialogCase{
	{"new", "work", "new", palEnter, "New session", "enter create · esc back", true},
	{"new accounts", "work", "N", palEnter, "New session", "enter choose · esc back", true},
	{"reopen", "work", "reopen", palEnter, "Reopen a closed session", "enter reopen · esc back", true},
	{"defer", "work", "defer", palEnter, "Defer work", "enter defer · esc back", true},
	{"defer until", "work", "until", palEnter, "Defer work until", "enter defer · esc back", true},
	{"edit blocker", "parked", "D", palEnter, "Edit parked's blocker", "enter save · esc back", true},
	{"undefer", "parked", "d", palEnter, "Undefer parked", "enter undefer · esc back", true},
	{"sleep", "work", "s", palEnter, "Sleep work", "enter sleep · esc back", true},
	{"wake", "work", "wake", palEnter, "Wake a sleeper", "enter wake · esc back", true},
	{"wake nap", "nap", "s", palEnter, "Wake nap", "enter wake", true},
	{"edit sleeper", "nap", "S", palEnter, "Edit nap's sleep blocker", "enter save · esc back", true},
	{"emit", "work", "emit", palEnter, "Emit an event", "enter emit · esc back", true},
	{"forget", "work", "forget", palEnter, "Forget a sleeper", "enter forget · esc back", true},
	{"forget nap", "work", "X", palEnter, "Forget nap", "enter forget · esc back", false},
	{"transfer", "work", "t", palEnter, "Transfer work", "enter transfer · esc back", false},
	{"actions", "work", "work", palRight, "Actions for work", "enter run · esc back", true},
}

func (c dialogCase) open(m swModel) swModel {
	palSelectRow(&m, c.row)
	m, _ = palPress(palType(m, c.query), c.key)
	return m
}

// dialogLines is the text inside the dialog on screen, its title first and
// its key hints last. Nil when none is drawn. Only a dialog's border has a
// space before its title: the preview box's has a rule.
func dialogLines(m swModel) []string {
	var out []string
	x, inner := 0, 0
	for _, l := range palViewLines(m) {
		if out == nil {
			before, rest, ok := strings.Cut(l, "┌ ")
			if !ok {
				continue
			}
			top, _, _ := strings.Cut(rest, "┐")
			// The text is a column in from the border on either side.
			x, inner = ansi.StringWidth(before), ansi.StringWidth(top)-1
			out = append(out, strings.TrimRight(top, "─ "))
			continue
		}
		if ansi.Cut(l, x, x+1) == "└" {
			return out
		}
		out = append(out, ansi.Cut(l, x+2, x+2+inner))
	}
	return nil
}

// Every follow-up is the one dialog: its title, its key hints inside it, and
// the search as it was below, with no cursor of its own.
func TestDialogForEveryFollowUp(t *testing.T) {
	old := swBinChanged
	swBinChanged = func(binStamp, time.Time) bool { return true }
	t.Cleanup(func() { swBinChanged = old })
	for _, c := range dialogCases {
		t.Run(c.name, func(t *testing.T) {
			m := dialogTestModel(t)
			m.launchBinOK = true
			if !m.conductorFree(time.Now()) || !m.shouldAutoRestart(time.Now()) {
				t.Fatal("the lobby is held with no dialog open")
			}
			m = c.open(m)
			v := ansi.Strip(m.View())
			l := dialogLines(m)
			if len(l) == 0 || l[0] != c.title {
				t.Fatalf("dialog %q, want %q:\n%s", l, c.title, v)
			}
			if f := l[len(l)-1]; !strings.HasPrefix(f, c.footer) {
				t.Errorf("last line %q, want the key hints %q", f, c.footer)
			}
			if got := palViewLines(m); palLineOf(got, "› "+c.query) != 1+m.meterRows() {
				t.Errorf("the search below lost %q:\n%s", c.query, v)
			}
			want := 0
			if c.input {
				want = 1
			}
			if n := strings.Count(v, "▌"); n != want {
				t.Errorf("%d cursors, want %d:\n%s", n, want, v)
			}
			swAssertFits(t, m, m.View())
			swAssertWidth(t, m, m.View())
			if m.conductorFree(time.Now()) || m.shouldAutoRestart(time.Now()) {
				t.Error("the conductor or the auto-restart is free with a dialog open")
			}
		})
	}
}

// A prompt opened without a morph draws the same dialog.
func TestDialogWithoutMorph(t *testing.T) {
	for title, open := range map[string]func(*swModel){
		"New session":             func(m *swModel) { m.openNewPicker(false, time.Now()) },
		"Reopen a closed session": func(m *swModel) { m.openReopenPicker(time.Now()) },
		"Defer work":              func(m *swModel) { m.openDeferPrompt(m.snap.Sessions[0]) },
		"Wake nap":                func(m *swModel) { m.openSleepPrompt(m.snap.Sessions[2], false) },
	} {
		m := dialogTestModel(t)
		open(&m)
		if l := dialogLines(m); len(l) == 0 || l[0] != title || strings.Count(m.View(), "▌") != 1 {
			t.Errorf("dialog %q, want %q:\n%s", l, title, ansi.Strip(m.View()))
		}
	}
}

func TestDialogUnderIsDimmed(t *testing.T) {
	orig := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(orig)
	m := dialogTestModel(t)
	line := func(m swModel) string {
		for _, l := range strings.Split(m.View(), "\n") {
			if strings.Contains(ansi.Strip(l), " parked ") {
				return l
			}
		}
		t.Fatalf("no parked row:\n%s", ansi.Strip(m.View()))
		return ""
	}
	if l := line(m); !strings.Contains(l, "38;5;214") {
		t.Fatalf("the lobby's row lacks its state colour: %q", l)
	}
	m.openDeferPrompt(m.snap.Sessions[0])
	if l := line(m); strings.Contains(l, "38;") || !strings.Contains(l, "\x1b[2m") {
		t.Errorf("row under the dialog %q, want it faint and uncoloured", l)
	}
}

func TestDialogEscReturnsToSearch(t *testing.T) {
	m := palType(dialogTestModel(t), "def")
	sel := palSelected(m)
	m, _ = palPress(m, palEnter)
	if dialogLines(m) == nil {
		t.Fatal("no dialog")
	}
	m, _ = palPress(palType(m, "x"), palEsc)
	if dialogLines(m) != nil || m.deferring || m.pal.query != "def" || palSelected(m) != sel {
		t.Errorf("after esc: query %q, selected %q, want def, %q:\n%s", m.pal.query, palSelected(m), sel, ansi.Strip(m.View()))
	}

	// From a → dialog: back to it, then to the search.
	m = palType(dialogTestModel(t), "work")
	m, _ = palPress(m, palRight)
	m, _ = palPress(palType(m, "def"), palEnter)
	if l := dialogLines(m); len(l) == 0 || l[0] != "Defer work" {
		t.Fatalf("dialog %q, want Defer work", l)
	}
	m, _ = palPress(m, palEsc)
	if l := dialogLines(m); len(l) == 0 || l[0] != "Actions for work" || m.pal.query != "def" {
		t.Errorf("after esc: dialog %q query %q, want the actions as they were", l, m.pal.query)
	}
	m, _ = palPress(m, palEsc)
	if dialogLines(m) != nil || m.pal.query != "work" || palSelected(m) != "work" {
		t.Errorf("after the second esc: query %q, selected %q", m.pal.query, palSelected(m))
	}
}

// The Wake and Forget lists open a dialog of their own; esc there gives the
// list back as it was, and the lobby's cursor returns to its row.
func TestDialogEscReturnsToList(t *testing.T) {
	for query, title := range map[string]string{"wake": "Wake nap", "forget": "Forget nap"} {
		m, _ := palPress(palType(dialogTestModel(t), query), palEnter)
		m, _ = palPress(palType(m, "na"), palEnter)
		if l := dialogLines(m); len(l) == 0 || l[0] != title {
			t.Fatalf("dialog %q, want %q", l, title)
		}
		m, _ = palPress(m, palEsc)
		if m.pal.morph == nil || m.pal.morph.act.arg != "" || m.pal.morph.arg != "na" || m.deferring {
			t.Fatalf("%s: morph %+v deferring %v, want the list with na typed", query, m.pal.morph, m.deferring)
		}
		if m.sel != 0 {
			t.Errorf("%s: cursor on row %d, want work's", query, m.sel)
		}
		if m, _ = palPress(m, palEsc); m.pal.morph != nil || m.pal.query != query {
			t.Errorf("morph %+v query %q, want the search", m.pal.morph, m.pal.query)
		}
	}
}

// ⌫ held past an emptied input stops there, the dialog open and the search
// below as it was; a ⌫ after a quiet gap goes back one step.
func TestDialogHeldBackspaceStays(t *testing.T) {
	for _, c := range dialogCases {
		m := dialogTestModel(t)
		now := time.Unix(1_000_000, 0)
		m.clock = func() time.Time { return now }
		m = c.open(m)
		query := m.pal.query
		if c.input {
			m = palType(m, "x")
		} else {
			now = now.Add(30 * time.Millisecond)
			m.palBSAt = now // the hold began before it opened
		}
		for i := range 60 {
			now = now.Add(30 * time.Millisecond)
			back := palBackRec(t)
			if m, _ = palPress(m, palBS); *back != "" {
				t.Fatalf("%s: held ⌫ %d left the lobby", c.name, i+1)
			}
			if l := dialogLines(m); len(l) == 0 || l[0] != c.title || m.pal.query != query {
				t.Fatalf("%s: held ⌫ %d: dialog %q query %q, want %q and %q", c.name, i+1, l, m.pal.query, c.title, query)
			}
		}
		now = now.Add(palBackspaceGap)
		m, _ = palPress(m, palBS)
		if dialogLines(m) != nil || m.pal.query != c.query {
			t.Errorf("%s: ⌫ after the gap: dialog %q query %q, want the search with %q", c.name, dialogLines(m), m.pal.query, c.query)
		}
	}
}

func TestDialogCtrlCClosesAll(t *testing.T) {
	for _, c := range dialogCases {
		m, cmd := palPress(c.open(dialogTestModel(t)), palCtrlC)
		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Errorf("%s: ctrl+c quit", c.name)
			}
		}
		if m.pal.active() || m.creating || m.reopen != nil || m.deferring || m.transfer != nil || dialogLines(m) != nil {
			t.Errorf("%s: still open: %+v", c.name, m.pal)
		}
	}
	// A dialog over a dialog over the search: all of it.
	m, _ := palPress(palType(dialogTestModel(t), "work"), palRight)
	m, _ = palPress(palType(m, "d"), palEnter, palCtrlC)
	if m.pal.active() || m.deferring {
		t.Errorf("from the actions: %+v", m.pal)
	}
}

func TestDialogForgetConfirm(t *testing.T) {
	kept := func() bool { return len(readSleepRecords(sleepDirFn())) == 1 }
	open := func() swModel {
		m := dialogTestModel(t)
		now := time.Unix(1_000_000, 0)
		m.clock = func() time.Time { now = now.Add(time.Hour); return now }
		m, _ = palPress(palType(m, "X"), palEnter)
		if l := dialogLines(m); len(l) == 0 || l[0] != "Forget nap" || !kept() {
			t.Fatalf("dialog %q, record kept %v", l, kept())
		}
		return m
	}
	// Typing is nothing here, and the question does not expire.
	m, _ := palPress(palType(open(), "ab"), palEnter)
	if kept() || m.pal.active() {
		t.Errorf("enter: record kept %v, pal %+v", kept(), m.pal)
	}
	if _, ok := m.snap.session("nap"); ok || !strings.Contains(m.View(), "forgot nap") {
		t.Errorf("nap still listed %v:\n%s", ok, ansi.Strip(m.View()))
	}
	m, _ = palPress(open(), palEsc)
	if !kept() || m.pal.morph != nil || m.pal.query != "X" {
		t.Errorf("esc: record kept %v, pal %+v", kept(), m.pal)
	}
	// nap wakes while it is open.
	m = open()
	snap := m.snap
	snap.Sessions = append([]swSession{}, snap.Sessions...)
	snap.Sessions[2] = swSession{Name: "nap", HeadPane: "%3", State: "Idle"}
	next, _ := m.Update(swSnapshotMsg{snap: snap, at: time.Now()})
	m, _ = palPress(next.(swModel), palEnter)
	if l := strings.Join(dialogLines(m), "\n"); !kept() || !strings.Contains(l, "nap is no longer asleep") {
		t.Errorf("record kept %v, dialog:\n%s", kept(), l)
	}
}

func TestDialogSmallPane(t *testing.T) {
	for _, c := range dialogCases {
		m := dialogTestModel(t)
		m.width, m.height = 40, 10
		m = c.open(m)
		swAssertFits(t, m, m.View())
		swAssertWidth(t, m, m.View())
		l := dialogLines(m)
		if len(l) < 2 {
			t.Fatalf("%s: no dialog:\n%s", c.name, ansi.Strip(m.View()))
		}
		if c.input != strings.Contains(l[1], "▌") || !strings.HasPrefix(l[len(l)-1], c.footer) {
			t.Errorf("%s: input or key hints missing:\n%s", c.name, strings.Join(l, "\n"))
		}
	}
	// The highlighted row is among the few left, however short the pane.
	for h := 5; h <= 14; h++ {
		m := dialogTestModel(t)
		m.width, m.height = 40, h
		m, _ = palPress(palType(m, "work"), palRight)
		for range m.palItems() {
			m, _ = palPress(m, palDown)
			swAssertFits(t, m, m.View())
			if l := dialogLines(m); palLineOf(l, "▸ "+palSelected(m)[:8]) < 0 {
				t.Errorf("height %d: %q off screen:\n%s", h, palSelected(m), strings.Join(l, "\n"))
			}
		}
	}
	// Before the first resize nothing is known of the pane.
	m := dialogTestModel(t)
	m.width, m.height = 0, 0
	if m = palType(m, "new "); dialogLines(m) == nil {
		t.Errorf("unknown size: no dialog:\n%s", ansi.Strip(m.View()))
	}
}

func TestDialogLongInputKeepsEnd(t *testing.T) {
	for _, r := range []string{"a", "漢"} {
		for _, query := range []string{"new ", "defer ", "emit "} {
			m := palType(dialogTestModel(t), query+strings.Repeat(r, 200)+"END")
			l := dialogLines(m)
			if len(l) < 2 || !strings.Contains(l[1], "END▌") {
				t.Fatalf("%q: end cut off: %q", query, l)
			}
			for _, in := range l[1:] {
				if w := lipgloss.Width(in); w != swDialogMaxInner {
					t.Errorf("%q: %d cells inside the border, want %d: %q", query, w, swDialogMaxInner, in)
				}
			}
			swAssertWidth(t, m, m.View())
		}
	}
}

func TestDialogSessionGone(t *testing.T) {
	gone := func(m swModel) swModel {
		snap := m.snap
		snap.Sessions = []swSession{m.snap.Sessions[1]}
		next, _ := m.Update(swSnapshotMsg{snap: snap, at: time.Now()})
		_ = next.(swModel).View()
		return next.(swModel)
	}
	for _, c := range dialogCases {
		m := gone(c.open(dialogTestModel(t)))
		if l := dialogLines(m); c.name == "actions" {
			if l != nil || m.pal.query != "work" || swStatusText(m) != "work is gone" {
				t.Errorf("the actions of a gone session are still open, or closed unsaid (%q): %+v", swStatusText(m), m.pal)
			}
		} else if len(l) == 0 || l[0] != c.title {
			t.Errorf("%s: dialog %q after the poll, want %q", c.name, l, c.title)
		}
		// From here on only that nothing panics.
		m, _ = palPress(m, palDown, palEnter)
		_ = m.View()
	}
	// Defer opened from the → dialog: esc has only the search to go to.
	m, _ := palPress(palType(dialogTestModel(t), "work"), palRight)
	m, _ = palPress(palType(m, "d"), palEnter)
	m, _ = palPress(gone(m), palEsc)
	if dialogLines(m) != nil || m.pal.query != "work" || m.deferring {
		t.Errorf("after esc: pal %+v", m.pal)
	}
}

// A list that shrinks under its highlight, on screen or behind the dialog it
// opened, puts it back on the first row.
func TestDialogListShrinks(t *testing.T) {
	for _, nested := range []bool{false, true} {
		m := dialogTestModel(t)
		var all []swSession
		for i := range 30 {
			all = append(all, swSession{Name: fmt.Sprintf("nap-%02d", i), Sleeping: true, Context: -1})
		}
		m.snap.Sessions = all
		m, _ = palPress(palType(m, "forget"), palEnter, tea.KeyMsg{Type: tea.KeyUp})
		if l := dialogLines(m); palLineOf(l, "▸ nap-29") < 0 {
			t.Fatalf("dialog:\n%s", strings.Join(l, "\n"))
		}
		if nested {
			m, _ = palPress(m, palEnter)
		}
		snap := m.snap
		snap.Sessions = all[:15]
		m.snap = snap
		_ = m.View() // before anything has looked at the new list
		m.palReselect()
		if nested {
			m, _ = palPress(m, palEsc)
		}
		if l := dialogLines(m); palLineOf(l, "▸ nap-00") < 0 {
			t.Errorf("nested %v:\n%s", nested, strings.Join(l, "\n"))
		}
	}
}

func TestDialogRefusedSleepShown(t *testing.T) {
	m := dialogTestModel(t)
	m.snap.Sessions[0].State = "Thinking"
	m, _ = palPress(palType(m, "s"), palEnter, palEnter)
	if l := strings.Join(dialogLines(m), "\n"); !strings.Contains(l, "can't sleep: "+sleepRefusal("Thinking")) {
		t.Errorf("the refusal is not in the dialog:\n%s", l)
	}
}

// dialogRefused checks that an Enter was refused inside the dialog: still
// open with input, and why in it rather than a status note, until an edit.
func dialogRefused(t *testing.T, m swModel, title, input, why string) swModel {
	t.Helper()
	l := dialogLines(m)
	if len(l) == 0 || l[0] != title || palLineOf(l, "› "+input+"▌") != 1 {
		t.Fatalf("want %q open with %q:\n%s", title, input, ansi.Strip(m.View()))
	}
	if palLineOf(l, why) < 0 || m.undeferNote != "" {
		t.Errorf("want %q in the dialog and no status note, got note %q:\n%s", why, m.undeferNote, ansi.Strip(m.View()))
	}
	m = palType(m, "x")
	if l := dialogLines(m); palLineOf(l, "› "+input+"x▌") != 1 || palLineOf(l, why) >= 0 {
		t.Errorf("an edit must clear the reason:\n%s", ansi.Strip(m.View()))
	}
	return m
}

// A live session takes the sleeper's name while its wake prompt is open.
func TestDialogRefusedWakeShown(t *testing.T) {
	calls := recordWakes(t)
	m := dialogTestModel(t)
	palSelectRow(&m, "nap")
	m, _ = palPress(palType(m, "s"), palEnter)
	m = palType(m, "done")
	snap := m.snap
	snap.Sessions = append(append([]swSession{}, snap.Sessions[:2]...),
		swSession{Name: "nap", State: "Idle", ClaudePane: "%5", HeadPane: "%6", Context: -1})
	next, _ := m.Update(swSnapshotMsg{at: time.Now(), snap: snap,
		sleepers: []sleepRecord{testSleepRecord("nap", "sid-1")},
		liveIDs:  map[string]string{"nap": "someone-else"}})
	m, cmd := palPress(next.(swModel), palEnter)
	if cmd != nil || len(*calls) != 0 {
		t.Errorf("a refused wake ran: %+v", *calls)
	}
	m = dialogRefused(t, m, "Wake nap", "done", swSleepCollisionText([]string{"nap"}))

	// The name free again, the same prompt wakes it.
	m.sleepCollisions = nil
	m = dialogPoll(m, m.snap.Sessions[0], m.snap.Sessions[1], sleeperSession(testSleepRecord("nap", "sid-1")))
	m.sleepers = map[string]sleepRecord{"nap": testSleepRecord("nap", "sid-1")}
	if m, _ = palPress(m, palEnter); len(*calls) != 1 || m.deferring {
		t.Errorf("wakes %+v, prompt open %v", *calls, m.deferring)
	}
}

// A second sleep while the first is in flight, also after a busy refusal.
func TestDialogSleepInFlightShown(t *testing.T) {
	m := dialogTestModel(t)
	m.snap.Sessions[0].State = "Thinking"
	m, _ = palPress(palType(m, "s"), palEnter)
	m, _ = palPress(palType(m, "ci"), palEnter)
	m.snap.Sessions[0].State = "Idle"
	m.sleeping = map[string]bool{"work": true}
	m, cmd := palPress(m, palEnter)
	if cmd != nil {
		t.Error("a sleep already in flight ran again")
	}
	dialogRefused(t, m, "Sleep work", "ci", sleepInFlightText("work"))
}

// The sleeper's record cannot be written.
func TestDialogFailedEditShown(t *testing.T) {
	m := dialogTestModel(t)
	palSelectRow(&m, "nap")
	m, _ = palPress(palType(m, "S"), palEnter)
	m = palType(m, "!")
	dir := sleepDirFn()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	m, _ = palPress(m, palEnter)
	m = dialogRefused(t, m, "Edit nap's sleep blocker", "Ana's review!", "nap blocker not saved")

	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m, _ = palPress(m, palEnter)
	if recs := readSleepRecords(dir); m.deferring || len(recs) != 1 || recs[0].DeferReason != "Ana's review!x" {
		t.Errorf("prompt open %v, records %+v", m.deferring, recs)
	}
}

// The box holds still while its input is typed.
func TestDialogHoldsStill(t *testing.T) {
	for _, c := range dialogCases {
		m := c.open(dialogTestModel(t))
		n := len(dialogLines(m))
		for _, k := range []string{"n", "a", "p", " ", "z"} {
			if m = palType(m, k); len(dialogLines(m)) != n {
				t.Errorf("%s: %d lines after typing, want %d:\n%s", c.name, len(dialogLines(m)), n, ansi.Strip(m.View()))
				break
			}
		}
	}
}

// The → dialog leads with what the session is blocked on, on one line.
func TestDialogActionsShowBlocker(t *testing.T) {
	m := dialogTestModel(t)
	m.snap.Sessions[1].DeferReason = "waiting on Ana " + strings.Repeat("and more ", 20)
	m, _ = palPress(palType(m, "parked"), palRight)
	l := dialogLines(m)
	if len(l) < 4 || !strings.Contains(l[2], "waiting on Ana") || strings.Contains(l[3], "and more") {
		t.Errorf("dialog:\n%s", strings.Join(l, "\n"))
	}
	m, _ = palPress(palType(dialogTestModel(t), "work"), palRight)
	if l := dialogLines(m); !strings.Contains(l[2], "First in line") {
		t.Errorf("no blocker, yet the first row is %q", l[2])
	}
}

func TestDialogBoxGivesUpRowsFirst(t *testing.T) {
	d := swDialog{title: strings.Repeat("T", 90), input: "in", hasInput: true, note: "careful", rows: []string{"r1", "r2", "r3"}, footer: "enter go"}
	for h := 4; h <= 12; h++ {
		box := swDialogBox(d, 40, h)
		s := ansi.Strip(strings.Join(box, "\n"))
		if len(box) > h || !strings.Contains(s, "in▌") || !strings.Contains(s, "enter go") {
			t.Errorf("height %d:\n%s", h, s)
		}
		if strings.Contains(s, "r1") && !strings.Contains(s, "careful") {
			t.Errorf("height %d: the note went before the rows:\n%s", h, s)
		}
		for _, l := range box {
			if ansi.StringWidth(l) != 40 {
				t.Errorf("height %d: line %d wide, want 40: %q", h, ansi.StringWidth(l), l)
			}
		}
	}
	if top := swDialogBox(d, 40, 0)[0]; !strings.HasPrefix(top, "┌ TTT") || !strings.Contains(top, "…") {
		t.Errorf("long title drawn %q", top)
	}
}

// The box stands out from the lobby's own frames: an accent border and a bold
// title, its text a column in from it.
func TestDialogBoxStyle(t *testing.T) {
	orig := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(orig)
	d := swDialog{title: "Defer api", rows: []string{swMorphRow("one", true, 20)}, footer: "enter defer"}
	box := swDialogBox(d, 24, 0)
	if !strings.Contains(box[0], swDialogStyle.Bold(true).Render(" Defer api ")) || !strings.HasPrefix(box[0], swDialogStyle.Render("┌")) {
		t.Errorf("top border %q", box[0])
	}
	for _, l := range box[1 : len(box)-1] {
		if bar := swDialogStyle.Render("│"); !strings.HasPrefix(l, bar+" ") || !strings.HasSuffix(l, " "+bar) {
			t.Errorf("line %q, want a padded accent border", l)
		}
	}
	if row := swMorphRow("one", true, 20); !strings.Contains(box[1], row) || ansi.StringWidth(row) != 20 {
		t.Errorf("highlighted row %q does not span the box: %q", row, box[1])
	}
	if last := box[len(box)-2]; !strings.Contains(last, swFaint.Render("enter defer")) {
		t.Errorf("key hints not faint: %q", last)
	}
}

// Ctrl+R restarts the fleet from the lobby, never from behind a dialog.
func TestDialogCtrlRDoesNothing(t *testing.T) {
	for _, c := range dialogCases {
		m := c.open(dialogTestModel(t))
		want := dialogLines(m)
		m, cmd := palPress(m, tea.KeyMsg{Type: tea.KeyCtrlR})
		if cmd != nil || m.fleetRestarting || strings.Join(dialogLines(m), "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: cmd %v restarting %v dialog %q", c.name, cmd != nil, m.fleetRestarting, dialogLines(m))
		}
	}
}

// A wide character the box's edge falls inside does not push the line out.
func TestOverlayCutsWideCharacters(t *testing.T) {
	base := strings.Repeat("漢", 10)
	for _, box := range []string{"abc", "abcd", "abcde"} {
		for _, w := range []int{20, 21} {
			if got := ansi.StringWidth(swOverlayCenter(base, []string{box}, w, 1)); got > 20 {
				t.Errorf("box %q in %d: %d wide", box, w, got)
			}
		}
	}
}

// palPause is m a second after its last key: a deliberate next Enter.
func palPause(m swModel) swModel {
	at := m.palNow().Add(time.Second)
	m.clock = func() time.Time { return at }
	return m
}

// dialogPoll is m after a poll that lists sessions.
func dialogPoll(m swModel, sessions ...swSession) swModel {
	snap := m.snap
	snap.Sessions = sessions
	next, _ := m.Update(swSnapshotMsg{snap: snap, at: time.Now(), defers: m.palDefers})
	return next.(swModel)
}

// An Enter that cannot act keeps the dialog, and what was typed in it.
func TestDialogEnterKeepsTextWhenItCannotAct(t *testing.T) {
	awake := swSession{Name: "nap", HeadPane: "%3", State: "Idle", Context: -1}
	wakeBegins := func(m swModel) swModel { m.waking = map[string]bool{"nap": true}; return m }
	wakes := func(m swModel) swModel { return dialogPoll(m, m.snap.Sessions[0], m.snap.Sessions[1], awake) }
	drop := func(i int) func(swModel) swModel {
		return func(m swModel) swModel {
			return dialogPoll(m, append(append([]swSession{}, m.snap.Sessions[:i]...), m.snap.Sessions[i+1:]...)...)
		}
	}
	for _, c := range []struct {
		name, row, key, title, input string
		meanwhile                    func(swModel) swModel
		why                          string
	}{
		{"wake, waking", "nap", "s", "Wake nap", "done", wakeBegins, "nap is waking"},
		{"wake, awake", "nap", "s", "Wake nap", "done", wakes, "nap is no longer asleep"},
		{"edit sleeper, waking", "nap", "S", "Edit nap's sleep blocker", "Ana's review, CI", wakeBegins, "nap is waking"},
		{"edit sleeper, awake", "nap", "S", "Edit nap's sleep blocker", "Ana's review, CI", wakes, "nap is no longer asleep"},
		{"edit sleeper, record gone", "nap", "S", "Edit nap's sleep blocker", "Ana's review, CI", func(m swModel) swModel {
			removeSleepRecord(sleepDirFn(), "nap")
			return m
		}, "nap is no longer asleep"},
		{"sleep, gone", "work", "s", "Sleep work", "ci", drop(0), "work is gone"},
		{"sleep, asleep", "work", "s", "Sleep work", "ci", func(m swModel) swModel {
			return dialogPoll(m, swSession{Name: "work", Sleeping: true, Context: -1})
		}, "work is already asleep"},
		{"undefer, gone", "parked", "d", "Undefer parked", "Ana said yes", drop(1), "parked is gone"},
		{"undefer on nothing, gone", "parked", "d", "Undefer parked", "", drop(1), "parked is gone"},
		{"undefer, asleep", "parked", "d", "Undefer parked", "Ana said yes", func(m swModel) swModel {
			return dialogPoll(m, swSession{Name: "parked", Sleeping: true, Context: -1})
		}, "parked is already asleep"},
		{"undefer on nothing, asleep", "parked", "d", "Undefer parked", "", func(m swModel) swModel {
			return dialogPoll(m, swSession{Name: "parked", Sleeping: true, Context: -1})
		}, "parked is already asleep"},
		{"defer, gone", "work", "d", "Defer work", "ci", drop(0), "work is gone"},
		{"defer on nothing, gone", "work", "d", "Defer work", "", drop(0), "work is gone"},
		{"edit blocker, gone", "parked", "D", "Edit parked's blocker", "waiting on Ana, CI", drop(1), "parked is gone"},
		{"defer, asleep", "work", "d", "Defer work", "ci", func(m swModel) swModel {
			return dialogPoll(m, swSession{Name: "work", Sleeping: true, Context: -1})
		}, "work is already asleep"},
		{"edit blocker, asleep", "parked", "D", "Edit parked's blocker", "waiting on Ana, CI", func(m swModel) swModel {
			return dialogPoll(m, swSession{Name: "parked", Sleeping: true, Context: -1})
		}, "parked is already asleep"},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := recordWakes(t)
			m := dialogTestModel(t)
			palSelectRow(&m, c.row)
			m, _ = palPress(palType(m, c.key), palEnter)
			m = palType(m, strings.TrimPrefix(c.input, m.pal.morph.arg))
			m, cmd := palPress(c.meanwhile(m), palEnter)
			if cmd != nil || len(*calls) != 0 {
				t.Errorf("it ran: cmd %v, wakes %+v", cmd != nil, *calls)
			}
			m = dialogRefused(t, m, c.title, c.input, c.why)
			if v := ansi.Strip(m.View()); strings.Contains(v, "can't send") {
				t.Errorf("offers a silent undefer it would refuse:\n%s", v)
			}
		})
	}
}

// A session slept and woken behind its dialog has a new pane, and Enter writes
// to that one.
func TestDialogWritesToTheNewPane(t *testing.T) {
	old := swUndeferCmd
	t.Cleanup(func() { swUndeferCmd = old })
	for _, c := range []struct{ name, row, key, typed string }{
		{"defer", "work", "d", "ci"},
		{"edit blocker", "parked", "D", ""},
		{"undefer", "parked", "d", "Ana said yes"},
		{"undefer on nothing", "parked", "d", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			writes := captureDeferWrites(t)
			swUndeferCmd = func(target, _, name, _ string) tea.Cmd {
				return func() tea.Msg {
					deferTmuxRun([]string{target})
					return undeferDoneMsg{name: name, sent: true}
				}
			}
			m := dialogTestModel(t)
			palSelectRow(&m, c.row)
			m, _ = palPress(palType(m, c.key), palEnter)
			m = palType(m, c.typed)
			sessions := slices.Clone(m.snap.Sessions)
			for i := range sessions {
				if sessions[i].Name == c.row {
					sessions[i].HeadPane = "%99"
				}
			}
			m, cmd := palPress(dialogPoll(m, sessions...), palEnter)
			if m.deferring {
				t.Fatalf("still open:\n%s", ansi.Strip(m.View()))
			}
			args := runDeferCmd(t, writes, cmd)
			if !slices.Contains(args, "%99") || slices.Contains(args, "%1") || slices.Contains(args, "%2") {
				t.Errorf("wrote %q, want only the new pane %%99", args)
			}
		})
	}
}

// Enter in the sleeper edit leaves a note that arrived behind it alone.
func TestDialogSleeperEditKeepsArrivedNote(t *testing.T) {
	m := dialogTestModel(t)
	palSelectRow(&m, "nap")
	m, _ = palPress(palType(m, "S"), palEnter)
	next, _ := m.Update(undeferDoneMsg{name: "parked"})
	m, _ = palPress(palType(next.(swModel), "!"), palEnter)
	if want := "parked " + undeferNotSent; m.deferring || swStatusText(m) != want {
		t.Errorf("open %v, status %q, want %q", m.deferring, swStatusText(m), want)
	}
}

// Ctrl+C puts the lobby's cursor back as Esc all the way does.
func TestDialogCtrlCRestoresCursor(t *testing.T) {
	m, _ := palPress(palType(dialogTestModel(t), "wak nap"), palEnter)
	if m.sel != 2 {
		t.Fatalf("cursor on row %d, want nap's while its dialog is open", m.sel)
	}
	if m, _ = palPress(m, palCtrlC); m.sel != 0 {
		t.Errorf("cursor on row %d, want work's", m.sel)
	}
	m, _ = palPress(palType(dialogTestModel(t), "wake"), palEnter, palEnter)
	if m.pal.morph == nil || m.pal.morph.prev == nil || m.sel != 2 {
		t.Fatalf("morph %+v cursor %d, want nap's dialog over the list", m.pal.morph, m.sel)
	}
	if m, _ = palPress(m, palCtrlC); m.sel != 0 {
		t.Errorf("from the list: cursor on row %d, want work's", m.sel)
	}
}

// Going back from a dialog that moved the lobby's cursor captures the pane the
// preview is on again.
func TestDialogEscCapturesPreview(t *testing.T) {
	m := dialogTestModel(t)
	m.previewPinned = true // whatever room the search below leaves
	was := m.selectedPane()
	m, _ = palPress(palType(m, "wake"), palEnter, palEnter)
	if was == "" || m.selectedPane() == was {
		t.Fatalf("preview on %q, then %q: want nap's dialog to move it", was, m.selectedPane())
	}
	m.previewInFlight = false
	m, cmd := palPress(m, palEsc)
	if got := m.selectedPane(); got != was || cmd == nil || !m.previewInFlight {
		t.Errorf("after esc: pane %q cmd %v in flight %v, want a capture of %q", got, cmd != nil, m.previewInFlight, was)
	}
}

// A note the pane has no room for ends in a mark.
func TestDialogCutNoteIsMarked(t *testing.T) {
	d := swDialog{title: "T", note: strings.Repeat("a long reason ", 12) + "END", rows: []string{"r1"}, footer: "enter go"}
	last := func(h int) string {
		box := swDialogBox(d, 40, h)
		if len(box) > h {
			t.Errorf("height %d: %d lines", h, len(box))
		}
		return strings.TrimRight(ansi.Strip(box[len(box)-3]), " │")
	}
	for h := 5; h <= 7; h++ {
		if l := last(h); !strings.HasSuffix(l, "…") || strings.Contains(l, "END") {
			t.Errorf("height %d: last note line %q, want it marked cut", h, l)
		}
	}
	if s := ansi.Strip(strings.Join(swDialogBox(d, 40, 20), "\n")); strings.Contains(s, "…") || !strings.Contains(s, "END") {
		t.Errorf("a note that fits is marked:\n%s", s)
	}
}

// One launch at a time: New and Reopen say so rather than doing nothing.
func TestDialogLaunchInFlightRefused(t *testing.T) {
	for _, query := range []string{"n", "N", "u"} {
		m := dialogTestModel(t)
		m.createBusy = true
		m, _ = palPress(palType(m, query), palEnter)
		if dialogLines(m) != nil || swStatusText(m) != "a launch is in flight" {
			t.Errorf("%s: dialog %q status %q", query, dialogLines(m), swStatusText(m))
		}
	}
}

// A held Enter, whose first repeat can take 450 ms, neither forgets nor
// transfers; nor does a bounce. One after a pause does.
func TestDialogHeldEnterDoesNotConfirm(t *testing.T) {
	calls := swStubTransfer(t, "", nil)
	kept := func() bool { return len(readSleepRecords(sleepDirFn())) == 1 }
	for _, c := range []struct {
		query, title string
		opening      int // the Enters that open it
		done         func() bool
	}{
		{"X", "Forget nap", 1, func() bool { return !kept() }},
		{"forget", "Forget nap", 2, func() bool { return !kept() }},
		{"t", "Transfer work", 1, func() bool { return len(*calls) > 0 }},
	} {
		m := dialogTestModel(t)
		now := time.Unix(1_000_000, 0)
		m.clock = func() time.Time { return now }
		m = palType(m, c.query)
		for range c.opening {
			m, _ = palPress(m, palEnter)
		}
		press := func(after time.Duration) {
			t.Helper()
			now = now.Add(after)
			var cmd tea.Cmd
			if m, cmd = palPress(m, palEnter); cmd != nil {
				cmd()
			}
		}
		held := []time.Duration{50 * time.Millisecond, 450 * time.Millisecond}
		for range 60 {
			held = append(held, 30*time.Millisecond)
		}
		for i, after := range append(held, 590*time.Millisecond) {
			press(after)
			if l := dialogLines(m); c.done() || len(l) == 0 || l[0] != c.title {
				t.Fatalf("%s: enter %d acted: dialog %q", c.query, i+1, l)
			}
		}
		if press(600 * time.Millisecond); !c.done() {
			t.Errorf("%s: an enter after the pause did nothing:\n%s", c.query, ansi.Strip(m.View()))
		}
	}
}

// Another key between two Enters shows the second was meant, however soon it
// comes: Transfer, down to another target, Enter. That one, held, repeats
// into nothing.
func TestDialogKeyBetweenEntersConfirms(t *testing.T) {
	calls := swStubTransfer(t, "", errors.New("boom"))
	m := dialogTestModel(t)
	now := time.Unix(1_000_000, 0)
	m.clock = func() time.Time { return now }
	m, _ = palPress(palType(m, "t"), palEnter)
	now = now.Add(100 * time.Millisecond)
	m, _ = palPress(m, palDown)
	now = now.Add(100 * time.Millisecond)
	m, cmd := palPress(m, palEnter)
	if cmd == nil || m.transfer == nil || !m.transfer.running {
		t.Fatalf("enter after ↓ did nothing: picker %+v", m.transfer)
	}
	m = swDeliver(m, cmd)
	now = now.Add(500 * time.Millisecond)
	if m, cmd = palPress(m, palEnter); cmd != nil || len(*calls) != 1 || m.transfer == nil || m.transfer.result != "boom" {
		t.Errorf("held enter acted: calls %v picker %+v", *calls, m.transfer)
	}
}

// A session being transferred is missing between its two lives: its action
// list closes, but does not call it gone.
func TestDialogActionsOfMovingSession(t *testing.T) {
	i := slices.IndexFunc(dialogCases, func(c dialogCase) bool { return c.name == "actions" })
	m := dialogCases[i].open(dialogTestModel(t))
	if m.pal.panel != "work" {
		t.Fatalf("no action list: %+v", m.pal)
	}
	m.transfers = []inFlightTransfer{{Source: "work", Target: "codex"}}
	m.snap.Sessions = []swSession{m.snap.Sessions[1]}
	m.palReselect()
	if m.pal.panel != "" || m.pal.err != "" {
		t.Errorf("panel %q err %q, want it closed without a word", m.pal.panel, m.pal.err)
	}
}
