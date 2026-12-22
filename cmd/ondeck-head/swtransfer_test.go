package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// swTransferModel is a two-account lobby with a Claude session "api" on
// account "home" selected, and a Codex session "cx".
func swTransferModel(t *testing.T) swModel {
	t.Helper()
	m := swPickModel(t, swPickAccounts())
	m.snap.Sessions = []swSession{
		{Name: "api", Account: "home", ClaudePane: "%1", Context: -1},
		{Name: "cx", ClaudePane: "%2", Codex: true, Context: -1},
	}
	m.sel = 0
	return m
}

// swEnter runs the palette row the typed letter selected: "t" then Enter is
// the transfer action on the selected session.
var swEnter = tea.KeyMsg{Type: tea.KeyEnter}

// swStubTransfer records each run as "name|account|codex|client".
func swStubTransfer(t *testing.T, line string, err error) *[]string {
	t.Helper()
	var calls []string
	orig := swTransferRun
	swTransferRun = func(name, account string, codex bool, client string) (string, error) {
		calls = append(calls, name+"|"+account+"|"+map[bool]string{true: "codex", false: ""}[codex]+"|"+client)
		return line, err
	}
	t.Cleanup(func() { swTransferRun = orig })
	return &calls
}

func TestSwTransferChoicesExcludeSource(t *testing.T) {
	cc := swPickAccounts()
	if got, want := swTransferChoices(cc, "home"), []string{"work", codexChoice}; !slices.Equal(got, want) {
		t.Errorf("source home: got %v, want %v", got, want)
	}
	if got, want := swTransferChoices(cc, "work"), []string{"home", codexChoice}; !slices.Equal(got, want) {
		t.Errorf("source work: got %v, want %v", got, want)
	}
	if got := swTransferChoices(ClaudeConfig{}, ClaudeConfig{}.SessionAccount("")); !slices.Equal(got, []string{codexChoice}) {
		t.Errorf("single account: got %v", got)
	}
}

func TestSwTransferKeyOpensPicker(t *testing.T) {
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	if m.transfer == nil || m.transfer.name != "api" || !slices.Equal(m.transfer.choices, []string{"work", codexChoice}) {
		t.Fatalf("picker = %+v", m.transfer)
	}
	if v := m.View(); !strings.Contains(v, "transfer api") || !strings.Contains(v, "work") {
		t.Errorf("view lacks the picker line:\n%s", v)
	}
}

func TestSwTransferEnterRunsSelected(t *testing.T) {
	calls := swStubTransfer(t, "transferred api → api-2 (work)", nil)
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.transfer != nil || !m.createBusy || cmd == nil {
		t.Fatalf("after enter: picker %+v busy %v cmd nil %v", m.transfer, m.createBusy, cmd == nil)
	}
	msg := cmd()
	if !slices.Equal(*calls, []string{"api|work||"}) {
		t.Fatalf("calls = %v", *calls)
	}
	next, _ := m.Update(msg)
	m = next.(swModel)
	if m.createBusy || !strings.Contains(m.View(), "transferred api → api-2 (work)") {
		t.Errorf("busy %v, view:\n%s", m.createBusy, m.View())
	}

	// j cycles to codex.
	*calls = nil
	m2 := swTransferModel(t)
	m2, _ = swPickPress(t, m2, swRunes("t"), swEnter, swRunes("j"))
	_, cmd = swPickPress(t, m2, tea.KeyMsg{Type: tea.KeyEnter})
	cmd()
	if !slices.Equal(*calls, []string{"api||codex|"}) {
		t.Fatalf("codex calls = %v", *calls)
	}
}

func TestSwTransferFailureShowsError(t *testing.T) {
	swStubTransfer(t, "", errors.New("transfer failed, source untouched: boom"))
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	next, _ := m.Update(cmd())
	m = next.(swModel)
	if !strings.Contains(m.View(), "transfer failed, source untouched: boom") {
		t.Errorf("view:\n%s", m.View())
	}
}

