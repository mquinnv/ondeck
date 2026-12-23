package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var palTab = tea.KeyMsg{Type: tea.KeyTab}

// morphModel is a lobby with projects acme, beta and zapi under one root,
// one live session and no closed records.
func morphModel(t *testing.T) swModel {
	t.Helper()
	m := reopenModel(t)
	m.cond.client = "/dev/ttys001"
	m.projectDirs = []string{swPickRoot(t, "acme", "beta", "zapi")}
	m.snap.Sessions = []swSession{{Name: "work", HeadPane: "%1"}}
	return m
}

func TestMorphTabCompletesNew(t *testing.T) {
	m := palType(morphModel(t), "new")
	m, _ = palPress(m, palTab)
	if m.pal.morph == nil || m.pal.morph.act.kind != swActNew || !m.creating {
		t.Fatalf("morph=%+v creating=%v", m.pal.morph, m.creating)
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "┌ New session ─") {
		t.Errorf("no dialog:\n%s", v)
	}
	if !strings.Contains(v, "acme") {
		t.Errorf("the picker's rows are the list:\n%s", v)
	}
}

func TestMorphEnterCompletesNew(t *testing.T) {
	m := palType(morphModel(t), "n")
	m, _ = palPress(m, palEnter)
	if m.pal.morph == nil || m.pal.morph.act.kind != swActNew || !m.creating {
		t.Fatalf("morph=%+v creating=%v", m.pal.morph, m.creating)
	}
}

// Tab on a highlight that does not morph still moves down.
func TestMorphTabMovesOnPlainRow(t *testing.T) {
	m := palType(morphModel(t), "wor")
	if it, ok := m.palHighlighted(); !ok || it.isAction {
		t.Fatalf("highlight = %+v", it)
	}
	sel := m.pal.sel
	m, _ = palPress(m, palTab)
	if m.pal.morph != nil || m.pal.sel == sel {
		t.Fatalf("tab: morph=%+v sel %d -> %d", m.pal.morph, sel, m.pal.sel)
	}
}

func TestMorphSpaceCompletes(t *testing.T) {
	cases := []struct {
		typed string
		kind  switcherActionKind // the morph's, when one opens
		want  bool
		query string // the query when none does
	}{
		{"n ", swActNew, true, ""},
		{"new ", swActNew, true, ""},
		{"ne ", 0, false, "ne "},
		{"later today", 0, false, "later today"},
		{"u ", swActReopen, true, ""},
	}
	for _, c := range cases {
		m := palType(morphModel(t), c.typed)
		if got := m.pal.morph != nil; got != c.want {
			t.Errorf("%q: morph = %+v, want open %v", c.typed, m.pal.morph, c.want)
			continue
		}
		if c.want && m.pal.morph.act.kind != c.kind {
			t.Errorf("%q: morph kind = %v, want %v", c.typed, m.pal.morph.act.kind, c.kind)
		}
		if !c.want && m.pal.query != c.query {
			t.Errorf("%q: query = %q, want %q", c.typed, m.pal.query, c.query)
		}
	}
	// Space completes by key or by the label's first word, whatever the
	// action: Defer's too.
	def := switcherAct(swSession{Name: "work"}, swActDefer, "d", "Defer…", "block", "later")
	for q, want := range map[string]bool{"defer": true, "Defer": true, "d": true, "D": false, "def": false, "later": false} {
		if got := swSpaceCompletes(q, def); got != want {
			t.Errorf("swSpaceCompletes(%q, Defer) = %v, want %v", q, got, want)
		}
	}
}

func TestMorphArgFiltersProjects(t *testing.T) {
	m := palType(morphModel(t), "new acm")
	if m.pal.morph == nil || m.pal.morph.arg != "acm" || m.createInput != "acm" {
		t.Fatalf("morph=%+v createInput=%q", m.pal.morph, m.createInput)
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "› acm▌") || strings.Contains(v, "zapi") {
		t.Errorf("view:\n%s", v)
	}
	m, cmd := palPress(m, palEnter)
	if m.creating || m.pal.active() {
		t.Fatalf("enter must launch and close the morph: creating=%v pal=%+v", m.creating, m.pal)
	}
	q, _ := swCaptureLaunch(t, cmd)
	if filepath.Base(q) != "acme" {
		t.Errorf("launched %q, want the acme project", q)
	}
}

