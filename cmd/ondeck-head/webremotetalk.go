package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// The phone's conductor screen: what a message to the voice conductor from it
// must pass, and starting the conductor.
//
// The conductor reads an action back and waits for a yes. A yes given before
// the read-back was finished must never reach it, so a phone message names the
// place in the conversation it answers, and is typed only while that is still
// the newest turn, and over. The published state and the resting turn
// (restingTurn) can't show that alone: the state lags, a resting conductor's
// stays put from turn to turn, and two replies can have the same words.

// phoneMark leads what the phone sent, so the conductor knows to expect
// misheard words. It also keeps such a message from being a slash, "!" or "#"
// command.
const phoneMark = "[phone] "

var phoneLines = strings.NewReplacer("\n", " ", "\u2028", " ", "\u2029", " ")

// phoneText is text as typed for the phone: marked, and on one line.
func phoneText(text string) string { return phoneMark + phoneLines.Replace(text) }

// The transcript is read back from its end, talkTailMin at first and up to
// talkTailMax, until its newest turn is found.
const (
	talkTailMin = 256 << 10
	talkTailMax = 2 * transcriptLineCap
)

// conductorPlace is where the conductor's conversation stands.
type conductorPlace struct {
	// name is the newest turn's: its transcript, and where in it the turn's
	// last line starts. No two turns share one.
	name string
	// resting: that turn is over, so the conductor is at its prompt.
	resting bool
}

// freshPlace is a conductor nobody has spoken to yet.
var freshPlace = conductorPlace{name: "new", resting: true}

// readConductorPlace reads the place from the transcript at path. An error
// means it can't be told.
func readConductorPlace(path string) (conductorPlace, error) {
	f, err := os.Open(path)
	if err != nil {
		return conductorPlace{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return conductorPlace{}, err
	}
	var inode uint64
	if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
		inode = uint64(sys.Ino)
	}
	for size := int64(talkTailMin); ; size *= 2 {
		start := max(fi.Size()-size, 0)
		data := make([]byte, fi.Size()-start)
		if _, err := io.ReadFull(io.NewSectionReader(f, start, int64(len(data))), data); err != nil {
			return conductorPlace{}, err
		}
		at, found, resting, err := newestTurn(data, start > 0)
		if err != nil {
			return conductorPlace{}, err
		}
		if found || start == 0 {
			// at is -1 for a transcript with no turn in it: a place too.
			return conductorPlace{
				name:    fmt.Sprintf("%s-%x-%d", strings.TrimSuffix(filepath.Base(path), ".jsonl"), inode, start+at),
				resting: resting,
			}, nil
		}
		if size >= talkTailMax {
			return conductorPlace{}, errors.New("no turn near the transcript's end")
		}
	}
}

// newestTurn finds the last line in data that is part of the conversation (at,
// -1 when there is none), whether data holds a turn, and whether the newest one
// is over with nothing on its way in. cut says data starts inside a line.
//
// The queue is what shows a turn first: Claude Code writes the dequeue at once,
// and the turn's own records up to some seconds after. So a dequeue counts as a
// turn that began until something else is seen to have taken it, and no age
// makes it harmless. What takes one without a turn is talk on a voice call,
// which goes to the transcript only, and a command Claude Code answers itself.
func newestTurn(data []byte, cut bool) (at int64, found, resting bool, err error) {
	at = -1
	end := bytes.LastIndexByte(data, '\n')
	resting = end == len(data)-1
	settled := 0              // records that took a dequeue further up
	left, allLeft := 0, false // messages that left the queue
	runs := talkRuns{}
	output := false // a command's output, its command further up
	for end >= 0 {
		start := bytes.LastIndexByte(data[:end], '\n') + 1
		if start == 0 && cut {
			break
		}
		line := data[start:end]
		end = start - 1
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		ev, ok := parseEvent(string(line))
		if !ok {
			return -1, false, false, errors.New("a transcript line can't be read")
		}
		if ev.IsSidechain || ev.IsCompactSummary {
			continue
		}
		mark := talkMark{}
		switch ev.Type {
		case "user", "assistant":
			over := endsTurn(ev, line) || output && isCommandLine(ev, line)
			return max(at, int64(start)), true, resting && over, nil
		case "attachment", "system", "queue-operation":
			if json.Unmarshal(line, &mark) != nil {
				return -1, false, false, errors.New("a transcript line can't be read")
			}
		default:
			continue
		}
		stamp := parseTimestamp(ev.Timestamp)
		if ev.Type == "queue-operation" && runs.lost(stamp) {
			continue
		}
		switch {
		case mark.Attachment.Type == "queued_command":
			return max(at, int64(start)), true, false, nil
		case mark.startsRun():
			if !runs.add(mark.Attachment.ToolUseID, stamp) {
				resting = false
			}
		case mark.Subtype == "voice_call_talk":
			at = max(at, int64(start))
			if len(mark.Fold) == 0 {
				settled++
			}
		case mark.Subtype == "local_command":
			at = max(at, int64(start))
			var text string
			_ = json.Unmarshal(mark.Content, &text)
			if localCommandOutput(text) {
				output = true
			} else if output {
				output = false
				settled++
			}
		case ev.QueueOp == "remove":
			left++
			if mark.Reason == "absorbed_mid_turn" {
				resting = false // a turn took it whose records are not here yet
			}
		case ev.QueueOp == "popAll":
			allLeft = true
		case ev.QueueOp == "dequeue":
			left++
			if settled > 0 {
				settled--
			} else {
				resting = false
			}
		case ev.QueueOp == "enqueue":
			if left > 0 {
				left--
			} else if !allLeft {
				resting = false
			}
		case ev.QueueOp != "":
			resting = false
		}
	}
	return at, false, resting, nil
}

