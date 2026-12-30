package main

import (
	"fmt"
	"regexp"
	"strings"
)

// A question in plain text. A session that asks one is at rest, like one that
// has finished, and only its last message tells the two apart: /done asks this
// way before it deletes anything.

// voiceQuestionLines is how many of a message's last lines are searched for a
// question. The choices may follow it in a sentence or in a list, in any words,
// so all of them count, a question that was answered there too: a false warning
// costs a look, and a missed one costs work.
const voiceQuestionLines = 10

var (
	codeFence  = regexp.MustCompile("^(?:`{3,}|~{3,})[\\w-]*$")
	inlineCode = regexp.MustCompile("`[^`]*`")
	// questionMark is one that ends a word, with any punctuation after it, not
	// one inside an address. The full-width one is in none.
	questionMark = regexp.MustCompile(`？|\?[!?.,;:…]*(?:[\s"'”’»)\]}>*_~—–…]|$)`)
)

// mayAsk reports whether a message has a question near its end, which may still
// be open.
func mayAsk(text string) bool {
	lines := strings.Split(text, "\n")
	for i, seen := len(lines)-1, 0; i >= 0 && seen < voiceQuestionLines; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || codeFence.MatchString(line) {
			continue
		}
		if questionMark.MatchString(inlineCode.ReplaceAllString(line, "")) {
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

// questionWarnings says that s may be asking something in plain text.
func (h *remoteHub) questionWarnings(s swSession) []string {
	switch text := h.voiceLastText(s); {
	case text == "":
		return []string{"Whether it is asking something couldn't be checked."}
	case mayAsk(text):
		return []string{"Its last message has a question in it, which may still be open."}
	}
	return nil
}

// voiceSide is what the phone remote holds for a session, and drops with it: the
// questions he set aside there, and messages that wait for a dialog to close.
// Each goes by a name of its own, never shown.
type voiceSide struct{ questions, messages []string }

func (h *remoteHub) voiceSide(s swSession) voiceSide {
	if h.sideFn == nil {
		return voiceSide{}
	}
	return h.sideFn(s)
}

// warnings says what would be lost.
func (v voiceSide) warnings() (warns []string) {
	count := func(n int, one, more string) {
		switch {
		case n == 1:
			warns = append(warns, one)
		case n > 1:
			warns = append(warns, fmt.Sprintf(more, n))
		}
	}
	count(len(v.questions), "A question it asked is set aside on the phone, still open.", "%d questions it asked are set aside on the phone, still open.")
	count(len(v.messages), "A message from the phone is still waiting to go to it, and will be lost.", "%d messages from the phone are still waiting to go to it, and will be lost.")
	return warns
}

// news reports whether now holds something that v, which was read out, did not.
func (v voiceSide) news(now voiceSide) bool {
	return voiceUnwarned(v.questions, now.questions) || voiceUnwarned(v.messages, now.messages)
}

// voiceClosing is voiceClosingText for s. It reads the last message only of a
// session whose wrap-up has come to rest: in a turn, the question there may be
// the one that was just answered.
func (h *remoteHub) voiceClosing(s swSession) string {
	resting := (s.Closing == "ready" || s.Closing == "blocked") && !voiceInTurn(s.State)
	closing := s.Closing
	if s.ClosingUnchecked {
		closing = closingUnchecked
	}
	return voiceClosingText(closing, s.State, resting && mayAsk(h.voiceLastText(s)))
}
