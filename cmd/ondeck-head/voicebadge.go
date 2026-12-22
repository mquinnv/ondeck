package main

import "github.com/charmbracelet/lipgloss"

// How the voice conductor's own row looks. It is never conducted to
// (waitingQueue), so idle it is not drawn as your turn.

var swBadgeVoiceStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("232")).Background(lipgloss.Color("141"))

// swVoiceBadgeText is the lobby row's badge for the voice session, worn when
// the row has no closing or deferred badge.
func swVoiceBadgeText() string {
	return " " + swBadgeVoiceStyle.Render(" VOICE ")
}

// voiceIdle reports the voice session at rest between turns of a call. A
// question or dialog in it is not idle, so it still shows.
func voiceIdle(s swSession) bool {
	return s.VoiceConductor && s.State == "Idle"
}
