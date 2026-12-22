package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// `ondeck transfer`: move a live ondeck Claude session to another Claude
// account (resume, same name and id) or to Codex (a fresh agent told to read
// the transcript). See docs/superpowers/specs/2026-12-21-session-transfer-design.md.

// transferPromptFmt is what a Codex target is told; %s is the absolute
// transcript path.
const transferPromptFmt = "You are taking over an agent session that was moved to you. Its transcript is at %s (Claude Code JSONL). Read it from the end backwards until you understand the task, what was done, and what was in progress. Check git status, the worktree and any open PR. Then continue the work. Tell the user in one line what you're picking up."

const (
	// transferLiveTimeout bounds the wait for the target to come up, and
	// for a Codex target to reach Idle before it is prompted.
	transferLiveTimeout = 30 * time.Second
	// transferWaitPids bounds the wait for a killed session's processes.
	transferWaitPids = 5 * time.Second
)

const transferUsage = "usage: ondeck transfer <session> [-a account | --codex]"

func transferPrompt(path string) string { return fmt.Sprintf(transferPromptFmt, path) }

// transferDeps is everything transfer does to the outside world; tests fake
// all of it.
type transferDeps struct {
	tmux   tmuxRunner
	launch func(ctx context.Context, args []string) (string, error)
	// sendPrompt types text into pane's input (cleared first) without
	// submitting it; submitCodexPrompt presses Enter and checks.
	sendPrompt func(pane, text string) error
	// callerSession is the tmux session this command runs in ("" outside
	// tmux); an error means it could not be told.
	callerSession func() (string, error)
	meter         func(string) acctMeter
	now           func() time.Time
	sleep         func(time.Duration)
}

func productionTransferDeps(cfg Config) transferDeps {
	return transferDeps{
		tmux:   transferTmux,
		launch: runLauncher,
		sendPrompt: func(pane, text string) error {
			pre, _, ok := promptKeysArgs(pane, text)
			if !ok {
				return errors.New("no pane or text to send")
			}
			for _, args := range pre {
				if _, err := transferTmux(args...); err != nil {
					return err
				}
			}
			return nil
		},
		callerSession: func() (string, error) {
			pane := os.Getenv("TMUX_PANE")
			if pane == "" {
				return "", nil
			}
			out, err := transferTmux("display-message", "-p", "-t", pane, "#{session_name}")
			if err == nil && out == "" {
				err = errors.New("empty session name")
			}
			return out, err
		},
		meter: func(n string) acctMeter {
			rl, err := readRateLimits(rateLimitsPathFor(n, cfg.Claude.Multi()))
			return acctMeterOf(rl, err == nil, time.Now())
		},
		now:   time.Now,
		sleep: time.Sleep,
	}
}

// runTransfer is `ondeck-head transfer`. Exit 0 on success, 1 when refused
// or failed (rolled back), 2 on a usage error.
func runTransfer(args []string, stdout, stderr io.Writer) int {
	return runTransferWith(args, stdout, stderr, loadConfig, productionTransferDeps)
}

// runTransferWith parses args, loads the config and runs the transfer with
// the deps built for that config.
func runTransferWith(args []string, stdout, stderr io.Writer, load func() (Config, error), deps func(Config) transferDeps) int {
	a, ok := parseTransferArgs(args)
	if !ok {
		fmt.Fprintln(stderr, transferUsage)
		return 2
	}
	cfg, err := load()
	if err != nil {
		// Whoever started it from the source's head has no stderr to read.
		f := newTransferFollow(deps(cfg).tmux, a.name, nil)
		f.failed = true
		f.land("", err)
		fmt.Fprintf(stderr, "ondeck transfer: %v\n", err)
		return 1
	}
	newName, target, err := transferTo(cfg, deps(cfg), a.name, a.account, a.codex, a.follow)
	if newName != "" {
		fmt.Fprintf(stdout, "transferred %s → %s (%s)\n", a.name, newName, target)
	}
	if err != nil {
		fmt.Fprintf(stderr, "ondeck transfer: %v\n", err)
		return 1
	}
	return 0
}

// transferArgs is a parsed `ondeck-head transfer` command line.
type transferArgs struct {
	name, account string
	codex         bool
	follow        []string // tmux clients to take along from wherever they are
}

