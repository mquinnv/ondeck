package main

import (
	"testing"
	"time"
)

// limitRecord is the synthetic assistant record Claude Code writes when the
// account is out of usage, trimmed to the fields that matter.
const limitRecord = `{"type":"assistant","timestamp":"2026-11-20T17:49:49.385Z","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"You've hit your 5-hour limit · resets 1:10pm (America/New_York)"}]},"error":"rate_limit","isApiErrorMessage":true,"apiError":"usage_limit_reached","apiErrorParams":{"rate_limit_info":{"status":"rejected","resetsAt":1795198200,"rateLimitType":"five_hour"}}}`

func TestParseUsageLimitRecord(t *testing.T) {
	ev, ok := parseEvent(limitRecord)
	if !ok || !ev.UsageLimited {
		t.Fatalf("parseEvent = %+v, %v; want UsageLimited", ev, ok)
	}
	if want := time.Unix(1795198200, 0); !ev.LimitResets.Equal(want) {
		t.Errorf("LimitResets = %v, want %v", ev.LimitResets, want)
	}
}

func TestClassifyUsageLimited(t *testing.T) {
	ev, _ := parseEvent(limitRecord)
	at := parseTimestamp(ev.Timestamp)
	resets := ev.LimitResets
	before := classifyState([]Event{ev}, 0, time.Time{}, 0, resets.Add(-time.Minute))
	if before.Kind != StateLimited || !before.Since.Equal(at) {
		t.Errorf("before reset = %+v, want Limited since %v", before, at)
	}
	if v := statePublishValue(before); isWaiting(v) {
		t.Errorf("isWaiting(%q) = true: the conductor would escort the human into a usage-limited session", v)
	}
	if k, ok := publishedStateKind(statePublishValue(before)); !ok || k != StateLimited {
		t.Errorf("publishedStateKind round trip = %v, %v", k, ok)
	}
	after := classifyState([]Event{ev}, 0, time.Time{}, 0, resets.Add(time.Minute))
	if after.Kind != StateIdle {
		t.Errorf("after reset = %+v, want Idle so the conductor collects it", after)
	}
	bg := classifyState([]Event{ev}, 1, at, 0, resets.Add(-time.Minute))
	if bg.Kind != StateBackground {
		t.Errorf("with background work = %v, want Background", bg.Kind)
	}
	// A record with no resetsAt lapses after limitFallback.
	ev.LimitResets = time.Time{}
	if s := classifyState([]Event{ev}, 0, time.Time{}, 0, at.Add(limitFallback+time.Second)); s.Kind != StateIdle {
		t.Errorf("no resetsAt, past the fallback = %v, want Idle", s.Kind)
	}
}

func TestWaitingQueueSkipsLimited(t *testing.T) {
	now := time.Now()
	s := swSnapshot{Sessions: []swSession{
		{Name: "wedged", State: "Limited", Since: now.Add(-time.Hour)},
		{Name: "idle", State: "Idle", Since: now},
	}}
	q := s.waitingQueue(nil, now)
	if len(q) != 1 || q[0].Name != "idle" {
		t.Errorf("waitingQueue = %+v, want only idle", q)
	}
}
