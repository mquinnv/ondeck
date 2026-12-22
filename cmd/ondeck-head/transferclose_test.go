package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeTransferTmux struct {
	calls   []string
	clients string
	panes   string
	failSw  int // first N switch-client calls fail
}

func (f *fakeTransferTmux) run(args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	switch args[0] {
	case "list-clients":
		return f.clients, nil
	case "list-panes":
		return f.panes, nil
	case "switch-client":
		if f.failSw > 0 {
			f.failSw--
			return "", errors.New("no such session")
		}
	}
	return "", nil
}

func transferCloseDirs(t *testing.T, name, id string) (hb, closed string) {
	t.Helper()
	root := t.TempDir()
	hb, closed = filepath.Join(root, "hb"), filepath.Join(root, "closed")
	rec := sessionRecord{SessionName: name, SessionID: id, State: "Idle", LastSeen: 1}
	if err := writeSessionRecordAt(hb, sessionRecordFile(hb, name), rec); err != nil {
		t.Fatal(err)
	}
	return hb, closed
}

func stubPidAlive(t *testing.T, fn func(int) bool) {
	t.Helper()
	old := pidAlive
	pidAlive = fn
	t.Cleanup(func() { pidAlive = old })
}

func TestCloseForTransferOrder(t *testing.T) {
	hb, closed := transferCloseDirs(t, "src", "sid-1")
	stubPidAlive(t, func(int) bool { return false })
	f := &fakeTransferTmux{clients: "c1\n", panes: "111\n222\n", failSw: 1}
	if err := closeForTransfer(f.run, hb, closed, "src", "sid-1", time.Second, func(time.Duration) {}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"list-clients -t =src: -F #{client_name}",
		"switch-client -c c1 -t =" + swLobbySession,
		"switch-client -c c1 -l",
		"list-panes -s -t =src: -F #{pane_pid}",
		"kill-session -t =src",
	}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
	recs := readSessionRecords(closed)
	if len(recs) != 1 || recs[0].Rec.ClosedAt == 0 {
		t.Fatalf("closed records = %+v", recs)
	}
	if len(readSessionRecords(hb)) != 0 {
		t.Fatal("heartbeat not archived")
	}
}

func TestCloseForTransferWaitsForPids(t *testing.T) {
	hb, closed := transferCloseDirs(t, "src", "sid-1")
	polls := 0
	stubPidAlive(t, func(int) bool { polls++; return polls <= 3 })
	f := &fakeTransferTmux{panes: "111\n"}
	sleeps := 0
	var closedAtSleep []int
	err := closeForTransfer(f.run, hb, closed, "src", "sid-1", 5*time.Second, func(time.Duration) {
		sleeps++
		closedAtSleep = append(closedAtSleep, len(readSessionRecords(closed)))
	})
	if err != nil {
		t.Fatal(err)
	}
	if sleeps != 3 {
		t.Fatalf("sleeps = %d, want 3", sleeps)
	}
	for _, n := range closedAtSleep {
		if n != 0 {
			t.Fatal("heartbeat archived before the pids exited")
		}
	}
	if len(readSessionRecords(closed)) != 1 {
		t.Fatal("heartbeat not archived after the pids exited")
	}
}

func TestCloseForTransferRefusesLingeringHeartbeat(t *testing.T) {
	hb, closed := transferCloseDirs(t, "src", "sid-1")
	other := sessionRecord{SessionName: "other", SessionID: "sid-1", State: "Idle", LastSeen: 1}
	if err := writeSessionRecordAt(hb, sessionRecordFile(hb, "other"), other); err != nil {
		t.Fatal(err)
	}
	stubPidAlive(t, func(int) bool { return false })
	f := &fakeTransferTmux{}
	err := closeForTransfer(f.run, hb, closed, "src", "sid-1", time.Second, func(time.Duration) {})
	if !errors.Is(err, errLingeringHeartbeat) {
		t.Fatalf("err = %v, want errLingeringHeartbeat", err)
	}
}

func TestCloseForTransferNeverSendsKeys(t *testing.T) {
	hb, closed := transferCloseDirs(t, "src", "sid-1")
	stubPidAlive(t, func(int) bool { return false })
	f := &fakeTransferTmux{clients: "c1\n", panes: "111\n"}
	if err := closeForTransfer(f.run, hb, closed, "src", "sid-1", time.Second, func(time.Duration) {}); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "send-keys") {
			t.Fatalf("send-keys called: %q", c)
		}
	}
}
