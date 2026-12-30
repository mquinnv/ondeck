package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The lobby's half of reboot restore: find the sessions a reboot killed,
// offer them, and relaunch the chosen ones through the launcher: check their
// logins, launch, confirm each claude is running, and keep what is left on
// offer to retry.
// See docs/superpowers/specs/2026-09-19-reboot-restore-design.md and
// 2026-12-26-restore-login-check-design.md.

// restorePhase is what a busy restore is doing.
type restorePhase int

const (
	restoreLaunching restorePhase = iota
	restoreChecking
	restoreConfirming
)

// swRestoreOffer is the offer strip's state. nil on swModel means no strip.
type swRestoreOffer struct {
	lost    []lostSession  // once a restore starts, only the selected ones
	cluster []loadedRecord // every record in the cluster: lost + excluded + deduped
	cutoff  int64          // names the archive dir
	newest  int64          // shown as "before the reboot (Sep 18 13:52)"

	picking bool
	checked []bool
	cursor  int

	busy  bool
	phase restorePhase
	queue []lostSession // still to launch in this pass, in order
	done  int           // launches finished in this pass
	total int           // everything selected at the first restore; 0 before it
	// held and failed say why the last pass left a session unrestored.
	// failed is "name: reason", and may name a restored session whose defer
	// mark could not be put back.
	held   []heldSession
	failed []string
	// restored is every session restored so far, this pass's from prior on.
	restored []lostSession
	prior    int
	// dropped names the sessions that can never be restored.
	dropped map[string]bool
	started time.Time // when the pass did
}

type swRestoreScanMsg struct{ offer *swRestoreOffer }

type swRestoreStepMsg struct {
	name string
	err  error
	// live marks a step whose session is up despite err (the relaunch worked
	// and only a follow-up, the defer mark, failed): the error is reported,
	// and the session is still relinked with the rest.
	live bool
	// gone marks a session that can never be restored: no retry.
	gone bool
}

// swRestoreCheckMsg is the login check's answer: what to launch, what to hold.
type swRestoreCheckMsg struct {
	ready []lostSession
	held  []heldSession
}

// swRestoreConfirmMsg names the launched sessions whose claude is not running.
type swRestoreConfirmMsg struct{ missing []string }

// Variables so tests can swap them. The launcher and tmux go through
// wakeLaunch, wakeTmuxOut and wakeTmuxRun.
var (
	restoreCheckFn     = checkRestoreLogins
	restoreConfirmWait = 3 * time.Second
	// restoreTmuxDelay is the wait before a tmux call is tried again.
	restoreTmuxDelay = 300 * time.Millisecond
)

func (o *swRestoreOffer) startPicking() {
	o.picking = true
	o.cursor = 0
	o.checked = make([]bool, len(o.lost))
	for i := range o.checked {
		o.checked[i] = true
	}
}

func (o *swRestoreOffer) toggle() {
	if o.cursor >= 0 && o.cursor < len(o.checked) {
		o.checked[o.cursor] = !o.checked[o.cursor]
	}
}

func (o *swRestoreOffer) moveCursor(d int) {
	o.cursor += d
	if o.cursor >= len(o.lost) {
		o.cursor = len(o.lost) - 1
	}
	if o.cursor < 0 {
		o.cursor = 0
	}
}

// selected is what Enter restores: the checked rows while picking,
// everything otherwise.
func (o *swRestoreOffer) selected() []lostSession {
	if !o.picking {
		return o.lost
	}
	var out []lostSession
	for i, l := range o.lost {
		if i < len(o.checked) && o.checked[i] {
			out = append(out, l)
		}
	}
	return out
}

// left is the selected sessions not restored yet that still could be.
func (o *swRestoreOffer) left() []lostSession {
	restored := make(map[string]bool, len(o.restored))
	for _, l := range o.restored {
		restored[l.Rec.SessionName] = true
	}
	var out []lostSession
	for _, l := range o.lost {
		if !restored[l.Rec.SessionName] && !o.dropped[l.Rec.SessionName] {
			out = append(out, l)
		}
	}
	return out
}

