package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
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
	clients      map[string]string // tmux client -> session it shows
	shown        map[string]string // client -> last display-message text
	noLobby      bool              // no switchboard session is running
	onSwitch     func(client, session string)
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
		clients:     map[string]string{},
		shown:       map[string]string{},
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

	prevHB, prevClosed, prevBackup, prevSleep, prevInFlight := heartbeatDirFn, closedDirFn, transferBackupDirFn, sleepDirFn, transferInFlightDirFn
	heartbeatDirFn = func() string { return w.hb }
	closedDirFn = func() string { return w.closed }
	transferBackupDirFn = func(id string) string { return filepath.Join(root, "backup", id) }
	sleepDirFn = func() string { return w.sleep }
	transferInFlightDirFn = func() string { return filepath.Join(root, "transferring") }
	t.Cleanup(func() {
		heartbeatDirFn, closedDirFn, transferBackupDirFn, sleepDirFn, transferInFlightDirFn = prevHB, prevClosed, prevBackup, prevSleep, prevInFlight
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

func xferClient(args []string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-c" {
			return args[i+1]
		}
	}
	return ""
}

// running is whether a session exists. The lobby does unless noLobby, and is
// kept out of alive so it never shows up in the listings a test counts.
func (w *xferWorld) running(name string) bool {
	return w.alive[name] || (name == swLobbySession && !w.noLobby)
}

// touched is the events that change something other than what a client is
// shown: a refused transfer may look around and say why, and nothing else.
func (w *xferWorld) touched() []string {
	var out []string
	for _, e := range w.events {
		switch f := strings.Fields(e); {
		case f[0] != "tmux":
		case f[1] == "list-clients" || f[1] == "has-session" || f[1] == "display-message":
			continue
		}
		out = append(out, e)
	}
	return out
}

func (w *xferWorld) wantClient(client, session string) {
	w.t.Helper()
	if got, ok := w.clients[client]; !ok || got != session {
		w.t.Errorf("%s on %q (attached %v), want %q; events %q", client, got, ok, session, w.events)
	}
}

// inFlightFiles is the names in the in-flight directory, live or not.
func (w *xferWorld) inFlightFiles() []string {
	files, _ := filepath.Glob(filepath.Join(transferInFlightDirFn(), "*.json"))
	return files
}

