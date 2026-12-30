package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// palPress sends keys to the lobby one at a time, returning the model and
// the last key's command.
func palPress(m swModel, keys ...tea.KeyMsg) (swModel, tea.Cmd) {
	var cmd tea.Cmd
	for _, k := range keys {
		var next tea.Model
		next, cmd = m.Update(k)
		m = next.(swModel)
	}
	return m, cmd
}

// swLetter is a lobby letter then Enter: the old one-key action, run from
// the palette.
func swLetter(m tea.Model, k string) (tea.Model, tea.Cmd) {
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	return m.Update(tea.KeyMsg{Type: tea.KeyEnter})
}

// palType types text, a space as the space key.
func palType(m swModel, text string) swModel {
	for _, r := range text {
		k := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
		if r == ' ' {
			k = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		}
		m, _ = palPress(m, k)
	}
	return m
}

var (
	palEnter = tea.KeyMsg{Type: tea.KeyEnter}
	palBS    = tea.KeyMsg{Type: tea.KeyBackspace}
	palEsc   = tea.KeyMsg{Type: tea.KeyEsc}
	palSpace = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	palRight = tea.KeyMsg{Type: tea.KeyRight}
	palLeft  = tea.KeyMsg{Type: tea.KeyLeft}
)

// A letter and Enter runs the action the letter used to be, on the row the
// cursor was on.
func TestPaletteLetterEnterRunsAction(t *testing.T) {
	type wrapCall struct {
		pane string
		verb endVerb
	}
	cases := []struct {
		key   string
		setup func(*swModel)
		check func(*testing.T, swModel, tea.Cmd, *[]wrapCall)
	}{
		{"n", nil, func(t *testing.T, m swModel, _ tea.Cmd, _ *[]wrapCall) {
			if !m.creating || m.pal.morph == nil {
				t.Error("new picker not open")
			}
		}},
		{"u", nil, func(t *testing.T, m swModel, _ tea.Cmd, _ *[]wrapCall) {
			if m.reopen == nil || m.pal.morph == nil {
				t.Error("reopen picker not open")
			}
		}},
		{"d", nil, func(t *testing.T, m swModel, _ tea.Cmd, _ *[]wrapCall) {
			if !m.deferring || m.deferName != "web" || m.deferEditing {
				t.Errorf("deferring %v on %q editing %v, want the defer prompt on web", m.deferring, m.deferName, m.deferEditing)
			}
			if m.snap.Sessions[m.sel].Name != "web" {
				t.Errorf("cursor on %q, want web", m.snap.Sessions[m.sel].Name)
			}
		}},
		{"p", nil, func(t *testing.T, m swModel, cmd tea.Cmd, _ *[]wrapCall) {
			s, _ := m.snap.session("web")
			if !s.Priority || cmd == nil {
				t.Errorf("web priority %v cmd %v, want flipped on and written", s.Priority, cmd != nil)
			}
			if a, _ := m.snap.session("api"); a.Priority {
				t.Error("api flipped instead")
			}
		}},
		{"D", func(m *swModel) {
			m.snap.Sessions[1].Deferred = true
			m.snap.Sessions[1].DeferReason = "ci"
		}, func(t *testing.T, m swModel, _ tea.Cmd, _ *[]wrapCall) {
			if !m.deferring || m.deferName != "web" || !m.deferEditing || m.deferInput != "ci" {
				t.Errorf("deferring %v on %q editing %v input %q, want web's blocker edit", m.deferring, m.deferName, m.deferEditing, m.deferInput)
			}
		}},
		{"x", nil, func(t *testing.T, m swModel, cmd tea.Cmd, calls *[]wrapCall) {
			if cmd == nil {
				t.Fatal("no command")
			}
			cmd()
			if len(*calls) != 1 || (*calls)[0] != (wrapCall{"%2", endVerbWrap}) {
				t.Errorf("end calls %v, want a wrap of %%2", *calls)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.key, func(t *testing.T) {
			m := palTestModel("api", "web", "scratch")
			m.snap.Sessions[1].HeadPane = "%2"
			palSelectRow(&m, "web")
			var calls []wrapCall
			m.endFn = func(pane string, verb endVerb) error {
				calls = append(calls, wrapCall{pane, verb})
				return nil
			}
			if c.setup != nil {
				c.setup(&m)
			}
			m = palType(m, c.key)
			m, cmd := palPress(m, palEnter)
			// A dialog keeps the search below it.
			if m.pal.active() && m.pal.morph == nil {
				t.Errorf("palette still active (query %q)", m.pal.query)
			}
			c.check(t, m, cmd, &calls)
		})
	}
}

// A failed command shows on the palette's error line until the next key.
func TestPaletteRunErrorShown(t *testing.T) {
	m := palTestModel("api", "web")
	m.snap.Sessions[1].HeadPane = "%2"
	palSelectRow(&m, "web")
	m.endFn = func(string, endVerb) error { return errors.New("no status pane to ask") }
	m = palType(m, "x")
	m, cmd := palPress(m, palEnter)
	next, _ := m.Update(cmd())
	m = next.(swModel)
	if m.runErr != "no status pane to ask" {
		t.Fatalf("err %q", m.runErr)
	}
	if !strings.Contains(m.View(), "no status pane to ask") {
		t.Error("error not on screen")
	}
	m = palType(m, "a")
	if m.runErr != "" || strings.Contains(m.View(), "no status pane to ask") {
		t.Errorf("err %q kept after a key", m.runErr)
	}
}

// A key under Help, or one that clears a refusal, reads nothing on the status
// line: a failed run and a note are up after it, and the next key clears them.
func TestPaletteCoveredStatusOutlivesKey(t *testing.T) {
	for name, cover := range map[string]func(*swModel){
		"help":    func(m *swModel) { m.helpVisible = true },
		"refusal": func(m *swModel) { m.pal.err = "refused" },
	} {
		for want, msg := range map[string]tea.Msg{
			"boom":                  palErrMsg{errors.New("boom")},
			"web " + undeferNotSent: undeferDoneMsg{name: "web"},
		} {
			m := palTestModel("api", "web")
			cover(&m)
			next, _ := m.Update(msg)
			m, _ = palPress(next.(swModel), palEsc)
			if got := swStatusText(m); got != want {
				t.Errorf("%s: after esc: status %q, want %q", name, got, want)
			}
			if m = palType(m, "a"); m.runErr != "" || m.undeferNote != "" {
				t.Errorf("%s: a key kept %q %q", name, m.runErr, m.undeferNote)
			}
		}
	}
}

// The conductor waits while anything is typed.
func TestPaletteQueryHoldsConductor(t *testing.T) {
	m := palTestModel("api", "web")
	now := time.Now()
	if !m.conductorFree(now) {
		t.Fatal("fresh lobby: conductor not free")
	}
	m = palType(m, "re")
	m.snap.Sessions[1].State = "Waiting"
	if m.conductorFree(now) {
		t.Error("query typed: conductor free")
	}
	old := swBinChanged
	swBinChanged = func(binStamp, time.Time) bool { return true }
	t.Cleanup(func() { swBinChanged = old })
	m.launchBinOK = true
	if m.shouldAutoRestart(now) {
		t.Error("query typed: auto-restart allowed")
	}
	m, _ = palPress(m, palEsc)
	if !m.conductorFree(now) {
		t.Error("query cleared: conductor still held")
	}
	if !m.shouldAutoRestart(now) {
		t.Error("query cleared: auto-restart still held")
	}
}

// With no sessions, typing and Enter neither panic nor switch anywhere;
// the actions that need no session are all there.
func TestPaletteEmptyFleet(t *testing.T) {
	m := swTestModel()
	m.snap.Sessions = nil
	m.sel = 0
	m, cmd := palPress(m, palEnter)
	if cmd != nil {
		t.Error("enter on an empty fleet returned a command")
	}
	m = palType(m, "zz")
	m, _ = palPress(m, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyUp}, palRight)
	if _, ok := m.palTarget(); ok {
		t.Error("empty fleet has a target")
	}
	m, _ = palPress(m, palEnter, palEsc)
	m = palType(m, "e")
	titles := palTitles(m)
	for _, want := range []string{"New session", "Reopen a closed session"} {
		if !slices.Contains(titles, want) {
			t.Errorf("e: %q not listed in %v", want, titles)
		}
	}
	for _, it := range m.palItems() {
		if !it.isAction || it.act.kind >= swActPriority || it.act.kind == swActStay {
			t.Errorf("e: session-targeted row %q listed", it.title())
		}
	}
	m, _ = palPress(m, palEsc)
	if n, _ := palPress(palType(m, "n"), palEnter); !n.creating {
		t.Error("n↵ on an empty fleet: no new picker")
	}
	if u, _ := palPress(palType(m, "u"), palEnter); u.reopen == nil {
		t.Error("u↵ on an empty fleet: no reopen picker")
	}
}

// Holding ⌫ autorepeats every ~30ms: it empties the query and stops there.
// Only a ⌫ after a quiet gap leaves.
func TestPaletteBackspaceHeldDoesNotLeave(t *testing.T) {
	m := palTestModel("api", "web")
	now := time.Unix(1_000_000, 0)
	m.clock = func() time.Time { return now }
	m = palType(m, "abc")
	for i := 0; i < 12; i++ {
		now = now.Add(30 * time.Millisecond)
		var cmd tea.Cmd
		m, cmd = palPress(m, palBS)
		if cmd != nil {
			t.Fatalf("held ⌫ %d left the lobby", i+1)
		}
	}
	if m.pal.query != "" || m.pal.active() {
		t.Fatalf("query %q after holding ⌫", m.pal.query)
	}
	now = now.Add(400 * time.Millisecond)
	if _, cmd := palPress(m, palBS); cmd == nil {
		t.Error("a ⌫ after a quiet gap did not leave")
	}
	// Esc on an empty query leaves with no gap needed.
	if _, cmd := palPress(m, palEsc); cmd == nil {
		t.Error("esc on an empty query did not leave")
	}
	// A held ⌫ in a panel empties its query and does not close it.
	m.snap.Sessions[1].HeadPane = "%2"
	m = palType(m, "web")
	m, _ = palPress(m, palRight)
	m = palType(m, "wr")
	for i := 0; i < 6; i++ {
		now = now.Add(30 * time.Millisecond)
		m, _ = palPress(m, palBS)
	}
	if m.pal.panel != "web" {
		t.Errorf("held ⌫ closed the panel")
	}
	now = now.Add(400 * time.Millisecond)
	if m, _ = palPress(m, palBS); m.pal.panel != "" || m.pal.query != "web" {
		t.Errorf("quiet ⌫: panel %q query %q, want the main list back", m.pal.panel, m.pal.query)
	}
}

func TestPaletteSpaceEmptyTogglesConduct(t *testing.T) {
	m := palTestModel("api", "web")
	was := m.standby
	m, cmd := palPress(m, palSpace)
	if m.standby == was || cmd == nil {
		t.Errorf("standby %v→%v cmd %v, want toggled and published", was, m.standby, cmd != nil)
	}
	if m.pal.active() {
		t.Errorf("space typed %q", m.pal.query)
	}
}

func TestPaletteSpaceMidQueryIsText(t *testing.T) {
	m := palTestModel("api", "web")
	was := m.standby
	m = palType(m, "later today")
	if m.pal.query != "later today" || m.standby != was {
		t.Errorf("query %q standby %v", m.pal.query, m.standby)
	}
}

// Every printable key is search text, the old lobby letters included.
func TestPaletteLettersAreText(t *testing.T) {
	m := palTestModel("api", "web")
	m = palType(m, "jkqR/?vcX")
	if m.pal.query != "jkqR/?vcX" {
		t.Errorf("query %q", m.pal.query)
	}
	if m.sel != 0 || m.restart || m.helpVisible || m.compact || m.previewHidden {
		t.Errorf("a letter acted: sel %d restart %v help %v compact %v preview %v",
			m.sel, m.restart, m.helpVisible, m.compact, m.previewHidden)
	}
}

// On an empty query the arrows move the lobby's cursor, Enter jumps to its
// row.
func TestPaletteEmptyQueryMovesCursor(t *testing.T) {
	m := palTestModel("api", "web", "scratch")
	m, _ = palPress(m, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyCtrlN})
	if m.sel != 2 {
		t.Errorf("sel %d, want 2", m.sel)
	}
	m, _ = palPress(m, tea.KeyMsg{Type: tea.KeyUp})
	if m.sel != 1 {
		t.Errorf("sel %d, want 1", m.sel)
	}
	if _, cmd := palPress(m, palEnter); cmd == nil {
		t.Error("enter: no switch")
	}
	// With a query the arrows move the highlight instead.
	m = palType(m, "s")
	sel := m.sel
	before := m.pal.sel
	m, _ = palPress(m, tea.KeyMsg{Type: tea.KeyDown})
	if m.sel != sel || m.pal.sel == before {
		t.Errorf("down with a query: lobby sel %d→%d, palette %d→%d", sel, m.sel, before, m.pal.sel)
	}
}

