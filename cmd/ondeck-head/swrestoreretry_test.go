package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// restoreWorld fakes everything a restore touches: the login check, the
// launcher and tmux. Records live in a temp dir.
type restoreWorld struct {
	t   *testing.T
	dir string

	held      map[string]string // session name -> why its account holds it
	launchErr map[string]string // session name -> the launcher's message
	noStart   map[string]bool   // launched, but its claude is not running
	onLaunch  func(name string)
	panes     []string // extra list-panes lines
	panesErr  error
	panesFail int    // that many listings fail first
	holder    string // the session liveHolderFn finds the conversation in
	mapped    string // the session paneMapHolderFn finds it in
	holderErr error
	mark      string // the session's defer mark
	forkFails int    // that many respawns say fork failed
	respawn   func() error

	checked  [][]string // the names of each check
	launched []string
	onDisk   []bool   // whether the launched session's record was still there
	ran      []string // tmux writes
}

func newRestoreWorld(t *testing.T) *restoreWorld {
	t.Helper()
	w := &restoreWorld{t: t, dir: t.TempDir(), held: map[string]string{}, launchErr: map[string]string{}, noStart: map[string]bool{}}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir()) // nothing real can run
	useSleepDir(t)
	oldCheck, oldWait, oldLaunch, oldOut, oldRun := restoreCheckFn, restoreConfirmWait, wakeLaunch, wakeTmuxOut, wakeTmuxRun
	oldDelay, oldHolder, oldMapped, oldClosed := restoreTmuxDelay, liveHolderFn, paneMapHolderFn, closedDirFn
	restoreTmuxDelay = 0
	liveHolderFn = func(id, self string) (string, error) { return w.holder, w.holderErr }
	paneMapHolderFn = func(string) (string, error) { return w.mapped, w.holderErr }
	closed := t.TempDir()
	closedDirFn = func() string { return closed }
	t.Cleanup(func() {
		restoreTmuxDelay, liveHolderFn, paneMapHolderFn, closedDirFn = oldDelay, oldHolder, oldMapped, oldClosed
		restoreCheckFn, restoreConfirmWait, wakeLaunch, wakeTmuxOut, wakeTmuxRun = oldCheck, oldWait, oldLaunch, oldOut, oldRun
	})
	restoreConfirmWait = 0
	restoreCheckFn = func(_ context.Context, sel []lostSession, _ ClaudeConfig) (ready []lostSession, held []heldSession) {
		var names []string
		for _, l := range sel {
			names = append(names, l.Rec.SessionName)
			if why := w.held[l.Rec.SessionName]; why != "" {
				held = append(held, heldSession{lost: l, account: l.Rec.Account, why: why})
			} else {
				ready = append(ready, l)
			}
		}
		w.checked = append(w.checked, names)
		return ready, held
	}
	wakeLaunch = func(args []string) error {
		name := args[slices.Index(args, "-N")+1]
		w.launched = append(w.launched, name)
		w.onDisk = append(w.onDisk, w.has(name))
		if w.onLaunch != nil {
			w.onLaunch(name)
		}
		if msg := w.launchErr[name]; msg != "" {
			return errors.New(msg)
		}
		if !w.noStart[name] {
			w.panes = append(w.panes, "%1\t0\t42\t"+name+"\t\"exec claude --resume id-"+name+"\"")
		}
		return nil
	}
	wakeTmuxOut = func(args ...string) (string, error) {
		switch args[0] {
		case "list-panes":
			if w.panesFail > 0 {
				w.panesFail--
				return "", errors.New("timeout")
			}
			return strings.Join(w.panes, "\n") + "\n", w.panesErr
		case "list-sessions":
			return "a\t100\nb\t200\nc\t300\n", nil
		}
		if args[0] == "display-message" {
			return w.mark + "\n", nil
		}
		if args[0] == "respawn-pane" {
			w.ran = append(w.ran, strings.Join(args, " "))
			if w.forkFails > 0 {
				w.forkFails--
				return "", &exec.ExitError{Stderr: []byte("respawn pane failed: fork failed: Device not configured\n")}
			}
			return "", w.respawn()
		}
		t.Errorf("unexpected tmux %v", args)
		return "", errors.New("unexpected")
	}
	wakeTmuxRun = func(args []string) error {
		w.ran = append(w.ran, strings.Join(args, " "))
		return nil
	}
	return w
}