// archiveRestoreOffer moves a dismissed offer's records out of the live dir.
// Before a restore that is the whole cluster, not just the sessions offered:
// records excluded because their session was already live, and duplicates
// selectLost dropped, would otherwise be offered by a later lobby run in the
// same boot. After one it is what was left.
func archiveRestoreOffer(o *swRestoreOffer) {
	recs := o.cluster
	if o.total > 0 {
		recs = nil
		for _, l := range o.left() {
			recs = append(recs, l.loadedRecord)
		}
	}
	for _, r := range recs {
		archiveRestoreRecord(r, o.cutoff)
	}
}

// archiveRestoreRecord moves r into restored-<cutoff>/, unless its file is by
// now another session's: heads write <session name>.json, so a new session
// that took the name has replaced it.
func archiveRestoreRecord(r loadedRecord, cutoff int64) {
	if recordHolds(r.Path, r.Rec.SessionID) {
		_ = archiveSessionRecords(filepath.Dir(r.Path), cutoff, []string{r.Path})
	}
}

// unarchiveRestoreRecord puts r back on offer after its restore failed, unless
// a file with its name exists by now (Link refuses to replace one).
func unarchiveRestoreRecord(r loadedRecord, cutoff int64) {
	archived := filepath.Join(restoredRecordDir(filepath.Dir(r.Path), cutoff), filepath.Base(r.Path))
	if recordHolds(archived, r.Rec.SessionID) && os.Link(archived, r.Path) == nil {
		_ = os.Remove(archived)
	}
}

// copyRestoreRecord keeps a copy of a held session's record in
// restored-<cutoff>/: the record stays on offer, where a new session that
// reuses the name overwrites it. Archiving it later replaces the copy.
func copyRestoreRecord(r loadedRecord, cutoff int64) {
	if !recordHolds(r.Path, r.Rec.SessionID) {
		return
	}
	data, err := os.ReadFile(r.Path)
	dir := restoredRecordDir(filepath.Dir(r.Path), cutoff)
	if err != nil || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, filepath.Base(r.Path)), data, 0o600)
}

// recordHolds reports whether the record file at path is for session id.
func recordHolds(path, id string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var r sessionRecord
	return json.Unmarshal(data, &r) == nil && r.SessionID == id
}