// Letters a picker once took as commands are text in a morph: j is not
// down, q does not close the Reopen picker.
func TestMorphLettersAreText(t *testing.T) {
	m := palType(morphModel(t), "u jq")
	if m.reopen == nil || m.pal.morph == nil || m.pal.morph.arg != "jq" {
		t.Fatalf("reopen=%v morph=%+v", m.reopen, m.pal.morph)
	}
}

// With no project matching, enter hands the text to the launcher, as the
// picker always has.
func TestMorphNewFallsBackToQuery(t *testing.T) {
	m := palType(morphModel(t), "new ~/src/other")
	_, cmd := palPress(m, palEnter)
	if q, _ := swCaptureLaunch(t, cmd); q != "~/src/other" {
		t.Errorf("launched %q", q)
	}
}

func TestMorphBackspaceGoesBack(t *testing.T) {
	m := palType(morphModel(t), "new ")
	m, _ = palPress(m, palBS)
	if m.pal.morph != nil || m.creating || m.pal.query != "new" {
		t.Fatalf("morph=%+v creating=%v query=%q", m.pal.morph, m.creating, m.pal.query)
	}
	// ⌫ with an argument edits it.
	m = palType(morphModel(t), "new ab")
	m, _ = palPress(m, palBS)
	if m.pal.morph == nil || m.pal.morph.arg != "a" || m.createInput != "a" {
		t.Fatalf("morph=%+v createInput=%q", m.pal.morph, m.createInput)
	}
}

// Esc drops the argument and gives the search back.
func TestMorphEscGoesBack(t *testing.T) {
	m := palType(morphModel(t), "new ac")
	m.pal.err = "old"
	m, _ = palPress(m, palEsc)
	if m.pal.morph != nil || m.pal.query != "new" || m.creating || m.pal.err != "" {
		t.Fatalf("pal=%+v creating=%v", m.pal, m.creating)
	}
}

func TestMorphReopen(t *testing.T) {
	m := reopenModel(t, recentClosed("alpha", "i1", time.Minute), recentClosed("bravo", "i2", 2*time.Minute))
	m = palType(m, "u ")
	if m.pal.morph == nil || m.pal.morph.act.kind != swActReopen || m.reopen == nil {
		t.Fatalf("morph=%+v reopen=%v", m.pal.morph, m.reopen)
	}
	m = palType(m, "bra")
	if m.reopen.query != "bra" {
		t.Errorf("reopen filter = %q", m.reopen.query)
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "┌ Reopen a closed session ─") || !strings.Contains(v, "› bra▌") ||
		!strings.Contains(v, "bravo") || strings.Contains(v, "alpha") {
		t.Errorf("view:\n%s", v)
	}
	m, cmd := palPress(m, palEnter)
	if m.reopen != nil || !m.reopenBusy || cmd == nil || m.pal.active() {
		t.Fatalf("reopen=%v busy=%v cmd=%v pal=%+v", m.reopen, m.reopenBusy, cmd, m.pal)
	}
}

