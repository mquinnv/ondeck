package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	voiceSessionName = "voice"
	voiceClaudeMD    = "You are the ondeck voice conductor. Use the ondeck-voice skill now, and keep using it for the whole session.\n"
)

// voiceStateDir is $XDG_STATE_HOME/ondeck/voice, or ~/.local/state/ondeck/voice.
func voiceStateDir() (string, error) {
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(root, "ondeck", "voice"), nil
}

// voiceSettings is the conductor's permission set. The guarantee is the
// allow-list under default mode, which voice.permission_mode can change: it may run only the voice client and use
// the voice skill without asking, and anything else stops on screen. The deny
// list is defence in depth: no network, no environment dump, no tmux or
// scripting runtime to reach a pane another way, no reading the summary API
// key. A relative key file is denied by its absolute path, since a Read rule
// is matched against one. The SessionStart hook reads the conductor's memory
// back; with no matcher it runs on startup, resume, clear and compaction.
// What the user adds for this folder goes in settings.local.json, which
// voice start never touches.
func voiceSettings(keyFile string) map[string]any {
	deny := []string{"Bash(curl:*)", "Bash(wget:*)", "Bash(env:*)", "Bash(printenv:*)",
		"Bash(tmux:*)", "Bash(python:*)", "Bash(python3:*)", "Bash(node:*)", "Bash(nc:*)", "Bash(cat:*)"}
	if keyFile != "" {
		if abs, err := filepath.Abs(keyFile); err == nil {
			keyFile = abs
		}
		// "//" anchors a Read rule at the filesystem root.
		deny = append(deny, "Read(/"+keyFile+")")
	}
	return map[string]any{
		"permissions": map[string]any{
			"allow": []string{"Bash(ondeck-head voice:*)", "Skill(ondeck-voice)"},
			"deny":  deny,
		},
		"hooks": map[string]any{"SessionStart": []any{map[string]any{"hooks": []any{
			map[string]any{"type": "command", "command": "ondeck-head voice memory", "timeout": 5},
		}}}},
	}
}

// voiceStart is `ondeck-head voice start` with the configured key file, its
// report going to stdout; run executes one external command. A config that does not load is an
// error: starting in stateDir instead would leave voice.dir's rules behind.
func voiceStart(stateDir string, stdout io.Writer, run func(name string, args ...string) error, out func(name string, args ...string) (string, error)) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	keyFile := cfg.Summary.APIKeyFile // already tilde-expanded by loadConfig
	if cfg.Voice.Dir != "" {
		if err := checkVoiceProject(cfg.Voice.Dir, keyFile); err != nil {
			return err
		}
		return launchVoice(cfg.Voice.Dir, cfg.Voice, stdout, run, out)
	}
	return voiceStartWith(stateDir, keyFile, cfg.Voice, stdout, run, out)
}

// voiceStartWith writes ondeck's own conductor folder and launches there.
func voiceStartWith(dir, keyFile string, cfg VoiceConfig, stdout io.Writer, run func(name string, args ...string) error, out func(name string, args ...string) (string, error)) error {
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte(voiceClaudeMD), 0o644); err != nil {
		return err
	}
	buf, err := json.MarshalIndent(voiceSettings(keyFile), "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), append(buf, '\n'), 0o644); err != nil {
		return err
	}
	return launchVoice(dir, cfg, stdout, run, out)
}

func launchVoice(dir string, cfg VoiceConfig, stdout io.Writer, run func(name string, args ...string) error, out func(name string, args ...string) (string, error)) error {
	// `=` makes the match exact: a session "voice-2" is not "voice".
	if run("tmux", "has-session", "-t", "="+voiceSessionName) == nil {
		mark, err := out("tmux", "show-options", "-qv", "-t", "="+voiceSessionName+":", voiceConductorOption)
		if err != nil {
			return fmt.Errorf("checking the %s session: %w", voiceSessionName, err)
		}
		if strings.TrimSpace(mark) != "1" {
			return errors.New("a session named voice already exists that isn't the conductor; rename or close it")
		}
		fmt.Fprintf(stdout, "Conductor already running in session %q. Switch to it with: tmux switch-client -t %s\n", voiceSessionName, voiceSessionName)
		return nil
	}
	// Always given, or the launcher would use its own auto. The mode is recorded
	// in the claude command on the pane, so the head's restart keeps it too.
	mode := cmp.Or(cfg.PermissionMode, voicePermissionDefault)
	args := []string{"ONDECK_PERMISSION_MODE=" + mode, launcherCommand(), "-n", "-d", "-W", "-N", voiceSessionName}
	if cfg.Account != "" {
		args = append(args, "-a", cfg.Account)
	}
	if err := run("env", append(args, dir)...); err != nil {
		return fmt.Errorf("launching the conductor session: %w", err)
	}
	if err := run("tmux", "set-option", "-t", "="+voiceSessionName+":", voiceConductorOption, "1"); err != nil {
		return fmt.Errorf("marking the conductor session: %w", err)
	}
	fmt.Fprintf(stdout, "Conductor ready in session %q. Switch to it and type /voice call.\n", voiceSessionName)
	return nil
}

// execRun runs one command to completion, its output discarded except on error.
func execRun(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, swLastLine(string(out)))
	}
	return nil
}

// execOut runs one command and returns its stdout.
func execOut(name string, args ...string) (string, error) {
	b, err := exec.Command(name, args...).Output()
	return string(b), err
}
