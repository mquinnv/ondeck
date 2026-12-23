package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var upBase = time.Unix(1_800_000_000, 0)

func upDeferred(name string, at time.Time) swSession {
	s := withDefer(fam(name, 0, "", 0))
	s.DeferEvent = untilEvent(at, upBase).Name
	return s
}

func upLimited(at time.Time) string {
	return limitedPublishPrefix + strconv.FormatInt(at.Unix(), 10)
}

func upGroups(ss []swSession) []swGroup {
	var out []swGroup
	for _, s := range ss {
		out = append(out, s.FamilyGroup)
	}
	return out
}

func upLabels(ss []swSession) []string {
	var out []string
	for i := range ss {
		out = append(out, swDividerAt(ss, i))
	}
	return out
}

func TestReturnAt(t *testing.T) {
	at := upBase.Add(2 * time.Hour)
	timed := upDeferred("timed", at)
	notDeferred := timed
	notDeferred.Deferred = false
	closing := timed
	closing.Closing = "asked"
	named := withDefer(swSession{DeferEvent: "pr-merged"})
	textOnly := withDefer(swSession{DeferReason: "until 3:30 PM"})
	leftover := timed
	leftover.Deferred = false
	leftover.DeferEvent = untilEvent(at.Add(-time.Hour), upBase).Name
	leftover.State = upLimited(at)

	for _, c := range []struct {
		name string
		sess swSession
		ok   bool
	}{
		{"deferred with a time event", timed, true},
		{"deferred with a named event", named, false},
		{"time only in the blocker text", textOnly, false},
		{"not deferred", notDeferred, false},
		{"closing", closing, false},
		{"limited with a reset", swSession{State: upLimited(at)}, true},
		{"limited without a reset", swSession{State: "Limited:0"}, false},
		{"deferred and limited, no event", withDefer(swSession{State: upLimited(at)}), false},
		{"deferred on a named event and limited", withDefer(swSession{DeferEvent: "pr-merged", State: upLimited(at)}), false},
		{"limited with a leftover time event", leftover, true},
	} {
		got, ok := swReturnAt(c.sess)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
		}
		if c.ok && !got.Equal(at) {
			t.Errorf("%s: at = %v, want %v", c.name, got, at)
		}
		if !c.ok && !got.IsZero() {
			t.Errorf("%s: at = %v, want zero", c.name, got)
		}
	}
}

func TestArrangeUpcomingSoonestFirst(t *testing.T) {
	closing := fam("closing", 0, "", 0)
	closing.Closing = "asked"
	got := swArrangeFamilies([]swSession{
		upDeferred("later", upBase.Add(5*time.Hour)),
		withDefer(fam("free", 0, "", 0)),
		fam("live", 0, "", 0),
		upDeferred("soon", upBase.Add(time.Hour)),
		closing,
	})
	want := []string{"live", "closing", "soon", "later", "free"}
	if !slices.Equal(famNames(got), want) {
		t.Errorf("order = %v, want %v", famNames(got), want)
	}
}

func TestArrangeUpcomingFamily(t *testing.T) {
	child := upDeferred("child", upBase.Add(2*time.Hour))
	child.Parent, child.ParentCreated = "parent", 10
	in := []swSession{
		upDeferred("lone", upBase.Add(3*time.Hour)),
		withDefer(fam("parent", 10, "", 0)),
		child,
	}

	got := swArrangeFamilies(in)
	if want := []string{"parent", "child", "lone"}; !slices.Equal(famNames(got), want) {
		t.Errorf("order = %v, want %v", famNames(got), want)
	}
	if want := []swGroup{swGroupUpcoming, swGroupUpcoming, swGroupUpcoming}; !slices.Equal(upGroups(got), want) {
		t.Errorf("groups = %v, want %v", upGroups(got), want)
	}

	in[1].Deferred = false
	got = swArrangeFamilies(in)
	if want := []string{"parent", "child", "lone"}; !slices.Equal(famNames(got), want) {
		t.Errorf("active parent: order = %v, want %v", famNames(got), want)
	}
	if want := []swGroup{swGroupActive, swGroupActive, swGroupUpcoming}; !slices.Equal(upGroups(got), want) {
		t.Errorf("active parent: groups = %v, want %v", upGroups(got), want)
	}
}