// → opens the highlighted session's panel; ← brings the query back.
func TestPalettePanelKeys(t *testing.T) {
	m := palTestModel("api", "web")
	m.snap.Sessions[1].HeadPane = "%2"
	m = palType(m, "web")
	if got := palSelected(m); got != "web" {
		t.Fatalf("selected %q", got)
	}
	m, _ = palPress(m, palRight)
	if m.pal.panel != "web" || m.pal.query != "" {
		t.Fatalf("panel %q query %q", m.pal.panel, m.pal.query)
	}
	m, _ = palPress(m, palLeft)
	if m.pal.panel != "" || m.pal.query != "web" {
		t.Errorf("closed: panel %q query %q", m.pal.panel, m.pal.query)
	}
	// ⌫ on the panel's empty query closes it, not the lobby.
	m, _ = palPress(m, palRight)
	m, cmd := palPress(m, palBS)
	if m.pal.panel != "" || cmd != nil {
		t.Errorf("⌫ in panel: panel %q cmd %v", m.pal.panel, cmd != nil)
	}
}

// A sleeper's panel offers Wake and nothing else.
func TestPalettePanelSleeperOnlyWake(t *testing.T) {
	m := swSleeperModel()
	m.pal.panel = "nap"
	items := m.palItems()
	if len(items) != 1 || items[0].act.kind != swActWake || items[0].act.arg != "nap" {
		t.Errorf("sleeper panel %v, want Wake alone", palTitles(m))
	}
}

