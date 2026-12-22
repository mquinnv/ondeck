package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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

// swEnter runs the palette row the typed letter selected: "t" then Enter is
// the transfer action on the selected session.
var swEnter = tea.KeyMsg{Type: tea.KeyEnter}

// swStubTransfer records each run as "name|account|codex|client".
func swStubTransfer(t *testing.T, line string, err error) *[]string {
	t.Helper()
	var calls []string
	orig := swTransferRun
	swTransferRun = func(name, account string, codex bool, client string) (string, error) {
		calls = append(calls, name+"|"+account+"|"+map[bool]string{true: "codex", false: ""}[codex]+"|"+client)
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
	if !slices.Equal(*calls, []string{"api|work||"}) {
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
	if !slices.Equal(*calls, []string{"api||codex|"}) {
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

// A failure no dialog showed may land mid-word: typing keeps it, esc or enter
// clears it, and a later error goes in front of it.
func TestSwTransferHiddenFailureOutlivesTyping(t *testing.T) {
	swStubTransfer(t, "", errors.New("boom"))
	m, cmd := palPress(swTransferOpen(t), palEnter)
	m, _ = palPress(m, palEsc, palEsc) // hide it, clear the search
	m = palType(swDeliver(m, cmd), "zz")
	if got := swStatusText(m); got != "boom" {
		t.Fatalf("status %q after typing, want boom", got)
	}
	for _, k := range []tea.KeyMsg{palEsc, palEnter} {
		if read, _ := palPress(m, k); read.runErr != "" {
			t.Errorf("%q kept %q", k, read.runErr)
		}
	}
	next, _ := m.Update(palErrMsg{errors.New("later")})
	if got := swStatusText(next.(swModel)); got != "later · boom" {
		t.Errorf("status %q, want both errors", got)
	}
}

// An unread failure and a note share the status line, the newer first.
func TestSwTransferFailureAndNoteBothShown(t *testing.T) {
	swStubTransfer(t, "", errors.New("boom"))
	note := "cx " + undeferNotSent
	for _, noteFirst := range []bool{false, true} {
		m, cmd := palPress(swTransferOpen(t), palEnter)
		m.width, m.height = 100, 30
		m, _ = palPress(m, palEsc, palEsc)
		want := note + " · boom"
		if noteFirst {
			want = "boom · " + note
		} else {
			m = swDeliver(m, cmd)
		}
		next, _ := m.Update(undeferDoneMsg{name: "cx"})
		if m = next.(swModel); noteFirst {
			m = swDeliver(m, cmd)
		}
		if got := swStatusText(m); got != want {
			t.Errorf("note first %v: status %q, want %q", noteFirst, got, want)
		}
		if got := swStatusText(palType(m, "z")); got != "boom" {
			t.Errorf("note first %v: after a key: status %q, want the unread failure alone", noteFirst, got)
		}
	}
}

// Esc clears a hidden transfer's failure, and a later note has the line.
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

// Esc on what hides the status line reads nothing there: the failure is still
// up once the cover is gone, and the next Esc clears it.
func TestSwTransferHiddenFailureOutlivesCovers(t *testing.T) {
	swStubTransfer(t, "", errors.New("boom"))
	for name, cover := range map[string]func(*swModel){
		"help": func(m *swModel) { m.helpVisible = true },
		"checklist": func(m *swModel) {
			m.restore = &swRestoreOffer{lost: []lostSession{lostRec("a", "1", "/p", "", 1, false)}, checked: []bool{true}, picking: true}
		},
		"refusal": func(m *swModel) { m.pal.err = "refused" },
	} {
		m, cmd := palPress(swTransferOpen(t), palEnter)
		m, _ = palPress(m, palEsc, palEsc)
		m = swDeliver(m, cmd)
		cover(&m)
		if v := ansi.Strip(m.View()); strings.Contains(v, "boom") {
			t.Fatalf("%s: does not cover the failure:\n%s", name, v)
		}
		m, _ = palPress(m, palEsc)
		if m.statusCovered() || swStatusText(m) != "boom" {
			t.Errorf("%s: after esc: covered %v status %q, want boom", name, m.statusCovered(), swStatusText(m))
		}
		if m, _ = palPress(m, palEsc); m.runErr != "" || swStatusText(m) == "boom" {
			t.Errorf("%s: a second esc kept %q", name, m.runErr)
		}
	}
}

const swTransferClient = "/dev/ttys001"

// swMoving is a running transfer of src that clients wait for.
func swMoving(src, target string, clients ...string) inFlightTransfer {
	return inFlightTransfer{Source: src, Target: target, Clients: clients}
}

// swTransferPoll feeds m one poll. The returned cmds switch clients on
// whatever tmux the suite runs under; they are not run, and the conductor's
// decision is read off its phase and escortee.
func swTransferPoll(t *testing.T, m swModel, snap swSnapshot, transfers ...inFlightTransfer) swModel {
	t.Helper()
	next, _ := m.Update(swSnapshotMsg{at: time.Now(), snap: snap, transfers: transfers})
	return next.(swModel)
}

// swTransferDispatch polls until the conductor moves the client, twice at
// most: the first look after a hold only sees where the client is.
func swTransferDispatch(t *testing.T, m swModel, snap swSnapshot) swModel {
	t.Helper()
	for i := 0; i < 2 && m.cond.phase != swEscorting; i++ {
		m = swTransferPoll(t, m, snap)
	}
	return m
}

// The session under the user is moving and another one waits: the conductor
// would take the parked client there, away from the session it is owed.
func TestSwTransferHoldsConductor(t *testing.T) {
	m := swTestModel()
	snap := snapAt("switchboard", waiting("other", 100))
	for range 3 {
		m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
		if m.cond.phase == swEscorting || m.cond.escortee != "" {
			t.Fatalf("held client dispatched: phase %v escortee %q", m.cond.phase, m.cond.escortee)
		}
	}
}

// The client is still in the lobby when the record goes, as after a failed
// transfer: whatever the conductor was doing before, it dispatches again.
func TestSwTransferHoldEndsWithRecord(t *testing.T) {
	snap := snapAt("switchboard", waiting("other", 100))
	for name, c := range swTransferBefore() {
		m := swTestModel()
		m.cond = c
		m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
		m = swTransferDispatch(t, m, snap)
		if m.cond.phase != swEscorting || m.cond.escortee != "other" {
			t.Errorf("%s: no dispatch within two polls: phase %v escortee %q", name, m.cond.phase, m.cond.escortee)
		}
	}
}

func TestSwTransferHoldOnlyForItsClients(t *testing.T) {
	m := swTransferPoll(t, swTestModel(), snapAt("switchboard", waiting("other", 100)),
		swMoving("api", "work", "/dev/ttys777"))
	if m.cond.escortee != "other" {
		t.Fatalf("another client's transfer held this one: escortee %q", m.cond.escortee)
	}
}

// A conductor with no client, or whose client detached, adopts one on the
// lobby and dispatches it in the same step. That one may be waiting too.
func TestSwTransferHoldsClientAboutToBeAdopted(t *testing.T) {
	snap := snapAt("switchboard", waiting("other", 100))
	for _, had := range []string{"", "/dev/ttys777"} {
		m := swTestModel()
		m.cond.client = had
		if had != "" {
			m.cond.phase, m.cond.escortee = swEscorting, "api"
		}
		m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
		if m.cond.escortee != "" {
			t.Fatalf("had %q: held client dispatched to %q", had, m.cond.escortee)
		}
		// The lobby's own keys act on the conductor's client.
		if m.cond.client != swTransferClient {
			t.Errorf("had %q: client %q, want the one on the lobby", had, m.cond.client)
		}
		// Adopting it is not the user walking away from api.
		if len(m.cond.snoozed) != 0 {
			t.Errorf("had %q: snoozed %v", had, m.cond.snoozed)
		}
		if m = swTransferDispatch(t, m, snap); m.cond.escortee != "other" {
			t.Errorf("had %q: no dispatch after the hold: phase %v", had, m.cond.phase)
		}
	}
}

// "Next waiting session" is the user's own request, so the hold does not
// stop it.
func TestSwTransferNextStillWorks(t *testing.T) {
	m, snap := nextModel(time.Now())
	m = runNextRow(t, m)
	m = swTransferPoll(t, m, snap, swMoving("gone", "work", swTransferClient))
	if m.cond.phase != swEscorting || m.cond.escortee != "api" || m.nextReq != "" {
		t.Fatalf("phase %v escortee %q pending %q", m.cond.phase, m.cond.escortee, m.nextReq)
	}
}

// swTransferBefore is what the conductor may have been doing with the client
// of session api when its transfer began.
func swTransferBefore() map[string]conductor {
	at := func(set func(*conductor)) conductor {
		c := newConductor()
		c.client = swTransferClient
		set(&c)
		return c
	}
	return map[string]conductor{
		"parked":    at(func(c *conductor) {}),
		"escorting": at(func(c *conductor) { c.phase, c.escortee = swEscorting, "api" }),
		"paused":    at(func(c *conductor) { c.phase, c.pausedCur, c.pausedCurWaiting = swPaused, "api", true }),
		"paused, handed back": at(func(c *conductor) {
			c.phase, c.pausedCur, c.pausedHandedBack = swPaused, "api", true
		}),
	}
}

// swTransferLeftAlone fails unless the last poll left the client where it is.
func swTransferLeftAlone(t *testing.T, m swModel, when string) {
	t.Helper()
	if m.cond.phase == swEscorting && m.cond.escortee == "api" {
		return
	}
	if m.cond.phase != swPaused {
		t.Fatalf("%s: the user was moved: phase %v escortee %q", when, m.cond.phase, m.cond.escortee)
	}
}

// Landed on the new session, or back on a restored source, under the same
// name. A session moved mid-turn or with a prompt pending comes up busy, and
// that is not the user handing it back: they stay, although another session
// waits.
func TestSwTransferLandingBusyStays(t *testing.T) {
	other := waiting("other", 100)
	rec := swMoving("api", "work", swTransferClient)
	for name, c := range swTransferBefore() {
		for _, state := range []string{"Thinking", "Tool:Bash", "Background"} {
			t.Run(name+"/"+state, func(t *testing.T) {
				m := swTestModel()
				m.cond = c
				m = swTransferPoll(t, m, snapAt("switchboard", other), rec)
				landed := busy("api")
				landed.State = state
				for i := range 4 {
					m = swTransferPoll(t, m, snapAt("api", landed, other))
					swTransferLeftAlone(t, m, fmt.Sprintf("poll %d", i))
				}
			})
		}
	}
}

// Landed idle: the user stays until they hand the session back themselves,
// and is then taken on as usual.
func TestSwTransferLandingIdleThenHandBack(t *testing.T) {
	other := waiting("other", 100)
	rec := swMoving("api", "work", swTransferClient)
	for name, c := range swTransferBefore() {
		m := swTestModel()
		m.cond = c
		m = swTransferPoll(t, m, snapAt("switchboard", other), rec)
		for i := range 3 {
			m = swTransferPoll(t, m, snapAt("api", waiting("api", 200), other))
			swTransferLeftAlone(t, m, fmt.Sprintf("%s, poll %d", name, i))
		}
		if len(m.cond.snoozed) != 0 {
			t.Errorf("%s: the wait read as walking away: snoozed %v", name, m.cond.snoozed)
		}
		m = swTransferPoll(t, m, snapAt("api", busy("api"), other))
		if m.cond.phase != swEscorting || m.cond.escortee != "other" {
			t.Errorf("%s: handed back: phase %v escortee %q, want other", name, m.cond.phase, m.cond.escortee)
		}
	}
}

// Landed under a new name (Codex, already busy with the takeover prompt):
// the user stays there while it works and when it finishes, whatever the
// conductor was doing before, until they hand it back themselves.
func TestSwTransferLandingUnderNewNameStays(t *testing.T) {
	other := waiting("other", 100)
	rec := swMoving("api", "codex", swTransferClient)
	for name, c := range swTransferBefore() {
		m := swTestModel()
		m.cond = c
		m = swTransferPoll(t, m, snapAt("switchboard", other), rec)
		for i, s := range []swSession{busy("api-codex"), busy("api-codex"), busy("api-codex"),
			waiting("api-codex", 300), waiting("api-codex", 300)} {
			m = swTransferPoll(t, m, snapAt("api-codex", s, other))
			if m.cond.phase != swPaused || m.cond.escortee != "" {
				t.Fatalf("from %s, poll %d: phase %v escortee %q, want left alone", name, i, m.cond.phase, m.cond.escortee)
			}
		}
		m = swTransferPoll(t, m, snapAt("api-codex", busy("api-codex"), other))
		if m.cond.escortee != "other" {
			t.Errorf("from %s: handed back, escortee %q, want other", name, m.cond.escortee)
		}
	}
}

func TestSwTransferPassesFollow(t *testing.T) {
	if got, want := swTransferArgs("api", "work", false, swTransferClient),
		[]string{"transfer", "api", "-a", "work", "--follow", swTransferClient}; !slices.Equal(got, want) {
		t.Errorf("args %v, want %v", got, want)
	}
	if got, want := swTransferArgs("api", "", true, ""), []string{"transfer", "api", "--codex"}; !slices.Equal(got, want) {
		t.Errorf("args %v, want %v", got, want)
	}

	for _, c := range []struct{ at, client string }{
		{"switchboard", swTransferClient},
		{"cx", ""}, // elsewhere: it did not press t here, and is not taken along
	} {
		calls := swStubTransfer(t, "transferred api → api (work)", nil)
		m := swTransferModel(t)
		m.snap.Lobby = "switchboard"
		m.snap.Clients = map[string]string{swTransferClient: c.at}
		m, _ = swPickPress(t, m, swRunes("t"), swEnter)
		if l := dialogLines(m); len(l) == 0 || l[0] != "Transfer api" {
			t.Fatalf("client on %s: dialog %q", c.at, l)
		}
		_, cmd := swPickPress(t, palPause(m), swEnter)
		cmd()
		if want := []string{"api|work||" + c.client}; !slices.Equal(*calls, want) {
			t.Errorf("client on %s: calls %v, want %v", c.at, *calls, want)
		}
	}
}

func TestSwTransferStatusNamesBoth(t *testing.T) {
	m := swTestModel()
	snap := snapAt("switchboard")
	x, y := swMoving("x", "b", swTransferClient), swMoving("y", "codex")
	m = swTransferPoll(t, m, snap, x)
	if v := m.View(); !strings.Contains(v, "transferring x → b…") {
		t.Errorf("view:\n%s", v)
	}
	m = swTransferPoll(t, m, snap, x, y)
	if v := m.View(); !strings.Contains(v, "transferring x → b… · transferring y → codex…") {
		t.Errorf("view:\n%s", v)
	}
	noted, _ := m.Update(undeferDoneMsg{name: "cx"})
	if got, want := swStatusText(noted.(swModel)), "cx "+undeferNotSent+" · transferring x → b… · "; !strings.HasPrefix(got, want) {
		t.Errorf("with a note: status %q, want %q first", got, want)
	}

	// The lobby's own: the names replace the generic text.
	own := m
	own.createBusy, own.transferBusy = true, true
	if v := own.View(); !strings.Contains(v, "transferring x → b…") || strings.Contains(v, "transferring session…") {
		t.Errorf("own transfer, view:\n%s", v)
	}
	// Its failure shows even while the last poll still lists the record.
	own = own.transferDone(swTransferMsg{name: "x", err: errors.New("transfer failed, source restored: boom")})
	if v := own.View(); !strings.Contains(v, "source restored: boom") || strings.Contains(v, "transferring") {
		t.Errorf("failed, view:\n%s", v)
	}

	picking := m
	picking.transfer = &swTransferPicker{name: "z", choices: []string{"b"}}
	if l := dialogLines(picking); len(l) == 0 || l[0] != "Transfer z" || palLineOf(l, "▸ Claude b") < 0 || strings.Contains(strings.Join(l, "\n"), "transferring") {
		t.Errorf("picker open, view:\n%s", ansi.Strip(picking.View()))
	}

	m = swTransferPoll(t, m, snap)
	if v := m.View(); strings.Contains(v, "transferring") {
		t.Errorf("finished, view:\n%s", v)
	}
}

// The poll reads the records before it asks tmux where the clients are, and
// a listing that fails still delivers them. The tmux here removes the
// records and fails.
func TestSwTransferPollReadsRecordsFirst(t *testing.T) {
	dir := transferInFlightDirFn()
	h, err := beginInFlight(dir, "poll-order", swMoving("api", "work", swTransferClient), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.end)
	bin := t.TempDir()
	script := "#!/bin/sh\n/bin/rm -f '" + h.path + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	msg := swPollCmd("%9", nil, "conducting")().(swSnapshotMsg)
	if _, err := os.Stat(h.path); !os.IsNotExist(err) {
		t.Fatalf("the stub tmux did not run: %v", err)
	}
	if msg.err == nil || len(msg.transfers) != 1 || msg.transfers[0].Source != "api" {
		t.Fatalf("err %v transfers %+v", msg.err, msg.transfers)
	}
	next, _ := swTestModel().Update(msg)
	if got := next.(swModel).transfers; len(got) != 1 {
		t.Errorf("model dropped them on the listing error: %+v", got)
	}
}

// The other direction: a transfer adds the clients it is about to move after
// the poll first read its record, and moves them before the listing. The tmux
// here rewrites the record.
func TestSwTransferPollSeesClientAddedMidPoll(t *testing.T) {
	dir := transferInFlightDirFn()
	h, err := beginInFlight(dir, "poll-added", swMoving("api", "work", "/dev/early"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.end)
	later := h.rec
	later.Clients = []string{swTransferClient}
	data, err := json.Marshal(later)
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	next := filepath.Join(bin, "next")
	if err := os.WriteFile(next, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n/bin/cp '" + next + "' '" + h.path + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	msg := swPollCmd("%9", nil, "conducting")().(swSnapshotMsg)
	if msg.err == nil || len(msg.transfers) != 1 {
		t.Fatalf("err %v transfers %+v, want the one record", msg.err, msg.transfers)
	}
	if got, want := msg.transfers[0].Clients, []string{"/dev/early", swTransferClient}; !slices.Equal(got, want) {
		t.Errorf("clients %v, want both reads' %v", got, want)
	}
}

func TestMergeInFlight(t *testing.T) {
	before := []inFlightTransfer{swMoving("a", "work", "c1", "c2"), swMoving("gone", "work", "c3")}
	after := []inFlightTransfer{swMoving("a", "work", "c2", "c4"), swMoving("new", "codex", "c5")}
	got := mergeInFlight(before, after)
	want := []inFlightTransfer{swMoving("a", "work", "c1", "c2", "c4"), swMoving("gone", "work", "c3"), swMoving("new", "codex", "c5")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if len(before[0].Clients) != 2 {
		t.Errorf("merge changed its input: %+v", before[0])
	}
}

// The child gets a terminal session of its own, so the lobby's pane closing
// does not hang it up, and the timeout can still kill it. Built, never run.
func TestSwTransferChildOutlivesTheLobby(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := swTransferChild(ctx, "/x/ondeck-head", []string{"transfer", "api", "--codex"})
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Errorf("SysProcAttr = %+v, want Setsid", cmd.SysProcAttr)
	}
	if cmd.Cancel == nil {
		t.Error("the timeout does not reach the child")
	}
	if want := []string{"/x/ondeck-head", "transfer", "api", "--codex"}; !slices.Equal(cmd.Args, want) {
		t.Errorf("args %v, want %v", cmd.Args, want)
	}
}

// swTransferWatched is api's Transfer dialog, opened by a client that is on
// the lobby and is the conductor's, with another session waiting.
func swTransferWatched(t *testing.T) (swModel, swSnapshot) {
	t.Helper()
	m := swTransferModel(t)
	m.cond.client = swTransferClient
	snap := snapAt("switchboard", append(m.snap.Sessions, waiting("other", 100))...)
	m.snap = snap
	m, _ = palPress(palType(m, "t"), palEnter)
	if m.transfer == nil {
		t.Fatalf("no transfer dialog:\n%s", ansi.Strip(m.View()))
	}
	return palPause(m), snap
}

// The transfer switches the client that started it to the new session before
// it reports. Nothing of the dialog is left for when the user comes back, and
// the conductor leaves them on the new session.
func TestSwTransferTakesClientAlong(t *testing.T) {
	calls := swStubTransfer(t, "transferred api → api (work)", nil)
	m, snap := swTransferWatched(t)
	m, cmd := palPress(m, palEnter)
	msg := cmd()
	if want := []string{"api|work||" + swTransferClient}; !slices.Equal(*calls, want) {
		t.Fatalf("calls %v, want %v", *calls, want)
	}
	m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
	if l := dialogLines(m); palLineOf(l, "transferring…") != 1 {
		t.Fatalf("running dialog:\n%s", strings.Join(l, "\n"))
	}
	away := snapAt("api", busy("api"), waiting("other", 100))
	m = swTransferPoll(t, m, away)
	next, _ := m.Update(msg)
	m = next.(swModel)
	if m.transfer != nil || m.pal.active() || dialogLines(m) != nil || m.createBusy {
		t.Fatalf("after success: picker %+v pal %+v busy %v", m.transfer, m.pal, m.createBusy)
	}
	m = swTransferPoll(t, m, away)
	if m.cond.phase != swPaused || m.cond.escortee != "" {
		t.Errorf("taken off the new session: phase %v escortee %q", m.cond.phase, m.cond.escortee)
	}
	m = swTransferPoll(t, m, snap)
	if dialogLines(m) != nil || strings.Contains(m.View(), "Move this session to:") {
		t.Errorf("back in the lobby:\n%s", ansi.Strip(m.View()))
	}
}

// A partial success takes the client along too, and the transfer shows it the
// error there. The dialog must not stay open in a lobby nobody is on, holding
// the conductor: the status line has the error on the way back.
func TestSwTransferPartialSuccessTakesClientAlong(t *testing.T) {
	const want = "api → api-codex live; no prompt sent"
	swStubTransfer(t, "transferred api → api-codex (codex)", errors.New("no prompt sent"))
	m, snap := swTransferWatched(t)
	m, cmd := palPress(m, swRunes("j"), palEnter)
	m = swDeliver(m, cmd)
	m = swTransferPoll(t, m, snap)
	if l := dialogLines(m); palLineOf(l, want) != 1 {
		t.Fatalf("still on the lobby, dialog:\n%s", strings.Join(l, "\n"))
	}
	m = swTransferPoll(t, m, snapAt("api-codex", busy("api-codex"), waiting("other", 100)))
	if m.transfer != nil || m.pal.active() || dialogLines(m) != nil || !m.conductorFree(time.Now()) {
		t.Fatalf("client gone: picker %+v pal %+v", m.transfer, m.pal)
	}
	m = swTransferPoll(t, m, snap)
	if got := swStatusText(m); got != want {
		t.Errorf("back in the lobby, status %q, want %q", got, want)
	}
}

// Esc hides the dialog; from then on the status row names what is moving, and
// a dialog opened meanwhile is drawn over it.
func TestSwTransferHiddenIsNamed(t *testing.T) {
	swStubTransfer(t, "", nil)
	m, snap := swTransferWatched(t)
	m, _ = palPress(m, palEnter)
	rec := swMoving("api", "work", swTransferClient)
	m = swTransferPoll(t, m, snap, rec)
	if l := dialogLines(m); len(l) == 0 || l[0] != "Transfer api" || palLineOf(l, "transferring…") != 1 {
		t.Fatalf("dialog:\n%s", strings.Join(l, "\n"))
	}
	m, _ = palPress(m, palEsc)
	if got := swStatusText(m); dialogLines(m) != nil || got != "transferring api → work…" {
		t.Errorf("hidden: status %q\n%s", got, ansi.Strip(m.View()))
	}
	m, _ = palPress(m, palEsc) // clear the search
	m = palType(m, "d ci")
	m = swTransferPoll(t, m, snap, rec)
	if l := dialogLines(m); len(l) == 0 || !strings.HasPrefix(l[0], "Defer ") || palLineOf(l, "› ci▌") != 1 {
		t.Errorf("another dialog:\n%s", ansi.Strip(m.View()))
	}
}

// The dialog and the record both hold the conductor, and neither undoes the
// other: a failure left unread keeps it off after the record has gone, and
// once read it dispatches as usual. Opened without a morph, the dialog is all
// that holds it: there is no search or morph under it.
func TestSwTransferUnreadFailureHoldsConductor(t *testing.T) {
	swStubTransfer(t, "", errors.New("transfer failed, source restored: boom"))
	for _, morph := range []bool{true, false} {
		m, snap := swTransferWatched(t)
		if !morph {
			m.pal, m.transfer = swPalette{}, nil
			m.openTransferPicker()
		}
		m.cond.phase, m.cond.escortee = swEscorting, "api"
		m, cmd := palPress(m, palEnter)
		m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
		if m.cond.phase != swPaused || m.cond.escortee != "" {
			t.Fatalf("morph %v, held under the dialog: phase %v escortee %q", morph, m.cond.phase, m.cond.escortee)
		}
		m = swDeliver(m, cmd)
		for range 3 {
			if m = swTransferPoll(t, m, snap); m.cond.phase == swEscorting || m.transfer == nil {
				t.Fatalf("morph %v, unread: phase %v escortee %q picker %+v", morph, m.cond.phase, m.cond.escortee, m.transfer)
			}
		}
		m, _ = palPress(palPause(m), palEnter)
		if m = swTransferDispatch(t, m, snap); m.cond.escortee != "other" {
			t.Errorf("morph %v, read: phase %v escortee %q, want other", morph, m.cond.phase, m.cond.escortee)
		}
	}
}

// One Esc hides a running transfer and leaves the search, or the → list, it
// was opened from. Once the client has been taken along nobody is there to
// clear it, and it must not hold the conductor: a prompt handed back on the
// new session is followed by the next waiting one.
func TestSwTransferHiddenThenTakenAlongFreesConductor(t *testing.T) {
	for _, c := range []struct {
		name, line string
		err        error
		panel      bool
	}{
		{"success", "transferred api → api (work)", nil, false},
		{"success, from the → list", "transferred api → api (work)", nil, true},
		{"partial", "transferred api → api (work)", errors.New("relink failed"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			swStubTransfer(t, c.line, c.err)
			m, snap := swTransferWatched(t)
			if c.panel {
				m.pal, m.transfer = swPalette{}, nil
				palSelectRow(&m, "api")
				m, _ = palPress(m, palRight)
				m, _ = palPress(palType(m, "transfer"), palEnter)
				m = palPause(m)
			}
			m, cmd := palPress(m, palEnter)
			m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
			m, _ = palPress(m, palEsc)
			if m.transfer != nil || !m.pal.active() {
				t.Fatalf("one esc: picker %+v pal %+v", m.transfer, m.pal)
			}
			other := waiting("other", 100)
			m = swDeliver(m, cmd)
			m = swTransferPoll(t, m, snapAt("api", waiting("api", 200), other))
			swTransferLeftAlone(t, m, "landed")
			if m.pal.active() {
				t.Errorf("the search outlived the client: %+v", m.pal)
			}
			m = swTransferPoll(t, m, snapAt("api", busy("api"), other))
			if m.cond.phase != swEscorting || m.cond.escortee != "other" {
				t.Errorf("handed back: phase %v escortee %q, want other", m.cond.phase, m.cond.escortee)
			}
		})
	}
}

// A poll read before the result came still has the client on the lobby. That
// is not the client staying: the next one, with it gone, clears up.
func TestSwTransferStalePollStillFreesConductor(t *testing.T) {
	swStubTransfer(t, "transferred api → api (work)", nil)
	m, snap := swTransferWatched(t)
	m, cmd := palPress(m, palEnter)
	m, _ = palPress(m, palEsc)
	m = swDeliver(m, cmd)
	next, _ := m.Update(swSnapshotMsg{at: m.transferEnded.Add(-time.Second), snap: snap})
	if m = next.(swModel); !m.pal.active() {
		t.Fatal("the search went while the client was on the lobby")
	}
	m = swTransferPoll(t, m, snapAt("api", waiting("api", 200), waiting("other", 100)))
	if m.pal.active() || !m.conductorFree(time.Now()) {
		t.Errorf("client gone: pal %+v, conductor free %v", m.pal, m.conductorFree(time.Now()))
	}
}

// A prompt opened after hiding holds the user's own text: it stays, and holds
// the conductor, when the client is taken along.
func TestSwTransferHiddenKeepsLaterPrompt(t *testing.T) {
	swStubTransfer(t, "transferred api → api (work)", nil)
	m, snap := swTransferWatched(t)
	m, cmd := palPress(m, palEnter)
	m, _ = palPress(m, palEsc, palEsc)
	m = palType(m, "d ci")
	was := dialogLines(m)
	if len(was) == 0 || !strings.HasPrefix(was[0], "Defer ") {
		t.Fatalf("no Defer dialog: %q", was)
	}
	m = swTransferPoll(t, swDeliver(m, cmd), snapAt("api", busy("api"), snap.Sessions[1], waiting("other", 100)))
	if l := dialogLines(m); len(l) == 0 || l[0] != was[0] || palLineOf(l, "› ci▌") != 1 || m.pal.morph == nil {
		t.Errorf("the prompt changed: %q, morph %+v", l, m.pal.morph)
	}
	if m.conductorFree(time.Now()) {
		t.Error("conductor free under a prompt")
	}
}

// A client that stayed, as after a plain failure, is not one the transfer
// took: a search typed later is not cleared when it goes elsewhere.
func TestSwTransferKeepsLaterSearch(t *testing.T) {
	swStubTransfer(t, "", errors.New("boom"))
	m, snap := swTransferWatched(t)
	m, cmd := palPress(m, palEnter)
	m, _ = palPress(m, palEsc)
	m = swTransferPoll(t, swDeliver(m, cmd), snap)
	if m.pal.query != "t" {
		t.Fatalf("still on the lobby: search %q, want t", m.pal.query)
	}
	m = swTransferPoll(t, palType(m, "x"), snapAt("other", snap.Sessions...))
	if m.pal.query != "tx" {
		t.Errorf("search %q, want tx", m.pal.query)
	}
}

// The user went elsewhere while the transfer ran, and it failed: nobody is on
// the lobby to read the dialog, so it gives way to the status line.
func TestSwTransferFailureAfterUserLeft(t *testing.T) {
	swStubTransfer(t, "", errors.New("transfer failed, source untouched: boom"))
	for _, hidden := range []bool{false, true} {
		m, snap := swTransferWatched(t)
		m, cmd := palPress(m, palEnter)
		if hidden {
			m, _ = palPress(m, palEsc)
		}
		away := snapAt("other", busy("api"), waiting("other", 100))
		m = swTransferPoll(t, m, away)
		m = swTransferPoll(t, swDeliver(m, cmd), away)
		if m.transfer != nil || m.pal.active() || dialogLines(m) != nil || !m.conductorFree(time.Now()) {
			t.Errorf("hidden %v: picker %+v pal %+v", hidden, m.transfer, m.pal)
		}
		m = swTransferPoll(t, m, snap)
		if got, want := swStatusText(m), "transfer failed, source untouched: boom"; got != want {
			t.Errorf("hidden %v: status %q, want %q", hidden, got, want)
		}
		m = palType(m, "zz")
		if got, want := swStatusText(m), "transfer failed, source untouched: boom"; got != want {
			t.Errorf("hidden %v: after typing: status %q, want %q", hidden, got, want)
		}
		for _, k := range []tea.KeyMsg{palEsc, palEnter} {
			if read, _ := palPress(m, k); read.runErr != "" {
				t.Errorf("hidden %v: %q kept %q", hidden, k, read.runErr)
			}
		}
	}
}

// The transfer takes along the client it was typed in, also when that one
// reached the lobby after the last poll, and not the one driven until then.
func TestSwTransferFollowsTypedClient(t *testing.T) {
	const typed = "/dev/ttys042"
	calls := swStubTransfer(t, "transferred api → api (work)", nil)
	m := swTransferModel(t)
	m.snap.Lobby = "switchboard"
	m.snap.Clients = map[string]string{swTransferClient: "switchboard", typed: "cx"}
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m.lobbyClientsFn = func() (string, error) { return typed + "\t200\tswitchboard\n", nil }
	m, cmd := swPickPress(t, palPause(m), swEnter)
	if cmd == nil || m.transferClient != typed || m.cond.client != typed {
		t.Fatalf("cmd=%v follows %q, drives %q, want %q", cmd != nil, m.transferClient, m.cond.client, typed)
	}
	cmd()
	if !strings.Contains(fmt.Sprint(*calls), typed) {
		t.Errorf("transfer calls %v, want %q taken along", *calls, typed)
	}
}

// The client may be the conductor's already and still not be on the lobby in
// the last snapshot. It is taken along, and a poll from before the transfer
// failed does not close the reason in front of the user.
func TestSwTransferClientArrivedAfterPoll(t *testing.T) {
	calls := swStubTransfer(t, "", errors.New("refused"))
	m := swTransferModel(t)
	m.snap.Lobby = "switchboard"
	m.snap.Clients = map[string]string{swTransferClient: "cx"}
	m.cond.client = swTransferClient
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m.lobbyClientsFn = func() (string, error) { return swTransferClient + "\t200\tswitchboard\n", nil }
	m, cmd := swPickPress(t, palPause(m), swEnter)
	if cmd == nil || m.transferClient != swTransferClient {
		t.Fatalf("cmd=%v follows %q, want %q", cmd != nil, m.transferClient, swTransferClient)
	}
	next, _ := m.Update(cmd())
	m = next.(swModel)
	if len(*calls) != 1 || m.transfer == nil || m.transfer.result == "" {
		t.Fatalf("calls %v, dialog %+v, want the failure in it", *calls, m.transfer)
	}
	for at, open := range map[time.Duration]bool{-time.Second: true, time.Second: false} {
		next, _ := m.Update(swSnapshotMsg{at: m.transferEnded.Add(at), snap: m.snap})
		if got := next.(swModel).transfer != nil; got != open {
			t.Errorf("poll %v from the end: dialog open=%v, want %v", at, got, open)
		}
	}
}
