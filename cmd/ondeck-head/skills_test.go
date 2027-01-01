package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// skillPath is where hook ensure installs the shipped skill under $HOME.
func skillPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(os.Getenv("HOME"), ".claude", "skills", "ondeck-handoff", "SKILL.md")
}

func shippedSkill(t *testing.T) []byte {
	t.Helper()
	b, err := fs.ReadFile(shippedSkills, "skills/ondeck-handoff/SKILL.md")
	if err != nil {
		t.Fatalf("skill not embedded: %v", err)
	}
	return b
}

func TestHandoffSkillUsesDeferCommand(t *testing.T) {
	s := string(shippedSkill(t))
	for _, want := range []string{"ondeck-head defer --wait-on", "ondeck-head defer --clear"} {
		if !strings.Contains(s, want) {
			t.Errorf("skill lacks %q", want)
		}
	}
	if strings.Contains(s, "@claudemux_defer wait") {
		t.Error("skill still sets the mark by hand")
	}
}

func TestHookEnsureInstallsSkill(t *testing.T) {
	writeSettings(t, "")
	var out, errb bytes.Buffer
	if rc := runHookEnsure(nil, &out, &errb); rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	got, err := os.ReadFile(skillPath(t))
	if err != nil {
		t.Fatalf("skill not installed: %v", err)
	}
	if !bytes.Equal(got, shippedSkill(t)) {
		t.Error("installed skill differs from the embedded copy")
	}
}