func TestSwTransferEscCancels(t *testing.T) {
	calls := swStubTransfer(t, "", nil)
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter)
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.transfer != nil || m.createBusy || cmd != nil || len(*calls) != 0 {
		t.Fatalf("picker %+v busy %v calls %v", m.transfer, m.createBusy, *calls)
	}
}

func TestSwTransferCodexSessionRefused(t *testing.T) {
	m := swTransferModel(t)
	m.sel = 1
	m = palType(m, "t")
	for _, it := range m.palItems() {
		if it.isAction && it.act.kind == swActTransfer {
			t.Fatalf("transfer offered on a Codex session: %q", it.act.label)
		}
	}
	// The picker itself still refuses, should anything else open it.
	m.pal = swPalette{}
	m.openTransferPicker()
	if m.transfer != nil {
		t.Fatal("picker opened on a Codex session")
	}
	if !strings.Contains(m.View(), "Codex sessions can't be transferred yet") {
		t.Errorf("view:\n%s", m.View())
	}
}

// The → panel lists Transfer for a Claude session, and running it opens the
// picker on that session; the conductor and the auto-restart wait while the
// picker is open.
func TestSwTransferPaletteRowOpensPicker(t *testing.T) {
	m := swTransferModel(t)
	palSelectRow(&m, "api")
	m, _ = palPress(m, palRight)
	if m.pal.panel != "api" {
		t.Fatalf("panel = %q", m.pal.panel)
	}
	if !slices.Contains(palTitles(m), "Transfer to another account…") {
		t.Fatalf("panel lacks Transfer: %v", palTitles(m))
	}
	m = palType(m, "transfer")
	if got := palSelected(m); got != "Transfer to another account…" {
		t.Fatalf("selected %q", got)
	}
	now := time.Now()
	old := swBinChanged
	swBinChanged = func(binStamp, time.Time) bool { return true }
	t.Cleanup(func() { swBinChanged = old })
	m.launchBinOK = true
	m, _ = palPress(m, palEnter)
	if m.transfer == nil || m.transfer.name != "api" {
		t.Fatalf("picker = %+v", m.transfer)
	}
	if m.pal.active() {
		t.Error("palette still active under the picker")
	}
	if m.snap.Sessions[m.sel].Name != "api" {
		t.Errorf("cursor on %q, want api", m.snap.Sessions[m.sel].Name)
	}
	if m.conductorFree(now) {
		t.Error("picker open: conductor free")
	}
	if m.shouldAutoRestart(now) {
		t.Error("picker open: auto-restart allowed")
	}
	m, _ = palPress(m, palEsc)
	if m.transfer != nil {
		t.Fatal("esc left the picker open")
	}
	if !m.conductorFree(now) || !m.shouldAutoRestart(now) {
		t.Error("picker closed: conductor or auto-restart still held")
	}
}

func TestSwHelpMentionsTransfer(t *testing.T) {
	if !slices.ContainsFunc(switchboardShortcuts, func(e string) bool { return strings.HasPrefix(e, "t Transfer") }) {
		t.Errorf("switchboardShortcuts lacks the t key: %v", switchboardShortcuts)
	}
}

func TestSwTransferResult(t *testing.T) {
	exit1 := errors.New("exit status 1")
	cases := []struct {
		name, stdout, stderr string
		runErr               error
		line, err            string
	}{
		{"success", "transferred api → api (work)\n", "", nil, "transferred api → api (work)", ""},
		{"failure", "", "ondeck transfer: transfer failed, source restored: boom\n", exit1, "", "ondeck transfer: transfer failed, source restored: boom"},
		{"partial", "transferred api → api-codex (codex)\n",
			"ondeck transfer: the takeover prompt was not sent (x): paste it yourself:\n\nYou are taking over an agent session...\n", exit1,
			"transferred api → api-codex (codex)", "the takeover prompt was not sent (x): paste it yourself:"},
		{"no output", "", "", exit1, "", "exit status 1"},
	}
	for _, c := range cases {
		line, err := swTransferResult(c.stdout, c.stderr, c.runErr)
		gotErr := ""
		if err != nil {
			gotErr = err.Error()
		}
		if line != c.line || gotErr != c.err {
			t.Errorf("%s: got %q, %q; want %q, %q", c.name, line, gotErr, c.line, c.err)
		}
	}
}

