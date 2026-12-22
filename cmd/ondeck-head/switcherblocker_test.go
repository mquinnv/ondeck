package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSwitcherBlockerWraps(t *testing.T) {
	for _, c := range []struct {
		reason string
		lines  int
	}{{"", 0}, {"short", 1}, {strings.Repeat("word ", 9), 2}, {strings.Repeat("word ", 100), 3}, {strings.Repeat("x", 400), 3}} {
		got := switcherBlockerLines(c.reason, 40)
		if len(got) != c.lines {
			t.Errorf("%.12q: %d lines, want %d", c.reason, len(got), c.lines)
		}
		for _, l := range got {
			if ansi.StringWidth(l) > 40 {
				t.Errorf("%.12q: line too wide: %q", c.reason, l)
			}
		}
	}
	if got := switcherBlockerLines(strings.Repeat("word ", 100), 40); !strings.HasSuffix(got[2], "…") {
		t.Errorf("cut without an ellipsis: %q", got[2])
	}
}