// record writes name's record and returns it as an offered session.
func (w *restoreWorld) record(name, account string) lostSession {
	w.t.Helper()
	rec := sessionRecord{SessionName: name, SessionID: "id-" + name, LaunchDir: w.dir, Account: account, LastSeen: 50}
	if err := writeSessionRecord(w.dir, rec); err != nil {
		w.t.Fatal(err)
	}
	return lostSession{loadedRecord: loadedRecord{Path: sessionRecordFile(w.dir, name), Rec: rec}}
}

func (w *restoreWorld) has(name string) bool { return fileExists(sessionRecordFile(w.dir, name)) }

func (w *restoreWorld) archived(name string) bool {
	return fileExists(sessionRecordFile(filepath.Join(w.dir, "restored-77"), name))
}

func (w *restoreWorld) model(lost []lostSession, others ...lostSession) swModel {
	m := newSwModel("%0")
	o := &swRestoreOffer{lost: lost, cutoff: 77}
	for _, l := range append(slices.Clone(lost), others...) {
		o.cluster = append(o.cluster, l.loadedRecord)
	}
	m.restore = o
	return m
}

// drive runs cmd and everything it leads to, returning the strip's text at
// each step.
func (w *restoreWorld) drive(m swModel, cmd tea.Cmd) (swModel, []string) {
	w.t.Helper()
	var strips []string
	for range 50 {
		if cmd == nil {
			return m, strips
		}
		if m.restore != nil {
			strips = append(strips, swRestoreStripText(m.restore))
		}
		msg := cmd()
		if msg == nil {
			return m, strips
		}
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(swModel)
	}
	w.t.Fatal("the restore never ended")
	return m, nil
}

func (w *restoreWorld) act(m swModel, kind switcherActionKind) (swModel, []string) {
	w.t.Helper()
	cmd := m.palRestore(kind)
	return w.drive(m, cmd)
}

const otherLogin = "is signed in to a different Claude login"

func TestRestoreLaunchesOnlyReadySessions(t *testing.T) {
	w := newRestoreWorld(t)
	w.held["b"] = otherLogin
	m := w.model([]lostSession{w.record("a", "work"), w.record("b", "home"), w.record("c", "work")}, w.record("dup", "work"))

	cmd := m.palRestore(swActRestoreAll)
	if !m.restore.busy || !w.has("dup") || !w.has("a") {
		t.Fatal("nothing may be archived before the check returns")
	}
	m, strips := w.drive(m, cmd)
	if want := []string{"a", "c"}; !reflect.DeepEqual(w.launched, want) {
		t.Fatalf("launched %v, want %v", w.launched, want)
	}
	if want := []bool{false, false}; !reflect.DeepEqual(w.onDisk, want) {
		t.Errorf("records still there at launch: %v", w.onDisk)
	}
	if !w.archived("a") || !w.archived("c") || !w.archived("dup") || !w.archived("b") || !w.has("b") {
		t.Error("want a, c and the duplicate archived, and b copied but left on offer")
	}
	if want := []string{"⏻ checking logins…", "⏻ restoring 1/2…", "⏻ restoring 2/2…", "⏻ checking they started…"}; !reflect.DeepEqual(strips[:4], want) {
		t.Errorf("strips %q, want %q", strips, want)
	}
	want := "⏻ restored 2/3 · r ↵ retry · x ↵ dismiss · 1 held: home is signed in to a different Claude login, run: ondeck-head account login home"
	if m.restore == nil || m.restore.busy || swRestoreStripText(m.restore) != want {
		t.Fatalf("strip after: %+v", m.restore)
	}
	// A restarted lobby offers the held session again, and only it.
	if lost, _, _ := selectLost(readSessionRecords(w.dir), 77, nil, nil, nil); len(lost) != 1 || lost[0].Rec.SessionName != "b" {
		t.Errorf("offered again: %+v", lost)
	}
}

