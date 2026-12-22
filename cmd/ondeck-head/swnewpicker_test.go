package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// swPickRoot makes a launch.project_dirs root holding the named git
// checkouts and returns it.
func swPickRoot(t *testing.T, names ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, n := range names {
		if err := os.MkdirAll(filepath.Join(root, n, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// swPickModel is a lobby with projects under one root and the given
// `claude:` block.
func swPickModel(t *testing.T, cc ClaudeConfig) swModel {
	t.Helper()
	m := newSwModelFor("%9", cc)
	m.width, m.height = 100, 30
	m.cond.client = "/dev/ttys001"
	m.projectDirs = []string{swPickRoot(t, "alpha", "beta", "api-gateway", "zapi")}
	return m
}

// swPickAccounts has "home" (the default) and "work".
func swPickAccounts() ClaudeConfig {
	return ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{
		"home": {},
		"work": {ConfigDir: "~/.claude-work"},
	}}
}

func swRunes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func swPickPress(t *testing.T, m swModel, keys ...tea.KeyMsg) (swModel, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		var next tea.Model
		next, cmd = m.Update(k)
		m = next.(swModel)
	}
	return m, cmd
}

// swCaptureLaunch swaps swLaunch for one that records its arguments, runs
// cmd, and returns what was launched.
func swCaptureLaunch(t *testing.T, cmd tea.Cmd) (query, account string) {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a launch command, got nil")
	}
	orig := swLaunch
	t.Cleanup(func() { swLaunch = orig })
	swLaunch = func(_ context.Context, q, a string) (string, error) {
		query, account = q, a
		return "new", nil
	}
	if _, ok := cmd().(swCreateMsg); !ok {
		t.Fatal("launch command did not return a swCreateMsg")
	}
	return query, account
}

func TestSwFilterProjects(t *testing.T) {
	ps := []remoteProject{{Name: "alpha"}, {Name: "api-gateway"}, {Name: "beta"}, {Name: "zapi"}, {Name: "API"}}
	names := func(idx []int) []string {
		var out []string
		for _, i := range idx {
			out = append(out, ps[i].Name)
		}
		return out
	}
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{"", []string{"alpha", "api-gateway", "beta", "zapi", "API"}},
		{"  ", []string{"alpha", "api-gateway", "beta", "zapi", "API"}},
		// Prefix matches first, then substrings, each in listing order.
		{"api", []string{"api-gateway", "API", "zapi"}},
		{"A", []string{"alpha", "api-gateway", "API", "beta", "zapi"}},
		{"nope", nil},
	} {
		if got := names(swFilterProjects(ps, tc.q)); !slices.Equal(got, tc.want) {
			t.Errorf("filter %q = %v, want %v", tc.q, got, tc.want)
		}
	}
}

func TestLaunchArgs(t *testing.T) {
	if got, want := launchArgs("api", ""), []string{"-n", "-d", "--", "api"}; !slices.Equal(got, want) {
		t.Errorf("no account: %v, want %v", got, want)
	}
	if got, want := launchArgs("/p/api", "work"), []string{"-n", "-d", "-a", "work", "--", "/p/api"}; !slices.Equal(got, want) {
		t.Errorf("with account: %v, want %v", got, want)
	}
	// A query that looks like a flag stays behind --.
	if got := launchArgs("-a", ""); got[len(got)-2] != "--" {
		t.Errorf("query must follow --: %v", got)
	}
}

func TestSwNewPickerOpensWithProjects(t *testing.T) {
	m, _ := swPickPress(t, swPickModel(t, ClaudeConfig{}), swRunes("n"), palEnter)
	if !m.creating {
		t.Fatal("n must open the picker")
	}
	if len(m.newPick.projects) != 4 || len(m.newPick.matches) != 4 {
		t.Fatalf("picker must list every project: %+v", m.newPick)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"┌ New session ─", "alpha", "api-gateway", "zapi", "esc back"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
	// Even a single Claude account can switch to ChatGPT.
	if !strings.Contains(view, "account: Claude") || !strings.Contains(view, "←→ account") {
		t.Errorf("a single-account picker must show the account line:\n%s", view)
	}
}

func TestSwNewPickerFilterAndEnterLaunchesHighlighted(t *testing.T) {
	m := swPickModel(t, ClaudeConfig{})
	m, _ = swPickPress(t, m, swRunes("n"), palEnter, swRunes("a"), swRunes("p"), swRunes("i"))
	if got := m.newPick.projects[m.newPick.matches[0]].Name; got != "api-gateway" || len(m.newPick.matches) != 2 {
		t.Fatalf("filter api: first %q, %d matches", got, len(m.newPick.matches))
	}
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.creating || !m.createBusy {
		t.Errorf("enter must close the picker and start a launch: creating=%v busy=%v", m.creating, m.createBusy)
	}
	q, a := swCaptureLaunch(t, cmd)
	if filepath.Base(q) != "zapi" || !filepath.IsAbs(q) || a != "" {
		t.Errorf("launched %q on %q, want zapi's path with no account", q, a)
	}
}

func TestSwNewPickerCursorKeys(t *testing.T) {
	m, _ := swPickPress(t, swPickModel(t, ClaudeConfig{}), swRunes("n"), palEnter,
		tea.KeyMsg{Type: tea.KeyCtrlN}, tea.KeyMsg{Type: tea.KeyCtrlN}, tea.KeyMsg{Type: tea.KeyUp})
	if m.newPick.cursor != 1 {
		t.Errorf("cursor = %d, want 1", m.newPick.cursor)
	}
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyCtrlP}, tea.KeyMsg{Type: tea.KeyCtrlP})
	if m.newPick.cursor != 0 {
		t.Errorf("cursor must clamp at the top, got %d", m.newPick.cursor)
	}
	// Typing resets the highlight to the best match.
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyDown}, swRunes("b"))
	if m.newPick.cursor != 0 || m.createInput != "b" {
		t.Errorf("typing must reset the cursor: cursor=%d input=%q", m.newPick.cursor, m.createInput)
	}
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.createInput != "" || len(m.newPick.matches) != 4 {
		t.Errorf("backspace must edit the filter: input=%q matches=%d", m.createInput, len(m.newPick.matches))
	}
}

