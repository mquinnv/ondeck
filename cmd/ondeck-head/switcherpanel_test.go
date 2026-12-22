package main

import (
	"reflect"
	"testing"
)

func panelRows() []swSession {
	rows := swRows("c", "a")
	rows[0].HeadPane = "%1"
	rows[1].HeadPane, rows[1].PRRepo, rows[1].PRNumber = "%2", "o/r", 7
	return rows
}

func labels(acts []switcherAction) []string {
	var out []string
	for _, a := range acts {
		out = append(out, a.label)
	}
	return out
}

func TestSessionActionsLabels(t *testing.T) {
	m := switcherCtx{live: true, clipboard: true}
	a := panelRows()[1]
	want := []string{"First in line", "Defer…", "Defer until later today…", "Defer until a date and time…", "Stay for its next prompt", "Sleep…", "Transfer to another account…", "Wrap up (/done)", "Open PR in browser", "Copy PR link"}
	if got := labels(m.sessionActions(a)); !reflect.DeepEqual(got, want) {
		t.Errorf("plain:\n got %v\nwant %v", got, want)
	}
	// Labels flip with state; End appears only once the gate is ready and
	// claude rests, and Wrap up goes once a teardown is under way.
	a.Priority, a.Deferred, a.Closing, a.State = true, true, "ready", "Idle"
	m.stayArmed = map[string]bool{"%2": true}
	m.clipboard = false
	want = []string{"Not first in line", "Undefer…", "Edit blocker…", "Defer until later today…", "Defer until a date and time…", "Cancel stay", "Sleep…", "Sleep, edit blocker…", "Transfer to another account…", "End session", "Open PR in browser"}
	if got := labels(m.sessionActions(a)); !reflect.DeepEqual(got, want) {
		t.Errorf("flipped:\n got %v\nwant %v", got, want)
	}
	a.State = "Thinking"
	for _, l := range labels(m.sessionActions(a)) {
		if l == "End session" {
			t.Error("End offered while claude is busy")
		}
	}
	// A Codex session can't move yet; a sleeper has no pane to close.
	for _, s := range []swSession{{Name: "cx", HeadPane: "%3", Codex: true}, {Name: "z", Sleeping: true}} {
		for _, l := range labels(m.sessionActions(s)) {
			if l == "Transfer to another account…" {
				t.Errorf("Transfer offered on %s", s.Name)
			}
		}
	}
	// No lobby: nothing that needs one. No head: nothing a head decides.
	m.live = false
	a = swSession{Name: "n"}
	if got := labels(m.sessionActions(a)); !reflect.DeepEqual(got, []string{"First in line"}) {
		t.Errorf("no lobby, no head: %v", got)
	}
}