func TestRestoreWithNothingReady(t *testing.T) {
	w := newRestoreWorld(t)
	w.held["a"] = "is not signed in"
	m, _ := w.act(w.model([]lostSession{w.record("a", "work")}), swActRestoreAll)
	if len(w.launched) != 0 || len(w.ran) != 0 {
		t.Errorf("launched %v, ran %v", w.launched, w.ran)
	}
	if m.restore == nil || m.restore.busy || !strings.HasPrefix(swRestoreStripText(m.restore), "⏻ restored 0/1 · r ↵ retry · x ↵ dismiss · 1 held: work is not signed in, run: ") {
		t.Errorf("strip: %+v", m.restore)
	}
}

func TestRestoreArchivesUncheckedSessions(t *testing.T) {
	w := newRestoreWorld(t)
	m := w.model([]lostSession{w.record("a", ""), w.record("b", "")})
	m.restore.startPicking()
	m.restore.toggle()
	cmd := m.startRestore()
	m, _ = w.drive(m, cmd)
	if want := []string{"b"}; !reflect.DeepEqual(w.launched, want) || !w.archived("a") || m.restore != nil {
		t.Errorf("launched %v, a archived %v, restore %+v", w.launched, w.archived("a"), m.restore)
	}
}

func TestRestoreFailedLaunchPutsRecordBack(t *testing.T) {
	w := newRestoreWorld(t)
	w.launchErr["a"] = "fork failed"
	m, _ := w.act(w.model([]lostSession{w.record("a", "work")}), swActRestoreAll)
	if !w.has("a") || w.archived("a") {
		t.Error("the failed session's record was not put back")
	}
	if want := "⏻ restored 0/1 · r ↵ retry · x ↵ dismiss · failed: a: fork failed"; m.restore == nil || swRestoreStripText(m.restore) != want {
		t.Errorf("strip: %+v", m.restore)
	}
}

// A new session that has taken the name keeps its record: it is neither
// archived nor overwritten by the one put back.
func TestRestoreLeavesANewSessionsRecord(t *testing.T) {
	taken := sessionRecord{SessionName: "a", SessionID: "new", LastSeen: 90}
	check := func(w *restoreWorld, when string) {
		t.Helper()
		got := readSessionRecords(w.dir)
		if len(got) != 1 || got[0].Rec.SessionID != "new" {
			t.Errorf("%s: records = %+v, want the new session's", when, got)
		}
	}
	w := newRestoreWorld(t)
	w.launchErr["a"] = "session a already exists"
	m := w.model([]lostSession{w.record("a", "work")})
	_ = writeSessionRecord(w.dir, taken)
	m, _ = w.act(m, swActRestoreAll)
	check(w, "taken before the launch")
	if m.restore == nil || !strings.Contains(swRestoreStripText(m.restore), "a: session a already exists") {
		t.Errorf("strip: %+v", m.restore)
	}
	_, _ = w.act(m, swActRestoreDismiss)
	check(w, "after dismiss")

	w = newRestoreWorld(t)
	w.launchErr["a"] = "boom"
	w.onLaunch = func(string) { _ = writeSessionRecord(w.dir, taken) }
	_, _ = w.act(w.model([]lostSession{w.record("a", "work")}), swActRestoreAll)
	check(w, "taken during the launch")
}

