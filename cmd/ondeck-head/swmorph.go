package main

import (
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Morphing: an action that takes an argument, or asks before it runs, opens
// a dialog (swdialog.go) rather than running. Tab or Enter on its highlighted
// row, or space after its key or the first word of its label, opens it. The
// picker or prompt under it holds the state and does the work; the morph is
// what ties it to the search it came from. Esc, and ⌫ on an empty argument,
// go back one step, to the search or the dialog it was opened from, as it
// was; ctrl+c closes everything.

// swLaunchInFlight refuses New, Reopen and Transfer: one launch at a time.
const swLaunchInFlight = "a launch is in flight"

// swMorph is an action whose dialog is open. Nil while none is.
type swMorph struct {
	act switcherAction // the action
	arg string         // what is typed in its dialog
	// selName is the highlighted row, by its sleeper or event, of a morph
	// that keeps its own list: Wake, Forget and Emit. Its row's index moves
	// as the list does (morphSel). The pickers and prompts keep theirs.
	selName string
	// prev is the morph this one was opened from (the Wake and Forget lists
	// open a sleeper's own), nil when it was the search or a → dialog.
	prev *swMorph
	// cursor is the session the lobby's cursor was on when it opened: a
	// prompt moves the cursor to its own session.
	cursor string
}

// swMorphOps is one morphing kind: how its morph opens the picker or
// prompt under it, edits, draws and closes. Every kind that morphs has one
// (swMorphOpsOf), so no piece can be missed for a kind and fail silently.
type swMorphOps struct {
	// open opens what is under the morph, false (with the reason on the
	// palette's error line, if it has one) when it cannot.
	open   func(m *swModel, mo *swMorph) bool
	close  func(m *swModel)
	isOpen func(m swModel) bool
	// Exactly one of setArg and argOf. setArg: the morph edits the argument
	// (text and ⌫) and puts it in the state under it. argOf: the prompt
	// under it edits its own text, every key but esc, ctrl+c and the ⌫ that
	// goes back is its own, and the argument is read back.
	setArg func(m *swModel, arg string)
	argOf  func(m swModel) string
	// key is every key the morph does not take itself.
	key    func(m swModel, msg tea.KeyMsg) (swModel, tea.Cmd)
	dialog swDialogOps
}

// swMorphTable is every kind that takes an argument, so opens a dialog
// rather than running. Filled in init: the kinds' own functions read it
// (dialogOps), which a variable's initializer may not.
var swMorphTable map[switcherActionKind]swMorphOps

func init() {
	swMorphTable = map[switcherActionKind]swMorphOps{
		swActNew:         swNewMorph(),
		swActNewAccounts: swNewMorph(),
		swActReopen: {
			open: func(m *swModel, _ *swMorph) bool {
				if m.createBusy {
					m.pal.err = swLaunchInFlight
					return false
				}
				m.openReopenPicker(time.Now())
				return true
			},
			close:  func(m *swModel) { m.reopen = nil },
			isOpen: func(m swModel) bool { return m.reopen != nil },
			setArg: func(m *swModel, arg string) { m.reopen.query, m.reopen.cursor = arg, 0 },
			key:    swModel.reopenKey,
			dialog: swDialogOps{
				title:  func(swModel) string { return "Reopen a closed session" },
				input:  func(m swModel) string { return m.reopen.query },
				rows:   swModel.morphReopenRows,
				footer: func(swModel) string { return "enter reopen · esc back · ↑↓ select" },
			},
		},
		swActTransfer: {
			open: func(m *swModel, mo *swMorph) bool {
				if m.createBusy {
					m.pal.err = swLaunchInFlight
					return false
				}
				if _, ok := m.palSession(mo.act.arg); !ok {
					m.pal.err = mo.act.arg + " is gone"
					return false
				}
				m.palSelect(mo.act.arg)
				m.openTransferPicker()
				return m.transfer != nil
			},
			close:  (*swModel).closeTransfer,
			isOpen: func(m swModel) bool { return m.transfer != nil },
			argOf:  func(swModel) string { return "" }, // nothing is typed in it
			key:    swModel.transferKey,
			dialog: swDialogOps{
				title:  func(m swModel) string { return "Transfer " + m.transfer.name },
				rows:   swModel.transferRows,
				area:   swModel.transferArea,
				footer: swModel.transferFooter,
			},
		},
		swActDefer:      swDeferMorph(),
		swActDeferEdit:  swDeferMorph(),
		swActDeferToday: swDeferMorph(),
		swActDeferAt:    swDeferMorph(),
		swActSleep:      swDeferMorph(),
		swActSleepEdit:  swDeferMorph(),
		swActWake:       swSleeperMorph("Wake a sleeper", "wake"),
		swActForget:     swSleeperMorph("Forget a sleeper", "forget"),
		swActEmit: {
			open:   func(*swModel, *swMorph) bool { return true },
			close:  func(*swModel) {},
			isOpen: func(m swModel) bool { return m.pal.morph != nil },
			setArg: func(m *swModel, _ string) { m.morphHome() },
			key:    swModel.morphEmitKey,
			dialog: swDialogOps{
				title:  func(swModel) string { return "Emit an event" },
				input:  func(m swModel) string { return m.pal.morph.arg },
				rows:   swModel.morphEmitRows,
				footer: func(swModel) string { return "enter emit · esc back · ↑↓ select" },
			},
		},
	}
}

// swMorphOpsOf is a's morph. A Wake or Forget that names its sleeper has
// nothing to pick: its morph is that sleeper's wake prompt, or the question
// whether to forget it.
func swMorphOpsOf(a switcherAction) swMorphOps {
	if a.arg != "" {
		switch a.kind {
		case swActWake:
			return swDeferMorph()
		case swActForget:
			return swForgetMorph()
		}
	}
	return swMorphTable[a.kind]
}

// swNewMorph is New session's, with or without the account first.
func swNewMorph() swMorphOps {
	return swMorphOps{
		open: func(m *swModel, mo *swMorph) bool {
			if m.createBusy {
				m.pal.err = swLaunchInFlight
				return false
			}
			m.openNewPicker(mo.act.kind == swActNewAccounts, time.Now())
			return true
		},
		close:  (*swModel).closeNewPicker,
		isOpen: func(m swModel) bool { return m.creating },
		setArg: func(m *swModel, arg string) { m.createInput = arg; m.refilter() },
		key:    swModel.morphNewKey,
		dialog: swDialogOps{
			title:  func(swModel) string { return "New session" },
			input:  func(m swModel) string { return m.createInput },
			rows:   swModel.morphNewRows,
			footer: swModel.newPickFooter,
		},
	}
}

// morphNewKey is newPickKey, with the project name tab completed read back
// into the argument, which the next letter or ⌫ edits.
func (m swModel) morphNewKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	m, cmd := m.newPickKey(msg)
	if m.creating {
		m.pal.morph.arg = m.createInput
	}
	return m, cmd
}

