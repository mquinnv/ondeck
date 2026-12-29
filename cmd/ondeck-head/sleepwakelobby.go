package main

import (
	"errors"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The lobby's sleep and wake keys: `s`/`S`/enter on awake and sleeping rows.
// See docs/superpowers/specs/2026-12-09-sleep-deferred-sessions-design.md,
// "Keys" and "Waking".

// lobbyDeferCmd is enter in the lobby's `d`/`D` prompt. An edit that
// names an event keeps the set-time of the event the mark waits on now
// (keepEventSince); the lobby's rows don't carry it, so it is read here, off
// the Update loop.
func lobbyDeferCmd(target, editValue, input, self string, rows []fleetRow, now time.Time) tea.Cmd {
	if _, _, ev := deferSubmit(input, self, rows, now); !ev.set() || editValue == "" {
		return deferSubmitCmd(target, editValue, input, self, rows, now, deferEvent{})
	}
	return func() tea.Msg {
		if cmd := deferSubmitCmd(target, editValue, input, self, rows, now, swReadDeferMark(target).Event); cmd != nil {
			return cmd()
		}
		return nil
	}
}

// lobbySleepCmd is the lobby's sleep. A sleep of a deferred session whose text names
// no new blocker keeps the session's current link (sleepLinkFor), and one that
// names the event it already waits on keeps that event's set-time
// (keepEventSince); the lobby's rows carry neither, so the mark is read
// here, off the Update loop. input is the text as submitted and reason what
// deferSubmit made of it.
func lobbySleepCmd(sess swSession, input, reason string, typed deferLink, ev deferEvent, editValue string, wait bool) tea.Cmd {
	if editValue == "" || typed.set() {
		return swSleepSessionCmd(sess, reason, typed, ev, wait)
	}
	return func() tea.Msg {
		cur := swReadDeferMark(swDeferTarget(sess))
		link := typed
		if ev.set() {
			ev = keepEventSince(ev, cur.Event, input)
		} else {
			link = sleepLinkFor(editValue, typed, cur.Link)
		}
		if cmd := swSleepSessionCmd(sess, reason, link, ev, wait); cmd != nil {
			return cmd()
		}
		return nil
	}
}

// sleeperRefusal is why a sleeper cannot be woken, edited or forgotten, ""
// when it can: its wake is in flight and owns its record, or it is awake.
func (m swModel) sleeperRefusal(name string) string {
	if m.waking[name] {
		return name + " is waking"
	}
	if s, ok := m.snap.session(name); !ok || !s.Sleeping {
		return name + " is no longer asleep"
	}
	return ""
}

// forgetKey is a key in Forget's dialog: Enter forgets, but not a held or
// bounced one (enterQuiet). The sleeper may have woken, or begun to, while
// it was open; the dialog then says so and stays.
func (m swModel) forgetKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	if msg.Type != tea.KeyEnter || !m.enterQuiet {
		return m, nil
	}
	name := m.pal.morph.act.arg
	if m.pal.err = m.sleeperRefusal(name); m.pal.err != "" {
		return m, nil
	}
	if err := m.forgetSleeper(name); err != nil {
		m.pal.err = "could not forget " + name + ": " + err.Error()
		return m, nil
	}
	m.palClear()
	return m, nil
}

// forgetSleeper deletes a sleeper's record and drops its row at once, so the
// list does not wait for the next poll. Sessions deferred on it read their
// blocker as gone from then on, as for any blocker that closed. A record that
// cannot be deleted leaves all as it was: the next poll would list it again.
func (m *swModel) forgetSleeper(name string) error {
	if err := removeSleepRecord(sleepDirFn(), name); err != nil {
		return err
	}
	delete(m.sleepers, name)
	delete(m.sleepWatch, name)
	delete(m.autoWakeFailed, name)
	for i, s := range m.snap.Sessions {
		if s.Name == name && s.Sleeping {
			m.snap.Sessions = append(m.snap.Sessions[:i:i], m.snap.Sessions[i+1:]...)
			if i < m.sel {
				m.sel-- // the cursor stays on its session
			}
			break
		}
	}
	if m.sel >= len(m.snap.Sessions) {
		m.sel = len(m.snap.Sessions) - 1
	}
	if m.sel < 0 {
		m.sel = 0
	}
	m.undeferNote = "forgot " + name
	return nil
}

// wakeFailText is a failed wake's error as the lobby's note and the phone
// show it. A launch dir that is gone never comes back, so it says how to
// drop the sleeper.
func wakeFailText(err error) string {
	if errors.Is(err, errLaunchDirGone) {
		return err.Error() + " · X ↵ ↵ to forget"
	}
	return err.Error()
}

// sleepInFlightText is the note for a second sleep of a session whose first
// has not come back yet.
func sleepInFlightText(name string) string {
	return name + " is already going to sleep"
}

// sleepSettledMsg ends a sleep whose command returned neither sleptMsg nor
// sleepFailedMsg, so the in-flight guard never sticks.
type sleepSettledMsg struct{ name string }

