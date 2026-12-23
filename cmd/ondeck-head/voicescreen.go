package main

import (
	"net/http"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// `voice screen NAME` and `voice release`: put a session on the user's screen
// and keep it there, and let go of it. The routes hand the request to the
// lobby's Update, which picks the terminal, starts the hold (swhold.go) and
// switches the client.

// voiceScreenMsg asks the lobby to hold session on client ("" lets the lobby
// pick), or to release the hold. One read at or after expires is not carried
// out: the caller has been told it failed by then, or would be before tmux
// answered. The answer goes to done, which must be buffered.
type voiceScreenMsg struct {
	session, client string
	release         bool
	expires         time.Time
	done            chan voiceScreenResult
}

// voiceScreenResult is the answer, and the routes' response body. Clients is
// set for which_screen: the terminals to choose from.
type voiceScreenResult struct {
	Result  string              `json:"result"`
	Clients []voiceScreenClient `json:"clients,omitempty"`
}

type voiceScreenClient struct {
	Client  string `json:"client"`
	Session string `json:"session"`
}

// voiceScreenSwitchedMsg is what tmux said to the switch a screen request
// made. hold is the hold that request began, and was the client the lobby
// conducted before it.
type voiceScreenSwitchedMsg struct {
	hold swHold
	was  string
	err  error
	done chan voiceScreenResult
}

// voiceScreenSwitch is the switch itself, a seam for the tests: the real one
// reaches tmux.
var voiceScreenSwitch = swSwitchClient

// voiceScreenVia is the hub's screenFn in the lobby: it hands the request to
// Update through send (tea.Program.Send) and waits up to timeout for the
// answer.
func voiceScreenVia(send func(tea.Msg), timeout time.Duration) func(session, client string, release bool) voiceScreenResult {
	return func(session, client string, release bool) voiceScreenResult {
		done := make(chan voiceScreenResult, 1)
		// A request taken in time still has a switch to wait for, so what
		// that may take comes off the time the lobby has to take it.
		expires := time.Now().Add(timeout - tmuxCallTimeout)
		// In a goroutine for the reason remoteDeferVia gives.
		go send(voiceScreenMsg{session: session, client: client, release: release, expires: expires, done: done})
		select {
		case r := <-done:
			return r
		case <-time.After(timeout):
			teardownLogf("remote: voice screen %q (release %v): the lobby did not answer", session, release)
			return voiceScreenResult{Result: "error"}
		}
	}
}

// voiceScreen is Update's handling of voiceScreenMsg. A refusal is answered
// at once. Otherwise the hold starts now, so that no poll moves the client
// while the switch runs, and the answer waits for tmux (voiceScreenSwitched).
func (m *swModel) voiceScreen(msg voiceScreenMsg, now time.Time) tea.Cmd {
	if !now.Before(msg.expires) {
		msg.done <- voiceScreenResult{Result: "error"}
		return nil
	}
	if msg.release {
		if m.cond.hold.client == "" {
			msg.done <- voiceScreenResult{Result: "nothing held"}
			return nil
		}
		m.cond.releaseHold()
		if m.standby {
			m.cond.standDown()
		}
		msg.done <- voiceScreenResult{Result: "released"}
		return nil
	}
	sess, ok := m.snap.session(msg.session)
	switch {
	case !ok:
		msg.done <- voiceScreenResult{Result: "gone"}
		return nil
	case sess.Sleeping:
		msg.done <- voiceScreenResult{Result: "asleep"}
		return nil
	}
	client, refused := m.voiceScreenClient(msg.client)
	if refused.Result != "" {
		msg.done <- refused
		return nil
	}
	was := m.cond.client
	m.cond.holdOn(m.snap, client, sess.Name, now)
	if m.nextReq == client {
		// A "Next waiting session" not carried out yet is older than this.
		m.nextReq = ""
	}
	hold, done := m.cond.hold, msg.done
	return func() tea.Msg {
		// "=" makes tmux match the whole name. Without it a session that
		// ended since the last poll would resolve to one whose name it
		// begins: "api" to "api-2".
		err := voiceScreenSwitch(hold.client, "="+swSwitchTarget(hold.session))
		return voiceScreenSwitchedMsg{hold: hold, was: was, err: err, done: done}
	}
}

// voiceScreenClient picks the terminal: the one named, the one the lobby
// conducts, or the only one attached. Otherwise it returns the refusal.
func (m *swModel) voiceScreenClient(named string) (string, voiceScreenResult) {
	if named != "" {
		if _, ok := m.snap.Clients[named]; !ok {
			return "", voiceScreenResult{Result: "gone"}
		}
		return named, voiceScreenResult{}
	}
	if _, ok := m.snap.Clients[m.cond.client]; ok {
		return m.cond.client, voiceScreenResult{}
	}
	var all []voiceScreenClient
	for client, session := range m.snap.Clients {
		all = append(all, voiceScreenClient{Client: client, Session: session})
	}
	switch len(all) {
	case 0:
		return "", voiceScreenResult{Result: "no_screen"}
	case 1:
		return all[0].Client, voiceScreenResult{}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Client < all[j].Client })
	return "", voiceScreenResult{Result: "which_screen", Clients: all}
}

// voiceScreenSwitched answers a screen request once tmux has. When tmux
// refused, the client never got there: its hold goes, and the conductor
// starts over from wherever the client is, rather than from an escort whose
// end would read as him walking away from the session.
func (m *swModel) voiceScreenSwitched(msg voiceScreenSwitchedMsg) {
	if msg.err == nil {
		msg.done <- voiceScreenResult{Result: "held"}
		return
	}
	teardownLogf("remote: voice switching %s to %s: %v", msg.hold.client, msg.hold.session, msg.err)
	// Only its own hold: a later request may have replaced it.
	if h := m.cond.hold; h.client == msg.hold.client && h.session == msg.hold.session && h.since.Equal(msg.hold.since) {
		m.cond.hold = swHold{}
		m.cond.client = msg.was
		m.cond.standDown()
	}
	msg.done <- voiceScreenResult{Result: "error"}
}

// voiceHolds is the conductor's holds for this poll. In standby the escort a
// finished hold leaves behind is dropped too: nothing conducts, and it would
// be stale by the time something does.
func (m *swModel) voiceHolds() bool {
	was := m.cond.hold.client != ""
	held := m.cond.holds(m.snap)
	if m.standby && was && m.cond.hold.client == "" {
		m.cond.standDown()
	}
	return held
}

// setScreenFn installs the lobby's screen path once the tea.Program exists.
// Nil-safe, like setDeferFn.
func (h *remoteHub) setScreenFn(fn func(session, client string, release bool) voiceScreenResult) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.screenFn = fn
}

func (h *remoteHub) serveVoiceScreen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		Client  string `json:"client"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.Session == "" {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	h.askScreen(w, req.Session, req.Client, false)
}

func (h *remoteHub) serveVoiceRelease(w http.ResponseWriter, r *http.Request) {
	h.askScreen(w, "", "", true)
}

func (h *remoteHub) askScreen(w http.ResponseWriter, session, client string, release bool) {
	h.mu.Lock()
	fn := h.screenFn
	h.mu.Unlock()
	if fn == nil {
		writeRemoteJSON(w, http.StatusServiceUnavailable, remoteResult{"error"})
		return
	}
	res := fn(session, client, release)
	code := http.StatusConflict
	switch res.Result {
	case "held", "released", "nothing held":
		code = http.StatusOK
	case "gone":
		code = http.StatusNotFound
	case "error":
		code = http.StatusInternalServerError
	}
	writeRemoteJSON(w, code, res)
}
