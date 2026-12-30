package main

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Saturday, 1:20 PM.
var untilNow = time.Date(2026, 12, 19, 13, 20, 0, 0, time.Local)

func TestUntilInText(t *testing.T) {
	day := func(mo time.Month, d, h, m, y int) time.Time { return time.Date(y, mo, d, h, m, 0, 0, time.Local) }
	for _, c := range []struct {
		in     string
		at     time.Time
		reason string
	}{
		{"until 3:30 PM", day(12, 19, 15, 30, 2026), ""},
		{"until 3pm · portal resize", day(12, 19, 15, 0, 2026), "portal resize"},
		{"Until 15:30", day(12, 19, 15, 30, 2026), ""},
		{"until 9:00 AM", day(12, 20, 9, 0, 2026), ""}, // already past: the next one
		{"until today 9:00 AM", day(12, 19, 9, 0, 2026), ""},
		{"until 12:05 am", day(12, 20, 0, 5, 2026), ""},
		{"until tomorrow 9am", day(12, 20, 9, 0, 2026), ""},
		{"until Mon Dec 21 9:00 AM · a · b", day(12, 21, 9, 0, 2026), "a · b"},
		{"until Jan 4 9:00 AM", day(1, 4, 9, 0, 2027), ""},
		{"until Fri Dec 18 9:00 AM", day(12, 18, 9, 0, 2026), ""}, // overdue, not next year
	} {
		at, reason, ok := untilInText(c.in, untilNow)
		if !ok || !at.Equal(c.at) || reason != c.reason {
			t.Errorf("%q = %v %q %v, want %v %q", c.in, at, reason, ok, c.at, c.reason)
		}
	}
	for _, in := range []string{"", "until", "until Ana replies", "until 5", "until 5pm ET", "until 25:00",
		"until 13pm", "until 3:75 PM", "until Tue Dec 21 9:00 AM", "until Feb 30 9:00 AM", "3:30 PM"} {
		if at, _, ok := untilInText(in, untilNow); ok {
			t.Errorf("%q read as %v, want free text", in, at)
		}
	}
	// An overdue December date read in January is still last year's.
	if at, ok := parseUntil("Dec 31 9:00 AM", day(1, 2, 9, 0, 2027)); !ok || at.Year() != 2026 {
		t.Errorf("Dec 31 in January = %v %v", at, ok)
	}
}

func TestDeferSubmitUntil(t *testing.T) {
	at := time.Date(2026, 12, 19, 15, 30, 0, 0, time.Local)
	reason, link, ev := deferSubmit("until Sat Dec 19 3:30pm · resize", "web", nil, untilNow)
	if reason != "until 3:30 PM · resize" || link.set() || ev != untilEvent(at, untilNow) || !ev.set() {
		t.Errorf("got %q %v %v", reason, link, ev)
	}
	if !waitsByItself(reason) {
		t.Error("the stored text must carry the glyph")
	}
	if note, _ := newEventNote(nil, "until 11:59 PM", "web", nil); note != "" {
		t.Errorf("a time is not a new event: %q", note)
	}
}

// Resubmitting a time that has just passed keeps it due.
func TestKeepEventSinceUntilDue(t *testing.T) {
	at := time.Now().Add(-5 * time.Second)
	cur := untilEvent(at, at.Add(-time.Hour))
	if got := keepEventSince(untilEvent(at.AddDate(0, 0, 1), time.Now()), cur, "until "+at.Format("3:04 PM")); got != cur {
		t.Errorf("got %v, want %v", got, cur)
	}
}

func TestJudgeUntil(t *testing.T) {
	ev := untilEvent(untilNow, untilNow.Add(-time.Hour))
	// No log is needed.
	if v, _ := judgeEvent(ev, nil, false, untilNow.Add(-time.Second)); v != blockerHold {
		t.Errorf("early = %v", v)
	}
	if v, _ := judgeEvent(ev, nil, false, untilNow); v != blockerEmitted {
		t.Errorf("due = %v", v)
	}
}