// swDeferMorph is the defer, blocker, sleep and named wake prompts', Defer
// until…'s time selector included: the prompt under the morph
// (palOpenPrompt) edits its own text and keeps its completions, and its
// enter is the one the prompt always had (deferKey).
func swDeferMorph() swMorphOps {
	// With the time selector open the argument is its reason: the time is
	// the arrows'.
	arg := func(m swModel) string {
		if m.deferUntil.open {
			return m.deferUntil.reason
		}
		return m.deferInput
	}
	return swMorphOps{
		open: func(m *swModel, mo *swMorph) bool {
			m.palOpenPrompt(mo.act)
			return m.deferring
		},
		close:  (*swModel).closeDeferPrompt,
		isOpen: func(m swModel) bool { return m.deferring },
		argOf:  arg,
		key: func(m swModel, msg tea.KeyMsg) (swModel, tea.Cmd) {
			next, cmd := m.deferKey(msg)
			return next.(swModel), cmd
		},
		dialog: swDialogOps{
			title:  swModel.deferTitle,
			input:  arg,
			rows:   swModel.morphDeferRows,
			area:   swModel.deferArea,
			footer: swModel.deferFooter,
		},
	}
}

// swSleeperMorph is a morph over the sleepers, the argument narrowing them:
// the bare Wake's and Forget's, whose enter opens that sleeper's own.
func swSleeperMorph(title, verb string) swMorphOps {
	return swMorphOps{
		open:   func(*swModel, *swMorph) bool { return true },
		close:  func(*swModel) {},
		isOpen: func(m swModel) bool { return m.pal.morph != nil },
		setArg: func(m *swModel, _ string) { m.morphHome() },
		key:    swModel.morphSleeperKey,
		dialog: swDialogOps{
			title:  func(swModel) string { return title },
			input:  func(m swModel) string { return m.pal.morph.arg },
			rows:   swModel.morphSleeperRows,
			footer: func(swModel) string { return "enter " + verb + " · esc back · ↑↓ select" },
		},
	}
}

