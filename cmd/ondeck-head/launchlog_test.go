package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The launch log is dated, one line per launch whatever is in it, and
// private to the user.
func TestLaunchLogfAppends(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	t.Setenv(warnLogDirEnv, dir)
	path := filepath.Join(dir, launchLogName)

	launchLogf("first %s", "launch")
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

// It stays near the cap even when it cannot be renamed, as the warning log
// does.
func TestLaunchLogTruncatesWhenRotationFails(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(warnLogDirEnv, dir)
	path := filepath.Join(dir, launchLogName)
	if err := os.WriteFile(path, make([]byte, warnLogMaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path+".1", "blocker"), 0o755); err != nil {
		t.Fatal(err)
	}

	launchLogf("after a failed rotation")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "rotation failed (rename: ") || !strings.HasSuffix(lines[1], " after a failed rotation") {
		t.Errorf("log = %d bytes, %.300q, want the rotation note and the new line", len(data), lines)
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

// With no state dir the log goes to the shared temp dir, under a name of the
// user's own.
func TestLaunchLogFallbackNameCarriesUID(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("HOME", "")
	t.Setenv(warnLogDirEnv, "")
	t.Setenv("CLAUDEMUX_WARN_LOG_DIR", "")
	if _, err := os.UserHomeDir(); err == nil {
		t.Skip("os.UserHomeDir resolves without HOME on this platform")
	}

	launchLogf("homeless launch")

	data, err := os.ReadFile(filepath.Join(tmp, fmt.Sprintf("claudemux-launches-%d.log", os.Getuid())))
	if err != nil || !strings.Contains(string(data), "homeless launch") {
		t.Errorf("fallback log = %q, %v, want the launch", data, err)
	}
}

// A launch the log cannot take is left in the warning log.
func TestLaunchLogUnopenableIsWarned(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(warnLogDirEnv, dir)
	if err := os.Mkdir(filepath.Join(dir, launchLogName), 0o700); err != nil {
		t.Fatal(err)
	}

	launchLogf("lost launch")

	data, err := os.ReadFile(filepath.Join(dir, warnLogName))
	if err != nil || !strings.Contains(string(data), "could not be written") || !strings.Contains(string(data), "lost launch") || !strings.Contains(string(data), "is a directory") {
		t.Errorf("warning log = %q, %v, want the failed launch-log write", data, err)
	}
}