// A morph keeps the conductor and the poll-driven restart held, as the
// picker under it does, and the palette stays active.
func TestMorphHoldsConductorAndRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(p, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	stamp, _ := launchBinStampOf(p)
	if err := os.WriteFile(p, []byte("v2-longer"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(p, old, old)
	m := morphModel(t)
	m.launchBin, m.launchBinOK = stamp, true
	if !m.shouldAutoRestart(time.Now()) || !m.conductorFree(time.Now()) {
		t.Fatal("baseline: free and due a restart")
	}
	for _, typed := range []string{"new ", "u ", "d "} {
		mm := palType(m, typed)
		if !mm.pal.active() || mm.pal.morph == nil {
			t.Fatalf("%q: palette not active in a morph", typed)
		}
		if mm.shouldAutoRestart(time.Now()) || mm.conductorFree(time.Now()) {
			t.Errorf("%q: a morph must hold the conductor and the restart", typed)
		}
	}
}

// A picker opened without a morph draws the same dialog and has its own keys.
func TestPickerWithoutMorph(t *testing.T) {
	m := morphModel(t)
	m.openNewPicker(false, time.Now())
	if v := ansi.Strip(m.View()); !strings.Contains(v, "┌ New session") {
		t.Errorf("no box:\n%s", v)
	}
	m, _ = palPress(m, swRunes("acm"))
	if m.createInput != "acm" || m.pal.active() {
		t.Errorf("createInput=%q pal=%+v", m.createInput, m.pal)
	}
}

// An error shows in the open dialog.
func TestMorphShowsError(t *testing.T) {
	m := palType(morphModel(t), "new ")
	m.pal.err = "boom"
	if l := dialogLines(m); palLineOf(l, "boom") != 2 || strings.Count(m.View(), "boom") != 1 {
		t.Errorf("want the error once, under the input:\n%s", ansi.Strip(m.View()))
	}
}

// deferMorphModel is a lobby whose cursor is on remix-3, a live session
// with a head, among others, and two sleepers, alpha and bravo.
func deferMorphModel(t *testing.T) swModel {
	t.Helper()
	m := morphModel(t)
	m.snap.Sessions = []swSession{
		{Name: "remix-3", HeadPane: "%3", State: "Idle", Created: 300},
		{Name: "phenix-2", HeadPane: "%4", State: "Idle", Created: 400},
	}
	m.sleepers = map[string]sleepRecord{}
	for _, n := range []string{"alpha", "bravo"} {
		rec := testSleepRecord(n, "sid-"+n)
		m.sleepers[n] = rec
		m.snap.Sessions = append(m.snap.Sessions, sleeperSession(rec))
	}
	m.sel = 0
	return m
}

var palCtrlC = tea.KeyMsg{Type: tea.KeyCtrlC}

// Every kind that morphs has each piece of its morph: none can be missed
// and fail silently.
func TestMorphKindsComplete(t *testing.T) {
	want := []switcherActionKind{swActNew, swActNewAccounts, swActReopen, swActEmit, swActWake,
		swActDefer, swActDeferEdit, swActDeferToday, swActDeferAt, swActSleep, swActSleepEdit, swActForget, swActTransfer}
	for _, k := range want {
		if !swMorphs(k) {
			t.Errorf("kind %v does not morph", k)
		}
	}
	if len(swMorphTable) != len(want) {
		t.Errorf("table has %d kinds, want %d", len(swMorphTable), len(want))
	}
	for k, ops := range swMorphTable {
		if ops.open == nil || ops.close == nil || ops.isOpen == nil || ops.key == nil ||
			ops.dialog.title == nil || (ops.dialog.input == nil) != (k == swActTransfer) || ops.dialog.rows == nil || ops.dialog.footer == nil ||
			(ops.setArg == nil) == (ops.argOf == nil) {
			t.Errorf("kind %v: incomplete ops %+v", k, ops)
		}
	}
}

// d, a space, the blocker, Enter: remix-3 is deferred on it, the prompt's
// own enter path writing the mark.
func TestMorphDeferTypesBlocker(t *testing.T) {
	writes := captureDeferWrites(t)
	m := palType(deferMorphModel(t), "d ")
	if m.pal.morph == nil || m.pal.morph.act.kind != swActDefer || !m.deferring || m.deferName != "remix-3" {
		t.Fatalf("morph=%+v deferring=%v name=%q", m.pal.morph, m.deferring, m.deferName)
	}
	m = palType(m, "waiting on CI")
	if m.deferInput != "waiting on CI" || m.pal.morph.arg != "waiting on CI" {
		t.Fatalf("input %q arg %q", m.deferInput, m.pal.morph.arg)
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "┌ Defer remix-3 ─") || !strings.Contains(v, "› waiting on CI▌") {
		t.Errorf("dialog:\n%s", v)
	}
	if !m.pal.active() || m.conductorFree(time.Now()) {
		t.Error("a defer morph keeps the palette active and the conductor held")
	}
	m, cmd := palPress(m, palEnter)
	if m.deferring || m.pal.active() {
		t.Fatalf("enter must defer and close: deferring=%v pal=%+v", m.deferring, m.pal)
	}
	got := runDeferCmd(t, writes, cmd)
	if want := deferLinkedArgs("%3", deferOnValue, "waiting on CI", deferLink{}); !reflect.DeepEqual(got, want) {
		t.Errorf("write = %v, want %v", got, want)
	}
}

// The defer morph's list is the prompt's completions, narrowed by the
// argument; its error stays visible.
func TestMorphDeferListsCompletions(t *testing.T) {
	m := palType(deferMorphModel(t), "d ")
	if l := dialogLines(m); palLineOf(l, "phenix-2") < 0 {
		t.Errorf("completions missing:\n%s", strings.Join(l, "\n"))
	}
	m = palType(m, "zz")
	m.pal.err = "boom"
	if l := dialogLines(m); palLineOf(l, "phenix-2") >= 0 || palLineOf(l, "boom") < 0 {
		t.Errorf("filtered list or error:\n%s", strings.Join(l, "\n"))
	}
}

func TestMorphEditBlockerPrefills(t *testing.T) {
	m := deferMorphModel(t)
	m.snap.Sessions[0].Deferred = true
	m.snap.Sessions[0].DeferReason = "waiting on Ana"
	m = palType(m, "D ")
	if m.pal.morph == nil || m.pal.morph.act.kind != swActDeferEdit {
		t.Fatalf("morph=%+v", m.pal.morph)
	}
	if m.pal.morph.arg != "waiting on Ana" || m.deferInput != "waiting on Ana" || !m.deferEditing {
		t.Fatalf("arg %q input %q editing %v", m.pal.morph.arg, m.deferInput, m.deferEditing)
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "┌ Edit remix-3's blocker ─") || !strings.Contains(v, "› waiting on Ana▌") {
		t.Errorf("view:\n%s", v)
	}
}

// Defer until… is reached by its word, and Enter opens the time selector.
func TestMorphDeferUntilOpensSelector(t *testing.T) {
	m := palType(deferMorphModel(t), "until")
	m, _ = palPress(m, palEnter)
	if m.pal.morph == nil || (m.pal.morph.act.kind != swActDeferToday && m.pal.morph.act.kind != swActDeferAt) {
		t.Fatalf("morph=%+v", m.pal.morph)
	}
	if !m.deferring || !m.deferUntil.open {
		t.Fatalf("deferring=%v until=%+v", m.deferring, m.deferUntil)
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "⧗ until") {
		t.Errorf("the selector is not drawn:\n%s", v)
	}
}

func TestMorphEmitNewEvent(t *testing.T) {
	var got []string
	m := deferMorphModel(t)
	m.emitFn = func(name string) error { got = append(got, name); return nil }
	m = palType(m, "emit ")
	if m.pal.morph == nil || m.pal.morph.act.kind != swActEmit {
		t.Fatalf("emit space: morph=%+v query=%q", m.pal.morph, m.pal.query)
	}
	m = palType(m, "@deploy")
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Emit @deploy (new)") {
		t.Errorf("view:\n%s", v)
	}
	m, cmd := palPress(m, palEnter)
	if m.pal.active() {
		t.Errorf("palette still active: %+v", m.pal)
	}
	if cmd == nil {
		t.Fatal("no emit")
	}
	cmd()
	if !reflect.DeepEqual(got, []string{"deploy"}) {
		t.Errorf("emitted %v", got)
	}
}

// Wake lists the sleepers, narrowed by the argument; Enter opens that
// sleeper's wake prompt.
func TestMorphWakeFilters(t *testing.T) {
	m := palType(deferMorphModel(t), "wake ")
	if m.pal.morph == nil || m.pal.morph.act.kind != swActWake {
		t.Fatalf("morph=%+v query=%q", m.pal.morph, m.pal.query)
	}
	if l := dialogLines(m); palLineOf(l, "alpha") < 0 || palLineOf(l, "bravo") < 0 {
		t.Errorf("all sleepers listed:\n%s", strings.Join(l, "\n"))
	}
	m = palType(m, "bra")
	if l := dialogLines(m); palLineOf(l, "alpha") >= 0 || palLineOf(l, "▸ bravo") < 0 {
		t.Errorf("filtered:\n%s", strings.Join(l, "\n"))
	}
	m, _ = palPress(m, palEnter)
	if m.pal.morph == nil || m.pal.morph.act.arg != "bravo" || !m.deferring || !m.deferWaking || m.deferName != "bravo" {
		t.Fatalf("morph=%+v deferring=%v waking=%v name=%q", m.pal.morph, m.deferring, m.deferWaking, m.deferName)
	}
}

// Forget lists the sleepers; Enter on one asks, and the next Enter forgets.
func TestMorphForgetConfirms(t *testing.T) {
	m := forgetModel(t)
	m = palType(m, "forget ")
	if m.pal.morph == nil || m.pal.morph.act.kind != swActForget {
		t.Fatalf("morph=%+v query=%q", m.pal.morph, m.pal.query)
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "nap") {
		t.Errorf("sleepers missing:\n%s", v)
	}
	m, _ = palPress(m, palEnter)
	if m.pal.morph == nil || m.pal.morph.act.arg != "nap" || len(readSleepRecords(sleepDirFn())) != 1 {
		t.Fatalf("morph=%+v", m.pal.morph)
	}
	if !strings.Contains(m.View(), "┌ Forget nap ─") {
		t.Fatalf("no confirmation:\n%s", m.View())
	}
	m, _ = palPress(palPause(m), palEnter)
	if len(readSleepRecords(sleepDirFn())) != 0 {
		t.Fatal("the confirming Enter must forget")
	}
}

// ⌫ on an empty argument gives back the search the morph was opened from.
func TestMorphBackRestoresSearch(t *testing.T) {
	for _, typed := range []string{"N", "n", "new", "d", "defer", "u"} {
		m := palType(deferMorphModel(t), typed+" ")
		if m.pal.morph == nil {
			t.Fatalf("%q: no morph", typed)
		}
		m, _ = palPress(m, palBS)
		if m.pal.morph != nil || m.pal.query != typed || m.deferring || m.creating || m.reopen != nil {
			t.Errorf("%q: morph=%+v query=%q deferring=%v", typed, m.pal.morph, m.pal.query, m.deferring)
		}
	}
	// Completed by Enter: the query as it was.
	m := palType(deferMorphModel(t), "until")
	m, _ = palPress(m, palEnter)
	for m.pal.morph != nil && m.deferUntil.reason != "" {
		m, _ = palPress(m, palBS)
	}
	m, _ = palPress(m, palBS)
	if m.pal.morph != nil || m.pal.query != "until" {
		t.Errorf("until: morph=%+v query=%q", m.pal.morph, m.pal.query)
	}
}

// Ctrl+C in a morph closes it and the search; it does not quit the lobby.
func TestMorphCtrlCCloses(t *testing.T) {
	for _, typed := range []string{"u ", "d ", "new ", "wake ", "emit "} {
		m := palType(deferMorphModel(t), typed)
		if m.pal.morph == nil {
			t.Fatalf("%q: no morph", typed)
		}
		m, cmd := palPress(m, palCtrlC)
		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Errorf("%q: ctrl+c quit", typed)
			}
		}
		if m.pal.active() || m.reopen != nil || m.deferring || m.creating {
			t.Errorf("%q: pal=%+v reopen=%v deferring=%v", typed, m.pal, m.reopen != nil, m.deferring)
		}
	}
}