// A family's place is its earliest member's, wherever that member is listed.
func TestArrangeUpcomingFamilyEarliestMember(t *testing.T) {
	parent := upDeferred("parent", upBase.Add(5*time.Hour))
	parent.Created = 10
	child := upDeferred("child", upBase.Add(time.Hour))
	child.Parent, child.ParentCreated = "parent", 10

	got := swArrangeFamilies([]swSession{upDeferred("lone", upBase.Add(3*time.Hour)), parent, child})
	if want := []string{"parent", "child", "lone"}; !slices.Equal(famNames(got), want) {
		t.Errorf("order = %v, want %v", famNames(got), want)
	}
}

// The session listing carries no defer event, so the poll has to attach it.
func TestSwPollAttachesDeferEvents(t *testing.T) {
	row := make([]string, len(strings.Split(swSessionListFormat, "\t")))
	row[0], row[1], row[8] = "api", "Idle", deferOnValue
	event := untilEvent(upBase, upBase).Name
	listing := lobbyTagSession + strings.Join(row, "\t") + "\n" +
		lobbyTagPane + "api\t%1\tondeck-head\tt\n" +
		lobbyTagDefer + "api\t" + deferOnValue + "\t" + event + "\n" +
		lobbyTagEnd + "\n"
	bin := t.TempDir()
	out := filepath.Join(bin, "listing")
	if err := os.WriteFile(out, []byte(listing), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n/bin/cat '" + out + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	msg := swPollCmd("%9", nil, "conducting")().(swSnapshotMsg)
	if msg.err != nil || len(msg.snap.Sessions) != 1 {
		t.Fatalf("err %v sessions %+v, want the one session", msg.err, msg.snap.Sessions)
	}
	if got := msg.snap.Sessions[0]; got.DeferEvent != event || got.FamilyGroup != swGroupUpcoming {
		t.Errorf("event %q group %d, want %q in upcoming", got.DeferEvent, got.FamilyGroup, event)
	}
}

func TestUpcomingSleeperSortsWithLive(t *testing.T) {
	snap := swSnapshot{Sessions: []swSession{withDefer(fam("live", 0, "", 0))}}
	snap = swAttachDeferEvents(snap, []liveDefer{
		{name: "live", mark: deferOnValue, event: untilEvent(upBase.Add(3*time.Hour), upBase).Name},
	})
	rec := sleepRecord{}
	rec.SessionName = "nap"
	rec.DeferEvent = untilEvent(upBase.Add(time.Hour), upBase).Name
	out, _, _ := mergeSleepersAt(snap, []sleepRecord{rec}, nil, upBase)

	if want := []string{"nap", "live"}; !slices.Equal(famNames(out.Sessions), want) {
		t.Errorf("order = %v, want %v", famNames(out.Sessions), want)
	}
	if want := []swGroup{swGroupUpcoming, swGroupUpcoming}; !slices.Equal(upGroups(out.Sessions), want) {
		t.Errorf("groups = %v, want %v", upGroups(out.Sessions), want)
	}
}

func TestUpcomingDivider(t *testing.T) {
	active := fam("live", 0, "", 0)
	soon := upDeferred("soon", upBase.Add(time.Hour))
	free := withDefer(fam("free", 0, "", 0))

	got := upLabels(swArrangeFamilies([]swSession{active, soon, free}))
	if want := []string{"", "─ upcoming ", "─ deferred "}; !slices.Equal(got, want) {
		t.Errorf("labels = %q, want %q", got, want)
	}
	got = upLabels(swArrangeFamilies([]swSession{soon, free}))
	if want := []string{"─ upcoming ", "─ deferred "}; !slices.Equal(got, want) {
		t.Errorf("no active rows: labels = %q, want %q", got, want)
	}
}

// upNow is a Wednesday afternoon, so a test's clock texts are fixed.
var upNow = time.Date(2026, time.December, 23, 13, 20, 0, 0, time.Local)

func upDate(month time.Month, day, hour, minute int) time.Time {
	return time.Date(2026, month, day, hour, minute, 0, 0, time.Local)
}

func TestReturnClock(t *testing.T) {
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{upDate(time.December, 23, 15, 30), "3:30 PM"},
		{upDate(time.December, 23, 9, 0), "9:00 AM"},
		{upDate(time.December, 24, 9, 0), "Thu 9:00 AM"},
		{upDate(time.December, 29, 10, 0), "Tue 10:00 AM"},
		{upDate(time.December, 30, 10, 0), "Dec 30 10:00AM"},
		{upDate(time.December, 22, 21, 0), "Dec 22 9:00PM"},
	} {
		got := swReturnClock(c.at, upNow)
		if got != c.want {
			t.Errorf("%v: %q, want %q", c.at, got, c.want)
		}
		if w := lipgloss.Width(got); w > 14 {
			t.Errorf("%q is %d cells, want at most 14", got, w)
		}
	}
}