// A panel-gone restore to an empty query lets the target go.
func TestPalettePanelGoneClearsTarget(t *testing.T) {
	m := palTestModel("api", "web")
	m.pal.target = "api"
	m.pal.panel = "gone"
	m.palReselect()
	if m.pal.target != "" || m.pal.active() {
		t.Errorf("target %q active %v", m.pal.target, m.pal.active())
	}
}

// The lobby's own one-letter keys live on as actions: the letter and Enter
// do what the key did.
func TestPaletteLobbyKeyActions(t *testing.T) {
	quits := func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}
	cases := []struct {
		key, label string
		check      func(*testing.T, swModel, swModel, tea.Cmd)
	}{
		{"v", "Hide preview", func(t *testing.T, was, m swModel, _ tea.Cmd) {
			if m.previewOff() == was.previewOff() {
				t.Errorf("preview off %v, want flipped", m.previewOff())
			}
		}},
		{"c", "Compact list", func(t *testing.T, _, m swModel, cmd tea.Cmd) {
			if !m.compact || cmd == nil {
				t.Errorf("compact %v cmd %v, want compact and saved", m.compact, cmd != nil)
			}
		}},
		{"?", "Help", func(t *testing.T, _, m swModel, _ tea.Cmd) {
			if !m.helpVisible || m.helpOffset != 0 {
				t.Errorf("help %v offset %d", m.helpVisible, m.helpOffset)
			}
		}},
		{"q", "Quit switchboard", func(t *testing.T, _, m swModel, cmd tea.Cmd) {
			if !quits(cmd) || m.restart {
				t.Errorf("quit %v restart %v, want a plain quit", quits(cmd), m.restart)
			}
		}},
		{"R", "Restart switchboard", func(t *testing.T, _, m swModel, cmd tea.Cmd) {
			if !quits(cmd) || !m.restart {
				t.Errorf("quit %v restart %v, want a restart", quits(cmd), m.restart)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.key, func(t *testing.T) {
			was := palTestModel("api", "web")
			was.height = 46
			was.compactPath = t.TempDir() + "/compact"
			m := palType(was, c.key)
			if got := palSelected(m); got != c.label {
				t.Fatalf("%s selects %q, want %q", c.key, got, c.label)
			}
			m, cmd := palPress(m, palEnter)
			if m.pal.active() {
				t.Errorf("palette still active (query %q)", m.pal.query)
			}
			c.check(t, was, m, cmd)
		})
	}
	// The toggles say which way they flip.
	m := palTestModel("api")
	m.previewHidden, m.compact = true, true
	if got := palSelected(palType(m, "v")); got != "Show preview" {
		t.Errorf("hidden preview: v selects %q", got)
	}
	if got := palSelected(palType(m, "c")); got != "Full list" {
		t.Errorf("compact list: c selects %q", got)
	}
}

// X and Enter asks in a dialog; only a second Enter forgets. Esc goes back
// to the search, and any other key is nothing there.
func TestPaletteForgetConfirms(t *testing.T) {
	m := forgetModel(t)
	m = palType(m, "X")
	if got := palSelected(m); got != "Forget nap…" {
		t.Fatalf("X selects %q", got)
	}
	m, _ = palPress(m, palEnter)
	if len(readSleepRecords(sleepDirFn())) != 1 {
		t.Fatal("X and Enter must not forget yet")
	}
	// An earlier run's failure arriving meanwhile is not this dialog's: it
	// waits on the status line, through the dialog's keys, until one closes it.
	next, _ := m.Update(palErrMsg{errors.New("boom")})
	m = palType(next.(swModel), "a")
	if l := dialogLines(m); len(l) == 0 || l[0] != "Forget nap" || palLineOf(l, "boom") >= 0 || swStatusText(m) != "boom" {
		t.Errorf("want boom on the status line, not in the dialog:\n%s", m.View())
	}
	for _, k := range []tea.KeyMsg{palEsc, palCtrlC} {
		closed, _ := palPress(m, k)
		if dialogLines(closed) != nil || swStatusText(closed) != "boom" {
			t.Errorf("after %q: status %q, want boom", k, swStatusText(closed))
		}
		if closed = palType(closed, "a"); strings.Contains(closed.View(), "boom") {
			t.Errorf("boom kept after a key:\n%s", closed.View())
		}
	}
	m, _ = palPress(palPause(m), palEnter)
	if len(readSleepRecords(sleepDirFn())) != 0 {
		t.Fatal("the second Enter must forget")
	}
	if _, ok := m.snap.session("nap"); ok {
		t.Error("the forgotten sleeper's row must go")
	}

	// Esc cancels, and does not leave the lobby.
	m = forgetModel(t)
	m = palType(m, "X")
	m, cmd := palPress(m, palEnter, palEsc)
	if cmd != nil || dialogLines(m) != nil || m.pal.query != "X" {
		t.Errorf("esc: cmd %v, query %q, dialog %q", cmd != nil, m.pal.query, dialogLines(m))
	}
	// Another key neither forgets nor is typed anywhere.
	m, _ = palPress(m, palEnter)
	m = palType(m, "a")
	if l := dialogLines(m); len(l) == 0 || l[0] != "Forget nap" || m.pal.query != "X" {
		t.Errorf("after a: dialog %q query %q", l, m.pal.query)
	}
	if len(readSleepRecords(sleepDirFn())) != 1 {
		t.Fatal("a typed key must not forget")
	}
}

// Every sleeper has a Forget row; an awake fleet has none.
func TestPaletteForgetRows(t *testing.T) {
	m := forgetModel(t)
	palSelectRow(&m, "api")
	m = palType(m, "forget")
	if !slices.Contains(palTitles(m), "Forget nap…") {
		t.Errorf("titles %v, want Forget nap…", palTitles(m))
	}
	m = palTestModel("api", "web")
	m = palType(m, "forget")
	for _, ti := range palTitles(m) {
		if strings.HasPrefix(ti, "Forget") {
			t.Errorf("awake fleet offers %q", ti)
		}
	}
}

// While the restore strip shows, its choices are actions found by its old
// letters and their words; without it they are not offered.
func TestPaletteRestoreActions(t *testing.T) {
	offer := func() swModel {
		m := palTestModel("api", "web")
		m.restore = &swRestoreOffer{lost: []lostSession{lostRec("a", "1", "/p", "", 1, false)}}
		m.restoreArchive = func(*swRestoreOffer) {}
		return m
	}
	m := palType(offer(), "s")
	if got := palSelected(m); got != "Restore…" {
		t.Fatalf("s selects %q", got)
	}
	m, _ = palPress(m, palEnter)
	if m.restore == nil || !m.restore.picking {
		t.Fatal("s and Enter did not open the restore picker")
	}

	m = palType(offer(), "r")
	if got := palSelected(m); got != "Restore all" {
		t.Fatalf("r selects %q", got)
	}
	m, cmd := palPress(m, palEnter)
	if m.restore == nil || !m.restore.busy || cmd == nil {
		t.Error("r and Enter did not start restoring")
	}

	archived := false
	m = offer()
	m.restoreArchive = func(*swRestoreOffer) { archived = true }
	m = palType(m, "x")
	if got := palSelected(m); got != "Dismiss restore" {
		t.Fatalf("x selects %q", got)
	}
	m, cmd = palPress(m, palEnter)
	if cmd == nil {
		t.Fatal("x and Enter archived nothing")
	}
	cmd() // the archiving
	if m.restore != nil || !archived {
		t.Errorf("x and Enter: restore %v archived %v, want dismissed and archived", m.restore, archived)
	}

	// By their words too.
	if got := palSelected(palType(offer(), "dismiss")); got != "Dismiss restore" {
		t.Errorf("dismiss selects %q", got)
	}
	// A finished restore with something left offers Retry and Dismiss.
	m = offer()
	m.restore.total, m.restore.failed = 1, []string{"a: boom"}
	if got := palSelected(palType(m, "x")); got != "Dismiss restore" {
		t.Errorf("finished: x selects %q", got)
	}
	retry := palType(m, "r")
	if got := palSelected(retry); got != "Retry restore" {
		t.Errorf("finished: r selects %q", got)
	}
	if retry, cmd = palPress(retry, palEnter); !retry.restore.busy || cmd == nil {
		t.Error("r and Enter did not retry")
	}
	m = offer()
	m.restore.total, m.restore.failed = 1, []string{"a: boom"}
	m = palType(m, "restore")
	for _, ti := range palTitles(m) {
		if ti == "Restore all" || ti == "Restore…" {
			t.Errorf("finished restore offers %q", ti)
		}
	}
	// No strip, no rows.
	m = palType(palTestModel("api"), "restore")
	for _, ti := range palTitles(m) {
		if ti == "Restore all" || ti == "Restore…" || ti == "Dismiss restore" {
			t.Errorf("no strip, yet %q is offered", ti)
		}
	}
}

// Quit and Restart switchboard answer only to their own letter or to two or
// more typed characters that begin one of their words: a stray letter and
// Enter must never quit the lobby.
func TestPaletteQuitNeedsLetterOrWord(t *testing.T) {
	quits := func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}
	for _, c := range []struct {
		query         string
		quit, restart bool
	}{
		{"e", false, false},
		{"x", false, false},
		{"ex", true, false},
		{"exit", true, false},
		{"q", true, false},
		{"R", true, true},
	} {
		m := palType(palTestModel("api", "web"), c.query)
		m, cmd := palPress(m, palEnter)
		if quits(cmd) != c.quit || m.restart != c.restart {
			t.Errorf("%q↵: quit %v restart %v, want %v %v", c.query, quits(cmd), m.restart, c.quit, c.restart)
		}
	}
	for _, q := range []string{"r", "e", "x", "q"} {
		for _, ti := range palTitles(palType(palTestModel("api"), q)) {
			if ti == "Restart switchboard" || (q != "q" && ti == "Quit switchboard") {
				t.Errorf("%q lists %q", q, ti)
			}
		}
	}
}

