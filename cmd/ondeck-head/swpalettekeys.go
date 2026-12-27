package main

import (
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The lobby's keys, once no prompt or picker has them: every printable key
// is search text, and what the old one-letter keys did is an action found
// by typing its letter (or its name) and pressing Enter. A few keys that are
// never text keep a meaning of their own: the arrows, Enter, Esc, ⌫, space
// on an empty query, ctrl+r and ctrl+c.

// palErrMsg carries a palette run's failure back to the lobby, which shows
// it on the status line (swModel.runErr).
type palErrMsg struct{ err error }

// paletteKey handles one key in the lobby proper.
func (m swModel) paletteKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	m.pal.err = "" // a refusal is old news once the user acts again
	if msg.Type == tea.KeyRunes && !msg.Alt && string(msg.Runes) == " " {
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: msg.Runes}
	}
	k := msg.String()
	// ⌫ on an empty query leaves (or closes a panel) only after a quiet
	// gap: a held ⌫ autorepeats every ~30ms, and the repeat that empties
	// the query must not be followed by one that leaves.
	bsQuiet := true
	if msg.Type == tea.KeyBackspace || msg.Type == tea.KeyDelete {
		bsQuiet = m.palBackspaceQuiet()
	}
	switch msg.Type {
	case tea.KeyCtrlC:
		if m.pal.panel != "" {
			m.pal = swPalette{}
			return m, nil
		}
		return m, tea.Quit
	case tea.KeyCtrlR:
		if m.pal.panel != "" {
			return m, nil // the fleet is restarted from the lobby only
		}
		cmd := m.restartFleet()
		return m, cmd
	}
	if !m.pal.active() {
		return m.lobbyKey(msg, bsQuiet)
	}
	if m.pal.panel != "" {
		switch msg.Type {
		case tea.KeyLeft, tea.KeyEsc:
			m.palClosePanel()
			return m, nil
		case tea.KeyBackspace, tea.KeyDelete:
			if m.pal.query == "" {
				if bsQuiet {
					m.palClosePanel()
				}
				return m, nil
			}
		case tea.KeySpace:
			if m.pal.query == "" {
				return m, nil
			}
		case tea.KeyRight:
			return m, nil
		case tea.KeyRunes:
			if msg.Alt {
				return m, nil // no session rows to jump to
			}
		}
	}
	switch msg.Type {
	case tea.KeyRight:
		if it, ok := m.palHighlighted(); ok && !it.isAction {
			m.palOpenPanel(it.sess.Name)
		}
		return m, nil
	case tea.KeyLeft:
		return m, nil
	case tea.KeyEsc:
		m.palSetQuery("")
		return m, nil
	case tea.KeyEnter:
		if it, ok := m.palHighlighted(); ok {
			// An action that takes an argument opens its dialog
			// (swmorph.go) rather than running.
			if palMorphable(it) {
				m.palComplete(it.act)
				return m, nil
			}
			return m.palRun(it)
		}
		return m, nil
	case tea.KeyUp, tea.KeyShiftTab, tea.KeyCtrlP:
		m.palMove(-1)
		return m, nil
	case tea.KeyTab:
		if it, ok := m.palHighlighted(); ok && palMorphable(it) {
			m.palComplete(it.act)
			return m, nil
		}
		m.palMove(1)
		return m, nil
	case tea.KeyDown, tea.KeyCtrlN:
		m.palMove(1)
		return m, nil
	case tea.KeyBackspace, tea.KeyDelete:
		if r := []rune(m.pal.query); len(r) > 0 {
			m.palSetQuery(string(r[:len(r)-1]))
		}
		return m, nil
	case tea.KeySpace:
		// Space after the highlighted action's key or the first word of
		// its label opens its dialog; anywhere else it is text.
		if it, ok := m.palHighlighted(); ok && palMorphable(it) && swSpaceCompletes(m.pal.query, it.act) {
			m.palComplete(it.act)
			return m, nil
		}
		m.palSetQuery(m.pal.query + " ")
		return m, nil
	case tea.KeyRunes:
		if !msg.Alt {
			m.palSetQuery(m.pal.query + string(msg.Runes))
			return m, nil
		}
		if i, ok := palAltRow(k); ok {
			var rows []switcherItem
			for _, it := range m.palItems() {
				if !it.isAction {
					rows = append(rows, it)
				}
			}
			if i < len(rows) {
				return m.palRun(rows[i])
			}
		}
	}
	return m, nil
}

