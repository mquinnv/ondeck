package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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

// swTransferOpen is swTransferModel with api's Transfer dialog open, and long
// enough for Enter to count.
func swTransferOpen(t *testing.T) swModel {
	t.Helper()
	m, _ := palPress(palType(swTransferModel(t), "t"), palEnter)
	if m.transfer == nil {
		t.Fatalf("no transfer dialog:\n%s", ansi.Strip(m.View()))
	}
	return palPause(m)
}

// swDeliver runs cmd and hands its message to m, as Bubble Tea would.
func swDeliver(m swModel, cmd tea.Cmd) swModel {
	next, _ := m.Update(cmd())
	return next.(swModel)
}

// swStatusText is the lobby's status line, the one above the key hints.
func swStatusText(m swModel) string {
	l := palViewLines(m)
	return strings.TrimSpace(l[len(l)-2])
}

func TestSwTransferDialog(t *testing.T) {
	m := swTransferModel(t)
	now := time.Now()
	m.others["work"].rateOK = true
	m.others["work"].rateLimits = RateLimits{
		FiveHour: Window{UsedPercent: 12, ResetsAt: now.Add(time.Hour)},
		SevenDay: Window{UsedPercent: 34, ResetsAt: now.Add(24 * time.Hour)},
	}
	m, _ = palPress(palType(m, "t"), palEnter)
	if m.transfer == nil || m.transfer.name != "api" || !slices.Equal(m.transfer.choices, []string{"work", codexChoice}) {
		t.Fatalf("picker = %+v", m.transfer)
	}
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "┌ Transfer api ") || strings.Contains(v, "transfer api →") {
		t.Errorf("want a dialog and no status line picker:\n%s", v)
	}
	l := dialogLines(m)
	head := palLineOf(l, "Move this session to:")
	if head != 1 || palLineOf(l, "▸ Claude work 5h 12% · wk 34%") != 2 || palLineOf(l, "  Codex") != 3 {
		t.Errorf("dialog:\n%s", strings.Join(l, "\n"))
	}
	if m.createBusy {
		t.Error("busy before a target was picked")
	}

	// Arrows, tab, j and k move, wrapping.
	for _, k := range []tea.KeyMsg{palDown, {Type: tea.KeyTab}, swRunes("j"), {Type: tea.KeyUp}, {Type: tea.KeyShiftTab}, swRunes("k")} {
		was := m
		next, _ := palPress(m, k)
		if l := dialogLines(next); palLineOf(l, "▸ Codex") != 3 {
			t.Errorf("after %q:\n%s", k, strings.Join(l, "\n"))
		}
		if was.transfer.cursor != 0 {
			t.Errorf("%q moved the model it was pressed on", k)
		}
		if next, _ = palPress(next, k); next.transfer.cursor != 0 {
			t.Errorf("%q twice: cursor %d, want it wrapped", k, next.transfer.cursor)
		}
	}
}

// Enter runs the highlighted target; the dialog stays on it, and the
// conductor and the auto-restart wait.
func TestSwTransferRunning(t *testing.T) {
	old := swBinChanged
	swBinChanged = func(binStamp, time.Time) bool { return true }
	t.Cleanup(func() { swBinChanged = old })
	calls := swStubTransfer(t, "transferred api → api-2 (work)", nil)
	m := swTransferOpen(t)
	m.launchBinOK = true
	m, cmd := palPress(m, palEnter)
	if cmd == nil || !m.createBusy || !m.transferBusy {
		t.Fatalf("cmd %v busy %v %v", cmd != nil, m.createBusy, m.transferBusy)
	}
	cmd()
	if !slices.Equal(*calls, []string{"api|work|"}) {
		t.Fatalf("calls = %v", *calls)
	}
	l := dialogLines(m)
	if len(l) == 0 || l[0] != "Transfer api" || palLineOf(l, "transferring…") != 1 || palLineOf(l, "Claude work") != 2 ||
		palLineOf(l, "Codex") >= 0 || !strings.HasPrefix(l[len(l)-1], "esc hide") {
		t.Errorf("dialog:\n%s", strings.Join(l, "\n"))
	}
	for _, k := range []tea.KeyMsg{palEnter, palDown, swRunes("j"), palEnter} {
		if m, cmd = palPress(m, k); cmd != nil {
			t.Fatalf("%q while running returned a command", k)
		}
	}
	if len(*calls) != 1 || m.transfer == nil || !m.transfer.running {
		t.Errorf("calls %v, picker %+v", *calls, m.transfer)
	}
	if m.conductorFree(time.Now()) || m.shouldAutoRestart(time.Now()) {
		t.Error("running: conductor or auto-restart free")
	}
	// A second transfer, of anything, waits for the first.
	m, _ = palPress(m, palEsc)
	m, _ = palPress(m, palEnter)
	if m.transfer != nil || !strings.Contains(m.View(), "a launch is in flight") {
		t.Errorf("picker %+v:\n%s", m.transfer, ansi.Strip(m.View()))
	}

	// j picks Codex.
	*calls = nil
	_, cmd = palPress(swTransferOpen(t), swRunes("j"), palEnter)
	cmd()
	if !slices.Equal(*calls, []string{"api||codex"}) {
		t.Fatalf("codex calls = %v", *calls)
	}
}

