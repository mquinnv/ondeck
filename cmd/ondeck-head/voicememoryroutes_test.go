package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// newMemoryHub is a propose hub whose store is in a temp dir.
func newMemoryHub(t *testing.T) *proposeHub {
	t.Helper()
	p := newProposeHub(t)
	p.memory = &voiceMemory{path: filepath.Join(t.TempDir(), "memory.json")}
	return p
}

func stored(t *testing.T, p *proposeHub) []voiceMemoryEntry {
	t.Helper()
	entries, err := p.memory.load()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func postMemory(t *testing.T, p *proposeHub, path string, body map[string]string) (int, voiceRunResult) {
	t.Helper()
	rec := postVoice(p.h, path, body)
	var r voiceRunResult
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("%s: %d %q", path, rec.Code, rec.Body)
	}
	return rec.Code, r
}

func TestVoiceRememberRoute(t *testing.T) {
	p := newMemoryHub(t)
	for _, kind := range []string{"commitment", "parked", "approval"} {
		before := time.Now()
		code, r := postMemory(t, p, "remember", map[string]string{"kind": kind, "text": "say " + kind, "limits": "today", "session": "ondeck-3"})
		if code != 200 || r.Result != "saved" {
			t.Fatalf("%s: %d %+v", kind, code, r)
		}
		if d := before.Add(-10 * time.Minute).Sub(p.after).Abs(); d > 5*time.Second {
			t.Errorf("%s: speech was asked for after %v", kind, p.after)
		}
		e := stored(t, p)[len(stored(t, p))-1]
		if e.ID != r.Note || e.Kind != kind || e.Text != "say "+kind || e.Limits != "today" || e.Session != "ondeck-3" || e.State != "open" {
			t.Errorf("%s: stored %+v, note %q", kind, e, r.Note)
		}
	}
	// A preference and a person only come through a proposal, whatever else
	// is wrong with them.
	for _, kind := range []string{"preference", "person"} {
		for _, text := range []string{"likes it short", ""} {
			if code, r := postMemory(t, p, "remember", map[string]string{"kind": kind, "text": text}); code != 409 || r.Result != "needs_yes" {
				t.Errorf("%s %q: %d %+v", kind, text, code, r)
			}
		}
	}
	if n := len(stored(t, p)); n != 3 {
		t.Errorf("%d entries, want 3", n)
	}
}

func TestVoiceMemoryWritesNeedSpeech(t *testing.T) {
	p := newMemoryHub(t)
	_, saved := postMemory(t, p, "remember", map[string]string{"kind": "parked", "text": "x"})
	before, err := os.ReadFile(p.memory.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		spoke bool
		err   error
	}{{false, nil}, {true, errors.New("unreadable")}} {
		p.spoke, p.err, p.after = c.spoke, c.err, time.Time{}
		for _, w := range []struct {
			path string
			body map[string]string
		}{
			{"remember", map[string]string{"kind": "parked", "text": "y"}},
			{"finish", map[string]string{"id": saved.Note, "state": "done"}},
			{"forget", map[string]string{"id": saved.Note}},
		} {
			asked := time.Now()
			if code, r := postMemory(t, p, w.path, w.body); code != 409 || r.Result != "no_yes" {
				t.Errorf("%s %+v: %d %+v", w.path, c, code, r)
			}
			if d := asked.Add(-10 * time.Minute).Sub(p.after).Abs(); d > 5*time.Second {
				t.Errorf("%s: speech was asked for after %v", w.path, p.after)
			}
		}
	}
	if after, _ := os.ReadFile(p.memory.path); string(after) != string(before) {
		t.Errorf("the store changed without speech:\n%s", after)
	}
}