// lobbyKey is a key with nothing typed: the lobby's list has the screen,
// and the keys that are not text act on its cursor. bsQuiet is whether a ⌫
// came after the quiet gap (paletteKey), so may leave.
func (m swModel) lobbyKey(msg tea.KeyMsg, bsQuiet bool) (swModel, tea.Cmd) {
	switch msg.Type {
	case tea.KeyUp, tea.KeyShiftTab, tea.KeyCtrlP:
		if m.sel > 0 {
			m.sel--
			m.followSelection()
			cmd := m.previewCmd()
			return m, cmd
		}
		return m, nil
	case tea.KeyDown, tea.KeyTab, tea.KeyCtrlN:
		if m.sel < len(m.snap.Sessions)-1 {
			m.sel++
			m.followSelection()
			// Two-line form: previewCmd mutates m through its pointer
			// receiver, and a single-expression return would lean on an
			// evaluation order the spec does not promise.
			cmd := m.previewCmd()
			return m, cmd
		}
		return m, nil
	case tea.KeyEnter:
		if m.sel < len(m.snap.Sessions) {
			return m.palRun(switcherItem{sess: m.snap.Sessions[m.sel]})
		}
		return m, nil
	case tea.KeyRight:
		if m.sel < len(m.snap.Sessions) {
			m.palOpenPanel(m.snap.Sessions[m.sel].Name)
		}
		return m, nil
	case tea.KeyEsc:
		return m.backToOrigin()
	case tea.KeyBackspace, tea.KeyDelete:
		if !bsQuiet {
			return m, nil
		}
		return m.backToOrigin()
	case tea.KeySpace:
		cmd := m.palConduct()
		return m, cmd
	case tea.KeyRunes:
		if !msg.Alt {
			m.palSetQuery(string(msg.Runes))
			return m, nil
		}
		if i, ok := palAltRow(msg.String()); ok && i < len(m.snap.Sessions) {
			return m.palRun(switcherItem{sess: m.snap.Sessions[i]})
		}
	}
	return m, nil
}

// palBackspaceGap is how long ⌫ must have been quiet before one on an
// empty query leaves: longer than any autorepeat interval, shorter than a
// deliberate second press.
const palBackspaceGap = 300 * time.Millisecond

// palBackspaceQuiet reports whether this ⌫ comes after a quiet gap. Every ⌫
// restamps, the ones that edit and the ones swallowed alike.
func (m *swModel) palBackspaceQuiet() bool {
	now := m.palNow()
	quiet := m.palBSAt.IsZero() || now.Sub(m.palBSAt) >= palBackspaceGap
	m.palBSAt = now
	return quiet
}

// swEnterGap is how long Enter must have been quiet before one confirms what
// can't be taken back: Forget, Transfer and a launch on a maxed account. A
// held Enter's first repeat can come 500 ms after the press.
const swEnterGap = 600 * time.Millisecond

// stampEnter notes an Enter, whatever comes of it, and whether it came after
// a quiet gap (enterQuiet).
func (m *swModel) stampEnter() {
	now := m.palNow()
	m.enterQuiet = m.enterAt.IsZero() || now.Sub(m.enterAt) >= swEnterGap
	m.enterAt = now
}

// palNow is the lobby's clock for the palette (the clock seam, else
// time.Now).
func (m swModel) palNow() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

// palAltRow is alt+1…alt+9 as a row index.
func palAltRow(k string) (int, bool) {
	if len(k) == 5 && k[:4] == "alt+" && k[4] >= '1' && k[4] <= '9' {
		return int(k[4] - '1'), true
	}
	return 0, false
}

// swBackSwitch and swBackLast are backToOrigin's two moves, a seam for the
// tests: the real ones reach tmux.
var (
	swBackSwitch = swSwitchCmd
	swBackLast   = swSwitchLastCmd
)

// backToOrigin leaves the lobby for the session the client came from
// (arrivedFrom): Esc and a quiet ⌫ on an empty query, and the Back row.
// Arriving snoozed that session as a walk-away; going back to it says it
// was not a skip, so the snooze goes. With no origin recorded it is tmux's
// own last session for the client.
func (m swModel) backToOrigin() (swModel, tea.Cmd) {
	m.claimClient()
	if m.cond.client == "" {
		return m, nil
	}
	if from := m.arrivedFrom; from != "" {
		m.cond.unsnooze(from)
		return m, swBackSwitch(m.cond.client, from, nil)
	}
	return m, swBackLast(m.cond.client)
}

