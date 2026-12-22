package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

var inFlightNow = time.Unix(1_700_000_000, 0)

func beginTestInFlight(t *testing.T, dir string, now time.Time) *inFlightHandle {
	t.Helper()
	h, err := beginInFlight(dir, "sid", inFlightTransfer{Source: "src", Target: "b", Clients: []string{"c2"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestInFlightRecordsTheTransfer(t *testing.T) {
	stubPidAlive(t, func(int) bool { return true })
	dir := filepath.Join(t.TempDir(), "transferring")
	h := beginTestInFlight(t, dir, inFlightNow)
	h.setClients([]string{"c1", "c2"})
	got := readInFlight(dir, inFlightNow)
	if len(got) != 1 || got[0].Source != "src" || got[0].Target != "b" || got[0].PID != os.Getpid() ||
		got[0].StartedAt != inFlightNow.Unix() || !slices.Equal(got[0].Clients, []string{"c1", "c2"}) {
		t.Fatalf("records = %+v", got)
	}
	if _, err := beginInFlight(dir, "sid", inFlightTransfer{Source: "src"}, inFlightNow); err == nil || err.Error() != "a transfer of src is already running" {
		t.Fatalf("second begin: %v", err)
	}
	// Another session's transfer is no obstacle.
	other, err := beginInFlight(dir, "sid-2", inFlightTransfer{Source: "two"}, inFlightNow)
	if err != nil {
		t.Fatal(err)
	}
	other.end()
	h.end()
	if got := readInFlight(dir, inFlightNow); len(got) != 0 {
		t.Fatalf("records after end = %+v", got)
	}
}

func TestInFlightDeadPidIgnored(t *testing.T) {
	alive := true
	stubPidAlive(t, func(int) bool { return alive })
	dir := t.TempDir()
	beginTestInFlight(t, dir, inFlightNow)
	alive = false
	if got := readInFlight(dir, inFlightNow); len(got) != 0 {
		t.Fatalf("records = %+v", got)
	}
	// Nor does it stop the next one.
	beginTestInFlight(t, dir, inFlightNow)
}

func TestInFlightExpiresAfterTenMinutes(t *testing.T) {
	stubPidAlive(t, func(int) bool { return true })
	dir := t.TempDir()
	old := beginTestInFlight(t, dir, inFlightNow)
	if got := readInFlight(dir, inFlightNow.Add(10*time.Minute-time.Second)); len(got) != 1 {
		t.Fatalf("just under ten minutes: %+v", got)
	}
	later := inFlightNow.Add(10 * time.Minute)
	if got := readInFlight(dir, later); len(got) != 0 {
		t.Fatalf("at ten minutes: %+v", got)
	}
	beginTestInFlight(t, dir, later)
	// The expired one finishing late leaves its replacement alone.
	old.setClients([]string{"c9"})
	old.end()
	if got := readInFlight(dir, later); len(got) != 1 || got[0].StartedAt != later.Unix() || !slices.Equal(got[0].Clients, []string{"c2"}) {
		t.Fatalf("replacement = %+v", got)
	}
}

// A process that died while creating its record leaves an empty file.
func TestInFlightReplacesUnreadableRecord(t *testing.T) {
	stubPidAlive(t, func(int) bool { return true })
	dir := t.TempDir()
	if err := os.WriteFile(sessionRecordFile(dir, "sid"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readInFlight(dir, inFlightNow); len(got) != 0 {
		t.Fatalf("records = %+v", got)
	}
	beginTestInFlight(t, dir, inFlightNow)
	if got := readInFlight(dir, inFlightNow); len(got) != 1 {
		t.Fatalf("records = %+v", got)
	}
}

// A refused transfer has nothing to end.
func TestInFlightNeverBegunIsSafe(t *testing.T) {
	var h *inFlightHandle
	h.setClients([]string{"c1"})
	h.end()
}

// A start that finds another holding the lock waits, then sees its record.
func TestInFlightWaitsForTheLock(t *testing.T) {
	stubPidAlive(t, func(int) bool { return true })
	dir := t.TempDir()
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := beginInFlight(dir, "sid", inFlightTransfer{Source: "src"}, inFlightNow)
		done <- err
	}()
	// Held, it can never answer, so this cannot fail by being slow.
	select {
	case err := <-done:
		t.Fatalf("began (err %v) while another held the lock", err)
	case <-time.After(50 * time.Millisecond):
	}
	rec := `{"source":"src","target":"b","pid":1,"started_at":1700000000}`
	if err := os.WriteFile(sessionRecordFile(dir, "sid"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || err.Error() != "a transfer of src is already running" {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting after the lock was released")
	}
}

// A crashed transfer never removes its record; the next one, of any session,
// does. A live one is left alone.
func TestInFlightBeginSweepsDeadRecords(t *testing.T) {
	stubPidAlive(t, func(pid int) bool { return pid != 2 })
	dir := t.TempDir()
	fresh, stale := inFlightNow.Unix(), inFlightNow.Add(-inFlightMaxAge).Unix()
	for id, rec := range map[string]string{
		"live":    fmt.Sprintf(`{"source":"live","pid":1,"started_at":%d}`, fresh),
		"dead":    fmt.Sprintf(`{"source":"dead","pid":2,"started_at":%d}`, fresh),
		"expired": fmt.Sprintf(`{"source":"expired","pid":1,"started_at":%d}`, stale),
		"cut-off": "",
	} {
		if err := os.WriteFile(sessionRecordFile(dir, id), []byte(rec), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := beginTestInFlight(t, dir, inFlightNow)
	got, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{sessionRecordFile(dir, "live"), h.path}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("files %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, ".lock")); err != nil {
		t.Errorf("the lock went too: %v", err)
	}
}
