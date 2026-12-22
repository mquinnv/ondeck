package main

import (
	"os"
	"path/filepath"
	"slices"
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