// swRestoreScanCmd looks for lost sessions. It runs once per lobby, on the
// first successful snapshot — the live fleet is needed to exclude sessions
// already running again. A nil offer means nothing to restore.
func swRestoreScanCmd(sessions []swSession) tea.Cmd {
	liveNames := make(map[string]bool, len(sessions))
	var panes []string
	for _, s := range sessions {
		liveNames[s.Name] = true
		if s.ClaudePane != "" {
			panes = append(panes, s.ClaudePane)
		}
	}
	return func() tea.Msg {
		dir := sessionRecordDir()
		pruneSessionRecords(dir, time.Now(), sessionRecordMaxAge)
		recs := readSessionRecords(dir)
		if len(recs) == 0 {
			return swRestoreScanMsg{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
		defer cancel()
		boot, bootOK := bootTime(ctx)
		startOut, startErr := exec.CommandContext(ctx, "tmux", "display-message", "-p", "#{start_time}").Output()
		start, startOK := int64(0), false
		if startErr == nil {
			if v, err := strconv.ParseInt(strings.TrimSpace(string(startOut)), 10, 64); err == nil && v > 0 {
				start, startOK = v, true
			}
		}
		cutoff, ok := restoreCutoff(boot, bootOK, start, startOK)
		if !ok {
			return swRestoreScanMsg{}
		}
		lost, cluster, newest := selectLost(recs, cutoff, liveNames, liveSessionIDs(paneMapDir(), panes, cutoff), sleepingNames(readSleepRecords(sleepDirFn())))
		if len(lost) == 0 {
			return swRestoreScanMsg{}
		}
		var inCluster []loadedRecord
		for _, r := range recs {
			if slices.Contains(cluster, r.Path) {
				inCluster = append(inCluster, r)
			}
		}
		return swRestoreScanMsg{offer: &swRestoreOffer{lost: lost, cluster: inCluster, cutoff: cutoff, newest: newest}}
	}
}

// liveSessionIDs reads the pane map for each candidate pane and returns the
// session ids recorded there, ignoring any file whose mtime is before
// cutoff. Pane numbers restart with the tmux server, so a stale pre-reboot
// map file left at a pane number the new server has since reused would
// otherwise mark a lost session's id as "live" — the file's own mtime is
// the only signal that it predates this boot/server.
func liveSessionIDs(dir string, panes []string, cutoff int64) map[string]bool {
	ids := map[string]bool{}
	for _, p := range panes {
		name := strings.TrimPrefix(p, "%") + ".json"
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.ModTime().Unix() < cutoff {
			continue
		}
		if pm, ok := readPaneRecord(dir, p); ok {
			ids[pm.SessionID] = true
		}
	}
	return ids
}

// restoreArgs is the launcher argv (after "ondeck") for one session.
// -W: the session already has whatever worktree it had. -C only when the
// recorded cwd still exists and differs from the launch dir.
//
// -a: the recorded account. In multi mode a record with no account (written
// before accounts existed, by a session on ~/.claude) gets the account with
// no config_dir — the same legacy rule resolveAccount applies — because
// each record is archived before the launcher could look it up, and a bare
// relaunch would land on the default account instead. Single mode passes no -a
// for such a record, as before.
func restoreArgs(l lostSession, cfg ClaudeConfig, dirExists func(string) bool) ([]string, error) {
	r := l.Rec
	if !resumeIDOK(r.SessionID) || r.SessionID == "" {
		return nil, fmt.Errorf("%w %q", errBadSessionID, r.SessionID)
	}
	if r.LaunchDir == "" || !dirExists(r.LaunchDir) {
		return nil, errLaunchDirGone
	}
	if isVoiceConductorRecord(r.SessionName, r.LaunchDir) {
		return nil, errVoiceConductorRestore
	}
	args := []string{"-d", "-W", "-N", r.SessionName, "-r", r.SessionID}
	if r.ClaudeCwd != "" && r.ClaudeCwd != r.LaunchDir && dirExists(r.ClaudeCwd) {
		args = append(args, "-C", r.ClaudeCwd)
	}
	acct := r.Account
	if acct == "" && cfg.Multi() {
		home, ok := cfg.HomeAccount()
		if !ok {
			return nil, errors.New("session ran on ~/.claude but no account uses ~/.claude")
		}
		acct = home
	}
	if acct != "" {
		args = append(args, "-a", acct)
	}
	return append(args, "--", r.LaunchDir), nil
}

// errVoiceConductorRestore is restoreArgs' refusal for the voice conductor:
// relaunched here it would run in the launcher's auto mode and without its
// conductor mark, so `ondeck-head voice start` makes it again instead.
var errVoiceConductorRestore = errors.New("the voice conductor is not restored; run ondeck-head voice start")

// errLaunchDirGone is restoreArgs' refusal for a record whose launch dir no
// longer exists: such a session can never relaunch.
var errLaunchDirGone = errors.New("launch dir gone")

// errBadSessionID is restoreArgs' refusal for a record whose session id claude
// could not have made.
var errBadSessionID = errors.New("bad session id")

// restoreRefusedForGood reports whether err, from restoreArgs, will be the
// answer every time.
func restoreRefusedForGood(err error) bool {
	return errors.Is(err, errLaunchDirGone) || errors.Is(err, errVoiceConductorRestore) || errors.Is(err, errBadSessionID)
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// restorePane is one pane of the fleet, as restore needs it.
type restorePane struct {
	id, session, start string
	dead, live         bool
}

// restorePanesFormat ends with the start command, which can hold anything.
const restorePanesFormat = "#{pane_id}\t#{pane_dead}\t#{pane_pid}\t#{session_name}\t#{pane_start_command}"

func parseRestorePanes(out string) []restorePane {
	var panes []restorePane
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, "\t", 5)
		if len(f) != 5 || !strings.HasPrefix(f[0], "%") {
			continue
		}
		pid, _ := strconv.Atoi(f[2])
		dead := f[1] == "1"
		panes = append(panes, restorePane{id: f[0], session: f[3], start: f[4], dead: dead, live: !dead && pid > 0})
	}
	return panes
}

// restorePanes lists every session's panes, by session name.
func restorePanes() (map[string][]restorePane, error) {
	out, err := wakeTmuxOut("list-panes", "-a", "-F", restorePanesFormat)
	if err != nil {
		return nil, err
	}
	bySession := map[string][]restorePane{}
	for _, p := range parseRestorePanes(out) {
		bySession[p.session] = append(bySession[p.session], p)
	}
	return bySession, nil
}

// restoreStarted reports whether one of a session's panes is running
// conversation id: claude itself, or the 1Password holder about to become it.
func restoreStarted(panes []restorePane, id string) bool {
	return slices.ContainsFunc(panes, func(p restorePane) bool { return p.live && strings.Contains(p.start, id) })
}

// swRestoreCheckCmd checks the logins of the sessions to restore. archive is
// the rest of the cluster: it is archived only once the check is back, so
// quitting the lobby meanwhile leaves the offer whole.
func swRestoreCheckCmd(sel []lostSession, cfg ClaudeConfig, archive []loadedRecord, cutoff int64) tea.Cmd {
	return func() tea.Msg {
		ready, held := restoreCheckFn(context.Background(), sel, cfg)
		for _, r := range archive {
			archiveRestoreRecord(r, cutoff)
		}
		for _, h := range held {
			copyRestoreRecord(h.lost.loadedRecord, cutoff)
		}
		return swRestoreCheckMsg{ready: ready, held: held}
	}
}

// runningIn reports whether session name's own claude is on conversation id
// already. An error is why it must not be resumed: another session's is, or
// tmux did not answer. They are the launcher's reasons, for the respawn that
// does not go through it.
func runningIn(name, id string) (bool, error) {
	holder, err := liveHolderFn(id, "")
	switch {
	case err != nil:
		return false, errors.New("couldn't check whether its conversation is open in another session (tmux did not answer); not resuming it")
	case holder != "" && holder != name:
		return false, fmt.Errorf("its conversation is open in session %s; not resuming it a second time", holder)
	}
	if holder == "" {
		return false, nil
	}
	// Its record alone does not say its claude is up: the failed restore put
	// that back itself.
	mapped, err := paneMapHolderFn(id)
	return err == nil && mapped == name, nil
}

// respawnDeadPane runs a dead pane's command again, without -k so nothing is
// killed. Like the launcher's tmux_fork, it tries again on `fork failed`, and
// its error is tmux's own last line.
func respawnDeadPane(pane string) error {
	for attempt := 1; ; attempt++ {
		_, err := wakeTmuxOut("respawn-pane", "-t", pane)
		noteTmuxWrite()
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return err
		}
		if detail := swLastLine(string(exit.Stderr)); detail != "" {
			err = errors.New(detail)
		}
		if attempt == 5 || !strings.Contains(string(exit.Stderr), "fork failed") {
			return err
		}
		time.Sleep(restoreTmuxDelay)
	}
}

