package main

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// The voice session's own head says voice, in purple, wherever another head
// says conduct or stay. The glyph still tells whether you can be moved.
func TestVoiceHeadChip(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
	now := time.Unix(1_796_140_000, 0)
	live := conductPublishValue("conducting", now)
	for _, c := range []struct {
		name  string
		state StateKind
		marks bool // the turn carries #stay
		raw   string
		want  string
	}{
		{"busy", StateThinking, false, live, "⏸ voice"},
		{"busy, #stay", StateThinking, true, live, "⏸ voice"},
		{"idle", StateIdle, false, live, "⏵ voice"},
		{"standby", StateThinking, false, conductPublishValue("standby", now), "⏸ voice"},
		{"no lobby", StateThinking, false, "", ""},
	} {
		m := &model{state: State{Kind: c.state}, voice: true, turnStays: c.marks, conductRaw: c.raw}
		chip := m.headConductChip(now)
		if got := strings.TrimSpace(ansi.Strip(chip)); got != c.want {
			t.Errorf("%s: chip = %q, want %q", c.name, got, c.want)
		}
		if c.want != "" && chip != voiceChipStyle.Render(c.want) {
			t.Errorf("%s: chip = %q, not in the voice colour", c.name, chip)
		}
	}
	// Any other session keeps its own words.
	other := &model{state: State{Kind: StateIdle}, conductRaw: live}
	if got := ansi.Strip(other.headConductChip(now)); got != "⏵ conduct" {
		t.Errorf("other session: chip = %q, want ⏵ conduct", got)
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
