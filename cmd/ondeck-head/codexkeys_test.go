package main

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestCodexWrapChecksBothScreens(t *testing.T) {
	for _, tc := range []struct {
		name, state, box, after string
		sends                   int
	}{
		{"ready", "Ready", "› \x1b[2mAsk anything\x1b[0m", codexDonePrompt, 2},
		{"busy", "Working", "›", codexDonePrompt, 0},
		{"approval", "Approval", "›", codexDonePrompt, 0},
		{"draft", "Ready", "› unfinished", codexDonePrompt, 0},
		{"multiline", "Ready", "›\n  unfinished", codexDonePrompt, 0},
		{"edited", "Ready", "›", codexDonePrompt + " extra", 1},
		{"menu", "Ready", "› 1. Yes", codexDonePrompt, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sends []string
			run := func(args ...string) (string, error) {
				switch args[0] {
				case "display-message":
					x := 2
					if len(sends) > 0 {
						x += len(codexDonePrompt)
					}
					return "%1\tnap\t100\t99\t1\t" + strconv.Itoa(x) + "\t" + tc.state, nil
				case "capture-pane":
					if len(sends) > 0 {
						return "history\n› " + tc.after + "\n", nil
					}
					return "› old\n" + tc.box + "\n", nil
				case "send-keys":
					sends = append(sends, args[len(args)-1])
				default:
					t.Fatal(args)
				}
				return "", nil
			}
			err := codexWrap(run, swSession{Name: "nap", Created: 100, ClaudePane: "%1"}, func(time.Duration) {})
			if len(sends) != tc.sends || (err == nil) != (tc.sends == 2) {
				t.Fatal(sends, err)
			}
			if tc.sends == 2 && !reflect.DeepEqual(sends, []string{codexDonePrompt, "Enter"}) {
				t.Fatal(sends)
			}
		})
	}
}

func TestCodexCloseKeys(t *testing.T) {
	h := &codexHead{self: "%1", sess: swSession{HeadPane: "%1", State: "Idle"}, width: 100, height: 4}
	now := time.Now()
	force := swRunes("X")
	if h.key(force, now) != nil || !strings.Contains(h.View(), "again") {
		t.Fatal(h.View())
	}
	h.key(tea.KeyMsg{Type: tea.KeyEsc}, now)
	if h.key(force, now) != nil || h.key(force, now.Add(6*time.Second)) != nil {
		t.Fatal("cancel or timeout failed")
	}
	if h.key(force, now.Add(7*time.Second)) == nil {
		t.Fatal("missing confirmed close")
	}
	h.pending = false
	h.submitted = now
	h.v = parseCodexTitle("Ready")
	h.observe(now)
	if h.ready || h.key(swRunes("x"), now) != nil {
		t.Fatal("idle alone armed close")
	}
	h.v = parseCodexTitle("Working")
	h.observe(now)
	h.v = parseCodexTitle("Ready")
	h.observe(now)
	if !h.ready {
		t.Fatal("missing review")
	}
	h.v = parseCodexTitle("Working")
	h.observe(now)
	if h.ready || !h.submitted.IsZero() {
		t.Fatal("stale close")
	}
	if h.key(swRunes("t"), now) == nil {
		t.Fatal("missing shell")
	}
}

func TestCodexThreadWake(t *testing.T) {
	id := "12345678-1234-1234-1234-123456789abc"
	file := "n/home/.codex/sessions/rollout-date-" + id + ".jsonl\n"
	if got, err := openCodexRollout("p123\n" + file); err != nil || got.id != id {
		t.Fatal(got, err)
	}
	for _, files := range []string{"", file + strings.Replace(file, "abc", "aaa", 1)} {
		if _, err := openCodexRollout(files); err == nil {
			t.Fatal("guessed thread")
		}
	}
	s := &wakeStub{listing: wakeListingLine("nap", "900", "", "", "")}
	stubWake(t, s)
	r := testSleepRecord("nap", id)
	r.Codex = true
	if err := writeSleepRecord(sleepDirFn(), r); err != nil {
		t.Fatal(err)
	}
	rec, ok := readSleepRecord(sleepDirFn(), "nap")
	if !ok || !sleeperSession(rec).Codex {
		t.Fatal("lost Codex flag")
	}
	msg := wakeCmd(rec, ClaudeConfig{}, wakeUndefer, "")().(swWokeMsg)
	if msg.err != nil || !reflect.DeepEqual(s.launched, [][]string{{"--codex", "-d", "-N", "nap", "-r", id, "--", r.LaunchDir}}) {
		t.Fatal(msg.err, s.launched)
	}
}

func TestCodexSleepKeepsBlocker(t *testing.T) {
	for _, key := range []string{"s", "S"} {
		h := &codexHead{self: "%1", sess: swSession{HeadPane: "%1", State: "Idle"}, width: 100, height: 4}
		h.editor.deferMark = deferMark{Raw: deferWaitValue, Reason: "waiting on CI"}
		h.key(swRunes(key), time.Now())
		m := h.editor
		if !m.deferSleeping || m.deferInput != "waiting on CI" || !m.sleepWait || m.deferEditValue != deferWaitValue {
			t.Errorf("%s: sleeping/input/wait/edit = %v/%q/%v/%q", key, m.deferSleeping, m.deferInput, m.sleepWait, m.deferEditValue)
		}
	}
}
