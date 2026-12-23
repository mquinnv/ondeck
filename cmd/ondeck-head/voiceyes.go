package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// Whether the user has said anything on the call, or typed anything to the
// conductor, since a proposal was made. It is read from the conductor's own
// transcript, where Claude Code marks what a person said and typed. What the
// words meant is for the conductor to judge; that there were any is not.

// voiceYesTail is how much of the transcript's end is read. A proposal lives
// ten minutes, so an answer to it is near the end.
const voiceYesTail = 4 << 20

// voiceSaid is a transcript record as far as this check reads it.
type voiceSaid struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	voiceSaidMarks
	Message struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment struct {
		Type string `json:"type"`
		voiceSaidMarks
		Prompt json.RawMessage `json:"prompt"`
	} `json:"attachment"`
}

// voiceSaidMarks says who a message came from and when. A record carries them
// itself; one that reached the conductor in the middle of a turn carries them
// on its attachment.
type voiceSaidMarks struct {
	IsMeta       bool            `json:"isMeta"`
	SpokenOnCall json.RawMessage `json:"spokenOnCall"`
	Origin       *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	SentAtMs  int64  `json:"sentAtMs"`
	Timestamp string `json:"timestamp"`
}

// human reports whether a person said or typed it. An origin that names
// anything else (a peer session, a task notification) rules it out, whatever
// other mark it carries.
func (m voiceSaidMarks) human() bool {
	if m.IsMeta {
		return false
	}
	if m.Origin != nil {
		return m.Origin.Kind == "human"
	}
	return bytes.HasPrefix(m.SpokenOnCall, []byte("{"))
}

// times are the usable instants the marks carry.
func (m voiceSaidMarks) times() []time.Time {
	var out []time.Time
	if m.SentAtMs > 0 {
		out = append(out, time.UnixMilli(m.SentAtMs))
	}
	if at, err := time.Parse(time.RFC3339Nano, m.Timestamp); err == nil {
		out = append(out, at)
	}
	return out
}

// saidAt is when the user said or typed the record, false when it is not
// theirs or has no usable time. Of the times it carries the earliest counts:
// words are said before they are delivered, so a sender's clock that runs
// ahead cannot move them past a proposal they came before.
func (r voiceSaid) saidAt() (time.Time, bool) {
	if r.IsSidechain || r.IsMeta {
		return time.Time{}, false
	}
	marks, text := r.voiceSaidMarks, r.Message.Content
	times := marks.times()
	switch {
	case r.Type == "user":
	case r.Type == "attachment" && r.Attachment.Type == "queued_command":
		marks, text = r.Attachment.voiceSaidMarks, r.Attachment.Prompt
		times = append(times, marks.times()...)
	default:
		return time.Time{}, false
	}
	if !marks.human() || !voiceHasWords(text) || len(times) == 0 {
		return time.Time{}, false
	}
	first := times[0]
	for _, at := range times[1:] {
		if at.Before(first) {
			first = at
		}
	}
	return first, true
}

// voiceHasWords reports whether content, a string or a list of blocks, holds
// text. A tool result anywhere in it means the record is not a message.
func voiceHasWords(content json.RawMessage) bool {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return strings.TrimSpace(s) != ""
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return false
	}
	words := false
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return false
		}
		words = words || b.Type == "text" && strings.TrimSpace(b.Text) != ""
	}
	return words
}

// voiceSpokeAfter reports whether the transcript at path holds something the
// user said on the call, or typed, after after. A line that does not parse is
// not speech; a file that cannot be read is an error.
func voiceSpokeAfter(path string, after time.Time) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, err
	}
	start := max(fi.Size()-voiceYesTail, 0)
	data, err := io.ReadAll(io.NewSectionReader(f, start, voiceYesTail))
	if err != nil {
		return false, err
	}
	if start > 0 {
		// The first line is most likely cut, and its end may still parse.
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if !bytes.Contains(line, []byte(`"spokenOnCall"`)) && !bytes.Contains(line, []byte(`"human"`)) {
			continue
		}
		var r voiceSaid
		if json.Unmarshal(line, &r) != nil {
			continue
		}
		if at, ok := r.saidAt(); ok && at.After(after) {
			return true, nil
		}
	}
	return false, nil
}

// conductorSpokeAfter is the hub's live spokeFn: voiceSpokeAfter on the voice
// conductor's transcript. No conductor means nobody he could have spoken to;
// two mean it is not known which call the words were on.
func (h *remoteHub) conductorSpokeAfter(after time.Time) (bool, error) {
	sessions, _ := h.fleet.remoteSnapshot()
	pane := ""
	for _, s := range sessions {
		if !s.VoiceConductor {
			continue
		}
		if pane != "" {
			return false, errors.New("more than one session is marked as the voice conductor")
		}
		if pane = s.ClaudePane; pane == "" {
			return false, errors.New("the voice conductor has no claude pane")
		}
	}
	if pane == "" {
		return false, nil
	}
	path, ok := remoteTranscriptPath(paneMapDir(), claudeProjectsPath(), pane)
	if !ok {
		return false, errors.New("the voice conductor's transcript was not found")
	}
	return voiceSpokeAfter(path, after)
}