func TestSwNewPickerNoMatchLaunchesTypedText(t *testing.T) {
	m, _ := swPickPress(t, swPickModel(t, ClaudeConfig{}), swRunes("n"), palEnter, swRunes("~/elsewhere"))
	if len(m.newPick.matches) != 0 {
		t.Fatalf("expected no matches, got %d", len(m.newPick.matches))
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "as a query") {
		t.Errorf("the view must say enter launches the text as a query:\n%s", view)
	}
	_, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if q, a := swCaptureLaunch(t, cmd); q != "~/elsewhere" || a != "" {
		t.Errorf("launched %q on %q, want the typed text", q, a)
	}
}

func TestSwNewPickerEscCancels(t *testing.T) {
	m, cmd := swPickPress(t, swPickModel(t, swPickAccounts()), swRunes("n"), palEnter, swRunes("al"), tea.KeyMsg{Type: tea.KeyEsc})
	if m.creating || m.createInput != "" || m.createBusy || cmd != nil || m.newPick.projects != nil {
		t.Errorf("esc must close and reset without launching: %+v", m.newPick)
	}
}

func TestSwNewPickerArrowsCycleAccounts(t *testing.T) {
	m, _ := swPickPress(t, swPickModel(t, swPickAccounts()), swRunes("n"), palEnter)
	if m.newPick.account != "" {
		t.Fatalf("picker must start on project default, got %q", m.newPick.account)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "account: project default") || !strings.Contains(view, "←→ account") {
		t.Errorf("multi-account picker must show the account line:\n%s", view)
	}
	right, left := tea.KeyMsg{Type: tea.KeyRight}, tea.KeyMsg{Type: tea.KeyLeft}
	var seen []string
	for range 4 {
		m, _ = swPickPress(t, m, right)
		seen = append(seen, m.newPick.account)
	}
	if want := []string{"home", "work", codexChoice, ""}; !slices.Equal(seen, want) {
		t.Errorf("right cycle = %q, want %q", seen, want)
	}
	m, _ = swPickPress(t, m, left)
	if m.newPick.account != codexChoice || !strings.Contains(ansi.Strip(m.View()), "account: ChatGPT") {
		t.Fatal("missing ChatGPT")
	}
	m, _ = swPickPress(t, m, left)
	if m.newPick.account != "work" {
		t.Errorf("left from project default = %q, want work", m.newPick.account)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "account: Claude work") {
		t.Errorf("account line must name the choice:\n%s", view)
	}
	_, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if q, a := swCaptureLaunch(t, cmd); filepath.Base(q) != "alpha" || a != "work" {
		t.Errorf("launched %q on %q, want alpha on work", q, a)
	}
}

func TestSwNewPickerArrowSingleAccount(t *testing.T) {
	m, _ := swPickPress(t, swPickModel(t, ClaudeConfig{}), swRunes("n"), palEnter, tea.KeyMsg{Type: tea.KeyRight})
	if m.newPick.account != codexChoice || m.createInput != "" {
		t.Errorf("right in a single-account picker must choose ChatGPT: account=%q input=%q", m.newPick.account, m.createInput)
	}
}

// The picker's own keys, with no morph: in one, every letter is text.
func TestSwNewPickerNFocusesAccounts(t *testing.T) {
	m := swPickModel(t, swPickAccounts())
	m.openNewPicker(true, time.Now())
	if !m.creating || !m.newPick.accountsFocus {
		t.Fatal("N must open the picker on the account list")
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "▸ project default") || !strings.Contains(view, "work") || strings.Contains(view, "api-gateway") {
		t.Errorf("N must list accounts, not projects:\n%s", view)
	}
	// Typed letters do not land in the filter while the accounts have focus.
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyDown}, tea.KeyMsg{Type: tea.KeyDown}, swRunes("x"))
	if m.createInput != "" {
		t.Errorf("account focus must not type into the filter: %q", m.createInput)
	}
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.newPick.accountsFocus || m.newPick.account != "work" || !m.creating {
		t.Fatalf("enter must pick work and move to the projects: %+v cmd=%v", m.newPick, cmd != nil)
	}
	_, cmd = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if _, a := swCaptureLaunch(t, cmd); a != "work" {
		t.Errorf("launch account = %q, want work", a)
	}

	// Esc on the account list closes the picker.
	m, _ = swPickPress(t, swPickModel(t, swPickAccounts()), swRunes("N"), palEnter, tea.KeyMsg{Type: tea.KeyEsc})
	if m.creating {
		t.Error("esc on the account list must close the picker")
	}
}

func TestSwNewPickerNSingleAccountIsN(t *testing.T) {
	m, _ := swPickPress(t, swPickModel(t, ClaudeConfig{}), swRunes("N"), palEnter)
	if !m.creating || m.newPick.accountsFocus {
		t.Errorf("N with one account must open the plain project picker: %+v", m.newPick)
	}
}