func TestVoiceMemoryRouteRefusals(t *testing.T) {
	p := newMemoryHub(t)
	long := strings.Repeat("\U0001F600", voiceMemoryTextMax+1)
	for _, c := range []struct {
		path string
		body map[string]string
		code int
		want string
	}{
		{"remember", map[string]string{"kind": "parked", "text": "mail a@example.com"}, 409, "private"},
		{"remember", map[string]string{"kind": "parked", "text": long}, 409, "long"},
		{"remember", map[string]string{"kind": "parked", "text": strings.Repeat("x", 6000)}, 409, "long"},
		{"remember", map[string]string{"kind": "parked", "text": ""}, 400, "bad request"},
		{"remember", map[string]string{"kind": "nope", "text": "x"}, 400, "bad request"},
		{"remember", map[string]string{"kind": "parked", "text": "x", "session": "a\nb"}, 400, "bad request"},
		{"remember", map[string]string{"kind": "parked", "text": "x", "session": "a\u202eb"}, 400, "bad request"},
		{"remember", map[string]string{"kind": "parked", "text": "x", "session": strings.Repeat("é", 101)}, 400, "bad request"},
		{"finish", map[string]string{"id": "abcd", "state": "open"}, 400, "bad request"},
		{"finish", map[string]string{"id": " ", "state": "done"}, 400, "bad request"},
		{"finish", map[string]string{"state": "done"}, 400, "bad request"},
		{"forget", map[string]string{}, 400, "bad request"},
		{"finish", map[string]string{"id": "abcd", "state": "done"}, 404, "gone"},
		{"forget", map[string]string{"id": "abcd"}, 404, "gone"},
	} {
		if code, r := postMemory(t, p, c.path, c.body); code != c.code || r.Result != c.want {
			t.Errorf("%s %.60v: %d %q, want %d %q", c.path, c.body, code, r.Result, c.code, c.want)
		}
	}
	if n := len(stored(t, p)); n != 0 {
		t.Errorf("%d entries after refusals", n)
	}
	if code, r := postMemory(t, p, "remember", map[string]string{"kind": "parked", "text": "x", "session": strings.Repeat("é", 100)}); code != 200 {
		t.Errorf("a session of 100 runes: %d %+v", code, r)
	}
}

func TestVoiceFinishAndForgetRoutes(t *testing.T) {
	p := newMemoryHub(t)
	var ids []string
	for range 3 {
		_, r := postMemory(t, p, "remember", map[string]string{"kind": "commitment", "text": "x"})
		ids = append(ids, r.Note)
	}
	for _, c := range []struct {
		path, id, state, want string
	}{
		{"finish", ids[0], "done", "done"},
		{"finish", ids[1], "cancelled", "cancelled"},
		{"finish", ids[0], "done", "gone"},
		{"forget", ids[2], "", "forgotten"},
		{"forget", ids[2], "", "gone"},
	} {
		body := map[string]string{"id": c.id}
		if c.state != "" {
			body["state"] = c.state
		}
		if _, r := postMemory(t, p, c.path, body); r.Result != c.want {
			t.Errorf("%s %s: %q, want %q", c.path, c.id, r.Result, c.want)
		}
	}
	var states []string
	for _, e := range stored(t, p) {
		states = append(states, e.State)
	}
	if !slices.Equal(states, []string{"done", "cancelled"}) {
		t.Errorf("states %q", states)
	}
}

// A store that is damaged, or has nowhere to be, answers error to every write
// and is left alone.
func TestVoiceMemoryRoutesWithoutStore(t *testing.T) {
	p := newMemoryHub(t)
	if err := os.WriteFile(p.memory.path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := p.memory
	for _, m := range []*voiceMemory{broken, nil} {
		p.memory = m
		for _, w := range []struct {
			path string
			body map[string]string
		}{
			{"remember", map[string]string{"kind": "parked", "text": "x"}},
			{"finish", map[string]string{"id": "abcd", "state": "done"}},
			{"forget", map[string]string{"id": "abcd"}},
		} {
			if code, r := postMemory(t, p, w.path, w.body); code != 500 || r.Result != "error" {
				t.Errorf("%s, store %v: %d %+v", w.path, m != nil, code, r)
			}
		}
	}
	rec := postVoice(p.h, "propose", map[string]any{"kind": "remember", "args": []string{"person", "x", "", ""}})
	if got := voiceResultOf(rec.Code, rec.Body.Bytes()); got != "error" {
		t.Errorf("propose with no store: %d %q", rec.Code, got)
	}
	if data, _ := os.ReadFile(broken.path); string(data) != "damaged" {
		t.Errorf("the damaged store was changed: %q", data)
	}
}

func TestVoiceMemoryRoutesNeedToken(t *testing.T) {
	p := newMemoryHub(t)
	for _, path := range []string{"remember", "finish", "forget"} {
		if rec := serve(p.h, remoteReq("POST", "/remote/voice/"+path, `{}`, "")); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without the token: %d", path, rec.Code)
		}
	}
}

