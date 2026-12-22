package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	xferID      = "11111111-2222-3333-4444-555555555555"
	xferSrcAcct = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	xferSrcOrg  = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	xferDstAcct = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	xferDstOrg  = "dddddddd-dddd-dddd-dddd-dddddddddddd"
)

// xferWorld is a fake tmux server plus launcher sharing one ordered event
// log, and the temp dirs the transfer reads and writes.
type xferWorld struct {
	t        *testing.T
	cfg      Config
	root     string
	work     string
	hb       string
	closed   string
	jsonl    string
	original []byte

	events []string
	alive  map[string]bool
	state  map[string]string // published @claudemux_state per session
	panes  map[string]string // "#{pane_id}\t#{pane_start_command}\t#{pane_current_command}" per session
	titles map[string]string // #{pane_title} per pane id

	launchName  string                     // name the fake launcher prints
	launchState string                     // state the launched session publishes
	launchErr   error                      // launcher failure
	onLaunch    func(args []string) string // optional; overrides launchName
	launches    [][]string
	prompts     []string
	promptPanes []string
	promptErr   error
	caller      string
	submitAfter int // Enters to the agent pane before the prompt leaves the box
	enters      int
	callerErr   error
	clock       time.Time

	sleep        string            // sleep record dir
	links        map[string]string // "parent\tdeferOn" per session, for list-sessions
	created      map[string]string // #{session_created} per session
	killErr      map[string]error  // kill-session failure per session
	launchLeaves string            // with launchErr: a session the failed launch left running
	stateAfter   map[string]string // state a session publishes once its prompt is submitted
	noComposer   bool              // the agent pane shows no input box
}

