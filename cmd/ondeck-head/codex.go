package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

type codexRepo struct{ dir, project, color, branch, pr string }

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
		r.color, _ = projectStyleFor(ctx, dir)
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

func codexRows(v codexView, r codexRepo, elapsed time.Duration, mark, reason string, width, height int) string {
	project := r.project
	if r.color != "" {
		project = lipgloss.NewStyle().Foreground(lipgloss.Color("#" + r.color)).Bold(true).Render(project)
	}
	status := fmt.Sprintf("  %s  ·  Codex  ·  %s  %s", project, v.state.Label(), elapsed.Round(time.Second))
	if r.branch != "" {
		status += "  ·  " + r.branch + r.pr
	}
	meter := "  " + v.model
	if v.context != "" {
		meter += "  ·  Context " + v.context + "% used"
	}
	if v.limits != "" {
		meter += "  ·  " + v.limits
	}
	task := "  " + v.task
	if v.task == "" {
		task = "  Waiting for a task title"
	}
	controls := "  d defer  ·  Enter to return to Codex"
	if isDeferValue(mark) {
		controls = "  DEFERRED  ·  d resume  ·  " + stripControls(reason)
	}
	if mark == deferWaitValue {
		controls = "  WAIT  ·  manage in lobby  ·  " + stripControls(reason)
	}
	rows := []string{status, meter, task, controls}
	for i, line := range rows {
		rows[i] = ansi.Truncate(line, max(1, width-1), "…")
	}
	return strings.Join(rows[:min(len(rows), max(1, height))], "\r\n")
}

func runCodexHead(self, pane string) {
	if !paneIDRE.MatchString(self) || !paneIDRE.MatchString(pane) || self == pane {
		return
	}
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
	last, meta, mark := "", "", ""
	for {
		raw, err := execTmux("display-message", "-p", "-t", pane, "#{pane_id}\t#{pane_dead}\t#{pane_current_path}\t#{"+deferOption+"}\t#{"+deferReasonOption+"}\t#{pane_title}")
		if err != nil {
			<-ticker.C
			continue
		}
		fields := strings.SplitN(strings.TrimSuffix(raw, "\n"), "\t", 6)
		if len(fields) != 6 || fields[0] != pane || fields[1] == "1" {
			return
		}
		dir := fields[2]
		mark = fields[3]
		v := parseCodexTitle(fields[5])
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
		fmt.Print("\033[H\033[2J", codexRows(v, repo, now.Sub(since), mark, fields[4], w, h))
		select {
		case <-ticker.C:
		case k := <-keys:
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