// swRestoreOneCmd relaunches one session, archiving its record first: the new
// session's head writes the same file. A failed launch puts it back.
func swRestoreOneCmd(l lostSession, cfg ClaudeConfig, cutoff int64) tea.Cmd {
	return func() tea.Msg {
		name := l.Rec.SessionName
		args, err := restoreArgs(l, cfg, dirExists)
		if err != nil {
			gone := restoreRefusedForGood(err)
			if gone {
				archiveRestoreRecord(l.loadedRecord, cutoff)
			}
			return swRestoreStepMsg{name: name, err: err, gone: gone}
		}
		// On a retry the session may be up. Running after all: it is restored.
		// Its claude dead: that pane runs again. An unreadable listing goes on
		// to the launcher, which refuses a name in use.
		all, _ := restorePanes()
		panes := all[name]
		running := restoreStarted(panes, l.Rec.SessionID)
		dead := slices.IndexFunc(panes, func(p restorePane) bool { return p.dead && strings.Contains(p.start, l.Rec.SessionID) })
		if !running && dead >= 0 {
			if running, err = runningIn(name, l.Rec.SessionID); err != nil {
				return swRestoreStepMsg{name: name, err: err}
			}
		}
		if !running {
			archiveRestoreRecord(l.loadedRecord, cutoff)
			if dead >= 0 {
				err = respawnDeadPane(panes[dead].id)
			} else {
				err = wakeLaunch(args)
			}
			if err != nil {
				unarchiveRestoreRecord(l.loadedRecord, cutoff)
				return swRestoreStepMsg{name: name, err: err}
			}
		}
		if l.Rec.Deferred {
			// The defer mark died with the old tmux server; put it back on
			// the relaunched session. One found running may have its own.
			var mark string
			if running {
				mark, err = wakeTmuxOut("display-message", "-p", "-t", name+":", deferMarkFormat())
			}
			if err == nil && !isDeferValue(parseDeferMark(mark).Raw) {
				err = wakeTmuxRun(deferRestoreArgs(name, l.Rec))
			}
			if err != nil {
				return swRestoreStepMsg{name: name, err: fmt.Errorf("restored, but defer not reapplied: %w", err), live: true}
			}
		}
		return swRestoreStepMsg{name: name}
	}
}