func (w *xferWorld) tmux(args ...string) (string, error) {
	w.events = append(w.events, "tmux "+strings.Join(args, " "))
	sess := xferTarget(args)
	switch args[0] {
	case "set-option":
		return "", nil
	case "list-clients":
		var lines []string
		for c, s := range w.clients {
			lines = append(lines, c+"\t"+s)
		}
		return strings.Join(lines, "\n"), nil
	case "new-session":
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-s" {
				w.alive[args[i+1]] = true
			}
		}
		return "", nil
	case "switch-client":
		if !w.running(sess) {
			return "", errors.New("can't find session")
		}
		if w.onSwitch != nil {
			w.onSwitch(xferClient(args), sess)
		}
		w.clients[xferClient(args)] = sess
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
		// tmux detaches whoever is still on it, closing their terminal.
		for c, s := range w.clients {
			if s == sess {
				delete(w.clients, c)
			}
		}
		return "", nil
	case "has-session":
		if w.running(sess) {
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
		if c := xferClient(args); c != "" {
			w.shown[c] = args[len(args)-1]
			return "", nil
		}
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
	if len(w.touched()) != 0 {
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
	if len(w.touched()) != 0 {
		t.Fatalf("nothing may run: %q", w.events)
	}
}

func TestTransferUsage(t *testing.T) {
	w := newXferWorld(t)
	for _, args := range [][]string{{"src", "-a", "b", "--codex"}, {}, {"src", "-a"}, {"src", "extra"}, {"--bogus", "src"}, {"src", "--follow"}, {"src", "--follow", ""}} {
		var out, errb bytes.Buffer
		if code := runTransferWith(args, &out, &errb, w.load, w.depsFor); code != 2 {
			t.Errorf("%q: exit %d, want 2", args, code)
		}
		if !strings.Contains(errb.String(), "usage: ondeck transfer <session> [-a account | --codex]") {
			t.Errorf("%q: stderr %q", args, errb.String())
		}
	}
	if len(w.touched()) != 0 {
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
	if len(w.touched()) != 0 {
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
	if len(w.touched()) != 0 {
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

func TestTransferFollowsToClaude(t *testing.T) {
	w := newXferWorld(t)
	w.clients["c1"] = "src"
	w.launchName, w.launchState = "src-2", "Idle"
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err != nil {
		t.Fatal(err)
	}
	w.wantClient("c1", "src-2")
	live, land := w.index("tmux show-options -t =src-2:"), w.index("tmux switch-client -c c1 -t =src-2")
	if live < w.index("launch ") || land < live {
		t.Fatalf("want launch, then seen live, then the switch; events %q", w.events)
	}
	if park := w.index("tmux switch-client -c c1 -t =" + swLobbySession); park < 0 || park > w.index("tmux kill-session -t =src") {
		t.Fatalf("want c1 parked before the source is killed; events %q", w.events)
	}
	if len(w.shown) != 0 {
		t.Errorf("messages on success: %q", w.shown)
	}
}

func TestTransferFollowsToCodexAfterPrompt(t *testing.T) {
	w := codexWorld(t, 1)
	w.clients["c1"] = "src"
	if _, err := transfer(w.cfg, w.deps(), "src", "", true); err != nil {
		t.Fatal(err)
	}
	w.wantClient("c1", "src-codex")
	enter, land := w.index("tmux send-keys -t %8 Enter"), w.index("tmux switch-client -c c1 -t =src-codex")
	if enter < 0 || land < enter {
		t.Fatalf("want the switch after the prompt's Enter; events %q", w.events)
	}
}

// Partial success: the target is live, so that is where the work is.
func TestTransferPartialSuccessLandsOnTarget(t *testing.T) {
	w := codexWorld(t, 1)
	w.clients["c1"] = "src"
	w.promptErr = errors.New("no pane")
	if name, err := transfer(w.cfg, w.deps(), "src", "", true); name != "src-codex" || err == nil {
		t.Fatalf("transfer = %q, %v", name, err)
	}
	w.wantClient("c1", "src-codex")
	if !strings.Contains(w.shown["c1"], "prompt was not sent") {
		t.Errorf("shown %q", w.shown)
	}
}

func TestTransferRollbackReturnsClients(t *testing.T) {
	w := newXferWorld(t)
	w.clients["c1"], w.clients["c2"] = "src", swLobbySession
	w.launchState = "Starting"
	w.onLaunch = func(args []string) string {
		if containsSeq(args, "-a", "b") {
			return "src"
		}
		// The launcher may have to pick another name for the restored one.
		return "src-back"
	}
	if _, _, err := transferTo(w.cfg, w.deps(), "src", "b", false, []string{"c2"}); err == nil {
		t.Fatal("want an error")
	}
	w.wantClient("c1", "src-back")
	w.wantClient("c2", swLobbySession)
	if !strings.HasPrefix(w.shown["c1"], "transfer failed, source restored: ") {
		t.Errorf("shown %q", w.shown)
	}
	if f := w.inFlightFiles(); len(f) != 0 {
		t.Errorf("record left behind: %q", f)
	}
}

// Nothing to go back to: the clients wait where they are, and are told.
func TestTransferRollbackFailedLeavesClientsParked(t *testing.T) {
	w := newXferWorld(t)
	w.clients["c1"] = "src"
	d := w.deps()
	d.launch = func(context.Context, []string) (string, error) { return "", errors.New("boom") }
	if _, err := transfer(w.cfg, d, "src", "b", false); err == nil {
		t.Fatal("want an error")
	}
	w.wantClient("c1", swLobbySession)
	if !strings.Contains(w.shown["c1"], "could not be fully restored") {
		t.Errorf("shown %q", w.shown)
	}
}

// The close fails with the source alive: the clients were parked already, so
// they go back to it.
func TestTransferCloseFailedReturnsClients(t *testing.T) {
	for _, codex := range []bool{false, true} {
		w := codexWorld(t, 1)
		w.clients["c1"] = "src"
		w.killErr["src"] = errors.New("tmux busy")
		if name, err := transfer(w.cfg, w.deps(), "src", "", codex); name != "" || err == nil {
			t.Fatalf("codex %v: transfer = %q, %v", codex, name, err)
		}
		if w.index("tmux switch-client -c c1 -t ="+swLobbySession) < 0 {
			t.Fatalf("codex %v: c1 never parked; events %q", codex, w.events)
		}
		w.wantClient("c1", "src")
		if !strings.HasPrefix(w.shown["c1"], "transfer failed, source untouched: ") {
			t.Errorf("codex %v: shown %q", codex, w.shown)
		}
		if f := w.inFlightFiles(); len(f) != 0 {
			t.Errorf("codex %v: record left behind: %q", codex, f)
		}
	}
}

// A Codex target that never comes up fails before anyone was parked.
func TestTransferCodexTargetFailsMovesNobody(t *testing.T) {
	for _, launchErr := range []error{nil, errors.New("boom")} {
		w := codexWorld(t, 1)
		w.launchState = "Error"
		w.launchErr = launchErr
		w.clients["c1"], w.clients["c2"] = "src", swLobbySession
		if _, _, err := transferTo(w.cfg, w.deps(), "src", "", true, []string{"c2"}); err == nil {
			t.Fatal("want an error")
		}
		if w.index("tmux switch-client") >= 0 {
			t.Fatalf("launch error %v: someone was moved: %q", launchErr, w.events)
		}
		if !strings.HasPrefix(w.shown["c1"], "transfer failed, source untouched: ") {
			t.Errorf("launch error %v: shown %q", launchErr, w.shown)
		}
		if f := w.inFlightFiles(); len(f) != 0 {
			t.Errorf("launch error %v: record left behind: %q", launchErr, f)
		}
	}
}

func TestTransferRefusalTellsWatchers(t *testing.T) {
	w := newXferWorld(t)
	w.clients["c1"] = "src"
	link := filepath.Join(w.root, "b", "projects")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(link, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err == nil {
		t.Fatal("want a refusal")
	}
	w.wantClient("c1", "src")
	if w.index("tmux switch-client") >= 0 {
		t.Errorf("someone was moved: %q", w.events)
	}
	if !strings.Contains(w.shown["c1"], "do not share a projects folder") {
		t.Errorf("shown %q", w.shown)
	}
}

func TestTransferFollowFlag(t *testing.T) {
	w := newXferWorld(t)
	w.clients["c1"], w.clients["c2"], w.clients["c4"] = "src", swLobbySession, swLobbySession
	w.launchName, w.launchState = "src", "Idle"
	var out, errb bytes.Buffer
	if code := runTransferWith([]string{"src", "--follow", "c2", "-a", "b", "--follow", "c4"}, &out, &errb, w.load, w.depsFor); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	for _, c := range []string{"c1", "c2", "c4"} {
		w.wantClient(c, "src")
	}
}

func TestTransferCallerStaysPut(t *testing.T) {
	w := newXferWorld(t)
	w.caller = "other"
	w.clients["c1"], w.clients["c3"] = "src", "other"
	w.launchName, w.launchState = "src", "Idle"
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err != nil {
		t.Fatal(err)
	}
	w.wantClient("c3", "other")
	if w.index("tmux switch-client -c c3") >= 0 {
		t.Errorf("the caller was moved: %q", w.events)
	}
}

func TestTransferSecondIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, recorded string // what the running transfer calls its source
	}{
		{"same name", "src"},
		// Known by another name, it is only found by its session id.
		{"same id", "src-before"},
	} {
		for _, codex := range []bool{false, true} {
			w := codexWorld(t, 1)
			w.clients["c1"], w.clients["c2"] = "src", swLobbySession
			stubPidAlive(t, func(pid int) bool { return pid == os.Getpid() })
			first := inFlightTransfer{Source: tc.recorded, Target: "b", Clients: []string{"c2"}}
			if _, err := beginInFlight(transferInFlightDirFn(), xferID, first, w.clock); err != nil {
				t.Fatal(err)
			}
			file := w.inFlightFiles()[0]
			before, _ := os.ReadFile(file)

			_, err := transfer(w.cfg, w.deps(), "src", "", codex)
			if want := "a transfer of " + tc.recorded + " is already running"; err == nil || err.Error() != want {
				t.Fatalf("%s, codex %v: err = %v, want %q", tc.name, codex, err, want)
			}
			if len(w.touched()) != 0 {
				t.Fatalf("%s, codex %v: nothing may run: %q", tc.name, codex, w.touched())
			}
			w.wantClient("c1", "src")
			w.wantClient("c2", swLobbySession)
			if after, _ := os.ReadFile(file); !bytes.Equal(after, before) {
				t.Errorf("%s, codex %v: the running transfer's record changed: %s", tc.name, codex, after)
			}
			if !strings.Contains(w.shown["c1"], "already running") {
				t.Errorf("%s, codex %v: shown %q", tc.name, codex, w.shown)
			}
		}
	}
}

func TestInFlightRemovedAfterLanding(t *testing.T) {
	w := newXferWorld(t)
	stubPidAlive(t, func(pid int) bool { return pid == os.Getpid() })
	w.clients["c1"], w.clients["c2"] = "src", swLobbySession
	w.launchName, w.launchState = "src", "Idle"
	at := map[string][]inFlightTransfer{}
	w.onSwitch = func(_, session string) { at[session] = readInFlight(transferInFlightDirFn(), w.clock) }
	if _, _, err := transferTo(w.cfg, w.deps(), "src", "b", false, []string{"c2"}); err != nil {
		t.Fatal(err)
	}
	for _, sess := range []string{swLobbySession, "src"} {
		got := at[sess]
		if len(got) != 1 || got[0].Source != "src" || got[0].Target != "b" || !slices.Equal(got[0].Clients, []string{"c1", "c2"}) {
			t.Errorf("records at the switch to %s = %+v", sess, got)
		}
	}
	if f := w.inFlightFiles(); len(f) != 0 {
		t.Errorf("record left behind: %q", f)
	}
}

// Codex boots before anyone is parked; the client that asked for the transfer
// must already be held for that long.
func TestInFlightHoldsFollowersWhileCodexBoots(t *testing.T) {
	w := codexWorld(t, 1)
	stubPidAlive(t, func(pid int) bool { return pid == os.Getpid() })
	w.clients["c2"] = swLobbySession
	var got []inFlightTransfer
	w.onLaunch = func([]string) string {
		got = readInFlight(transferInFlightDirFn(), w.clock)
		return "src-codex"
	}
	if _, _, err := transferTo(w.cfg, w.deps(), "src", "", true, []string{"c2"}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Target != "codex" || !slices.Equal(got[0].Clients, []string{"c2"}) {
		t.Errorf("records during the launch = %+v", got)
	}
}

// Half way through, the source has no heartbeat and its backup is still
// needed. The refusal must name the running transfer, not tell the user to
// remove that backup.
func TestTransferSecondIsRefusedMidway(t *testing.T) {
	w := newXferWorld(t)
	stubPidAlive(t, func(pid int) bool { return pid == os.Getpid() })
	if _, err := beginInFlight(transferInFlightDirFn(), xferID, inFlightTransfer{Source: "src", Target: "b"}, w.clock); err != nil {
		t.Fatal(err)
	}
	dir := transferBackupDir(xferID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest"), []byte(w.jsonl+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "a transfer of src is already running"
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err == nil || err.Error() != want {
		t.Errorf("with a backup: err = %v, want %q", err, want)
	}
	if err := os.RemoveAll(w.hb); err != nil {
		t.Fatal(err)
	}
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err == nil || err.Error() != want {
		t.Errorf("with no heartbeat: err = %v, want %q", err, want)
	}
}

// Started by a head, the command has no terminal to print this on.
func TestTransferConfigErrorTellsWatchers(t *testing.T) {
	w := newXferWorld(t)
	w.clients["c1"] = "src"
	load := func() (Config, error) { return Config{}, errors.New("bad config") }
	var out, errb bytes.Buffer
	if code := runTransferWith([]string{"src"}, &out, &errb, load, w.depsFor); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	w.wantClient("c1", "src")
	if w.shown["c1"] != "bad config" || len(w.touched()) != 0 {
		t.Errorf("shown %q, events %q", w.shown, w.events)
	}
}

func TestTransferNoLobbyWaitsInTemporarySession(t *testing.T) {
	w := newXferWorld(t)
	w.noLobby = true
	w.clients["c1"] = "src"
	w.launchState = "Idle"
	temp := tempMovingSession()
	w.onLaunch = func([]string) string {
		w.wantClient("c1", temp)
		return "src"
	}
	if _, err := transfer(w.cfg, w.deps(), "src", "b", false); err != nil {
		t.Fatal(err)
	}
	w.wantClient("c1", "src")
	if w.alive[temp] {
		t.Errorf("temporary session not killed: %q", w.events)
	}
}

// Whoever opened the target while it booted is moved off before a rollback
// kills it: c1 was parked first, c5 came from elsewhere, c2 is the lobby's.
func TestTransferRollbackMovesClientsOffTarget(t *testing.T) {
	for _, noLobby := range []bool{false, true} {
		w := newXferWorld(t)
		w.noLobby = noLobby
		w.clients["c1"], w.clients["c2"], w.clients["c5"] = "src", "other", "other"
		w.launchState = "Starting"
		w.onLaunch = func(args []string) string {
			if containsSeq(args, "-a", "b") {
				for c := range w.clients {
					w.clients[c] = "src-b"
				}
				return "src-b"
			}
			return "src"
		}
		if _, _, err := transferTo(w.cfg, w.deps(), "src", "b", false, []string{"c2"}); err == nil {
			t.Fatal("want an error")
		}
		if w.index("tmux kill-session -t =src-b") < 0 {
			t.Fatalf("target not killed: %q", w.events)
		}
		for _, c := range []string{"c1", "c2", "c5"} {
			w.wantClient(c, "src")
			if !strings.HasPrefix(w.shown[c], "transfer failed, source restored: ") {
				t.Errorf("no lobby %v: %s shown %q", noLobby, c, w.shown[c])
			}
		}
		if w.alive[tempMovingSession()] {
			t.Errorf("no lobby %v: temporary session not killed", noLobby)
		}
	}
}

// Codex fails before (never ready) or after (the close fails) the source's
// clients are parked. Nobody is on the source here, so the waiting session
// has to be found for the target's client alone.
func TestTransferCodexFailureMovesClientsOffTarget(t *testing.T) {
	for _, noLobby := range []bool{false, true} {
		for _, closeFails := range []bool{false, true} {
			w := codexWorld(t, 1)
			w.noLobby = noLobby
			w.clients["c5"] = "other"
			if closeFails {
				w.killErr["src"] = errors.New("tmux busy")
			} else {
				w.launchState = "Error"
			}
			w.onLaunch = func([]string) string {
				w.clients["c5"] = "src-codex"
				return "src-codex"
			}
			if name, err := transfer(w.cfg, w.deps(), "src", "", true); name != "" || err == nil {
				t.Fatalf("transfer = %q, %v", name, err)
			}
			if w.alive["src-codex"] {
				t.Fatalf("target not killed: %q", w.events)
			}
			w.wantClient("c5", "src")
			if !strings.HasPrefix(w.shown["c5"], "transfer failed, source untouched: ") {
				t.Errorf("no lobby %v, close fails %v: shown %q", noLobby, closeFails, w.shown)
			}
			if w.alive[tempMovingSession()] {
				t.Errorf("no lobby %v, close fails %v: temporary session not killed", noLobby, closeFails)
			}
		}
	}
}

// Only the first line reaches a client's screen and the lobby's status row,
// so it has to be the one asking for something to be done.
func TestTransferCodexPromptErrorComesFirst(t *testing.T) {
	w := codexWorld(t, 1)
	w.clients["c1"] = "src"
	w.promptErr = errors.New("no pane")
	// Archiving the heartbeat fails, with the source already killed.
	if err := os.WriteFile(w.closed, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := runTransferWith([]string{"src", "--codex"}, &out, &errb, w.load, w.depsFor); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	const want = "the takeover prompt was not sent (no pane); paste it into src-codex yourself:"
	line, err := swTransferResult(out.String(), errb.String(), errors.New("exit status 1"))
	if line != "transferred src → src-codex (codex)" || err == nil || err.Error() != want {
		t.Errorf("the lobby reads %q, %v", line, err)
	}
	if !strings.HasPrefix(w.shown["c1"], want) {
		t.Errorf("shown %q", w.shown["c1"])
	}
	if !strings.Contains(errb.String(), "closing the source: ") {
		t.Errorf("the close error is lost: %q", errb.String())
	}
}

// Another transfer ran from start to finish between reading the heartbeat and
// recording this one: what was read no longer describes the source.
func TestTransferRefusesSourceThatChanged(t *testing.T) {
	for name, change := range map[string]func(w *xferWorld){
		"account": func(w *xferWorld) {
			rec := sessionRecord{SessionName: "src", SessionID: xferID, LaunchDir: w.work, ClaudeCwd: w.work, Account: "b", LastSeen: 2}
			if err := writeSessionRecord(w.hb, rec); err != nil {
				t.Fatal(err)
			}
		},
		"name": func(w *xferWorld) {
			if err := os.RemoveAll(w.hb); err != nil {
				t.Fatal(err)
			}
			rec := sessionRecord{SessionName: "src-2", SessionID: xferID, LaunchDir: w.work, ClaudeCwd: w.work, Account: "a", LastSeen: 2}
			if err := writeSessionRecord(w.hb, rec); err != nil {
				t.Fatal(err)
			}
		},
	} {
		for _, codex := range []bool{false, true} {
			w := codexWorld(t, 1)
			w.clients["c1"] = "src"
			d := w.deps()
			// Asked for after the heartbeat was read.
			d.callerSession = func() (string, error) { change(w); return "", nil }
			_, err := transfer(w.cfg, d, "src", "", codex)
			if want := "src changed while its transfer was starting; check it and try again"; err == nil || err.Error() != want {
				t.Errorf("%s, codex %v: err = %v, want %q", name, codex, err, want)
			}
			if len(w.touched()) != 0 {
				t.Errorf("%s, codex %v: nothing may run: %q", name, codex, w.touched())
			}
			if w.shown["c1"] == "" || len(w.inFlightFiles()) != 0 {
				t.Errorf("%s, codex %v: shown %q, records %q", name, codex, w.shown, w.inFlightFiles())
			}
		}
	}
}
