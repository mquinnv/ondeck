package main

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The lobby's side of the voice conductor's memory (voicememory.go): it does
// every write, so that writes take turns and only happen while the user is
// speaking. A proposal is the only way to a preference or a person. Nothing
// here logs an entry's text or limits.

const (
	// voiceMemorySpoke is how recently he must have said something for a write
	// that was not proposed.
	voiceMemorySpoke = 10 * time.Minute
	// voiceMemorySessionMax is in characters.
	voiceMemorySessionMax = 100
)

// voiceMemoryAsked is the kinds saved only after a yes.
var voiceMemoryAsked = []string{"preference", "person"}

// voiceMemoryCheck says why an entry may not be saved, or "" if it may. Both
// ways in go through it: add itself checks nothing.
func voiceMemoryCheck(e voiceMemoryEntry) string {
	if !utf8.ValidString(e.Session) || strings.ContainsFunc(e.Session, voiceMemoryBreaks) ||
		utf8.RuneCountInString(e.Session) > voiceMemorySessionMax {
		return "bad request"
	}
	if refused := voiceMemoryRefusal(e.Kind, e.Text, e.Limits); refused != "" {
		return refused
	}
	if voiceMemoryPrivate(e.Session) {
		return "private"
	}
	return ""
}

func (h *remoteHub) saveVoiceMemory(e voiceMemoryEntry) voiceRunResult {
	if h.memory == nil {
		return voiceRunResult{Result: "error"}
	}
	e, err := h.memory.add(e, time.Now())
	if err != nil {
		warnLogf("remote: voice memory: save: %v", err)
		return voiceRunResult{Result: "error"}
	}
	return voiceRunResult{Result: "saved", Note: e.ID}
}

// voiceMemoryRefused answers, and reports true, when a write that needs no
// proposal may not go ahead: with no store, or without his words.
func (h *remoteHub) voiceMemoryRefused(w http.ResponseWriter) bool {
	if h.memory == nil {
		writeVoiceRun(w, voiceRunResult{Result: "error"})
		return true
	}
	spoke, err := h.spokeFn(time.Now().Add(-voiceMemorySpoke))
	if err != nil {
		teardownLogf("remote: voice memory: whether he spoke can't be told: %v", err)
	}
	if err != nil || !spoke {
		writeVoiceRun(w, voiceRunResult{Result: "no_yes"})
		return true
	}
	return false
}

func (h *remoteHub) serveVoiceRemember(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string `json:"kind"`
		Text    string `json:"text"`
		Limits  string `json:"limits"`
		Session string `json:"session"`
	}
	// The larger cap, so that an over-long text is answered "long".
	if !decodeRemoteBodyMax(w, r, &req, voiceBodyMax) {
		return
	}
	if slices.Contains(voiceMemoryAsked, req.Kind) {
		writeVoiceRun(w, voiceRunResult{Result: "needs_yes"})
		return
	}
	e := voiceMemoryEntry{Kind: req.Kind, Text: req.Text, Limits: req.Limits, Session: req.Session}
	if refused := voiceMemoryCheck(e); refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	if h.voiceMemoryRefused(w) {
		return
	}
	writeVoiceRun(w, h.saveVoiceMemory(e))
}

func (h *remoteHub) serveVoiceFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" || req.State != "done" && req.State != "cancelled" {
		writeVoiceRun(w, voiceRunResult{Result: "bad request"})
		return
	}
	if h.voiceMemoryRefused(w) {
		return
	}
	ok, err := h.memory.finish(req.ID, req.State, time.Now())
	writeVoiceMemoryChange(w, req.State, ok, err)
}

func (h *remoteHub) serveVoiceForget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeVoiceRun(w, voiceRunResult{Result: "bad request"})
		return
	}
	if h.voiceMemoryRefused(w) {
		return
	}
	ok, err := h.memory.forget(req.ID, time.Now())
	writeVoiceMemoryChange(w, "forgotten", ok, err)
}

// writeVoiceMemoryChange answers a change to an entry that is already there.
func writeVoiceMemoryChange(w http.ResponseWriter, done string, ok bool, err error) {
	switch {
	case err != nil:
		warnLogf("remote: voice memory: %s: %v", done, err)
		done = "error"
	case !ok:
		done = "gone"
	}
	writeVoiceRun(w, voiceRunResult{Result: done})
}

// proposeRemember is `propose remember`: args are the kind, the text, the
// limits and the session, the last two possibly empty.
func (h *remoteHub) proposeRemember(_ context.Context, args []string) (voiceDraft, string) {
	if len(args) != 4 || !slices.Contains(voiceMemoryAsked, args[0]) {
		return voiceDraft{}, "bad request"
	}
	e := voiceMemoryEntry{Kind: args[0], Text: args[1], Limits: args[2], Session: args[3]}
	if refused := voiceMemoryCheck(e); refused != "" {
		return voiceDraft{}, refused
	}
	if h.memory == nil {
		return voiceDraft{}, "error"
	}
	lines := []string{"REMEMBER " + e.Kind, "TEXT " + e.Text}
	if e.Limits != "" {
		lines = append(lines, "LIMITS "+e.Limits)
	}
	if e.Session != "" {
		lines = append(lines, "SESSION "+e.Session)
	}
	return voiceDraft{lines: lines, run: func(context.Context) voiceRunResult {
		return h.saveVoiceMemory(e)
	}}, ""
}
