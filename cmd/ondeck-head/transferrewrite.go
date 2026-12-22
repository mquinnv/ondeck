package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// accountIdentity is the pair of ids Claude Code stamps into every
// transcript record, taken from the account's .claude.json oauthAccount.
type accountIdentity struct {
	AccountUUID, OrgUUID string
}

var (
	accountUUIDRe = regexp.MustCompile(`"accountUuid":"[0-9a-fA-F-]{36}"`)
	orgUUIDRe     = regexp.MustCompile(`"organizationUuid":"[0-9a-fA-F-]{36}"`)
)

// rewriteAccountIDs replaces the value of every accountUuid and
// organizationUuid with to's, whatever it was, and returns the number of
// values replaced.
func rewriteAccountIDs(data []byte, to accountIdentity) ([]byte, int) {
	n := 0
	data = accountUUIDRe.ReplaceAllFunc(data, func([]byte) []byte {
		n++
		return []byte(`"accountUuid":"` + to.AccountUUID + `"`)
	})
	data = orgUUIDRe.ReplaceAllFunc(data, func([]byte) []byte {
		n++
		return []byte(`"organizationUuid":"` + to.OrgUUID + `"`)
	})
	return data, n
}

// limitNoticeRe takes in the mark with the field, so a second transfer finds it
// and adds nothing. Text quoted inside a message has its quotes escaped and
// does not match.
var limitNoticeRe = regexp.MustCompile(`"apiError":"` + usageLimitAPIError + `"(,"ondeckTransferred":true)?`)

// markLimitsLifted marks every usage-limit notice as the old account's. A
// notice does not say whose limit it was, so unmarked, the new account would
// read as limited until the old one's reset.
func markLimitsLifted(data []byte) []byte {
	return limitNoticeRe.ReplaceAllLiteral(data, []byte(`"apiError":"`+usageLimitAPIError+`","ondeckTransferred":true`))
}

// transcriptFiles is the transcript plus every *.jsonl under its sibling
// directory (subagent transcripts), sorted.
func transcriptFiles(jsonl string) []string {
	files := []string{jsonl}
	_ = filepath.WalkDir(strings.TrimSuffix(jsonl, ".jsonl"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	return files
}

// transferBackupDirFn is the home-relative backup root; tests replace it.
var transferBackupDirFn = func(sessionID string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "claudemux", "transfer", sessionID)
}

func transferBackupDir(sessionID string) string { return transferBackupDirFn(sessionID) }

// refuseLeftoverBackup errors when backupDir already holds a backup (its
// manifest): a previous transfer of sessionID stopped before restoring or
// removing it, and it may be the only copy of the original transcript.
func refuseLeftoverBackup(backupDir, sessionID string) error {
	if _, err := os.Stat(filepath.Join(backupDir, "manifest")); err == nil {
		return fmt.Errorf("a previous transfer of %s left a backup at %s; restore or remove it first", sessionID, backupDir)
	}
	return nil
}

// rewriteTranscriptAccount backs up the transcript files into backupDir
// (mirroring paths relative to the transcript's directory, plus a manifest
// of absolute paths) and rewrites each in place, atomically and 0600. If
// any step fails, what was already rewritten is restored and the error
// returned. restore copies the backups back; it is idempotent. The caller
// deletes backupDir on success. A backup already in backupDir is never
// written over.
func rewriteTranscriptAccount(jsonl string, to accountIdentity, backupDir string) (func() error, error) {
	if err := refuseLeftoverBackup(backupDir, strings.TrimSuffix(filepath.Base(jsonl), ".jsonl")); err != nil {
		return nil, err
	}
	base := filepath.Dir(jsonl)
	files := transcriptFiles(jsonl)
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return nil, err
	}
	contents := make([][]byte, len(files))
	for i, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return nil, err
		}
		dst := filepath.Join(backupDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return nil, err
		}
		if err := writeAtomic(dst, data, 0o600); err != nil {
			return nil, err
		}
		contents[i] = data
	}
	manifest := strings.Join(files, "\n") + "\n"
	if err := writeAtomic(filepath.Join(backupDir, "manifest"), []byte(manifest), 0o600); err != nil {
		return nil, err
	}

	restore := func() error {
		var first error
		for _, p := range files {
			rel, _ := filepath.Rel(base, p)
			data, err := os.ReadFile(filepath.Join(backupDir, rel))
			if err == nil {
				err = writeAtomic(p, data, 0o600)
			}
			if err != nil && first == nil {
				first = fmt.Errorf("restore %s: %w", p, err)
			}
		}
		return first
	}

	for i, p := range files {
		out, _ := rewriteAccountIDs(contents[i], to)
		if err := writeAtomic(p, markLimitsLifted(out), 0o600); err != nil {
			if rerr := restore(); rerr != nil {
				return nil, fmt.Errorf("%w (and restoring failed: %v)", err, rerr)
			}
			return nil, err
		}
	}
	return restore, nil
}
