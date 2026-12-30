package main

import "slices"

// The lobby's palette: whatever the user types in the lobby narrows one list
// of sessions and actions, the way the Cmd+S popup's does (switcherpalette.go
// matches and ranks for both). With nothing typed the lobby draws its whole
// list; with a query, the rows it matches and the matching actions below
// them (swfilter.go).
//
// The per-session actions act on the row the cursor was on when the query
// went from empty to typed (swPalette.target), not on the highlight: typing
// moves the highlight to the best match, which is often another session.

// swPalette is the palette's state on the lobby model.
type swPalette struct {
	query string
	// sel is the highlighted row, an index into palItems; selKey is that
	// row's switcherItem.key, so a snapshot can find it again.
	sel    int
	selKey string
	// target is the session the per-session actions act on: the lobby's
	// selected row when the query went from empty to non-empty.
	target string
	// panel is the session whose → action list is showing, "" for the main
	// list. savedQuery and savedKey are the main list's query and highlight,
	// restored when the panel closes.
	panel      string
	savedQuery string
	savedKey   string
	// morph is the action whose dialog is open over the search or the →
	// list, which keep their query and highlight.
	morph *swMorph
	// err is why the last key was refused, shown until the next: in the
	// open dialog, else on the status line, as the popup's errLine was. A
	// run that fails later is swModel.runErr.
	err string
}

// active reports whether the palette is in use: a query typed, or a → list
// or a morph's dialog open.
func (p swPalette) active() bool { return p.query != "" || p.panel != "" || p.morph != nil }

// palCtx is the lobby's switcherCtx: the lobby is live by definition.
func (m swModel) palCtx() switcherCtx {
	var sleepers []string
	for _, s := range m.snap.Sessions {
		if s.Sleeping {
			sleepers = append(sleepers, s.Name)
		}
	}
	return switcherCtx{live: true, stayArmed: m.stayArmed, sleepers: sleepers, clipboard: m.clipboard}
}

// palSession is the listed session called name, a sleeper included.
func (m swModel) palSession(name string) (swSession, bool) {
	return m.snap.session(name)
}

// palTarget is the session the per-session actions act on.
func (m swModel) palTarget() (swSession, bool) {
	if m.pal.target == "" {
		return swSession{}, false
	}
	return m.palSession(m.pal.target)
}

// palActions lists what the palette can do, in the order equal matches are
// shown: the popup's actions, less the ones that only made sense from
// outside the lobby. A sleeping target has no head and no tmux session: its
// actions are its Wake row, which the sleepers' rows already hold, taking
// the `s` the lobby's key on a sleeper was, and editing its recorded
// blocker (`S`).
func (m swModel) palActions() []switcherAction {
	c := m.palCtx()
	// The restore strip's choices come first: while it shows, its letters
	// are its own, as they were before every key was text.
	out := m.palRestoreActions()
	// Back leads the popup's own actions, as it led the popup's, matched on
	// its verb: typing the origin's name already finds its row.
	if m.arrivedFrom != "" {
		out = append(out, switcherAction{kind: swActBack, label: "Back to " + m.arrivedFrom,
			match: []string{"Back to previous session", "return"}})
	}
	out = append(out, switcherNewActions()...)
	out = append(out, m.palVoiceActions()...)
	s, ok := m.palTarget()
	if ok && !s.Sleeping {
		out = append(out, c.currentActions(s, switcherWhoNamed(s.Name))...)
	}
	if ok && s.Sleeping {
		out = append(out, switcherAct(s, swActSleepEdit, "S", "Edit "+s.Name+"'s sleep blocker…", "reason", "sleeping"))
	}
	// The bare Wake and Forget list the sleepers (swmorph.go); each
	// sleeper's own rows go straight to it. The bare ones lead, so "wake"
	// and "forget" find them first and a space opens them.
	if len(c.sleepers) > 0 {
		out = append(out, switcherAction{kind: swActWake, label: "Wake a sleeper…", match: []string{"Wake a sleeper", "sleeping"}})
	}
	for _, a := range c.wakeActions() {
		if ok && s.Sleeping && a.arg == s.Name {
			a.keys = "s"
		}
		out = append(out, a)
	}
	if len(c.sleepers) > 0 {
		out = append(out, switcherAction{kind: swActForget, label: "Forget a sleeper…", match: []string{"Forget a sleeper", "forget"}})
	}
	out = append(out, m.palForgetActions(s, ok)...)
	// Emit's dialog lists the known events (swmorph.go); a query naming one
	// ("@deploy") still finds its own row (palItems).
	out = append(out, switcherAction{kind: swActEmit, label: "Emit @event…", match: []string{"Emit @event", "emit", "event"}})
	out = append(out, switcherLobbyActions()...)
	out = append(out, switcherConductAction(conductOn(conductMode(m.standby, m.cond.phase))))
	return append(out, m.palViewActions()...)
}

// palForgetActions is one Forget row per sleeper, answering to X: the
// target's first when it is a sleeper, so X on a sleeper's row asks about
// that one (swForgetMorph).
func (m swModel) palForgetActions(target swSession, ok bool) []switcherAction {
	var out []switcherAction
	for _, n := range m.palCtx().sleepers {
		label := "Forget " + n + "…"
		a := switcherAction{kind: swActForget, label: label, arg: n, keys: "X", match: []string{label, "forget"}}
		if ok && target.Sleeping && n == target.Name {
			out = append([]switcherAction{a}, out...)
		} else {
			out = append(out, a)
		}
	}
	return out
}