// palBackRec swaps backToOrigin's moves for recorders: target is the
// session switched to, "-l" for tmux's last session, "" for no move.
func palBackRec(t *testing.T) *string {
	t.Helper()
	got := new(string)
	oldSw, oldLast := swBackSwitch, swBackLast
	swBackSwitch = func(_, target string, _ *bannerCard) tea.Cmd {
		*got = target
		return func() tea.Msg { return nil }
	}
	swBackLast = func(string) tea.Cmd {
		*got = "-l"
		return func() tea.Msg { return nil }
	}
	t.Cleanup(func() { swBackSwitch, swBackLast = oldSw, oldLast })
	return got
}

// Cmd+S from remix walked away from it, so the conductor snoozed it. Esc
// takes the user back there, and the snooze goes: returning is not a skip.
func TestBackToOriginUnsnoozes(t *testing.T) {
	got := palBackRec(t)
	m := palTestModel("api", "remix")
	m.cond.snoozed["remix"] = swSnooze{since: time.Unix(1, 0), at: time.Now()}
	m.arrivedFrom = "remix"
	_, cmd := palPress(m, palEsc)
	if cmd == nil || *got != "remix" {
		t.Fatalf("esc: cmd %v, switched to %q, want remix", cmd != nil, *got)
	}
	if _, ok := m.cond.snoozed["remix"]; ok {
		t.Error("remix still snoozed after going back to it")
	}
	// ⌫ after a quiet gap does the same.
	*got = ""
	m.cond.snoozed["remix"] = swSnooze{since: time.Unix(1, 0), at: time.Now()}
	if _, cmd := palPress(m, palBS); cmd == nil || *got != "remix" {
		t.Errorf("⌫: switched to %q, want remix", *got)
	}
	if _, ok := m.cond.snoozed["remix"]; ok {
		t.Error("⌫: remix still snoozed")
	}
}

