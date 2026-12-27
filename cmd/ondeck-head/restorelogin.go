package main

// Which lost sessions a restore must hold: resuming a conversation on a login
// other than the one it belongs to moves it there silently. Only a positive
// finding holds a session; anything unknown restores as before.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"
)

const (
	ownerBlockSize = 1 << 20
	// maxOwnerLine is far above an owner line's few hundred bytes. Longer
	// lines are skipped unjoined: a transcript line can run to megabytes.
	maxOwnerLine = 64 << 10
)

// transcriptOwner is the accountUuid of the last session-owner line, "" when
// unknown. It reads backwards in blocks: transcripts reach tens of megabytes.
func transcriptOwner(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return ""
	}
	buf := make([]byte, ownerBlockSize)
	// rest is the end of the line that starts in an earlier block. skip drops
	// that line: it is too long, or it is the file's last and still unfinished.
	var rest []byte
	skip := true
	for end > 0 {
		n := min(end, ownerBlockSize)
		end -= n
		data := buf[:n]
		if _, err := f.ReadAt(data, end); err != nil {
			return ""
		}
		for {
			i := bytes.LastIndexByte(data, '\n')
			if i < 0 {
				break
			}
			if !skip {
				if id := ownerOfLine(data[i+1:], rest); id != "" {
					return id
				}
			}
			data, rest, skip = data[:i], nil, false
		}
		if skip || len(data)+len(rest) > maxOwnerLine {
			rest, skip = nil, true
		} else {
			rest = slices.Concat(data, rest) // a copy: buf is reused
		}
	}
	if skip {
		return ""
	}
	return ownerOfLine(nil, rest)
}

// ownerOfLine is the accountUuid if head+tail is a session-owner line. The
// type must be the line's own: conversation text can quote one.
func ownerOfLine(head, tail []byte) string {
	line := head
	if len(tail) > 0 {
		line = slices.Concat(head, tail)
	}
	if len(line) > maxOwnerLine || !bytes.Contains(line, []byte(`"session-owner"`)) {
		return ""
	}
	var owner struct {
		Type string `json:"type"`
		UUID string `json:"accountUuid"`
	}
	if json.Unmarshal(line, &owner) != nil || owner.Type != "session-owner" {
		return ""
	}
	return owner.UUID
}

// accountAuth is what `claude auth status` says is wrong with a login.
type accountAuth struct{ SignedOut, Expired bool }

const accountAuthTimeout = 10 * time.Second

// accountAuthFn runs `claude auth status` for the account on configDir ("" is
// ~/.claude); ok false means unknown. The output carries the email, so none of
// it is logged or returned. A var for tests.
var accountAuthFn = func(ctx context.Context, claudeBin, configDir string) (accountAuth, bool) {
	probeDir, err := prepareUsageProbeDir(usageProbeDirFn())
	if err != nil {
		return accountAuth{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, accountAuthTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudeBin, "auth", "status")
	// The environment, directory and process group of fetchPlanUsage, for its
	// reasons.
	env := filterEnv(filterEnv(filterEnv(os.Environ(), "TMUX_PANE"), "CLAUDE_CONFIG_DIR"), "PWD")
	if configDir != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+configDir)
	}
	cmd.Env = append(env, "PWD="+probeDir)
	cmd.Dir = probeDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	// A signed-out claude exits non-zero and still prints its status.
	out, _ := cmd.Output()
	return parseAuthStatus(out, time.Now())
}

// parseAuthStatus reads `claude auth status` output; ok false when it does not
// say whether it is logged in.
func parseAuthStatus(out []byte, now time.Time) (accountAuth, bool) {
	var status struct {
		LoggedIn *bool `json:"loggedIn"`
		Expires  any   `json:"loginExpiresAt"`
	}
	if json.Unmarshal(out, &status) != nil || status.LoggedIn == nil {
		return accountAuth{}, false
	}
	if !*status.LoggedIn {
		return accountAuth{SignedOut: true}, true
	}
	s, _ := status.Expires.(string)
	expires, err := time.Parse(time.RFC3339, s)
	return accountAuth{Expired: err == nil && expires.Before(now)}, true
}

// heldSession is a lost session that must not be restored yet. why completes
// "<account> ...".
type heldSession struct {
	lost         lostSession
	account, why string
}

// checkRestoreLogins splits sel into the sessions safe to restore and those to
// hold, keeping order. A record restoreArgs refuses stays in ready, so the
// restore reports why. Expiry is judged by accountAuthFn, on its own clock.
func checkRestoreLogins(ctx context.Context, sel []lostSession, cfg ClaudeConfig, _ time.Time) (ready []lostSession, held []heldSession) {
	type folder struct {
		login string
		auth  accountAuth // zero, i.e. nothing wrong, when unknown
	}
	home, homeErr := userHomeDirFn()
	accounts := make([]string, len(sel)) // "" when the login cannot be checked
	folders := map[string]*folder{}
	var wg sync.WaitGroup
	for i, l := range sel {
		if _, err := restoreArgs(l, cfg, dirExists); err != nil || homeErr != nil {
			continue
		}
		account := l.Rec.Account
		if account == "" {
			if cfg.Multi() {
				account, _ = cfg.HomeAccount() // restoreArgs checked there is one
			} else {
				account = cfg.Names()[0]
			}
		}
		dir, err := cfg.ConfigDir(account)
		if err != nil {
			continue
		}
		accounts[i] = account
		if folders[account] != nil {
			continue
		}
		f := &folder{login: accountLoginID(home, dir)}
		folders[account] = f
		if f.login == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if auth, ok := accountAuthFn(ctx, usageClaudeBin(), dir); ok {
				f.auth = auth
			}
		}()
	}
	wg.Wait()

	for i, l := range sel {
		account, why := accounts[i], ""
		if f := folders[account]; f != nil {
			switch {
			case f.login == "" || f.auth.SignedOut:
				why = "is not signed in"
			case f.auth.Expired:
				why = "needs signing in again"
			default:
				cwd := l.Rec.ClaudeCwd
				if cwd == "" {
					cwd = l.Rec.LaunchDir
				}
				path, err := transcriptPath(cfg, account, cwd, l.Rec.SessionID)
				if err != nil {
					break
				}
				if owner := transcriptOwner(path); owner != "" && owner != f.login {
					why = "is signed in to a different Claude login"
				}
			}
		}
		if why == "" {
			ready = append(ready, l)
		} else {
			held = append(held, heldSession{lost: l, account: account, why: why})
		}
	}
	return ready, held
}
