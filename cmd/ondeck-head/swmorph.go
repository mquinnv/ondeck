package main

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Morphing: an action that takes an argument is completed on the search
// line rather than run. Tab or Enter on its highlighted row, or space after
// its key or the first word of its label, turns the line into
// "<label> › <arg>▏", and the list area shows the action's own list (the
// projects, the closed sessions), which the argument filters. The picker or
// prompt under it holds the state and does the work; the morph only gives it
// the search line and the list area in place of an overlay. ⌫ on an empty
// argument takes the completion back; esc closes it and the palette.

// swMorph is an argument-taking action completed on the search line, whose
// own list the rest of the line filters. Nil while none is.
type swMorph struct {
	act switcherAction // the completed action
	arg string         // text after "<label> › "
	// typed is the query that completed it, the key letter or the word as
	// typed (or whatever was typed before Tab or Enter), which ⌫ on an
	// empty argument gives back.
	typed string
	// sel is the highlighted row of a morph that keeps its own list: Wake,
	// Forget and Emit. The pickers and prompts keep theirs.
	sel int
}

// swMorphOps is one morphing kind: how its morph opens the picker or
// prompt under it, edits, draws and closes. Every kind that morphs has one
// (swMorphTable), so no piece can be missed for a kind and fail silently.
type swMorphOps struct {
	// title names the morph on the status line; "" for the action's label,
	// its ellipsis dropped.
	title string
	// open opens what is under the morph, false (with the reason on the
	// palette's error line, if it has one) when it cannot.
	open   func(m *swModel, mo *swMorph) bool
	close  func(m *swModel)
	isOpen func(m swModel) bool
	// Exactly one of setArg and argOf. setArg: the morph edits the argument
	// (text and ⌫) and puts it in the state under it. argOf: the prompt
	// under it edits its own text, every key but esc, ctrl+c and the ⌫ that
	// takes the completion back is its own, and the argument is read back.
	setArg func(m *swModel, arg string)
	argOf  func(m swModel) string
	// key is every key the morph does not take itself.
	key func(m swModel, msg tea.KeyMsg) (swModel, tea.Cmd)
	// status, when set and not "", replaces "<title> › <arg>▏".
	status func(m swModel) string
	rows   func(m swModel, w, h int) []string
	footer func(m swModel) string
}

// swMorphTable is every kind that takes an argument, so completes into a
// morph rather than running. Filled in init: the kinds' own functions read
// it (morphTitle), which a variable's initializer may not.
var swMorphTable map[switcherActionKind]swMorphOps

func init() {
	swMorphTable = map[switcherActionKind]swMorphOps{
		swActNew:         swNewMorph,
		swActNewAccounts: swNewMorph,
		swActReopen: {
			open: func(m *swModel, _ *swMorph) bool {
				if m.createBusy {
					return false
				}
				m.openReopenPicker(time.Now())
				return true
			},
			close:  func(m *swModel) { m.reopen = nil },
			isOpen: func(m swModel) bool { return m.reopen != nil },
			setArg: func(m *swModel, arg string) { m.reopen.query, m.reopen.cursor = arg, 0 },
			key:    swModel.reopenKey,
			rows:   swModel.morphReopenRows,
			footer: func(swModel) string {
				return "type to filter · ↑↓ select · enter reopen · ⌫ back · esc cancel"
			},
		},
		swActDefer:      swDeferMorph,
		swActDeferEdit:  swDeferMorph,
		swActDeferToday: swDeferMorph,
		swActDeferAt:    swDeferMorph,
		swActSleep:      swDeferMorph,
		swActSleepEdit:  swDeferMorph,
		swActWake:       swSleeperMorph("Wake", "wake"),
		swActForget:     swSleeperMorph("Forget", "forget"),
		swActEmit: {
			title:  "Emit",
			open:   func(*swModel, *swMorph) bool { return true },
			close:  func(*swModel) {},
			isOpen: func(m swModel) bool { return m.pal.morph != nil },
			setArg: func(m *swModel, _ string) { m.pal.morph.sel = 0 },
			key:    swModel.morphEmitKey,
			rows:   swModel.morphEmitRows,
			footer: func(swModel) string {
				return "type an event · ↑↓ select · enter emit · ⌫ back · esc cancel"
			},
		},
	}
}

