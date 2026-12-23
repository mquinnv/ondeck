package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// yesAt is the instant the proposal in these tests was made.
var yesAt = time.Date(2026, 12, 23, 17, 40, 0, 0, time.UTC)

func yesFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "conductor.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func yesStamp(d time.Duration) string { return yesAt.Add(d).Format("2006-01-02T15:04:05.000Z") }

// yesSpeech is a user record of speech, said and delivered at those offsets
// from the proposal.
func yesSpeech(said, delivered time.Duration) string {
	return fmt.Sprintf(`{"type":"user","isSidechain":false,"promptSource":"queued","spokenOnCall":{"lineUuids":["x"]},"sentAtMs":%d,"timestamp":%q,"message":{"role":"user","content":"yes"}}`,
		yesAt.Add(said).UnixMilli(), yesStamp(delivered))
}

func TestVoiceSpokeAfter(t *testing.T) {
	const s = time.Second
	after := yesStamp(5 * s)
	for _, c := range []struct {
		name, line string
		want       bool
	}{
		{"speech", yesSpeech(4*s, 5*s), true},
		{"speech before", yesSpeech(-9*s, -8*s), false},
		{"said before, delivered after", yesSpeech(-1*s, 5*s), false},
		{"said at the same instant", yesSpeech(0, 5*s), false},
		{"a sender's clock running ahead", yesSpeech(60*s, -1*s), false},
		{"mid-turn", `{"type":"attachment","attachment":{"type":"queued_command","spokenOnCall":{"callerMayNotKnow":true},"timestamp":"` + after + `","prompt":"yes"},"timestamp":"` + after + `"}`, true},
		{"mid-turn before", `{"type":"attachment","attachment":{"type":"queued_command","spokenOnCall":{"callerMayNotKnow":true},"timestamp":"` + yesStamp(-s) + `","prompt":"yes"},"timestamp":"` + after + `"}`, false},
		{"mid-turn, not speech", `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"task-notification","timestamp":"` + after + `","prompt":"yes"},"timestamp":"` + after + `"}`, false},
		{"mid-turn from a peer", `{"type":"attachment","attachment":{"type":"queued_command","origin":{"kind":"peer"},"timestamp":"` + after + `","prompt":"yes"},"timestamp":"` + after + `"}`, false},
		{"another attachment", `{"type":"attachment","attachment":{"type":"file","spokenOnCall":{},"timestamp":"` + after + `","prompt":"yes"},"timestamp":"` + after + `"}`, false},
		{"typed", `{"type":"user","promptSource":"typed","origin":{"kind":"human"},"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, true},
		{"typed, as blocks", `{"type":"user","promptSource":"typed","origin":{"kind":"human"},"timestamp":"` + after + `","message":{"role":"user","content":[{"type":"text","text":"yes"}]}}`, true},
		{"typed before", `{"type":"user","promptSource":"typed","origin":{"kind":"human"},"timestamp":"` + yesStamp(-s) + `","message":{"role":"user","content":"yes"}}`, false},
		{"notification", `{"type":"user","origin":{"kind":"task-notification"},"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"peer", `{"type":"user","origin":{"kind":"peer"},"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"peer claiming speech", `{"type":"user","origin":{"kind":"peer"},"spokenOnCall":{},"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"no origin", `{"type":"user","timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"meta", `{"type":"user","isMeta":true,"spokenOnCall":{},"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"sidechain", `{"type":"user","isSidechain":true,"spokenOnCall":{},"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"null speech mark", `{"type":"user","spokenOnCall":null,"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"false speech mark", `{"type":"user","spokenOnCall":false,"timestamp":"` + after + `","message":{"role":"user","content":"yes"}}`, false},
		{"tool result quoting speech", `{"type":"user","timestamp":"` + after + `","message":{"role":"user","content":[{"type":"tool_result","content":"{\"spokenOnCall\":{},\"origin\":{\"kind\":\"human\"}}"}]}}`, false},
		{"tool result with an origin", `{"type":"user","origin":{"kind":"human"},"timestamp":"` + after + `","message":{"role":"user","content":[{"type":"tool_result","content":"yes"},{"type":"text","text":"yes"}]}}`, false},
		{"assistant", `{"type":"assistant","spokenOnCall":{},"timestamp":"` + after + `","message":{"role":"assistant","content":"yes"}}`, false},
		{"no words", `{"type":"user","spokenOnCall":{},"timestamp":"` + after + `","message":{"role":"user","content":" "}}`, false},
		{"no time", `{"type":"user","spokenOnCall":{},"message":{"role":"user","content":"yes"}}`, false},
		{"bad time", `{"type":"user","spokenOnCall":{},"timestamp":"soon","message":{"role":"user","content":"yes"}}`, false},
		{"cut line", yesSpeech(4*s, 5*s)[:60], false},
	} {
		got, err := voiceSpokeAfter(yesFile(t, `{"type":"summary"}`, c.line, `{"type":"system"}`), yesAt)
		if err != nil || got != c.want {
			t.Errorf("%s: %v, %v, want %v", c.name, got, err, c.want)
		}
	}
}

func TestVoiceSpokeAfterUnreadable(t *testing.T) {
	if ok, err := voiceSpokeAfter(filepath.Join(t.TempDir(), "none.jsonl"), yesAt); ok || err == nil {
		t.Errorf("missing file: %v, %v, want an error", ok, err)
	}
	if ok, err := voiceSpokeAfter(t.TempDir(), yesAt); ok || err == nil {
		t.Errorf("a directory: %v, %v, want an error", ok, err)
	}
}

// Only the tail is read, and the line it starts inside is dropped even when
// what is left of it parses.
func TestVoiceSpokeAfterTail(t *testing.T) {
	yes := yesSpeech(time.Second, time.Second)
	pad := strings.Repeat("x", voiceYesTail)
	if ok, err := voiceSpokeAfter(yesFile(t, yes, pad), yesAt); ok || err != nil {
		t.Errorf("speech beyond the tail: %v, %v", ok, err)
	}
	if ok, err := voiceSpokeAfter(yesFile(t, pad, yes), yesAt); !ok || err != nil {
		t.Errorf("speech in the tail: %v, %v", ok, err)
	}
	// The tail begins exactly at yes, which is the end of a longer line.
	rest := strings.Repeat("y", voiceYesTail-len(yes)-2)
	if ok, err := voiceSpokeAfter(yesFile(t, "junk"+yes, rest), yesAt); ok || err != nil {
		t.Errorf("a cut line: %v, %v", ok, err)
	}
}