// sleepStart is every lobby sleep (the keys and the phone): lobbySleepCmd
// behind the in-flight guard. ok is false when a sleep of the name is
// already in flight; nothing runs then. The guard clears when the result
// lands (sleptMsg, sleepFailedMsg, or sleepSettledMsg).
func (m *swModel) sleepStart(sess swSession, input, reason string, typed deferLink, ev deferEvent, editValue string, wait bool) (cmd tea.Cmd, ok bool) {
	if m.sleeping[sess.Name] {
		return nil, false
	}
	inner := lobbySleepCmd(sess, input, reason, typed, ev, editValue, wait)
	if inner == nil {
		return nil, true
	}
	if m.sleeping == nil {
		m.sleeping = map[string]bool{}
	}
	m.sleeping[sess.Name] = true
	name := sess.Name
	return func() tea.Msg {
		switch out := inner().(type) {
		case sleptMsg, sleepFailedMsg:
			return out
		}
		return sleepSettledMsg{name: name}
	}, true
}

// wakeCollision is why name cannot be woken when a live session now has it,
// "" when none does.
func (m swModel) wakeCollision(name string) string {
	if slices.Contains(m.sleepCollisions, name) {
		return swSleepCollisionText([]string{name})
	}
	return ""
}

// wakeStart wakes the named sleeper unless a wake of it is already in
// flight. A name hidden because a live session now has it refuses with the
// collision note; a name with no shown record (it woke meanwhile) does
// nothing.
func (m *swModel) wakeStart(name string, then wakeThen, note string) tea.Cmd {
	if why := m.wakeCollision(name); why != "" {
		m.undeferNote = why
		return nil
	}
	rec, ok := m.sleepers[name]
	if !ok || m.waking[name] {
		return nil
	}
	if m.waking == nil {
		m.waking = map[string]bool{}
	}
	m.waking[name] = true
	// A wake asked for by hand (the keys, the phone) ends an auto-wake
	// backoff; the blocker watch marks its own wakes after this returns.
	delete(m.autoWakeFailed, name)
	delete(m.autoWaking, name)
	if then == wakeSwitch {
		if m.wakeSwitching == nil {
			m.wakeSwitching = map[string]bool{}
		}
		m.wakeSwitching[name] = true
	}
	return swWakeCmd(rec, m.claude, then, note)
}

// autoWakeStart is wakeStart for the blocker watch: the wake is marked as
// the watch's, so a launch failure backs the watch off (woke).
func (m *swModel) autoWakeStart(name string, then wakeThen, note string) tea.Cmd {
	cmd := m.wakeStart(name, then, note)
	if cmd != nil {
		if m.autoWaking == nil {
			m.autoWaking = map[string]bool{}
		}
		m.autoWaking[name] = true
	}
	return cmd
}

// woke handles a finished wake: switch to it, or hold its note until its
// prompt is ready (firePendingWakes). A wake that failed after the launch
// (live) still does what it was for; the note says what went wrong.
func (m *swModel) woke(msg swWokeMsg) tea.Cmd {
	delete(m.waking, msg.name)
	delete(m.wakeSwitching, msg.name)
	auto := m.autoWaking[msg.name]
	delete(m.autoWaking, msg.name)
	m.answerWakeWaiters(msg)
	if msg.err != nil {
		m.undeferNote = "wake " + msg.name + ": " + wakeFailText(msg.err)
		if !msg.live {
			// A watch wake that could not launch would fail the same way
			// every grace: the watch leaves this sleep alone from now on.
			if r, ok := m.sleepers[msg.name]; ok && auto {
				if m.autoWakeFailed == nil {
					m.autoWakeFailed = map[string]int64{}
				}
				m.autoWakeFailed[msg.name] = r.SleptAt
			}
			return nil
		}
	}
	if msg.then == wakeStay {
		return nil
	}
	if msg.then == wakeSwitch {
		return m.arriveCmd(msg.name)
	}
	if m.pendingWake == nil {
		m.pendingWake = map[string]pendingWake{}
	}
	m.pendingWake[msg.name] = pendingWake{note: msg.note, since: time.Now()}
	return nil
}