// swRestoreConfirmCmd checks, after a wait, that each launched session's
// claude is running, and puts the record of one that is not back on offer. A
// listing that keeps failing says nothing, so they all count as started. So
// does a session the user has closed since the pass began, at since.
func swRestoreConfirmCmd(launched []lostSession, cutoff int64, since time.Time) tea.Cmd {
	return func() tea.Msg {
		time.Sleep(restoreConfirmWait)
		panes, err := restorePanes()
		for i := 0; err != nil && i < 2; i++ {
			time.Sleep(restoreTmuxDelay)
			panes, err = restorePanes()
		}
		if err != nil {
			return swRestoreConfirmMsg{}
		}
		var missing []string
		for _, l := range launched {
			name, id := l.Rec.SessionName, l.Rec.SessionID
			if restoreStarted(panes[name], id) || closedSince(id, since) {
				continue
			}
			// Resumed by hand in another of its panes.
			if running, _ := runningIn(name, id); running {
				continue
			}
			unarchiveRestoreRecord(l.loadedRecord, cutoff)
			missing = append(missing, name)
		}
		return swRestoreConfirmMsg{missing: missing}
	}
}

// closedSince reports whether session id was ended on purpose at or after t.
func closedSince(id string, t time.Time) bool {
	data, err := os.ReadFile(closedRecordFile(closedDirFn(), id))
	var r sessionRecord
	return err == nil && json.Unmarshal(data, &r) == nil && r.ClosedAt >= t.Unix()
}

// deferRestoreArgs is the tmux argv that puts a record's defer mark back on the
// relaunched session name. The trailing colon makes tmux resolve a session.
func deferRestoreArgs(name string, rec sessionRecord) []string {
	value := deferOnValue
	if rec.DeferWait {
		value = deferWaitValue
	}
	if rec.DeferEvent != "" {
		return deferEventArgs(name+":", value, rec.DeferReason, deferEvent{Name: rec.DeferEvent, Since: rec.DeferEventSince})
	}
	return deferValueArgs(name+":", true, value, rec.DeferReason)
}

