package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	oldAcct = "11111111-1111-4111-8111-111111111111"
	oldAcc2 = "33333333-3333-4333-8333-333333333333"
	oldOrg  = "22222222-2222-4222-8222-222222222222"
	sessID  = "44444444-4444-4444-8444-444444444444"
)

var newIdent = accountIdentity{
	AccountUUID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
	OrgUUID:     "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
}

func TestRewriteAccountIDs(t *testing.T) {
	in := `{"accountUuid":"` + oldAcct + `","sessionId":"` + sessID + `"}` + "\n" +
		`{"x":{"accountUuid":"` + oldAcct + `","organizationUuid":"` + oldOrg + `"}}` + "\n"
	out, n := rewriteAccountIDs([]byte(in), newIdent)
	if n != 3 {
		t.Fatalf("replaced %d, want 3", n)
	}
	s := string(out)
	if strings.Contains(s, oldAcct) || strings.Contains(s, oldOrg) {
		t.Fatalf("old ids remain: %s", s)
	}
	if !strings.Contains(s, `"sessionId":"`+sessID+`"`) {
		t.Fatalf("sessionId touched: %s", s)
	}
	if strings.Count(s, newIdent.AccountUUID) != 2 || strings.Count(s, newIdent.OrgUUID) != 1 {
		t.Fatalf("new ids wrong: %s", s)
	}
}

func TestRewriteReplacesAnyPriorIDs(t *testing.T) {
	in := `{"accountUuid":"` + oldAcct + `"}` + "\n" + `{"accountUuid":"` + oldAcc2 + `"}` + "\n"
	out, n := rewriteAccountIDs([]byte(in), newIdent)
	if n != 2 || strings.Count(string(out), newIdent.AccountUUID) != 2 {
		t.Fatalf("n=%d out=%s", n, out)
	}
}

func writeTranscriptTree(t *testing.T) (jsonl string, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	jsonl = filepath.Join(dir, sessID+".jsonl")
	files = map[string]string{
		jsonl: `{"accountUuid":"` + oldAcct + `","organizationUuid":"` + oldOrg + `"}` + "\n",
		filepath.Join(dir, sessID, "subagents", "agent-1.jsonl"): `{"accountUuid":"` + oldAcct + `"}` + "\n",
		filepath.Join(dir, sessID, "tool-results", "x.txt"):      `{"accountUuid":"` + oldAcct + `"}` + "\n",
	}
	for p, c := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return jsonl, files
}

func TestRewriteTranscriptIncludesSubagents(t *testing.T) {
	jsonl, files := writeTranscriptTree(t)
	backup := filepath.Join(t.TempDir(), "bk")
	if _, err := rewriteTranscriptAccount(jsonl, newIdent, backup); err != nil {
		t.Fatal(err)
	}
	for p, orig := range files {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(p, ".jsonl") {
			if strings.Contains(string(got), oldAcct) || !strings.Contains(string(got), newIdent.AccountUUID) {
				t.Errorf("%s not rewritten: %s", p, got)
			}
			st, _ := os.Stat(p)
			if st.Mode().Perm() != 0o600 {
				t.Errorf("%s mode %v, want 0600", p, st.Mode().Perm())
			}
		} else if string(got) != orig {
			t.Errorf("%s changed: %s", p, got)
		}
	}
}

func TestRewriteTranscriptRestore(t *testing.T) {
	jsonl, files := writeTranscriptTree(t)
	backup := filepath.Join(t.TempDir(), "bk")
	restore, err := rewriteTranscriptAccount(jsonl, newIdent, backup)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := restore(); err != nil {
			t.Fatalf("restore #%d: %v", i+1, err)
		}
		for p, orig := range files {
			got, _ := os.ReadFile(p)
			if string(got) != orig {
				t.Errorf("restore #%d: %s = %q, want %q", i+1, p, got, orig)
			}
		}
	}
}