func TestSwNewPickerPreselectsWhenDefaultMaxed(t *testing.T) {
	now := time.Now()
	maxed := RateLimits{FiveHour: Window{UsedPercent: 100, Used: 100, ResetsAt: now.Add(time.Hour)}}
	ok := RateLimits{FiveHour: Window{UsedPercent: 12, Used: 12, ResetsAt: now.Add(time.Hour)}, SevenDay: Window{UsedPercent: 40, ResetsAt: now.Add(48 * time.Hour)}}

	cc := ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{
		"home": {}, "alt": {ConfigDir: "~/.claude-alt"}, "work": {ConfigDir: "~/.claude-work"},
	}}
	m := swPickModel(t, cc)
	m.meters("home").rateOK, m.meters("home").rateLimits = true, maxed
	m.meters("alt").rateOK, m.meters("alt").rateLimits = true, maxed
	m.meters("work").rateOK, m.meters("work").rateLimits = true, ok
	m, _ = swPickPress(t, m, swRunes("n"), palEnter)
	if m.newPick.account != "work" || m.newPick.why != preselectDefaultMaxed {
		t.Fatalf("maxed default must preselect the first unmaxed account: %+v", m.newPick)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"account: Claude work", "5h 12% · wk 40%", "(default maxed)"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}

	// N starts its account cursor on the preselection.
	m2 := swPickModel(t, cc)
	*m2.meters("home") = *m.meters("home")
	*m2.meters("work") = *m.meters("work")
	m2, _ = swPickPress(t, m2, swRunes("N"), palEnter)
	if got := swNewPickChoices(cc)[m2.newPick.acctCursor]; got != "work" {
		t.Errorf("N cursor on %q, want work", got)
	}

	// Weekly maxed counts too; a reset window does not.
	m = swPickModel(t, swPickAccounts())
	m.meters("home").rateOK = true
	m.meters("home").rateLimits = RateLimits{SevenDay: Window{UsedPercent: 100, ResetsAt: now.Add(time.Hour)}}
	m.meters("work").rateOK, m.meters("work").rateLimits = true, ok
	if m, _ = swPickPress(t, m, swRunes("n"), palEnter); m.newPick.account != "work" {
		t.Errorf("weekly-maxed default must preselect work, got %q", m.newPick.account)
	}
	m = swPickModel(t, swPickAccounts())
	m.meters("home").rateOK = true
	m.meters("home").rateLimits = RateLimits{FiveHour: Window{UsedPercent: 100, ResetsAt: now.Add(-time.Minute)}}
	if m, _ = swPickPress(t, m, swRunes("n"), palEnter); m.newPick.account != "" || m.newPick.why != preselectNone {
		t.Errorf("a reset window is not maxed: %+v", m.newPick)
	}

	// Default not maxed, or its meters unknown: project default stays.
	m = swPickModel(t, swPickAccounts())
	if m, _ = swPickPress(t, m, swRunes("n"), palEnter); m.newPick.account != "" || m.newPick.why != preselectNone {
		t.Errorf("unknown default meters must not preselect: %+v", m.newPick)
	}
}

func TestSwNewPickerWindowFitsHeight(t *testing.T) {
	var names []string
	for _, c := range "abcdefghijklmnopqrstuvwxyz" {
		names = append(names, "p"+string(c))
	}
	m := newSwModelFor("%9", ClaudeConfig{})
	m.width, m.height = 80, 12
	m.projectDirs = []string{swPickRoot(t, names...)}
	m, _ = swPickPress(t, m, swRunes("n"), palEnter)
	for range 20 {
		m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyDown})
	}
	view := ansi.Strip(m.View())
	if got := len(strings.Split(view, "\n")); got > m.height {
		t.Errorf("view is %d lines, more than the %d-line pane:\n%s", got, m.height, view)
	}
	if !strings.Contains(view, "▸ pu") || !strings.Contains(view, "more") {
		t.Errorf("the highlighted row and a more line must be on screen:\n%s", view)
	}
}

func TestSwPickWindow(t *testing.T) {
	for _, tc := range []struct{ n, rows, cursor, start, end int }{
		{3, 5, 2, 0, 3},
		{10, 4, 0, 0, 4},
		{10, 4, 5, 3, 7},
		{10, 4, 9, 6, 10},
	} {
		if s, e := swPickWindow(tc.n, tc.rows, tc.cursor); s != tc.start || e != tc.end {
			t.Errorf("swPickWindow(%d,%d,%d) = %d,%d want %d,%d", tc.n, tc.rows, tc.cursor, s, e, tc.start, tc.end)
		}
	}
}

func TestPreselectAccount(t *testing.T) {
	cc := ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{
		"home": {}, "alt": {ConfigDir: "~/.claude-alt"}, "work": {ConfigDir: "~/.claude-work"},
	}}
	for _, tc := range []struct {
		name   string
		states map[string]acctMeterState
		want   string
		maxed  bool
	}{
		{"default free", map[string]acctMeterState{"home": acctFree}, "", false},
		{"default unknown", map[string]acctMeterState{}, "", false},
		// Names order is alt, home, work: alt is maxed, so work.
		{"first free other", map[string]acctMeterState{"home": acctMaxed, "alt": acctMaxed, "work": acctFree}, "work", true},
		{"free beats earlier unknown", map[string]acctMeterState{"home": acctMaxed, "work": acctFree}, "work", true},
		{"else first unknown", map[string]acctMeterState{"home": acctMaxed, "work": acctMaxed}, "alt", true},
		{"all maxed", map[string]acctMeterState{"home": acctMaxed, "alt": acctMaxed, "work": acctMaxed}, "", true},
	} {
		got, why := preselectAccount(cc, func(n string) acctMeter { return acctMeter{State: tc.states[n]} })
		if maxed := why == preselectDefaultMaxed; got != tc.want || maxed != tc.maxed {
			t.Errorf("%s: got %q, %v; want %q, %v", tc.name, got, maxed, tc.want, tc.maxed)
		}
	}
	single := ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{"home": {}}}
	if got, why := preselectAccount(single, func(string) acctMeter { return acctMeter{State: acctMaxed} }); got != "" || why != preselectNone {
		t.Errorf("single account: got %q, %v; want no preselection", got, why)
	}
}

// The phone's New picker decides from what the lobby publishes
// (webAccounts), the lobby's own picker from its meters; both go through
// preselectAccount and must land on the same account, including for an
// account that has no meter row on screen (published badge-only).
func TestRemoteAccountChoicesAgreeWithLobby(t *testing.T) {
	now := time.Now()
	maxed := RateLimits{FiveHour: Window{UsedPercent: 100, ResetsAt: now.Add(time.Hour)}}
	free := RateLimits{FiveHour: Window{UsedPercent: 12, ResetsAt: now.Add(time.Hour)}, SevenDay: Window{UsedPercent: 40, ResetsAt: now.Add(48 * time.Hour)}}
	cc := ClaudeConfig{DefaultAccount: "home", Accounts: map[string]ClaudeAccount{
		"home": {}, "alt": {ConfigDir: "~/.claude-alt"}, "work": {ConfigDir: "~/.claude-work"},
	}}
	type meter struct {
		ok bool
		rl RateLimits
	}
	for _, tc := range []map[string]meter{
		{"home": {true, maxed}, "alt": {true, maxed}, "work": {true, free}},
		{"home": {true, maxed}, "work": {true, maxed}},
		{"home": {true, free}, "work": {true, free}},
		{"home": {false, RateLimits{}}},
	} {
		m := swPickModel(t, cc)
		for n, mt := range tc {
			m.meters(n).rateOK, m.meters(n).rateLimits = mt.ok, mt.rl
		}
		wantAcct, wantMaxed := m.swPreselectAccount(now)
		accts, got, gotMaxed := remoteAccountChoices(cc, m.webAccounts(), now)
		if got != wantAcct || gotMaxed != wantMaxed {
			t.Errorf("%v: web preselects %q, %v; lobby %q, %v", tc, got, gotMaxed, wantAcct, wantMaxed)
		}
		for _, a := range accts {
			if a.Maxed != swAccountMaxed(m.meters(a.Name), now) {
				t.Errorf("%v: %s maxed = %v, lobby says %v", tc, a.Name, a.Maxed, !a.Maxed)
			}
		}
	}
}