// A defer prompt opened without the palette draws the same dialog, the
// search line below it left empty and without its cursor.
func TestDeferPromptWithoutMorph(t *testing.T) {
	m := deferMorphModel(t)
	m.openDeferPrompt(m.snap.Sessions[0])
	if !m.deferring || m.pal.active() {
		t.Fatalf("deferring=%v pal=%+v", m.deferring, m.pal)
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "┌ Defer remix-3 ─") || !strings.Contains(v, "enter defer") ||
		!strings.Contains(v, "›  search sessions") || strings.Count(v, "▌") != 1 {
		t.Errorf("view:\n%s", v)
	}
	m = palType(m, "CI")
	if m.deferInput != "CI" || m.pal.active() {
		t.Errorf("input %q pal %+v", m.deferInput, m.pal)
	}
}

// A Wake or Forget row that names its sleeper has nothing to pick: Enter
// opens that sleeper's own dialog. An event's row emits at once.
func TestMorphNamedSleeperRowsSkipPick(t *testing.T) {
	m := palType(deferMorphModel(t), "wake bravo")
	if m.pal.morph == nil || m.pal.morph.act.arg != "" {
		t.Fatalf("wake space: the bare action morphs, got %+v", m.pal.morph)
	}
	m = palType(deferMorphModel(t), "wak bravo")
	if got := palSelected(m); got != "Wake bravo…" {
		t.Fatalf("selected %q", got)
	}
	m, _ = palPress(m, palEnter)
	if m.pal.morph == nil || !m.deferWaking || m.deferName != "bravo" {
		t.Fatalf("named wake: morph=%+v waking=%v name=%q", m.pal.morph, m.deferWaking, m.deferName)
	}
	f := palType(forgetModel(t), "X")
	if got := palSelected(f); got != "Forget nap…" {
		t.Fatalf("X selects %q", got)
	}
	f, _ = palPress(f, palEnter)
	if f.pal.morph == nil || f.pal.morph.act.arg != "nap" {
		t.Fatalf("named forget: morph=%+v", f.pal.morph)
	}
	for kind, want := range map[switcherActionKind]bool{swActWake: true, swActForget: true, swActEmit: false} {
		if got := palMorphable(switcherItem{isAction: true, act: switcherAction{kind: kind, arg: "nap"}}); got != want {
			t.Errorf("%v with an arg morphs = %v, want %v", kind, got, want)
		}
	}
}