func TestRestoreStarted(t *testing.T) {
	const id = "id-a"
	for _, c := range []struct {
		name, line string
		want       bool
	}{
		{"claude", "%1\t0\t42\ta\t\"exec claude --resume id-a -n a\"", true},
		{"1Password holder", "%1\t0\t42\ta\t\"exec ondeck-head boot --project a -- claude --resume id-a\"", true},
		{"a tab in the command", "%1\t0\t42\ta\texec claude --resume id-a\tx", true},
		{"dead", "%1\t1\t42\ta\t\"exec claude --resume id-a\"", false},
		{"no pid", "%1\t0\t\ta\t\"exec claude --resume id-a\"", false},
		{"zero pid", "%1\t0\t0\ta\t\"exec claude --resume id-a\"", false},
		{"shell", "%1\t0\t42\ta\t", false},
		{"head", "%1\t0\t42\ta\t\"exec /bin/ondeck-head\"", false},
		{"another conversation", "%1\t0\t42\ta\t\"exec claude --resume id-b\"", false},
	} {
		if got := restoreStarted(parseRestorePanes(c.line+"\n"), id); got != c.want {
			t.Errorf("%s: started = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRestoreUnconfirmedSessionFails(t *testing.T) {
	w := newRestoreWorld(t)
	w.noStart["b"] = true
	// Another session running b's conversation is not b.
	w.panes = []string{"%8\t0\t42\tz\t\"exec claude --resume id-b\""}
	m, _ := w.act(w.model([]lostSession{w.record("a", ""), w.record("b", "")}), swActRestoreAll)
	if want := "⏻ restored 1/2 · r ↵ retry · x ↵ dismiss · failed: b: claude did not start"; m.restore == nil || swRestoreStripText(m.restore) != want {
		t.Fatalf("strip: %+v", m.restore)
	}
	if !w.has("b") || w.has("a") {
		t.Error("want b's record put back and a's archived")
	}
}

func TestRestoreUnreadablePanesCountAsStarted(t *testing.T) {
	w := newRestoreWorld(t)
	w.panesErr = errors.New("timeout")
	m, _ := w.act(w.model([]lostSession{w.record("a", "")}), swActRestoreAll)
	if m.restore != nil || !w.archived("a") {
		t.Errorf("restore = %+v, want it finished", m.restore)
	}
}

// Fixing one of two accounts: the retry restores its session, relinks it to a
// parent and a blocker from the first pass, and keeps holding the other.
func TestRestoreRetry(t *testing.T) {
	w := newRestoreWorld(t)
	w.held["b"], w.held["c"] = otherLogin, "is not signed in"
	a, b, c := w.record("a", "work"), w.record("b", "home"), w.record("c", "spare")
	a.Rec.Parent = "c" // earlier sessions are not restamped
	b.Rec.Parent, b.Rec.Deferred, b.Rec.DeferOn = "a", true, "a"
	m, _ := w.act(w.model([]lostSession{a, b, c}), swActRestoreAll)
	want := "⏻ restored 1/3 · r ↵ retry · x ↵ dismiss · 2 held: home is signed in to a different Claude login, run: ondeck-head account login home; spare is not signed in, run: ondeck-head account login spare"
	if got := swRestoreStripText(m.restore); got != want {
		t.Fatalf("strip %q, want %q", got, want)
	}

	delete(w.held, "b")
	w.ran = nil
	m, _ = w.act(m, swActRestoreRetry)
	if want := [][]string{{"a", "b", "c"}, {"b", "c"}}; !reflect.DeepEqual(w.checked, want) {
		t.Errorf("checked %v, want %v", w.checked, want)
	}
	if want := []string{"a", "b"}; !reflect.DeepEqual(w.launched, want) {
		t.Errorf("launched %v, want %v", w.launched, want)
	}
	if got := swRestoreStripText(m.restore); !strings.HasPrefix(got, "⏻ restored 2/3 · r ↵ retry · x ↵ dismiss · 1 held: spare ") {
		t.Errorf("strip %q", got)
	}
	ran := strings.Join(w.ran, "\n")
	for _, link := range []string{
		"set-option -t b: " + parentOption + " a ; set-option -t b: " + parentCreatedOption + " 100",
		"set-option -t b: " + deferOnOption + " a ; set-option -t b: " + deferOnCreatedOption + " 100",
	} {
		if !strings.Contains(ran, link) {
			t.Errorf("no %q in\n%s", link, ran)
		}
	}
	if strings.Contains(ran, "-t a:") {
		t.Errorf("a was restamped:\n%s", ran)
	}

	delete(w.held, "c")
	if m, _ = w.act(m, swActRestoreRetry); m.restore != nil {
		t.Errorf("everything restored, strip still up: %+v", m.restore)
	}
}

// A session whose claude died is run again in its own pane, never ended.
func TestRestoreRetryRespawnsDeadPane(t *testing.T) {
	w := newRestoreWorld(t)
	w.noStart["a"] = true
	m, _ := w.act(w.model([]lostSession{w.record("a", "")}), swActRestoreAll)
	w.launched = nil
	w.panes = []string{
		"%6\t1\t42\tz\t\"exec claude --resume id-a\"",
		"%7\t1\t42\ta\t\"exec claude --resume id-a\"",
	}
	w.respawn = func() error {
		w.panes = []string{"%7\t0\t43\ta\t\"exec claude --resume id-a\""}
		return nil
	}
	w.forkFails = 4 // a passing refusal, as in the launcher
	m, _ = w.act(m, swActRestoreRetry)
	if len(w.launched) != 0 || len(w.ran) < 5 || w.ran[4] != "respawn-pane -t %7" {
		t.Errorf("launched %v, ran %v", w.launched, w.ran)
	}
	if m.restore != nil {
		t.Errorf("restore = %+v, want it finished", m.restore)
	}
}

// A session that came up after all (a slow start, or by hand) is restored,
// not launched a second time.
func TestRestoreRetryFindsItRunning(t *testing.T) {
	w := newRestoreWorld(t)
	w.noStart["a"] = true
	m, _ := w.act(w.model([]lostSession{w.record("a", "")}), swActRestoreAll)
	w.launched, w.ran = nil, nil
	w.panes = []string{"%7\t0\t42\ta\t\"exec claude --resume id-a\""}
	m, _ = w.act(m, swActRestoreRetry)
	if len(w.launched) != 0 || len(w.ran) != 0 || m.restore != nil {
		t.Errorf("launched %v, ran %v, restore %+v", w.launched, w.ran, m.restore)
	}
}

func TestRestoreDismissArchivesWhatIsLeft(t *testing.T) {
	w := newRestoreWorld(t)
	w.held["b"], w.launchErr["c"] = otherLogin, "boom"
	m, _ := w.act(w.model([]lostSession{w.record("a", "work"), w.record("b", "home"), w.record("c", "work")}), swActRestoreAll)
	// a's new head has written its record: the same conversation, live.
	_ = w.record("a", "work")
	m, _ = w.act(m, swActRestoreDismiss)
	if m.restore != nil || !w.archived("b") || !w.archived("c") || w.has("b") || w.has("c") {
		t.Error("want b and c archived and the strip gone")
	}
	if !w.has("a") {
		t.Error("the restored session's live record was archived")
	}
}

// Only a defer mark left to complain about: nothing to retry.
func TestRestoreNothingLeftToRetry(t *testing.T) {
	w := newRestoreWorld(t)
	a := w.record("a", "")
	a.Rec.Deferred = true
	wakeTmuxRun = func([]string) error { return errors.New("boom") }
	m, _ := w.act(w.model([]lostSession{a}), swActRestoreAll)
	if want := "⏻ restored 1/1 · x ↵ dismiss · failed: a: restored, but defer not reapplied: boom"; m.restore == nil || swRestoreStripText(m.restore) != want {
		t.Fatalf("strip: %+v", m.restore)
	}
	if acts := m.palRestoreActions(); len(acts) != 1 || acts[0].kind != swActRestoreDismiss {
		t.Errorf("actions = %+v, want only Dismiss", acts)
	}
}

func TestSwRestoreHeldText(t *testing.T) {
	o := &swRestoreOffer{total: 32}
	for i := range 32 {
		l := lostRec("s"+string(rune('A'+i)), "x", "/p", "", 1, false)
		o.lost = append(o.lost, l)
		if i < 6 {
			o.restored = append(o.restored, l)
		} else {
			o.held = append(o.held, heldSession{lost: l, account: "home", why: otherLogin})
		}
	}
	want := "⏻ restored 6/32 · r ↵ retry · x ↵ dismiss · 26 held: home is signed in to a different Claude login, run: ondeck-head account login home"
	if got := swRestoreStripText(o); got != want {
		t.Errorf("strip %q, want %q", got, want)
	}
	o.failed = []string{"sB: boom"}
	want += " · failed: sB: boom"
	if got := swRestoreStripText(o); got != want {
		t.Errorf("strip %q, want %q", got, want)
	}
}

// deadPane is a finished restore whose session a sits with its claude dead.
func (w *restoreWorld) deadPane(a lostSession) swModel {
	w.t.Helper()
	w.noStart["a"] = true
	m, _ := w.act(w.model([]lostSession{a}), swActRestoreAll)
	w.launched, w.ran = nil, nil
	w.panes = []string{"%7\t1\t42\ta\t\"exec claude --resume id-a\""}
	w.respawn = func() error { return nil }
	return m
}

// Respawning a pane skips the launcher, so it asks what the launcher asks: is
// the conversation running already?
func TestRestoreRespawnAsksWhoHoldsTheConversation(t *testing.T) {
	for _, c := range []struct {
		name, holder string
		err          error
		strip        string
	}{
		{"another session", "z", nil, "a: its conversation is open in session z; not resuming it a second time"},
		{"no answer", "", errors.New("timeout"), "a: couldn't check whether its conversation is open in another session (tmux did not answer); not resuming it"},
	} {
		w := newRestoreWorld(t)
		m := w.deadPane(w.record("a", ""))
		w.holder, w.holderErr = c.holder, c.err
		m, _ = w.act(m, swActRestoreRetry)
		if len(w.ran) != 0 || len(w.launched) != 0 {
			t.Errorf("%s: ran %v, launched %v", c.name, w.ran, w.launched)
		}
		if m.restore == nil || !strings.HasSuffix(swRestoreStripText(m.restore), "failed: "+c.strip) {
			t.Errorf("%s: restore %+v", c.name, m.restore)
		}
	}

	// Its own claude, running in another pane of the session.
	w := newRestoreWorld(t)
	m := w.deadPane(w.record("a", ""))
	w.holder, w.mapped = "a", "a"
	if m, _ = w.act(m, swActRestoreRetry); len(w.ran) != 0 || m.restore != nil {
		t.Errorf("own session: ran %v, restore %+v", w.ran, m.restore)
	}

	// Only its record says so, which the failed restore itself put back: a node
	// program in its shell pane passes for claude there. Its claude is dead.
	w = newRestoreWorld(t)
	m = w.deadPane(w.record("a", ""))
	w.holder = "a"
	if m, _ = w.act(m, swActRestoreRetry); len(w.ran) != 1 || m.restore == nil {
		t.Errorf("own session by record: ran %v, restore %+v", w.ran, m.restore)
	}
}

func TestRestoreRespawnFailureSaysWhy(t *testing.T) {
	w := newRestoreWorld(t)
	m := w.deadPane(w.record("a", ""))
	w.respawn = func() error { return &exec.ExitError{Stderr: []byte("noise\ncan't find pane: %7\n")} }
	m, _ = w.act(m, swActRestoreRetry)
	if m.restore == nil || !strings.HasSuffix(swRestoreStripText(m.restore), "failed: a: can't find pane: %7") || len(w.ran) != 1 {
		t.Errorf("ran %v, restore %+v", w.ran, m.restore)
	}

	w.forkFails = 9
	w.ran = nil
	if m, _ = w.act(m, swActRestoreRetry); len(w.ran) != 5 || !strings.Contains(swRestoreStripText(m.restore), "fork failed") {
		t.Errorf("ran %v, restore %+v", w.ran, m.restore)
	}
}

// A session that can never be restored is archived, not offered again, and
// says why once.
func TestRestoreRefusedForGood(t *testing.T) {
	w := newRestoreWorld(t)
	gone, bad := w.record("a", ""), w.record("b", "")
	gone.Rec.LaunchDir = filepath.Join(w.dir, "nope")
	bad.Rec.SessionID = "not good"
	_ = writeSessionRecord(w.dir, bad.Rec)
	w.launchErr["c"] = "boom"
	m, _ := w.act(w.model([]lostSession{gone, bad, w.record("c", "")}), swActRestoreAll)
	want := "⏻ restored 0/3 · r ↵ retry · x ↵ dismiss · failed: a: launch dir gone, b: bad session id \"not good\", c: boom"
	if got := swRestoreStripText(m.restore); got != want {
		t.Errorf("strip %q, want %q", got, want)
	}
	if !w.archived("a") || !w.archived("b") || w.has("a") || w.has("b") {
		t.Error("the refused records were not archived")
	}
	m, _ = w.act(m, swActRestoreRetry)
	if got, want := swRestoreStripText(m.restore), "⏻ restored 0/3 · r ↵ retry · x ↵ dismiss · failed: c: boom"; got != want {
		t.Errorf("strip after retry %q, want %q", got, want)
	}

	w = newRestoreWorld(t)
	gone = w.record("a", "")
	gone.Rec.LaunchDir = filepath.Join(w.dir, "nope")
	m, _ = w.act(w.model([]lostSession{gone}), swActRestoreAll)
	if got, want := swRestoreStripText(m.restore), "⏻ restored 0/1 · x ↵ dismiss · failed: a: launch dir gone"; got != want {
		t.Errorf("strip %q, want %q", got, want)
	}
	if acts := m.palRestoreActions(); len(acts) != 1 {
		t.Errorf("actions = %+v, want only Dismiss", acts)
	}
}

// A launch that timed out left the session up without its defer mark.
func TestRestoreRunningSessionGetsItsDeferMark(t *testing.T) {
	for mark, want := range map[string]int{"": 1, deferWaitValue: 0} {
		w := newRestoreWorld(t)
		a := w.record("a", "")
		a.Rec.Deferred, a.Rec.DeferReason = true, "ci"
		w.panes = []string{"%7\t0\t42\ta\t\"exec claude --resume id-a\""}
		w.mark = mark
		m, _ := w.act(w.model([]lostSession{a}), swActRestoreAll)
		if len(w.ran) != want || m.restore != nil {
			t.Errorf("mark %q: ran %v, restore %+v", mark, w.ran, m.restore)
		}
	}
}

// A new session that reuses a held session's name replaces its record, so a
// copy is kept.
func TestRestoreHeldRecordIsCopied(t *testing.T) {
	w := newRestoreWorld(t)
	w.held["a"] = otherLogin
	m, _ := w.act(w.model([]lostSession{w.record("a", "work")}), swActRestoreAll)
	if !w.has("a") || !w.archived("a") {
		t.Fatal("want the held record on offer and copied")
	}
	live, _ := os.Stat(sessionRecordFile(w.dir, "a"))
	kept, _ := os.Stat(sessionRecordFile(filepath.Join(w.dir, "restored-77"), "a"))
	if os.SameFile(live, kept) {
		t.Error("the copy is a link")
	}
	m, _ = w.act(m, swActRestoreDismiss)
	if m.restore != nil || w.has("a") || !w.archived("a") {
		t.Error("dismissing did not archive over the copy")
	}
}

func TestRestoreConfirmListsAgain(t *testing.T) {
	w := newRestoreWorld(t)
	w.noStart["a"] = true
	w.onLaunch = func(string) { w.panesFail = 2 }
	m, _ := w.act(w.model([]lostSession{w.record("a", "")}), swActRestoreAll)
	if m.restore == nil || !strings.Contains(swRestoreStripText(m.restore), "claude did not start") {
		t.Errorf("restore = %+v, want the third listing believed", m.restore)
	}
}

func TestRestoreSessionClosedMeanwhile(t *testing.T) {
	for _, c := range []struct {
		name     string
		closedAt time.Time
		offered  bool
	}{
		{"during the pass", time.Now().Add(time.Minute), false},
		{"long before", time.Now().Add(-time.Hour), true},
	} {
		w := newRestoreWorld(t)
		w.noStart["a"] = true
		a := w.record("a", "")
		w.onLaunch = func(string) {
			rec := a.Rec
			rec.ClosedAt = c.closedAt.Unix()
			_ = writeSessionRecordAt(closedDirFn(), closedRecordFile(closedDirFn(), rec.SessionID), rec)
		}
		m, _ := w.act(w.model([]lostSession{a}), swActRestoreAll)
		if offered := m.restore != nil; offered != c.offered || w.has("a") != c.offered {
			t.Errorf("%s: offered %v, record back %v, want %v", c.name, offered, w.has("a"), c.offered)
		}
	}
}

// Stopping a launcher that ran out of time lets its EXIT trap end the session
// it had half built, and a child left holding stderr cannot block the lobby.
func TestLauncherStoppedByTimeoutCleansUp(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "cleaned")
	fake := "#!/bin/bash\ntrap 'echo x > \"" + marker + "\"' EXIT\nsleep 60 &\nwait\n"
	if err := os.WriteFile(filepath.Join(bin, launcherName), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	for name, run := range map[string]func(context.Context) error{
		"wakeLaunch":  func(ctx context.Context) error { return launchQuietly(ctx, nil) },
		"runLauncher": func(ctx context.Context) error { _, err := runLauncher(ctx, nil); return err },
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		start := time.Now()
		err := run(ctx)
		cancel()
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Errorf("%s: err = %v, want a timeout", name, err)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: took %v", name, d)
		}
		if os.Remove(marker) != nil {
			t.Errorf("%s: the EXIT trap did not run", name)
		}
	}
}