func TestSwNewPickerLeastUsedText(t *testing.T) {
	cc := swPickAccounts()
	m := swPickModel(t, cc)
	if got := m.accountChoiceText("", time.Now()); got != "project default" {
		t.Errorf("project mode text = %q, want project default", got)
	}
	cc.Select = selectLeastUsed
	m = swPickModel(t, cc)
	if got := m.accountChoiceText("", time.Now()); got != "auto (least used)" {
		t.Errorf("least_used text = %q, want auto (least used)", got)
	}
}

// The picker is a centered box that lists projects under their folder, with
// names in full, and does not resize as the filter narrows.
func TestSwNewPickerBoxGroupsByFolder(t *testing.T) {
	long := "claude-code-google-workspace-and-then-some"
	m := swPickModel(t, ClaudeConfig{})
	m.width, m.height = 160, 40
	m.creating = true
	m.newPick.projects = []remoteProject{
		{Name: "alpha", Group: "~/Projects"},
		{Name: long, Group: "~/Projects"},
		{Name: "xbee", Group: "~/Projects"},
		{Name: "beejax", Group: "~/Projects/org"},
	}
	m.refilter()
	view := ansi.Strip(m.View())
	for _, want := range []string{long, "── ~/Projects ─", "── ~/Projects/org ─", "┌ New session ─"} {
		if strings.Count(view, want) != 1 {
			t.Errorf("want %q exactly once:\n%s", want, view)
		}
	}
	corner := func(v string) (x, y, h int) {
		y = -1
		for i, l := range strings.Split(v, "\n") {
			if before, _, ok := strings.Cut(l, "┌ New session"); ok {
				x, y = ansi.StringWidth(before), i
			}
			if y >= 0 && strings.Contains(l, "└") {
				return x, y, i - y + 1
			}
		}
		t.Fatalf("no box:\n%s", v)
		return
	}
	x, y, h := corner(view)
	if boxW := ansi.StringWidth(strings.TrimSpace(strings.Split(view, "\n")[y])); x != (160-boxW)/2 || y != (40-h)/2 {
		t.Errorf("box at %d,%d is not centered:\n%s", x, y, view)
	}

	// "bee" prefix-matches beejax only, so its folder leads.
	m, _ = swPickPress(t, m, swRunes("bee"))
	if got := m.newPick.projects[m.newPick.matches[0]].Name; got != "beejax" || len(m.newPick.matches) != 2 {
		t.Errorf("first match %q of %d, want beejax of 2", got, len(m.newPick.matches))
	}
	if x2, y2, h2 := corner(ansi.Strip(m.View())); x2 != x || y2 != y || h2 != h {
		t.Errorf("box moved while filtering: %d,%d h%d -> %d,%d h%d", x, y, h, x2, y2, h2)
	}
}

func TestSwGroupMatches(t *testing.T) {
	ps := []remoteProject{{Group: "a"}, {Group: "b"}, {Group: "a"}, {Group: "b"}}
	if got, want := swGroupMatches(ps, []int{1, 0, 2, 3}), []int{1, 3, 0, 2}; !slices.Equal(got, want) {
		t.Errorf("grouped = %v, want %v", got, want)
	}
}

// Scrolled into a folder, its heading stays on screen, the cursor's row is
// always visible, and the more counts cover exactly the hidden projects.
func TestSwNewPickerScrolledHeading(t *testing.T) {
	m := newSwModelFor("%9", ClaudeConfig{})
	m.creating = true
	for _, g := range []string{"one", "two"} {
		for c := 'a'; c < 'k'; c++ {
			m.newPick.projects = append(m.newPick.projects, remoteProject{Name: g + "-" + string(c), Group: g})
		}
	}
	m.refilter()
	for cursor := range m.newPick.matches {
		m.newPick.cursor = cursor
		name := m.newPick.projects[m.newPick.matches[cursor]].Name
		for h := 1; h <= 30; h++ {
			got := ansi.Strip(strings.Join(m.newPickRows(h, 40, time.Now()), "\n"))
			if n := strings.Count(got, "\n") + 1; n > h {
				t.Fatalf("h=%d cursor=%d: %d lines", h, cursor, n)
			}
			if !strings.Contains(got, "▸ "+name) {
				t.Fatalf("h=%d: cursor row %s hidden:\n%s", h, name, got)
			}
			if h >= 3 && !strings.Contains(got, "── "+name[:3]) {
				t.Errorf("h=%d: no heading for %s:\n%s", h, name, got)
			}
		}
	}
	m.newPick.cursor = 19
	got := ansi.Strip(strings.Join(m.newPickRows(6, 40, time.Now()), "\n"))
	if !strings.Contains(got, "↑ 16 more") || strings.Contains(got, "↓") {
		t.Errorf("want 16 hidden above:\n%s", got)
	}
}

// swMeters is an account's meters: 5h and weekly used percent, neither
// window reset yet.
func swMeters(fiveHour, week int) RateLimits {
	now := time.Now()
	return RateLimits{
		FiveHour: Window{UsedPercent: fiveHour, ResetsAt: now.Add(time.Hour)},
		SevenDay: Window{UsedPercent: week, ResetsAt: now.Add(48 * time.Hour)},
	}
}

