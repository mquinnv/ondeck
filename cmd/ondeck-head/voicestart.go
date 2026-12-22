package main

import (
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

// voiceSettings is the conductor's locked-down permission set: it may run
// only the voice client and use the voice skill, and may not reach the
// network, dump the environment, or read the summary API key.
func voiceSettings(keyFile string) map[string]any {
	deny := []string{"Bash(curl:*)", "Bash(wget:*)", "Bash(env)", "Bash(printenv:*)"}
	if keyFile != "" {
		deny = append(deny, "Read(/"+keyFile+")")
	}
	return map[string]any{"permissions": map[string]any{
		"allow": []string{"Bash(ondeck-head voice:*)", "Skill(ondeck-voice)"},
		"deny":  deny,
	}}
}

// voiceStart is `ondeck-head voice start` with the configured key file and
// stdout; run executes one external command.
func voiceStart(dir string, run func(name string, args ...string) error, out func(name string, args ...string) (string, error)) error {
	keyFile := ""
	if cfg, err := loadConfig(); err == nil {
		keyFile = cfg.Summary.APIKeyFile // already tilde-expanded by loadConfig
	}
	return voiceStartWith(dir, keyFile, os.Stdout, run, out)
}

func voiceStartWith(dir, keyFile string, stdout io.Writer, run func(name string, args ...string) error, out func(name string, args ...string) (string, error)) error {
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
	if err := run(launcherCommand(), "-n", "-d", "-W", "-N", voiceSessionName, dir); err != nil {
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