// relinkArgs builds one tmux argv per restored child whose recorded parent
// was also restored and is live in created (name -> #{session_created}). The
// launcher stamps no parent on -N launches, so the links a reboot erased are
// rebuilt here, after the batch: a child may relaunch before its parent, and
// the parent's creation time is only known once it exists.
func relinkArgs(restored []lostSession, created map[string]int64) [][]string {
	names := make(map[string]bool, len(restored))
	for _, l := range restored {
		names[l.Rec.SessionName] = true
	}
	var out [][]string
	for _, l := range restored {
		child, parent := l.Rec.SessionName, l.Rec.Parent
		if parent == "" || !names[parent] {
			continue
		}
		if _, ok := created[child]; !ok {
			continue // closed since: tmux would resolve its name by prefix
		}
		c, ok := created[parent]
		if !ok {
			continue
		}
		out = append(out, []string{
			"set-option", "-t", child + ":", parentOption, parent, ";",
			"set-option", "-t", child + ":", parentCreatedOption, strconv.FormatInt(c, 10)})
	}
	return out
}

// deferRelinkArgs builds one tmux argv per restored deferred child whose
// recorded blocker was also restored and is live in created. After a reboot
// every blocker is momentarily absent, so a link to a session that was not
// restored is dropped (the defer stays plain, as restore already set it)
// rather than left to be read as "every blocker closed". The seen flag is
// never restored, for the same reason: a blocker the reboot interrupted may
// come back at an idle prompt, so it must be seen working again before it
// can read as finished. The relink is best-effort like relinkArgs; if it
// fails the defer stays a plain one, and the head's next record write drops
// the persisted link.
//
// A blocker that is asleep (asleep, from the sleep records) did not die in
// the reboot: it had no tmux session to lose, and its record keeps its
// stamp. A link to it is kept with that stamp, so the sleeper's wake relinks
// the waiter like any other.
func deferRelinkArgs(restored []lostSession, created map[string]int64, asleep sleepingSet) [][]string {
	names := make(map[string]bool, len(restored))
	for _, l := range restored {
		names[l.Rec.SessionName] = true
	}
	var out [][]string
	for _, l := range restored {
		child, on := l.Rec.SessionName, l.Rec.DeferOn
		if !l.Rec.Deferred || on == "" {
			continue
		}
		if _, ok := created[child]; !ok {
			continue // as in relinkArgs
		}
		var stamp string
		if names[on] {
			c, ok := created[on]
			if !ok {
				continue
			}
			stamp = strconv.FormatInt(c, 10)
		} else if c, ok := asleep[on]; ok && c != "" && c != "0" {
			stamp = c
		} else {
			continue
		}
		out = append(out, []string{
			"set-option", "-t", child + ":", deferOnOption, on, ";",
			"set-option", "-t", child + ":", deferOnCreatedOption, stamp})
	}
	return out
}

// relinkRestoredSleepRecords is deferRelinkArgs for the sleepers: a sleeper
// linked to a session the reboot killed and restore relaunched is moved onto
// its new stamp, unseen (it must be seen working again, as for a live
// waiter). The old stamp is not checked: it named the session before the
// reboot, and the name is all a restore can match on, as relinkArgs does.
// It returns how many records failed to write.
func relinkRestoredSleepRecords(dir string, restored []lostSession, created map[string]int64) (failed int) {
	names := make(map[string]bool, len(restored))
	for _, l := range restored {
		names[l.Rec.SessionName] = true
	}
	for _, r := range readSleepRecords(dir) {
		if r.DeferOn == "" || r.DeferOn == r.SessionName || !names[r.DeferOn] {
			continue
		}
		c, ok := created[r.DeferOn]
		if !ok {
			continue
		}
		r.DeferOnCreated = strconv.FormatInt(c, 10)
		r.DeferOnSeen = false
		if writeSleepRecord(dir, r) != nil {
			failed++
		}
	}
	return failed
}

// parseSessionCreated reads "#{session_name}\t#{session_created}" lines.
func parseSessionCreated(out string) map[string]int64 {
	created := map[string]int64{}
	for _, line := range strings.Split(out, "\n") {
		name, ts, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if v, err := strconv.ParseInt(strings.TrimSpace(ts), 10, 64); err == nil {
			created[name] = v
		}
	}
	return created
}