func TestVoiceRememberProposal(t *testing.T) {
	p := newMemoryHub(t)
	id, lines := proposeID(t, p.h, "remember", "preference", "short answers", "on calls", "ondeck-3")
	want := []string{"REMEMBER preference", "TEXT short answers", "LIMITS on calls", "SESSION ondeck-3"}
	if !slices.Equal(lines, want) {
		t.Errorf("lines %q", lines)
	}
	if n := len(stored(t, p)); n != 0 {
		t.Fatalf("saved before run: %d", n)
	}
	code, r := runVoiceID(p.h, id)
	entries := stored(t, p)
	if code != 200 || r.Result != "saved" || len(entries) != 1 || r.Note != entries[0].ID {
		t.Fatalf("run: %d %+v, stored %+v", code, r, entries)
	}
	if e := entries[0]; e.Kind != "preference" || e.Text != "short answers" || e.Limits != "on calls" || e.Session != "ondeck-3" {
		t.Errorf("stored %+v", e)
	}
	runVoiceID(p.h, id)
	if n := len(stored(t, p)); n != 1 {
		t.Errorf("saved %d times", n)
	}
	if _, lines := proposeID(t, p.h, "remember", "person", "Ana is support", "", ""); !slices.Equal(lines, []string{"REMEMBER person", "TEXT Ana is support"}) {
		t.Errorf("lines without options %q", lines)
	}
}

func TestVoiceRememberProposalRefusals(t *testing.T) {
	p := newMemoryHub(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"commitment", "x", "", ""}, "bad request"},
		{[]string{"preference", "x", ""}, "bad request"},
		{[]string{"preference", "x", "", "", ""}, "bad request"},
		{[]string{"preference", "", "", ""}, "bad request"},
		{[]string{"person", "x", "", "a\tb"}, "bad request"},
		{[]string{"person", "call 910-555-0142", "", ""}, "private"},
		{[]string{"person", "x", strings.Repeat("y", voiceMemoryTextMax+1), ""}, "long"},
	} {
		rec := postVoice(p.h, "propose", map[string]any{"kind": "remember", "args": c.args})
		if got := voiceResultOf(rec.Code, rec.Body.Bytes()); got != c.want || rec.Code != voiceRefusals[c.want] {
			t.Errorf("%.60q: %d %q, want %q", c.args, rec.Code, got, c.want)
		}
	}
	if p.proposals.cur != nil {
		t.Error("a refused remember left a proposal")
	}
	if n := len(stored(t, p)); n != 0 {
		t.Errorf("%d entries", n)
	}
}