// A morph completed in a → panel goes back to that panel, with what was
// typed there, and ← then gives the main list its saved query.
func TestMorphBackInPanel(t *testing.T) {
	m := palType(deferMorphModel(t), "remix")
	if got := palSelected(m); got != "remix-3" {
		t.Fatalf("selected %q", got)
	}
	m, _ = palPress(m, palRight)
	if m.pal.panel != "remix-3" {
		t.Fatalf("panel %q", m.pal.panel)
	}
	m = palType(m, "d ")
	if m.pal.morph == nil || m.pal.morph.act.kind != swActDefer || m.deferName != "remix-3" {
		t.Fatalf("morph=%+v name=%q", m.pal.morph, m.deferName)
	}
	m, _ = palPress(m, palBS)
	if m.pal.morph != nil || m.deferring || m.pal.panel != "remix-3" || m.pal.query != "d" || m.pal.savedQuery != "remix" {
		t.Fatalf("after ⌫: morph=%+v deferring=%v panel=%q query=%q saved=%q",
			m.pal.morph, m.deferring, m.pal.panel, m.pal.query, m.pal.savedQuery)
	}
	m, _ = palPress(m, palLeft)
	if m.pal.panel != "" || m.pal.query != "remix" {
		t.Errorf("after ←: panel=%q query=%q", m.pal.panel, m.pal.query)
	}
}