// palViewActions are the lobby's own former keys: the view toggles, help,
// quit and restart. The toggles are worded for the way they flip.
func (m swModel) palViewActions() []switcherAction {
	// Read with the palette cleared, as the toggle will run: while it is
	// active the list area holds its rows, not the fleet's (listRows).
	plain := m
	plain.pal = swPalette{}
	preview := "Hide preview"
	if plain.previewOff() {
		preview = "Show preview"
	}
	compact := "Compact list"
	if m.compact {
		compact = "Full list"
	}
	return []switcherAction{
		{kind: swActPreview, label: preview, keys: "v", match: []string{preview, "preview"}},
		{kind: swActCompact, label: compact, keys: "c", match: []string{compact, "compact", "list"}},
		{kind: swActHelp, label: "Help", keys: "?", match: []string{"Help", "help", "keys"}},
		{kind: swActQuit, label: "Quit switchboard", keys: "q", match: []string{"Quit switchboard", "quit", "exit"}, wordOnly: true},
		{kind: swActReload, label: "Restart switchboard", keys: "R", match: []string{"Restart switchboard", "reload"}, wordOnly: true},
	}
}

// palRestoreActions are the reboot restore strip's choices while it shows
// and waits for one: restore all (r), pick (s), dismiss (x). A finished
// restore that left something offers a retry (r) and the dismiss.
func (m swModel) palRestoreActions() []switcherAction {
	o := m.restore
	if o == nil || o.busy || o.picking {
		return nil
	}
	dismiss := switcherAction{kind: swActRestoreDismiss, label: "Dismiss restore", keys: "x", match: []string{"Dismiss restore", "dismiss"}}
	if o.total > 0 {
		if len(o.left()) == 0 {
			return []switcherAction{dismiss}
		}
		return []switcherAction{
			{kind: swActRestoreRetry, label: "Retry restore", keys: "r", match: []string{"Retry restore", "retry", "restore"}},
			dismiss,
		}
	}
	return []switcherAction{
		{kind: swActRestoreAll, label: "Restore all", keys: "r", match: []string{"Restore all", "restore"}},
		{kind: swActRestorePick, label: "Restore…", keys: "s", match: []string{"Restore…", "restore", "select", "pick"}},
		dismiss,
	}
}

// palItems is the palette's list: the → panel's when one is open, else the
// matching sessions in lobby order and then the matching actions. Nil with
// no query, when the lobby draws its whole list.
func (m swModel) palItems() []switcherItem {
	if m.pal.panel != "" {
		s, ok := m.palSession(m.pal.panel)
		if !ok {
			return nil
		}
		// A sleeper has no head and no tmux session: Wake is all it takes.
		acts := []switcherAction{switcherAct(s, swActWake, "s", "Wake…", "sleeping")}
		if !s.Sleeping {
			acts = m.palCtx().sessionActions(s)
		}
		return switcherPanelList(acts, m.pal.query)
	}
	if m.pal.query == "" {
		return nil
	}
	// Event rows only once the query names one ("@dep", "em dep"): a bare
	// "emit" or "@" finds the Emit action, whose dialog lists them all.
	var events []swEvent
	if rest, ok := switcherEventQuery(m.pal.query); ok && rest != "" {
		events = m.palEvents()
	}
	return switcherList(swFilteredFleet(m.snap.Sessions, m.pal.query), m.pal.query, m.palActions(), events)
}

// palEvents is the known events and their waiters: the live defers the poll
// listed, the sleepers' records and the event log. Read only when the query
// asks for events.
func (m swModel) palEvents() []swEvent {
	recs := make([]sleepRecord, 0, len(m.sleepers))
	for _, r := range m.sleepers {
		recs = append(recs, r)
	}
	var logged map[string]eventEntry
	if m.events != nil {
		logged, _ = m.events.Latest()
	}
	return switcherEventsOf(m.palDefers, recs, logged)
}

// palSetQuery replaces the query and puts the highlight on its best match.
// The first key typed into an empty query freezes the lobby's selected row
// as the target; emptying the query lets it go.
func (m *swModel) palSetQuery(q string) {
	if m.pal.panel == "" {
		switch {
		case q == "":
			m.pal.target = ""
		case m.pal.query == "":
			m.pal.target = ""
			if m.sel >= 0 && m.sel < len(m.snap.Sessions) {
				m.pal.target = m.snap.Sessions[m.sel].Name
			}
		}
	}
	m.pal.query = q
	m.palHome()
}

// palHome puts the highlight on the best match. The lobby is no session, so
// none is skipped.
func (m *swModel) palHome() {
	items := m.palItems()
	m.pal.sel, m.pal.selKey = switcherBest(items, ""), ""
	if m.pal.sel < len(items) {
		m.pal.selKey = items[m.pal.sel].key()
	}
}

// palReselect keeps the highlight on its row across a snapshot, or falls
// back to the best match when the row is gone; so does an open morph's. A
// panel whose session is gone closes, back to the main list as it was, and
// says so, but not while it is being transferred, nor in a dialog opened from
// it: that says so itself on Enter, and has notes of its own (dialogNote).
func (m *swModel) palReselect() {
	if m.pal.morph != nil {
		m.morphReselect()
	}
	if m.pal.panel != "" {
		if _, ok := m.palSession(m.pal.panel); !ok {
			moving := slices.ContainsFunc(m.transfers, func(t inFlightTransfer) bool { return t.Source == m.pal.panel })
			if m.pal.morph == nil && !moving {
				m.pal.err = m.pal.panel + " is gone"
			}
			m.pal.panel, m.pal.query, m.pal.selKey = "", m.pal.savedQuery, m.pal.savedKey
			if m.pal.query == "" {
				m.pal.target = ""
			}
		}
	}
	for i, it := range m.palItems() {
		if it.key() == m.pal.selKey {
			m.pal.sel = i
			return
		}
	}
	m.palHome()
}