func newXferWorld(t *testing.T) *xferWorld {
	t.Helper()
	root := t.TempDir()
	w := &xferWorld{
		t: t, root: root,
		work:        filepath.Join(root, "work"),
		hb:          filepath.Join(root, "hb"),
		closed:      filepath.Join(root, "closed"),
		alive:       map[string]bool{"src": true, "other": true},
		state:       map[string]string{"src": "Idle"},
		panes:       map[string]string{},
		titles:      map[string]string{},
		links:       map[string]string{},
		created:     map[string]string{"src": "1600000000", "other": "1600000001"},
		killErr:     map[string]error{},
		stateAfter:  map[string]string{},
		sleep:       filepath.Join(root, "sleeping"),
		clock:       time.Unix(1_700_000_000, 0),
		submitAfter: 1,
	}
	if err := os.MkdirAll(w.work, 0o700); err != nil {
		t.Fatal(err)
	}
	w.cfg.Claude = ClaudeConfig{DefaultAccount: "a", Accounts: map[string]ClaudeAccount{
		"a": {ConfigDir: filepath.Join(root, "a")},
		"b": {ConfigDir: filepath.Join(root, "b")},
	}}
	if err := os.MkdirAll(filepath.Join(root, "b"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Ondeck symlinks every account's projects to one shared folder.
	if err := os.MkdirAll(filepath.Join(root, "a", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "a", "projects"), filepath.Join(root, "b", "projects")); err != nil {
		t.Fatal(err)
	}
	ident := `{"oauthAccount":{"accountUuid":"` + xferDstAcct + `","organizationUuid":"` + xferDstOrg + `"}}`
	if err := os.WriteFile(filepath.Join(root, "b", ".claude.json"), []byte(ident), 0o600); err != nil {
		t.Fatal(err)
	}
	jsonl, err := transcriptPath(w.cfg.Claude, "a", w.work, xferID)
	if err != nil {
		t.Fatal(err)
	}
	w.jsonl = jsonl
	w.original = []byte(`{"type":"user","accountUuid":"` + xferSrcAcct + `","organizationUuid":"` + xferSrcOrg + `"}` + "\n")
	if err := os.MkdirAll(filepath.Dir(jsonl), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jsonl, w.original, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := sessionRecord{SessionName: "src", SessionID: xferID, LaunchDir: w.work, ClaudeCwd: w.work, Account: "a", State: "Idle", LastSeen: 1}
	if err := writeSessionRecord(w.hb, rec); err != nil {
		t.Fatal(err)
	}

	prevHB, prevClosed, prevBackup, prevSleep := heartbeatDirFn, closedDirFn, transferBackupDirFn, sleepDirFn
	heartbeatDirFn = func() string { return w.hb }
	closedDirFn = func() string { return w.closed }
	transferBackupDirFn = func(id string) string { return filepath.Join(root, "backup", id) }
	sleepDirFn = func() string { return w.sleep }
	t.Cleanup(func() {
		heartbeatDirFn, closedDirFn, transferBackupDirFn, sleepDirFn = prevHB, prevClosed, prevBackup, prevSleep
	})
	stubPidAlive(t, func(int) bool { return false })
	return w
}

func xferTarget(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-t" {
			return strings.TrimSuffix(strings.TrimPrefix(args[i+1], "="), ":")
		}
	}
	return ""
}

func (w *xferWorld) tmux(args ...string) (string, error) {
	w.events = append(w.events, "tmux "+strings.Join(args, " "))
	sess := xferTarget(args)
	switch args[0] {
	case "list-clients", "set-option":
		return "", nil
	case "send-keys":
		if args[len(args)-1] == "Enter" {
			w.enters++
			if len(w.prompts) > 0 && w.enters == w.submitAfter {
				for n, st := range w.stateAfter {
					w.state[n] = st
				}
			}
		}
		return "", nil
	case "capture-pane":
		// As tmux captures it: trailing spaces trimmed, so an empty composer
		// is a bare "›".
		if w.noComposer {
			return "Codex\n\n  Working (3s • esc to interrupt)", nil
		}
		// The composer holds the typed prompt until enough Enters land.
		if len(w.prompts) > 0 && w.enters < w.submitAfter {
			return "Codex\n› earlier message\n\n› " + w.prompts[len(w.prompts)-1] + "\n  tab to queue message", nil
		}
		if len(w.prompts) > 0 {
			return "› earlier message\n\n› " + w.prompts[len(w.prompts)-1] + "\n\n›\n", nil
		}
		return "› earlier message\n\n›\n", nil
	case "list-panes":
		format := args[len(args)-1]
		switch {
		case strings.Contains(format, "pane_pid"):
			return "", nil
		case strings.Contains(format, "pane_start_command"):
			return w.panes[sess], nil
		}
		return "%9", nil
	case "show-options":
		return w.state[sess], nil
	case "kill-session":
		if err := w.killErr[sess]; err != nil {
			return "", err
		}
		delete(w.alive, sess)
		delete(w.state, sess)
		return "", nil
	case "has-session":
		if w.alive[sess] {
			return "", nil
		}
		return "", errors.New("can't find session")
	case "list-sessions":
		var lines []string
		for n := range w.alive {
			switch {
			case strings.Contains(args[len(args)-1], "session_created"):
				lines = append(lines, n+"\t"+w.createdOf(n))
			case w.links[n] != "":
				lines = append(lines, n+"\t"+w.links[n])
			default:
				lines = append(lines, n+"\t\t")
			}
		}
		return strings.Join(lines, "\n"), nil
	case "display-message":
		if args[len(args)-1] == "#{pane_title}" {
			return w.titles[sess], nil
		}
		return w.createdOf(sess), nil
	}
	return "", nil
}

func (w *xferWorld) createdOf(name string) string {
	if c, ok := w.created[name]; ok {
		return c
	}
	return "1700000000"
}

func (w *xferWorld) launch(_ context.Context, args []string) (string, error) {
	w.events = append(w.events, "launch "+strings.Join(args, " "))
	w.launches = append(w.launches, args)
	// Every launch makes a session with a creation time of its own.
	stamp := strconv.Itoa(1_700_000_100 + len(w.launches))
	if err := w.launchErr; err != nil {
		// Only the first launch fails: the rollback's reopen goes through.
		w.launchErr = nil
		if w.launchLeaves != "" {
			w.alive[w.launchLeaves] = true
			w.created[w.launchLeaves] = stamp
		}
		return "", err
	}
	name := w.launchName
	if w.onLaunch != nil {
		name = w.onLaunch(args)
	}
	w.alive[name] = true
	w.created[name] = stamp
	if _, ok := w.state[name]; !ok {
		w.state[name] = w.launchState
	}
	return name, nil
}

func (w *xferWorld) load() (Config, error) { return w.cfg, nil }

func (w *xferWorld) depsFor(Config) transferDeps { return w.deps() }

func (w *xferWorld) deps() transferDeps {
	return transferDeps{
		tmux:   w.tmux,
		launch: w.launch,
		sendPrompt: func(pane, text string) error {
			w.events = append(w.events, "prompt "+pane)
			w.promptPanes = append(w.promptPanes, pane)
			w.prompts = append(w.prompts, text)
			return w.promptErr
		},
		callerSession: func() (string, error) { return w.caller, w.callerErr },
		meter: func(n string) acctMeter {
			return acctMeter{State: acctFree, Pressure: 10}
		},
		now:   func() time.Time { return w.clock },
		sleep: func(d time.Duration) { w.clock = w.clock.Add(d) },
	}
}

func (w *xferWorld) index(prefix string) int {
	for i, e := range w.events {
		if strings.HasPrefix(e, prefix) {
			return i
		}
	}
	return -1
}

func containsSeq(args []string, seq ...string) bool {
	return strings.Contains(" "+strings.Join(args, " ")+" ", " "+strings.Join(seq, " ")+" ")
}

func TestTransferClaudeToClaude(t *testing.T) {
	w := newXferWorld(t)
	w.launchName, w.launchState = "src", "Idle"
	newName, err := transfer(w.cfg, w.deps(), "src", "", false)
	if err != nil || newName != "src" {
		t.Fatalf("transfer = %q, %v", newName, err)
	}
	kill, launch := w.index("tmux kill-session -t =src"), w.index("launch ")
	if kill < 0 || launch < 0 || kill > launch {
		t.Fatalf("want kill-session of the source before the launch; events %q", w.events)
	}
	if len(w.launches) != 1 || !containsSeq(w.launches[0], "-N", "src", "-r", xferID) || !containsSeq(w.launches[0], "-a", "b") {
		t.Fatalf("launch args = %q", w.launches)
	}
	data, err := os.ReadFile(w.jsonl)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(xferDstAcct)) || !bytes.Contains(data, []byte(xferDstOrg)) || bytes.Contains(data, []byte(xferSrcAcct)) {
		t.Fatalf("transcript not rewritten: %s", data)
	}
	if _, err := os.Stat(transferBackupDir(xferID)); !os.IsNotExist(err) {
		t.Fatalf("backup dir still there (err %v)", err)
	}

	// Through the CLI: the success line.
	w2 := newXferWorld(t)
	w2.launchName, w2.launchState = "src", "Idle"
	var out, errb bytes.Buffer
	if code := runTransferWith([]string{"src", "-a", "b"}, &out, &errb, w2.load, w2.depsFor); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	if got := strings.TrimSpace(out.String()); got != "transferred src → src (b)" {
		t.Fatalf("stdout = %q", got)
	}
}