// emitMorphModel is Emit's dialog over the events the polls list, with the
// names emitted.
func emitMorphModel(t *testing.T, events ...string) (swModel, *[]string) {
	t.Helper()
	var got []string
	m := deferMorphModel(t)
	m.emitFn = func(name string) error { got = append(got, name); return nil }
	m.palDefers = emitWaits(events...)
	return palType(m, "emit "), &got
}

func emitWaits(events ...string) []liveDefer {
	var out []liveDefer
	for _, e := range events {
		out = append(out, liveDefer{name: "w-" + e, mark: "1", event: e})
	}
	return out
}

// pressEmit is Enter, running what it returns.
func pressEmit(m swModel) swModel {
	m, cmd := palPress(m, palEnter)
	if cmd != nil {
		cmd()
	}
	return m
}

// The highlight stays on its event while others come and go; when the event
// itself goes, Enter runs nothing until the new highlight has been seen.
func TestMorphEmitHighlightFollowsEvent(t *testing.T) {
	m, got := emitMorphModel(t, "deploy", "zeta")
	m.palDefers = emitWaits("beta", "deploy", "zeta")
	m = dialogPoll(m, m.snap.Sessions...)
	if l := dialogLines(m); palLineOf(l, "▸ Emit @deploy") < 0 {
		t.Errorf("highlight moved:\n%s", strings.Join(l, "\n"))
	}
	if pressEmit(m); !reflect.DeepEqual(*got, []string{"deploy"}) {
		t.Errorf("emitted %v, want deploy", *got)
	}

	*got = nil
	m.palDefers = emitWaits("beta", "zeta")
	m = dialogPoll(m, m.snap.Sessions...)
	if l := dialogLines(m); palLineOf(l, "▸ Emit @beta") < 0 {
		t.Errorf("no fallback:\n%s", strings.Join(l, "\n"))
	}
	m = pressEmit(m)
	if l := dialogLines(m); len(*got) != 0 || palLineOf(l, "▸ Emit @beta") < 0 || palLineOf(l, "@deploy is gone") < 0 {
		t.Fatalf("emitted %v; want the dialog to say deploy went:\n%s", *got, strings.Join(l, "\n"))
	}
	if pressEmit(m); !reflect.DeepEqual(*got, []string{"beta"}) {
		t.Errorf("emitted %v, want beta on the next enter", *got)
	}
}

