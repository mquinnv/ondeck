package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func codexLaunchArgs(query string) []string {
	return append([]string{"--codex"}, launchArgs(query, "")...)
}

// The first terminal title component is always status.
// Never infer idle from a missing signal, or publish arbitrary pane text.
func codexState(title string) State {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "ready", "idle":
		return State{Kind: StateIdle}
	case "working", "thinking", "running":
		return State{Kind: StateThinking}
	case "waiting for approval", "approval needed", "approval", "needs approval", "awaiting approval":
		return State{Kind: StateBlocked, ToolName: "approval"}
	case "waiting for input", "needs input", "waiting", "input needed", "awaiting input", "question":
		return State{Kind: StateBlocked, ToolName: "input requested"}
	case "exited", "error":
		return State{Kind: StateError}
	default:
		return State{Kind: StateWaiting}
	}
}

type codexView struct {
	state                        State
	model, context, limits, task string
}

var codexContext = regexp.MustCompile(`^Context ([0-9]{1,3})% used$`)
var codexLimit = regexp.MustCompile(`(?i)^(5h|5-hour|weekly) [0-9]{1,3}% left$`)

// Codex omits unavailable windows and may shorten the trailing task name.
// The name can include separators, so stop parsing at the first free text.
func parseCodexTitle(title string) codexView {
	parts := strings.Split(stripControls(strings.TrimSpace(title)), " | ")
	v := codexView{state: codexState(parts[0])}
	if len(parts) < 2 || v.state.Kind == StateWaiting && parts[0] != "Starting" {
		return v
	}
	v.model = parts[1]
	for i, p := range parts[2:] {
		if m := codexContext.FindStringSubmatch(p); m != nil {
			v.context = m[1]
			continue
		}
		if codexLimit.MatchString(p) {
			if v.limits != "" {
				v.limits += " · "
			}
			v.limits += p
			continue
		}
		v.task = strings.Join(parts[i+2:], " | ")
		break
	}
	return v
}

// Codex can leave the terminal title at Working throughout a command
// approval. Only the active numbered menu counts, never an old prompt in
// the transcript. Fall back to the title if capture fails.
func codexPaneView(run tmuxRunner, pane, title string) codexView {
	v := parseCodexTitle(title)
	if v.state.Kind != StateThinking {
		return v
	}
	screen, err := run("capture-pane", "-p", "-J", "-t", pane)
	if err != nil {
		return v
	}
	body, ok := strings.CutSuffix(strings.TrimSpace(screen), "Press enter to confirm or esc to cancel")
	if !ok {
		return v
	}
	for _, line := range strings.Split(body, "\n") {
		if choice, ok := strings.CutPrefix(strings.TrimSpace(line), "›"); ok && codexMenuItemRe.MatchString(choice) {
			v.state = State{Kind: StateBlocked, ToolName: "approval"}
			break
		}
	}
	return v
}

type codexRepo struct {
	dir, project, color, fg, branch, pr, tree, gitDir string
	source                                            codexSource
}