// Success closes the dialog, the source's row gone from the fleet or not.
func TestSwTransferSuccessCloses(t *testing.T) {
	swStubTransfer(t, "transferred api → api-2 (work)", nil)
	for _, gone := range []bool{false, true} {
		m, cmd := palPress(swTransferOpen(t), palEnter)
		if gone {
			snap := m.snap
			snap.Sessions = []swSession{m.snap.Sessions[1]}
			next, _ := m.Update(swSnapshotMsg{snap: snap, at: time.Now()})
			m = next.(swModel)
			if l := dialogLines(m); len(l) == 0 || l[0] != "Transfer api" || palLineOf(l, "transferring…") != 1 {
				t.Errorf("source gone:\n%s", ansi.Strip(m.View()))
			}
		}
		m = swDeliver(m, cmd)
		if m.transfer != nil || m.pal.active() || m.createBusy || m.transferBusy || dialogLines(m) != nil {
			t.Errorf("gone %v: picker %+v pal %+v busy %v", gone, m.transfer, m.pal, m.createBusy)
		}
		if got := swStatusText(m); got != "transferred api → api-2 (work)" {
			t.Errorf("gone %v: status %q", gone, got)
		}
	}
}

func TestSwTransferFailureInDialog(t *testing.T) {
	long := "transfer failed, source untouched: " + strings.Repeat("a long reason ", 12) + "END"
	for _, c := range []struct{ name, line, err, want string }{
		{"failed", "", "transfer failed, source untouched: boom", "transfer failed, source untouched: boom"},
		{"partial", "transferred api → api-2 (work)", "no prompt sent", "api → api-2 live; no prompt sent"},
		{"long", "", long, long},
	} {
		swStubTransfer(t, c.line, errors.New(c.err))
		m, cmd := palPress(swTransferOpen(t), palEnter)
		m = swDeliver(m, cmd)
		l := dialogLines(m)
		if len(l) < 3 || l[0] != "Transfer api" || !strings.HasPrefix(l[len(l)-1], "enter close · esc back") {
			t.Fatalf("%s: dialog:\n%s", c.name, ansi.Strip(m.View()))
		}
		if got := strings.Join(strings.Fields(strings.Join(l[1:len(l)-1], " ")), " "); got != c.want {
			t.Errorf("%s: dialog says %q, want %q", c.name, got, c.want)
		}
		if m.createBusy || m.createErr != "" || m.undeferNote != "" {
			t.Errorf("%s: busy %v, status %q %q; want it in the dialog only", c.name, m.createBusy, m.createErr, m.undeferNote)
		}
		if m.conductorFree(time.Now()) {
			t.Errorf("%s: conductor free under an unread failure", c.name)
		}
		swAssertFits(t, m, m.View())
		swAssertWidth(t, m, m.View())
		small := m
		small.width, small.height = 40, 10
		swAssertFits(t, small, small.View())
		swAssertWidth(t, small, small.View())
		if l := dialogLines(small); len(l) < 3 || !strings.HasPrefix(l[len(l)-1], "enter close") {
			t.Errorf("%s: 40x10:\n%s", c.name, ansi.Strip(small.View()))
		}

		// An Enter meant for the running dialog does not close the failure.
		if early, _ := palPress(m, palEnter); early.transfer == nil {
			t.Errorf("%s: a held enter closed the failure", c.name)
		}
		m = palPause(m)
		entered, cmd := palPress(m, palEnter)
		if cmd != nil || entered.transfer != nil || entered.pal.active() || dialogLines(entered) != nil {
			t.Errorf("%s: enter: picker %+v pal %+v", c.name, entered.transfer, entered.pal)
		}
		back, _ := palPress(m, palEsc)
		if back.transfer != nil || dialogLines(back) != nil || back.pal.query != "t" {
			t.Errorf("%s: esc: picker %+v pal %+v", c.name, back.transfer, back.pal)
		}
		// Whatever key closes it, perhaps one pressed as it failed, the
		// status line keeps the failure until the next.
		for _, k := range []tea.KeyMsg{palEnter, palEsc, palBS, palCtrlC} {
			closed, _ := palPress(m, k)
			if got := strings.TrimSuffix(swStatusText(closed), "…"); dialogLines(closed) != nil || !strings.HasPrefix(c.want, got) || len(got) < 20 {
				t.Errorf("%s: after %q: status %q, want %q", c.name, k, got, c.want)
			}
			if closed = palType(closed, "a"); strings.Contains(closed.View(), c.want[:20]) {
				t.Errorf("%s: after %q: the failure outlived the next key", c.name, k)
			}
		}
	}
}

