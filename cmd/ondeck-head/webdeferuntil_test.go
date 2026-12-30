package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The web remote's date and time picker: the page sends a moment in Unix
// seconds and the server writes it as blocker text. See
// docs/superpowers/specs/2026-12-29-web-defer-until-design.md.

func TestRemoteBlockerText(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	jan5 := time.Date(2027, 1, 5, 9, 0, 0, 0, time.Local)
	for _, tc := range []struct{ reason, want string }{
		{"on Ana", "until Tue Jan 5 9:00 AM · on Ana"},
		{"", "until Tue Jan 5 9:00 AM"},
		{"until 5pm · x", "until Tue Jan 5 9:00 AM · x"},
		// A stored date long past no longer parses, and still goes.
		{"until Mon Dec 14 9:00 AM · x", "until Tue Jan 5 9:00 AM · x"},
		{"until Mon Dec 14 9:00 AM", "until Tue Jan 5 9:00 AM"},
	} {
		// Seconds within the minute are dropped.
		got, err := remoteBlockerText(tc.reason, jan5.Unix()+30, now)
		if err != nil || got != tc.want {
			t.Errorf("%q: got %q %v, want %q", tc.reason, got, err, tc.want)
		}
		if at, _, ok := untilInText(got, now); !ok || at.Unix() != jan5.Unix() {
			t.Errorf("%q reads back as %v %v, want %v", got, at, ok, jan5)
		}
	}
	if got, err := remoteBlockerText("until 5pm · x", 0, now); err != nil || got != "until 5pm · x" {
		t.Errorf("no time: got %q %v, want the reason untouched", got, err)
	}
	for _, tc := range []struct {
		what string
		at   time.Time
		want string
	}{
		{"now", now, "that time has passed"},
		{"a minute ago", now.Add(-time.Minute), "that time has passed"},
		{"301 days off", now.AddDate(0, 0, 301), "that is more than 300 days away"},
	} {
		if got, err := remoteBlockerText("x", tc.at.Unix(), now); err == nil || err.Error() != tc.want {
			t.Errorf("%s: got %q %v, want error %q", tc.what, got, err, tc.want)
		}
	}
}

// soon is a whole-minute moment two days off, so its text always has a date.
func soon() time.Time { return time.Now().Add(48 * time.Hour).Truncate(time.Minute) }

// withoutSince drops a logged event defer's last argument, the set-time
// stamp, which follows the clock.
func withoutSince(call string) string { return call[:strings.LastIndex(call, " ")+1] }

func TestRemoteDeferUntil(t *testing.T) {
	_, ft, h := newTestRemote(t, testFleet(idleSession()), nil)
	at, now := soon(), time.Now()
	rec := remoteDo(t, h, "POST", "/api/remote/defer", testRemoteToken, remoteDeferReq{Name: "a", On: true, Reason: "on Ana", Until: at.Unix()})
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	want := "run " + strings.Join(deferEventArgs("%0", deferOnValue, untilReason(at, now, "on Ana"), untilEvent(at, now)), " ")
	if got := ft.log(); len(got) != 1 || withoutSince(got[0]) != withoutSince(want) {
		t.Errorf("tmux = %q, want %q", got, want)
	}

	rec = remoteDo(t, h, "POST", "/api/remote/defer", testRemoteToken, remoteDeferReq{Name: "a", On: true, Until: now.Add(-time.Hour).Unix()})
	if rec.Code != http.StatusBadRequest || remoteCode(t, rec) != "when" {
		t.Errorf("past: got %d %s, want 400 when", rec.Code, rec.Body)
	}
	if got := ft.log(); len(got) != 1 {
		t.Errorf("a passed time reached tmux: %q", got[1:])
	}

	// The limit is on the typed reason, not on the time plus the reason.
	rec = remoteDo(t, h, "POST", "/api/remote/defer", testRemoteToken, remoteDeferReq{Name: "a", On: true, Reason: strings.Repeat("y", remoteDeferReasonMaxRunes), Until: at.Unix()})
	if rec.Code != http.StatusOK {
		t.Errorf("full-length reason with a time: got %d %s", rec.Code, rec.Body)
	}

	// No time on a session that had one removes its event.
	rec = remoteDo(t, h, "POST", "/api/remote/defer", testRemoteToken, remoteDeferReq{Name: "a", On: true, Reason: "on Ana"})
	if got := ft.log(); rec.Code != http.StatusOK || !strings.Contains(got[len(got)-1], "-u "+deferEventOption) {
		t.Errorf("untimed: got %d, tmux %q", rec.Code, got)
	}

	// Undefer takes no time, so even a passed one is ignored.
	rec = remoteDo(t, h, "POST", "/api/remote/defer", testRemoteToken, remoteDeferReq{Name: "a", On: false, Until: now.Add(-time.Hour).Unix()})
	got := ft.log()
	if rec.Code != http.StatusOK || got[len(got)-1] != "run "+strings.Join(deferArgs("%0", false, ""), " ") {
		t.Errorf("undefer: got %d %s, tmux %q", rec.Code, rec.Body, got)
	}
}

