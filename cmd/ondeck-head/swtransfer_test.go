package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// swTransferModel is a two-account lobby with a Claude session "api" on
// account "home" selected, and a Codex session "cx".
func swTransferModel(t *testing.T) swModel {
	t.Helper()
	m := swPickModel(t, swPickAccounts())
	m.snap.Sessions = []swSession{
		{Name: "api", Account: "home", ClaudePane: "%1", Context: -1},
		{Name: "cx", ClaudePane: "%2", Codex: true, Context: -1},
	}
	m.sel = 0
	return m
}

// swEnter runs the palette row the typed letter selected: "t" then Enter is
// the transfer action on the selected session.
var swEnter = tea.KeyMsg{Type: tea.KeyEnter}

func swStubTransfer(t *testing.T, line string, err error) *[]string {
	t.Helper()
	var calls []string
	orig := swTransferRun
	swTransferRun = func(name, account string, codex bool) (string, error) {
		calls = append(calls, name+"|"+account+"|"+map[bool]string{true: "codex", false: ""}[codex])
		return line, err
	}
	t.Cleanup(func() { swTransferRun = orig })
	return &calls
}

func TestSwTransferChoicesExcludeSource(t *testing.T) {
	cc := swPickAccounts()
	if got, want := swTransferChoices(cc, "home"), []string{"work", codexChoice}; !slices.Equal(got, want) {
		t.Errorf("source home: got %v, want %v", got, want)
	}
	if got, want := swTransferChoices(cc, "work"), []string{"home", codexChoice}; !slices.Equal(got, want) {
		t.Errorf("source work: got %v, want %v", got, want)
	}
	if got := swTransferChoices(ClaudeConfig{}, ClaudeConfig{}.SessionAccount("")); !slices.Equal(got, []string{codexChoice}) {
		t.Errorf("single account: got %v", got)
	}
}

func TestSwTransferKeyOpensPicker(t *testing.T) {
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	if m.transfer == nil || m.transfer.name != "api" || !slices.Equal(m.transfer.choices, []string{"work", codexChoice}) {
		t.Fatalf("picker = %+v", m.transfer)
	}
	if v := m.View(); !strings.Contains(v, "transfer api") || !strings.Contains(v, "work") {
		t.Errorf("view lacks the picker line:\n%s", v)
	}
}

func TestSwTransferEnterRunsSelected(t *testing.T) {
	calls := swStubTransfer(t, "transferred api → api-2 (work)", nil)
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.transfer != nil || !m.createBusy || cmd == nil {
		t.Fatalf("after enter: picker %+v busy %v cmd nil %v", m.transfer, m.createBusy, cmd == nil)
	}
	msg := cmd()
	if !slices.Equal(*calls, []string{"api|work|"}) {
		t.Fatalf("calls = %v", *calls)
	}
	next, _ := m.Update(msg)
	m = next.(swModel)
	if m.createBusy || !strings.Contains(m.View(), "transferred api → api-2 (work)") {
		t.Errorf("busy %v, view:\n%s", m.createBusy, m.View())
	}

	// j cycles to codex.
	*calls = nil
	m2 := swTransferModel(t)
	m2, _ = swPickPress(t, m2, swRunes("t"), swEnter, swRunes("j"))
	_, cmd = swPickPress(t, m2, tea.KeyMsg{Type: tea.KeyEnter})
	cmd()
	if !slices.Equal(*calls, []string{"api||codex"}) {
		t.Fatalf("codex calls = %v", *calls)
	}
}

func TestSwTransferFailureShowsError(t *testing.T) {
	swStubTransfer(t, "", errors.New("transfer failed, source untouched: boom"))
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	next, _ := m.Update(cmd())
	m = next.(swModel)
	if !strings.Contains(m.View(), "transfer failed, source untouched: boom") {
		t.Errorf("view:\n%s", m.View())
	}
}

func TestSwTransferEscCancels(t *testing.T) {
	calls := swStubTransfer(t, "", nil)
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.transfer != nil || m.createBusy || cmd != nil || len(*calls) != 0 {
		t.Fatalf("picker %+v busy %v calls %v", m.transfer, m.createBusy, *calls)
	}
}