// A sleeper due is released with a nudge after the grace.
func TestSleepWatchUntil(t *testing.T) {
	var r sleepRecord
	ev := untilEvent(untilNow, untilNow.Add(-time.Hour))
	r.DeferReason, r.DeferEvent, r.DeferEventSince = "until 1:20 PM", ev.Name, ev.Since
	w := &deferWatch{}
	var got []deferWatchAction
	for _, d := range []time.Duration{-time.Minute, 0, deferGrace} {
		act, _ := sleepWatchStep(r, w, nil, nil, untilNow.Add(d), true, nil, false)
		got = append(got, act)
	}
	if want := []deferWatchAction{watchNone, watchNone, watchClearNudge}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestUntilNudgeText(t *testing.T) {
	ev := untilEvent(untilNow, untilNow)
	want := "ondeck: it is now past Sat Dec 19 1:20 PM, the time this session was deferred until (resize). Pick up where you left off."
	if got := deferEventNudgeText(ev.Name, "", "until 1:20 PM · resize"); got != want {
		t.Errorf("got %q", got)
	}
	if got := deferEventNudgeText(ev.Name, "", "until 1:20 PM"); strings.Contains(got, "(") {
		t.Errorf("got %q", got)
	}
}

func TestUntilPicker(t *testing.T) {
	press := func(p *untilPicker, keys ...tea.KeyType) {
		for _, k := range keys {
			p.key(tea.KeyMsg{Type: k}, untilNow)
		}
	}
	p := openUntil("resize", false, untilNow)
	if got := p.text(); got != "until Sat Dec 19 2:15 PM · resize" {
		t.Errorf("today opens at %q", got)
	}
	press(&p, tea.KeyRight, tea.KeyUp, tea.KeyTab)
	if got := p.at.Format("3:04 PM"); got != "3:30 PM" {
		t.Errorf("stepped to %s", got)
	}
	for range 20 {
		press(&p, tea.KeyUp)
	}
	if got := untilClock(p.at, untilNow); got != "11:45 PM" {
		t.Errorf("latest = %s, want today's last slot", got)
	}
	for range 20 {
		press(&p, tea.KeyDown)
	}
	if got := untilClock(p.at, untilNow); got != "1:30 PM" {
		t.Errorf("earliest = %s", got)
	}

	p = openUntil("", true, untilNow)
	if got := p.text(); got != "until Sun Dec 20 9:00 AM" {
		t.Errorf("dated opens at %q", got)
	}
	press(&p, tea.KeyRight, tea.KeyUp, tea.KeyTab, tea.KeyLeft)
	p.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("go")}, untilNow)
	if got := p.text(); got != "until Mon Dec 28 8:45 AM · go" {
		t.Errorf("dated = %q", got)
	}
	// Reopened on its own text, it starts where it was.
	if q := openUntil(p.text(), true, untilNow); !q.at.Equal(p.at) || q.reason != "go" {
		t.Errorf("reopened = %v %q", q.at, q.reason)
	}
	// No slot left today.
	if q := openUntil("", false, time.Date(2026, 12, 19, 23, 50, 0, 0, time.Local)); !q.dated {
		t.Error("late in the day the dated picker must open")
	}
}

// The selector opens in the lobby, enter closes it, and a reopened prompt is
// a plain one.
func TestLobbyUntilRequest(t *testing.T) {
	m := swModel{width: 200, height: 40}
	m.snap.Sessions = []swSession{{Name: "web", HeadPane: "%1", State: "Idle"}}
	m.openDeferEdit(m.snap.Sessions[0])
	m.deferUntil = openUntil(m.deferInput, true, time.Now())
	m.deferInput = m.deferUntil.text()
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "⧗ until: ‹ ") || !strings.Contains(view, "enter defer · esc back · ←→ day") {
		t.Fatalf("selector not shown:\n%s", view)
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(swModel)
	if cmd == nil || m.deferring || m.deferUntil.open {
		t.Error("enter must defer and close the selector")
	}
	m.openDeferPrompt(m.snap.Sessions[0])
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if m = next.(swModel); !m.deferUntil.open || !strings.HasPrefix(m.deferInput, "until ") {
		t.Errorf("^T: open=%v input=%q", m.deferUntil.open, m.deferInput)
	}
}

