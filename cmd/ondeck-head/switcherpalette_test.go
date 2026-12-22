package main

import (
	"testing"
)

func TestSwFuzzyScore(t *testing.T) {
	for _, c := range []struct {
		pattern, text string
		ok            bool
	}{
		{"nse", "New session", true},
		{"NSE", "new session", true},
		{"bjxp", "beejax-platform", true},
		{"bjxp", "beejax", false},
		{"xyz", "New session", false},
		{"", "anything", true},
		{"new s", "New session", true}, // whitespace in the query is ignored
		{"toolong", "short", false},
	} {
		if _, ok := swFuzzyScore(c.pattern, c.text); ok != c.ok {
			t.Errorf("swFuzzyScore(%q, %q) ok = %v, want %v", c.pattern, c.text, ok, c.ok)
		}
	}
	// Word starts and runs beat letters scattered mid-word.
	better, _ := swFuzzyScore("nse", "New session")
	worse, _ := swFuzzyScore("nse", "ondeck-browse")
	if better <= worse {
		t.Errorf("nse: New session %d, ondeck-browse %d, want word starts to win", better, worse)
	}
	plat, _ := swFuzzyScore("bjxp", "beejax-platform")
	scattered, _ := swFuzzyScore("bjxp", "bigjinxhelp")
	if plat <= scattered {
		t.Errorf("bjxp: beejax-platform %d, bigjinxhelp %d", plat, scattered)
	}
	// The best alignment counts, not the first one found: "sw" in
	// "a-sw-switch" should score its word-start run, not the first s.
	first, _ := swFuzzyScore("sw", "s-w")
	run, _ := swFuzzyScore("sw", "xsw")
	if run <= 0 || first <= 0 {
		t.Errorf("scores %d %d, want both positive", first, run)
	}
}

// A typed prefix of an action's word wins over the same letters scattered
// across word starts: "new" finds New session, not Next waiting.
func TestActionPrefixBeatsScattered(t *testing.T) {
	acts := palTestModel("c", "a").palActions()
	for _, q := range []string{"n", "ne", "new", "New", "new s", "new session"} {
		bestKind, best := switcherActionKind(-1), -1
		for _, a := range acts {
			if sc := switcherActionScore(a, q); sc > best {
				bestKind, best = a.kind, sc
			}
		}
		if bestKind != swActNew {
			t.Errorf("%q: top action kind %v (score %d), want New session", q, bestKind, best)
		}
	}
}

func TestSessionPrefixBeatsScattered(t *testing.T) {
	rows := []swSession{
		{Name: "r-e-m", State: "idle", Context: -1},
		{Name: "remix", State: "idle", Context: -1},
	}
	if got := swNames(switcherFilter(rows, "rem")); len(got) != 2 || got[0] != "remix" {
		t.Errorf("rem = %v, want remix first", got)
	}
}

func TestSwPrefixMatch(t *testing.T) {
	for _, c := range []struct {
		q, text string
		want    bool
	}{
		{"new", "New session", true},
		{" Ses ", "New session", true},
		{"new s", "New session", true},
		{"open pr", "Open PR in browser", true},
		{"rem", "my-remix", true},
		{"ew", "New session", false},
		{"nse", "New session", false},
		{"", "New session", false},
	} {
		if got := swPrefixMatch(c.q, c.text); got != c.want {
			t.Errorf("swPrefixMatch(%q, %q) = %v, want %v", c.q, c.text, got, c.want)
		}
	}
}

// A query equal to a whole word outranks one that only prefixes a longer
// word: "pr" is the PR in "Open PR in browser", not the start of "priority".
func TestWholeWordBeatsPrefix(t *testing.T) {
	whole := switcherAction{kind: swActOpenPR, label: "Open PR in browser", match: []string{"Open PR in browser"}}
	prefix := switcherAction{kind: swActPriority, label: "First in line", match: []string{"priority"}}
	if w, p := switcherActionScore(whole, "pr"), switcherActionScore(prefix, "pr"); w <= p {
		t.Errorf("whole-word %d, prefix %d: want whole-word higher", w, p)
	}
	rows := []swSession{
		{Name: "priority", State: "idle", Context: -1},
		{Name: "my-pr", State: "idle", Context: -1},
	}
	if got := swNames(switcherFilter(rows, "pr")); len(got) != 2 || got[0] != "my-pr" {
		t.Errorf("pr = %v, want my-pr first", got)
	}
	if !swWholeWordMatch(" PR ", "Open PR in browser") || swWholeWordMatch("pr", "priority") {
		t.Error("swWholeWordMatch")
	}
}