func TestTransferRollsBackOnNotLive(t *testing.T) {
	w := newXferWorld(t)
	w.launchName, w.launchState = "src", "Starting"
	w.onLaunch = func(args []string) string {
		if containsSeq(args, "-a", "b") {
			// The target head heartbeats the same id on the target account.
			_ = writeSessionRecord(w.hb, sessionRecord{SessionName: "src", SessionID: xferID, LaunchDir: w.work, Account: "b", LastSeen: 2})
		}
		return "src"
	}
	var out, errb bytes.Buffer
	code := runTransferWith([]string{"src"}, &out, &errb, w.load, w.depsFor)
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "transfer failed, source restored: ") {
		t.Fatalf("stderr = %q", errb.String())
	}
	kills := 0
	for _, e := range w.events {
		if e == "tmux kill-session -t =src" {
			kills++
		}
	}
	if kills != 2 {
		t.Fatalf("want the source and then the target killed; events %q", w.events)
	}
	data, err := os.ReadFile(w.jsonl)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, w.original) {
		t.Fatalf("transcript not restored: %s", data)
	}
	if len(w.launches) != 2 || !containsSeq(w.launches[1], "-r", xferID) || !containsSeq(w.launches[1], "-a", "a") {
		t.Fatalf("want a reopen on the source account; launches %q", w.launches)
	}
	for _, l := range readSessionRecords(w.hb) {
		if l.Rec.Account == "b" {
			t.Fatalf("the target's heartbeat survived the rollback: %+v", l.Rec)
		}
	}
	if len(readSessionRecords(w.closed)) != 0 {
		t.Fatal("closed record not consumed by the reopen")
	}
}