// talkMark is what newestTurn reads of a line that is not a turn's own.
type talkMark struct {
	Subtype    string          `json:"subtype"`
	Reason     string          `json:"reason"`  // queue-operation remove
	Content    json.RawMessage `json:"content"` // local_command
	Fold       json.RawMessage `json:"fold"`    // voice_call_talk handed over inside a turn
	Attachment struct {
		Type     string `json:"type"`
		HookName string `json:"hookName"`
		// ToolUseID is shared by the records of one SessionStart.
		ToolUseID string `json:"toolUseID"`
	} `json:"attachment"`
}

// startsRun reports the record a SessionStart hook leaves when Claude Code
// comes up, before any turn's records. Compaction runs the hook in a live session,
// and an async hook can answer long after.
func (m talkMark) startsRun() bool {
	if m.Attachment.Type == "async_hook_response" {
		return false
	}
	switch m.Attachment.HookName {
	case "SessionStart:startup", "SessionStart:resume", "SessionStart:fork":
		return true
	}
	return false
}

// talkRuns are the runs of Claude Code whose start newestTurn has passed on its
// way up. The message queue is in memory, so what an earlier run left in it is
// gone. A prompt handed over during the start is written above the start's
// records too, but stamped after the oldest of them, so the stamps decide, and
// a missing one keeps the queue record.
type talkRuns struct {
	id       string    // the run being passed
	oldest   time.Time // its oldest record, zero when one has no stamp
	any      bool
	start    time.Time // the latest start of the runs before it
	lastLost time.Time // the latest queue record taken for lost
}

// add notes a run's record. It reports false when the record shows that a queue
// record taken for lost was not.
func (r *talkRuns) add(id string, at time.Time) bool {
	if !r.any || id != r.id {
		if r.oldest.After(r.start) {
			r.start = r.oldest
		}
		r.id, r.oldest, r.any, r.lastLost = id, at, true, time.Time{}
		return true
	}
	if at.Before(r.oldest) {
		r.oldest = at // also when at is zero
	}
	return r.lastLost.IsZero() || r.lastLost.Before(r.oldest)
}

// lost reports whether a queue record stamped at went with an earlier run.
func (r *talkRuns) lost(at time.Time) bool {
	if at.IsZero() || !(at.Before(r.oldest) || at.Before(r.start)) {
		return false
	}
	if at.After(r.lastLost) {
		r.lastLost = at
	}
	return true
}

// isCommandLine reports a user line that is a slash command as Claude Code
// writes one. Skills are written so too: only output right after it shows that
// Claude Code answered it by itself.
func isCommandLine(ev Event, line []byte) bool {
	return ev.Type == "user" && !ev.IsMeta && len(ev.ToolResults) == 0 &&
		strings.HasPrefix(ev.UserText, "/") && bytes.Contains(line, []byte("command-name"))
}

