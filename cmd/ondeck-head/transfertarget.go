package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// userHomeDirFn locates the home directory; tests replace it.
var userHomeDirFn = os.UserHomeDir

// pickTransferTarget chooses the account a session moves to. An explicit
// flag (name or label) always wins unless it is the source. Without one the
// target is the other account with the most headroom: a free account by
// lowest pressure, else one whose state is unknown; accounts that are maxed
// are never chosen unprompted.
func pickTransferTarget(cc ClaudeConfig, source, flag string, meter func(string) acctMeter) (string, error) {
	if !cc.Multi() {
		return "", fmt.Errorf("only one Claude account is configured")
	}
	if flag != "" {
		name, ok := cc.Lookup(flag)
		if !ok {
			return "", fmt.Errorf("unknown account %q", flag)
		}
		if name == source {
			return "", fmt.Errorf("session already runs on %s", name)
		}
		return name, nil
	}
	var free, unknown, limited []string
	var freeM, unknownM acctMeter
	for _, n := range cc.Names() { // sorted, so ties keep the first name
		if n == source {
			continue
		}
		m := meter(n)
		switch m.State {
		case acctFree:
			if len(free) == 0 || m.Pressure < freeM.Pressure {
				free, freeM = []string{n}, m
			}
		case acctUnknown:
			if len(unknown) == 0 || m.Pressure < unknownM.Pressure {
				unknown, unknownM = []string{n}, m
			}
		default:
			limited = append(limited, n)
		}
	}
	switch {
	case len(free) > 0:
		return free[0], nil
	case len(unknown) > 0:
		return unknown[0], nil
	}
	return "", fmt.Errorf("no other account has headroom (limited: %s); pass -a to force", strings.Join(limited, ", "))
}

// readAccountIdentity reads the ids Claude Code stamps into transcripts from
// the account's .claude.json: <config_dir>/.claude.json, or ~/.claude.json
// for the account with no config dir.
func readAccountIdentity(cc ClaudeConfig, name string) (accountIdentity, error) {
	dir, err := cc.ConfigDir(name)
	if err != nil {
		return accountIdentity{}, err
	}
	path := filepath.Join(dir, ".claude.json")
	if dir == "" {
		home, err := userHomeDirFn()
		if err != nil {
			return accountIdentity{}, err
		}
		path = filepath.Join(home, ".claude.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return accountIdentity{}, fmt.Errorf("account %s is not logged in: %w", name, err)
	}
	var f struct {
		OAuthAccount struct {
			AccountUUID      string `json:"accountUuid"`
			OrganizationUUID string `json:"organizationUuid"`
		} `json:"oauthAccount"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return accountIdentity{}, fmt.Errorf("read %s: %w", path, err)
	}
	id := accountIdentity{AccountUUID: f.OAuthAccount.AccountUUID, OrgUUID: f.OAuthAccount.OrganizationUUID}
	if id.AccountUUID == "" || id.OrgUUID == "" {
		return accountIdentity{}, fmt.Errorf("account %s is not logged in", name)
	}
	return id, nil
}