// swForgetMorph asks before a sleeper is forgotten. Forgetting throws away
// the only way back into that conversation from ondeck, so it is never one
// keystroke. Nothing is typed in it.
func swForgetMorph() swMorphOps {
	return swMorphOps{
		open: func(m *swModel, mo *swMorph) bool {
			m.pal.err = m.sleeperRefusal(mo.act.arg)
			return m.pal.err == ""
		},
		close:  func(*swModel) {},
		isOpen: func(m swModel) bool { return m.pal.morph != nil },
		argOf:  func(swModel) string { return "" },
		key:    swModel.forgetKey,
		dialog: swDialogOps{
			title: func(m swModel) string { return "Forget " + m.pal.morph.act.arg },
			rows: func(_ swModel, w, h int) []string {
				text := strings.Split(ansi.Wrap("Its conversation can't be woken from ondeck after this.", w, ""), "\n")
				return text[:min(len(text), h)]
			},
			area:   func(swModel) int { return 2 },
			footer: func(swModel) string { return "enter forget · esc back" },
		},
	}
}

// swMorphs reports whether an action of kind k takes an argument, so
// opens a dialog rather than running.
func swMorphs(k switcherActionKind) bool {
	_, ok := swMorphTable[k]
	return ok
}

// palMorphable reports whether palette row it opens a dialog. An event's
// own row ("Emit @deploy") has nothing left to pick, so Enter runs it: only
// the bare Emit asks for one.
func palMorphable(it switcherItem) bool {
	return it.isAction && swMorphs(it.act.kind) && (it.act.kind != swActEmit || it.act.arg == "")
}

// swLabelWord is the first word of an action's label, its ellipsis dropped:
// "New" for "New session", "Defer" for "Defer…".
func swLabelWord(label string) string {
	f := strings.Fields(label)
	if len(f) == 0 {
		return ""
	}
	return strings.TrimRight(f[0], "…")
}

// swSpaceCompletes reports whether space after query completes a: query is
// one of a's keys (case counts, as it does for the keys), or the first word
// of its label (any case).
func swSpaceCompletes(query string, a switcherAction) bool {
	if query == "" {
		return false
	}
	if len([]rune(query)) == 1 && strings.Contains(a.keys, query) {
		return true
	}
	w := swLabelWord(a.label)
	return w != "" && strings.EqualFold(query, w)
}

// palComplete opens a's dialog over the search or the dialog it was run
// from, which keep their query and highlight. When it cannot open (one launch
// at a time, as the keys were; a session gone) the reason is on the palette's
// error line, and a dialog it was run from stays; the search clears.
func (m *swModel) palComplete(a switcherAction) {
	ops := swMorphOpsOf(a)
	mo := &swMorph{act: a, prev: m.pal.morph}
	if m.sel >= 0 && m.sel < len(m.snap.Sessions) {
		mo.cursor = m.snap.Sessions[m.sel].Name
	}
	m.pal.err = ""
	if !ops.open(m, mo) {
		if mo.prev == nil && m.pal.panel == "" {
			m.palClear()
		}
		return
	}
	m.pal.morph = mo
	if ops.argOf != nil {
		mo.arg = ops.argOf(*m)
	}
	m.morphReselect()
}