// captureTeardown collects what teardownLogf writes until the test ends.
func captureTeardown(t *testing.T) func() string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "teardown")
	if err != nil {
		t.Fatal(err)
	}
	// This uses up the process-wide Once, so no later test opens the real log.
	teardownLogOnce.Do(func() {})
	teardownLogMu.Lock()
	prev := teardownLogFile
	teardownLogFile = f
	teardownLogMu.Unlock()
	t.Cleanup(func() {
		teardownLogMu.Lock()
		teardownLogFile = prev
		teardownLogMu.Unlock()
		f.Close()
	})
	return func() string {
		data, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func TestVoiceMemoryLogKeepsWordsOut(t *testing.T) {
	logged := captureTeardown(t)
	p := newMemoryHub(t)
	body := map[string]string{"kind": "parked", "text": "zebra-text", "limits": "zebra-limit"}
	_, saved := postMemory(t, p, "remember", body)
	id, _ := proposeID(t, p.h, "remember", "preference", "zebra-text", "zebra-limit", "")
	if _, r := runVoiceID(p.h, id); r.Result != "saved" {
		t.Fatalf("run: %+v", r)
	}
	postMemory(t, p, "finish", map[string]string{"id": saved.Note, "state": "done"})
	postMemory(t, p, "forget", map[string]string{"id": saved.Note})
	// The failures log too.
	if err := os.WriteFile(p.memory.path, []byte(`["zebra-text"`), 0o600); err != nil {
		t.Fatal(err)
	}
	postMemory(t, p, "remember", body)
	id, _ = proposeID(t, p.h, "remember", "person", "zebra-text", "zebra-limit", "")
	runVoiceID(p.h, id)

	log := logged()
	if !strings.Contains(log, "REMEMBER preference") || !strings.Contains(log, "can't be parsed") {
		t.Errorf("the log is missing what it should say:\n%s", log)
	}
	if strings.Contains(log, "zebra") {
		t.Errorf("the log holds his words:\n%s", log)
	}
}

// The lobby's own hub keeps the store in the voice state directory.
func TestRemoteHubMemoryPath(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	h := newRemoteHub(newWebFleet(), RemoteConfig{}, remoteTestToken, nil)
	if h.memory == nil || h.memory.path != filepath.Join(state, "ondeck", "voice", "memory.json") {
		t.Errorf("memory %+v", h.memory)
	}
}

// A session is stored and read back like any text, so it takes nothing
// private either.
func TestVoiceMemorySessionPrivate(t *testing.T) {
	p := newMemoryHub(t)
	for _, session := range []string{"a@example.com", "910-555-0142", "sk-abc123def456ghi789"} {
		body := map[string]string{"kind": "parked", "text": "x", "session": session}
		if code, r := postMemory(t, p, "remember", body); code != 409 || r.Result != "private" {
			t.Errorf("%q: %d %+v", session, code, r)
		}
		rec := postVoice(p.h, "propose", map[string]any{"kind": "remember", "args": []string{"person", "x", "", session}})
		if got := voiceResultOf(rec.Code, rec.Body.Bytes()); got != "private" {
			t.Errorf("propose %q: %d %q", session, rec.Code, got)
		}
	}
	if n := len(stored(t, p)); n != 0 {
		t.Errorf("%d entries after refusals", n)
	}
	for _, session := range []string{"ondeck-3", "homelife-salesforce-4", "remix-2026-12-23"} {
		body := map[string]string{"kind": "parked", "text": "x", "session": session}
		if code, r := postMemory(t, p, "remember", body); code != 200 {
			t.Errorf("%q: %d %+v", session, code, r)
		}
	}
}

// A store that fails is worth a warning with no debug log on, still without
// what was to be saved.
func TestVoiceMemoryStoreErrorsAreWarnings(t *testing.T) {
	t.Setenv("ONDECK_WARN_LOG_DIR", t.TempDir())
	p := newMemoryHub(t)
	if err := os.WriteFile(p.memory.path, []byte(`["zebra-text"`), 0o600); err != nil {
		t.Fatal(err)
	}
	postMemory(t, p, "remember", map[string]string{"kind": "parked", "text": "zebra-text", "limits": "zebra-limit"})
	postMemory(t, p, "forget", map[string]string{"id": "abcd"})
	path, _ := warnLogPath()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	for _, want := range []string{"voice memory: save:", "voice memory: forgotten:"} {
		if !strings.Contains(log, want) {
			t.Errorf("the warnings lack %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "zebra") {
		t.Errorf("the warnings hold his words:\n%s", log)
	}
}