// The weekday form holds across the new year, and ends a week out.
func TestReturnClockNewYear(t *testing.T) {
	now := time.Date(2026, time.December, 29, 13, 20, 0, 0, time.Local)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2027, time.January, 2, 9, 0, 0, 0, time.Local), "Sat 9:00 AM"},
		{time.Date(2027, time.January, 11, 9, 0, 0, 0, time.Local), "Jan 11 9:00AM"},
	} {
		if got := swReturnClock(c.at, now); got != c.want {
			t.Errorf("%v: %q, want %q", c.at, got, c.want)
		}
	}
}

func TestCountdown(t *testing.T) {
	const day = 24 * time.Hour
	for _, c := range []struct {
		in   time.Duration
		want string
	}{
		{12*time.Minute + 30*time.Second, "12:30"},
		{2*time.Hour + 10*time.Minute, "2h10m"},
		{43 * time.Hour, "1d19h"},
		{9*day + 23*time.Hour, "9d23h"},
		{12 * day, "12d"},
		{0, "due"},
		{-8 * time.Hour, "due"},
	} {
		got := swCountdown(upNow.Add(c.in), upNow)
		if got != c.want {
			t.Errorf("%v: %q, want %q", c.in, got, c.want)
		}
		if w := lipgloss.Width(got); w > swAgeColW {
			t.Errorf("%q is %d cells, want at most %d", got, w, swAgeColW)
		}
	}
}

// upRow is a deferred session listed in upcoming, returning at at, with the
// blocker a time defer stores.
func upRow(name string, at time.Time, reason string) swSession {
	return swSession{
		Name: name, State: "Idle", Since: upNow.Add(-9 * time.Minute), Context: 38,
		Deferred: true, DeferEvent: untilEvent(at, upNow).Name,
		DeferReason: untilReason(at, upNow, reason), FamilyGroup: swGroupUpcoming,
	}
}