// palUncomplete goes back one step: the morph's dialog closes, and what it
// was opened from is as it was, the lobby's cursor included.
func (m *swModel) palUncomplete() {
	mo := m.pal.morph
	if mo == nil {
		return
	}
	swMorphOpsOf(mo.act).close(m)
	m.pal.morph = mo.prev
	if m.pal.morph != nil {
		m.morphReselect() // its rows may have changed meanwhile
	}
	m.morphCursorBack(mo.act.arg, mo.cursor)
}

// morphCursorBack returns the lobby's cursor to was, when it is still on the
// session a closing morph's prompt moved it to.
func (m *swModel) morphCursorBack(session, was string) {
	if m.sel >= 0 && m.sel < len(m.snap.Sessions) && m.snap.Sessions[m.sel].Name == session {
		m.palSelect(was)
	}
}

// morphOpen reports whether the picker or prompt under the morph is still
// open: a launch closes it, and the morph goes with it.
func (m swModel) morphOpen() bool {
	if m.pal.morph == nil {
		return false
	}
	return swMorphOpsOf(m.pal.morph.act).isOpen(m)
}

// morphSetArg puts arg in the dialog and in the state under it.
func (m *swModel) morphSetArg(arg string) {
	m.pal.morph.arg = arg
	swMorphOpsOf(m.pal.morph.act).setArg(m, arg)
}

// morphKey is a key while a morph is open. Ctrl+c closes everything; esc,
// and ⌫ on an empty argument, go back one step; that ⌫ only after a quiet
// gap, so a held one stops at the empty argument. Then a morph that edits its
// argument takes text and ⌫, and every other key is the kind's own
// (swMorphOps.key): arrows, Enter, and on New, tab to complete a project;
// a prompt under the morph has every key.
func (m swModel) morphKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	m.pal.err = ""
	// A copy, so the edits below never reach a model already handed back.
	mo := *m.pal.morph
	m.pal.morph = &mo
	ops := swMorphOpsOf(mo.act)
	switch msg.Type {
	case tea.KeyCtrlC:
		ops.close(&m)
		first := &mo
		for first.prev != nil {
			first = first.prev
		}
		m.morphCursorBack(mo.act.arg, first.cursor)
		m.pal = swPalette{}
		return m, nil
	case tea.KeyEsc:
		m.palUncomplete()
		return m, nil
	case tea.KeyBackspace, tea.KeyDelete:
		quiet := m.palBackspaceQuiet()
		if mo.arg == "" {
			if quiet {
				m.palUncomplete()
			}
			return m, nil
		}
	}
	if ops.setArg != nil {
		if msg.Type == tea.KeyRunes && !msg.Alt && string(msg.Runes) == " " {
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: msg.Runes}
		}
		switch msg.Type {
		case tea.KeyBackspace, tea.KeyDelete:
			r := []rune(mo.arg)
			m.morphSetArg(string(r[:len(r)-1]))
			return m, nil
		case tea.KeySpace:
			m.morphSetArg(mo.arg + " ")
			return m, nil
		case tea.KeyRunes:
			if !msg.Alt {
				m.morphSetArg(mo.arg + string(msg.Runes))
			}
			return m, nil
		}
	}
	m, cmd := ops.key(m, msg)
	if ops.argOf != nil && m.pal.morph != nil {
		m.pal.morph.arg = ops.argOf(m)
	}
	if !m.morphOpen() {
		m.palClear()
	}
	return m, cmd
}

// swMorphWindow is the [first, last) of n rows that h lines show, holding
// the cursor (h <= 0 for all of them).
func swMorphWindow(n, cursor, h int) (first, last int) {
	if h <= 0 || n <= h {
		return 0, n
	}
	first = min(max(cursor-h+1, 0), n-h)
	return first, first + h
}