func swSetMeters(m *swModel, account string, rl RateLimits) {
	a := m.meters(account)
	a.rateOK, a.rateLimits = true, rl
}

// swMaxPickModel is a lobby with ameriglide (the default) nearly unused and
// bespoke at its weekly limit, in the given claude.select mode.
func swMaxPickModel(t *testing.T, mode string) swModel {
	t.Helper()
	cc := swDeployAccounts(t)
	cc.Select = mode
	m := swPickModel(t, cc)
	swSetMeters(&m, "ameriglide", swMeters(5, 5))
	swSetMeters(&m, "bespoke", swMeters(12, 100))
	return m
}

const (
	swBespokeMaxed    = "⚠ bespoke is maxed. Enter again to launch"
	swAmeriglideMaxed = "⚠ ameriglide is maxed. Enter again to launch"
)

// swPickAsks presses Enter and checks that it asked rather than launched.
func swPickAsks(t *testing.T, m swModel, warning string) swModel {
	t.Helper()
	m, cmd := swPickPress(t, m, palEnter)
	raw := m.View()
	if cmd != nil || !m.creating || m.createBusy || !strings.Contains(ansi.Strip(raw), warning) {
		t.Fatalf("enter must ask %q: cmd=%v creating=%v busy=%v\n%s", warning, cmd != nil, m.creating, m.createBusy, ansi.Strip(raw))
	}
	swAssertFits(t, m, raw)
	return m
}

// swPickConfirm is a deliberate second Enter on the maxed warning, 700 ms
// after the last.
func swPickConfirm(t *testing.T, m swModel) (swModel, tea.Cmd) {
	t.Helper()
	at := m.palNow().Add(700 * time.Millisecond)
	m.clock = func() time.Time { return at }
	return swPickPress(t, m, palEnter)
}

// swPickBespoke opens the picker through N and picks bespoke there.
func swPickBespoke(t *testing.T, m swModel) swModel {
	t.Helper()
	m, _ = swPickPress(t, m, swRunes("N"), palEnter)
	for i := 0; swNewPickChoices(m.claude)[m.newPick.acctCursor] != "bespoke"; i++ {
		if i > 5 {
			t.Fatal("bespoke is not in the account list")
		}
		m, _ = swPickPress(t, m, palDown)
	}
	m, _ = swPickPress(t, m, palEnter)
	if m.newPick.account != "bespoke" || m.newPick.accountsFocus {
		t.Fatalf("N must pick a maxed account: %+v", m.newPick)
	}
	return m
}

func TestNewPickArrowsSkipMaxed(t *testing.T) {
	for _, key := range []tea.KeyMsg{palRight, palLeft} {
		m, _ := swPickPress(t, swMaxPickModel(t, selectLeastUsed), swRunes("n"), palEnter)
		if m.newPick.account != "ameriglide" {
			t.Fatalf("preselected %q, want ameriglide", m.newPick.account)
		}
		seen := map[string]bool{}
		for range len(swNewPickChoices(m.claude)) {
			m, _ = swPickPress(t, m, key)
			seen[m.newPick.account] = true
		}
		if seen["bespoke"] || !seen[""] || !seen[codexChoice] || !seen["ameriglide"] {
			t.Errorf("%s reached %v, want all but bespoke", key, seen)
		}

		m = swMaxPickModel(t, selectLeastUsed)
		m.meters("bespoke").rateOK = false
		m, _ = swPickPress(t, m, swRunes("n"), palEnter)
		reached := false
		for range len(swNewPickChoices(m.claude)) {
			m, _ = swPickPress(t, m, key)
			reached = reached || m.newPick.account == "bespoke"
		}
		if !reached {
			t.Errorf("%s must reach an account whose meters are unknown", key)
		}
	}
}

// A window that has reset leaves its account free.
func TestNewPickResetWindowIsNotMaxed(t *testing.T) {
	m := swMaxPickModel(t, selectLeastUsed)
	rl := swMeters(12, 100)
	rl.SevenDay.ResetsAt = time.Now().Add(-time.Minute)
	swSetMeters(&m, "bespoke", rl)
	_, cmd := swPickPress(t, swPickBespoke(t, m), palEnter)
	if _, a := swCaptureLaunch(t, cmd); a != "bespoke" {
		t.Errorf("launched on %q, want bespoke at the first enter", a)
	}
}

func TestNewPickArrowsSkipMaxedDefault(t *testing.T) {
	for _, key := range []tea.KeyMsg{palRight, palLeft} {
		m := swMaxPickModel(t, selectProject)
		swSetMeters(&m, "ameriglide", swMeters(100, 5))
		swSetMeters(&m, "bespoke", swMeters(5, 5))
		m, _ = swPickPress(t, m, swRunes("n"), palEnter)
		for range 6 {
			m, _ = swPickPress(t, m, key)
			if a := m.newPick.account; a == "" || a == "ameriglide" {
				t.Fatalf("%s landed on %q, which is maxed", key, a)
			}
		}
	}
}

func TestNewPickArrowsAllMaxed(t *testing.T) {
	for _, mode := range []string{selectProject, selectLeastUsed} {
		for _, key := range []tea.KeyMsg{palRight, palLeft} {
			m := swMaxPickModel(t, mode)
			swSetMeters(&m, "ameriglide", swMeters(100, 5))
			m, _ = swPickPress(t, m, swRunes("n"), palEnter)
			for range 3 {
				if m, _ = swPickPress(t, m, key); m.newPick.account != codexChoice {
					t.Errorf("%s, %s: account %q, want ChatGPT", mode, key, m.newPick.account)
				}
			}
			// Without an arrow, two Enters still launch.
			m = swMaxPickModel(t, mode)
			swSetMeters(&m, "ameriglide", swMeters(100, 5))
			m, _ = swPickPress(t, m, swRunes("n"), palEnter)
			m = swPickAsks(t, m, swAmeriglideMaxed)
			_, cmd := swPickConfirm(t, m)
			swCaptureLaunch(t, cmd)
		}
	}

	m := swPickModel(t, ClaudeConfig{})
	swSetMeters(&m, implicitAccount, swMeters(5, 100))
	m, _ = swPickPress(t, m, swRunes("n"), palEnter)
	for _, want := range []string{codexChoice, "", codexChoice, ""} {
		if m, _ = swPickPress(t, m, palRight); m.newPick.account != want {
			t.Errorf("single account: right to %q, want %q", m.newPick.account, want)
		}
	}
	swPickAsks(t, m, "⚠ default is maxed. Enter again to launch")
}