// The event log is read live, so it can move the list between polls.
func TestMorphEmitHighlightFollowsLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	log := func(name string) {
		if err := appendEvent(path, name, "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	log("deploy")
	var got []string
	m := deferMorphModel(t)
	m.events = newEventLogReader(path)
	m.emitFn = func(name string) error { got = append(got, name); return nil }
	m = palType(m, "emit ")
	log("beta")
	if l := dialogLines(m); palLineOf(l, "▸ Emit @deploy") < 0 || palLineOf(l, "  Emit @beta") < 0 {
		t.Errorf("highlight moved:\n%s", strings.Join(l, "\n"))
	}
	if pressEmit(m); !reflect.DeepEqual(got, []string{"deploy"}) {
		t.Errorf("emitted %v, want deploy", got)
	}

	// A new name that becomes known is still the one highlighted.
	got = nil
	m = palType(m, "gamma")
	log("gamma")
	if pressEmit(m); !reflect.DeepEqual(got, []string{"gamma"}) {
		t.Errorf("emitted %v, want gamma", got)
	}
}

// So with the Wake and Forget lists and their sleepers.
func TestMorphSleeperHighlightFollows(t *testing.T) {
	nap := func(name string) swSession { return swSession{Name: name, Sleeping: true, Context: -1} }
	for _, verb := range []string{"wake", "forget"} {
		m := deferMorphModel(t)
		m.snap.Sessions = []swSession{nap("bravo"), nap("delta")}
		m = palType(m, verb+" ")
		grown := dialogPoll(m, nap("alpha"), nap("bravo"), nap("delta"))
		if l := dialogLines(grown); palLineOf(l, "▸ bravo") < 0 {
			t.Errorf("%s: highlight moved:\n%s", verb, strings.Join(l, "\n"))
		}
		if grown, _ = palPress(grown, palEnter); grown.pal.morph.act.arg != "bravo" {
			t.Errorf("%s: opened %q, want bravo", verb, grown.pal.morph.act.arg)
		}

		gone := dialogPoll(m, nap("alpha"), nap("delta"))
		gone, _ = palPress(gone, palEnter)
		if l := dialogLines(gone); gone.pal.morph.act.arg != "" || palLineOf(l, "▸ alpha") < 0 || palLineOf(l, "bravo is no longer asleep") < 0 {
			t.Errorf("%s: want the list, saying bravo went:\n%s", verb, strings.Join(l, "\n"))
			continue
		}
		if gone, _ = palPress(gone, palEnter); gone.pal.morph.act.arg != "alpha" {
			t.Errorf("%s: opened %q, want alpha on the next enter", verb, gone.pal.morph.act.arg)
		}
	}
}