// parseTransferArgs accepts one session name plus either -a <account> or
// --codex, in any order. --follow <client>, repeatable, is how the lobby has
// its own client taken along; it is left out of the usage line because only
// ondeck itself passes it.
func parseTransferArgs(args []string) (transferArgs, bool) {
	var p transferArgs
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "-a" || a == "--account":
			if i+1 >= len(args) || args[i+1] == "" || p.account != "" {
				return transferArgs{}, false
			}
			p.account = args[i+1]
			i++
		case a == "--follow":
			if i+1 >= len(args) || args[i+1] == "" {
				return transferArgs{}, false
			}
			p.follow = append(p.follow, args[i+1])
			i++
		case a == "--codex":
			p.codex = true
		case strings.HasPrefix(a, "-") || a == "" || p.name != "":
			return transferArgs{}, false
		default:
			p.name = a
		}
	}
	if p.name == "" || (p.codex && p.account != "") {
		return transferArgs{}, false
	}
	return p, true
}

// transfer moves session name to account (or, with codex, to a fresh Codex
// session) and closes the source. It returns the target's session name. A
// non-empty name with an error means the target is live but something after
// the move (prompt, relink) failed.
func transfer(cfg Config, d transferDeps, name, account string, codex bool) (newName string, err error) {
	newName, _, err = transferTo(cfg, d, name, account, codex, nil)
	return newName, err
}

// transferRun is what one transfer has going besides the move itself.
type transferRun struct {
	follow *transferFollow
	// record is nil until begin, so for every refusal.
	record *inFlightHandle
	// reopened is the source's name after a rollback brought it back.
	reopened string
}

// begin records the transfer as running, or refuses because another one of
// the session is, or because one ran since rec was read. It comes after every
// other refusal: from here on the conductor leaves the followers alone.
func (r *transferRun) begin(d transferDeps, rec sessionRecord, target string) error {
	// The extras already wait, though a Codex target boots before park.
	t := inFlightTransfer{Source: rec.SessionName, Target: target, Clients: r.follow.extra}
	h, err := beginInFlight(transferInFlightDirFn(), rec.SessionID, t, d.now())
	if err != nil {
		return err
	}
	r.record, r.follow.onPark = h, h.setClients
	// Nobody else can transfer it now, so this catches one that already ran.
	now, ok := sourceRecord(rec.SessionName)
	if !ok || now.SessionID != rec.SessionID || now.Account != rec.Account {
		return fmt.Errorf("%s changed while its transfer was starting; check it and try again", rec.SessionName)
	}
	return nil
}

// closeTarget kills the target of a failed transfer, first moving off it
// whoever opened it while it booted: the kill would close their terminal.
func (r *transferRun) closeTarget(d transferDeps, name string) error {
	r.follow.parkOff(name)
	return killTransferSession(d.tmux, name, transferWaitPids, d.sleep)
}

// sourceRecord is the heartbeat of the session called name.
func sourceRecord(name string) (sessionRecord, bool) {
	for _, l := range readSessionRecords(heartbeatDirFn()) {
		if l.Rec.SessionName == name {
			return l.Rec, true
		}
	}
	return sessionRecord{}, false
}

// transferTo is transfer, also returning what the session moved to (the
// target account's name, or "codex") and taking along whoever is watching it,
// plus the follow clients. Every way out of the move comes through here, so
// the followers land exactly once.
func transferTo(cfg Config, d transferDeps, name, account string, codex bool, follow []string) (string, string, error) {
	run := &transferRun{follow: newTransferFollow(d.tmux, name, follow)}
	newName, target, err := transferSession(cfg, d, run, name, account, codex)
	dest := newName
	if newName == "" {
		run.follow.failed = true
		dest = run.reopened
		if dest == "" && transferAlive(d, name) {
			dest = name
		}
	}
	run.follow.land(dest, err)
	// Only now: the lobby reads the records before it lists the clients, so
	// one that is gone has to mean they are already where they belong.
	run.record.end()
	return newName, target, err
}