func TestNewPickMaxedNeedsSecondEnter(t *testing.T) {
	m := swPickAsks(t, swPickBespoke(t, swMaxPickModel(t, selectLeastUsed)), swBespokeMaxed)
	asked, cmd := swPickConfirm(t, m)
	if asked.creating {
		t.Error("the second enter must close the picker")
	}
	if _, a := swCaptureLaunch(t, cmd); a != "bespoke" {
		t.Errorf("launched on %q, want bespoke", a)
	}

	// Whatever takes the key, the morph (letters, ⌫, alt chords it drops)
	// or the picker, it withdraws the warning.
	for _, key := range []tea.KeyMsg{
		palDown, swRunes("a"), palTab, {Type: tea.KeyShiftTab}, palRight, palLeft, palBS, {Type: tea.KeySpace, Runes: []rune(" ")},
		{Type: tea.KeyRunes, Runes: []rune("x"), Alt: true}, {Type: tea.KeyEnter, Alt: true}, {Type: tea.KeyF5},
	} {
		m := swPickAsks(t, swPickBespoke(t, swMaxPickModel(t, selectLeastUsed)), swBespokeMaxed)
		m.palBSAt = time.Now() // a held ⌫, which does not leave the dialog
		m.clock = func() time.Time { return m.palBSAt }
		m, cmd := swPickPress(t, m, key)
		if cmd != nil || !m.creating || strings.Contains(ansi.Strip(m.View()), "is maxed") {
			t.Fatalf("%q must withdraw the warning:\n%s", key, ansi.Strip(m.View()))
		}
		if key.Type != tea.KeyRight && key.Type != tea.KeyLeft {
			swPickAsks(t, m, swBespokeMaxed)
		}
	}

	// So does closing the dialog.
	m = swPickAsks(t, swPickBespoke(t, swMaxPickModel(t, selectLeastUsed)), swBespokeMaxed)
	m, _ = swPickPress(t, m, palEsc)
	if strings.Contains(ansi.Strip(m.View()), "Enter again") {
		t.Error("esc must take the warning with it")
	}
}

// The warning names the account by its label, and shows in a small pane.
func TestNewPickMaxedWarningSmallPane(t *testing.T) {
	m := swMaxPickModel(t, selectProject)
	b := m.claude.Accounts["bespoke"]
	b.Label = "B"
	m.claude.Accounts["bespoke"] = b
	m.width, m.height = 40, 10
	m, _ = swPickPress(t, swPickBespoke(t, m), palEnter)
	raw := m.View()
	if v := ansi.Strip(raw); !strings.Contains(v, "⚠ B is maxed.") || !strings.Contains(v, "›") || !strings.Contains(v, "enter create") {
		t.Errorf("the warning, input and key hints must show:\n%s", v)
	}
	swAssertFits(t, m, raw)
}

func TestNewPickMaxesOutWhileOpen(t *testing.T) {
	m, _ := swPickPress(t, swMaxPickModel(t, selectLeastUsed), swRunes("n"), palEnter)
	swSetMeters(&m, "ameriglide", swMeters(100, 5))
	swPickAsks(t, m, swAmeriglideMaxed)

	m = swPickBespoke(t, swMaxPickModel(t, selectLeastUsed))
	swSetMeters(&m, "bespoke", swMeters(5, 5))
	_, cmd := swPickPress(t, m, palEnter)
	if _, a := swCaptureLaunch(t, cmd); a != "bespoke" {
		t.Errorf("launched on %q, want bespoke", a)
	}
}

// The second Enter confirms only the account the first one named: here the
// automatic choice has moved to another maxed one in between.
func TestNewPickAsksAgainForAnotherAccount(t *testing.T) {
	m := swMaxPickModel(t, selectLeastUsed)
	swSetMeters(&m, "ameriglide", swMeters(100, 5))
	m, _ = swPickPress(t, m, swRunes("n"), palEnter)
	m.newPick.account = ""
	m = swPickAsks(t, m, swAmeriglideMaxed)
	a := swMeters(100, 5)
	a.FiveHour.UsedPercent = 101
	swSetMeters(&m, "ameriglide", a)
	m, cmd := swPickConfirm(t, m)
	if cmd != nil || !strings.Contains(ansi.Strip(m.View()), swBespokeMaxed) {
		t.Fatalf("a yes to ameriglide must not launch on bespoke:\n%s", ansi.Strip(m.View()))
	}
	_, cmd = swPickConfirm(t, m)
	if _, a := swCaptureLaunch(t, cmd); a != "bespoke" {
		t.Errorf("launched on %q, want bespoke, the one confirmed", a)
	}
}

func TestNewPickPinnedAccountMaxed(t *testing.T) {
	pin := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, projectConfigName), []byte("claude_account: bespoke\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := swMaxPickModel(t, selectProject)
	pin(t, filepath.Join(m.projectDirs[0], "alpha"))
	m, _ = swPickPress(t, m, swRunes("n"), palEnter)
	if m.newPick.account != "" {
		t.Fatalf("started on %q, want the project default", m.newPick.account)
	}
	asked := swPickAsks(t, m, swBespokeMaxed)
	_, cmd := swPickConfirm(t, asked)
	if _, a := swCaptureLaunch(t, cmd); a != "" {
		t.Errorf("launched with -a %q, want the project's own account", a)
	}
	// The project below pins nothing.
	_, cmd = swPickPress(t, m, palDown, palEnter)
	swCaptureLaunch(t, cmd)

	// A typed directory is a project too; any other text is not looked up.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "else where")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pin(t, dir)
	m, _ = swPickPress(t, swMaxPickModelIn(t, m.claude), swRunes("n"), palEnter, swRunes("~/else where"))
	swPickAsks(t, m, swBespokeMaxed)
	m, _ = swPickPress(t, swMaxPickModelIn(t, m.claude), swRunes("n"), palEnter, swRunes("~/else what"))
	_, cmd = swPickPress(t, m, palEnter)
	swCaptureLaunch(t, cmd)

	// least_used ignores the pin, as the launcher does.
	cc := m.claude
	cc.Select = selectLeastUsed
	m, _ = swPickPress(t, swMaxPickModelIn(t, cc), swRunes("n"), palEnter, swRunes("~/else where"))
	m.newPick.account = ""
	_, cmd = swPickPress(t, m, palEnter)
	if _, a := swCaptureLaunch(t, cmd); a != "ameriglide" {
		t.Errorf("auto launched on %q, want ameriglide, the account it was checked against", a)
	}
}

