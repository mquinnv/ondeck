package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestRemoteVoiceAsksTheLobby(t *testing.T) {
	r, ft, h := newTestRemote(t, testFleet(idleSession()), nil)
	post := func(token string) (int, string, string) {
		rec := remoteDo(t, h, "POST", "/api/remote/voice", token, struct{}{})
		code := ""
		if rec.Code != http.StatusOK {
			code = remoteCode(t, rec)
		}
		return rec.Code, code, rec.Body.String()
	}
	if status, code, _ := post(testRemoteToken); status != http.StatusServiceUnavailable || code != "nolobby" {
		t.Errorf("no lobby: %d %s", status, code)
	}
	calls := 0
	var fail error
	r.setVoiceFn(func() error { calls++; return fail })
	if status, _, _ := post("wrong"); status != http.StatusUnauthorized || calls != 0 {
		t.Errorf("wrong token: %d, %d starts", status, calls)
	}
	if status, _, body := post(testRemoteToken); status != http.StatusOK || calls != 1 || !strings.Contains(body, `"name":"voice"`) {
		t.Errorf("got %d %s, %d starts", status, body, calls)
	}
	for code, want := range map[string]int{"busy": http.StatusConflict, "launch": http.StatusBadGateway, "timeout": http.StatusGatewayTimeout} {
		fail = &remoteLobbyError{code: code, msg: "the reason"}
		if status, got, body := post(testRemoteToken); status != want || got != code || !strings.Contains(body, "the reason") {
			t.Errorf("%s: got %d %s", code, status, body)
		}
	}
	if got := ft.log(); len(got) != 0 {
		t.Errorf("the page's request ran tmux itself: %q", got)
	}
}

func TestRemoteVoiceVia(t *testing.T) {
	if err := remoteVoiceVia(func(tea.Msg) {}, 10*time.Millisecond)(); lobbyCode(err) != "timeout" {
		t.Errorf("err = %v, want a timeout", err)
	}
	if err := remoteVoiceVia(func(m tea.Msg) { m.(remoteVoiceMsg).done <- nil }, time.Second)(); err != nil {
		t.Errorf("err = %v", err)
	}
}

// The page's start is the lobby's own, one at a time with it, but moves no
// terminal.
func TestLobbyRemoteVoice(t *testing.T) {
	calls := fakeVoiceStart(t, nil)
	m := palTestModel("api")
	m.cond.client = "/dev/ttys001"
	m.snap.Lobby = "lobby"
	m.lobbyClientsFn = func() (string, error) { t.Error("the client was claimed"); return "", nil }

	done, second := make(chan error, 1), make(chan error, 1)
	next, cmd := m.Update(remoteVoiceMsg{done: done})
	m = next.(swModel)
	if cmd == nil || !m.createBusy || !strings.Contains(swStatusText(m), "starting the voice conductor") {
		t.Fatalf("cmd %v busy %v status %q", cmd != nil, m.createBusy, swStatusText(m))
	}
	_, again := m.Update(remoteVoiceMsg{done: second})
	if err := lobbyDone(t, second); lobbyCode(err) != "busy" || err.Error() != swLaunchInFlight || again != nil {
		t.Errorf("second: err %v cmd %v", err, again != nil)
	}
	if _, own := palPress(palType(m, "voice"), palEnter); own != nil {
		t.Error("the lobby's own row started a second one")
	}
	if len(done) != 0 {
		t.Error("answered before the start returned")
	}
	next, arrive := m.Update(cmd())
	m = next.(swModel)
	if err := lobbyDone(t, done); err != nil || *calls != 1 || m.createBusy || m.voiceBusy || arrive != nil {
		t.Errorf("err %v calls %d busy %v %v arrive %v", err, *calls, m.createBusy, m.voiceBusy, arrive != nil)
	}

	// The reason goes to the page and stays on the lobby's status line.
	fakeVoiceStart(t, errors.New("no such account"))
	next, cmd = m.Update(remoteVoiceMsg{done: done})
	next, arrive = next.(swModel).Update(cmd())
	m = next.(swModel)
	const want = "voice conductor: no such account"
	if err := lobbyDone(t, done); lobbyCode(err) != "launch" || err.Error() != want || swStatusText(m) != want || arrive != nil || m.createBusy {
		t.Errorf("err %v status %q arrive %v busy %v", err, swStatusText(m), arrive != nil, m.createBusy)
	}
}