func TestTransferClaudeToCodex(t *testing.T) {
	w := newXferWorld(t)
	// A fresh, ready Codex: Starting until its first task, model in the title.
	w.launchName, w.launchState = "src-codex", "Starting"
	// The head pane names the agent pane; the agent shows as node (npm).
	w.panes["src-codex"] = "%7\tcd '/w' && exec /bin/ondeck-head --codex-pane %8\tondeck-head\n%8\tcodex --yolo\tnode\n"
	w.titles["%8"] = "Starting | GPT-6.3-Astra medium | Context 0% used | weekly 95% left"
	newName, err := transfer(w.cfg, w.deps(), "src", "", true)
	if err != nil || newName != "src-codex" {
		t.Fatalf("transfer = %q, %v", newName, err)
	}
	launch, kill := w.index("launch "), w.index("tmux kill-session -t =src")
	if launch < 0 || kill < 0 || launch > kill {
		t.Fatalf("want the launch before the source is killed; events %q", w.events)
	}
	live := w.index("tmux show-options -t =src-codex:")
	if live < 0 || live > kill {
		t.Fatalf("want the target seen live before the close; events %q", w.events)
	}
	if len(w.launches) != 1 || containsSeq(w.launches[0], "-r") || containsSeq(w.launches[0], "-n") ||
		!containsSeq(w.launches[0], "--codex") || !containsSeq(w.launches[0], "-N", "src-codex", "--", w.work) {
		t.Fatalf("launch args = %q", w.launches)
	}
	if len(w.prompts) != 1 || w.promptPanes[0] != "%8" {
		t.Fatalf("prompts = %q to %q", w.prompts, w.promptPanes)
	}
	if !filepath.IsAbs(w.jsonl) || !strings.Contains(w.prompts[0], w.jsonl) || !strings.Contains(w.prompts[0], "(Claude Code JSONL)") {
		t.Fatalf("prompt = %q, want the absolute transcript path %s", w.prompts[0], w.jsonl)
	}
	if w.index("prompt ") < kill {
		t.Fatal("prompt sent before the source was closed")
	}
	data, _ := os.ReadFile(w.jsonl)
	if !bytes.Equal(data, w.original) {
		t.Fatal("Codex transfer must not rewrite the transcript")
	}
}

func TestTransferCodexTargetFailsLeavesSource(t *testing.T) {
	w := newXferWorld(t)
	// Still booting: Starting with no model in the title is not ready.
	w.launchName, w.launchState = "src-codex", "Starting"
	w.panes["src-codex"] = "%7\tondeck-head --codex-pane %8\tondeck-head\n%8\tcodex\tcodex\n"
	w.titles["%8"] = "Starting"
	_, err := transfer(w.cfg, w.deps(), "src", "", true)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, e := range w.events {
		if strings.HasPrefix(e, "tmux kill-session -t =src") && e != "tmux kill-session -t =src-codex" {
			t.Fatalf("source touched: %q", w.events)
		}
	}
	if w.index("tmux kill-session -t =src-codex") < 0 {
		t.Fatalf("target not killed: %q", w.events)
	}
	if len(readSessionRecords(w.hb)) != 1 || len(w.prompts) != 0 {
		t.Fatal("source heartbeat must stay and no prompt be sent")
	}
}

func TestTransferRefusesOwnSession(t *testing.T) {
	w := newXferWorld(t)
	w.caller = "src"
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	if err == nil || !strings.Contains(err.Error(), "inside") {
		t.Fatalf("err = %v", err)
	}
	if len(w.events) != 0 || len(w.launches) != 0 {
		t.Fatalf("nothing may run: %q", w.events)
	}
}

func TestTransferRefusesMissingRecord(t *testing.T) {
	w := newXferWorld(t)
	_, err := transfer(w.cfg, w.deps(), "ghost", "", false)
	want := "no ondeck session record for ghost (Codex sessions can't be transferred yet)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if len(w.events) != 0 {
		t.Fatalf("nothing may run: %q", w.events)
	}
}

func TestTransferUsage(t *testing.T) {
	w := newXferWorld(t)
	for _, args := range [][]string{{"src", "-a", "b", "--codex"}, {}, {"src", "-a"}, {"src", "extra"}, {"--bogus", "src"}} {
		var out, errb bytes.Buffer
		if code := runTransferWith(args, &out, &errb, w.load, w.depsFor); code != 2 {
			t.Errorf("%q: exit %d, want 2", args, code)
		}
		if !strings.Contains(errb.String(), "usage: ondeck transfer <session> [-a account | --codex]") {
			t.Errorf("%q: stderr %q", args, errb.String())
		}
	}
	if len(w.events) != 0 {
		t.Fatalf("nothing may run: %q", w.events)
	}
}