// swMaxPickModelIn is swMaxPickModel on accounts already made.
func swMaxPickModelIn(t *testing.T, cc ClaudeConfig) swModel {
	t.Helper()
	m := swPickModel(t, cc)
	swSetMeters(&m, "ameriglide", swMeters(5, 5))
	swSetMeters(&m, "bespoke", swMeters(12, 100))
	return m
}

func TestNewPickPreselectSkipsMaxed(t *testing.T) {
	m := swMaxPickModel(t, selectLeastUsed)
	swSetMeters(&m, "ameriglide", swMeters(5, 100))
	swSetMeters(&m, "bespoke", swMeters(90, 90))
	if m, _ = swPickPress(t, m, swRunes("n"), palEnter); m.newPick.account != "bespoke" {
		t.Errorf("preselected %q, want bespoke", m.newPick.account)
	}
}

func TestNewPickNoteOnlyOnPreselected(t *testing.T) {
	for _, tc := range []struct{ mode, note string }{
		{selectLeastUsed, "(least used)"},
		{selectProject, "(default maxed)"},
	} {
		m := swMaxPickModel(t, tc.mode)
		swSetMeters(&m, "ameriglide", swMeters(5, 100))
		swSetMeters(&m, "bespoke", swMeters(5, 5))
		m, _ = swPickPress(t, m, swRunes("n"), palEnter)
		// Two spaces: "auto (least used)" is the name of a choice.
		noted := func() bool { return strings.Contains(ansi.Strip(m.View()), "  "+tc.note) }
		if !noted() {
			t.Fatalf("no %s beside the preselection:\n%s", tc.note, ansi.Strip(m.View()))
		}
		for i := 0; ; i++ {
			m, _ = swPickPress(t, m, palRight)
			if m.newPick.account == "bespoke" {
				break
			}
			if i > 5 {
				t.Fatal("right never came back to bespoke")
			}
			if noted() {
				t.Errorf("%s beside %q:\n%s", tc.note, m.newPick.account, ansi.Strip(m.View()))
			}
		}
		if !noted() {
			t.Errorf("%s must return with the preselection", tc.note)
		}
	}
}

func TestNewPickLogsLaunch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, launchLogName)
	last := func() string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		return lines[len(lines)-1]
	}
	model := func() swModel {
		m := swMaxPickModel(t, selectLeastUsed)
		t.Setenv(warnLogDirEnv, dir)
		return m
	}
	const meters = "ameriglide:free 5h=5 wk=5, bespoke:maxed 5h=12 wk=100"
	check := func(line string, want ...string) {
		t.Helper()
		for _, w := range append(want, "open=["+meters+"]") {
			if !strings.Contains(line, " "+w) {
				t.Errorf("log line lacks %q:\n%s", w, line)
			}
		}
	}

	m, _ := swPickPress(t, model(), swRunes("n"), palEnter)
	swPickPress(t, m, palEsc)
	swPickAsks(t, swPickBespoke(t, model()), swBespokeMaxed)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("esc and a warning must log nothing: %v", err)
	}

	// Written at the Enter: the launch command below is never run.
	alpha := `target="` + filepath.Join(m.projectDirs[0], "alpha") + `"`
	swPickPress(t, m, palEnter)
	check(last(), "account=ameriglide", "resolved=ameriglide", "source=preselect", "confirmed=false", alpha, "launch=["+meters+"]")

	m, _ = swPickPress(t, model(), swRunes("n"), palEnter, palLeft, palEnter)
	check(last(), "account=(auto)", "resolved=ameriglide", "source=arrows", "preselected=ameriglide")

	m = swPickBespoke(t, model())
	swSetMeters(&m, "ameriglide", swMeters(7, 5))
	m, _ = swPickPress(t, m, palEnter)
	swPickConfirm(t, m)
	check(last(), "account=bespoke", "resolved=bespoke", "source=list", "confirmed=true",
		"launch=[ameriglide:free 5h=7 wk=5, bespoke:maxed 5h=12 wk=100]")

	// Taking the list's suggestion is still a choice from the list.
	swPickPress(t, model(), swRunes("N"), palEnter, palEnter, palEnter)
	check(last(), "account=ameriglide", "source=list")

	m, _ = swPickPress(t, model(), swRunes("n"), palEnter)
	m.newPick.account = codexChoice
	m, _ = swPickPress(t, m, swRunes("no \"such\nthing"), palEnter)
	check(last(), "account=:codex", "resolved=:codex", `target="no \"such\nthing"`)

	data, _ := os.ReadFile(path)
	if got := strings.Count(string(data), "\n"); got != 5 {
		t.Errorf("%d lines, want one per launch:\n%s", got, data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("log mode: %v, %v, want 0600", info, err)
	}
}

func TestNewPickMeterSummary(t *testing.T) {
	m := swMaxPickModel(t, selectProject)
	m.meters("ameriglide").rateOK = false
	if got, want := m.meterSummary(time.Now()), "ameriglide:unknown, bespoke:maxed 5h=12 wk=100"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
}

