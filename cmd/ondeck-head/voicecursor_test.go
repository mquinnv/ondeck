package main

import (
	"strings"
	"testing"
	"time"
)

func TestVoiceCursorSkipsConductor(t *testing.T) {
	var c voiceCursor
	conductor := waiting("conductor", 100)
	conductor.VoiceConductor = true
	other := waiting("other", 200)
	got, pos, total, ok := c.pick([]swSession{conductor, other}, time.Now())
	if !ok || got.Name != "other" || pos != 1 || total != 1 {
		t.Fatalf("pick = %q %d/%d ok=%v, want other 1/1", got.Name, pos, total, ok)
	}
	if _, _, _, ok := c.pick([]swSession{conductor}, time.Now()); ok {
		t.Fatal("conductor alone was offered")
	}
}

func TestVoiceCursorSkipsDeskUntilEpisodeMoves(t *testing.T) {
	var c voiceCursor
	a, b := waiting("a", 100), waiting("b", 200)
	now := time.Now()
	if got, _, _, _ := c.pick([]swSession{a, b}, now); got.Name != "a" {
		t.Fatalf("first pick %q, want a", got.Name)
	}
	c.markDesk(remoteDetail{Session: "a", Note: "n", Episode: "e"}, a.Since)
	if got := c.deskWaiting([]swSession{a, b}); len(got) != 1 || got[0] != (voiceDeskWaiting{Session: "a", Note: "n", Episode: "e"}) {
		t.Fatalf("deskWaiting = %+v", got)
	}
	if got, _, _, _ := c.pick([]swSession{a, b}, now); got.Name != "b" {
		t.Fatalf("after markDesk pick %q, want b", got.Name)
	}
	a2 := waiting("a", 300)
	if got := c.deskWaiting([]swSession{a2, b}); len(got) != 0 {
		t.Fatalf("deskWaiting after Since moved = %+v", got)
	}
	c.prune(swSnapshot{Sessions: []swSession{a2, b}}, now)
	if len(c.desk) != 0 {
		t.Fatalf("desk = %v, want pruned after Since moved", c.desk)
	}
	c.pinned = ""
	if got, _, _, _ := c.pick([]swSession{a2, b}, now); got.Name != "b" {
		// b is older than a2 (200 < 300), so the queue head is b.
		t.Fatalf("pick %q, want b (older)", got.Name)
	}
	c.pinned = ""
	if got, _, total, _ := c.pick([]swSession{a2}, now); got.Name != "a" || total != 1 {
		t.Fatalf("new episode of a not offered: %q total %d", got.Name, total)
	}
}

// A desk entry goes once its session stops waiting, even on the same Since.
func TestVoiceCursorPrunesDeskNotWaiting(t *testing.T) {
	var c voiceCursor
	a := waiting("a", 100)
	c.markDesk(remoteDetail{Session: "a"}, a.Since)
	busy := a
	busy.State = "Working"
	if got := c.deskWaiting([]swSession{busy}); len(got) != 0 {
		t.Fatalf("deskWaiting for a busy session = %+v", got)
	}
	c.prune(swSnapshot{Sessions: []swSession{busy}}, time.Now())
	if len(c.desk) != 0 {
		t.Fatalf("desk = %v, want pruned", c.desk)
	}
}

func TestVoiceCursorIndependentOfGlasses(t *testing.T) {
	h := newRemoteHubWith(nil, RemoteConfig{}, fixedRemoteSecret("t"), nil)
	a, b := waiting("a", 100), waiting("b", 200)
	ss := []swSession{a, b}
	now := time.Now()
	h.cursor.pick(ss, now)
	h.voice.pick(ss, now)
	h.cursor.skip("a", a.Since, now)
	if got, _, _, _ := h.voice.pick(ss, now); got.Name != "a" {
		t.Fatalf("glasses skip moved voice to %q", got.Name)
	}
	if got, _, _, _ := h.cursor.pick(ss, now); got.Name != "b" {
		t.Fatalf("glasses pick %q, want b", got.Name)
	}
	h.voice.skip("a", a.Since, now)
	h.cursor.skips = nil
	h.cursor.pinned = ""
	if got, _, _, _ := h.cursor.pick(ss, now); got.Name != "a" {
		t.Fatalf("voice skip moved glasses to %q", got.Name)
	}
}

func TestBuildSwSnapshotParsesVoiceConductor(t *testing.T) {
	base := []string{"s", "Idle", "100", "10", "sum", "prm", "m", "", "", "", "", "", "d", "", "777", "", "", "", "work", "/p/x", "", ""}
	with := strings.Join(append(append([]string{}, base...), "1", ""), "\t")
	old := append([]string{}, base...)
	old[0] = "t"
	paneOut := "s\t%1\tondeck-head\ttopic\nt\t%2\tondeck-head\ttopic"
	snap := buildSwSnapshot(with+"\n"+strings.Join(old, "\t"), paneOut, "", "")
	if len(snap.Sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(snap.Sessions))
	}
	for _, s := range snap.Sessions {
		if want := s.Name == "s"; s.VoiceConductor != want {
			t.Errorf("%s: VoiceConductor %v, want %v", s.Name, s.VoiceConductor, want)
		}
	}
}