// Esc and ctrl+c while it runs only hide it: the result goes to the status
// line, under whatever dialog has opened since.
func TestSwTransferHiddenResult(t *testing.T) {
	for _, c := range []struct {
		name, line, want string
		err              error
		hide             tea.KeyMsg
		query            string // the search after hiding
	}{
		{"success", "transferred api → api-2 (work)", "transferred api → api-2 (work)", nil, palEsc, "t"},
		{"failure", "", "transfer failed, source untouched: boom", errors.New("transfer failed, source untouched: boom"), palEsc, "t"},
		{"ctrl+c", "transferred api → api-2 (work)", "transferred api → api-2 (work)", nil, palCtrlC, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			swStubTransfer(t, c.line, c.err)
			m, cmd := palPress(swTransferOpen(t), palEnter)
			m, _ = palPress(m, c.hide)
			if m.transfer != nil || dialogLines(m) != nil || m.pal.query != c.query || !m.createBusy {
				t.Fatalf("hidden: picker %+v pal %+v busy %v", m.transfer, m.pal, m.createBusy)
			}
			if got := swStatusText(m); got != "transferring session…" {
				t.Errorf("status while hidden %q", got)
			}
			if c.query != "" {
				m, _ = palPress(m, palEsc) // clear the search
			}
			m = palType(m, "d ci")
			before := dialogLines(m)
			if len(before) == 0 || before[0] != "Defer api" || palLineOf(before, "› ci▌") != 1 {
				t.Fatalf("no Defer dialog:\n%s", ansi.Strip(m.View()))
			}
			m = swDeliver(m, cmd)
			if got := dialogLines(m); !slices.Equal(got, before) || m.createBusy {
				t.Errorf("Defer's dialog changed, busy %v:\n%s", m.createBusy, strings.Join(got, "\n"))
			}
			m, _ = palPress(palType(m, "x"), palEsc)
			if dialogLines(m) != nil || swStatusText(m) != c.want {
				t.Errorf("status after it closed %q, want %q", swStatusText(m), c.want)
			}
		})
	}
}

func TestSwTransferEscCancels(t *testing.T) {
	calls := swStubTransfer(t, "", nil)
	m, cmd := palPress(swTransferOpen(t), palEsc)
	if m.transfer != nil || m.createBusy || cmd != nil || len(*calls) != 0 || m.pal.query != "t" {
		t.Fatalf("picker %+v busy %v calls %v pal %+v", m.transfer, m.createBusy, *calls, m.pal)
	}
}

// Opened without a morph it draws the same dialog and has its own keys.
func TestSwTransferWithoutMorph(t *testing.T) {
	calls := swStubTransfer(t, "", nil)
	m := swTransferModel(t)
	m.openTransferPicker()
	if l := dialogLines(m); len(l) == 0 || l[0] != "Transfer api" {
		t.Fatalf("dialog %q", l)
	}
	m, cmd := palPress(m, palEnter)
	if m = swDeliver(m, cmd); len(*calls) != 1 || m.transfer != nil || swStatusText(m) != "transferred api" {
		t.Errorf("calls %v picker %+v status %q", *calls, m.transfer, swStatusText(m))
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

// The → dialog lists Transfer for a Claude session, and running it opens the
// picker on that session, a dialog over it; the conductor and the
// auto-restart wait while it is open. One launch at a time: a refusal shows
// in the → dialog.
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
	busy := m
	busy.createBusy = true
	busy, _ = palPress(busy, palEnter)
	if l := dialogLines(busy); busy.transfer != nil || len(l) == 0 || l[0] != "Actions for api" || palLineOf(l, "a launch is in flight") < 0 {
		t.Errorf("launch in flight: picker %+v dialog %q", busy.transfer, l)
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
	if l := dialogLines(m); len(l) == 0 || l[0] != "Transfer api" {
		t.Errorf("dialog %q", l)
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
	// Back one step at a time: the → dialog, the search it was opened from.
	m, _ = palPress(m, palEsc)
	if l := dialogLines(m); m.transfer != nil || len(l) == 0 || l[0] != "Actions for api" || m.pal.query != "transfer" {
		t.Fatalf("after esc: picker %+v dialog %q", m.transfer, l)
	}
	m, _ = palPress(m, palEsc, palEsc)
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

// A hidden transfer's failure gives way to the next key, and to later notes.
func TestSwTransferHiddenFailureClears(t *testing.T) {
	swStubTransfer(t, "", errors.New("boom"))
	m, cmd := palPress(swTransferOpen(t), palEnter)
	m, _ = palPress(m, palEsc)
	m = swDeliver(m, cmd)
	if got := swStatusText(m); got != "boom" {
		t.Fatalf("status %q, want boom", got)
	}
	m, _ = palPress(m, palEsc)
	next, _ := m.Update(undeferDoneMsg{name: "cx"})
	if got, want := swStatusText(next.(swModel)), "cx "+undeferNotSent; got != want {
		t.Errorf("status %q, want %q", got, want)
	}
}