// Neither a double tap nor a held Enter, whose first repeat can come 450 ms
// after the press, launches on a warning nobody read.
func TestNewPickConfirmNeedsQuietGap(t *testing.T) {
	at := time.Now()
	open := func() swModel {
		m := swPickBespoke(t, swMaxPickModel(t, selectLeastUsed))
		m.clock = func() time.Time { return at }
		return swPickAsks(t, m, swBespokeMaxed)
	}

	m := open()
	at = at.Add(50 * time.Millisecond)
	m = swPickAsks(t, m, swBespokeMaxed)
	at = at.Add(600 * time.Millisecond)
	_, cmd := swPickPress(t, m, palEnter)
	swCaptureLaunch(t, cmd)

	m = open()
	at = at.Add(450 * time.Millisecond)
	m = swPickAsks(t, m, swBespokeMaxed)
	for range 60 {
		at = at.Add(30 * time.Millisecond)
		m = swPickAsks(t, m, swBespokeMaxed)
	}
	at = at.Add(600 * time.Millisecond)
	_, cmd = swPickPress(t, m, palEnter)
	if _, a := swCaptureLaunch(t, cmd); a != "bespoke" {
		t.Errorf("launched on %q, want bespoke", a)
	}
}

// A project that names an account this machine lacks starts on the default;
// the log line and the status line say why.
func TestNewPickLogsUnconfiguredProjectAccount(t *testing.T) {
	m := swMaxPickModel(t, selectProject)
	file := filepath.Join(m.projectDirs[0], "alpha", projectConfigName)
	if err := os.WriteFile(file, []byte("claude_account: nosuch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv(warnLogDirEnv, dir)
	m.width = 200
	m, _ = swPickPress(t, m, swRunes("n"), palEnter, palEnter)
	data, err := os.ReadFile(filepath.Join(dir, launchLogName))
	if err != nil {
		t.Fatal(err)
	}
	note := fmt.Sprintf("%s names claude account %q, which is not configured here; using ameriglide", projectConfigName, "nosuch")
	if v := ansi.Strip(m.View()); !strings.Contains(v, note+" · creating session…") {
		t.Errorf("status line lacks %q:\n%s", note, v)
	}
	for _, w := range []string{" resolved=ameriglide ", fmt.Sprintf(" note=%q\n", note)} {
		if !strings.Contains(string(data), w) {
			t.Errorf("log line lacks %q:\n%s", w, data)
		}
	}
}

// resolved= is only what the lobby knows: the launcher finds the project of
// a typed query, and with it the account the project names.
func TestNewPickLogsUnknownResolution(t *testing.T) {
	for _, tc := range []struct {
		name, mode, typed, account string
		single                     bool
		want                       string
	}{
		{name: "query", mode: selectProject, typed: "some query", want: "(launcher)"},
		{name: "listed project", mode: selectProject, want: "ameriglide"},
		{name: "directory", mode: selectProject, typed: "~", want: "ameriglide"},
		{name: "query on a chosen account", mode: selectProject, typed: "some query", account: "ameriglide", want: "ameriglide"},
		{name: "query on ChatGPT", mode: selectProject, typed: "some query", account: codexChoice, want: codexChoice},
		{name: "query, least_used", mode: selectLeastUsed, typed: "some query", want: "ameriglide"},
		{name: "query, one account", typed: "some query", single: true, want: implicitAccount},
	} {
		m := swMaxPickModel(t, tc.mode)
		if tc.single {
			m = swPickModel(t, ClaudeConfig{})
		}
		dir := t.TempDir()
		t.Setenv(warnLogDirEnv, dir)
		m, _ = swPickPress(t, m, swRunes("n"), palEnter)
		if tc.typed != "" {
			m, _ = swPickPress(t, m, swRunes(tc.typed))
		}
		m.newPick.account = tc.account
		swPickPress(t, m, palEnter)
		data, _ := os.ReadFile(filepath.Join(dir, launchLogName))
		if !strings.Contains(string(data), " resolved="+tc.want+" ") {
			t.Errorf("%s: want resolved=%s in %q", tc.name, tc.want, data)
		}
		// Nothing chosen or preselected: the project's own default.
		if tc.name == "listed project" {
			for _, w := range []string{" account=(default) ", " preselected=(default) "} {
				if !strings.Contains(string(data), w) {
					t.Errorf("%s: want %q in %q", tc.name, w, data)
				}
			}
		}
	}
}

// Tab completes the highlighted project's name into the dialog, then
// walks the matches; the list stays put, and the account is not touched.
func TestSwNewPickerTabCompletesProject(t *testing.T) {
	tab, back := tea.KeyMsg{Type: tea.KeyTab}, tea.KeyMsg{Type: tea.KeyShiftTab}
	m, _ := swPickPress(t, swPickModel(t, swPickAccounts()), swRunes("n"), palEnter, swRunes("api"))
	for i, step := range []struct {
		key  tea.KeyMsg
		want string
	}{{tab, "api-gateway"}, {tab, "zapi"}, {tab, "api-gateway"}, {back, "zapi"}} {
		m, _ = swPickPress(t, m, step.key)
		if m.createInput != step.want || len(m.newPick.matches) != 2 || m.newPick.account != "" {
			t.Fatalf("step %d: input=%q matches=%d account=%q, want %q", i, m.createInput, len(m.newPick.matches), m.newPick.account, step.want)
		}
		if view := ansi.Strip(m.View()); !strings.Contains(view, "› "+step.want+"▌") {
			t.Fatalf("step %d: dialog does not show the completion:\n%s", i, view)
		}
	}
	_, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if q, _ := swCaptureLaunch(t, cmd); filepath.Base(q) != "zapi" {
		t.Errorf("launched %q, want the completed zapi", q)
	}
	// Editing the completion filters on what the line shows.
	m, _ = swPickPress(t, m, tea.KeyMsg{Type: tea.KeyBackspace})
	if m.createInput != "zap" || len(m.newPick.matches) != 1 {
		t.Errorf("backspace after tab: input=%q matches=%d", m.createInput, len(m.newPick.matches))
	}
}

// With no match there is nothing to complete: the typed text stays.
func TestSwNewPickerTabNoMatch(t *testing.T) {
	m, _ := swPickPress(t, swPickModel(t, swPickAccounts()), swRunes("n"), palEnter, swRunes("~/x"), tea.KeyMsg{Type: tea.KeyTab})
	if m.createInput != "~/x" || m.newPick.account != "" {
		t.Errorf("input=%q account=%q", m.createInput, m.newPick.account)
	}
}
