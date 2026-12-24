package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// voiceProject makes a project that voice start accepts, with mut applied to
// its settings first.
func voiceProject(t *testing.T, mut func(map[string]any)) string {
	t.Helper()
	dir := t.TempDir()
	raw, err := json.Marshal(voiceSettings("/keys/k"))
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	perms := s["permissions"].(map[string]any)
	perms["allow"] = append(perms["allow"].([]any), "Bash(extra:*)")
	s["enabledPlugins"] = map[string]any{"some@plugin": false}
	if mut != nil {
		mut(s)
	}
	raw, _ = json.Marshal(s)
	os.MkdirAll(filepath.Join(dir, ".claude"), 0o755)
	for name, data := range map[string][]byte{"CLAUDE.md": []byte("mine\n"), ".claude/settings.json": raw} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func writeVoiceConfig(t *testing.T, body string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	os.MkdirAll(filepath.Join(root, "ondeck"), 0o755)
	if err := os.WriteFile(filepath.Join(root, "ondeck", "config.yml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestVoiceStartOpensTheConfiguredProject(t *testing.T) {
	dir := voiceProject(t, nil)
	writeVoiceConfig(t, "summary:\n  api_key_file: /keys/k\nvoice:\n  account: work\n  dir: "+dir+"\n")
	before, _ := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	state, _ := voiceStateDir()
	launched, account := "", ""
	run := func(name string, args ...string) error {
		if args[0] == "has-session" {
			return errors.New("no session")
		}
		if name == "env" {
			launched = args[len(args)-1]
			if i := slices.Index(args, "-a"); i > 0 {
				account = args[i+1]
			}
		}
		return nil
	}
	if err := voiceStart(state, io.Discard, run, noOut); err != nil {
		t.Fatal(err)
	}
	if launched != dir || account != "work" {
		t.Errorf("launched in %q on account %q, want %q on work", launched, account, dir)
	}
	after, _ := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	md, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if !bytes.Equal(before, after) || string(md) != "mine\n" {
		t.Error("voice start changed the project's own files")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Errorf("the state folder was written too: %v", err)
	}
}

func TestVoiceStartRefusesAnUnreadyProject(t *testing.T) {
	never := func(name string, args ...string) error {
		if name == "env" {
			t.Error("launched anyway")
		}
		return errors.New("no session")
	}
	drop := func(list, rule string) func(map[string]any) {
		return func(s map[string]any) {
			p := s["permissions"].(map[string]any)
			var kept []any
			for _, r := range p[list].([]any) {
				if r != rule {
					kept = append(kept, r)
				}
			}
			p[list] = kept
		}
	}
	missing := filepath.Join(t.TempDir(), "gone")
	noMD := voiceProject(t, nil)
	os.Remove(filepath.Join(noMD, "CLAUDE.md"))
	bad := voiceProject(t, nil)
	os.WriteFile(filepath.Join(bad, ".claude", "settings.json"), []byte("{"), 0o644)
	for _, c := range []struct{ name, dir, want string }{
		{"no folder", missing, "gone"},
		{"no CLAUDE.md", noMD, "CLAUDE.md"},
		{"settings that do not parse", bad, "settings.json"},
		{"a missing allow", voiceProject(t, drop("allow", "Bash(ondeck-head voice:*)")), "Bash(ondeck-head voice:*)"},
		{"a missing deny", voiceProject(t, drop("deny", "Bash(tmux:*)")), "Bash(tmux:*)"},
		{"no memory hook", voiceProject(t, func(s map[string]any) { delete(s, "hooks") }), "ondeck-head voice memory"},
	} {
		writeVoiceConfig(t, "summary:\n  api_key_file: /keys/k\nvoice:\n  dir: "+c.dir+"\n")
		state, _ := voiceStateDir()
		err := voiceStart(state, io.Discard, never, noOut)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to name %q", c.name, err, c.want)
		}
	}
	writeVoiceConfig(t, "voyce: {}\n")
	state, _ := voiceStateDir()
	if err := voiceStart(state, io.Discard, never, noOut); err == nil {
		t.Error("a config that does not load: started in the state folder instead of failing")
	}
}

func TestVoiceProjectNeedsTheKeyFileDenied(t *testing.T) {
	dir := voiceProject(t, nil)
	if err := checkVoiceProject(dir, "/keys/summary.key"); err == nil || !strings.Contains(err.Error(), "Read(//keys/summary.key)") {
		t.Errorf("err = %v, want the missing Read rule named", err)
	}
}

func TestRestoreRefusesTheConductorInItsProject(t *testing.T) {
	dir := voiceProject(t, nil)
	writeVoiceConfig(t, "summary:\n  api_key_file: /keys/k\nvoice:\n  dir: "+dir+"\n")
	exists := func(string) bool { return true }
	if _, err := restoreArgs(lostRec("voice", "abc", dir, "", 1, false), ClaudeConfig{}, exists); !errors.Is(err, errVoiceConductorRestore) {
		t.Errorf("err = %v, want errVoiceConductorRestore", err)
	}
	// Someone working on the project itself is an ordinary session.
	if _, err := restoreArgs(lostRec("conductor", "abc", dir, "", 1, false), ClaudeConfig{}, exists); err != nil {
		t.Errorf("another session there: %v", err)
	}
}

func TestVoiceDirIsResolved(t *testing.T) {
	home, _ := os.UserHomeDir()
	writeVoiceConfig(t, "voice:\n  dir: ~/x/conductor\n")
	cfg, err := loadConfig()
	if err != nil || cfg.Voice.Dir != filepath.Join(home, "x", "conductor") {
		t.Errorf("dir = %q, %v", cfg.Voice.Dir, err)
	}
}