func TestRewriteTranscriptFailureRestores(t *testing.T) {
	jsonl, files := writeTranscriptTree(t)
	// An unwritable subagent directory makes the second rewrite fail.
	sub := filepath.Join(filepath.Dir(jsonl), sessID, "subagents")
	if err := os.Chmod(sub, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(sub, 0o700)
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes")
	}
	backup := filepath.Join(t.TempDir(), "bk")
	if _, err := rewriteTranscriptAccount(jsonl, newIdent, backup); err == nil {
		t.Fatal("want error")
	}
	os.Chmod(sub, 0o700)
	for p, orig := range files {
		if got, _ := os.ReadFile(p); string(got) != orig {
			t.Errorf("%s not restored: %q", p, got)
		}
	}
}

func TestTransferBackupDir(t *testing.T) {
	t.Setenv("HOME", "/h")
	if got, want := transferBackupDir("abc"), "/h/.claude/claudemux/transfer/abc"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestRewriteTranscriptRefusesExistingBackup(t *testing.T) {
	jsonl, files := writeTranscriptTree(t)
	backup := filepath.Join(t.TempDir(), "bk")
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backup, "manifest"), []byte("/earlier\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := rewriteTranscriptAccount(jsonl, newIdent, backup)
	want := "a previous transfer of " + sessID + " left a backup at " + backup + "; restore or remove it first"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	for p, orig := range files {
		if got, _ := os.ReadFile(p); string(got) != orig {
			t.Errorf("%s changed: %q", p, got)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(backup, "manifest")); string(got) != "/earlier\n" {
		t.Errorf("earlier backup overwritten: %q", got)
	}
}

// limitLifted is limitRecord as a transfer leaves it.
func limitLifted() string { return string(markLimitsLifted([]byte(limitRecord))) }

func TestMarkLimitsLiftedOnce(t *testing.T) {
	in := []byte(limitRecord + "\n" + `{"type":"user"}` + "\n" + limitRecord + "\n")
	once := markLimitsLifted(in)
	want := strings.ReplaceAll(string(in), `"apiError":"usage_limit_reached"`,
		`"apiError":"usage_limit_reached","ondeckTransferred":true`)
	if string(once) != want {
		t.Errorf("marked = %s, want %s", once, want)
	}
	if twice := markLimitsLifted(once); string(twice) != string(once) {
		t.Errorf("a second transfer changed it: %s", twice)
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(once), "\n"), "\n") {
		if !json.Valid([]byte(line)) {
			t.Errorf("not JSON: %s", line)
		}
	}
}

func TestMarkLimitsLiftedSkipsQuotedText(t *testing.T) {
	in := `{"type":"user","message":{"content":"grep '\"apiError\":\"usage_limit_reached\"'"}}` + "\n"
	// A real notice beside it shows the pass ran.
	out := string(markLimitsLifted([]byte(in + limitRecord)))
	if !strings.HasPrefix(out, in) || strings.Count(out, `"ondeckTransferred":true`) != 1 {
		t.Errorf("want only the record marked: %s", out)
	}
}

func TestRewriteMarksLimitsAndRestores(t *testing.T) {
	jsonl, files := writeTranscriptTree(t)
	sub := filepath.Join(filepath.Dir(jsonl), sessID, "subagents", "agent-1.jsonl")
	// No trailing newline on the subagent's: restoring must not add one.
	for p, c := range map[string]string{jsonl: files[jsonl] + limitRecord + "\n", sub: limitRecord} {
		files[p] = c
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	restore, err := rewriteTranscriptAccount(jsonl, newIdent, filepath.Join(t.TempDir(), "bk"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{jsonl, sub} {
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		ids, _ := rewriteAccountIDs([]byte(files[p]), newIdent)
		if want := string(markLimitsLifted(ids)); string(got) != want || !strings.Contains(want, `"ondeckTransferred":true`) {
			t.Errorf("%s = %s, want it marked", p, got)
		}
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	for p, orig := range files {
		if got, _ := os.ReadFile(p); string(got) != orig {
			t.Errorf("%s not restored: %q", p, got)
		}
	}
}