func TestDeferCommandUntil(t *testing.T) {
	var writes [][]string
	tmux := func(args ...string) (string, error) {
		if args[0] == "set-option" {
			writes = append(writes, args)
		}
		return "", nil
	}
	run := func(args ...string) (int, string) {
		var out, errb bytes.Buffer
		code := runDefer(args, &out, &errb, func(string) string { return "%1" }, tmux, func() time.Time { return untilNow }, t.TempDir()+"/log")
		return code, out.String() + errb.String()
	}
	at := time.Date(2026, 12, 19, 15, 30, 0, 0, time.Local)
	if code, out := run("--until", "3:30 PM", "--reason", "resize"); code != 0 || !strings.Contains(out, "deferred until Sat Dec 19 3:30 PM") {
		t.Fatalf("code %d, %s", code, out)
	}
	want := deferEventArgs("%1", deferWaitValue, "until 3:30 PM · resize", untilEvent(at, untilNow))
	if len(writes) != 1 || !reflect.DeepEqual(writes[0], want) {
		t.Errorf("wrote %v\nwant %v", writes, want)
	}
	for _, bad := range [][]string{{"--until", "soon"}, {"--until", ""}, {"--until", "today 9:00 AM"}, {"--until", "3pm", "--on-event", "x"}} {
		if code, _ := run(bad...); code != 2 {
			t.Errorf("%v: code %d, want 2", bad, code)
		}
	}
	if len(writes) != 1 {
		t.Errorf("a refused time wrote %v", writes[1:])
	}
}

// A preset key opens the picker already on the preset's time and reason, so
// the prompt is one key and enter away from the defer.
func TestUntilPreset(t *testing.T) {
	presets := []DeferPreset{{Key: "ctrl+p", At: "9pm", Reason: "PM deploy"}}
	ctrlP := tea.KeyMsg{Type: tea.KeyCtrlP}
	var p untilPicker
	in, ok := untilPromptKey(&p, "", ctrlP, untilNow, presets)
	if !ok || !p.open || p.dated {
		t.Fatalf("ctrl+p: ok=%v open=%v dated=%v", ok, p.open, p.dated)
	}
	if in != "until Sat Dec 19 9:00 PM · PM deploy" {
		t.Errorf("input = %q", in)
	}
	// The arrows still move it.
	in, _ = untilPromptKey(&p, in, tea.KeyMsg{Type: tea.KeyUp}, untilNow, presets)
	if in != "until Sat Dec 19 10:00 PM · PM deploy" {
		t.Errorf("after up = %q", in)
	}

	// Typed text is kept as the reason when the preset has none.
	p = untilPicker{}
	in, _ = untilPromptKey(&p, "portal resize", ctrlP, untilNow,
		[]DeferPreset{{Key: "ctrl+p", At: "9pm"}})
	if in != "until Sat Dec 19 9:00 PM · portal resize" {
		t.Errorf("no preset reason = %q", in)
	}

	// Past the time today, it is tomorrow's, on the dated picker.
	p = untilPicker{}
	late := time.Date(2026, 12, 19, 22, 0, 0, 0, time.Local)
	in, _ = untilPromptKey(&p, "", ctrlP, late, presets)
	if !p.dated || in != "until Sun Dec 20 9:00 PM · PM deploy" {
		t.Errorf("late: dated=%v input=%q", p.dated, in)
	}

	// A key no preset names is the prompt's own.
	p = untilPicker{}
	if _, ok := untilPromptKey(&p, "x", tea.KeyMsg{Type: tea.KeyCtrlN}, untilNow, presets); ok || p.open {
		t.Error("ctrl+n taken with no preset on it")
	}
	if got := presetHints(presets); got != "^P PM deploy 9pm" {
		t.Errorf("hints = %q", got)
	}
}