// endsTurn reports whether a user or assistant line leaves the conductor at
// its prompt: the last words of a reply, a turn he interrupted, or a command
// Claude Code answered by itself. Every record of a reply carries the reply's
// stop reason; one without is not known to be the end.
func endsTurn(ev Event, line []byte) bool {
	if ev.Type == "user" {
		return !ev.IsMeta && len(ev.ToolResults) == 0 &&
			(clientOnlyCommand(ev.UserText) || strings.HasPrefix(ev.UserText, "[Request interrupted by user"))
	}
	var raw struct {
		Message struct {
			StopReason string `json:"stop_reason"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &raw) != nil || strings.TrimSpace(ev.UserText) == "" || len(ev.ToolUses) > 0 {
		return false
	}
	switch raw.Message.StopReason {
	case "", "tool_use", "pause_turn":
		return false
	}
	return true
}

// conductorPlaceNow is the place of the conductor s, false when it can't be
// told.
func (r *webRemote) conductorPlaceNow(s swSession) (conductorPlace, bool) {
	if r.convo == nil || s.ClaudePane == "" {
		return conductorPlace{}, false
	}
	path, found := r.convo.path(s.ClaudePane)
	if !found {
		// Claude Code writes no transcript before the first prompt, and the
		// head says so. In any other state there is one that was not found.
		return freshPlace, isBooting(s.State)
	}
	p, err := readConductorPlace(path)
	if err != nil {
		teardownLogf("remote: the conductor's place in %s: %v", path, err)
		return conductorPlace{}, false
	}
	return p, true
}

// conductorTurnSep splits the conductor's turn as the page gets it: the
// resting turn, which one-tap replies are held to as in any session, then the
// place, which phone messages are held to.
const conductorTurnSep = "@"

// conductorTurn is the place part, "" when it can't be told.
func (r *webRemote) conductorTurn(s swSession) string {
	if p, ok := r.conductorPlaceNow(s); ok {
		return conductorTurnSep + p.name
	}
	return ""
}

// phoneSendRefusal is why a phone message to s for turn may not be typed now,
// "" when it may. Whatever can't be told is a reason.
func (r *webRemote) phoneSendRefusal(s swSession, turn string) string {
	if _, limited := publishedLimit(s.State); limited {
		return "the conductor has reached its usage limit and waits for the reset; nothing was sent"
	}
	p, ok := r.conductorPlaceNow(s)
	if !ok {
		return "can't tell where the conductor's conversation is, so nothing was sent"
	}
	fresh := p == freshPlace && isBooting(s.State)
	if !p.resting || !(isWaiting(s.State) || remoteResting(s.State) || fresh) {
		return "the conductor is still working; nothing was sent"
	}
	if _, place, _ := strings.Cut(turn, conductorTurnSep); place != p.name {
		return "the conductor has a newer reply than you were shown; nothing was sent"
	}
	return ""
}

// phoneSendRecheck is phoneSendRefusal for the session as published now.
func (r *webRemote) phoneSendRecheck(name, episode, turn string) string {
	s, ok := r.lookup(name)
	if !ok || webRemoteEpisode(s) != episode {
		return "the conductor has moved on since you looked; nothing was sent"
	}
	return r.phoneSendRefusal(s, turn)
}

// After a failed start the list is looked at talkStartPolls times,
// talkStartPoll apart, for a conductor started elsewhere.
const (
	talkStartPolls = 8
	talkStartPoll  = 500 * time.Millisecond
)

func (r *webRemote) conductorListed() bool {
	return slices.ContainsFunc(r.fleet.rawSessions(), func(s swSession) bool { return s.VoiceConductor })
}

// handleConductorStart is POST /api/remote/conductor/start: the palette's
// "Start voice conductor", without the lobby then going to the session.
func (r *webRemote) handleConductorStart(w http.ResponseWriter, req *http.Request) {
	if !decodeRemote(w, req, &struct{}{}) {
		return
	}
	if r.conductorListed() {
		remoteError(w, http.StatusConflict, "running", "the conductor is already running")
		return
	}
	// Shared with New and with launches by voice (see handleNew).
	if !r.launchMu.TryLock() {
		remoteError(w, http.StatusConflict, "busy", "a session is already starting")
		return
	}
	defer r.launchMu.Unlock()
	by := time.Now().Add(swLaunchTimeout + webWriteTimeout)
	if err := http.NewResponseController(w).SetWriteDeadline(by); err != nil && !errors.Is(err, http.ErrNotSupported) {
		teardownLogf("remote: conductor start: write deadline: %v", err)
	}
	if err := swVoiceStart(); err != nil {
		teardownLogf("remote: starting the conductor failed: %v", err)
		// The lobby's own start may be under way, its session made and not yet
		// marked, which reads as a stranger by that name.
		for range talkStartPolls {
			r.sleep(talkStartPoll)
			if r.conductorListed() {
				remoteError(w, http.StatusConflict, "running", "the conductor is already running")
				return
			}
		}
		remoteError(w, http.StatusBadGateway, "launch", "couldn't start the conductor: "+truncateRunes(err.Error(), 200)+"; check the list before retrying")
		return
	}
	teardownLogf("remote: started the conductor")
	remoteJSON(w, remoteOK{OK: true})
}