// swNewMorph is New session's, with or without the account first.
var swNewMorph = swMorphOps{
	open: func(m *swModel, mo *swMorph) bool {
		if m.createBusy {
			return false
		}
		m.openNewPicker(mo.act.kind == swActNewAccounts, time.Now())
		return true
	},
	close:  (*swModel).closeNewPicker,
	isOpen: func(m swModel) bool { return m.creating },
	setArg: func(m *swModel, arg string) { m.createInput = arg; m.refilter() },
	key:    swModel.newPickKey,
	rows:   swModel.morphNewRows,
	footer: func(m swModel) string {
		if m.newPick.accountsFocus {
			return m.newPickFooter()
		}
		s := "type to filter · ↑↓ select · enter create"
		if m.claude.Multi() {
			s += " · tab account"
		}
		return s + " · ⌫ back · esc cancel"
	},
}

// swDeferMorph is the defer, blocker and sleep prompts', Defer until…'s
// time selector included: the prompt under the morph (palOpenPrompt) edits
// its own text and keeps its completions, and its enter is the one the
// prompt always had (deferKey).
var swDeferMorph = swMorphOps{
	open: func(m *swModel, mo *swMorph) bool {
		m.palOpenPrompt(mo.act)
		return m.deferring
	},
	close:  (*swModel).closeDeferPrompt,
	isOpen: func(m swModel) bool { return m.deferring },
	// With the time selector open the argument is its reason: the time is
	// the arrows'.
	argOf: func(m swModel) string {
		if m.deferUntil.open {
			return m.deferUntil.reason
		}
		return m.deferInput
	},
	key: func(m swModel, msg tea.KeyMsg) (swModel, tea.Cmd) {
		next, cmd := m.deferKey(msg)
		return next.(swModel), cmd
	},
	status: swModel.morphDeferStatus,
	rows:   swModel.morphDeferRows,
	footer: swModel.deferFooter,
}

// swSleeperMorph is a morph over the sleepers, the argument narrowing
// them: Wake's, whose enter opens that sleeper's wake prompt, and
// Forget's, whose enter asks on the status line (forgetAskFor).
func swSleeperMorph(title, verb string) swMorphOps {
	return swMorphOps{
		title: title,
		open: func(m *swModel, mo *swMorph) bool {
			for i, s := range m.morphSleepers("") {
				if s.Name == mo.act.arg {
					mo.sel = i
				}
			}
			return true
		},
		close:  func(*swModel) {},
		isOpen: func(m swModel) bool { return m.pal.morph != nil },
		setArg: func(m *swModel, _ string) { m.pal.morph.sel = 0 },
		key:    swModel.morphSleeperKey,
		rows:   swModel.morphSleeperRows,
		footer: func(swModel) string {
			return "type to filter · ↑↓ select · enter " + verb + " · ⌫ back · esc cancel"
		},
	}
}

// swMorphs reports whether an action of kind k takes an argument, so
// completes into a morph rather than running.
func swMorphs(k switcherActionKind) bool {
	_, ok := swMorphTable[k]
	return ok
}