// With no arrival recorded, Esc goes to tmux's last session, as before.
func TestBackWithoutArrivalSwitchesLast(t *testing.T) {
	got := palBackRec(t)
	m := palTestModel("api", "remix")
	if _, cmd := palPress(m, palEsc); cmd == nil || *got != "-l" {
		t.Errorf("esc: switched to %q, want the last session", *got)
	}
}

// The Back row names where the user came from, is found by its verb, and
// runs backToOrigin; it is gone with no origin.
func TestBackActionLabelNamesOrigin(t *testing.T) {
	got := palBackRec(t)
	m := palTestModel("api", "remix")
	for _, it := range palTitles(palType(m, "back")) {
		if strings.HasPrefix(it, "Back to") {
			t.Errorf("no origin: %q listed", it)
		}
	}
	m.arrivedFrom = "remix"
	m.cond.snoozed["remix"] = swSnooze{since: time.Unix(1, 0), at: time.Now()}
	acts := m.palActions()
	i := slices.IndexFunc(acts, func(a switcherAction) bool { return a.kind == swActBack })
	if i < 0 || acts[i].label != "Back to remix" {
		t.Fatalf("Back action: %v", acts)
	}
	if j := slices.IndexFunc(acts, func(a switcherAction) bool { return a.kind == swActNew }); j < i {
		t.Errorf("Back at %d, after New at %d: the popup led with it", i, j)
	}
	for _, q := range []string{"back", "return"} {
		if sel := palSelected(palType(m, q)); sel != "Back to remix" {
			t.Errorf("%s: selected %q, want Back to remix", q, sel)
		}
	}
	m2, cmd := palPress(palType(m, "back"), palEnter)
	if cmd == nil || *got != "remix" {
		t.Errorf("back↵: switched to %q, want remix", *got)
	}
	if _, ok := m2.cond.snoozed["remix"]; ok {
		t.Error("back↵: remix still snoozed")
	}
}

