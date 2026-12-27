package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	ownerWork = "11111111-1111-4111-8111-111111111111"
	ownerHome = "22222222-2222-4222-8222-222222222222"
)

func ownerJSON(id string) string {
	return `{"type":"session-owner","accountUuid":"` + id + `","organizationUuid":"33333333-3333-4333-8333-333333333333","via":"login","sessionId":"abc"}` + "\n"
}

func writeFileT(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTranscriptOwner(t *testing.T) {
	// filler is n bytes of whole lines that are not owner lines.
	filler := func(n int) string {
		line := `{"type":"user","message":{"content":"` + strings.Repeat("x", 1000) + `"}}` + "\n"
		s := strings.Repeat(line, n/len(line))
		if rest := n - len(s); rest > 0 {
			s += strings.Repeat(" ", rest-1) + "\n"
		}
		return s
	}
	long := `{"type":"assistant","text":"` + strings.Repeat("y", 3<<20) + `"}` + "\n"
	quoted := `{"type":"user","message":{"content":"{\"type\":\"session-owner\",\"accountUuid\":\"` + ownerHome + `\"}"}}` + "\n"
	nested := `{"type":"user","toolUseResult":{"type":"session-owner","accountUuid":"` + ownerHome + `"}}` + "\n"

	cases := map[string]struct{ body, want string }{
		"last of two wins":   {ownerJSON(ownerHome) + ownerJSON(ownerWork) + filler(100), ownerWork},
		"only line":          {ownerJSON(ownerWork), ownerWork},
		"far from the end":   {ownerJSON(ownerWork) + filler(9<<20), ownerWork},
		"huge lines after":   {filler(100) + ownerJSON(ownerWork) + long + long, ownerWork},
		"quoted text":        {ownerJSON(ownerWork) + quoted + nested, ownerWork},
		"no owner":           {filler(2<<20) + quoted, ""},
		"empty":              {"", ""},
		"unfinished ignored": {ownerJSON(ownerWork) + strings.TrimSuffix(ownerJSON(ownerHome), "\n"), ownerWork},
		"no uuid is unknown": {ownerJSON(ownerWork) + `{"type":"session-owner"}` + "\n", ""},
		"unfinished only":    {strings.TrimSuffix(ownerJSON(ownerHome), "\n"), ""},
	}
	// The owner line straddles the edge between the last 1 MB block and the
	// one before it, at several offsets.
	for name, after := range map[string]int{"edge at start": 1<<20 - 1, "edge inside": 1<<20 - 40, "edge at newline": 1<<20 - len(ownerJSON(ownerWork))} {
		cases[name] = struct{ body, want string }{filler(5000) + ownerJSON(ownerWork) + filler(after), ownerWork}
	}
	for name, c := range cases {
		path := filepath.Join(t.TempDir(), "s.jsonl")
		writeFileT(t, path, c.body)
		if got := transcriptOwner(path); got != c.want {
			t.Errorf("%s: owner = %q, want %q", name, got, c.want)
		}
	}
	if got := transcriptOwner(filepath.Join(t.TempDir(), "missing.jsonl")); got != "" {
		t.Errorf("missing file: owner = %q", got)
	}
}

func TestParseAuthStatus(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		in   string
		want accountAuth
		ok   bool
	}{
		{`{"loggedIn":false}`, accountAuth{SignedOut: true}, true},
		{`{"loggedIn":true,"loginExpiresAt":"2026-12-25T07:02:42.244Z"}`, accountAuth{Expired: true}, true},
		{`{"loggedIn":true,"loginExpiresAt":"2027-01-24T07:02:42.244Z"}`, accountAuth{}, true},
		{`{"loggedIn":true}`, accountAuth{}, true},
		{`{"loggedIn":true,"loginExpiresAt":"soon"}`, accountAuth{}, true},
		{`{"loggedIn":true,"loginExpiresAt":17}`, accountAuth{}, true},
		{`{}`, accountAuth{}, false},
		{`Not logged in`, accountAuth{}, false},
		{``, accountAuth{}, false},
	}
	for _, c := range cases {
		got, ok := parseAuthStatus([]byte(c.in), now)
		if got != c.want || ok != c.ok {
			t.Errorf("parseAuthStatus(%q) = %+v, %v; want %+v, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// The real accountAuthFn, against a fake claude.
func TestAccountAuthRunsClaude(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.Mkdir(probe, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/inherited")
	t.Setenv("TMUX_PANE", "%1")

	bin := filepath.Join(t.TempDir(), "claude")
	// Signed out only when the call looks as it should; a signed-out claude
	// exits non-zero.
	writeFileT(t, bin, `#!/bin/sh
[ "$*" = "auth status" ] && [ "$CLAUDE_CONFIG_DIR" = "$WANT_DIR" ] && [ -z "$TMUX_PANE" ] && echo '{"loggedIn":false}'
exit 1
`)
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", "/acct/work"} {
		t.Setenv("WANT_DIR", dir)
		got, ok := accountAuthFn(context.Background(), bin, dir, probe)
		if !ok || !got.SignedOut {
			t.Errorf("dir %q: got %+v, %v", dir, got, ok)
		}
	}
	if _, ok := accountAuthFn(context.Background(), filepath.Join(probe, "nope"), "", probe); ok {
		t.Error("missing binary: want unknown")
	}
}

func TestCheckRestoreLogins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldHome := userHomeDirFn
	userHomeDirFn = func() (string, error) { return home, nil }
	t.Cleanup(func() { userHomeDirFn = oldHome })

	dirs := map[string]string{}
	accounts := map[string]ClaudeAccount{"home": {}}
	for _, n := range []string{"work", "nologin", "nologinunknown", "nologinout", "expired", "signedout", "unknown"} {
		dirs[n] = filepath.Join(home, ".claude-"+n)
		accounts[n] = ClaudeAccount{ConfigDir: dirs[n]}
	}
	cfg := ClaudeConfig{DefaultAccount: "work", Accounts: accounts}
	login := func(path, id string) {
		writeFileT(t, path, `{"oauthAccount":{"accountUuid":"`+id+`"}}`)
	}
	login(filepath.Join(home, ".claude.json"), ownerHome)
	for _, n := range []string{"work", "expired", "signedout", "unknown"} {
		login(filepath.Join(dirs[n], ".claude.json"), ownerWork)
	}

	var probeUsed atomic.Value
	var mu sync.Mutex
	calls := map[string]int{}
	oldAuth := accountAuthFn
	accountAuthFn = func(_ context.Context, _, dir, probeDir string) (accountAuth, bool) {
		// Prepared before the first call and not emptied under it.
		if err := os.WriteFile(filepath.Join(probeDir, "ran-"+filepath.Base(dir)), nil, 0o600); err != nil {
			t.Error(err)
		}
		probeUsed.Store(probeDir)
		mu.Lock()
		defer mu.Unlock()
		calls[dir]++
		switch dir {
		case dirs["expired"]:
			return accountAuth{Expired: true}, true
		case dirs["signedout"], dirs["nologinout"]:
			return accountAuth{SignedOut: true}, true
		case dirs["unknown"], dirs["nologinunknown"]:
			return accountAuth{SignedOut: true}, false
		}
		return accountAuth{}, true
	}
	t.Cleanup(func() { accountAuthFn = oldAuth })

	launch, worktree := t.TempDir(), t.TempDir()
	// rec is a lost session whose transcript, if owner is set, lives where
	// account's folder keeps it for cwd.
	rec := func(name, account, cwd, owner string) lostSession {
		r := sessionRecord{SessionName: name, SessionID: "id-" + name, LaunchDir: launch, Account: account}
		if cwd != launch {
			r.ClaudeCwd = cwd
		}
		if owner != "" {
			path, err := transcriptPath(cfg, account, cwd, r.SessionID)
			if err != nil {
				t.Fatal(err)
			}
			writeFileT(t, path, ownerJSON(owner))
		}
		return lostSession{loadedRecord: loadedRecord{Rec: r}}
	}
	bad := rec("bad", "nologin", launch, "")
	bad.Rec.SessionID = "no good"
	gone := rec("gone", "nologin", launch, "")
	gone.Rec.LaunchDir = filepath.Join(launch, "gone")

	// Both resume from the launch dir's transcript.
	cwdGone := rec("cwdgone", "work", launch, ownerHome)
	cwdGone.Rec.ClaudeCwd = filepath.Join(launch, "gone")
	inLaunchDir := rec("inlaunchdir", "work", launch, ownerHome)
	inLaunchDir.Rec.ClaudeCwd = worktree

	sel := []lostSession{
		rec("match", "work", launch, ownerWork),
		rec("other", "work", worktree, ownerHome),
		rec("ownerless", "work", launch, ""),
		// A folder that names no login (API key, Bedrock) is unknown, not
		// signed out, and has no login for an owner to differ from.
		rec("nologin", "nologin", launch, ownerWork),
		rec("nologinunknown", "nologinunknown", launch, ownerWork),
		rec("nologinout", "nologinout", launch, ""),
		rec("expired", "expired", launch, ownerWork),
		rec("signedout", "signedout", launch, ""),
		rec("authunknown", "unknown", launch, ownerWork),
		rec("noaccount", "", launch, ownerHome),
		rec("noaccountother", "", launch, ownerWork),
		rec("nosuch", "nosuch", launch, ""),
		bad,
		gone,
		cwdGone,
		inLaunchDir,
	}
	ready, held := checkRestoreLogins(context.Background(), sel, cfg)

	var got []string
	for _, l := range ready {
		got = append(got, l.Rec.SessionName)
	}
	want := []string{"match", "ownerless", "nologin", "nologinunknown", "authunknown", "noaccount", "nosuch", "bad", "gone"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ready = %v, want %v", got, want)
	}
	got = nil
	for _, h := range held {
		got = append(got, h.lost.Rec.SessionName+" "+h.account+": "+h.why)
	}
	want = []string{
		"other work: is signed in to a different Claude login",
		"nologinout nologinout: is not signed in",
		"expired expired: needs signing in again",
		"signedout signedout: is not signed in",
		"noaccountother home: is signed in to a different Claude login",
		"cwdgone work: is signed in to a different Claude login",
		"inlaunchdir work: is signed in to a different Claude login",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("held = %q, want %q", got, want)
	}
	wantCalls := map[string]int{"": 1, dirs["work"]: 1, dirs["nologin"]: 1, dirs["nologinunknown"]: 1, dirs["nologinout"]: 1, dirs["expired"]: 1, dirs["signedout"]: 1, dirs["unknown"]: 1}
	if dir, _ := probeUsed.Load().(string); dir != "" {
		if left, _ := os.ReadDir(dir); len(left) != len(wantCalls) {
			t.Errorf("probe dir emptied between calls: %v", left)
		}
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("auth calls = %v, want %v", calls, wantCalls)
	}
}

// One account, no claude: block: the same check.
func TestCheckRestoreLoginsSingleAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldHome := userHomeDirFn
	userHomeDirFn = func() (string, error) { return home, nil }
	t.Cleanup(func() { userHomeDirFn = oldHome })
	oldAuth := accountAuthFn
	var auth accountAuth
	var known bool
	accountAuthFn = func(context.Context, string, string, string) (accountAuth, bool) { return auth, known }
	t.Cleanup(func() { accountAuthFn = oldAuth })

	sel := []lostSession{{loadedRecord: loadedRecord{Rec: sessionRecord{SessionName: "s", SessionID: "id", LaunchDir: t.TempDir()}}}}
	ready, held := checkRestoreLogins(context.Background(), sel, ClaudeConfig{})
	if len(ready) != 1 || len(held) != 0 {
		t.Errorf("no login, auth unknown: ready %v, held %+v", ready, held)
	}

	auth, known = accountAuth{SignedOut: true}, true
	ready, held = checkRestoreLogins(context.Background(), sel, ClaudeConfig{})
	if len(ready) != 0 || len(held) != 1 || held[0].account != implicitAccount || held[0].why != "is not signed in" {
		t.Errorf("signed out: ready %v, held %+v", ready, held)
	}
}
