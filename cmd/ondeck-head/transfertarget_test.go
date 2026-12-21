package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func transferCC() ClaudeConfig {
	return ClaudeConfig{DefaultAccount: "a", Accounts: map[string]ClaudeAccount{
		"a": {}, "bespoke": {ConfigDir: "~/.claude-b", Label: "b"}, "c": {ConfigDir: "~/.claude-c"},
	}}
}

func meters(m map[string]acctMeter) func(string) acctMeter {
	return func(n string) acctMeter { return m[n] }
}

func TestPickTransferTargetPrefersFree(t *testing.T) {
	got, err := pickTransferTarget(transferCC(), "a", "", meters(map[string]acctMeter{
		"a": {State: acctMaxed}, "bespoke": {State: acctFree, Pressure: 40}, "c": {State: acctUnknown},
	}))
	if err != nil || got != "bespoke" {
		t.Fatalf("got %q, %v; want bespoke", got, err)
	}
	// lowest pressure wins among free accounts
	got, _ = pickTransferTarget(transferCC(), "a", "", meters(map[string]acctMeter{
		"bespoke": {State: acctFree, Pressure: 40}, "c": {State: acctFree, Pressure: 10},
	}))
	if got != "c" {
		t.Fatalf("got %q; want c (lower pressure)", got)
	}
}

func TestPickTransferTargetFallsBackToUnknown(t *testing.T) {
	got, err := pickTransferTarget(transferCC(), "a", "", meters(map[string]acctMeter{
		"bespoke": {State: acctMaxed}, "c": {State: acctUnknown},
	}))
	if err != nil || got != "c" {
		t.Fatalf("got %q, %v; want c", got, err)
	}
}

func TestPickTransferTargetRefusesAllMaxed(t *testing.T) {
	_, err := pickTransferTarget(transferCC(), "a", "", meters(map[string]acctMeter{
		"bespoke": {State: acctMaxed}, "c": {State: acctMaxed},
	}))
	if err == nil || !strings.Contains(err.Error(), "bespoke") || !strings.Contains(err.Error(), "c") ||
		!strings.Contains(err.Error(), "pass -a to force") {
		t.Fatalf("err = %v; want refusal naming both accounts", err)
	}
}

func TestPickTransferTargetFlag(t *testing.T) {
	maxed := meters(map[string]acctMeter{"bespoke": {State: acctMaxed}})
	if got, err := pickTransferTarget(transferCC(), "a", "b", maxed); err != nil || got != "bespoke" {
		t.Fatalf("label b: got %q, %v; want bespoke even when maxed", got, err)
	}
	if _, err := pickTransferTarget(transferCC(), "a", "a", maxed); err == nil || !strings.Contains(err.Error(), "already runs on a") {
		t.Fatalf("flag == source: err = %v", err)
	}
	if _, err := pickTransferTarget(transferCC(), "a", "nope", maxed); err == nil || !strings.Contains(err.Error(), `unknown account "nope"`) {
		t.Fatalf("unknown flag: err = %v", err)
	}
	single := ClaudeConfig{DefaultAccount: "a", Accounts: map[string]ClaudeAccount{"a": {}}}
	if _, err := pickTransferTarget(single, "a", "", maxed); err == nil || !strings.Contains(err.Error(), "only one Claude account") {
		t.Fatalf("single account: err = %v", err)
	}
}

func TestReadAccountIdentity(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude-b")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := userHomeDirFn
	userHomeDirFn = func() (string, error) { return home, nil }
	t.Cleanup(func() { userHomeDirFn = old })
	cc := ClaudeConfig{DefaultAccount: "a", Accounts: map[string]ClaudeAccount{
		"a": {}, "bespoke": {ConfigDir: dir}, "c": {ConfigDir: filepath.Join(home, ".claude-c")},
	}}
	write := func(p, body string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, ".claude.json"), `{"oauthAccount":{"accountUuid":"acc-b","organizationUuid":"org-b"}}`)
	write(filepath.Join(home, ".claude.json"), `{"oauthAccount":{"accountUuid":"acc-h","organizationUuid":"org-h"}}`)

	if id, err := readAccountIdentity(cc, "bespoke"); err != nil || id != (accountIdentity{"acc-b", "org-b"}) {
		t.Fatalf("named: %+v, %v", id, err)
	}
	if id, err := readAccountIdentity(cc, "a"); err != nil || id != (accountIdentity{"acc-h", "org-h"}) {
		t.Fatalf("home: %+v, %v", id, err)
	}
	if _, err := readAccountIdentity(cc, "c"); err == nil || !strings.Contains(err.Error(), "account c is not logged in") {
		t.Fatalf("missing file: err = %v", err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude-c"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, ".claude-c", ".claude.json"), `{"oauthAccount":{"accountUuid":"x"}}`)
	if _, err := readAccountIdentity(cc, "c"); err == nil || !strings.Contains(err.Error(), "account c is not logged in") {
		t.Fatalf("missing org uuid: err = %v", err)
	}
	write(filepath.Join(home, ".claude-c", ".claude.json"), `{}`)
	if _, err := readAccountIdentity(cc, "c"); err == nil || !strings.Contains(err.Error(), "account c is not logged in") {
		t.Fatalf("missing oauthAccount: err = %v", err)
	}
}