// firePendingWakes runs once per snapshot. A held note is typed through the
// same path as an undefer note once its session shows with a published state
// and nothing blocks typing; a blank one just clears the defer once the
// session shows. Each fires once. One that waits past pendingWakeMaxAge is
// dropped with a note: the session is still deferred, so nothing is lost.
func (m *swModel) firePendingWakes(now time.Time) tea.Cmd {
	var cmds []tea.Cmd
	for name, p := range m.pendingWake {
		if sess, ok := m.snap.session(name); ok && !sess.Sleeping {
			target := swDeferTarget(sess)
			if p.note == "" {
				cmds = append(cmds, swSetDeferCmd(target, false, ""))
				delete(m.pendingWake, name)
				continue
			}
			// An empty state is a head that has not published yet: claude
			// may not have an input to type into.
			if sess.State != "" && undeferBlocked(sess.State, sess.ClaudePane) == "" {
				cmds = append(cmds, swUndeferCmd(target, sess.ClaudePane, name, p.note))
				m.undeferHoldUntil = now.Add(undeferHold)
				delete(m.pendingWake, name)
				continue
			}
		}
		if now.Sub(p.since) > pendingWakeMaxAge {
			delete(m.pendingWake, name)
			if p.note == "" {
				m.undeferNote = name + " woke, but is still deferred"
			} else {
				m.undeferNote = name + " " + undeferNotSent
			}
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

// sleepEditMark is the defer mark a sleep of an already-deferred session
// edits ("" for one that isn't deferred) and whether it keeps a WAIT mark:
// with it, lobbySleepCmd keeps the current blocker link unless the text
// names a new one (sleepLinkFor).
func sleepEditMark(sess swSession) (editValue string, wait bool) {
	if !sess.Deferred {
		return "", false
	}
	if sess.DeferWait {
		return deferWaitValue, true
	}
	return deferOnValue, false
}

// openSleepPrompt is `s`/`S` on a row. On an awake row it is the blocker
// prompt in sleep mode; on a deferred one either key pre-fills the recorded
// blocker and keeps its link and WAIT mark. On a sleeper
// `s` asks what unblocked it and `S` edits its recorded blocker.
func (m *swModel) openSleepPrompt(sess swSession, capital bool) {
	m.closeDeferPrompt()
	m.deferring = true
	m.deferName = sess.Name
	switch {
	case sess.Sleeping && !capital:
		m.deferClearing = true
		m.deferWaking = true
		m.deferWas = sess.DeferReason
	case sess.Sleeping:
		m.deferSleeperEdit = true
		m.deferEditing = true
		m.deferInput = sanitizeDeferReason(sess.DeferReason)
	default:
		m.deferSleeping = true
		if sess.Deferred {
			m.deferInput = sanitizeDeferReason(sess.DeferReason)
			m.deferEditValue, m.sleepWait = sleepEditMark(sess)
		}
	}
}

// sleepPromptEnter is enter in the lobby's sleep prompt. The gate is checked
// against the session as the latest poll has it; a refusal, a session gone or
// a sleep already in flight included, keeps the prompt open with its text and
// says why.
func (m swModel) sleepPromptEnter() (tea.Model, tea.Cmd) {
	// The last Enter's refusal would hide this one's reason (dialogNote).
	m.sleepRefused = ""
	sess, ok := m.snap.session(m.deferName)
	switch {
	case !ok:
		m.pal.err = m.deferName + " is gone"
		return m, nil
	case sess.Sleeping:
		m.pal.err = m.deferName + " is already asleep"
		return m, nil
	}
	if m.sleepRefused = sleepRefusal(sess.State); m.sleepRefused != "" {
		return m, nil
	}
	rows := fleetFromSnapshot(m.snap.Sessions)
	reason, typed, ev := deferSubmit(m.deferInput, m.deferName, rows, time.Now())
	note, _ := newEventNote(m.events, m.deferInput, m.deferName, rows)
	cmd, ok := m.sleepStart(sess, m.deferInput, reason, typed, ev, m.deferEditValue, m.sleepWait)
	if !ok {
		m.pal.err = sleepInFlightText(sess.Name)
		return m, nil
	}
	m.closeDeferPrompt()
	if note != "" {
		m.undeferNote = note
	}
	return m, cmd
}

// wakePromptEnter is enter in the unblocked prompt on a sleeper: wake it,
// then type the note (or, on a blank line, just clear the defer). One that
// is waking or awake, or whose name a live session has taken, keeps the
// prompt open with its text.
func (m swModel) wakePromptEnter() (tea.Model, tea.Cmd) {
	if m.pal.err = m.wakeCollision(m.deferName); m.pal.err != "" {
		return m, nil
	}
	if m.pal.err = m.sleeperRefusal(m.deferName); m.pal.err != "" {
		return m, nil
	}
	name, was, input := m.deferName, m.deferWas, m.deferInput
	m.closeDeferPrompt()
	note := ""
	if strings.TrimSpace(input) != "" {
		note = undeferMessage(was, input)
	}
	cmd := m.wakeStart(name, wakeUndefer, note)
	return m, cmd
}

// sleeperEditEnter is enter in `S` on a sleeper: rewrite the record's
// blocker without waking it. Like deferSubmitCmd's edit, it relinks only
// when the text names a session, so a reworded linked blocker stays linked.
// A record gone or waking meanwhile, or not written, keeps the prompt open
// with its text.
func (m swModel) sleeperEditEnter() (tea.Model, tea.Cmd) {
	name, input := m.deferName, m.deferInput
	if m.pal.err = m.sleeperRefusal(name); m.pal.err != "" {
		return m, nil
	}
	if err := m.rewriteSleeper(name, input); err != nil {
		m.pal.err = err.Error()
		return m, nil
	}
	m.closeDeferPrompt()
	if note, _ := newEventNote(m.events, input, name, fleetFromSnapshot(m.snap.Sessions)); note != "" {
		m.undeferNote = note
	}
	return m, nil
}
