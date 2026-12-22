package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

// statuslineSource is the "source" field this command stamps into the cache,
// distinguishing our writer from abtop's (which wrote "claude").
const statuslineSource = "claudemux"

// statuslinePayload is the subset of Claude Code's statusline JSON we consume.
// Pointers throughout: rate_limits is absent entirely for non-subscribers, and
// each window is independently optional, so "absent" must be distinguishable
// from "zero" — a zeroed cache would render a confident 0% meter.
type statuslinePayload struct {
	RateLimits *struct {
		FiveHour *statuslineWindow `json:"five_hour"`
		SevenDay *statuslineWindow `json:"seven_day"`
	} `json:"rate_limits"`
}

type statuslineWindow struct {
	UsedPercentage float64 `json:"used_percentage"`
	ResetsAt       int64   `json:"resets_at"`
}

// runStatusline implements `ondeck-head statusline`, registered in the
// statusLine slot of ~/.claude/settings.json. It reads the payload Claude Code
// writes to stdin and caches the rate-limit windows for the head panes.
//
// It ALWAYS exits 0 and ALWAYS stays silent on stdout. Whatever a statusline
// command prints becomes the user's status line, and any non-zero exit is
// surfaced to them as a broken statusline — neither is an acceptable outcome
// for a cache write that only ondeck cares about.
//
// Hence the signature: stdin and an exit code, and nothing else. The other
// subcommands here take (args, stdout, stderr) because they parse flags and
// report; this one takes no flags (Claude Code invokes it with none) and has
// nowhere to report TO, so carrying those parameters for symmetry would only
// have advertised an ability to speak that this command must never use.
func runStatusline(stdin io.Reader) int {
	data, err := io.ReadAll(stdin)
	if err != nil {
		return 0
	}
	var payload statuslinePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return 0
	}
	if payload.RateLimits == nil {
		// Not a Claude.ai subscriber session (API key, Bedrock, Vertex), or no
		// API response yet. Leave any previous cache alone rather than
		// overwriting real numbers with zeros.
		return 0
	}

	out := rawRateLimitsFile{Source: statuslineSource, UpdatedAt: time.Now().Unix()}
	if w := payload.RateLimits.FiveHour; w != nil {
		out.FiveHour.UsedPercentage = w.UsedPercentage
		out.FiveHour.ResetsAt = w.ResetsAt
	}
	if w := payload.RateLimits.SevenDay; w != nil {
		out.SevenDay.UsedPercentage = w.UsedPercentage
		out.SevenDay.ResetsAt = w.ResetsAt
	}

	for _, path := range statuslineWritePaths(loadClaudeConfig(), os.Getenv("CLAUDE_CONFIG_DIR")) {
		writeRateLimitsCache(path, out)
	}
	return 0
}

// writeRateLimitsCache merges out into the cache at path (see
// mergeRateLimitWrite) and installs the result atomically.
func writeRateLimitsCache(path string, out rawRateLimitsFile) {
	var prev *rawRateLimitsFile
	if data, err := os.ReadFile(path); err == nil {
		var p rawRateLimitsFile
		if json.Unmarshal(data, &p) == nil {
			prev = &p
		}
	}
	merged, write := mergeRateLimitWrite(prev, out, time.Now())
	if !write {
		return
	}
	_ = writeJSONAtomic(path, merged)
}