// palConduct is space on an empty query and the Pause/Resume row.
func (m *swModel) palConduct() tea.Cmd {
	m.toggleStandby()
	// Republish at once rather than on the poll beat, so the heads' chips
	// track the toggle as fast as the badge does.
	return publishConductCmd(conductMode(m.standby, m.cond.phase), time.Now())
}

// palHighlighted is the highlighted palette row.
func (m swModel) palHighlighted() (switcherItem, bool) {
	items := m.palItems()
	if m.pal.sel < 0 || m.pal.sel >= len(items) {
		return switcherItem{}, false
	}
	return items[m.pal.sel], true
}

// palMove moves the highlight d rows, wrapping.
func (m *swModel) palMove(d int) {
	items := m.palItems()
	n := len(items)
	if n == 0 {
		return
	}
	m.pal.sel = ((m.pal.sel+d)%n + n) % n
	m.pal.selKey = items[m.pal.sel].key()
}

// palOpenPanel shows session's → action list, keeping the main list's query
// and highlight aside.
func (m *swModel) palOpenPanel(session string) {
	m.pal.savedQuery, m.pal.savedKey = m.pal.query, m.pal.selKey
	m.pal.panel, m.pal.query = session, ""
	m.palHome()
}

// palClosePanel returns to the main list as it was.
func (m *swModel) palClosePanel() {
	m.pal.panel = ""
	m.pal.query, m.pal.selKey = m.pal.savedQuery, m.pal.savedKey
	if m.pal.query == "" {
		m.pal.target = ""
	}
	m.palReselect()
}

// palClear empties the palette after a run, keeping only its error line.
func (m *swModel) palClear() {
	m.pal = swPalette{err: m.pal.err}
}

// palRun runs a palette row: a session is switched to (a sleeper woken
// first), an action carried out here in the lobby. The palette clears
// either way. Actions that take an argument open a dialog instead
// (palMorphable, swmorph.go), which runs them itself; of those only the
// rows that already name their event come here.
func (m swModel) palRun(it switcherItem) (swModel, tea.Cmd) {
	m.palClear()
	if !it.isAction {
		s := it.sess
		m.claimClient()
		// A sleeper has no tmux session: switching to "name:" could
		// prefix-match a live one. It is woken, and the switch follows once
		// it is up (swWokeMsg).
		if s.Sleeping {
			cmd := m.wakeStart(s.Name, wakeSwitch, "")
			return m, cmd
		}
		if m.cond.client == "" {
			m.pal.err = "no client to switch"
			return m, nil
		}
		return m, swSwitchCmd(m.cond.client, s.Name, nil)
	}
	a := it.act
	switch a.kind {
	case swActBack:
		return m.backToOrigin()
	case swActConduct:
		cmd := m.palConduct()
		return m, cmd
	case swActNext:
		// Carried out where the conductor steps, on the fresh snapshot
		// (applyNextRequest), not here on the previous one.
		m.claimClient()
		if m.cond.client == "" {
			m.pal.err = "no client to move on"
			return m, nil
		}
		m.nextReq = m.cond.client
		return m, nil
	case swActRestart:
		cmd := m.restartFleet()
		return m, cmd
	case swActEmit:
		fn := m.emitFn
		if fn == nil {
			fn = switcherEmit
		}
		name := a.arg
		return m, palCmd(func() error { return fn(name) })
	case swActPreview:
		cmd := m.togglePreview()
		return m, cmd
	case swActCompact:
		cmd := m.toggleCompact()
		return m, cmd
	case swActVoice:
		cmd := m.startVoice()
		return m, cmd
	case swActHelp:
		m.helpVisible, m.helpOffset = true, 0
		return m, nil
	case swActQuit:
		return m, tea.Quit
	case swActReload:
		// Same contract as the session head's R: quit, and let
		// runSwitchboard re-exec the binary from disk.
		m.restart = true
		return m, tea.Quit
	case swActRestoreAll, swActRestorePick, swActRestoreRetry, swActRestoreDismiss:
		cmd := m.palRestore(a.kind)
		return m, cmd
	}
	s, ok := m.palSession(a.arg)
	if !ok {
		m.pal.err = fmt.Sprintf("%s is gone", a.arg)
		return m, nil
	}
	switch a.kind {
	case swActStay:
		fn := m.stayFn
		if fn == nil {
			fn = switcherStayArm
		}
		arm := !m.stayArmed[s.HeadPane]
		return m, palCmd(func() error { return fn(s.HeadPane, s.Name, arm) })
	case swActPriority:
		// The row flips at once rather than on the next poll, so the badge
		// and the queue track the run. A sleeper has no tmux session to
		// hold the mark.
		for i := range m.snap.Sessions {
			if sess := &m.snap.Sessions[i]; sess.Name == s.Name && !sess.Sleeping {
				sess.Priority = !sess.Priority
				return m, setPriorityCmd(swDeferTarget(*sess), sess.Priority)
			}
		}
		m.pal.err = s.Name + " is asleep: no tmux session to mark"
		return m, nil
	case swActWrap, swActEnd:
		fn := m.endFn
		if fn == nil {
			fn = switcherEndRequest
		}
		verb := endVerbWrap
		if a.kind == swActEnd {
			verb = endVerbEnd
		}
		return m, palCmd(func() error { return fn(s.HeadPane, verb) })
	case swActOpenPR, swActCopyPR:
		fn := m.openFn
		if fn == nil {
			fn = switcherOpenURL
		}
		if a.kind == swActCopyPR {
			if fn = m.copyFn; fn == nil {
				fn = switcherCopy
			}
		}
		url := prURL(s.PRRepo, s.PRNumber)
		return m, palCmd(func() error { return fn(url) })
	}
	return m, nil
}