// Cmd+S is a lobby arrival like any other: conducting, with a session
// waiting, the conductor moves the client on.
func TestCmdSArrivalConductsAsUsual(t *testing.T) {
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
	// The cmds are not run: they would reach the suite's tmux server.
	next, _ := m.Update(swSnapshotMsg{at: now, snap: arrived})
	m = next.(swModel)
	if m.arrivedFrom != "remix" {
		t.Errorf("arrivedFrom %q, want remix", m.arrivedFrom)
	}
	next, _ = m.Update(swSnapshotMsg{at: now, snap: arrived})
	m = next.(swModel)
	if m.cond.phase != swEscorting || m.cond.escortee != "api" {
		t.Errorf("phase %v escortee %q, want escorting api", m.cond.phase, m.cond.escortee)
	}
	// Leaving the lobby forgets the origin.
	gone := arrived
	gone.Clients = map[string]string{"/dev/ttys001": "api"}
	next, _ = m.Update(swSnapshotMsg{at: now, snap: gone})
	if got := next.(swModel).arrivedFrom; got != "" {
		t.Errorf("after leaving: arrivedFrom %q", got)
	}
}

// Cmd+S pressed in the lobby sends Down: it moves the highlight with
// nothing typed, with a query, and inside a morph's list.
func TestCmdSInLobbyMovesDown(t *testing.T) {
	down := tea.KeyMsg{Type: tea.KeyDown}
	m := palTestModel("api", "web", "remix")
	if n, _ := palPress(m, down); n.sel != 1 {
		t.Errorf("empty query: sel %d, want 1", n.sel)
	}
	q := palType(m, "e")
	before := q.pal.sel
	if n := len(q.palItems()); n < 2 {
		t.Fatalf("query %q matches %d items; need at least 2 for the Down check", "e", n)
	}
	if n, _ := palPress(q, down); n.pal.sel == before {
		t.Errorf("query: highlight stayed at %d", before)
	}
	m.palDefers = []liveDefer{{name: "api", mark: "1", event: "deploy"}, {name: "web", mark: "1", event: "build"}}
	e, _ := palPress(palType(m, "emit"), palSpace)
	if e.pal.morph == nil {
		t.Fatalf("emit did not morph")
	}
	if n, _ := palPress(e, down); n.pal.morph == nil || palLineOf(dialogLines(n), "▸ Emit @deploy") < 0 {
		t.Errorf("emit morph: down did not reach the second event: %q", dialogLines(n))
	}
}

