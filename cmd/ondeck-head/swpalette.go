package main

// The lobby's palette: whatever the user types in the lobby narrows one list
// of sessions and actions, the way the Cmd+S popup's does (switcherpalette.go
// matches and ranks for both). With nothing typed the lobby draws its own
// list; with a query, the palette's list takes its place.
//
// The per-session actions act on the row the cursor was on when the query
// went from empty to typed (swPalette.target), not on the highlight: once
// the user types, the highlight is on an action row.

// swMorph is an argument-taking action completed on the search line, whose
// own list the rest of the line filters. Nil while none is.
type swMorph struct{}

// swPalette is the palette's state on the lobby model.
type swPalette struct {
	query string
	// typed is whether anything was typed since the query was last empty,
	// for the ⌫-leaves rule: ⌫ on an empty query leaves only when nothing
	// was.
	typed bool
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
	savedTyped bool
	morph      *swMorph
	// err is the last failed run's reason, shown on the status line until
	// the next key, as the popup's errLine was.
	err string
}

// active reports whether the palette, not the lobby's own list, has the
// list area.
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
	out := switcherNewActions()
	s, ok := m.palTarget()
	if ok && !s.Sleeping {
		out = append(out, c.currentActions(s, switcherWhoNamed(s.Name))...)
	}
	if ok && s.Sleeping {
		out = append(out, switcherAct(s, swActSleepEdit, "S", "Edit "+s.Name+"'s sleep blocker…", "reason", "sleeping"))
	}
	for _, a := range c.wakeActions() {
		if ok && s.Sleeping && a.arg == s.Name {
			a.keys = "s"
		}
		out = append(out, a)
	}
	out = append(out, switcherLobbyActions()...)
	return append(out, switcherConductAction(conductOn(conductMode(m.standby, m.cond.phase))))
}

// palItems is the palette's list: the → panel's when one is open, else the
// matching sessions in lobby order and then the matching actions. Nil with
// no query, when the lobby draws its own list.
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
	var events []swEvent
	if _, ok := switcherEventQuery(m.pal.query); ok {
		events = m.palEvents()
	}
	return switcherList(switcherFilter(m.snap.Sessions, m.pal.query), m.pal.query, m.palActions(), events)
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
	m.pal.query, m.pal.typed = q, true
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
// back to the best match when the row is gone. A panel whose session is
// gone closes, back to the main list as it was.
func (m *swModel) palReselect() {
	if m.pal.panel != "" {
		if _, ok := m.palSession(m.pal.panel); !ok {
			m.pal.panel, m.pal.query, m.pal.typed, m.pal.selKey = "", m.pal.savedQuery, m.pal.savedTyped, m.pal.savedKey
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