// swMorphRow draws one row of a morph's list, the highlighted one with ▸.
func swMorphRow(text string, selected bool, w int) string {
	if selected {
		return swHighlightRow(ansi.Truncate("▸ "+text, w, "…"), w)
	}
	return ansi.Truncate("  "+text, w, "…")
}

// morphNewRows is the New picker's account line, left out when there is room
// for only one line, and its projects, or its account choices while `N` has
// the focus there.
func (m swModel) morphNewRows(w, h int) []string {
	now := time.Now()
	var out []string
	if h != 1 { // the one line is the highlighted row's
		out = append(out, m.newPickAccountLine(now))
	}
	p := m.newPick
	n := 1
	switch {
	case p.accountsFocus:
		n = len(swNewPickChoices(m.claude))
	case len(p.matches) > 0:
		list, _ := swPickList(p.projects, p.matches, p.cursor)
		n = len(list)
	}
	if h > 0 {
		n = max(min(n, h-len(out)), 1)
	}
	return append(out, m.newPickRows(n, w, now)...)
}

// morphReopenRows is the closed sessions the argument matches, a window of
// them that holds the cursor.
func (m swModel) morphReopenRows(w, h int) []string {
	p := m.reopen
	recs := p.shown()
	switch {
	case len(p.recs) == 0:
		return []string{swStatusStyle.Render("nothing closed in the last 7 days")}
	case len(recs) == 0:
		return []string{swStatusStyle.Render("no match")}
	}
	now := time.Now()
	first, last := swMorphWindow(len(recs), p.cursor, h)
	var out []string
	for i := first; i < last; i++ {
		out = append(out, swMorphRow(swReopenRecText(recs[i], now), i == p.cursor, w))
	}
	return out
}

// morphDeferRows is the prompt's hints (blockerHint), then the completions
// (session names, then @events) that what is typed so far begins, the one Tab
// has put on the line highlighted. What unblocked a session, and the time
// selector, have none.
func (m swModel) morphDeferRows(w, h int) []string {
	if m.deferClearing {
		return []string{swFaint.Render("what unblocked it, in your words")}
	}
	var out []string
	if hint := m.blockerHint(); hint != "" {
		out = strings.Split(ansi.Wrap(hint, w, ""), "\n")
	}
	if len(out) >= h {
		return out[:h]
	}
	h = min(h-len(out), swBlockerRows)
	if m.deferUntil.open {
		return out
	}
	base := m.deferInput
	if m.deferComplete.cycling {
		base = m.deferComplete.base
	}
	var matches []string
	for _, c := range deferCandidates(m.deferName, fleetFromSnapshot(m.snap.Sessions), eventNamesOf(m.events)) {
		if strings.HasPrefix(strings.ToLower(c), strings.ToLower(base)) {
			matches = append(matches, c)
		}
	}
	if len(matches) == 0 {
		return append(out, swFaint.Render("no completions · enter takes the text as typed"))
	}
	cursor := -1
	if m.deferComplete.cycling {
		cursor = m.deferComplete.idx
	}
	first, last := swMorphWindow(len(matches), max(cursor, 0), h)
	for i := first; i < last; i++ {
		out = append(out, swMorphRow(matches[i], i == cursor, w))
	}
	return out
}

// morphSleepers is the sleepers arg matches, best first.
func (m swModel) morphSleepers(arg string) []swSession {
	var sleepers []swSession
	for _, s := range m.snap.Sessions {
		if s.Sleeping {
			sleepers = append(sleepers, s)
		}
	}
	return switcherFilter(sleepers, strings.TrimSpace(arg))
}

// morphSleeperKey is a key other than text in Wake's or Forget's morph.
func (m swModel) morphSleeperKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	if msg.Type != tea.KeyEnter {
		m.morphMove(msg)
		return m, nil
	}
	was := m.pal.morph.selName
	i, ok := m.morphSel()
	if !ok {
		if m.morphHome(); was != "" {
			m.pal.err = was + " is no longer asleep"
		}
		return m, nil
	}
	m.palComplete(switcherAction{kind: m.pal.morph.act.kind, arg: m.morphNames()[i]})
	return m, nil
}

