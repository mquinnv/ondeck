package main

import (
	"os"
	"path/filepath"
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
	for _, typed := range []string{"new ", "u "} {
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