func TestRowBlocker(t *testing.T) {
	at := upDate(time.December, 23, 15, 30)
	timed := upRow("timed", at, "portal resize")
	with := func(change func(*swSession)) swSession {
		s := timed
		change(&s)
		return s
	}
	const whole = "⧗ until 3:30 PM · portal resize"
	for _, c := range []struct {
		name string
		sess swSession
		want string
	}{
		{"time and reason", timed, "portal resize"},
		{"dated time", with(func(s *swSession) { s.DeferReason = "until Thu Dec 24 9:00 AM · x" }), "x"},
		{"time only", with(func(s *swSession) { s.DeferReason = "until 3:30 PM" }), ""},
		{"text with no time to drop", with(func(s *swSession) { s.DeferReason = "portal resize" }), "portal resize"},
		{"usage limit", swSession{State: upLimited(at), FamilyGroup: swGroupUpcoming}, "usage limit"},
		{"working", with(func(s *swSession) { s.State = "Thinking" }), whole},
		{"family is active", with(func(s *swSession) { s.FamilyGroup = swGroupActive }), whole},
	} {
		if got := swRowBlocker(c.sess); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// upViewRows are the five ways a row in upcoming can be drawn.
func upViewRows(reason string) []swSession {
	at := upDate(time.December, 23, 15, 30)
	sleeper := upRow("sleeper", at, reason)
	sleeper.State, sleeper.Since = "", time.Time{}
	sleeper.Sleeping, sleeper.SleptAt = true, upNow.Add(-3*time.Hour).Unix()
	working := upRow("working", at, reason)
	working.State = "Thinking"
	due := upRow("pastdue", upDate(time.December, 23, 13, 0), reason)
	limited := swSession{Name: "limited", State: upLimited(at), Since: upNow.Add(-9 * time.Minute), Context: 38,
		FamilyGroup: swGroupUpcoming}
	return []swSession{upRow("idle", at, reason), sleeper, working, due, limited}
}

// upRender is a row's lines without their divider, ANSI stripped.
func upRender(m swModel, sess swSession) []string {
	m.snap = swSnapshot{Sessions: []swSession{sess}}
	var out []string
	for _, l := range m.sessionLines(m.snap.Sessions, 0, -1, m.rowCols(), upNow) {
		if l = ansi.Strip(l); !strings.Contains(l, swUpcomingDividerLabel) {
			out = append(out, l)
		}
	}
	return out
}

func TestUpcomingRowView(t *testing.T) {
	m := newSwModel("%9")
	m.width, m.height = 200, 24
	ctxCell := func(line string) int {
		before, _, ok := strings.Cut(line, "38%")
		if !ok {
			t.Fatalf("no context cell in %q", line)
		}
		return lipgloss.Width(before)
	}
	active := upRender(m, swSession{Name: "active", State: "Idle", Since: upNow, Context: 38})
	want := ctxCell(active[0])

	all := active
	rows := map[string]string{}
	for _, sess := range upViewRows("portal resize") {
		lines := upRender(m, sess)
		rows[sess.Name] = strings.Join(lines, "\n")
		all = append(all, lines...)
		if got := ctxCell(lines[0]); got != want {
			t.Errorf("%s: context column at %d, want %d\n%s", sess.Name, got, want, lines[0])
		}
	}
	t.Log("\n" + strings.Join(all, "\n"))

	for name, c := range map[string]struct{ has, not []string }{
		"idle":    {[]string{"3:30 PM", "2h10m", "portal resize"}, []string{"Idle", "until"}},
		"sleeper": {[]string{"3:30 PM", "2h10m", "SLEEP"}, []string{"asleep", "until"}},
		"working": {[]string{swStateText("Thinking"), "9:00", "until 3:30 PM"}, []string{"2h10m"}},
		"pastdue": {[]string{"1:00 PM", "due"}, []string{"Idle", "until"}},
		"limited": {[]string{"3:30 PM", "2h10m", "LIMIT", "usage limit"}, []string{"until"}},
	} {
		for _, s := range c.has {
			if !strings.Contains(rows[name], s) {
				t.Errorf("%s: %q missing from\n%s", name, s, rows[name])
			}
		}
		for _, s := range c.not {
			if strings.Contains(rows[name], s) {
				t.Errorf("%s: %q should not be in\n%s", name, s, rows[name])
			}
		}
	}
}

// sessionRows budgets the lines sessionLines draws; a blocker the columns
// already say leaves no line 2, and both must know it.
func TestUpcomingRowCount(t *testing.T) {
	for _, width := range []int{200, 130, 90} {
		for _, compact := range []bool{false, true} {
			for _, reason := range []string{"portal resize", ""} {
				for _, sess := range upViewRows(reason) {
					m := newSwModel("%9")
					m.width, m.height, m.compact = width, 24, compact
					m.snap = swSnapshot{Sessions: []swSession{sess}}
					_, want := m.sessionRows(m.snap.Sessions)
					lines := m.sessionLines(m.snap.Sessions, 0, -1, m.rowCols(), upNow)
					if len(lines) != want {
						t.Errorf("width %d compact %v reason %q %s: %d lines, budgeted %d",
							width, compact, reason, sess.Name, len(lines), want)
					}
				}
			}
		}
	}
}
