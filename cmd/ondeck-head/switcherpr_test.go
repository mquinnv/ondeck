package main

import (
	"testing"
	"time"
)

// swPRRows is a fleet with a PR in each state the lobby colours, one session
// with no PR, and one whose PR status is not cached yet.
func swPRRows() []swSession {
	rows := []swSession{
		{Name: "billing-service", State: "busy", Since: swTestNow.Add(-90 * time.Second), Topic: "retry failed invoices", Context: -1,
			PRRepo: "o/r", PRNumber: 311, PRStatus: PRStatus{State: "OPEN", Checks: prChecksPass}, PRStatusKnown: true},
		{Name: "api", State: "idle", Context: -1,
			PRRepo: "o/r", PRNumber: 1204, PRStatus: PRStatus{State: "OPEN", Checks: prChecksFail}, PRStatusKnown: true},
		{Name: "docs", State: "idle", Context: -1,
			PRRepo: "o/r", PRNumber: 482, PRStatus: PRStatus{State: "OPEN", Draft: true, Checks: prChecksPending}, PRStatusKnown: true},
		{Name: "web", State: "idle", Context: -1,
			PRRepo: "o/r", PRNumber: 96, PRStatus: PRStatus{State: "MERGED", Checks: prChecksPass}, PRStatusKnown: true},
		{Name: "scratch", State: "idle", Context: -1},
		{Name: "fresh", State: "idle", Context: -1, PRRepo: "o/r", PRNumber: 77},
	}
	return rows
}

// Typing a PR number, with or without "#", filters to that session.
func TestSwitcherFilterByPR(t *testing.T) {
	rows := swPRRows()
	for _, q := range []string{"311", "#311", "#31"} {
		got := swNames(switcherFilter(rows, q))
		if len(got) != 1 || got[0] != "billing-service" {
			t.Errorf("filter %q = %v, want [billing-service]", q, got)
		}
	}
	if got := switcherFilter(rows, "#999"); len(got) != 0 {
		t.Errorf("filter #999 = %v", swNames(got))
	}
}