// transferSession does the move for transferTo.
func transferSession(cfg Config, d transferDeps, run *transferRun, name, account string, codex bool) (string, string, error) {
	if codex && account != "" {
		return "", "", errors.New("-a and --codex are mutually exclusive")
	}
	// First, by name: a running transfer leaves the source without a record,
	// or with a backup, and the refusals over those would tell the user to
	// remove what it still needs. begin finds one that starts after this.
	for _, t := range readInFlight(transferInFlightDirFn(), d.now()) {
		if t.Source == name {
			return "", "", errTransferRunning(name)
		}
	}
	rec, found := sourceRecord(name)
	if !found {
		return "", "", fmt.Errorf("no ondeck session record for %s (Codex sessions can't be transferred yet)", name)
	}
	caller, err := d.callerSession()
	if err != nil {
		return "", "", errors.New("can't tell which session this is running in; run ondeck transfer from the lobby (t, Enter) or another session")
	}
	if caller == name {
		return "", "", fmt.Errorf("refusing to transfer %s from inside it: closing it would end this command; run it from another session", name)
	}
	cwd := rec.ClaudeCwd
	if cwd == "" {
		cwd = rec.LaunchDir
	}
	jsonl, err := transcriptPath(cfg.Claude, rec.Account, cwd, rec.SessionID)
	if err != nil {
		return "", "", err
	}
	if _, err := os.Stat(jsonl); err != nil {
		return "", "", fmt.Errorf("transcript for %s: %w", name, err)
	}
	if codex {
		newName, err := transferToCodex(d, run, rec, jsonl)
		return newName, "codex", err
	}
	return transferToClaude(cfg, d, run, rec, account, jsonl)
}

func transferToClaude(cfg Config, d transferDeps, run *transferRun, rec sessionRecord, account, jsonl string) (string, string, error) {
	name := rec.SessionName
	source := rec.Account
	if source == "" && cfg.Claude.Multi() {
		source, _ = cfg.Claude.HomeAccount()
	}
	target, err := pickTransferTarget(cfg.Claude, source, account, d.meter)
	if err != nil {
		return "", "", err
	}
	if err := sharedProjects(cfg.Claude, source, target); err != nil {
		return "", "", err
	}
	ident, err := readAccountIdentity(cfg.Claude, target)
	if err != nil {
		return "", "", err
	}
	moved := rec
	moved.Account = target
	// The argv is built before the close so a vanished launch dir refuses
	// while the source is still running.
	args, err := restoreArgs(lostSession{loadedRecord: loadedRecord{Rec: moved}}, cfg.Claude, dirExists)
	if err != nil {
		return "", "", err
	}

	// Before the close: the rewrite would refuse it anyway, but only after
	// the source was gone.
	if err := refuseLeftoverBackup(transferBackupDir(rec.SessionID), rec.SessionID); err != nil {
		return "", "", err
	}
	// A stale heartbeat of a session tmux no longer has: closing it would
	// fail and the rollback reopen it, "transferring" it back to life.
	if !transferAlive(d, name) {
		return "", "", fmt.Errorf("%s is not running", name)
	}
	if err := run.begin(d, rec, target); err != nil {
		return "", "", err
	}
	rollback := func(targetName string, restore func() error, cause error) error {
		reopened, err := rollbackTransfer(cfg, d, run, rec, targetName, restore, cause)
		run.reopened = reopened
		return err
	}
	if err := closeForTransfer(d.tmux, heartbeatDirFn(), closedDirFn(), name, rec.SessionID, transferWaitPids, d.sleep, run.follow.park); err != nil {
		if transferAlive(d, name) {
			return "", "", fmt.Errorf("transfer failed, source untouched: %w", err)
		}
		return "", "", rollback("", nil, err)
	}

	backup := transferBackupDir(rec.SessionID)
	restore, err := rewriteTranscriptAccount(jsonl, ident, backup)
	if err != nil {
		return "", "", rollback("", nil, fmt.Errorf("rewriting the transcript: %w", err))
	}

	ctx, cancel := context.WithTimeout(context.Background(), swLaunchTimeout)
	newName, err := d.launch(ctx, args)
	cancel()
	if err != nil {
		// -N: a session by the source's name can only be the target now.
		return "", "", rollback(name, restore, fmt.Errorf("launching on %s: %w", target, err))
	}
	if err := waitTransferLive(d.tmux, newName, transferLiveTimeout, d.now, d.sleep); err != nil {
		return "", "", rollback(newName, restore, err)
	}

	moved.SessionName = newName
	reopenRestamp(d.tmux, moved, transferLiveNames(d))
	if err := os.RemoveAll(backup); err != nil {
		warnLogf("transfer: removing backup %s failed: %v", backup, err)
	}
	if err := restampDependents(d.tmux, sleepDirFn(), name, newName); err != nil {
		return newName, target, fmt.Errorf("transferred, but relinking dependents failed: %w", err)
	}
	return newName, target, nil
}