// statuslineWritePaths lists the caches this render belongs in. Implicit
// single-account mode (and the explicit override) writes the legacy file
// whatever CLAUDE_CONFIG_DIR says. With several accounts the render is
// attributed by its config dir; the default account also feeds the legacy
// file, and a dir that maps to no account writes nothing: never guess, or one
// account's numbers land on another's meters.
func statuslineWritePaths(cc ClaudeConfig, envDir string) []string {
	if envCompat("RATE_LIMITS_PATH") != "" || !cc.Multi() {
		if p := defaultStatuslineCachePath(); p != "" {
			return []string{p}
		}
		return nil
	}
	acct, ok := cc.ForConfigDir(envDir)
	if !ok {
		// Silent on purpose: the statusline command has no log and its
		// stdout is the user's status line, so nothing may be printed.
		return nil
	}
	var paths []string
	if p := rateLimitsPathFor(acct, true); p != "" {
		paths = append(paths, p)
	}
	if acct == cc.Default() {
		if p := defaultStatuslineCachePath(); p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// rateLimitsPathFor is the rate-limit cache for an account: the legacy
// rate-limits.json when only one account exists, rate-limits-<account>.json
// otherwise. ONDECK_RATE_LIMITS_PATH overrides everything.
func rateLimitsPathFor(account string, multi bool) string {
	if !multi {
		return defaultStatuslineCachePath()
	}
	if p := envCompat("RATE_LIMITS_PATH"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "claudemux", "rate-limits-"+account+".json")
}

// mergeRateLimitWrite decides what the cache should hold given what it holds
// now (prev, nil when absent), what this render reports (in) and the time.
// The second return is false when the result is prev exactly, so a write that
// changes nothing does not touch the file. Each window is merged on its own.
//
// Usage only falls inside a window when the limit itself changes, which only
// the usage probe can see, so for each window whose reset time is unchanged a
// lower percentage is never written over a higher one, however old the higher
// one is. Every running Claude Code renders its statusline with the
// utilization it last saw from the API, and an idle session re-renders that
// figure for as long as it is open: a session idle since Tuesday reports
// Tuesday's 53% on Friday, when the account is maxed. This used to hold a
// lower figure off only within a minute of a higher write, which covered
// processes a few seconds behind one another but not a session days behind;
// with the busy sessions on another account, the idle ones' figures landed
// and stayed (the 2026-12-21 "bespoke reset" that wasn't).
//
// The same idle session can also report an older window: one whose reset time
// is earlier than the cached one (already expired), or none at all (resets_at
// 0, which runStatusline writes for a window the payload left out). While the
// cached window is still open, neither replaces it. A window that genuinely
// reset always arrives with a later reset time, so it lands at once whatever
// its figure. Once the cached window has passed its reset, an older or absent
// window lands too (a lower figure for the same reset is still held, which is
// harmless: a real new window arrives with a later reset).
//
// Holding on an equal reset time relies on the probe and the statusline
// reporting the same whole-second reset, which they do (the probe's RFC3339
// time parses to the statusline's integer exactly).
//
// A genuine drop inside a window (a limit raised mid-week) cannot come through
// here: the usage probe, which asks the server, corrects the cache in either
// direction (backfillRateLimits), but the correction is brief. Idle sessions
// re-render their old figures continually, so the first render from one that
// saw the pre-raise, higher figure puts it straight back (a higher figure
// always lands), usually within seconds, and the same-reset hold then keeps
// busy sessions' correct lower figures out until the next probe. After a
// mid-week limit raise the meter can therefore show the pre-raise figure most
// of the time, corrected only briefly at each probe. That is accepted because
// limit raises are rare.
func mergeRateLimitWrite(prev *rawRateLimitsFile, in rawRateLimitsFile, now time.Time) (rawRateLimitsFile, bool) {
	if prev == nil {
		return in, true
	}
	nowUnix := now.Unix()
	out := in
	if holdRateLimitWindow(prev.FiveHour.UsedPercentage, prev.FiveHour.ResetsAt, in.FiveHour.UsedPercentage, in.FiveHour.ResetsAt, nowUnix) {
		out.FiveHour = prev.FiveHour
	}
	if holdRateLimitWindow(prev.SevenDay.UsedPercentage, prev.SevenDay.ResetsAt, in.SevenDay.UsedPercentage, in.SevenDay.ResetsAt, nowUnix) {
		out.SevenDay = prev.SevenDay
	}
	if out.FiveHour == prev.FiveHour && out.SevenDay == prev.SevenDay {
		return *prev, false
	}
	return out, true
}

// holdRateLimitWindow reports whether the cached window (prevUsed, prevReset)
// should be kept over the incoming one (inUsed, inReset): the same window at a
// lower figure, or an older or absent window while the cached one is open.
func holdRateLimitWindow(prevUsed float64, prevReset int64, inUsed float64, inReset int64, now int64) bool {
	if inReset == prevReset && inUsed < prevUsed {
		return true
	}
	return prevReset > now && (inReset == 0 || inReset < prevReset)
}

// writeJSONAtomic marshals v and installs it at path via a temp file and
// rename, so a head reading the cache mid-write never sees a partial file.
func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	blob, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp.*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(blob); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// defaultStatuslineCachePath is where this command writes and the head reads.
// ONDECK_RATE_LIMITS_PATH overrides both halves in step, which is what lets
// the tests point the pair at a temp dir.
func defaultStatuslineCachePath() string {
	if p := envCompat("RATE_LIMITS_PATH"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "claudemux", "rate-limits.json")
}