// morphNames is the rows of a morph's own list, by sleeper or event; nil for
// a morph that keeps none.
func (m swModel) morphNames() []string {
	var out []string
	switch mo := m.pal.morph; {
	case mo.act.kind == swActEmit:
		for _, it := range m.morphEvents() {
			out = append(out, it.act.arg)
		}
	case (mo.act.kind == swActWake || mo.act.kind == swActForget) && mo.act.arg == "":
		for _, s := range m.morphSleepers(mo.arg) {
			out = append(out, s.Name)
		}
	}
	return out
}

// morphSel is the highlighted row of a morph's own list as the list is now.
// When that row is gone it is the best match, and ok is false: Enter must
// not run a row the user has not chosen.
func (m swModel) morphSel() (i int, ok bool) {
	i = slices.Index(m.morphNames(), m.pal.morph.selName)
	return max(i, 0), i >= 0
}

// morphHome puts the highlight of a morph's own list on its best match.
func (m *swModel) morphHome() {
	m.pal.morph.selName = ""
	if names := m.morphNames(); len(names) > 0 {
		m.pal.morph.selName = names[0]
	}
}

// morphMove is ↑↓ (tab, ctrl+p/n) over a morph's own list.
func (m *swModel) morphMove(msg tea.KeyMsg) {
	d := 0
	switch msg.Type {
	case tea.KeyUp, tea.KeyShiftTab, tea.KeyCtrlP:
		d = -1
	case tea.KeyDown, tea.KeyTab, tea.KeyCtrlN:
		d = 1
	}
	names := m.morphNames()
	if n := len(names); d != 0 && n > 0 {
		i, _ := m.morphSel()
		m.pal.morph.selName = names[(i+d+n)%n]
	}
}

// morphReselect highlights the best match of a morph's own list when it had
// no row to highlight before. A row that has gone keeps its name: the best
// match is drawn highlighted in its place, and Enter says it went (morphSel).
func (m *swModel) morphReselect() {
	if m.pal.morph.selName != "" {
		return
	}
	mo := *m.pal.morph
	m.pal.morph = &mo
	m.morphHome()
}

// morphSleeperRows is the sleepers the argument matches, each with what it
// was put to sleep on.
func (m swModel) morphSleeperRows(w, h int) []string {
	list := m.morphSleepers(m.pal.morph.arg)
	if len(list) == 0 {
		if len(m.morphSleepers("")) == 0 {
			return []string{swStatusStyle.Render("nobody is asleep")}
		}
		return []string{swStatusStyle.Render("no match")}
	}
	sel, _ := m.morphSel()
	first, last := swMorphWindow(len(list), sel, h)
	var out []string
	for i := first; i < last; i++ {
		text := list[i].Name
		if r := list[i].DeferReason; r != "" {
			text += "  " + swFaint.Render(r)
		}
		out = append(out, swMorphRow(text, i == sel, w))
	}
	return out
}

// morphEvents is Emit's list: the known events the argument matches, and
// "Emit @name (new)" for a valid name no one knows yet (switcherEventItems).
func (m swModel) morphEvents() []switcherItem {
	return switcherEventItems("emit "+m.pal.morph.arg, m.palEvents())
}

// morphEmitKey is a key other than text in Emit's morph: Enter emits the
// highlighted event.
func (m swModel) morphEmitKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	if msg.Type != tea.KeyEnter {
		m.morphMove(msg)
		return m, nil
	}
	// Found by name in one listing: the event log is read live.
	name := m.pal.morph.selName
	for _, it := range m.morphEvents() {
		if it.act.arg == name {
			return m.palRun(it)
		}
	}
	if m.morphHome(); name != "" {
		m.pal.err = "@" + name + " is gone"
	}
	return m, nil
}

// morphEmitRows is Emit's list.
func (m swModel) morphEmitRows(w, h int) []string {
	items := m.morphEvents()
	if len(items) == 0 {
		return []string{swStatusStyle.Render("type an event name")}
	}
	sel, _ := m.morphSel()
	return swActionRows(items, sel, w, h)
}
