package main

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// A blocker resubmitted just after its time has come. Text without a day reads
// as tomorrow's then and must keep the due event; text that names tomorrow
// means it.

type dueCase struct {
	what, input string
	want        deferEvent // Since "" is any but the due event's
	reason      string
}

// dueCases is a defer whose time came within the last minute, and what each
// text submitted over it must leave.
func dueCases() (due deferEvent, cases []dueCase) {
	at := time.Now().Truncate(time.Minute)
	due = untilEvent(at, at.Add(-time.Hour))
	next := at.AddDate(0, 0, 1)
	want := deferEvent{Name: untilEvent(next, at).Name}
	dated := next.Format("Mon Jan 2 3:04 PM")
	return due, []dueCase{
		{"dated", "until " + dated + " · x", want, "until " + dated + " · x"},
		{"tomorrow", "until tomorrow " + at.Format("3:04 PM") + " · x", want, "until " + dated + " · x"},
		{"undated", "until " + at.Format("3:04 PM") + " · x", due, ""},
	}
}

func (c dueCase) check(t *testing.T, due, ev deferEvent, reason string) {
	t.Helper()
	if ev.Name != c.want.Name {
		t.Errorf("%s: event %q, want %q", c.what, ev.Name, c.want.Name)
	}
	if kept := ev.Since == due.Since; kept != (c.want.Since != "") {
		t.Errorf("%s: since %q, due event's %q", c.what, ev.Since, due.Since)
	}
	if c.reason != "" && reason != c.reason {
		t.Errorf("%s: reason %q, want %q", c.what, reason, c.reason)
	}
}

func TestRewriteSleeperOverDueTime(t *testing.T) {
	due, cases := dueCases()
	for _, c := range cases {
		dir := useSleepDir(t)
		m := swSleeperModel()
		rec := m.sleepers["nap"]
		rec.DeferEvent, rec.DeferEventSince = due.Name, due.Since
		m.sleepers["nap"] = rec
		if err := writeSleepRecord(dir, rec); err != nil {
			t.Fatal(err)
		}
		if err := m.rewriteSleeper("nap", c.input); err != nil {
			t.Fatal(err)
		}
		got, _ := readSleepRecord(dir, "nap")
		c.check(t, due, deferEvent{Name: got.DeferEvent, Since: got.DeferEventSince}, got.DeferReason)
	}
}

func TestRemoteSleepOverDueTime(t *testing.T) {
	due, cases := dueCases()
	var ev deferEvent
	var reason string
	oldSleep, oldRead := swSleepSessionCmd, swReadDeferMark
	swSleepSessionCmd = func(sess swSession, r string, link deferLink, e deferEvent, wait bool) tea.Cmd {
		reason, ev = r, e
		return func() tea.Msg { return sleptMsg{name: sess.Name} }
	}
	swReadDeferMark = func(string) deferMark { return deferMark{Raw: deferOnValue, Event: due} }
	defer func() { swSleepSessionCmd, swReadDeferMark = oldSleep, oldRead }()
	for _, c := range cases {
		m := swTestModel()
		m.snap.Sessions[0].Deferred, m.snap.Sessions[0].DeferEvent = true, due.Name
		_, cmd := m.Update(remoteSleepMsg{name: "api", reason: c.input, done: make(chan error, 1)})
		if cmd == nil {
			t.Fatalf("%s: no sleep command", c.what)
		}
		cmd()
		c.check(t, due, ev, reason)
	}
}

func TestDeferSubmitCmdOverDueTime(t *testing.T) {
	writes := captureDeferWrites(t)
	due, cases := dueCases()
	for _, c := range cases {
		argv := runDeferCmd(t, writes, deferSubmitCmd("%1", deferOnValue, c.input, "beejax", nil, time.Now(), due))
		name, _, _ := argvSets(argv, deferEventOption)
		since, _, _ := argvSets(argv, deferEventSinceOption)
		reason, _, _ := argvSets(argv, deferReasonOption)
		c.check(t, due, deferEvent{Name: name, Since: since}, reason)
	}
}

// A new time ends the back-off of a sleeper whose auto-wake failed: the watch
// would otherwise skip it when that time comes. The same event leaves it.
func TestRewriteSleeperNewTimeEndsWakeBackoff(t *testing.T) {
	due, cases := dueCases()
	for _, c := range cases {
		dir := useSleepDir(t)
		m := swSleeperModel()
		rec := m.sleepers["nap"]
		rec.DeferEvent, rec.DeferEventSince = due.Name, due.Since
		m.sleepers["nap"] = rec
		if err := writeSleepRecord(dir, rec); err != nil {
			t.Fatal(err)
		}
		m.autoWakeFailed = map[string]int64{"nap": rec.SleptAt}
		if err := m.rewriteSleeper("nap", c.input); err != nil {
			t.Fatal(err)
		}
		_, held := m.autoWakeFailed["nap"]
		if want := c.want.Name == due.Name; held != want {
			t.Errorf("%s: backed off = %v, want %v", c.what, held, want)
		}
	}
}
