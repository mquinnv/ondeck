package main

import (
	"testing"
	"time"
)

var swTestNow = time.Unix(1_800_000_000, 0)

// swRows is idle sessions called names.
func swRows(names ...string) []swSession {
	out := make([]swSession, len(names))
	for i, n := range names {
		out[i] = swSession{Name: n, State: "idle", Context: -1}
	}
	return out
}

func swNames(rows []swSession) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return out
}

func TestSwitcherFilter(t *testing.T) {
	rows := []swSession{
		{Name: "Alpha"},
		{Name: "b", Topic: "Fix Login"},
		{Name: "c", Prompt: "deploy the THING"},
	}
	for q, want := range map[string][]string{
		"alp":     {"Alpha"},
		"login":   {"b"},
		"thing":   {"c"},
		"":        {"Alpha", "b", "c"},
		"nomatch": {},
	} {
		got := switcherFilter(rows, q)
		if len(got) != len(want) {
			t.Errorf("filter %q = %v, want %v", q, swNames(got), want)
			continue
		}
		for i := range want {
			if got[i].Name != want[i] {
				t.Errorf("filter %q = %v, want %v", q, swNames(got), want)
			}
		}
	}
}