func TestRemoteSleepUntil(t *testing.T) {
	r, _, h := newTestRemote(t, testFleet(idleSession(), napSession()), nil)
	sleeps, _ := installLobbyFns(r, nil, nil)
	at := soon()
	past := time.Now().Add(-time.Hour).Unix()
	for _, tc := range []struct {
		path string
		body any
		code int
	}{
		{"/api/remote/sleep", remoteSleepReq{Name: "a", Reason: "on CI", Until: at.Unix()}, http.StatusOK},
		{"/api/remote/defer", remoteDeferReq{Name: "nap", On: true, Reason: "on Bo", Until: at.Unix()}, http.StatusOK},
		{"/api/remote/sleep", remoteSleepReq{Name: "a", Until: past}, http.StatusBadRequest},
		{"/api/remote/defer", remoteDeferReq{Name: "nap", On: true, Until: past}, http.StatusBadRequest},
	} {
		rec := remoteDo(t, h, "POST", tc.path, testRemoteToken, tc.body)
		if rec.Code != tc.code || (tc.code != http.StatusOK && remoteCode(t, rec) != "when") {
			t.Errorf("%s %+v: got %d %s", tc.path, tc.body, rec.Code, rec.Body)
		}
	}
	when := "until " + at.Format("Mon Jan 2 3:04 PM")
	want := []sleepCall{{"a", when + " · on CI", false}, {"nap", when + " · on Bo", true}}
	if !slices.Equal(*sleeps, want) {
		t.Errorf("sleeps = %+v, want %+v", *sleeps, want)
	}
}

// No time in the picker removes a set one on the lobby's paths too.
func TestLobbySleepNoTimeClearsEvent(t *testing.T) {
	var got []deferEvent
	old := swSleepSessionCmd
	swSleepSessionCmd = func(sess swSession, reason string, link deferLink, ev deferEvent, wait bool) tea.Cmd {
		got = append(got, ev)
		return func() tea.Msg { return sleptMsg{name: sess.Name} }
	}
	defer func() { swSleepSessionCmd = old }()
	event := untilEvent(soon(), time.Now())
	m := swTestModel()
	m.snap.Sessions[0].Deferred, m.snap.Sessions[0].DeferEvent = true, event.Name
	done := make(chan error, 1)
	_, cmd := m.Update(remoteSleepMsg{name: "api", reason: "on Ana", done: done})
	if cmd == nil {
		t.Fatal("no sleep command")
	}
	cmd()
	if len(got) != 1 || got[0] != (deferEvent{}) {
		t.Errorf("sleep got ev %+v, want none", got)
	}

	dir := t.TempDir()
	oldDir := sleepDirFn
	sleepDirFn = func() string { return dir }
	defer func() { sleepDirFn = oldDir }()
	m = swSleeperModel()
	rec := m.sleepers["nap"]
	rec.DeferEvent, rec.DeferEventSince = event.Name, event.Since
	m.sleepers["nap"] = rec
	if err := writeSleepRecord(dir, rec); err != nil {
		t.Fatal(err)
	}
	if err := m.rewriteSleeper("nap", "on Ana"); err != nil {
		t.Fatal(err)
	}
	cur, ok := readSleepRecord(dir, "nap")
	if !ok || cur.DeferReason != "on Ana" || cur.DeferEvent != "" || cur.DeferEventSince != "" {
		t.Errorf("record = %+v, want the event cleared", cur)
	}
}

func TestRemoteSessionDeferUntil(t *testing.T) {
	at := soon()
	s := idleSession()
	s.Deferred, s.DeferEvent = true, untilEvent(at, time.Now()).Name
	// Set even for a row that is not listed as upcoming.
	s.FamilyGroup = swGroupDeferred
	if got := toRemoteSession(s, 0).DeferUntil; got != at.Unix() {
		t.Errorf("timed: DeferUntil = %d, want %d", got, at.Unix())
	}
	s.DeferEvent = "beejax-roll"
	if got := toRemoteSession(s, 0).DeferUntil; got != 0 {
		t.Errorf("named event: DeferUntil = %d, want 0", got)
	}
	// An event left over on a session no longer deferred says nothing.
	s.Deferred, s.DeferEvent = false, untilEvent(at, time.Now()).Name
	if got := toRemoteSession(s, 0).DeferUntil; got != 0 {
		t.Errorf("undeferred: DeferUntil = %d, want 0", got)
	}
}
