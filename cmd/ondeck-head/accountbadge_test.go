package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func multiCfg(t *testing.T) (Config, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	bdir := filepath.Join(home, ".claude-bespoke")
	t.Setenv("CLAUDE_CONFIG_DIR", bdir)
	cfg := defaultConfig()
	cfg.Claude = ClaudeConfig{
		DefaultAccount: "ameriglide",
		Accounts: map[string]ClaudeAccount{
			"ameriglide": {},
			"bespoke":    {ConfigDir: bdir, Color: "blue"},
		},
	}
	return cfg, bdir
}

func TestHeadUsesAccountCaches(t *testing.T) {
	cfg, bdir := multiCfg(t)
	t.Setenv("CLAUDEMUX_RATE_LIMITS_PATH", "")
	m := newModel(cfg, filepath.Join(t.TempDir(), "x.jsonl"), "s", false)
	if m.account != "bespoke" {
		t.Fatalf("account = %q, want bespoke", m.account)
	}
	if !strings.HasSuffix(m.rateLimitsPath, "rate-limits-bespoke.json") {
		t.Errorf("rateLimitsPath = %q", m.rateLimitsPath)
	}
	if !strings.HasSuffix(m.usageCachePath, "usage-bespoke.json") {
		t.Errorf("usageCachePath = %q", m.usageCachePath)
	}
	if m.claudeConfigDir != bdir {
		t.Errorf("claudeConfigDir = %q, want %q", m.claudeConfigDir, bdir)
	}
}

func TestMetersLineAccountBadge(t *testing.T) {
	now := time.Now()
	base := model{
		width:  120,
		rateOK: true,
		rateLimits: RateLimits{
			FiveHour: Window{UsedPercent: 20, ResetsAt: now.Add(5 * time.Hour)},
			SevenDay: Window{UsedPercent: 30, ResetsAt: now.Add(3 * 24 * time.Hour)},
		},
	}
	single := renderMetersLine(base, now)
	if strings.Contains(ansi.Strip(single), "bespoke") {
		t.Fatalf("single mode shows a badge: %q", single)
	}

	multi := base
	multi.account = "bespoke"
	got := renderMetersLine(multi, now)
	plain := ansi.Strip(got)
	if !strings.Contains(plain, " bespoke ctx") {
		t.Errorf("multi line = %q, want badge before ctx", plain)
	}
	if w := ansi.StringWidth(got); w != base.width {
		t.Errorf("width = %d, want %d", w, base.width)
	}
	for w := 10; w <= 120; w++ {
		multi.width = w
		if lw := ansi.StringWidth(renderMetersLine(multi, now)); lw > w {
			t.Fatalf("width %d: line is %d wide", w, lw)
		}
	}
}

func TestAccountUsageColor(t *testing.T) {
	// A fixed time: a week's elapsed share counts weekend days for less, so
	// with time.Now() "half over" depended on the day and hour of the run.
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	green, yellow, red := thresholdColor(0), thresholdColor(70), thresholdColor(100)
	// Both windows are half over, so the projection is twice the used percent.
	rl := func(five, week int) RateLimits {
		return RateLimits{
			FiveHour: Window{UsedPercent: five, ResetsAt: now.Add(fiveHourWindow / 2)},
			SevenDay: Window{UsedPercent: week, ResetsAt: now.Add(weekWindow / 2)},
		}
	}
	off := rl(0, 48)
	off.FiveHour = Window{}
	for _, c := range []struct {
		name string
		rl   RateLimits
		ok   bool
		want string
	}{
		{"both calm", rl(10, 10), true, green},
		{"5h warns", rl(48, 10), true, yellow},
		{"week warns", rl(10, 48), true, yellow},
		{"5h hot", rl(60, 48), true, red},
		{"week hot", rl(48, 60), true, red},
		{"5h off", off, true, yellow},
		{"unknown", rl(60, 60), false, ""},
	} {
		if got := accountUsageColor(c.rl, c.ok, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The lobby colours each account by its own usage, whatever color: says.
func TestLobbyUsageColor(t *testing.T) {
	now := time.Now()
	m := newSwModelFor("", swDeployAccounts(t))
	next, _ := m.Update(swSnapshotMsg{at: now, snap: swAcctSnap("ameriglide", "bespoke"),
		rl:    map[string]RateLimits{"bespoke": swRL(100, 10)},
		rlErr: map[string]error{"ameriglide": errors.New("no such file")}})
	m = next.(swModel)
	if got := m.usageColor("bespoke", now); got != thresholdColor(100) {
		t.Errorf("maxed account = %q, want red", got)
	}
	if got := m.usageColor("ameriglide", now); got != "" {
		t.Errorf("unread account = %q, want none", got)
	}
}
