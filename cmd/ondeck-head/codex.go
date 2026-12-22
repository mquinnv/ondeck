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

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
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

type codexRepo struct{ dir, project, color, fg, branch, pr string }

var codexOrigin = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:)([a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+?)(?:\.git)?$`)

func codexRepoInfo(dir string, prev codexRepo, refresh bool) codexRepo {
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
	data, err := gitCmd(ctx, dir, "symbolic-ref", "--short", "HEAD").Output()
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
	origin, err := gitCmd(ctx, dir, "config", "--get", "remote.origin.url").Output()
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

func codexRows(v codexView, r codexRepo, elapsed time.Duration, mark, reason, note string, width, height int) string {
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
	if note != "" {
		// Right after the badge: the row's end is cut off on a narrow pane.
		project += "  ·  " + swWaitStyle.Bold(true).Render(note)
	}
	status := fmt.Sprintf(" %s  ·  Codex  ·  %s  %s", project, stateStyle.Bold(true).Render(v.state.Label()), elapsed.Round(time.Second))
	if v.model != "" {
		status += "  ·  " + promptEmphasisStyle.Render(v.model)
	}
	if r.branch != "" {
		status += "  ·  " + r.branch + r.pr
	}
	meter := "  " + codexMeters(v, max(1, width-4))
	task := "  " + promptEmphasisStyle.Render(v.task)
	if v.task == "" {
		task = "  Waiting for a task title"
	}
	controls := "  " + swBusyStyle.Bold(true).Render("d") + " defer  ·  " + swBusyStyle.Bold(true).Render("Enter") + " to return to Codex"
	if isDeferValue(mark) {
		controls = "  " + swWaitStyle.Bold(true).Render("DEFERRED") + "  ·  d resume"
		if reason != "" {
			controls += "  ·  " + stripControls(reason)
		}
	}
	if mark == deferWaitValue {
		controls = "  " + swWaitStyle.Bold(true).Render("WAIT") + "  ·  manage in lobby  ·  " + stripControls(reason)
	}
	rows := []string{status, meter, task, controls}
	for i, line := range rows {
		rows[i] = ansi.Truncate(line, max(1, width-1), "…")
	}
	return strings.Join(rows[:min(len(rows), max(1, height))], "\r\n")
}

// codexKeyNote is what the status row says after a key, until the next one.
func codexKeyNote(k byte) string {
	if k == 't' {
		return swTransferCodexRefusal
	}
	return ""
}

func runCodexHead(self, pane string) {
	if !paneIDRE.MatchString(self) || !paneIDRE.MatchString(pane) || self == pane {
		return
	}
	// Avoid terminal background queries competing with the head key reader.
	lipgloss.SetHasDarkBackground(true)
	stamp, watch := launchBinStamp()
	restart := false
	defer func() {
		if restart {
			restartSelf(os.Stderr)
		}
	}()
	keys := make(chan byte, 1)
	if old, err := term.MakeRaw(os.Stdin.Fd()); err == nil {
		defer term.Restore(os.Stdin.Fd(), old)
		go func() {
			var b [1]byte
			for {
				if _, err := os.Stdin.Read(b[:]); err != nil {
					return
				}
				keys <- b[0]
			}
		}()
	}
	fmt.Print("\033[?25l")
	defer fmt.Print("\033[?25h")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var repo codexRepo
	result := make(chan codexRepo, 1)
	var next, prNext, since time.Time
	busy := false
	last, meta, mark, note := "", "", "", ""
	for {
		raw, err := execTmux("display-message", "-p", "-t", pane, "#{pane_id}\t#{pane_dead}\t#{pane_current_path}\t#{"+deferOption+"}\t#{"+deferReasonOption+"}\t#{client_theme}\t#{pane_title}")
		if err != nil {
			<-ticker.C
			continue
		}
		fields := strings.SplitN(strings.TrimSuffix(raw, "\n"), "\t", 7)
		if len(fields) != 7 || fields[0] != pane || fields[1] == "1" {
			return
		}
		dir := fields[2]
		mark = fields[3]
		swApplyTheme(fields[5])
		v := parseCodexTitle(fields[6])
		now := time.Now()
		if watch && binChanged(stamp, now) {
			restart = true
			return
		}
		select {
		case res := <-result:
			busy = false
			if res.dir == dir {
				repo = res
			}
		default:
		}
		if !busy && (dir != repo.dir || now.After(next)) {
			busy = true
			next = now.Add(10 * time.Second)
			refresh := now.After(prNext)
			if refresh {
				prNext = now.Add(2 * time.Minute)
			}
			go func(prev codexRepo) { result <- codexRepoInfo(dir, prev, refresh) }(repo)
		}
		value := statePublishValue(v.state)
		if value != last {
			since = now
		}
		model := "Codex"
		if v.model != "" {
			model += " " + v.model
		}
		signature := model + "\t" + v.context + "\t" + repo.color
		if last != value || meta != signature {
			args, _ := statePublishArgs(self, value, since, false)
			for _, kv := range [][2]string{{infoModelOption, model}, {infoContextOption, v.context}, {infoColorOption, repo.color}} {
				args = append(args, ";", "set-option", "-t", self, kv[0], sanitizeOptionValue(kv[1]))
			}
			if _, err := execTmux(args...); err == nil {
				last = value
				meta = signature
			}
		}
		w, h, e := term.GetSize(os.Stdout.Fd())
		if e != nil {
			w, h = 80, 4
		}
		fmt.Print("\033[H\033[2J", codexRows(v, repo, now.Sub(since), mark, fields[4], note, w, h))
		select {
		case <-ticker.C:
		case k := <-keys:
			note = codexKeyNote(k)
			switch k {
			case 'd':
				if mark != deferWaitValue {
					execTmux(deferArgs(self, !isDeferValue(mark), "")...)
				}
			case 13, 27:
				execTmux("select-pane", "-t", pane)
			case 'R':
				restart = true
				return
			}
		}
	}
}
