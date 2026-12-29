package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Defer until a time. It is an event defer whose event is the clock: the
// event's name is "at:<unix seconds>" (the colon keeps it apart from every
// name `ondeck emit` accepts) and judgeEvent releases it once that time has
// come. Everything that carries an event (the tmux options, the sleep and
// heartbeat records, wake and restore) therefore carries a time as it is.
//
// The blocker text is the other half: "until 3:30 PM · <reason>", which is
// what the rows and chips show and what deferSubmit reads back, so every
// prompt that edits a blocker can set, keep or change the time.
// See docs/superpowers/specs/2026-12-19-defer-until-time-design.md.

const (
	untilEventPrefix = "at:"
	untilSep         = " · "
	untilStep        = 15 * time.Minute
	// untilMaxDays bounds the picker. The text carries no year, so it must
	// stay well inside the year parseUntil can tell apart.
	untilMaxDays = 300
)

// untilEvent is the event a defer until at waits on, set at now.
func untilEvent(at, now time.Time) deferEvent {
	return deferEvent{Name: untilEventPrefix + strconv.FormatInt(at.Unix(), 10), Since: sinceNow(now)}
}

// untilEventTime is the time a time event's name holds.
func untilEventTime(name string) (time.Time, bool) {
	digits, ok := strings.CutPrefix(name, untilEventPrefix)
	if !ok {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, false
	}
	return time.Unix(n, 0), true
}

var (
	untilClockRE = regexp.MustCompile(`(?i)^(?:(.+?) )?(\d{1,2})(?::(\d{2}))? ?(am|pm)?$`)
	untilDateRE  = regexp.MustCompile(`(?i)^(?:(sun|mon|tue|wed|thu|fri|sat) )?(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec) (\d{1,2})$`)
)

// parseUntil reads "3:30 PM", "3pm", "15:30", each optionally led by
// "today", "tomorrow", "Dec 21" or "Mon Dec 21". A bare clock time is its
// next occurrence. A date is the first one no more than a week gone, so a
// defer that came due while the machine was off still reads as past rather
// than as next year. A weekday that does not match its date is an error, as
// is a bare number: "until 5" may be anything.
func parseUntil(text string, now time.Time) (time.Time, bool) {
	f := untilClockRE.FindStringSubmatch(strings.Join(strings.Fields(text), " "))
	if f == nil {
		return time.Time{}, false
	}
	hour, _ := strconv.Atoi(f[2])
	minute := 0
	if f[3] != "" {
		minute, _ = strconv.Atoi(f[3])
	}
	switch half := strings.ToLower(f[4]); {
	case half == "" && f[3] == "", minute > 59, hour > 23:
		return time.Time{}, false
	case half != "":
		if hour < 1 || hour > 12 {
			return time.Time{}, false
		}
		hour %= 12
		if half == "pm" {
			hour += 12
		}
	}
	on := func(y int, m time.Month, d int) time.Time {
		return time.Date(y, m, d, hour, minute, 0, 0, now.Location())
	}
	y, mo, d := now.Date()
	switch day := strings.ToLower(f[1]); day {
	case "":
		if at := on(y, mo, d); at.After(now) {
			return at, true
		}
		return on(y, mo, d+1), true
	case "today":
		return on(y, mo, d), true
	case "tomorrow":
		return on(y, mo, d+1), true
	default:
		g := untilDateRE.FindStringSubmatch(day)
		if g == nil {
			return time.Time{}, false
		}
		month, err := time.Parse("Jan", strings.ToUpper(g[2][:1])+g[2][1:])
		if err != nil {
			return time.Time{}, false
		}
		dom, _ := strconv.Atoi(g[3])
		for year := y - 1; year <= y+1; year++ {
			at := on(year, month.Month(), dom)
			if at.Day() != dom || at.Before(now.AddDate(0, 0, -7)) {
				continue
			}
			return at, g[1] == "" || strings.EqualFold(at.Format("Mon"), g[1])
		}
		return time.Time{}, false
	}
}

// untilInText reads blocker text of the form "until <time>" or
// "until <time> · <reason>". Anything after the time without the separator
// ("until 5pm ET", "until Ana replies") stays free text.
func untilInText(text string, now time.Time) (at time.Time, reason string, ok bool) {
	when, reason, ok := cutUntil(text)
	if !ok {
		return time.Time{}, "", false
	}
	at, ok = parseUntil(when, now)
	return at, reason, ok
}