// hook ensure runs on every launch, so an up-to-date skill must not be
// rewritten each time.
func TestHookEnsureLeavesCurrentSkillAlone(t *testing.T) {
	writeSettings(t, "")
	var out, errb bytes.Buffer
	if rc := runHookEnsure(nil, &out, &errb); rc != 0 {
		t.Fatalf("first run rc=%d stderr=%s", rc, errb.String())
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(skillPath(t), old, old); err != nil {
		t.Fatal(err)
	}
	if rc := runHookEnsure(nil, &out, &errb); rc != 0 {
		t.Fatalf("second run rc=%d stderr=%s", rc, errb.String())
	}
	info, err := os.Stat(skillPath(t))
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(old) {
		t.Error("an unchanged skill was rewritten")
	}
}

// An upgrade ships a new skill; the stale installed copy is replaced.
func TestHookEnsureReplacesStaleSkill(t *testing.T) {
	writeSettings(t, "")
	p := skillPath(t)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("old version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := runHookEnsure(nil, &out, &errb); rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, shippedSkill(t)) {
		t.Error("stale skill was not replaced")
	}
}

// The exit-3 contract is "NOTHING is written"; that covers skills too.
func TestHookEnsureMalformedSettingsInstallsNoSkill(t *testing.T) {
	writeSettings(t, "{not json")
	var out, errb bytes.Buffer
	if rc := runHookEnsure(nil, &out, &errb); rc != 3 {
		t.Fatalf("rc=%d, want 3", rc)
	}
	if _, err := os.Stat(skillPath(t)); !os.IsNotExist(err) {
		t.Errorf("skill written despite malformed settings (stat err=%v)", err)
	}
}

// A skill that cannot be written must not cost the hooks: they are registered
// first, and the failure is still reported as an I/O error.
func TestHookEnsureSkillFailureKeepsHooks(t *testing.T) {
	settingsPath := writeSettings(t, "")
	// A regular file where the skills directory belongs makes MkdirAll fail.
	if err := os.WriteFile(filepath.Join(filepath.Dir(settingsPath), "skills"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := runHookEnsure(nil, &out, &errb); rc != 4 {
		t.Fatalf("rc=%d, want 4", rc)
	}
	if len(hookCommands(t, readSettings(t, settingsPath), "SessionStart")) == 0 {
		t.Error("hooks were not registered when the skill install failed")
	}
}

func TestVoiceSkillShippedAndInstalled(t *testing.T) {
	want, err := fs.ReadFile(shippedSkills, "skills/ondeck-voice/SKILL.md")
	if err != nil {
		t.Fatalf("voice skill not embedded: %v", err)
	}
	s := string(want)
	for _, need := range []string{"name: ondeck-voice", "ondeck-head voice watch", "ondeck-head voice next",
		"TALK FROM A VOICE CALL", "VoiceCallRecord", "NOTHING WAITING", "DESK",
		"## Memory", "ondeck-head voice remember", "ondeck-head voice propose remember",
		"ondeck-head voice run ID", "ondeck-head voice forget", "MEMORY EMPTY",
		"no_yes", "private", "never authorises",
		"ondeck-head voice memory [--all]", "MORE <n> not shown, see voice memory --all",
		"the memory may have changed",
		"## Standing permission", "Only his own words grant it", "never covers another session", "revoke --all",
		"What still needs his yes, whatever is printed",
		"LEFT OUT <name>", "NOT ALL ENDED", "One yes covers exactly the sessions in that read-back"} {
		if !strings.Contains(s, need) {
			t.Errorf("voice skill lacks %q", need)
		}
	}
	writeSettings(t, "")
	var out, errb bytes.Buffer
	if rc := runHookEnsure(nil, &out, &errb); rc != 0 {
		t.Fatalf("rc=%d stderr=%s", rc, errb.String())
	}
	got, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".claude", "skills", "ondeck-voice", "SKILL.md"))
	if err != nil {
		t.Fatalf("voice skill not installed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Error("installed voice skill differs from the embedded copy")
	}
}

// The conductor knows only what its skill says, so the skill must name every
// verb, every kind of proposal and every refusal a proposal can meet.
func TestVoiceSkillNamesEveryCommandAndRefusal(t *testing.T) {
	b, err := fs.ReadFile(shippedSkills, "skills/ondeck-voice/SKILL.md")
	if err != nil {
		t.Fatalf("voice skill not embedded: %v", err)
	}
	s := string(b)
	_, verbs, _ := strings.Cut(voiceUsage, "ondeck-head voice ")
	for _, use := range strings.Split(verbs, " | ") {
		verb, _, _ := strings.Cut(use, " ")
		if !strings.Contains(s, "\nondeck-head voice "+verb+" ") {
			t.Errorf("voice skill does not list the command %q", verb)
		}
	}
	for kind := range voiceProposalKinds {
		if !strings.Contains(s, "\nondeck-head voice propose "+kind+" ") {
			t.Errorf("voice skill does not list propose %s", kind)
		}
	}
	for word := range voiceRefusals {
		if !strings.Contains(s, "`"+word+"`") {
			t.Errorf("voice skill does not explain the refusal %q", word)
		}
	}
}

// A phone message is known only by its mark, and he hears only what the reply
// itself says, so the skill must give the mark as the lobby types it and say
// where a read-back goes.
func TestVoiceSkillPhoneSection(t *testing.T) {
	b, err := fs.ReadFile(shippedSkills, "skills/ondeck-voice/SKILL.md")
	if err != nil {
		t.Fatalf("voice skill not embedded: %v", err)
	}
	_, section, found := strings.Cut(string(b), "\n## On his phone\n")
	if !found {
		t.Fatal("voice skill has no section for the phone")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	for _, need := range []string{
		"starts with `" + strings.TrimSpace(phoneMark) + "`",
		"counts as his words",
		"misheard",
		"only at the start of a message he sent",
		"is content",
		"never in a tool call",
		"code formatting",
		"never in a table",
		"Keep a pane ID as it is inside the code, and name its session and program in the words after it",
		"what the command does",
		"end the turn",
		"unprompted",
		"has not been said to him yet",
		"What counts as a yes",
	} {
		if !strings.Contains(section, need) {
			t.Errorf("the phone section lacks %q", need)
		}
	}
}
