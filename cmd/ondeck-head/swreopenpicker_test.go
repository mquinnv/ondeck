package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// reopenModel is a lobby whose closed dir holds recs, with no pane map.
func reopenModel(t *testing.T, recs ...sessionRecord) swModel {
	t.Helper()
	dir := t.TempDir()
	orig := closedDirFn
	closedDirFn = func() string { return dir }
	t.Cleanup(func() { closedDirFn = orig })
	for _, r := range recs {
		if err := writeSessionRecord(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	m := newSwModelFor("%9", ClaudeConfig{})
	m.width, m.height = 100, 30
	return m
}

func recentClosed(name, id string, ago time.Duration) sessionRecord {
	return sessionRecord{SessionName: name, SessionID: id, LaunchDir: "/p/" + name, ClosedAt: time.Now().Add(-ago).Unix()}
}

func TestReopenPickerListsNewestFirst(t *testing.T) {
	m := reopenModel(t, recentClosed("old", "i1", 2*time.Hour), recentClosed("new", "i2", time.Minute))
	m.openReopenPicker(time.Now())
	if m.reopen == nil || len(m.reopen.recs) != 2 || m.reopen.recs[0].Rec.SessionName != "new" {
		t.Fatalf("picker = %+v", m.reopen)
	}
	l := dialogLines(m)
	if n, o := palLineOf(l, "▸ new"), palLineOf(l, "  old"); n < 0 || o != n+1 {
		t.Errorf("view:\n%s", m.View())
	}
}

func TestFilterLiveClosed(t *testing.T) {
	recs := []loadedRecord{{Rec: sessionRecord{SessionName: "a", SessionID: "live"}}, {Rec: sessionRecord{SessionName: "b", SessionID: "gone"}}}
	got := filterLiveClosed(recs, map[string]bool{"live": true})
	if len(got) != 1 || got[0].Rec.SessionName != "b" {
		t.Fatalf("got %+v", got)
	}
}

func TestReopenPickerHidesLiveSession(t *testing.T) {
	// The pane-map read goes through paneMapDir (HOME), so point HOME at a
	// temp dir holding a map for pane %5 whose session is the closed one.
	home := t.TempDir()
	t.Setenv("HOME", home)
	pm := filepath.Join(home, ".claude", "claudemux", "panes")
	if err := os.MkdirAll(pm, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pm, "5.json"), []byte(`{"session_id":"i1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	m := reopenModel(t, recentClosed("a", "i1", time.Minute), recentClosed("b", "i2", time.Minute))
	m.snap.Sessions = []swSession{{Name: "x", ClaudePane: "%5"}}
	m, _ = swPickPress(t, m, swRunes("u"), palEnter)
	if len(m.reopen.recs) != 1 || m.reopen.recs[0].Rec.SessionName != "b" {
		t.Fatalf("recs = %+v", m.reopen.recs)
	}
}

func TestReopenPickerEmpty(t *testing.T) {
	m := reopenModel(t)
	m, _ = swPickPress(t, m, swRunes("u"), palEnter)
	if m.reopen == nil || !strings.Contains(m.View(), "nothing closed in the last 7 days") {
		t.Fatalf("view:\n%s", m.View())
	}
	m, c := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if c != nil {
		t.Error("enter on empty list returned a cmd")
	}
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.reopen != nil {
		t.Error("esc did not close")
	}
}

func TestReopenPickerBusyIgnored(t *testing.T) {
	m := reopenModel(t, recentClosed("a", "i1", time.Minute))
	m.createBusy = true
	m, _ = swPickPress(t, m, swRunes("u"), palEnter)
	if m.reopen != nil {
		t.Error("picker opened while busy")
	}
}

func TestReopenPickerEnterLaunches(t *testing.T) {
	r := recentClosed("a", "11111111-2222-3333-4444-555555555555", time.Minute)
	r.LaunchDir = t.TempDir()
	m := reopenModel(t, r)
	orig := swReopenLaunch
	t.Cleanup(func() { swReopenLaunch = orig })
	swReopenLaunch = func(context.Context, []string) (string, error) { return "a2", nil }
	m, _ = swPickPress(t, m, swRunes("u"), palEnter)
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.reopen != nil || !m.createBusy || cmd == nil {
		t.Fatalf("reopen=%v busy=%v cmd=%v", m.reopen, m.createBusy, cmd)
	}
	if msg, ok := cmd().(swReopenMsg); !ok || msg.name != "a2" {
		t.Fatalf("msg = %+v err=%v", msg, msg.err)
	}
}

// Enter reopens the highlighted record, not the first: after moving to it, and
// after filtering to it.
func TestReopenPickerLaunchesTheHighlighted(t *testing.T) {
	const first, second = "11111111-2222-3333-4444-555555555555", "66666666-7777-8888-9999-000000000000"
	for name, keys := range map[string][]tea.KeyMsg{
		"down":   {{Type: tea.KeyDown}},
		"filter": {swRunes("bravo")},
	} {
		a, b := recentClosed("alpha", first, time.Minute), recentClosed("bravo", second, time.Hour)
		a.LaunchDir, b.LaunchDir = t.TempDir(), t.TempDir()
		m := reopenModel(t, a, b)
		var got []string
		orig := swReopenLaunch
		t.Cleanup(func() { swReopenLaunch = orig })
		swReopenLaunch = func(_ context.Context, args []string) (string, error) {
			got = args
			return "bravo", nil
		}
		m, _ = swPickPress(t, m, swRunes("u"), palEnter)
		m, _ = swPickPress(t, m, keys...)
		_, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
		if cmd == nil {
			t.Fatalf("%s: enter returned no cmd", name)
		}
		if msg, ok := cmd().(swReopenMsg); !ok || msg.err != nil {
			t.Fatalf("%s: msg = %+v", name, msg)
		}
		if !slices.Contains(got, second) || !slices.Contains(got, b.LaunchDir) {
			t.Errorf("%s: launched %q, want bravo's session %s", name, got, second)
		}
	}
}

func TestAutoRestartHeldWhileReopenOpen(t *testing.T) {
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
	m := newSwModelFor("%9", ClaudeConfig{})
	m.launchBin, m.launchBinOK = stamp, true
	if !m.shouldAutoRestart(time.Now()) {
		t.Fatal("baseline: replaced binary should restart")
	}
	m.reopen = &swReopenPicker{}
	if m.shouldAutoRestart(time.Now()) {
		t.Error("restart not held while reopen picker open")
	}
}

func TestSwModelReopenStatusWording(t *testing.T) {
	m := swTestModel()
	m.createBusy, m.reopenBusy = true, true
	if view := ansi.Strip(m.View()); !strings.Contains(view, "reopening session") || strings.Contains(view, "creating session") {
		t.Errorf("reopen in flight:\n%s", view)
	}
	next, _ := m.Update(swReopenMsg{name: "api", err: errors.New("boom")})
	got := next.(swModel)
	if got.reopenBusy || got.createBusy {
		t.Error("busy flags must clear")
	}
	view := ansi.Strip(got.View())
	if !strings.Contains(view, "reopen api failed: boom") || strings.Contains(view, "create failed") {
		t.Errorf("reopen failure wording:\n%s", view)
	}
}

func TestReopenBoxFitsAndCenters(t *testing.T) {
	m := reopenModel(t, recentClosed("api", "i1", time.Minute))
	m.width, m.height = 120, 30
	m.openReopenPicker(time.Now())
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	top := -1
	for i, l := range lines {
		if strings.Contains(l, "┌ Reopen a closed session") {
			top = i
			break
		}
	}
	if top < 0 {
		t.Fatalf("no box:\n%s", strings.Join(lines, "\n"))
	}
	l := lines[top]
	x := strings.Index(l, "┌")
	w := ansi.StringWidth(strings.TrimRight(l[x:], " "))
	if w != swDialogMaxInner+swDialogFrameW {
		t.Errorf("box width %d, want %d", w, swDialogMaxInner+swDialogFrameW)
	}
	if left := ansi.StringWidth(l[:x]); left < (120-w)/2-1 || left > (120-w)/2+1 {
		t.Errorf("box at column %d, want centered for width %d", left, w)
	}
	if top < 5 || top > 20 {
		t.Errorf("box top at row %d, want mid-screen", top)
	}
}

// The reopened session goes to the window Enter was pressed in.
func TestReopenClaimsTypedClient(t *testing.T) {
	m := reopenModel(t, recentClosed("alpha", "11111111-2222-3333-4444-555555555555", time.Minute))
	m.snap.Lobby, m.cond.client = "switchboard", "/dev/ttys000"
	m.lobbyClientsFn = func() (string, error) { return "/dev/ttys042\t200\tswitchboard\n", nil }
	m, _ = swPickPress(t, m, swRunes("u"), palEnter, palEnter)
	if !m.reopenBusy || m.cond.client != "/dev/ttys042" {
		t.Errorf("busy=%v client=%q", m.reopenBusy, m.cond.client)
	}
}