// Another client arriving is not the conductor's client's origin: Back
// would send the wrong client there.
func TestArrivalOfOtherClientNoOrigin(t *testing.T) {
	now := time.Now()
	m := palTestModel("api", "remix")
	m.snap.Clients = map[string]string{"/dev/ttys001": "switchboard", "/dev/ttys002": "remix"}
	m.standby = true
	arrived := m.snap
	arrived.Clients = map[string]string{"/dev/ttys001": "switchboard", "/dev/ttys002": "switchboard"}
	arrived.ClientLast = map[string]string{"/dev/ttys002": "remix"}
	next, _ := m.Update(swSnapshotMsg{at: now, snap: arrived})
	if got := next.(swModel).arrivedFrom; got != "" {
		t.Errorf("arrivedFrom %q from another client's arrival", got)
	}
}

// The origin session ending while the user is in the lobby: the Back row
// would name a session that is gone, and Esc would switch to nothing.
func TestBackForgetsAnOriginThatEnded(t *testing.T) {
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
	// remix ends; the client is still in the lobby.
	ended := arrived
	ended.Sessions = []swSession{arrived.Sessions[0]}
	next, _ = m.Update(swSnapshotMsg{at: now, snap: ended})
	m = next.(swModel)
	if m.arrivedFrom != "" {
		t.Errorf("arrivedFrom %q after its session ended, want empty", m.arrivedFrom)
	}
	for _, a := range m.palActions() {
		if a.kind == swActBack {
			t.Errorf("Back row %q still offered", a.label)
		}
	}
}

// Forget's question does not lapse: it is a dialog, so an Enter however much
// later answers it, and never wakes the selected sleeper.
func TestPaletteForgetDoesNotExpire(t *testing.T) {
	calls := recordWakes(t)
	m := forgetModel(t)
	now := time.Now()
	m.clock = func() time.Time { return now }
	m = palType(m, "X")
	m, _ = palPress(m, palEnter)
	now = now.Add(time.Hour)
	if l := dialogLines(m); len(l) == 0 || l[0] != "Forget nap" {
		t.Fatalf("the question is gone:\n%s", m.View())
	}
	m, _ = palPress(m, palEnter)
	if len(readSleepRecords(sleepDirFn())) != 0 || len(*calls) != 0 {
		t.Errorf("records %d wakes %d, want nap forgotten", len(readSleepRecords(sleepDirFn())), len(*calls))
	}
}
