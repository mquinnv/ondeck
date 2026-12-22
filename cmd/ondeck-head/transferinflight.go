package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// In-flight records: one file per running transfer. The lobby reads them to
// leave the waiting clients alone and to show what is moving, and a second
// transfer of the same session is refused over one.

// inFlightMaxAge is when a record counts for nothing even though its process
// is there: the pid may have been reused, and a record must never hold the
// conductor for good. A transfer's own timeouts end it well before this.
const inFlightMaxAge = 10 * time.Minute

// inFlightTransfer is one running transfer.
type inFlightTransfer struct {
	Source    string   `json:"source"`
	Target    string   `json:"target"` // the account's name, or "codex"
	Clients   []string `json:"clients,omitempty"`
	PID       int      `json:"pid"`
	StartedAt int64    `json:"started_at"` // unix seconds
}

func (t inFlightTransfer) live(now time.Time) bool {
	return pidAlive(t.PID) && now.Sub(time.Unix(t.StartedAt, 0)) < inFlightMaxAge
}

// transferInFlightDirFn is ~/.claude/claudemux/transferring, "" when the home
// dir can't be resolved; a var so tests can point it at a temp dir.
var transferInFlightDirFn = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "claudemux", "transferring")
}

// errTransferRunning refuses a second transfer of source.
func errTransferRunning(source string) error {
	return fmt.Errorf("a transfer of %s is already running", source)
}

// inFlightHandle is this process's own record. A nil one, which is what a
// transfer refused before it began has, does nothing.
type inFlightHandle struct {
	path string
	rec  inFlightTransfer
}

// beginInFlight records t, by this process from now on, as the transfer of
// sessionID. It refuses while another live one is recorded.
func beginInFlight(dir, sessionID string, t inFlightTransfer, now time.Time) (*inFlightHandle, error) {
	if dir == "" {
		return nil, errors.New("recording the transfer: no home directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("recording the transfer: %w", err)
	}
	// O_EXCL settles two first transfers. The lock settles two that both find
	// the same dead record, where the slower would delete the faster's new one.
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("recording the transfer: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, fmt.Errorf("recording the transfer: %w", err)
	}

	path := sessionRecordFile(dir, sessionID)
	if old, ok := loadInFlight(path); ok && old.live(now) {
		return nil, errTransferRunning(old.Source)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("recording the transfer: %w", err)
	}
	sweepInFlight(dir, now)
	t.PID, t.StartedAt = os.Getpid(), now.Unix()
	data, err := json.Marshal(t)
	if err != nil {
		return nil, fmt.Errorf("recording the transfer: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("recording the transfer: %w", err)
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(path)
		return nil, fmt.Errorf("recording the transfer: %w", werr)
	}
	return &inFlightHandle{path: path, rec: t}, nil
}

// sweepInFlight removes the records that count for nothing, which a crashed
// transfer leaves behind. The caller holds the lock, so an unreadable one is
// not one being created. Best effort: they are ignored wherever they are read.
func sweepInFlight(dir string, now time.Time) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	for _, path := range paths {
		if t, ok := loadInFlight(path); ok && t.live(now) {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			warnLogf("removing the record of a crashed transfer: %v", err)
		}
	}
}

// ours is whether the file is still this transfer's: once it has expired,
// another may have taken its place.
func (h *inFlightHandle) ours() bool {
	cur, ok := loadInFlight(h.path)
	return ok && cur.PID == h.rec.PID && cur.StartedAt == h.rec.StartedAt
}

// setClients records who is waiting. Best effort: without it the conductor
// may take a client that was about to be moved, and the transfer goes on.
func (h *inFlightHandle) setClients(clients []string) {
	if h == nil || !h.ours() {
		return
	}
	h.rec.Clients = slices.Clone(clients)
	data, err := json.Marshal(h.rec)
	if err == nil {
		err = atomicWrite(h.path, data, 0o600)
	}
	if err != nil {
		warnLogf("transfer %s: recording who is waiting: %v", h.rec.Source, err)
	}
}

// end removes the record.
func (h *inFlightHandle) end() {
	if h == nil || !h.ours() {
		return
	}
	if err := os.Remove(h.path); err != nil && !os.IsNotExist(err) {
		warnLogf("transfer %s: removing its record: %v", h.rec.Source, err)
	}
}

func loadInFlight(path string) (inFlightTransfer, bool) {
	var t inFlightTransfer
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &t) != nil {
		return inFlightTransfer{}, false
	}
	return t, true
}

// readInFlight is the transfers running now. One whose process is gone, or
// that is too old, is left out.
func readInFlight(dir string, now time.Time) []inFlightTransfer {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var live []inFlightTransfer
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		if t, ok := loadInFlight(filepath.Join(dir, e.Name())); ok && t.live(now) {
			live = append(live, t)
		}
	}
	return live
}

// mergeInFlight combines two reads of the records, by source. A transfer's
// clients are everyone either read names: one read may predate a client being
// added, the other may follow its removal.
func mergeInFlight(before, after []inFlightTransfer) []inFlightTransfer {
	merged := slices.Clone(before)
	for _, t := range after {
		i := slices.IndexFunc(merged, func(m inFlightTransfer) bool { return m.Source == t.Source })
		if i < 0 {
			merged = append(merged, t)
			continue
		}
		clients := slices.Clone(merged[i].Clients)
		for _, c := range t.Clients {
			if !slices.Contains(clients, c) {
				clients = append(clients, c)
			}
		}
		t.Clients = clients
		merged[i] = t
	}
	return merged
}