// sharedProjects refuses a move between accounts whose projects folders are
// not the same real directory: the transcript is rewritten in place, so the
// target must see the very same file.
func sharedProjects(cc ClaudeConfig, src, dst string) error {
	real := func(name string) (string, error) {
		dir, err := cc.ConfigDir(name)
		if err != nil {
			return "", err
		}
		if dir == "" {
			home, err := userHomeDirFn()
			if err != nil {
				return "", err
			}
			dir = filepath.Join(home, ".claude")
		}
		return filepath.EvalSymlinks(filepath.Join(dir, "projects"))
	}
	a, errA := real(src)
	b, errB := real(dst)
	if errA != nil || errB != nil || a != b {
		return fmt.Errorf("accounts %s and %s do not share a projects folder; relink it (ondeck account setup) before transferring", src, dst)
	}
	return nil
}

// rollbackTransfer brings the source back after a Claude → Claude transfer
// failed past the close: it kills the target (targetName, if running) and
// drops its heartbeat, whose account would otherwise make the -r guard
// refuse the source's own account; puts the transcript back; reopens the
// source from its closed record, on its original account; and repoints the
// source's dependents at the reopened session. Only heartbeats of the
// session id under the target's or the source's name are dropped. It returns
// the reopened session's name, "" when the source could not be reopened.
func rollbackTransfer(cfg Config, d transferDeps, run *transferRun, rec sessionRecord, targetName string, restore func() error, cause error) (string, error) {
	var problems []string
	if targetName != "" && transferAlive(d, targetName) {
		if err := run.closeTarget(d, targetName); err != nil {
			problems = append(problems, err.Error())
		}
	}
	hb := heartbeatDirFn()
	for _, l := range readSessionRecords(hb) {
		if l.Rec.SessionID == rec.SessionID && (l.Rec.SessionName == targetName || l.Rec.SessionName == rec.SessionName) {
			if err := os.Remove(l.Path); err != nil && !os.IsNotExist(err) {
				problems = append(problems, fmt.Sprintf("removing the target's heartbeat: %v", err))
			}
		}
	}
	if restore != nil {
		if err := restore(); err != nil {
			problems = append(problems, fmt.Sprintf("restoring the transcript (backup kept in %s): %v", transferBackupDir(rec.SessionID), err))
		} else if err := os.RemoveAll(transferBackupDir(rec.SessionID)); err != nil {
			warnLogf("transfer: removing backup failed: %v", err)
		}
	}
	// The closed record, or, when archiving it failed (closeSessionRecord
	// drops the heartbeat even then), the record read before the close.
	from := loadedRecord{Rec: rec}
	for _, l := range readSessionRecords(closedDirFn()) {
		if l.Rec.SessionID == rec.SessionID {
			from = l
			break
		}
	}
	reopened, err := reopenClosed(from, cfg.Claude, transferLiveNames(d), d.launch, d.tmux)
	if err != nil {
		problems = append(problems, fmt.Sprintf("reopening the source: %v", err))
	} else if err := restampDependents(d.tmux, sleepDirFn(), rec.SessionName, reopened); err != nil {
		// The source is back: its dependents only point at a stale stamp.
		warnLogf("transfer: relinking %s's dependents after the rollback failed: %v", reopened, err)
	}
	if len(problems) > 0 {
		return reopened, fmt.Errorf("transfer failed and the source could not be fully restored: %w; %s", cause, strings.Join(problems, "; "))
	}
	return reopened, fmt.Errorf("transfer failed, source restored: %w", cause)
}

