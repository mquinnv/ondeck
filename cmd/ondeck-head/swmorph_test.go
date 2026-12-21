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
	if !strings.Contains(v, "New session › ▏") {
		t.Errorf("status line missing the morph:\n%s", v)
	}
	if strings.Contains(v, "┌ new session") {
		t.Errorf("a morph draws no overlay box:\n%s", v)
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
	if v := ansi.Strip(m.View()); !strings.Contains(v, "New session › acm▏") || strings.Contains(v, "zapi") {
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

func TestMorphBackspaceUncompletes(t *testing.T) {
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

func TestMorphEscClosesAll(t *testing.T) {
	m := palType(morphModel(t), "new ac")
	m.pal.err = "old"
	m, _ = palPress(m, palEsc)
	if m.pal.active() || m.creating || m.pal.err != "" {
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
	if !strings.Contains(v, "Reopen a closed session › bra▏") || !strings.Contains(v, "bravo") ||
		strings.Contains(v, "alpha") || strings.Contains(v, "┌ closed sessions") {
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

// A picker opened by another path (a head's request) still floats as a box
// and keeps its own keys.
func TestPickerWithoutMorphKeepsBox(t *testing.T) {
	m := morphModel(t)
	m.openNewPicker(false, time.Now())
	if v := ansi.Strip(m.View()); !strings.Contains(v, "┌ new session") {
		t.Errorf("no box:\n%s", v)
	}
	m, _ = palPress(m, swRunes("acm"))
	if m.createInput != "acm" || m.pal.active() {
		t.Errorf("createInput=%q pal=%+v", m.createInput, m.pal)
	}
}

// A run's error stays visible on the morph's status line.
func TestMorphStatusKeepsError(t *testing.T) {
	m := palType(morphModel(t), "new ")
	m.pal.err = "boom"
	if v := ansi.Strip(m.View()); !strings.Contains(v, "New session › ▏") || !strings.Contains(v, "boom") {
		t.Errorf("view:\n%s", v)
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
		swActDefer, swActDeferEdit, swActDeferToday, swActDeferAt, swActSleep, swActSleepEdit, swActForget}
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
			ops.rows == nil || ops.footer == nil || (ops.setArg == nil) == (ops.argOf == nil) {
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
	if !strings.Contains(v, "Defer remix-3 › waiting on CI▏") {
		t.Errorf("status line:\n%s", v)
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
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "phenix-2") {
		t.Errorf("completions missing:\n%s", v)
	}
	m = palType(m, "zz")
	m.pal.err = "boom"
	if v := ansi.Strip(m.View()); strings.Contains(v, "phenix-2") || !strings.Contains(v, "boom") {
		t.Errorf("filtered list or error:\n%s", v)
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
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Edit remix-3's blocker › waiting on Ana▏") {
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
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "alpha") || !strings.Contains(v, "bravo") {
		t.Errorf("all sleepers listed:\n%s", v)
	}
	m = palType(m, "bra")
	v = ansi.Strip(m.View())
	if strings.Contains(v, "alpha") || !strings.Contains(v, "▸ bravo") {
		t.Errorf("filtered:\n%s", v)
	}
	m, _ = palPress(m, palEnter)
	if m.pal.morph != nil || !m.deferring || !m.deferWaking || m.deferName != "bravo" {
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
	if m.forgetAsk != "nap" || m.pal.active() {
		t.Fatalf("forgetAsk=%q pal=%+v", m.forgetAsk, m.pal)
	}
	if !strings.Contains(m.View(), "forget nap? enter") {
		t.Fatalf("no confirmation:\n%s", m.View())
	}
	m, _ = palPress(m, palEnter)
	if len(readSleepRecords(sleepDirFn())) != 0 {
		t.Fatal("the confirming Enter must forget")
	}
}

// ⌫ on an empty argument gives back what was typed to complete: the key
// letter or the word, as typed.
func TestMorphUncompleteRestoresTyped(t *testing.T) {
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

// Ctrl+C in a morph closes it as Esc does; it does not quit the lobby.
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

// A defer prompt opened by another path (a head's request) draws as it
// always has: its own status line and footer, no palette.
func TestDeferPromptWithoutMorphUnchanged(t *testing.T) {
	m := deferMorphModel(t)
	m.openRequestedPrompt(lobbyRequest{kind: newRequestDefer, arg: "remix-3"})
	if !m.deferring || m.pal.active() {
		t.Fatalf("deferring=%v pal=%+v", m.deferring, m.pal)
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "defer remix-3 ") || !strings.Contains(v, "enter defer") || strings.Contains(v, "›") {
		t.Errorf("view:\n%s", v)
	}
	m = palType(m, "CI")
	if m.deferInput != "CI" || m.pal.active() {
		t.Errorf("input %q pal %+v", m.deferInput, m.pal)
	}
}

// A Wake or Forget row that names its sleeper has nothing to pick: Enter
// runs it, as an event row emits. Only the bare actions morph.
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
	if m.pal.morph != nil || !m.deferWaking || m.deferName != "bravo" {
		t.Fatalf("named wake: morph=%+v waking=%v name=%q", m.pal.morph, m.deferWaking, m.deferName)
	}
	f := palType(forgetModel(t), "X")
	if got := palSelected(f); got != "Forget nap…" {
		t.Fatalf("X selects %q", got)
	}
	f, _ = palPress(f, palEnter)
	if f.pal.morph != nil || f.forgetAsk != "nap" {
		t.Fatalf("named forget: morph=%+v ask=%q", f.pal.morph, f.forgetAsk)
	}
	for _, it := range []switcherItem{
		{isAction: true, act: switcherAction{kind: swActWake, arg: "nap"}},
		{isAction: true, act: switcherAction{kind: swActForget, arg: "nap"}},
		{isAction: true, act: switcherAction{kind: swActEmit, arg: "deploy"}},
	} {
		if palMorphable(it) {
			t.Errorf("%v with arg %q morphs", it.act.kind, it.act.arg)
		}
	}
}

// A morph completed in a → panel goes back to that panel, with what was
// typed there, and ← then gives the main list its saved query.
func TestMorphUncompleteInPanel(t *testing.T) {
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