// palRestore carries out one of the restore strip's choices, as its r, s
// and x did. The offer may have moved on since the row was listed: a choice
// it no longer takes does nothing.
func (m *swModel) palRestore(kind switcherActionKind) tea.Cmd {
	o := m.restore
	if o == nil || o.busy || o.picking {
		return nil
	}
	switch kind {
	case swActRestoreAll:
		if o.total == 0 {
			return m.startRestore()
		}
	case swActRestorePick:
		if o.total == 0 {
			o.startPicking()
		}
	case swActRestoreRetry:
		if len(o.left()) > 0 && o.total > 0 {
			return m.checkRestore(nil)
		}
	case swActRestoreDismiss:
		return m.dismissRestore()
	}
	return nil
}

// palOpenPrompt opens the defer, blocker, sleep or wake prompt a names, on its
// session, with the lobby's cursor moved to that row as the key would have
// had it. A defer asked of a sleeper, which has no tmux session to mark, is
// dropped.
func (m *swModel) palOpenPrompt(a switcherAction) {
	i := -1
	for j, s := range m.snap.Sessions {
		if s.Name == a.arg {
			i = j
		}
	}
	if i < 0 {
		m.pal.err = fmt.Sprintf("%s is gone", a.arg)
		return
	}
	sess := m.snap.Sessions[i]
	sleepy := a.kind == swActSleep || a.kind == swActSleepEdit || a.kind == swActWake
	if sess.Sleeping && !sleepy {
		m.pal.err = sess.Name + " is asleep: no tmux session to mark"
		return
	}
	switch a.kind {
	case swActDefer:
		m.openDeferPrompt(sess)
	case swActDeferEdit:
		m.openDeferEdit(sess)
	case swActDeferToday, swActDeferAt:
		m.openDeferEdit(sess)
		m.deferUntil = openUntil(m.deferInput, a.kind == swActDeferAt, time.Now())
		m.deferInput = m.deferUntil.text()
	case swActSleep, swActWake:
		m.openSleepPrompt(sess, false)
	case swActSleepEdit:
		m.openSleepPrompt(sess, true)
	}
	m.sel = i
	m.followSelection()
}

// palSelect moves the lobby's cursor to the row called name, as the key on
// that row would have had it.
func (m *swModel) palSelect(name string) {
	for i, s := range m.snap.Sessions {
		if s.Name == name {
			m.sel = i
			m.followSelection()
			return
		}
	}
}

// palCmd runs fn off the update loop, reporting a failure as palErrMsg.
func palCmd(fn func() error) tea.Cmd {
	return func() tea.Msg {
		if err := fn(); err != nil {
			return palErrMsg{err}
		}
		return nil
	}
}
