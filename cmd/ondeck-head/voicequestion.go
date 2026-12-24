package main

import (
	"regexp"
	"strings"
)

// A question in plain text. A session that asks one is at rest, like one that
// has finished, and only its last message tells the two apart: /done asks this
// way before it deletes anything.

// voiceQuestionLines is how many of a message's last lines may hold its
// question: the line itself and a few choices or a hint under it. A question
// that was answered this close to the end is taken for an open one, which costs
// a look; the other mistake costs work.
const voiceQuestionLines = 4

var (
	codeFence = regexp.MustCompile("^(?:`{3,}|~{3,})[\\w-]*$")
	// openQuestion is a line that ends in a question mark, or in one and a
	// bracketed list of choices, "(yes / no)", with room for markdown, quotes
	// and brackets around it.
	openQuestion = regexp.MustCompile("\\?[*_`\"'”’)\\]]*" +
		`(?:\s*[(\[](?:[^()\[\]]|[(\[][^()\[\]]*[)\]])*[)\]])?` +
		"[*_`\"'”’)\\].:]*$")
)

// endsInQuestion reports whether a message ends with a question that is still
// open.
func endsInQuestion(text string) bool {
	lines := strings.Split(text, "\n")
	for i, seen := len(lines)-1, 0; i >= 0 && seen < voiceQuestionLines; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || codeFence.MatchString(line) {
			continue
		}
		if openQuestion.MatchString(line) {
			return true
		}
		seen++
	}
	return false
}

// voiceLastText is the last message of s, "" when it can't be read.
func (h *remoteHub) voiceLastText(s swSession) string {
	if s.ClaudePane == "" {
		return ""
	}
	path, ok := h.transcriptFn(s.ClaudePane)
	if !ok {
		return ""
	}
	return strings.TrimSpace(h.texts.get(path))
}

// questionWarnings says that s is asking something in plain text.
func (h *remoteHub) questionWarnings(s swSession) []string {
	switch text := h.voiceLastText(s); {
	case text == "":
		return []string{"Whether it is asking something couldn't be checked."}
	case endsInQuestion(text):
		return []string{"Its last message ends with a question, which nobody has answered."}
	}
	return nil
}

// voiceClosing is voiceClosingText for s. It reads the last message only of a
// session whose wrap-up has come to rest: in a turn, the question there may be
// the one that was just answered.
func (h *remoteHub) voiceClosing(s swSession) string {
	resting := (s.Closing == "ready" || s.Closing == "blocked") && !voiceInTurn(s.State)
	return voiceClosingText(s.Closing, s.State, resting && endsInQuestion(h.voiceLastText(s)))
}