// swRelinkCmd re-stamps handoff parent links and defer links on the sessions
// a pass restored, from one listing of their new creation times, and moves the
// sleepers linked to one of them onto its new stamp. earlier is what previous
// passes restored: a parent or blocker may be among them, but they are not
// stamped again. Best-effort: a failure leaves a child unlinked (it shows as a
// root, or its defer stays a plain one), which is not worth failing the
// restore over.
func swRelinkCmd(restored, earlier []lostSession) tea.Cmd {
	return func() tea.Msg {
		out, err := wakeTmuxOut("list-sessions", "-F", "#{session_name}\t#{session_created}")
		if err != nil {
			return nil
		}
		created := parseSessionCreated(out)
		// As in reopenRestamp, a record-less member can only be linked to.
		set := slices.Clone(restored)
		for _, l := range earlier {
			set = append(set, lostSession{loadedRecord: loadedRecord{Rec: sessionRecord{SessionName: l.Rec.SessionName}}})
		}
		for _, args := range relinkArgs(set, created) {
			_ = wakeTmuxRun(args)
		}
		for _, args := range deferRelinkArgs(set, created, sleepingSetOf(readSleepRecords(sleepDirFn()))) {
			_ = wakeTmuxRun(args)
		}
		relinkRestoredSleepRecords(sleepDirFn(), restored, created)
		return nil
	}
}

// startRestore starts restoring the selected sessions, for good: the rest of
// the cluster is archived. With nothing selected it dismisses the offer.
func (m *swModel) startRestore() tea.Cmd {
	o := m.restore
	sel := o.selected()
	if len(sel) == 0 {
		return m.dismissRestore()
	}
	chosen := make(map[string]bool, len(sel))
	for _, l := range sel {
		chosen[l.Path] = true
	}
	var rest []loadedRecord
	for _, r := range o.cluster {
		if !chosen[r.Path] {
			rest = append(rest, r)
		}
	}
	o.picking = false
	o.lost, o.total = sel, len(sel)
	return m.checkRestore(rest)
}

// checkRestore starts a pass over what is left, with the login check. archive
// is passed to swRestoreCheckCmd.
func (m *swModel) checkRestore(archive []loadedRecord) tea.Cmd {
	o := m.restore
	o.busy, o.phase = true, restoreChecking
	o.held, o.failed = nil, nil
	o.done, o.prior, o.started = 0, len(o.restored), time.Now()
	return swRestoreCheckCmd(o.left(), m.claude, archive, o.cutoff)
}

// nextRestore launches the next session of the pass, then confirms them.
func (m *swModel) nextRestore() tea.Cmd {
	o := m.restore
	if len(o.queue) > 0 {
		next := o.queue[0]
		o.queue = o.queue[1:]
		o.phase = restoreLaunching
		return swRestoreOneCmd(next, m.claude, o.cutoff)
	}
	if launched := o.restored[o.prior:]; len(launched) > 0 {
		o.phase = restoreConfirming
		return swRestoreConfirmCmd(slices.Clone(launched), o.cutoff, o.started)
	}
	return m.finishRestore()
}

// restoreStepped takes one launch's outcome.
func (m *swModel) restoreStepped(msg swRestoreStepMsg) tea.Cmd {
	o := m.restore
	if msg.err != nil {
		o.failed = append(o.failed, msg.name+": "+msg.err.Error())
	}
	if msg.gone {
		if o.dropped == nil {
			o.dropped = map[string]bool{}
		}
		o.dropped[msg.name] = true
	}
	if msg.err == nil || msg.live {
		for _, l := range o.lost {
			if l.Rec.SessionName == msg.name {
				o.restored = append(o.restored, l)
				break
			}
		}
	}
	o.done++
	return m.nextRestore()
}

