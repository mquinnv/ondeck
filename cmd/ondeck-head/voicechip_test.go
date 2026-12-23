package main

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// The voice session's own head says it stays while a turn of the call runs,
// as the lobby holds it.
func TestVoiceHeadChip(t *testing.T) {
	now := time.Unix(1_796_140_000, 0)
	live := conductPublishValue("conducting", now)
	for _, c := range []struct {
		name  string
		state StateKind
		marks bool // the turn carries #stay
		raw   string
		want  string
	}{
		{"busy", StateThinking, false, live, "⏸ stay"},
		{"busy, #stay", StateThinking, true, live, "⏸ #stay"},
		{"idle", StateIdle, false, live, "⏵ conduct"},
		{"standby", StateThinking, false, conductPublishValue("standby", now), "⏸ stay"},
		{"no lobby", StateThinking, false, "", ""},
	} {
		m := &model{state: State{Kind: c.state}, voice: true, turnStays: c.marks, conductRaw: c.raw}
		if got := strings.TrimSpace(ansi.Strip(m.headConductChip(now))); got != c.want {
			t.Errorf("%s: chip = %q, want %q", c.name, got, c.want)
		}
	}
}

// The head picks its voice mark up from the poll, whenever it is set, and a
// failed read keeps it.
func TestVoiceHeadLearnsMark(t *testing.T) {
	var marked, missed dataMsg
	applyHeadPoll(headPoll{ok: true, voice: true}, &marked)
	applyHeadPoll(headPoll{}, &missed)
	if !strings.Contains(snapPaneFormat(), voiceConductorOption) {
		t.Error("the poll does not read the voice mark")
	}
	m := model{}
	for i, msg := range []dataMsg{marked, missed} {
		next, _ := m.Update(msg)
		m = next.(model)
		if !m.voice {
			t.Errorf("after poll %d: voice = false", i)
		}
	}
}