var codexOrigin = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:)([a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+?)(?:\.git)?$`)

func codexRepoInfo(dir, pid string, prev codexRepo, refresh bool) codexRepo {
	tree, source := codexWorktree(dir, pid, prev.source)
	gitDir := dir
	if tree.path != "" {
		gitDir = tree.path
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	r := prev
	if prev.dir != dir {
		r = codexRepo{dir: dir, project: projectField(dir, "name")}
		if r.project == "" {
			r.project = stripControls(filepath.Base(dir))
		}
		r.color, r.fg = projectStyleFor(ctx, dir)
		refresh = true
	}
	if gitDir != prev.gitDir {
		refresh = true
	}
	r.gitDir, r.tree, r.source = gitDir, stripControls(tree.name), source
	data, err := gitCmd(ctx, gitDir, "symbolic-ref", "--short", "HEAD").Output()
	if err != nil {
		r.branch = ""
		r.pr = ""
		return r
	}
	branch := stripControls(strings.TrimSpace(string(data)))
	if branch == r.branch && !refresh {
		return r
	}
	r.branch = branch
	r.pr = ""
	origin, err := gitCmd(ctx, gitDir, "config", "--get", "remote.origin.url").Output()
	match := codexOrigin.FindStringSubmatch(strings.TrimSpace(string(origin)))
	if err != nil || match == nil || branch == "main" || branch == "master" || strings.HasPrefix(branch, "-") {
		return r
	}
	cmd := exec.CommandContext(ctx, "gh", "pr", "view", "--repo", "github.com/"+match[1], "--json", "number,state,isDraft,headRefName", "--", branch)
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1")
	out, err := cmd.Output()
	var p struct {
		Number             int
		State, HeadRefName string
		IsDraft            bool
	}
	if err == nil && json.Unmarshal(out, &p) == nil && p.Number > 0 && p.HeadRefName == branch {
		if p.IsDraft {
			p.State = "DRAFT"
		}
		r.pr = fmt.Sprintf(" · PR #%d %s", p.Number, stripControls(p.State))
	}
	return r
}

// Codex reports remaining quota. All ondeck bars fill as usage increases.
// Only draw windows present in the title, keeping numeric values on narrow panes.
func codexMeters(v codexView, width int) string {
	type gauge struct {
		label, short string
		used         int
	}
	var gauges []gauge
	if pct, err := strconv.Atoi(v.context); err == nil && pct >= 0 && pct <= 100 {
		gauges = append(gauges, gauge{"Context", "ctx", pct})
	}
	for _, limit := range strings.Split(v.limits, " · ") {
		fields := strings.Fields(limit)
		if len(fields) != 3 {
			continue
		}
		left, err := strconv.Atoi(strings.TrimSuffix(fields[1], "%"))
		if err != nil || left < 0 || left > 100 {
			continue
		}
		label, short := "weekly", "wk"
		if !strings.EqualFold(fields[0], "weekly") {
			label, short = "5h", "5h"
		}
		gauges = append(gauges, gauge{label, short, 100 - left})
	}
	if len(gauges) == 0 {
		return ""
	}
	build := func(compact bool, barWidth int) string {
		var parts []string
		for _, g := range gauges {
			label := g.label
			suffix := fmt.Sprintf("%d%% used", g.used)
			if compact {
				label = g.short
				suffix = fmt.Sprintf("%d%%", g.used)
			} else if g.short != "ctx" {
				suffix += fmt.Sprintf(" (%d%% left)", 100-g.used)
			}
			bar := ""
			if barWidth > 0 {
				bar = renderBar(barWidth, float64(g.used), thresholdColor(float64(g.used))) + " "
			}
			parts = append(parts, label+" "+bar+suffix)
		}
		return strings.Join(parts, " · ")
	}
	compact := ansi.StringWidth(build(false, 0))+7*len(gauges) > width
	space := width - ansi.StringWidth(build(compact, 0))
	return build(compact, max(0, space/len(gauges)-1))
}

func codexRows(v codexView, r codexRepo, elapsed time.Duration, mark, reason string, width, height int) string {
	bg, fg := "#087f77", "#ffffff"
	if r.color != "" {
		bg, fg = "#"+r.color, r.fg
	}
	badge := lipgloss.NewStyle().Background(lipgloss.Color(bg)).Foreground(lipgloss.Color(fg)).Bold(true)
	project := badge.Render(" " + r.project + " ")
	_, stateStyle := swRowState(swSession{State: statePublishValue(v.state)}, time.Time{}, false)
	if v.state.Kind == StateError {
		stateStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#EF4444"))
	}
	status := fmt.Sprintf(" %s  ·  Codex  ·  %s  %s", project, stateStyle.Bold(true).Render(v.state.Label()), elapsed.Round(time.Second))
	if r.tree != "" {
		status += "  ·  " + chipSegment(r.branch, r.tree, max(1, width-ansi.StringWidth(status)-6)) + r.pr
	}
	if v.model != "" {
		status += "  ·  " + promptEmphasisStyle.Render(v.model)
	}
	if r.branch != "" && r.tree == "" {
		status += "  ·  " + r.branch + r.pr
	}
	meter := "  " + codexMeters(v, max(1, width-4))
	task := "  " + promptEmphasisStyle.Render(v.task)
	if v.task == "" {
		task = "  Waiting for a task title"
	}
	controls := "  " + swBusyStyle.Bold(true).Render("d") + " defer  ·  s sleep  ·  x /done  ·  X force end  ·  t shell  ·  ? help  ·  Enter Codex"
	if isDeferValue(mark) {
		controls = "  " + swWaitStyle.Bold(true).Render("DEFERRED") + "  ·  d resume · S sleep · t shell · ? help"
		if reason != "" {
			controls += "  ·  " + stripControls(reason)
		}
	}
	if mark == deferWaitValue {
		controls = "  " + swWaitStyle.Bold(true).Render("WAIT") + "  ·  D edit · S sleep · t shell · ? help  ·  " + stripControls(reason)
	}
	rows := []string{status, meter, task, controls}
	for i, line := range rows {
		rows[i] = ansi.Truncate(line, max(1, width-1), "…")
	}
	return strings.Join(rows[:min(len(rows), max(1, height))], "\r\n")
}

type codexHead struct {
	self, pane          string
	stamp               binStamp
	watch, restart      bool
	repo                codexRepo
	next, prNext, since time.Time
	last, meta          string
	fetching            bool
	v                   codexView
	sess                swSession
	// Share the defer editor and watcher. Never enable Claude prompt nudges.
	editor                  model
	width, height, offset   int
	help                    bool
	note                    string
	forceUntil, submitted   time.Time
	working, ready, pending bool
}

func runCodexHead(self, pane string) {
	if !paneIDRE.MatchString(self) || !paneIDRE.MatchString(pane) || self == pane {
		return
	}
	lipgloss.SetHasDarkBackground(true)
	cfg, _ := loadConfig()
	wd, _ := os.Getwd()
	h := &codexHead{self: self, pane: pane, width: 80, height: 4}
	h.stamp, h.watch = launchBinStamp()
	h.editor = model{selfPane: self, shellSplitSize: shellSplitSize(projectConfigPath(wd), cfg.Launch.ShellSize), deferPresets: cfg.Defer.Presets, events: eventReaderFor(eventLogPathFn())}
	if _, err := tea.NewProgram(h, tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if h.restart {
		restartSelf(os.Stderr)
	}
}

type codexTick struct{}

func (h *codexHead) Init() tea.Cmd { return func() tea.Msg { return codexTick{} } }

func (h *codexHead) poll() tea.Cmd {
	now := time.Now()
	if h.watch && !h.pending && binChanged(h.stamp, now) {
		h.restart = true
		return tea.Quit
	}
	tick := tea.Tick(time.Second, func(time.Time) tea.Msg { return codexTick{} })
	raw, err := execTmux("display-message", "-p", "-t", h.pane, "#{pane_id}\t#{pane_dead}\t#{pane_current_path}\t#{session_name}\t#{session_created}\t#{client_theme}\t#{"+conductOption+"}\t#{"+parentOption+"}\t#{pane_pid}\t"+deferMarkFormat()+"\t#{pane_title}")
	if err != nil {
		h.forceUntil = time.Time{}
		return tick
	}
	f := strings.SplitN(strings.TrimSuffix(raw, "\n"), "\t", 10+deferMarkFields)
	if len(f) != 10+deferMarkFields || f[0] != h.pane || f[1] == "1" {
		return tea.Quit
	}
	dir := f[2]
	swApplyTheme(f[5])
	h.v = codexPaneView(execTmux, h.pane, f[len(f)-1])
	created, _ := strconv.ParseInt(f[4], 10, 64)
	ctx := -1
	if h.v.context != "" {
		ctx, _ = strconv.Atoi(h.v.context)
	}
	value := statePublishValue(h.v.state)
	label := strings.TrimSpace("Codex " + h.v.model)
	h.sess = swSession{Codex: true, ClaudePane: h.pane, HeadPane: h.self, Name: f[3], Created: created, State: value, Color: h.repo.color, Model: label, Context: ctx, Parent: f[7]}
	m := &h.editor
	m.sessionName, m.paneDir, m.state, m.conductRaw = f[3], dir, h.v.state, f[6]
	m.deferMark = parseDeferMark(strings.Join(f[9:len(f)-1], "\t"))
	if m.deferPrompting || m.deferMark.Link.set() {
		h.loadFleet()
	}
	if value != h.last {
		h.since = now
	}
	signature := label + "\t" + h.v.context + "\t" + h.repo.color
	if h.last != value || h.meta != signature {
		args, _ := statePublishArgs(h.self, value, h.since, false)
		for _, kv := range [][2]string{{infoModelOption, label}, {infoContextOption, h.v.context}, {infoColorOption, h.repo.color}} {
			args = append(args, ";", "set-option", "-t", h.self, kv[0], sanitizeOptionValue(kv[1]))
		}
		if _, err := execTmux(args...); err == nil {
			h.last, h.meta = value, signature
		}
	}
	h.observe(now)
	var fetch tea.Cmd
	if !h.fetching && (dir != h.repo.dir || now.After(h.next)) {
		h.fetching = true
		h.next = now.Add(10 * time.Second)
		refresh := now.After(h.prNext)
		if refresh {
			h.prNext = now.Add(2 * time.Minute)
		}
		prev := h.repo
		fetch = func() tea.Msg { return codexRepoInfo(dir, f[8], prev, refresh) }
	}
	return tea.Batch(tick, fetch, m.watchDefer(now, true))
}

func (h *codexHead) loadFleet() {
	raw, err := execTmux("list-sessions", "-F", fleetFormat)
	h.editor.fleet, h.editor.fleetOK = parseFleet(raw), err == nil
	h.editor.asleep = sleepingSetOf(readSleepRecords(sleepDirFn()))
}

func (h *codexHead) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		h.width, h.height = v.Width, v.Height
	case codexTick:
		return h, h.poll()
	case codexRepo:
		h.fetching = false
		if v.dir == h.editor.paneDir {
			h.repo = v
		}
	case tea.KeyMsg:
		return h, h.key(v, time.Now())
	case shellSplitMsg:
		h.note = v.note
	case deferReleasedMsg:
		if !v.cleared {
			h.editor.deferRelease = watchNone
		}
	case sleepFailedMsg:
		h.pending = false
		h.note = v.err.Error()
	case killFailedMsg:
		h.pending = false
		h.note = v.err.Error()
	case codexSent:
		h.pending = false
		if v.err != nil {
			h.note = v.err.Error()
		} else {
			h.submitted = time.Now()
		}
	}
	return h, nil
}