// restoreConfirmed moves the sessions whose claude is not running to failed.
func (m *swModel) restoreConfirmed(missing []string) tea.Cmd {
	o := m.restore
	for _, name := range missing {
		o.restored = slices.DeleteFunc(o.restored, func(l lostSession) bool { return l.Rec.SessionName == name })
		// Not "restored, but defer not reapplied" as well.
		o.failed = slices.DeleteFunc(o.failed, func(f string) bool { return strings.HasPrefix(f, name+": ") })
		o.failed = append(o.failed, name+": claude did not start")
	}
	return m.finishRestore()
}

// finishRestore ends a pass: the strip goes away unless it has something to
// say, and what the pass restored is relinked.
func (m *swModel) finishRestore() tea.Cmd {
	o := m.restore
	o.busy = false
	if len(o.held) == 0 && len(o.failed) == 0 {
		m.restore = nil
	}
	if m.pal.active() {
		m.palReselect() // its choices are rows
	}
	if len(o.restored) == o.prior {
		return nil
	}
	return swRelinkCmd(slices.Clone(o.restored[o.prior:]), slices.Clone(o.restored[:o.prior]))
}

// dismissRestore takes the strip away and archives what it offered.
func (m *swModel) dismissRestore() tea.Cmd {
	o, archive := m.restore, m.restoreArchive
	m.restore = nil
	return func() tea.Msg {
		archive(o)
		return nil
	}
}

// restoreHeldText counts the held sessions and says how to fix each account.
func restoreHeldText(held []heldSession) string {
	var accounts []string
	for _, h := range held {
		text := fmt.Sprintf("%s %s, run: ondeck-head account login %s", h.account, h.why, h.account)
		if !slices.Contains(accounts, text) {
			accounts = append(accounts, text)
		}
	}
	return fmt.Sprintf("%d held: %s", len(held), strings.Join(accounts, "; "))
}

// swRestoreStripText is the one-line strip above the fleet list.
func swRestoreStripText(o *swRestoreOffer) string {
	switch {
	case o.busy && o.phase == restoreChecking:
		return "⏻ checking logins…"
	case o.busy && o.phase == restoreConfirming:
		return "⏻ checking they started…"
	case o.busy:
		return fmt.Sprintf("⏻ restoring %d/%d…", o.done+1, o.done+1+len(o.queue))
	case o.total > 0:
		left := len(o.left())
		parts := []string{fmt.Sprintf("⏻ restored %d/%d", o.total-left-len(o.dropped), o.total)}
		// The keys come before the details: the row is clipped at the width.
		if left > 0 {
			parts = append(parts, "r ↵ retry")
		}
		parts = append(parts, "x ↵ dismiss")
		if len(o.held) > 0 {
			parts = append(parts, restoreHeldText(o.held))
		}
		if len(o.failed) > 0 {
			parts = append(parts, "failed: "+strings.Join(o.failed, ", "))
		}
		return strings.Join(parts, " · ")
	}
	n := len(o.lost)
	noun := "sessions were"
	if n == 1 {
		noun = "session was"
	}
	when := time.Unix(o.newest, 0).Format("Jan 2 15:04")
	return fmt.Sprintf("⏻ %d %s running before the reboot (%s) · r ↵ restore all · s ↵ select · x ↵ dismiss", n, noun, when)
}

// swRestorePickerLines renders the checklist, one line per lost session.
func swRestorePickerLines(o *swRestoreOffer, now time.Time, width int) []string {
	lines := []string{"restore which sessions?  space toggle · enter restore · esc back"}
	for i, l := range o.lost {
		cur := "  "
		if i == o.cursor {
			cur = "▸ "
		}
		box := "[ ]"
		if i < len(o.checked) && o.checked[i] {
			box = "[x]"
		}
		age := formatDuration(now.Sub(time.Unix(l.Rec.LastSeen, 0)))
		line := fmt.Sprintf("%s%s %s  %s  %s", cur, box, l.Rec.SessionName, age, l.Rec.Topic)
		if l.Interrupted {
			line += "  ⚡ interrupted"
		}
		if width > 0 {
			line = clipLine(line, width)
		}
		lines = append(lines, line)
	}
	return lines
}
