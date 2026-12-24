package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// cwdClaude answers get_usage and records the directory it ran in and its
// PWD.
func cwdClaude(t *testing.T, out string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-claude")
	script := "#!/bin/sh\nprintf '%s\\n%s\\n' \"$(pwd -P)\" \"$PWD\" > '" + out + "'\n" +
		"cat <<'EOF'\n" + `{"type":"control_response","response":{"subtype":"success","request_id":"usage-1","response":{"rate_limits_available":true,"limits":[]}}}` + "\nEOF\ncat >/dev/null\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// withProbeDir points the probe at dir for one test.
func withProbeDir(t *testing.T, dir string) {
	t.Helper()
	prev := usageProbeDirFn
	usageProbeDirFn = func() string { return dir }
	t.Cleanup(func() { usageProbeDirFn = prev })
}

// The probe is a real `claude -p`: started in a project, it would load that
// project's settings, hooks and all, before anyone trusted it. It runs in an
// empty private directory of ondeck's instead, with PWD to match.
func TestUsageProbeRunsInItsOwnEmptyDirectory(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	probe := filepath.Join(base, "state", "probe")
	withProbeDir(t, probe)
	project := filepath.Join(base, "project")
	mkdirs(t, project)
	t.Chdir(project)
	t.Setenv("PWD", project)
	out := filepath.Join(base, "cwd")

	if _, err := fetchPlanUsage(context.Background(), cwdClaude(t, out), "", time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if want := probe + "\n" + probe + "\n"; string(got) != want {
		t.Errorf("probe ran in %q, want %q", got, want)
	}
	if st, err := os.Lstat(probe); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
		t.Errorf("probe dir %v (%v), want a 0700 directory", st, err)
	}
}

func TestUsageProbeRefusesADirectoryItCannotTrust(t *testing.T) {
	for name, spoil := range map[string]func(probe, base string){
		"symlink": func(probe, base string) {
			other := filepath.Join(base, "elsewhere")
			mkdirs(t, other)
			os.Symlink(other, probe)
		},
		"open to others": func(probe, base string) {
			mkdirs(t, probe)
			os.Chmod(probe, 0o777)
		},
		"a file": func(probe, base string) {
			os.WriteFile(probe, nil, 0o600)
		},
	} {
		base, _ := filepath.EvalSymlinks(t.TempDir())
		probe := filepath.Join(base, "probe")
		withProbeDir(t, probe)
		spoil(probe, base)
		out := filepath.Join(base, "cwd")
		_, err := fetchPlanUsage(context.Background(), cwdClaude(t, out), "", time.Now())
		if err == nil || !strings.Contains(err.Error(), "probe") {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
		if _, statErr := os.Stat(out); statErr == nil {
			t.Errorf("%s: claude ran anyway", name)
		}
	}
}

// The probe directory is ondeck's own, so whatever is left in it (by an
// earlier claude, or by anyone) is cleared before a run rather than locking
// the meters out for good. Clearing never follows a link out of it.
func TestUsageProbeEmptiesItsDirectoryFirst(t *testing.T) {
	base, _ := filepath.EvalSymlinks(t.TempDir())
	probe := filepath.Join(base, "probe")
	withProbeDir(t, probe)
	mkdirs(t, filepath.Join(probe, ".claude", "deep"))
	os.Chmod(probe, 0o700)
	os.WriteFile(filepath.Join(probe, ".mcp.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(probe, ".claude", "settings.json"), []byte("{}"), 0o600)
	// Links to things outside, at the top and further down: the links go,
	// what they point at stays.
	outside := filepath.Join(base, "outside")
	mkdirs(t, outside)
	keep := filepath.Join(outside, "keep")
	os.WriteFile(keep, []byte("x"), 0o600)
	os.Symlink(outside, filepath.Join(probe, "link-dir"))
	os.Symlink(keep, filepath.Join(probe, "link-file"))
	os.Symlink(outside, filepath.Join(probe, ".claude", "deep", "link"))
	// A directory claude cannot write into still goes.
	locked := filepath.Join(probe, "locked")
	mkdirs(t, locked)
	os.WriteFile(filepath.Join(locked, "f"), nil, 0o600)
	os.Chmod(locked, 0o500)
	t.Cleanup(func() { os.Chmod(locked, 0o700) })

	out := filepath.Join(base, "cwd")
	if _, err := fetchPlanUsage(context.Background(), cwdClaude(t, out), "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal("claude did not run")
	}
	if ents, _ := os.ReadDir(probe); len(ents) != 0 {
		t.Errorf("probe dir still holds %v", ents)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("emptying followed a link out of the probe dir: %v", err)
	}
}

// Every hook the user has installed, plugins' included, would otherwise run on
// each poll: a session start and end that no one opened, every fifteen
// minutes per account. The setting goes on the command line because it wins
// there over every settings file but a managed one, and leaves the config
// directory, and so the login, alone.
func TestUsageProbeDisablesHooks(t *testing.T) {
	withProbeDir(t, filepath.Join(t.TempDir(), "probe"))
	out := filepath.Join(t.TempDir(), "args")
	bin := filepath.Join(t.TempDir(), "fake-claude")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + out + "'\n" +
		"cat <<'EOF'\n" + `{"type":"control_response","response":{"subtype":"success","request_id":"usage-1","response":{"rate_limits_available":true,"limits":[]}}}` + "\nEOF\ncat >/dev/null\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, configDir := range []string{"", "/accounts/bespoke"} {
		if _, err := fetchPlanUsage(context.Background(), bin, configDir, time.Now()); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(out)
		args := strings.Split(strings.TrimSpace(string(b)), "\n")
		i := slices.Index(args, "--settings")
		if i < 0 || i+1 >= len(args) {
			t.Fatalf("config dir %q: args %q carry no --settings", configDir, args)
		}
		var settings struct {
			DisableAllHooks bool `json:"disableAllHooks"`
		}
		if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil || !settings.DisableAllHooks {
			t.Errorf("config dir %q: --settings %q (%v), want disableAllHooks true", configDir, args[i+1], err)
		}
		// --bare skips hooks too, but never reads the OAuth login.
		if slices.Contains(args, "--bare") {
			t.Errorf("config dir %q: --bare loses the login", configDir)
		}
	}
}