// cutUntil splits blocker text led by "until " into what follows it and the
// reason; ok says only that it is led by it, not that when is a time.
func cutUntil(text string) (when, reason string, ok bool) {
	text = sanitizeDeferReason(text)
	if len(text) < 6 || !strings.EqualFold(text[:6], "until ") {
		return "", "", false
	}
	when, reason, _ = strings.Cut(text[6:], strings.TrimRight(untilSep, " "))
	return strings.Join(strings.Fields(when), " "), strings.TrimSpace(reason), true
}

// untilNamesDay reports whether "until <time>" text gives a day ("tomorrow",
// "Wed Dec 30") and not a clock time alone.
func untilNamesDay(text string) bool {
	when, _, _ := cutUntil(text)
	f := untilClockRE.FindStringSubmatch(when)
	return f != nil && f[1] != ""
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// untilClock is at as people read it: the date only when it is not today.
func untilClock(at, now time.Time) string {
	if sameDay(at, now) {
		return at.Format("3:04 PM")
	}
	return at.Format("Mon Jan 2 3:04 PM")
}

// untilReason is the blocker text of a defer until at.
func untilReason(at, now time.Time, reason string) string {
	return joinUntil(untilClock(at, now), reason)
}

func joinUntil(when, reason string) string {
	out := "until " + when
	if reason = sanitizeDeferReason(reason); reason != "" {
		out += untilSep + reason
	}
	return out
}

// untilTextRE is the stored form (untilReason). The web pages' blockerGlyph
// uses the same pattern, so the two must change together.
var untilTextRE = regexp.MustCompile(`^until ([A-Z][a-z]{2} [A-Z][a-z]{2} \d{1,2} )?\d{1,2}:\d{2} [AP]M( · |$)`)

// afterUntilText is a blocker without the "until <time> ·" that leads the
// stored form, for where the time is already said some other way. Text that
// does not lead with one is kept whole. It goes by the pattern, not
// untilInText: a date long past no longer parses.
func afterUntilText(reason string) string {
	return strings.TrimSpace(strings.TrimPrefix(reason, untilTextRE.FindString(reason)))
}

// waitsByItself reports whether blocker text names an event or a time, which
// the surfaces mark with ⧗.
func waitsByItself(reason string) bool {
	if _, ok := eventInText(reason); ok {
		return true
	}
	return untilTextRE.MatchString(reason)
}

// untilIn is how far off at is: "in 2h 10m", "in 3d 4h", or "now".
func untilIn(at, now time.Time) string {
	d := at.Sub(now)
	if d <= 0 {
		return "now"
	}
	mins := int((d + time.Minute - 1) / time.Minute)
	days, hours := mins/(24*60), mins/60%24
	switch {
	case days > 0:
		return fmt.Sprintf("in %dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("in %dh %dm", hours, mins%60)
	}
	return fmt.Sprintf("in %dm", mins)
}

// untilPicker is the time selector over a blocker prompt: ^T for later today,
// ^D for a day and a time. It only ever rewrites the prompt's input (text),
// so enter takes the same path as typed text in every prompt that has one:
// defer, edit, sleep, and a sleeper's edit.
type untilPicker struct {
	open   bool
	dated  bool // a day field as well as a time
	onDay  bool // the day field has the arrows
	at     time.Time
	reason string
}

// untilFloor is the first time offered: the next quarter hour.
func untilFloor(now time.Time) time.Time { return now.Truncate(untilStep).Add(untilStep) }

// openUntil starts the picker on a prompt's current input: a time already in
// it is kept as the starting point and any other text becomes the reason.
// Too late in the day for a later-today slot, it opens the dated picker.
func openUntil(input string, dated bool, now time.Time) untilPicker {
	p := untilPicker{open: true, dated: dated}
	at, reason, ok := untilInText(input, now)
	if !ok {
		reason = sanitizeDeferReason(input)
	}
	p.reason = reason
	if !dated && !sameDay(untilFloor(now), now) {
		p.dated = true
	}
	p.onDay = p.dated
	switch {
	case ok:
		p.at = at
	case p.dated:
		y, m, d := now.Date()
		p.at = time.Date(y, m, d+1, 9, 0, 0, 0, now.Location())
	default:
		// The first slot at least an hour off, pulled back by clamp when the
		// day is nearly over.
		p.at = untilFloor(now.Add(time.Hour - untilStep))
	}
	p.clamp(now)
	return p
}

// clamp keeps the time in the future and inside the picker's range.
func (p *untilPicker) clamp(now time.Time) {
	y, m, d := now.Date()
	last := time.Date(y, m, d, 23, 45, 0, 0, now.Location())
	if p.dated {
		last = last.AddDate(0, 0, untilMaxDays)
	}
	if p.at.After(last) {
		p.at = last
	}
	if !p.at.After(now) {
		p.at = untilFloor(now)
	}
}

// key applies one key other than enter/esc. Arrows move the time: ←/→ by 15
// minutes and ↑/↓ by an hour, or on the day field by a day and a week. Tab
// changes field. Everything else edits the reason.
func (p *untilPicker) key(msg tea.KeyMsg, now time.Time) {
	small, big := 1, 0
	switch msg.String() {
	case "tab", "shift+tab":
		p.onDay = p.dated && !p.onDay
		return
	case "right":
	case "left":
		small = -1
	case "up":
		small, big = 0, 1
	case "down":
		small, big = 0, -1
	default:
		p.reason = deferInputKey(p.reason, msg)
		return
	}
	if p.onDay {
		p.at = p.at.AddDate(0, 0, small+7*big)
	} else {
		p.at = p.at.Add(time.Duration(small)*untilStep + time.Duration(big)*time.Hour)
	}
	p.clamp(now)
}

// text is the prompt input the picker stands for. It always carries the
// date, so a time that passes while the prompt is open is due at once rather
// than the same time tomorrow; deferSubmit drops today's date again.
func (p untilPicker) text() string {
	return joinUntil(p.at.Format("Mon Jan 2 3:04 PM"), p.reason)
}

// when is the picker's time and how far off it is, the field the arrows move
// in ‹ ›.
func (p untilPicker) when(now time.Time) string {
	field := func(s string, on bool) string {
		if on {
			return "‹ " + s + " ›"
		}
		return s
	}
	when := "until today: "
	if p.dated {
		when = "until: " + field(p.at.Format("Mon Jan 2"), p.onDay) + "  "
	}
	return "⧗ " + when + field(p.at.Format("3:04 PM"), !p.onDay) + "  " + untilIn(p.at, now)
}

// view is the picker as the session head's prompt line shows it.
func (p untilPicker) view(now time.Time) string {
	return p.when(now) + " · reason: " + p.reason + "▌"
}

// or is the picker's line while it is open, else the plain prompt's.
func (p untilPicker) or(prompt string) string {
	if p.open {
		return p.view(time.Now())
	}
	return prompt
}

// untilPromptKey gives the picker first claim on a blocker prompt's key,
// returning the prompt's new input and whether the key was taken.
// A preset's key opens it on the preset (openPreset).
func untilPromptKey(p *untilPicker, input string, msg tea.KeyMsg, now time.Time, presets []DeferPreset) (string, bool) {
	key := msg.String()
	if i := slices.IndexFunc(presets, func(pr DeferPreset) bool { return pr.Key == key }); i >= 0 {
		if q, ok := openPreset(input, presets[i], now); ok {
			*p = q
			return p.text(), true
		}
	}
	switch key {
	case "ctrl+t", "ctrl+d":
		*p = openUntil(input, key == "ctrl+d", now)
	default:
		if !p.open {
			return input, false
		}
		p.key(msg, now)
	}
	return p.text(), true
}

// openPreset is the picker on a preset's time, dated when that is not
// today. The preset's reason replaces the typed one; without one, what was
// typed (less any time in it) stays the reason.
func openPreset(input string, pr DeferPreset, now time.Time) (untilPicker, bool) {
	at, ok := parseUntil(pr.At, now)
	if !ok {
		return untilPicker{}, false
	}
	reason := sanitizeDeferReason(pr.Reason)
	if reason == "" {
		if _, typed, ok := untilInText(input, now); ok {
			reason = typed
		} else {
			reason = sanitizeDeferReason(input)
		}
	}
	return openUntil(joinUntil(at.Format("Mon Jan 2 3:04 PM"), reason), !sameDay(at, now), now), true
}

// presetHints is the presets as the empty prompt lists them:
// "^P PM deploy 9pm".
func presetHints(presets []DeferPreset) string {
	var out []string
	for _, pr := range presets {
		hint := "^" + strings.ToUpper(strings.TrimPrefix(pr.Key, "ctrl+"))
		if r := sanitizeDeferReason(pr.Reason); r != "" {
			hint += " " + r
		}
		out = append(out, hint+" "+pr.At)
	}
	return strings.Join(out, " · ")
}

// withPresetHints adds the presets to an empty prompt's key help.
func withPresetHints(text, input string, presets []DeferPreset) string {
	if h := presetHints(presets); input == "" && h != "" {
		return text + " · " + h
	}
	return text
}

const untilFooterHint = "←→ 15 min · ↑↓ hour"

// arrowKeys is the key help for setting the picker's time.
func (p untilPicker) arrowKeys() string {
	switch {
	case p.onDay:
		return "←→ day · ↑↓ week · tab time"
	case p.dated:
		return untilFooterHint + " · tab day"
	}
	return untilFooterHint + " · ^D another day"
}