func TestSwTransferCodexSessionRefused(t *testing.T) {
	m := swTransferModel(t)
	m.sel = 1
	m = palType(m, "t")
	for _, it := range m.palItems() {
		if it.isAction && it.act.kind == swActTransfer {
			t.Fatalf("transfer offered on a Codex session: %q", it.act.label)
		}
	}
	// The picker itself still refuses, should anything else open it.
	m.pal = swPalette{}
	m.openTransferPicker()
	if m.transfer != nil {
		t.Fatal("picker opened on a Codex session")
	}
	if !strings.Contains(m.View(), "Codex sessions can't be transferred yet") {
		t.Errorf("view:\n%s", m.View())
	}
}

// The → panel lists Transfer for a Claude session, and running it opens the
// picker on that session; the conductor and the auto-restart wait while the
// picker is open.
func TestSwTransferPaletteRowOpensPicker(t *testing.T) {
	m := swTransferModel(t)
	palSelectRow(&m, "api")
	m, _ = palPress(m, palRight)
	if m.pal.panel != "api" {
		t.Fatalf("panel = %q", m.pal.panel)
	}
	if !slices.Contains(palTitles(m), "Transfer to another account…") {
		t.Fatalf("panel lacks Transfer: %v", palTitles(m))
	}
	m = palType(m, "transfer")
	if got := palSelected(m); got != "Transfer to another account…" {
		t.Fatalf("selected %q", got)
	}
	now := time.Now()
	old := swBinChanged
	swBinChanged = func(binStamp, time.Time) bool { return true }
	t.Cleanup(func() { swBinChanged = old })
	m.launchBinOK = true
	m, _ = palPress(m, palEnter)
	if m.transfer == nil || m.transfer.name != "api" {
		t.Fatalf("picker = %+v", m.transfer)
	}
	if m.pal.active() {
		t.Error("palette still active under the picker")
	}
	if m.snap.Sessions[m.sel].Name != "api" {
		t.Errorf("cursor on %q, want api", m.snap.Sessions[m.sel].Name)
	}
	if m.conductorFree(now) {
		t.Error("picker open: conductor free")
	}
	if m.shouldAutoRestart(now) {
		t.Error("picker open: auto-restart allowed")
	}
	m, _ = palPress(m, palEsc)
	if m.transfer != nil {
		t.Fatal("esc left the picker open")
	}
	if !m.conductorFree(now) || !m.shouldAutoRestart(now) {
		t.Error("picker closed: conductor or auto-restart still held")
	}
}

func TestSwHelpMentionsTransfer(t *testing.T) {
	if !slices.ContainsFunc(switchboardShortcuts, func(e string) bool { return strings.HasPrefix(e, "t Transfer") }) {
		t.Errorf("switchboardShortcuts lacks the t key: %v", switchboardShortcuts)
	}
}

func TestSwTransferResult(t *testing.T) {
	exit1 := errors.New("exit status 1")
	cases := []struct {
		name, stdout, stderr string
		runErr               error
		line, err            string
	}{
		{"success", "transferred api → api (work)\n", "", nil, "transferred api → api (work)", ""},
		{"failure", "", "ondeck transfer: transfer failed, source restored: boom\n", exit1, "", "ondeck transfer: transfer failed, source restored: boom"},
		{"partial", "transferred api → api-codex (codex)\n",
			"ondeck transfer: the takeover prompt was not sent (x): paste it yourself:\n\nYou are taking over an agent session...\n", exit1,
			"transferred api → api-codex (codex)", "the takeover prompt was not sent (x): paste it yourself:"},
		{"no output", "", "", exit1, "", "exit status 1"},
	}
	for _, c := range cases {
		line, err := swTransferResult(c.stdout, c.stderr, c.runErr)
		gotErr := ""
		if err != nil {
			gotErr = err.Error()
		}
		if line != c.line || gotErr != c.err {
			t.Errorf("%s: got %q, %q; want %q, %q", c.name, line, gotErr, c.line, c.err)
		}
	}
}

func TestSwTransferPartialSuccessShowsLiveTarget(t *testing.T) {
	swStubTransfer(t, "transferred api → api-codex (codex)", errors.New("the takeover prompt was not sent (x): paste it yourself:"))
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter, swRunes("j"))
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	next, _ := m.Update(cmd())
	m = next.(swModel)
	if want := "api → api-codex live; the takeover prompt was not sent (x): paste it yourself:"; !strings.Contains(m.View(), want) {
		t.Errorf("want %q in view:\n%s", want, m.View())
	}
}