// palMorphable reports whether palette row it completes into a morph. An
// event row ("Emit @deploy") already names its event, so Enter emits it:
// only the bare Emit action asks for one.
func palMorphable(it switcherItem) bool {
	if !it.isAction || !swMorphs(it.act.kind) {
		return false
	}
	return it.act.kind != swActEmit || it.act.arg == ""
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

// palComplete opens a's morph: the picker or prompt under it, and the
// search line given over to its argument. When that cannot open (one
// launch at a time, as the keys were; a session gone) the palette just
// clears, keeping the reason on its error line.
func (m *swModel) palComplete(a switcherAction) {
	ops := swMorphTable[a.kind]
	mo := &swMorph{act: a, typed: m.pal.query}
	if !ops.open(m, mo) {
		m.palClear()
		return
	}
	p := m.pal
	m.pal = swPalette{target: p.target, panel: p.panel, savedQuery: p.savedQuery, savedKey: p.savedKey, morph: mo}
	if ops.argOf != nil {
		mo.arg = ops.argOf(*m)
	}
}

// palUncomplete takes the morph back: the picker or prompt closes, and the
// query is what was typed to complete it, as if typed up to the space.
func (m *swModel) palUncomplete() {
	mo := m.pal.morph
	if mo == nil {
		return
	}
	swMorphTable[mo.act.kind].close(m)
	m.pal.morph = nil
	m.palSetQuery(mo.typed)
}

// morphOpen reports whether the picker or prompt under the morph is still
// open: a launch closes it, and the morph goes with it.
func (m swModel) morphOpen() bool {
	if m.pal.morph == nil {
		return false
	}
	return swMorphTable[m.pal.morph.act.kind].isOpen(m)
}

// morphSetArg puts arg on the search line and in the state under it.
func (m *swModel) morphSetArg(arg string) {
	m.pal.morph.arg = arg
	swMorphTable[m.pal.morph.act.kind].setArg(m, arg)
}

// morphKey is a key while a morph is open. Esc and ctrl+c close it, and ⌫
// on an empty argument takes it back. Then a morph that edits its argument
// takes text and ⌫, and every other key is the kind's own (swMorphOps.key):
// arrows, Enter, and on New, tab through the accounts; a prompt under the
// morph has every key.
func (m swModel) morphKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	m.pal.err = ""
	// A copy, so the edits below never reach a model already handed back.
	mo := *m.pal.morph
	m.pal.morph = &mo
	ops := swMorphTable[mo.act.kind]
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		ops.close(&m)
		m.pal = swPalette{}
		return m, nil
	case tea.KeyBackspace, tea.KeyDelete:
		// Stamped as paletteKey stamps it, so a held ⌫ that runs on past
		// the uncomplete and empties the query still never leaves.
		m.palBSAt = m.palNow()
		if mo.arg == "" {
			m.palUncomplete()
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

// morphTitle names the morph on the status line.
func (m swModel) morphTitle() string {
	mo := m.pal.morph
	if t := swMorphTable[mo.act.kind].title; t != "" {
		return t
	}
	return strings.TrimRight(mo.act.label, "…")
}

// morphStatus is the status line in a morph: "<title> › <arg>▏".
func (m swModel) morphStatus() string {
	if f := swMorphTable[m.pal.morph.act.kind].status; f != nil {
		if s := f(m); s != "" {
			return s
		}
	}
	return m.morphTitle() + " › " + m.pal.morph.arg + "▏"
}

// morphFooter is the footer's key legend in a morph.
func (m swModel) morphFooter() string {
	return swMorphTable[m.pal.morph.act.kind].footer(m)
}

// morphRows is the morph's list in at most h lines at width w (h <= 0 for
// no cap): the picker's rows, drawn in the list area rather than a box.
func (m swModel) morphRows(w, h int) []string {
	return swMorphTable[m.pal.morph.act.kind].rows(m, w, h)
}

// swMorphWindow is the [first, last) of n rows that h lines show, holding
// the cursor (h <= 0 for all of them).
func swMorphWindow(n, cursor, h int) (first, last int) {
	if h <= 0 || n <= h {
		return 0, n
	}
	first = max(cursor-h+1, 0)
	return first, first + h
}

// swMorphRow draws one row of a morph's list, the highlighted one with ▸.
func swMorphRow(text string, selected bool, w int) string {
	if selected {
		return swHighlightRow(ansi.Truncate("▸ "+text, w, "…"), w)
	}
	return ansi.Truncate("  "+text, w, "…")
}

// morphNewRows is the New picker's account line (multi-account) and its
// projects, or its account choices while `N` has the focus there.
func (m swModel) morphNewRows(w, h int) []string {
	now := time.Now()
	var out []string
	if l := m.newPickAccountLine(now); l != "" {
		out = append(out, l)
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
// them that holds the cursor. No digit before each: digits are text here.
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

// morphDeferStatus is the status line of a prompt under a morph: the
// argument, then what the prompt says after it (that it links, the time it
// waits for, on an empty line how to complete it), or the time selector in
// its place; and why a sleep was refused.
func (m swModel) morphDeferStatus() string {
	s := m.morphTitle() + " › "
	switch {
	case m.deferUntil.open:
		s += m.deferUntil.view(time.Now())
	case m.deferClearing:
		s += m.deferInput + "▏"
	default:
		_, link, ev := deferSubmit(m.deferInput, m.deferName, fleetFromSnapshot(m.snap.Sessions), time.Now())
		s += withPresetHints(m.deferInput+"▏"+promptHints(m.deferInput, link.set() || ev.set()), m.deferInput, m.deferPresets)
	}
	if m.sleepRefused != "" {
		s += swDeferStyle.Render(" · can't sleep: " + m.sleepRefused)
	}
	return s
}

// morphDeferRows is the prompt's completions (session names, then
// @events) that what is typed so far begins, the one Tab has put on the
// line highlighted. What unblocked a session, and the time selector, have
// none.
func (m swModel) morphDeferRows(w, h int) []string {
	switch {
	case m.deferUntil.open:
		return []string{swFaint.Render("due " + untilIn(m.deferUntil.at, time.Now()))}
	case m.deferClearing:
		return []string{swFaint.Render("what unblocked it, in your words")}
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
		return []string{swFaint.Render("no completions · enter takes the text as typed")}
	}
	cursor := -1
	if m.deferComplete.cycling {
		cursor = m.deferComplete.idx
	}
	first, last := swMorphWindow(len(matches), max(cursor, 0), h)
	var out []string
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
	list := m.morphSleepers(m.pal.morph.arg)
	if msg.Type != tea.KeyEnter {
		m.morphMove(msg, len(list))
		return m, nil
	}
	if m.pal.morph.sel >= len(list) {
		return m, nil
	}
	name, kind := list[m.pal.morph.sel].Name, m.pal.morph.act.kind
	m.palClear()
	if kind == swActForget {
		m.forgetAskFor(name)
	} else {
		m.palOpenPrompt(switcherAction{kind: swActWake, arg: name})
	}
	return m, nil
}

// morphMove is ↑↓ (tab, ctrl+p/n) over a morph's own list of n rows.
func (m *swModel) morphMove(msg tea.KeyMsg, n int) {
	d := 0
	switch msg.Type {
	case tea.KeyUp, tea.KeyShiftTab, tea.KeyCtrlP:
		d = -1
	case tea.KeyDown, tea.KeyTab, tea.KeyCtrlN:
		d = 1
	}
	if d != 0 && n > 0 {
		m.pal.morph.sel = ((m.pal.morph.sel+d)%n + n) % n
	}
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
	sel := m.pal.morph.sel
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
	items := m.morphEvents()
	if msg.Type != tea.KeyEnter {
		m.morphMove(msg, len(items))
		return m, nil
	}
	if m.pal.morph.sel >= len(items) {
		return m, nil
	}
	return m.palRun(items[m.pal.morph.sel])
}

// morphEmitRows is Emit's list, drawn as the palette draws its rows.
func (m swModel) morphEmitRows(w, h int) []string {
	items := m.morphEvents()
	if len(items) == 0 {
		return []string{swStatusStyle.Render("type an event name")}
	}
	sel := m.pal.morph.sel
	first, last := swMorphWindow(len(items), sel, h)
	var out []string
	for i := first; i < last; i++ {
		out = append(out, palRenderAction(items[i].act, i == sel, w))
	}
	return out
}
