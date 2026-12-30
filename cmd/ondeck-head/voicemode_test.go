package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestVoicePermissionMode(t *testing.T) {
	launched := func(yaml string) (string, error) {
		writeVoiceConfig(t, yaml)
		state, _ := voiceStateDir()
		mode := ""
		err := voiceStart(state, &bytes.Buffer{}, func(name string, args ...string) error {
			if args[0] == "has-session" {
				return errors.New("no session")
			}
			if name == "env" {
				mode = args[0]
			}
			return nil
		}, noOut)
		return mode, err
	}
	for yaml, want := range map[string]string{
		"": "default", "voice:\n  account: work\n": "default", "voice:\n  permission_mode:\n": "default",
		"voice:\n  permission_mode: auto\n": "auto", "voice:\n  permission_mode: acceptEdits\n": "acceptEdits",
		"voice:\n  permission_mode: plan\n": "plan",
	} {
		if mode, err := launched(yaml); err != nil || mode != "ONDECK_PERMISSION_MODE="+want {
			t.Errorf("%q: %q %v, want %s", yaml, mode, err, want)
		}
	}
	for _, bad := range []string{"bypassPermissions", "Auto", `""`} {
		mode, err := launched("voice:\n  permission_mode: " + bad + "\n")
		if mode != "" || err == nil || !strings.Contains(err.Error(), "voice.permission_mode") {
			t.Errorf("%s: launched %q, err %v", bad, mode, err)
		}
	}
}
