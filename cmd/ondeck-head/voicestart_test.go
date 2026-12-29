package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func noOut(string, ...string) (string, error) { return "", nil }

func readVoiceSettings(t *testing.T, dir string) (allow, deny []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s.Permissions.Allow, s.Permissions.Deny
}

func TestVoiceStartWritesSettings(t *testing.T) {
	fresh := func(name string, args ...string) error {
		if args[0] == "has-session" {
			return errors.New("no session")
		}
		return nil
	}
	wantAllow := []string{"Bash(ondeck-head voice:*)", "Skill(ondeck-voice)"}
	base := []string{"Bash(curl:*)", "Bash(wget:*)", "Bash(env:*)", "Bash(printenv:*)",
		"Bash(tmux:*)", "Bash(python:*)", "Bash(python3:*)", "Bash(node:*)", "Bash(nc:*)", "Bash(cat:*)"}

	dir := t.TempDir()
	if err := voiceStartWith(dir, "/keys/summary.key", VoiceConfig{}, &bytes.Buffer{}, fresh, noOut); err != nil {
		t.Fatal(err)
	}
	allow, deny := readVoiceSettings(t, dir)
	if !reflect.DeepEqual(allow, wantAllow) {
		t.Errorf("allow = %v", allow)
	}
	if want := append(append([]string{}, base...), "Read(//keys/summary.key)"); !reflect.DeepEqual(deny, want) {
		t.Errorf("deny = %v, want %v", deny, want)
	}
	md, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if !strings.Contains(string(md), "ondeck-voice skill") {
		t.Errorf("CLAUDE.md = %q", md)
	}

	dir2 := t.TempDir()
	if err := voiceStartWith(dir2, "", VoiceConfig{}, &bytes.Buffer{}, fresh, noOut); err != nil {
		t.Fatal(err)
	}
	if _, deny := readVoiceSettings(t, dir2); !reflect.DeepEqual(deny, base) {
		t.Errorf("deny without key file = %v", deny)
	}

	// A relative key file is denied by its absolute path.
	dir3 := t.TempDir()
	if err := voiceStartWith(dir3, "keys/summary.key", VoiceConfig{}, &bytes.Buffer{}, fresh, noOut); err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs("keys/summary.key")
	if _, deny := readVoiceSettings(t, dir3); deny[len(deny)-1] != "Read(/"+abs+")" {
		t.Errorf("relative key file deny = %v, want Read(/%s)", deny, abs)
	}
}

func TestVoiceStartRuns(t *testing.T) {
	var calls [][]string
	run := func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		if name == "tmux" && args[0] == "has-session" {
			return errors.New("no session")
		}
		return nil
	}
	dir := t.TempDir()
	var out bytes.Buffer
	if err := voiceStartWith(dir, "", VoiceConfig{}, &out, run, noOut); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %v", calls)
	}
	// The conductor runs in default mode, not the launcher's auto: anything
	// off its allow-list stops on screen.
	if want := []string{"env", "ONDECK_PERMISSION_MODE=default", launcherCommand(), "-n", "-d", "-W", "-N", "voice", dir}; !reflect.DeepEqual(calls[1], want) {
		t.Errorf("launcher call = %v, want %v", calls[1], want)
	}
	if want := []string{"tmux", "set-option", "-t", "=voice:", "@claudemux_voice", "1"}; !reflect.DeepEqual(calls[2], want) {
		t.Errorf("set-option = %v", calls[2])
	}
	if want := "Conductor ready in session \"voice\". Switch to it and type /voice call.\n"; out.String() != want {
		t.Errorf("out = %q", out.String())
	}
}

func TestVoiceStartExisting(t *testing.T) {
	var calls [][]string
	run := func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		return nil
	}
	var out bytes.Buffer
	marked := func(string, ...string) (string, error) { return "1\n", nil }
	if err := voiceStartWith(t.TempDir(), "", VoiceConfig{}, &out, run, marked); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0][1] != "has-session" {
		t.Errorf("calls = %v, want only has-session", calls)
	}
	if !strings.Contains(out.String(), "already running") {
		t.Errorf("out = %q", out.String())
	}
}

func TestVoiceStartExistingUnmarked(t *testing.T) {
	var calls [][]string
	run := func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		return nil
	}
	err := voiceStartWith(t.TempDir(), "", VoiceConfig{}, &bytes.Buffer{}, run, noOut)
	if err == nil || !strings.Contains(err.Error(), "isn't the conductor") {
		t.Fatalf("err = %v", err)
	}
	if len(calls) != 1 {
		t.Errorf("calls = %v, want only has-session", calls)
	}
}

// The conductor reads its memory back on every start: with no matcher the
// hook runs on startup, resume, clear and compaction. settings.local.json is
// the user's, so it is left as it is.
func TestVoiceStartReadsMemoryBack(t *testing.T) {
	fresh := func(string, ...string) error { return errors.New("no session") }
	dir := t.TempDir()
	local := filepath.Join(dir, ".claude", "settings.local.json")
	// The launch is made to fail: the files are written before it.
	start := func() {
		_ = voiceStartWith(dir, "", VoiceConfig{}, &bytes.Buffer{}, fresh, noOut)
	}
	start()
	if _, err := os.Stat(local); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("settings.local.json was written: %v", err)
	}
	mine := []byte("{\"enabledPlugins\":{\"x@y\":false}}  \n\n")
	if err := os.WriteFile(local, mine, 0o600); err != nil {
		t.Fatal(err)
	}
	start()
	if got, err := os.ReadFile(local); err != nil || !bytes.Equal(got, mine) {
		t.Errorf("settings.local.json = %q, %v", got, err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Hooks map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal([]byte(`{"SessionStart":[{"hooks":[{"type":"command","command":"ondeck-head voice memory","timeout":5}]}]}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Hooks, want) {
		t.Errorf("hooks = %v, want %v", s.Hooks, want)
	}
}