func TestSwTransferPartialSuccessShowsLiveTarget(t *testing.T) {
	swStubTransfer(t, "transferred api → api-codex (codex)", errors.New("the takeover prompt was not sent (x): paste it yourself:"))
	m := swTransferModel(t)
	m, _ = swPickPress(t, m, swRunes("t"), swEnter, swRunes("j"))
	m, cmd := swPickPress(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	next, _ := m.Update(cmd())
	m = next.(swModel)
	if want := "api → api-codex live; the takeover prompt was not sent (x): paste it yourself:"; !strings.Contains(m.View(), want) {
		t.Errorf("want %q in view:\n%s", want, m.View())
	}
}

const swTransferClient = "/dev/ttys001"

// swMoving is a running transfer of src that clients wait for.
func swMoving(src, target string, clients ...string) inFlightTransfer {
	return inFlightTransfer{Source: src, Target: target, Clients: clients}
}

// swTransferPoll feeds m one poll. The returned cmds switch clients on
// whatever tmux the suite runs under; they are not run, and the conductor's
// decision is read off its phase and escortee.
func swTransferPoll(t *testing.T, m swModel, snap swSnapshot, transfers ...inFlightTransfer) swModel {
	t.Helper()
	next, _ := m.Update(swSnapshotMsg{at: time.Now(), snap: snap, transfers: transfers})
	return next.(swModel)
}

// swTransferDispatch polls until the conductor moves the client, twice at
// most: the first look after a hold only sees where the client is.
func swTransferDispatch(t *testing.T, m swModel, snap swSnapshot) swModel {
	t.Helper()
	for i := 0; i < 2 && m.cond.phase != swEscorting; i++ {
		m = swTransferPoll(t, m, snap)
	}
	return m
}

// The session under the user is moving and another one waits: the conductor
// would take the parked client there, away from the session it is owed.
func TestSwTransferHoldsConductor(t *testing.T) {
	m := swTestModel()
	snap := snapAt("switchboard", waiting("other", 100))
	for range 3 {
		m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
		if m.cond.phase == swEscorting || m.cond.escortee != "" {
			t.Fatalf("held client dispatched: phase %v escortee %q", m.cond.phase, m.cond.escortee)
		}
	}
}

// The client is still in the lobby when the record goes, as after a failed
// transfer: whatever the conductor was doing before, it dispatches again.
func TestSwTransferHoldEndsWithRecord(t *testing.T) {
	snap := snapAt("switchboard", waiting("other", 100))
	for name, c := range swTransferBefore() {
		m := swTestModel()
		m.cond = c
		m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
		m = swTransferDispatch(t, m, snap)
		if m.cond.phase != swEscorting || m.cond.escortee != "other" {
			t.Errorf("%s: no dispatch within two polls: phase %v escortee %q", name, m.cond.phase, m.cond.escortee)
		}
	}
}

func TestSwTransferHoldOnlyForItsClients(t *testing.T) {
	m := swTransferPoll(t, swTestModel(), snapAt("switchboard", waiting("other", 100)),
		swMoving("api", "work", "/dev/ttys777"))
	if m.cond.escortee != "other" {
		t.Fatalf("another client's transfer held this one: escortee %q", m.cond.escortee)
	}
}

// A conductor with no client, or whose client detached, adopts one on the
// lobby and dispatches it in the same step. That one may be waiting too.
func TestSwTransferHoldsClientAboutToBeAdopted(t *testing.T) {
	snap := snapAt("switchboard", waiting("other", 100))
	for _, had := range []string{"", "/dev/ttys777"} {
		m := swTestModel()
		m.cond.client = had
		if had != "" {
			m.cond.phase, m.cond.escortee = swEscorting, "api"
		}
		m = swTransferPoll(t, m, snap, swMoving("api", "work", swTransferClient))
		if m.cond.escortee != "" {
			t.Fatalf("had %q: held client dispatched to %q", had, m.cond.escortee)
		}
		// The lobby's own keys act on the conductor's client.
		if m.cond.client != swTransferClient {
			t.Errorf("had %q: client %q, want the one on the lobby", had, m.cond.client)
		}
		// Adopting it is not the user walking away from api.
		if len(m.cond.snoozed) != 0 {
			t.Errorf("had %q: snoozed %v", had, m.cond.snoozed)
		}
		if m = swTransferDispatch(t, m, snap); m.cond.escortee != "other" {
			t.Errorf("had %q: no dispatch after the hold: phase %v", had, m.cond.phase)
		}
	}
}

// "Next waiting session" is the user's own request, so the hold does not
// stop it.
func TestSwTransferNextStillWorks(t *testing.T) {
	m, snap := nextModel(time.Now())
	m = runNextRow(t, m)
	m = swTransferPoll(t, m, snap, swMoving("gone", "work", swTransferClient))
	if m.cond.phase != swEscorting || m.cond.escortee != "api" || m.nextReq != "" {
		t.Fatalf("phase %v escortee %q pending %q", m.cond.phase, m.cond.escortee, m.nextReq)
	}
}

// swTransferBefore is what the conductor may have been doing with the client
// of session api when its transfer began.
func swTransferBefore() map[string]conductor {
	at := func(set func(*conductor)) conductor {
		c := newConductor()
		c.client = swTransferClient
		set(&c)
		return c
	}
	return map[string]conductor{
		"parked":    at(func(c *conductor) {}),
		"escorting": at(func(c *conductor) { c.phase, c.escortee = swEscorting, "api" }),
		"paused":    at(func(c *conductor) { c.phase, c.pausedCur, c.pausedCurWaiting = swPaused, "api", true }),
		"paused, handed back": at(func(c *conductor) {
			c.phase, c.pausedCur, c.pausedHandedBack = swPaused, "api", true
		}),
	}
}

// swTransferLeftAlone fails unless the last poll left the client where it is.
func swTransferLeftAlone(t *testing.T, m swModel, when string) {
	t.Helper()
	if m.cond.phase == swEscorting && m.cond.escortee == "api" {
		return
	}
	if m.cond.phase != swPaused {
		t.Fatalf("%s: the user was moved: phase %v escortee %q", when, m.cond.phase, m.cond.escortee)
	}
}

// Landed on the new session, or back on a restored source, under the same
// name. A session moved mid-turn or with a prompt pending comes up busy, and
// that is not the user handing it back: they stay, although another session
// waits.
func TestSwTransferLandingBusyStays(t *testing.T) {
	other := waiting("other", 100)
	rec := swMoving("api", "work", swTransferClient)
	for name, c := range swTransferBefore() {
		for _, state := range []string{"Thinking", "Tool:Bash", "Background"} {
			t.Run(name+"/"+state, func(t *testing.T) {
				m := swTestModel()
				m.cond = c
				m = swTransferPoll(t, m, snapAt("switchboard", other), rec)
				landed := busy("api")
				landed.State = state
				for i := range 4 {
					m = swTransferPoll(t, m, snapAt("api", landed, other))
					swTransferLeftAlone(t, m, fmt.Sprintf("poll %d", i))
				}
			})
		}
	}
}

// Landed idle: the user stays until they hand the session back themselves,
// and is then taken on as usual.
func TestSwTransferLandingIdleThenHandBack(t *testing.T) {
	other := waiting("other", 100)
	rec := swMoving("api", "work", swTransferClient)
	for name, c := range swTransferBefore() {
		m := swTestModel()
		m.cond = c
		m = swTransferPoll(t, m, snapAt("switchboard", other), rec)
		for i := range 3 {
			m = swTransferPoll(t, m, snapAt("api", waiting("api", 200), other))
			swTransferLeftAlone(t, m, fmt.Sprintf("%s, poll %d", name, i))
		}
		if len(m.cond.snoozed) != 0 {
			t.Errorf("%s: the wait read as walking away: snoozed %v", name, m.cond.snoozed)
		}
		m = swTransferPoll(t, m, snapAt("api", busy("api"), other))
		if m.cond.phase != swEscorting || m.cond.escortee != "other" {
			t.Errorf("%s: handed back: phase %v escortee %q, want other", name, m.cond.phase, m.cond.escortee)
		}
	}
}

// Landed under a new name (Codex, already busy with the takeover prompt):
// the user stays there while it works and when it finishes, whatever the
// conductor was doing before, until they hand it back themselves.
func TestSwTransferLandingUnderNewNameStays(t *testing.T) {
	other := waiting("other", 100)
	rec := swMoving("api", "codex", swTransferClient)
	for name, c := range swTransferBefore() {
		m := swTestModel()
		m.cond = c
		m = swTransferPoll(t, m, snapAt("switchboard", other), rec)
		for i, s := range []swSession{busy("api-codex"), busy("api-codex"), busy("api-codex"),
			waiting("api-codex", 300), waiting("api-codex", 300)} {
			m = swTransferPoll(t, m, snapAt("api-codex", s, other))
			if m.cond.phase != swPaused || m.cond.escortee != "" {
				t.Fatalf("from %s, poll %d: phase %v escortee %q, want left alone", name, i, m.cond.phase, m.cond.escortee)
			}
		}
		m = swTransferPoll(t, m, snapAt("api-codex", busy("api-codex"), other))
		if m.cond.escortee != "other" {
			t.Errorf("from %s: handed back, escortee %q, want other", name, m.cond.escortee)
		}
	}
}

func TestSwTransferPassesFollow(t *testing.T) {
	if got, want := swTransferArgs("api", "work", false, swTransferClient),
		[]string{"transfer", "api", "-a", "work", "--follow", swTransferClient}; !slices.Equal(got, want) {
		t.Errorf("args %v, want %v", got, want)
	}
	if got, want := swTransferArgs("api", "", true, ""), []string{"transfer", "api", "--codex"}; !slices.Equal(got, want) {
		t.Errorf("args %v, want %v", got, want)
	}

	for _, c := range []struct{ at, client string }{
		{"switchboard", swTransferClient},
		{"cx", ""}, // elsewhere: it did not press t here, and is not taken along
	} {
		calls := swStubTransfer(t, "transferred api → api (work)", nil)
		m := swTransferModel(t)
		m.snap.Lobby = "switchboard"
		m.snap.Clients = map[string]string{swTransferClient: c.at}
		m, _ = swPickPress(t, m, swRunes("t"), swEnter)
		_, cmd := swPickPress(t, m, swEnter)
		cmd()
		if want := []string{"api|work||" + c.client}; !slices.Equal(*calls, want) {
			t.Errorf("client on %s: calls %v, want %v", c.at, *calls, want)
		}
	}
}

func TestSwTransferStatusNamesBoth(t *testing.T) {
	m := swTestModel()
	snap := snapAt("switchboard")
	x, y := swMoving("x", "b", swTransferClient), swMoving("y", "codex")
	m = swTransferPoll(t, m, snap, x)
	if v := m.View(); !strings.Contains(v, "transferring x → b…") {
		t.Errorf("view:\n%s", v)
	}
	m = swTransferPoll(t, m, snap, x, y)
	if v := m.View(); !strings.Contains(v, "transferring x → b… · transferring y → codex…") {
		t.Errorf("view:\n%s", v)
	}

	// The lobby's own: the names replace the generic text.
	own := m
	own.createBusy, own.transferBusy = true, true
	if v := own.View(); !strings.Contains(v, "transferring x → b…") || strings.Contains(v, "transferring session…") {
		t.Errorf("own transfer, view:\n%s", v)
	}
	// Its failure shows even while the last poll still lists the record.
	own = own.transferDone(swTransferMsg{name: "x", err: errors.New("transfer failed, source restored: boom")})
	if v := own.View(); !strings.Contains(v, "source restored: boom") || strings.Contains(v, "transferring") {
		t.Errorf("failed, view:\n%s", v)
	}

	picking := m
	picking.transfer = &swTransferPicker{name: "z", choices: []string{"b"}}
	if v := picking.View(); !strings.Contains(v, "transfer z →") || strings.Contains(v, "transferring") {
		t.Errorf("picker open, view:\n%s", v)
	}

	m = swTransferPoll(t, m, snap)
	if v := m.View(); strings.Contains(v, "transferring") {
		t.Errorf("finished, view:\n%s", v)
	}
}

// The poll reads the records before it asks tmux where the clients are, and
// a listing that fails still delivers them. The tmux here removes the
// records and fails.
func TestSwTransferPollReadsRecordsFirst(t *testing.T) {
	dir := transferInFlightDirFn()
	h, err := beginInFlight(dir, "poll-order", swMoving("api", "work", swTransferClient), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.end)
	bin := t.TempDir()
	script := "#!/bin/sh\n/bin/rm -f '" + h.path + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	msg := swPollCmd("%9", nil, "conducting")().(swSnapshotMsg)
	if _, err := os.Stat(h.path); !os.IsNotExist(err) {
		t.Fatalf("the stub tmux did not run: %v", err)
	}
	if msg.err == nil || len(msg.transfers) != 1 || msg.transfers[0].Source != "api" {
		t.Fatalf("err %v transfers %+v", msg.err, msg.transfers)
	}
	next, _ := swTestModel().Update(msg)
	if got := next.(swModel).transfers; len(got) != 1 {
		t.Errorf("model dropped them on the listing error: %+v", got)
	}
}

// The other direction: a transfer adds the clients it is about to move after
// the poll first read its record, and moves them before the listing. The tmux
// here rewrites the record.
func TestSwTransferPollSeesClientAddedMidPoll(t *testing.T) {
	dir := transferInFlightDirFn()
	h, err := beginInFlight(dir, "poll-added", swMoving("api", "work", "/dev/early"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.end)
	later := h.rec
	later.Clients = []string{swTransferClient}
	data, err := json.Marshal(later)
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	next := filepath.Join(bin, "next")
	if err := os.WriteFile(next, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n/bin/cp '" + next + "' '" + h.path + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	msg := swPollCmd("%9", nil, "conducting")().(swSnapshotMsg)
	if msg.err == nil || len(msg.transfers) != 1 {
		t.Fatalf("err %v transfers %+v, want the one record", msg.err, msg.transfers)
	}
	if got, want := msg.transfers[0].Clients, []string{"/dev/early", swTransferClient}; !slices.Equal(got, want) {
		t.Errorf("clients %v, want both reads' %v", got, want)
	}
}

func TestMergeInFlight(t *testing.T) {
	before := []inFlightTransfer{swMoving("a", "work", "c1", "c2"), swMoving("gone", "work", "c3")}
	after := []inFlightTransfer{swMoving("a", "work", "c2", "c4"), swMoving("new", "codex", "c5")}
	got := mergeInFlight(before, after)
	want := []inFlightTransfer{swMoving("a", "work", "c1", "c2", "c4"), swMoving("gone", "work", "c3"), swMoving("new", "codex", "c5")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if len(before[0].Clients) != 2 {
		t.Errorf("merge changed its input: %+v", before[0])
	}
}

// The child gets a terminal session of its own, so the lobby's pane closing
// does not hang it up, and the timeout can still kill it. Built, never run.
func TestSwTransferChildOutlivesTheLobby(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := swTransferChild(ctx, "/x/ondeck-head", []string{"transfer", "api", "--codex"})
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Errorf("SysProcAttr = %+v, want Setsid", cmd.SysProcAttr)
	}
	if cmd.Cancel == nil {
		t.Error("the timeout does not reach the child")
	}
	if want := []string{"/x/ondeck-head", "transfer", "api", "--codex"}; !slices.Equal(cmd.Args, want) {
		t.Errorf("args %v, want %v", cmd.Args, want)
	}
}
