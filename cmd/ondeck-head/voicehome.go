package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// checkVoiceProject reports whether the conductor may run in the project at
// dir: it must have a CLAUDE.md, and its .claude/settings.json at least the
// permissions and the memory hook ondeck gives its own folder. The project may
// have more. Nothing is written: the files are the project's.
func checkVoiceProject(dir, keyFile string) error {
	if !isDir(dir) {
		return fmt.Errorf("voice.dir %s is not a folder", dir)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md")); err != nil {
		return fmt.Errorf("voice.dir needs a CLAUDE.md: %w", err)
	} else if strings.TrimSpace(string(b)) == "" {
		return errors.New("voice.dir needs a CLAUDE.md; " + dir + "'s is empty")
	}
	path := filepath.Join(dir, ".claude", "settings.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("voice.dir needs its own settings: %w", err)
	}
	type settings struct {
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
		Hooks       struct {
			SessionStart []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			}
		} `json:"hooks"`
	}
	var have, want settings
	if err := json.Unmarshal(raw, &have); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	ours, err := json.Marshal(voiceSettings(keyFile))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(ours, &want); err != nil {
		return err
	}
	var missing []string
	for _, r := range want.Permissions.Allow {
		if !slices.Contains(have.Permissions.Allow, r) {
			missing = append(missing, "allow "+r)
		}
	}
	for _, r := range want.Permissions.Deny {
		if !slices.Contains(have.Permissions.Deny, r) {
			missing = append(missing, "deny "+r)
		}
	}
	hook := want.Hooks.SessionStart[0].Hooks[0].Command
	found := false
	for _, g := range have.Hooks.SessionStart {
		for _, h := range g.Hooks {
			found = found || g.Matcher == "" && h.Command == hook
		}
	}
	if !found {
		missing = append(missing, "a SessionStart hook with no matcher that runs `"+hook+"`")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s lacks: %s", path, strings.Join(missing, "; "))
	}
	return nil
}

// isVoiceConductorRecord reports whether a session record is the conductor's:
// anything in ondeck's own folder for it, and the session named voice in the
// configured project, where other sessions may work on the project itself.
func isVoiceConductorRecord(name, dir string) bool {
	dir = filepath.Clean(dir)
	if own, err := voiceStateDir(); err == nil && dir == own {
		return true
	}
	if name != voiceSessionName {
		return false
	}
	cfg, err := loadConfig()
	return err == nil && cfg.Voice.Dir != "" && dir == cfg.Voice.Dir
}
