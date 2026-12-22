package main

import (
	"errors"
	"testing"
	"time"
)

func TestTypedLobbyClient(t *testing.T) {
	const old, now = "/dev/ttys000", "/dev/ttys042"
	for _, tc := range []struct{ name, out, current, want string }{
		{"driven client is elsewhere", old + "\t100\tapi\n" + now + "\t90\tswitchboard\n", old, now},
		{"both on the lobby: the last typed in", old + "\t100\tswitchboard\n" + now + "\t200\tswitchboard\n", old, now},
		{"typed in more recently but elsewhere", old + "\t300\tapi\n" + now + "\t200\tswitchboard\n", old, now},
		{"same second keeps the driven one", old + "\t200\tswitchboard\n" + now + "\t200\tswitchboard\n", now, now},
		{"same second, neither driven", now + "\t200\tswitchboard\n" + old + "\t200\tswitchboard\n", "", old},
		{"nobody on the lobby", old + "\t100\tapi\n", old, ""},
		{"malformed lines", "junk\n\t5\tswitchboard\nx\tnope\tswitchboard\n", old, ""},
	} {
		if got := typedLobbyClient(tc.out, "switchboard", tc.current); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A window closed without its tmux client going away leaves the conductor
// driving a client nobody can see. A pick moves the one it was typed in.
func TestPickClaimsTypedClient(t *testing.T) {
	const old, typed = "/dev/ttys000", "/dev/ttys042"
	model := func() swModel {
		m := palTestModel("api", "remix")
		m.snap.Lobby = "switchboard"
		m.snap.Clients = map[string]string{old: "api", typed: "switchboard"}
		m.cond.client, m.cond.phase, m.cond.escortee = old, swEscorting, "api"
		m.arrivedFrom = "remix"
		m.lobbyClientsFn = func() (string, error) {
			return old + "\t100\tapi\n" + typed + "\t200\tswitchboard\n", nil
		}
		return m
	}
	check := func(name string, m swModel) {
		t.Helper()
		if m.cond.client != typed || m.cond.phase != swParked || m.cond.escortee != "" {
			t.Errorf("%s: client=%q phase=%v escortee=%q, want %q parked", name, m.cond.client, m.cond.phase, m.cond.escortee, typed)
		}
		if len(m.cond.snoozed) != 0 {
			t.Errorf("%s: the old client's escort is not a walk-away: %v", name, m.cond.snoozed)
		}
	}

	m, cmd := model().palRun(switcherItem{sess: swSession{Name: "remix"}})
	check("session row", m)
	if cmd == nil {
		t.Error("session row: no switch")
	}

	m, _ = model().palRun(switcherItem{isAction: true, act: switcherAction{kind: swActNext}})
	check("next", m)
	if m.nextReq != typed {
		t.Errorf("next asked for %q, want %q", m.nextReq, typed)
	}

	// The origin recorded was the old client's, so back is tmux's own last.
	got := palBackRec(t)
	m, _ = model().backToOrigin()
	check("back", m)
	if *got != "-l" {
		t.Errorf("back went to %q, want the typed client's last session", *got)
	}

	// Any other action leaves the conductor alone.
	m, _ = model().palRun(switcherItem{isAction: true, act: switcherAction{kind: swActConduct}})
	if m.cond.client != old {
		t.Errorf("conduct claimed %q", m.cond.client)
	}
}

func TestNewSessionClaimsTypedClient(t *testing.T) {
	m := swPickModel(t, ClaudeConfig{})
	m.snap.Lobby, m.cond.client = "switchboard", "/dev/ttys000"
	m.lobbyClientsFn = func() (string, error) { return "/dev/ttys042\t200\tswitchboard\n", nil }
	m.openNewPicker(false, time.Now())
	m, _ = m.newPickKey(palEnter)
	if !m.createBusy || m.cond.client != "/dev/ttys042" {
		t.Errorf("busy=%v client=%q", m.createBusy, m.cond.client)
	}
}

func TestClaimKeepsClientWhenUnsure(t *testing.T) {
	for name, fn := range map[string]func() (string, error){
		"tmux failed":     func() (string, error) { return "", errors.New("no server") },
		"same client":     func() (string, error) { return "/dev/ttys001\t5\tswitchboard\n", nil },
		"none on lobby":   func() (string, error) { return "/dev/ttys009\t5\tapi\n", nil },
		"no lookup (nil)": nil,
	} {
		m := palTestModel("api")
		m.snap.Lobby = "switchboard"
		m.cond.client, m.cond.phase, m.cond.escortee, m.arrivedFrom = "/dev/ttys001", swEscorting, "api", "api"
		m.lobbyClientsFn = fn
		m.claimClient()
		if m.cond.client != "/dev/ttys001" || m.cond.phase != swEscorting || m.cond.escortee != "api" || m.arrivedFrom != "api" {
			t.Errorf("%s: conductor changed: %+v", name, m.cond)
		}
	}
}
