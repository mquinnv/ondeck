package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const voiceRow = "Start voice conductor"

func fakeVoiceStart(t *testing.T, err error) *int {
	t.Helper()
	calls, was := 0, swVoiceStart
	swVoiceStart = func() error { calls++; return err }
	t.Cleanup(func() { swVoiceStart = was })
	return &calls
}

func TestPaletteVoiceFound(t *testing.T) {
	for _, q := range []string{"voice", "conductor", "call"} {
		if got := palSelected(palType(palTestModel("api"), q)); got != voiceRow {
			t.Errorf("%q selects %q", q, got)
		}
	}
	// Conducting keeps its own word.
	if got := palSelected(palType(palTestModel("api"), "conduct")); got == voiceRow {
		t.Error("conduct must find the conducting toggle")
	}
}

func TestPaletteVoiceHiddenWhileRunning(t *testing.T) {
	m := palTestModel("api", "voice")
	m.snap.Sessions[1].VoiceConductor = true
	m = palType(m, "voice")
	if slices.Contains(palTitles(m), voiceRow) || palSelected(m) != "voice" {
		t.Errorf("selected %q of %v", palSelected(m), palTitles(m))
	}
	// A session that only has the name leaves the row, whose run says why not.
	if m := palType(palTestModel("voice"), "voice"); !slices.Contains(palTitles(m), voiceRow) {
		t.Errorf("rows %v", palTitles(m))
	}
}

func TestPaletteVoiceStarts(t *testing.T) {
	calls := fakeVoiceStart(t, nil)
	m := palTestModel("api")
	m.cond.client = "/dev/ttys001"
	m, cmd := palPress(palType(m, "voice"), palEnter)
	if cmd == nil || !m.createBusy || !strings.Contains(swStatusText(m), "starting the voice conductor") {
		t.Fatalf("cmd %v busy %v status %q", cmd != nil, m.createBusy, swStatusText(m))
	}
	// A second Enter while it starts launches nothing.
	again, second := palPress(palType(m, "voice"), palEnter)
	if second != nil || again.pal.err != swLaunchInFlight {
		t.Errorf("second run: cmd %v err %q", second != nil, again.pal.err)
	}
	next, arrive := m.Update(cmd())
	m = next.(swModel)
	if *calls != 1 || m.createBusy || m.voiceBusy || arrive == nil {
		t.Errorf("calls %d busy %v %v arrive %v", *calls, m.createBusy, m.voiceBusy, arrive != nil)
	}
}

func TestPaletteVoiceFailureShown(t *testing.T) {
	fakeVoiceStart(t, errors.New("settings.json lacks: deny Bash(nc:*)"))
	m, cmd := palPress(palType(palTestModel("api"), "voice"), palEnter)
	next, arrive := m.Update(cmd())
	m = next.(swModel)
	if want := "voice conductor: settings.json lacks: deny Bash(nc:*)"; swStatusText(m) != want || arrive != nil || m.createBusy {
		t.Errorf("status %q, want %q; arrive %v busy %v", swStatusText(m), want, arrive != nil, m.createBusy)
	}
}

func TestVoiceRunCtx(t *testing.T) {
	ctx := context.Background()
	if err := voiceRunCtx(ctx, "sh", "-c", "exit 0"); err != nil {
		t.Error(err)
	}
	if err := voiceRunCtx(ctx, "sh", "-c", "echo why >&2; exit 3"); err == nil || err.Error() != "why" {
		t.Errorf("err = %v", err)
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if err := voiceRunCtx(short, "sleep", "5"); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v", err)
	}
}
