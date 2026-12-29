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
		at, resting, err := newestTurn(data, start > 0)
		if err != nil {
			return conductorPlace{}, err
		}
		if at >= 0 || start == 0 {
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

// newestTurn finds the last line in data that is part of a turn, and whether
// it ends one. at is -1 when there is none. cut says data starts inside a
// line. A last line still being written, or a message on its way in, means the
// conductor is not resting.
func newestTurn(data []byte, cut bool) (at int64, resting bool, err error) {
	end := bytes.LastIndexByte(data, '\n')
	resting = end == len(data)-1
	taken, allTaken := 0, false // messages that left the queue again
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
			return -1, false, errors.New("a transcript line can't be read")
		}
		switch {
		case ev.IsSidechain, ev.IsCompactSummary:
		case ev.Type == "user", ev.Type == "assistant":
			return int64(start), resting && endsTurn(ev, line), nil
		case ev.Type == "attachment" && queuedCommand(line):
			return int64(start), false, nil
		case ev.Type == "queue-operation":
			switch ev.QueueOp {
			case "remove":
				taken++
			case "popAll":
				allTaken = true
			case "enqueue":
				if taken > 0 {
					taken--
				} else if !allTaken {
					resting = false
				}
			default: // dequeue: it is being handed over
				resting = false
			}
		}
	}
	return -1, resting, nil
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

func queuedCommand(line []byte) bool {
	var raw struct {
		Attachment struct {
			Type string `json:"type"`
		} `json:"attachment"`
	}
	return json.Unmarshal(line, &raw) == nil && raw.Attachment.Type == "queued_command"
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

// handleConductorStart is POST /api/remote/conductor/start: the palette's
// "Start voice conductor", without the lobby then going to the session.
func (r *webRemote) handleConductorStart(w http.ResponseWriter, req *http.Request) {
	if !decodeRemote(w, req, &struct{}{}) {
		return
	}
	if i := slices.IndexFunc(r.fleet.rawSessions(), func(s swSession) bool { return s.VoiceConductor }); i >= 0 {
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
		remoteError(w, http.StatusBadGateway, "launch", "couldn't start the conductor: "+truncateRunes(err.Error(), 200))
		return
	}
	teardownLogf("remote: started the conductor")
	remoteJSON(w, remoteOK{OK: true})
}