func TestTransferPromptText(t *testing.T) {
	want := "You are taking over an agent session that was moved to you. Its transcript is at /x/y.jsonl (Claude Code JSONL). Read it from the end backwards until you understand the task, what was done, and what was in progress. Check git status, the worktree and any open PR. Then continue the work. Tell the user in one line what you're picking up."
	if got := transferPrompt("/x/y.jsonl"); got != want {
		t.Fatalf("prompt = %q", got)
	}
}

func TestTransferRefusesUnsharedProjects(t *testing.T) {
	w := newXferWorld(t)
	link := filepath.Join(w.root, "b", "projects")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(link, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	want := "accounts a and b do not share a projects folder; relink it (ondeck account setup) before transferring"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if len(w.events) != 0 || len(w.launches) != 0 {
		t.Fatalf("source must be untouched: %q", w.events)
	}
	if len(readSessionRecords(w.hb)) != 1 {
		t.Fatal("source heartbeat must stay")
	}
}

func TestTransferRollbackWithoutClosedRecord(t *testing.T) {
	w := newXferWorld(t)
	// A regular file where the closed dir should be: archiving fails after
	// the kill, and closeSessionRecord still drops the heartbeat.
	if err := os.WriteFile(w.closed, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.launchName, w.launchState = "src", "Idle"
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	if err == nil || !strings.Contains(err.Error(), "transfer failed, source restored: ") {
		t.Fatalf("err = %v", err)
	}
	if w.index("tmux kill-session -t =src") < 0 {
		t.Fatalf("source not killed: %q", w.events)
	}
	if len(w.launches) != 1 || !containsSeq(w.launches[0], "-r", xferID) || !containsSeq(w.launches[0], "-a", "a") {
		t.Fatalf("want the source reopened on a from the in-memory record; launches %q", w.launches)
	}
	data, _ := os.ReadFile(w.jsonl)
	if !bytes.Equal(data, w.original) {
		t.Fatal("transcript must not be rewritten")
	}
}

func TestTransferRefusesUnknownCaller(t *testing.T) {
	w := newXferWorld(t)
	w.callerErr = errors.New("tmux did not answer")
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	want := "can't tell which session this is running in; run ondeck transfer from the lobby (t, Enter) or another session"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if len(w.events) != 0 || len(w.launches) != 0 {
		t.Fatalf("nothing may run: %q", w.events)
	}
}

func TestTransferRestampsThroughFakeTmux(t *testing.T) {
	w := newXferWorld(t)
	rec := sessionRecord{SessionName: "src", SessionID: xferID, LaunchDir: w.work, ClaudeCwd: w.work, Account: "a",
		State: "Idle", LastSeen: 1, Deferred: true, DeferReason: "waiting", DeferOn: "other", Parent: "other"}
	if err := writeSessionRecord(w.hb, rec); err != nil {
		t.Fatal(err)
	}
	w.launchName, w.launchState = "src", "Idle"
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err != nil {
		t.Fatal(err)
	}
	launch := w.index("launch ")
	var deferSet, parentSet, deferLink bool
	for _, e := range w.events[launch+1:] {
		if !strings.HasPrefix(e, "tmux set-option") || !strings.Contains(e, "src:") {
			continue
		}
		deferSet = deferSet || strings.Contains(e, deferOption)
		parentSet = parentSet || strings.Contains(e, parentOption+" other")
		deferLink = deferLink || strings.Contains(e, deferOnOption+" other")
	}
	if !deferSet || !parentSet || !deferLink {
		t.Fatalf("restamp did not go through the fake (defer %v parent %v link %v): %q", deferSet, parentSet, deferLink, w.events[launch+1:])
	}
}

func TestTransferCodexPaneFallsBackToCurrentCommand(t *testing.T) {
	tm := func(args ...string) (string, error) {
		return "%3\tzsh\tzsh\n%4\tcodex\tcodex\n", nil
	}
	if p, err := codexPane(tm, "x"); err != nil || p != "%4" {
		t.Fatalf("codexPane = %q, %v; want %%4", p, err)
	}
	none := func(args ...string) (string, error) { return "%3\tzsh\tzsh\n", nil }
	if _, err := codexPane(none, "x"); err == nil {
		t.Fatal("want an error with no codex pane")
	}
}

func TestTransferCodexNameTaken(t *testing.T) {
	w := newXferWorld(t)
	w.alive["src-codex"] = true
	w.state["src-codex"] = "Idle"
	w.launchName, w.launchState = "src-codex-2", "Idle"
	w.panes["src-codex-2"] = "%8\tcodex\tcodex\n"
	newName, err := transfer(w.cfg, w.deps(), "src", "", true)
	if err != nil || newName != "src-codex-2" {
		t.Fatalf("transfer = %q, %v", newName, err)
	}
	if len(w.launches) != 1 || containsSeq(w.launches[0], "-N") || !containsSeq(w.launches[0], "-n") {
		t.Fatalf("want -n when src-codex is taken; launch args = %q", w.launches)
	}
}

func TestTransferCodexReady(t *testing.T) {
	titles := map[string]string{}
	tm := func(args ...string) (string, error) {
		if args[0] == "list-panes" {
			return "%8\tcodex\tcodex\n", nil
		}
		return titles["%8"], nil
	}
	ready := codexReady(tm, "x")
	model := "Starting | GPT-6.3-Astra medium | Context 0% used | weekly 95% left"
	cases := []struct {
		state, title string
		want         bool
	}{
		{"Idle", "", true},
		{"Starting", model, true},
		{"Starting", "Starting", false},
		{"Starting", "", false},
		{"Error", model, false},
		{"Blocked:approval", model, false},
		{"Thinking", model, false},
	}
	for _, c := range cases {
		titles["%8"] = c.title
		if got := ready(c.state); got != c.want {
			t.Errorf("ready(%q, title %q) = %v, want %v", c.state, c.title, got, c.want)
		}
	}
}

func codexWorld(t *testing.T, submitAfter int) *xferWorld {
	w := newXferWorld(t)
	w.launchName, w.launchState = "src-codex", "Idle"
	w.panes["src-codex"] = "%7\tondeck-head --codex-pane %8\tondeck-head\n%8\tcodex\tnode\n"
	w.submitAfter = submitAfter
	return w
}

func (w *xferWorld) agentEnters() int {
	n := 0
	for _, e := range w.events {
		if e == "tmux send-keys -t %8 Enter" {
			n++
		}
	}
	return n
}

func TestTransferCodexSubmitsOnFirstEnter(t *testing.T) {
	w := codexWorld(t, 1)
	if _, err := transfer(w.cfg, w.deps(), "src", "", true); err != nil {
		t.Fatal(err)
	}
	if n := w.agentEnters(); n != 1 {
		t.Fatalf("Enters = %d, want exactly 1; events %q", n, w.events)
	}
	if p := w.index("prompt "); p < 0 || w.index("tmux send-keys -t %8 Enter") < p {
		t.Fatal("Enter must follow the typed prompt")
	}
}

func TestTransferCodexRetriesPendingPrompt(t *testing.T) {
	w := codexWorld(t, 2)
	if _, err := transfer(w.cfg, w.deps(), "src", "", true); err != nil {
		t.Fatal(err)
	}
	if n := w.agentEnters(); n != 2 {
		t.Fatalf("Enters = %d, want 2", n)
	}
}

func TestTransferCodexPromptNeverSubmitted(t *testing.T) {
	w := codexWorld(t, 99)
	newName, err := transfer(w.cfg, w.deps(), "src", "", true)
	if newName != "src-codex" || err == nil {
		t.Fatalf("transfer = %q, %v; want the live target and an error", newName, err)
	}
	if n := w.agentEnters(); n != 4 {
		t.Fatalf("Enters = %d, want 4", n)
	}
	msg := err.Error()
	if !strings.Contains(msg, "typed in src-codex's input box and needs Enter") || !strings.Contains(msg, transferPrompt(w.jsonl)) {
		t.Fatalf("err = %q", msg)
	}
}

func TestTransferCodexComposer(t *testing.T) {
	p := transferPrompt("/x.jsonl")
	cases := []struct {
		name, capture string
		want          composerState
	}{
		{"typed prompt", "hdr\n  › " + p[:40] + "\n", composerPending},
		// tmux trims trailing spaces: an empty box captures as a bare "›",
		// below the echoed message that also starts with "›".
		{"echo above an empty box", "› " + p + "\n\n›\n", composerEmpty},
		{"empty box with a trailing space", "› \n", composerEmpty},
		{"placeholder", "› " + p + "\n\n› Implement {feature}\n", composerEmpty},
		{"no box", "no composer here", composerAbsent},
		{"menu cursor only", "Do you trust this folder?\n› 1. Yes, continue\n  2. No, quit\n", composerAbsent},
	}
	for _, c := range cases {
		if got := codexComposer(c.capture, p); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestTransferCodexNoComposerIsNotSuccess(t *testing.T) {
	w := codexWorld(t, 1)
	w.noComposer = true
	newName, err := transfer(w.cfg, w.deps(), "src", "", true)
	if newName != "src-codex" || err == nil {
		t.Fatalf("transfer = %q, %v; want the live target and an error", newName, err)
	}
	if n := w.agentEnters(); n != 1 {
		t.Fatalf("Enters = %d, want 1: never press Enter with no input box", n)
	}
	if msg := err.Error(); !strings.Contains(msg, "may not have been sent") || !strings.Contains(msg, transferPrompt(w.jsonl)) {
		t.Fatalf("err = %q", msg)
	}
}

func TestTransferCodexStateChangeConfirms(t *testing.T) {
	w := codexWorld(t, 1)
	w.noComposer = true
	w.stateAfter["src-codex"] = "Working"
	if _, err := transfer(w.cfg, w.deps(), "src", "", true); err != nil {
		t.Fatal(err)
	}
	if n := w.agentEnters(); n != 1 {
		t.Fatalf("Enters = %d, want 1", n)
	}
}

// addDependents puts a sleeper deferred on and parented to src on disk, and
// a live session deferred on src in tmux.
func (w *xferWorld) addDependents() {
	w.t.Helper()
	r := sleepRecord{
		sessionRecord:  sessionRecord{SessionName: "sleeper", SessionID: "99999999-9999-9999-9999-999999999999", DeferOn: "src", Parent: "src", Deferred: true},
		DeferOnCreated: "1600000000", DeferOnSeen: true, ParentCreated: 1600000000,
	}
	if err := writeSleepRecord(w.sleep, r); err != nil {
		w.t.Fatal(err)
	}
	w.alive["dep"] = true
	w.links["dep"] = "\tsrc"
}

// checkDependents asserts both dependents now point at newName, stamped
// with its creation time.
func (w *xferWorld) checkDependents(newName string) {
	w.t.Helper()
	stamp := w.created[newName]
	if stamp == "" || stamp == "1600000000" {
		w.t.Fatalf("%s has no fresh creation time: %q", newName, stamp)
	}
	r, ok := readSleepRecord(w.sleep, "sleeper")
	if !ok {
		w.t.Fatal("sleeper record gone")
	}
	if r.DeferOn != newName || r.DeferOnCreated != stamp || r.DeferOnSeen || r.Parent != newName || strconv.FormatInt(r.ParentCreated, 10) != stamp {
		w.t.Fatalf("sleeper not relinked to %s@%s: %+v", newName, stamp, r)
	}
	want := "tmux set-option -t =dep: " + deferOnOption + " " + newName + " ; set-option -t =dep: " + deferOnCreatedOption + " " + stamp
	for _, e := range w.events {
		if strings.HasPrefix(e, want) {
			return
		}
	}
	w.t.Fatalf("live dependent not relinked (want %q): %q", want, w.events)
}

func TestTransferRelinksDependentsClaude(t *testing.T) {
	w := newXferWorld(t)
	w.addDependents()
	w.launchName, w.launchState = "src", "Idle"
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err != nil {
		t.Fatal(err)
	}
	w.checkDependents("src")
}

func TestTransferRelinksDependentsCodex(t *testing.T) {
	w := codexWorld(t, 1)
	w.addDependents()
	if _, err := transfer(w.cfg, w.deps(), "src", "", true); err != nil {
		t.Fatal(err)
	}
	w.checkDependents("src-codex")
}

func TestTransferRollbackRelinksDependents(t *testing.T) {
	w := newXferWorld(t)
	w.addDependents()
	w.launchName, w.launchState = "src", "Starting"
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	if err == nil || !strings.HasPrefix(err.Error(), "transfer failed, source restored: ") {
		t.Fatalf("err = %v", err)
	}
	if len(w.launches) != 2 {
		t.Fatalf("want the target and the reopen launched: %q", w.launches)
	}
	w.checkDependents("src")
}

func TestTransferRefusesDeadSource(t *testing.T) {
	for _, codex := range []bool{false, true} {
		w := newXferWorld(t)
		// A stale heartbeat for a session tmux no longer has.
		delete(w.alive, "src")
		w.launchName, w.launchState = "src", "Idle"
		_, err := transfer(w.cfg, w.deps(), "src", "", codex)
		if err == nil || err.Error() != "src is not running" {
			t.Fatalf("codex %v: err = %v, want %q", codex, err, "src is not running")
		}
		if len(w.launches) != 0 || w.index("tmux kill-session") >= 0 {
			t.Fatalf("codex %v: nothing may be launched or killed: %q", codex, w.events)
		}
		if len(readSessionRecords(w.hb)) != 1 {
			t.Fatalf("codex %v: heartbeat must stay", codex)
		}
	}
}

func TestTransferLaunchErrorRollsBack(t *testing.T) {
	for _, leaves := range []string{"", "src"} {
		w := newXferWorld(t)
		w.launchName, w.launchState = "src", "Idle"
		w.launchErr = errors.New("boom")
		w.launchLeaves = leaves
		_, err := transfer(w.cfg, w.deps(), "src", "b", false)
		if err == nil || !strings.HasPrefix(err.Error(), "transfer failed, source restored: launching on b: boom") {
			t.Fatalf("leaves %q: err = %v", leaves, err)
		}
		data, _ := os.ReadFile(w.jsonl)
		if !bytes.Equal(data, w.original) {
			t.Fatalf("leaves %q: transcript not restored: %s", leaves, data)
		}
		if len(w.launches) != 2 || !containsSeq(w.launches[1], "-r", xferID) || !containsSeq(w.launches[1], "-a", "a") {
			t.Fatalf("leaves %q: want a reopen on a; launches %q", leaves, w.launches)
		}
		kills := 0
		for _, e := range w.events {
			if e == "tmux kill-session -t =src" {
				kills++
			}
		}
		if want := map[string]int{"": 1, "src": 2}[leaves]; kills != want {
			t.Fatalf("leaves %q: %d kills of src, want %d; events %q", leaves, kills, want, w.events)
		}
		if !w.alive["src"] {
			t.Fatalf("leaves %q: source not live again", leaves)
		}
	}
}

func TestTransferCloseFailsSourceAlive(t *testing.T) {
	w := newXferWorld(t)
	w.killErr["src"] = errors.New("tmux busy")
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	if err == nil || !strings.HasPrefix(err.Error(), "transfer failed, source untouched: ") {
		t.Fatalf("err = %v", err)
	}
	if len(w.launches) != 0 {
		t.Fatalf("nothing may be launched: %q", w.launches)
	}
	data, _ := os.ReadFile(w.jsonl)
	if !bytes.Equal(data, w.original) || len(readSessionRecords(w.hb)) != 1 {
		t.Fatal("transcript and heartbeat must be untouched")
	}
}

func TestTransferRollbackKeepsOtherHeartbeats(t *testing.T) {
	w := newXferWorld(t)
	// Another session carrying the same id (a fork, say): the close refuses
	// over it, and the rollback must not delete it.
	other := sessionRecord{SessionName: "elsewhere", SessionID: xferID, LaunchDir: w.work, Account: "a", LastSeen: 1}
	if err := writeSessionRecord(w.hb, other); err != nil {
		t.Fatal(err)
	}
	w.launchName, w.launchState = "src", "Idle"
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	if err == nil || !strings.Contains(err.Error(), errLingeringHeartbeat.Error()) {
		t.Fatalf("err = %v", err)
	}
	kept := false
	for _, l := range readSessionRecords(w.hb) {
		kept = kept || l.Rec.SessionName == "elsewhere"
	}
	if !kept {
		t.Fatal("rollback deleted another session's heartbeat")
	}
}

func TestTransferRefusesLeftoverBackup(t *testing.T) {
	w := newXferWorld(t)
	dir := transferBackupDir(xferID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest"), []byte(w.jsonl+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.launchName, w.launchState = "src", "Idle"
	_, err := transfer(w.cfg, w.deps(), "src", "b", false)
	want := "a previous transfer of " + xferID + " left a backup at " + dir + "; restore or remove it first"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if w.index("tmux kill-session") >= 0 || len(w.launches) != 0 {
		t.Fatalf("the source must be untouched: %q", w.events)
	}
}
