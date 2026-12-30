package main

import (
	"strings"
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
		{Name: "wedged", State: "Limited:1795198200", Since: now.Add(-time.Hour)},
		{Name: "idle", State: "Idle", Since: now},
	}}
	q := s.waitingQueue(nil, now)
	if len(q) != 1 || q[0].Name != "idle" {
		t.Errorf("waitingQueue = %+v, want only idle", q)
	}
}

func TestLobbyBadgesLimited(t *testing.T) {
	resets := time.Now().Add(2 * time.Hour)
	v := statePublishValue(State{Kind: StateLimited, Until: resets})
	if got, ok := publishedLimit(v); !ok || got.Unix() != resets.Unix() {
		t.Fatalf("publishedLimit(%q) = %v, %v", v, got, ok)
	}
	sess := swSession{Name: "wedged", State: v}
	if g := swGroupOf(sess); g != swGroupDeferred {
		t.Errorf("swGroupOf = %v, want the deferred group", g)
	}
	if label, _ := swDeferBadgeLabel(sess); label != "LIMIT" {
		t.Errorf("badge = %q, want LIMIT", label)
	}
	if b := swBlocker(sess); !waitsByItself(b) || !strings.HasSuffix(b, "· usage limit") {
		t.Errorf("swBlocker = %q, want a timed until … · usage limit", b)
	}
	// A deferred session keeps its own badge and blocker.
	sess.Deferred, sess.DeferReason = true, "waiting on Ana"
	if label, _ := swDeferBadgeLabel(sess); label != "DEFER" {
		t.Errorf("deferred badge = %q, want DEFER", label)
	}
	if b := swBlocker(sess); b != "waiting on Ana" {
		t.Errorf("deferred blocker = %q", b)
	}
	if badges := swBadges(swSession{State: v}); len(badges) != 1 || badges[0].T != "LIMIT" {
		t.Errorf("web badges = %+v, want LIMIT", badges)
	}
}

// The notice a transfer carries along was about the account it left.
func TestTransferredLimitIsIdle(t *testing.T) {
	ev, ok := parseEvent(limitLifted())
	if !ok || ev.UsageLimited {
		t.Fatalf("parseEvent = %+v, %v; want not UsageLimited", ev, ok)
	}
	resets := time.Unix(1795198200, 0)
	if s := classifyState([]Event{ev}, 0, time.Time{}, 0, resets.Add(-time.Minute)); s.Kind != StateIdle {
		t.Errorf("state = %+v, want Idle", s)
	}
}

func TestTransferredThenLimitedAgain(t *testing.T) {
	old, _ := parseEvent(limitLifted())
	fresh, ok := parseEvent(strings.Replace(limitRecord, "2026-11-20T17:49:49", "2026-11-20T18:05:00", 1))
	if !ok {
		t.Fatal("fresh record did not parse")
	}
	if old.UsageLimited {
		t.Error("the carried notice still reads as a limit")
	}
	s := classifyState([]Event{old, fresh}, 0, time.Time{}, 0, fresh.LimitResets.Add(-time.Minute))
	if s.Kind != StateLimited || !s.Since.Equal(parseTimestamp(fresh.Timestamp)) {
		t.Errorf("state = %+v, want Limited since the new notice", s)
	}
}

// Restarting a limited session leaves a notice about its background work, which
// does not lift the limit.
func TestUsageLimitOutlastsARestartNotice(t *testing.T) {
	ev, _ := parseEvent(limitRecord)
	notice := Event{Type: "user", UserText: restartNotice, Timestamp: parseTimestamp(ev.Timestamp).Add(time.Minute).Format(time.RFC3339)}
	for name, c := range map[string]struct {
		events []Event
		after  time.Duration // the reset
		want   StateKind
	}{
		"before the reset": {[]Event{ev, notice}, -time.Minute, StateLimited},
		"restarted twice":  {[]Event{ev, notice, notice}, -time.Minute, StateLimited},
		"after the reset":  {[]Event{ev, notice}, time.Minute, StateIdle},
		"answered since":   {[]Event{ev, {Type: "assistant", UserText: "Done."}, notice}, -time.Minute, StateIdle},
	} {
		if got := classifyState(c.events, 0, time.Time{}, 0, ev.LimitResets.Add(c.after)); got.Kind != c.want {
			t.Errorf("%s: %+v, want %v", name, got, c.want)
		}
	}
}
