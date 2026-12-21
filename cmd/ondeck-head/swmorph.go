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
}

// swMorphs reports whether an action of kind k takes an argument, so
// completes into a morph rather than running.
func swMorphs(k switcherActionKind) bool {
	switch k {
	case swActNew, swActNewAccounts, swActReopen, swActEmit, swActWake,
		swActDefer, swActDeferEdit, swActDeferToday, swActDeferAt,
		swActSleep, swActSleepEdit, swActForget:
		return true
	}
	return false
}

// swMorphBuilt is the morphing kinds whose morph is built so far; the rest
// still run as they did until theirs is.
func swMorphBuilt(k switcherActionKind) bool {
	switch k {
	case swActNew, swActNewAccounts, swActReopen:
		return true
	}
	return false
}

// palMorphable reports whether palette row it completes into a morph.
func palMorphable(it switcherItem) bool {
	return it.isAction && swMorphs(it.act.kind) && swMorphBuilt(it.act.kind)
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
// search line given over to its argument. One launch at a time, as the
// keys were: while one is in flight the palette just clears.
func (m *swModel) palComplete(a switcherAction) {
	now := time.Now()
	switch a.kind {
	case swActNew, swActNewAccounts:
		if m.createBusy {
			m.palClear()
			return
		}
		m.openNewPicker(a.kind == swActNewAccounts, now)
	case swActReopen:
		if m.createBusy {
			m.palClear()
			return
		}
		m.openReopenPicker(now)
	default:
		return
	}
	m.pal = swPalette{target: m.pal.target, morph: &swMorph{act: a}}
}

// palUncomplete takes the morph back: the picker or prompt closes, and the
// query is the label's first word, as if typed up to the space.
func (m *swModel) palUncomplete() {
	mo := m.pal.morph
	if mo == nil {
		return
	}
	m.morphCloseUnder()
	m.pal.morph = nil
	m.palSetQuery(strings.ToLower(swLabelWord(mo.act.label)))
}

// morphCloseUnder closes the picker or prompt under the morph.
func (m *swModel) morphCloseUnder() {
	switch m.pal.morph.act.kind {
	case swActNew, swActNewAccounts:
		m.closeNewPicker()
	case swActReopen:
		m.reopen = nil
	}
}

// morphOpen reports whether the picker or prompt under the morph is still
// open: a launch closes it, and the morph goes with it.
func (m swModel) morphOpen() bool {
	if m.pal.morph == nil {
		return false
	}
	switch m.pal.morph.act.kind {
	case swActNew, swActNewAccounts:
		return m.creating
	case swActReopen:
		return m.reopen != nil
	}
	return false
}

// morphSetArg puts arg on the search line and in the filter under it.
func (m *swModel) morphSetArg(arg string) {
	m.pal.morph.arg = arg
	switch m.pal.morph.act.kind {
	case swActNew, swActNewAccounts:
		m.createInput = arg
		m.refilter()
	case swActReopen:
		m.reopen.query = arg
		m.reopen.cursor = 0
	}
}

// morphKey is a key while a morph is open. Text and ⌫ edit the argument;
// every other key is the underlying handler's (newPickKey, reopenKey):
// arrows, Enter, and on New, tab through the accounts.
func (m swModel) morphKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	m.pal.err = ""
	if msg.Type == tea.KeyRunes && !msg.Alt && string(msg.Runes) == " " {
		msg = tea.KeyMsg{Type: tea.KeySpace, Runes: msg.Runes}
	}
	mo := m.pal.morph
	switch msg.Type {
	case tea.KeyEsc:
		m.morphCloseUnder()
		m.pal = swPalette{}
		return m, nil
	case tea.KeyBackspace, tea.KeyDelete:
		// Stamped as paletteKey stamps it, so a held ⌫ that runs on past
		// the uncomplete and empties the query still never leaves.
		m.palBSAt = m.palNow()
		r := []rune(mo.arg)
		if len(r) == 0 {
			m.palUncomplete()
			return m, nil
		}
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
	var cmd tea.Cmd
	switch mo.act.kind {
	case swActNew, swActNewAccounts:
		m, cmd = m.newPickKey(msg)
	case swActReopen:
		m, cmd = m.reopenKey(msg)
	}
	if !m.morphOpen() {
		m.palClear()
	}
	return m, cmd
}

// morphStatus is the status line in a morph: "<label> › <arg>▏".
func (m swModel) morphStatus() string {
	return m.pal.morph.act.label + " › " + m.pal.morph.arg + "▏"
}

// morphFooter is the footer's key legend in a morph.
func (m swModel) morphFooter() string {
	switch m.pal.morph.act.kind {
	case swActNew, swActNewAccounts:
		if m.newPick.accountsFocus {
			return m.newPickFooter()
		}
		s := "type to filter · ↑↓ select · enter create"
		if m.claude.Multi() {
			s += " · tab account"
		}
		return s + " · ⌫ back · esc cancel"
	}
	return "type to filter · ↑↓ select · enter reopen · ⌫ back · esc cancel"
}

// morphRows is the morph's list in at most h lines at width w (h <= 0 for
// no cap): the picker's rows, drawn in the list area rather than a box.
func (m swModel) morphRows(w, h int) []string {
	switch m.pal.morph.act.kind {
	case swActNew, swActNewAccounts:
		return m.morphNewRows(w, h)
	case swActReopen:
		return m.morphReopenRows(w, h)
	}
	return nil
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
	first, last := 0, len(recs)
	if h > 0 && last > h {
		first = max(p.cursor-h+1, 0)
		last = first + h
	}
	var out []string
	for i := first; i < last; i++ {
		t := ansi.Truncate("  "+swReopenRecText(recs[i], now), w, "…")
		if i == p.cursor {
			t = swHighlightRow(ansi.Truncate("▸ "+swReopenRecText(recs[i], now), w, "…"), w)
		}
		out = append(out, t)
	}
	return out
}