func transferToCodex(d transferDeps, run *transferRun, rec sessionRecord, jsonl string) (string, error) {
	name := rec.SessionName
	cwd := rec.ClaudeCwd
	if cwd == "" {
		cwd = rec.LaunchDir
	}
	if !transferAlive(d, name) {
		return "", fmt.Errorf("%s is not running", name)
	}
	if err := run.begin(d, rec, "codex"); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), swLaunchTimeout)
	newName, err := d.launch(ctx, codexTransferArgs(d, name, cwd))
	cancel()
	if err != nil {
		return "", fmt.Errorf("transfer failed, source untouched: launching Codex: %w", err)
	}
	if err := waitTransferState(d.tmux, newName, transferLiveTimeout, d.now, d.sleep, codexReady(d.tmux, newName)); err != nil {
		if kerr := run.closeTarget(d, newName); kerr != nil {
			return "", fmt.Errorf("transfer failed, source untouched: %w (and killing %s failed: %v)", err, newName, kerr)
		}
		return "", fmt.Errorf("transfer failed, source untouched: %w", err)
	}

	var closeErr error
	if err := closeForTransfer(d.tmux, heartbeatDirFn(), closedDirFn(), name, rec.SessionID, transferWaitPids, d.sleep, run.follow.park); err != nil {
		if transferAlive(d, name) {
			// Never closed: leave the work where it was.
			if kerr := run.closeTarget(d, newName); kerr != nil {
				return "", fmt.Errorf("transfer failed, source untouched: %w (and killing %s failed: %v)", err, newName, kerr)
			}
			return "", fmt.Errorf("transfer failed, source untouched: %w", err)
		}
		// The source is gone and the target live: carry on, but say so.
		closeErr = fmt.Errorf("closing the source: %w", err)
	}

	var errs []error
	prompt := transferPrompt(jsonl)
	pane, err := codexPane(d.tmux, newName)
	if err == nil {
		err = waitTransferState(d.tmux, newName, transferLiveTimeout, d.now, d.sleep, codexReady(d.tmux, newName))
	}
	if err == nil {
		err = d.sendPrompt(pane, prompt)
	}
	if err != nil {
		errs = append(errs, fmt.Errorf("the takeover prompt was not sent (%v); paste it into %s yourself:\n\n%s\n", err, newName, prompt))
	} else if err := submitCodexPrompt(d, newName, pane, prompt); errors.Is(err, errCodexPromptPending) {
		errs = append(errs, fmt.Errorf("the takeover prompt was not sent (%v): it is typed in %s's input box and needs Enter, or paste it yourself:\n\n%s\n", err, newName, prompt))
	} else if err != nil {
		errs = append(errs, fmt.Errorf("the takeover prompt may not have been sent (%v): check %s, and if it is not there, paste it yourself:\n\n%s\n", err, newName, prompt))
	}
	// After the prompt's: a client's screen and the lobby show only the first
	// line, and the prompt is what the user has to act on.
	if closeErr != nil {
		errs = append(errs, closeErr)
	}
	if err := restampDependents(d.tmux, sleepDirFn(), name, newName); err != nil {
		errs = append(errs, fmt.Errorf("relinking dependents: %w", err))
	}
	return newName, errors.Join(errs...)
}

const (
	// codexSubmitDelay separates the typed prompt from its Enter, and each
	// retry from the last: Codex reads a burst of input closely followed by
	// Enter as a paste and takes the Enter as a newline.
	codexSubmitDelay = time.Second
	// codexSubmitRetries is how many more Enters a still-pending prompt gets.
	codexSubmitRetries = 3
	// codexPendingPrefix is how much of the prompt identifies it in the box.
	codexPendingPrefix = 30
)

// errCodexPromptPending: the prompt is still in Codex's input box after
// every Enter. errCodexPromptUnconfirmed: no input box was seen and Codex
// never left Idle, so whether it went is unknown.
var (
	errCodexPromptPending     = errors.New("still in the input box")
	errCodexPromptUnconfirmed = errors.New("could not confirm it was submitted")
)

// submitCodexPrompt presses Enter on the prompt already typed into the
// Codex pane of session name and confirms it went: Codex's published state
// left Idle/Starting, or its input box is there and empty. While the box
// still holds the prompt it presses Enter again (up to codexSubmitRetries
// more times), re-checking before every press so a submitted prompt never
// gets a stray Enter; with no box in sight it presses nothing and looks
// again. Anything short of a positive confirmation is an error.
func submitCodexPrompt(d transferDeps, name, pane, prompt string) error {
	enter := func() error {
		_, err := d.tmux("send-keys", "-t", pane, "Enter")
		return err
	}
	d.sleep(codexSubmitDelay)
	if err := enter(); err != nil {
		return fmt.Errorf("pressing Enter: %w", err)
	}
	enters := 1
	for i := 0; ; i++ {
		d.sleep(codexSubmitDelay)
		if st, err := d.tmux("show-options", "-t", "="+name+":", "-qv", statePublishOption); err == nil {
			if st = strings.TrimSpace(st); st != "" && st != "Idle" && st != "Starting" {
				return nil
			}
		}
		capture, err := d.tmux("capture-pane", "-p", "-t", pane)
		if err != nil {
			return fmt.Errorf("could not check it was submitted: %w", err)
		}
		box := codexComposer(capture, prompt)
		if box == composerEmpty {
			return nil
		}
		if i == codexSubmitRetries {
			if box == composerPending {
				return fmt.Errorf("%w after %d Enters", errCodexPromptPending, enters)
			}
			return fmt.Errorf("%w: no input box seen and Codex still idle", errCodexPromptUnconfirmed)
		}
		if box == composerPending {
			if err := enter(); err != nil {
				return fmt.Errorf("pressing Enter: %w", err)
			}
			enters++
		}
	}
}

