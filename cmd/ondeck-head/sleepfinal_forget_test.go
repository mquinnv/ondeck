package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// forgetModel is swSleeperModel with nap's record on disk.
func forgetModel(t *testing.T) swModel {
	t.Helper()
	dir := useSleepDir(t)
	m := swSleeperModel()
	if err := writeSleepRecord(dir, m.sleepers["nap"]); err != nil {
		t.Fatal(err)
	}
	return m
}

// Forget asks first (TestDialogForgetConfirm); a sleeper whose wake began
// meanwhile is left to the wake.
func TestLobbyForgetLeavesAWakingSleeper(t *testing.T) {
	m := forgetModel(t)
	next, _ := swLetter(m, "X")
	m = palPause(next.(swModel))
	m.waking = map[string]bool{"nap": true}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(swModel)
	if len(readSleepRecords(sleepDirFn())) != 1 {
		t.Fatal("a waking sleeper must not be forgotten")
	}
	if l := dialogLines(m); palLineOf(l, "nap is waking") < 0 {
		t.Errorf("the dialog does not say why:\n%s", strings.Join(l, "\n"))
	}
	// Asked while the wake is on, it is not even a question.
	m, _ = palPress(m, palEsc, palEnter)
	if dialogLines(m) != nil || !strings.Contains(m.View(), "nap is waking") {
		t.Errorf("want the reason on the status line:\n%s", m.View())
	}
}

// A record that cannot be deleted would be listed again at the next poll, so
// the dialog stays and says so rather than "forgot".
func TestLobbyForgetKeepsASleeperItCannotDelete(t *testing.T) {
	m := forgetModel(t)
	path := sessionRecordFile(sleepDirFn(), "nap")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}
	next, _ := swLetter(m, "X")
	m = palPause(next.(swModel))
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(swModel)
	if l := dialogLines(m); palLineOf(l, "could not forget nap") < 0 {
		t.Errorf("the dialog does not say why:\n%s", strings.Join(l, "\n"))
	}
	if s, ok := m.snap.session("nap"); !ok || !s.Sleeping {
		t.Error("the row must stay")
	}
	if _, ok := m.sleepers["nap"]; !ok {
		t.Error("the record must stay")
	}
	if strings.Contains(m.undeferNote, "forgot") {
		t.Errorf("note = %q", m.undeferNote)
	}
}

// The row above the cursor goes: the cursor stays on its session.
func TestLobbyForgetAboveKeepsTheCursor(t *testing.T) {
	m := forgetModel(t)
	first, last := testSleepRecord("first", "sid-2"), testSleepRecord("last", "sid-3")
	if err := writeSleepRecord(sleepDirFn(), first); err != nil {
		t.Fatal(err)
	}
	m.snap.Sessions = []swSession{sleeperSession(first), m.snap.Sessions[m.sel], sleeperSession(last)}
	m.sel = 1
	if err := m.forgetSleeper("first"); err != nil {
		t.Fatal(err)
	}
	if got := m.snap.Sessions[m.sel].Name; got != "nap" {
		t.Errorf("cursor on %q, want nap", got)
	}
}

func TestSwitchboardHelpListsForget(t *testing.T) {
	if !slices.Contains(switchboardShortcuts, "X Forget a sleeper") {
		t.Error("the lobby help must list X")
	}
}

// A failed auto-wake is not retried every grace: the watch stops waking
// that name until a manual wake or a changed record.
func TestLobbyAutoWakeBacksOffAfterFailure(t *testing.T) {
	useSleepDir(t)
	calls := recordWakes(t)
	rec := linkedSleeper("nap")
	m, msg := sleepWatchModel(t, rec, "Idle")
	m.snap.Sessions = m.snap.Sessions[:len(m.snap.Sessions)-1] // ci gone
	msg.snap = m.snap
	t0 := time.Now()
	poll := func(m swModel, d time.Duration) swModel {
		msg.at = t0.Add(d)
		next, _ := m.Update(msg)
		return next.(swModel)
	}
	m = poll(m, 0)
	m = poll(m, deferGrace+time.Second)
	if len(*calls) != 1 {
		t.Fatalf("wakes = %d, want the first auto-wake", len(*calls))
	}
	next, _ := m.Update(swWokeMsg{name: "nap", then: (*calls)[0].then, note: (*calls)[0].note, err: errors.New("launcher: boom")})
	m = next.(swModel)
	for _, d := range []time.Duration{2 * deferGrace, 3*deferGrace + time.Second, 5 * deferGrace, 7 * deferGrace} {
		m = poll(m, d)
	}
	if len(*calls) != 1 {
		t.Fatalf("wakes = %d after a failed auto-wake, want no retry", len(*calls))
	}
	// A manual wake still works, and clears the backoff.
	for i, s := range m.snap.Sessions {
		if s.Name == "nap" {
			m.sel = i
		}
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(swModel)
	if len(*calls) != 2 {
		t.Fatalf("wakes = %d, want the manual wake", len(*calls))
	}
	if _, ok := m.autoWakeFailed["nap"]; ok {
		t.Error("a manual wake must clear the backoff")
	}
}

func TestLobbyAutoWakeBackoffEndsWhenRecordChanges(t *testing.T) {
	useSleepDir(t)
	calls := recordWakes(t)
	rec := linkedSleeper("nap")
	m, msg := sleepWatchModel(t, rec, "Idle")
	m.snap.Sessions = m.snap.Sessions[:len(m.snap.Sessions)-1]
	msg.snap = m.snap
	m.autoWakeFailed = map[string]int64{"nap": rec.SleptAt - 100} // an older sleep's failure
	t0 := time.Now()
	msg.at = t0
	next, _ := m.Update(msg)
	msg.at = t0.Add(deferGrace + time.Second)
	next.(swModel).Update(msg)
	if len(*calls) != 1 {
		t.Fatalf("wakes = %d, want the watch to resume for a changed record", len(*calls))
	}
}

func TestWakeLaunchDirGoneSaysForget(t *testing.T) {
	m := swSleeperModel()
	done := make(chan error, 1)
	m.wakeWaiters = map[string][]chan error{"nap": {done}}
	next, _ := m.Update(swWokeMsg{name: "nap", then: wakeSwitch, err: errLaunchDirGone})
	if note := next.(swModel).undeferNote; !strings.HasSuffix(note, "launch dir gone · X ↵ ↵ to forget") {
		t.Errorf("note = %q", note)
	}
	if err := <-done; err == nil || !strings.HasSuffix(err.Error(), "launch dir gone · X ↵ ↵ to forget") {
		t.Errorf("phone error = %v", err)
	}
}
