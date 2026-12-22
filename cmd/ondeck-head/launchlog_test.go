package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The launch log is dated, one line per launch whatever is in it, and
// private to the user even when the file was not.
func TestLaunchLogfAppends(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv(warnLogDirEnv, dir)
	path := filepath.Join(dir, launchLogName)

	launchLogf("first %s", "launch")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	launchLogf("second\r\nlaunch\nhere\r!")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\S+ pid=\d+ first launch\n\S+ pid=\d+ second \| launch \| here \| !\n$`)
	if !want.Match(data) {
		t.Errorf("log = %q, want two dated lines", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("log mode: %v, %v, want 0600", info, err)
	}
}

func TestLaunchLogRotates(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(warnLogDirEnv, dir)
	path := filepath.Join(dir, launchLogName)
	big := make([]byte, warnLogMaxBytes+1)
	if err := os.WriteFile(path, big, 0o600); err != nil {
		t.Fatal(err)
	}

	launchLogf("after rotation")
	launchLogf("and again")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "\n") != 2 || !strings.Contains(string(data), "after rotation") {
		t.Errorf("fresh log = %.200q, want only the two new lines", data)
	}
	if info, err := os.Stat(path + ".1"); err != nil || info.Size() != int64(len(big)) {
		t.Errorf("rotated log: info=%v err=%v, want the old %d bytes", info, err, len(big))
	}
}

// A log that cannot be written never stops the launch.
func TestLaunchLogUnwritableDirIsSilent(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(warnLogDirEnv, filepath.Join(file, "under"))
	launchLogf("nowhere to go")
}