// codexMenuItemRe matches the text after a menu's "›" cursor ("› 1. Yes").
var codexMenuItemRe = regexp.MustCompile(`^\s*[0-9]+\.\s`)

// composerState is what Codex's input box shows.
type composerState int

const (
	composerAbsent  composerState = iota // no input box on screen
	composerEmpty                        // empty, or showing its placeholder
	composerPending                      // holding the prompt
)

// codexComposer reads Codex's input box: the last line that starts with
// "›" (the last, because a submitted message is echoed above it with the
// same marker). tmux trims trailing spaces, so an empty box is a bare "›".
// A box whose text does not begin with the prompt is showing Codex's
// placeholder. A "› 1. Yes" line is a menu's cursor, not the box.
func codexComposer(capture, prompt string) composerState {
	head := prompt
	if r := []rune(prompt); len(r) > codexPendingPrefix {
		head = string(r[:codexPendingPrefix])
	}
	box, found := "", false
	for _, line := range strings.Split(capture, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "›"); ok && !codexMenuItemRe.MatchString(rest) {
			box, found = strings.TrimSpace(rest), true
		}
	}
	switch {
	case !found:
		return composerAbsent
	case strings.HasPrefix(box, head):
		return composerPending
	}
	return composerEmpty
}

// codexTransferArgs launches Codex in cwd as <name>-codex, or, when that
// name is taken, under a name the launcher picks (-n).
func codexTransferArgs(d transferDeps, name, cwd string) []string {
	want := name + "-codex"
	if transferAlive(d, want) {
		return codexLaunchArgs(cwd)
	}
	return []string{"--codex", "-d", "-N", want, "--", cwd}
}

// codexReady accepts a Codex target that can take a prompt: Idle, or
// Starting with its model loaded. A fresh Codex publishes Starting until its
// first task, so its pane title (`Starting | <model> | ...`) is what tells
// booted from booting. Error and Blocked are never ready.
func codexReady(tmux tmuxRunner, name string) func(string) bool {
	return func(state string) bool {
		switch state {
		case "Idle":
			return true
		case "Starting":
			pane, err := codexPane(tmux, name)
			if err != nil {
				return false
			}
			title, err := tmux("display-message", "-p", "-t", pane, "#{pane_title}")
			return err == nil && parseCodexTitle(title).model != ""
		}
		return false
	}
}

// codexPaneRe finds the agent pane in the Codex head's start command: the
// launcher runs the head as `ondeck-head --codex-pane <pane id>`.
var codexPaneRe = regexp.MustCompile(`--codex-pane '?(%[0-9]+)`)

// codexPane is the pane of session name running Codex: the one the head's
// --codex-pane names, else (a head started some other way) the pane whose
// current command is codex. An npm install shows as node, hence the first.
func codexPane(tmux tmuxRunner, name string) (string, error) {
	out, err := tmux("list-panes", "-s", "-t", "="+name+":", "-F", "#{pane_id}\t#{pane_start_command}\t#{pane_current_command}")
	if err != nil {
		return "", fmt.Errorf("list panes of %s: %w", name, err)
	}
	var rows [][]string
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Split(strings.TrimRight(line, "\r"), "\t"); len(f) == 3 && f[0] != "" {
			rows = append(rows, f)
		}
	}
	for _, f := range rows {
		if m := codexPaneRe.FindStringSubmatch(f[1]); m != nil {
			return m[1], nil
		}
	}
	for _, f := range rows {
		if strings.TrimSpace(f[2]) == "codex" {
			return f[0], nil
		}
	}
	return "", fmt.Errorf("no pane of %s is running codex", name)
}

func transferAlive(d transferDeps, name string) bool {
	_, err := d.tmux("has-session", "-t", "="+name)
	return err == nil
}

func transferLiveNames(d transferDeps) map[string]bool {
	live := map[string]bool{}
	out, err := d.tmux("list-sessions", "-F", "#{session_name}")
	if err != nil {
		return live
	}
	for _, line := range strings.Split(out, "\n") {
		if n := strings.SplitN(line, "\t", 2)[0]; n != "" {
			live[n] = true
		}
	}
	return live
}
