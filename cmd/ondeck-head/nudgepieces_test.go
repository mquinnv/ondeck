package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestNudgePieces(t *testing.T) {
	a := strings.Repeat("a", nudgePieceMax)
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"empty", "", nil},
		{"short", "hello", []string{"hello"}},
		{"just fits", a, []string{a}},
		{"one more", a + "b", []string{a, "b"}},
		{"a rune across the cut", a[:399] + "é!", []string{a[:399], "é!"}},
		{"a rune up to the cut", a[:398] + "é!", []string{a[:398] + "é", "!"}},
		{"four bytes across the cut", a[:397] + "🙂", []string{a[:397], "🙂"}},
		{"a semicolon at the cut", a[:399] + ";b;", []string{a[:399] + ";", "b;"}},
	} {
		if got := nudgePieces(c.text); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	for _, text := range []string{strings.Repeat("né🙂;日 ", 700), strings.Repeat("\x80", 900)} {
		got := nudgePieces(text)
		if strings.Join(got, "") != text {
			t.Error("the pieces do not make the text")
		}
		for _, p := range got {
			if len(p) == 0 || len(p) > nudgePieceMax || utf8.ValidString(text) && !utf8.ValidString(p) {
				t.Errorf("piece of %d bytes: %q", len(p), p)
			}
		}
	}
}

// nudgeTmux puts a tmux on PATH that shows an empty prompt and logs every
// send-keys, failing the failAt-th (0: none). sleeps gets the waits.
func nudgeTmux(t *testing.T, failAt int) (sent func() []string, sleeps *[]time.Duration) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	prompt, err := filepath.Abs("testdata/prompt_empty.txt")
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = capture-pane ]; then cat '%s'; exit; fi
for last; do :; done
printf '%%s\n' "$last" >> '%s'
[ "$(wc -l < '%s')" -ne %d ]
`, prompt, log, log, failAt)
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	sleeps = new([]time.Duration)
	was := nudgeSleep
	nudgeSleep = func(d time.Duration) { *sleeps = append(*sleeps, d) }
	t.Cleanup(func() { nudgeSleep = was })
	return func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}, sleeps
}

func TestNudgeTypesInPieces(t *testing.T) {
	a := strings.Repeat("a", nudgePieceMax)
	long := a[:399] + ";" + a + "end"
	pieces := []string{a[:399] + `\;`, a, "end"}
	const gap = 50 * time.Millisecond
	for _, c := range []struct {
		name, text string
		failAt     int
		out        nudgeOutcome
		sent       []string
		sleeps     []time.Duration
	}{
		{"one call", a, 0, nudgeSent, []string{a, "Enter"}, []time.Duration{teardownKeyDelay}},
		{"long", long, 0, nudgeSent, append(pieces[:3:3], "Enter"), []time.Duration{gap, gap, teardownKeyDelay}},
		{"first fails", long, 1, nudgeTyped, pieces[:1], nil},
		{"second fails", long, 2, nudgeTyped, pieces[:2], []time.Duration{gap}},
		{"last fails", long, 3, nudgeTyped, pieces, []time.Duration{gap, gap}},
		{"enter fails", long, 4, nudgeTyped, append(pieces[:3:3], "Enter"), []time.Duration{gap, gap, teardownKeyDelay}},
	} {
		t.Run(c.name, func(t *testing.T) {
			sent, sleeps := nudgeTmux(t, c.failAt)
			if out := nudgeClaudePaneOutcome("%1", c.text); out != c.out {
				t.Errorf("outcome %v, want %v", out, c.out)
			}
			if got := sent(); !reflect.DeepEqual(got, c.sent) {
				t.Errorf("sent %q", got)
			}
			if !reflect.DeepEqual(*sleeps, c.sleeps) {
				t.Errorf("waited %v, want %v", *sleeps, c.sleeps)
			}
		})
	}
}
