package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// palTestModel is the lobby with rows named names, the cursor on the first.
func palTestModel(names ...string) swModel {
	m := swTestModel()
	m.snap.Sessions = swRows(names...)
	m.sel = 0
	return m
}

func palTitles(m swModel) []string {
	var out []string
	for _, it := range m.palItems() {
		out = append(out, it.title())
	}
	return out
}

// palSelected is the highlighted palette row's title, "" for none.
func palSelected(m swModel) string {
	if items := m.palItems(); m.pal.sel >= 0 && m.pal.sel < len(items) {
		return items[m.pal.sel].title()
	}
	return ""
}

func palSelectRow(m *swModel, name string) {
	for i, s := range m.snap.Sessions {
		if s.Name == name {
			m.sel = i
			return
		}
	}
}

// The palette lists and ranks as the popup did: sessions, then actions,
// the best match highlighted.
func TestPaletteItemsMatchPopup(t *testing.T) {
	// "n": no session matches, New session is picked by its key.
	m := palTestModel("c", "a", "b")
	m.palSetQuery("n")
	if got := palSelected(m); got != "New session" {
		t.Errorf("n: selected %q, want New session (%v)", got, palTitles(m))
	}
	for _, it := range m.palItems() {
		if !it.isAction {
			t.Errorf("n: session row %q listed", it.title())
		}
	}
	// Both groups, sessions first, and a whole word beats a name's prefix.
	m = palTestModel("c", "newton", "a")
	m.palSetQuery("new")
	items := m.palItems()
	if len(items) == 0 || items[0].isAction || items[0].sess.Name != "newton" {
		t.Fatalf("new: items %v, want newton first", palTitles(m))
	}
	seenAction := false
	for _, it := range items {
		if it.isAction {
			seenAction = true
		} else if seenAction {
			t.Errorf("new: session %q after an action", it.title())
		}
	}
	if got := palSelected(m); got != "New session" {
		t.Errorf("new: selected %q, want New session", got)
	}
	// The ranking fix carries over: every prefix of New session lands on it.
	for _, q := range []string{"n", "ne", "new", "new s"} {
		m := palTestModel("c", "a")
		m.palSetQuery(q)
		if got := palSelected(m); got != "New session" {
			t.Errorf("%q: selected %q, want New session", q, got)
		}
	}
	// A PR number finds its session ahead of everything.
	m = swTestModel()
	m.snap.Sessions = swPRRows()
	m.palSetQuery("311")
	if got := palSelected(m); got != "billing-service" {
		t.Errorf("311: selected %q, want billing-service", got)
	}
	// Sessions come in lobby order among equals, not last-attached order.
	m = palTestModel("zeta-1", "alpha-1", "mid-1")
	m.palSetQuery("1")
	var sess []string
	for _, it := range m.palItems() {
		if !it.isAction {
			sess = append(sess, it.sess.Name)
		}
	}
	if strings.Join(sess, ",") != "zeta-1,alpha-1,mid-1" {
		t.Errorf("1: sessions %v, want lobby order", sess)
	}
}

// The popup's action list, minus Open switchboard; Next, Restart and the
// conduct toggle always, the toggle worded from the lobby's own mode.
func TestPaletteActions(t *testing.T) {
	m := palTestModel("c", "a")
	m.palSetQuery("x")
	var got []string
	for _, a := range m.palActions() {
		got = append(got, a.label)
	}
	for _, want := range []string{"New session", "New session — choose account", "Reopen a closed session",
		"Next waiting session", "Restart all heads", "Pause conducting"} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	for _, l := range got {
		if l == "Open switchboard" || strings.HasPrefix(l, "Back to") {
			t.Errorf("%q offered in the lobby", l)
		}
	}
	m.standby = true
	found := false
	for _, a := range m.palActions() {
		if a.kind == swActConduct {
			found = a.label == "Resume conducting"
		}
	}
	if !found {
		t.Error("standby: want Resume conducting")
	}
}

// The per-session actions act on the row the cursor was on when typing
// began, and say so; moving the lobby's cursor afterwards changes nothing.
func TestPaletteTargetFrozenAtFirstKey(t *testing.T) {
	m := palTestModel("api", "remix-3", "web")
	palSelectRow(&m, "remix-3")
	m.palSetQuery("d")
	items := m.palItems()
	top := items[m.pal.sel]
	if !top.isAction || top.act.kind != swActDefer || top.act.arg != "remix-3" || top.act.label != "Defer remix-3…" {
		t.Fatalf("d: top %+v, want Defer remix-3…", top.act)
	}
	palSelectRow(&m, "web")
	m.palSetQuery("de")
	if s, ok := m.palTarget(); !ok || s.Name != "remix-3" {
		t.Errorf("target after moving the cursor = %q %v, want remix-3", s.Name, ok)
	}
	m.palSetQuery("")
	if m.pal.target != "" {
		t.Errorf("empty query keeps target %q", m.pal.target)
	}
	// The next first key freezes the row the cursor is on now.
	m.palSetQuery("d")
	if s, _ := m.palTarget(); s.Name != "web" {
		t.Errorf("new target %q, want web", s.Name)
	}
}

// A sleeper has no head and no tmux session: Wake is all it takes.
func TestPaletteTargetSleeper(t *testing.T) {
	m := swSleeperModel()
	m.palSetQuery("w")
	if s, ok := m.palTarget(); !ok || s.Name != "nap" {
		t.Fatalf("target %q %v, want nap", s.Name, ok)
	}
	wake := false
	for _, a := range m.palActions() {
		switch a.kind {
		case swActDefer, swActPriority, swActStay:
			t.Errorf("sleeper offered %q", a.label)
		case swActWake:
			wake = wake || a.arg == "nap"
		}
	}
	if !wake {
		t.Error("no Wake nap…")
	}
}

// A snapshot keeps the highlighted row when it is still listed, and falls
// back to the best match when it is gone.
func TestPaletteReselectAfterFleetChange(t *testing.T) {
	m := palTestModel("beejax-1", "beejax-2", "beejax-3")
	m.palSetQuery("beejax")
	for i, it := range m.palItems() {
		if it.title() == "beejax-2" {
			m.pal.sel, m.pal.selKey = i, it.key()
		}
	}
	apply := func(m swModel, names ...string) swModel {
		snap := m.snap
		snap.Sessions = swRows(names...)
		next, _ := m.Update(swSnapshotMsg{snap: snap, at: time.Now()})
		return next.(swModel)
	}
	m = apply(m, "beejax-0", "beejax-1", "beejax-2", "beejax-3")
	if got := palSelected(m); got != "beejax-2" {
		t.Errorf("kept row: selected %q, want beejax-2", got)
	}
	m = apply(m, "beejax-1", "beejax-3")
	items := m.palItems()
	if m.pal.sel >= len(items) {
		t.Fatalf("sel %d past %d items", m.pal.sel, len(items))
	}
	if want := switcherBest(items, ""); m.pal.sel != want {
		t.Errorf("sel %d, want the best match %d (%v)", m.pal.sel, want, palTitles(m))
	}
}

// An empty query lists nothing: the lobby draws its own list.
func TestPaletteEmptyQueryNoItems(t *testing.T) {
	m := palTestModel("c", "a")
	if m.pal.active() || m.palItems() != nil {
		t.Errorf("fresh: active %v items %v", m.pal.active(), palTitles(m))
	}
	m.palSetQuery("a")
	m.palSetQuery("")
	if m.pal.active() || m.palItems() != nil {
		t.Errorf("cleared: active %v items %v", m.pal.active(), palTitles(m))
	}
}

// Emit rows come from the defers the lobby's poll lists.
func TestPaletteEmitEvents(t *testing.T) {
	m := palTestModel("api", "web")
	m.palDefers = []liveDefer{{name: "api", mark: "1", event: "beejax-roll"}}
	// A bare @ finds Emit, whose morph lists the events (swmorph.go).
	m.palSetQuery("@")
	if got := palSelected(m); got != "Emit @event…" {
		t.Fatalf("@: selected %q (%v)", got, palTitles(m))
	}
	m.palSetQuery("@b")
	if got := palSelected(m); got != "Emit @beejax-roll" {
		t.Fatalf("@b: selected %q (%v)", got, palTitles(m))
	}
	if h := m.palItems()[m.pal.sel].act.hint; h != "releases api" {
		t.Errorf("hint %q", h)
	}
}

// The lobby's poll lists each session's defer mark and event, and reads the
// armed stays.
func TestLobbyPollListsDefers(t *testing.T) {
	p := parseLobbyPoll("R\t\nE\tapi\t1\tbeejax-roll\nE\tweb\t\t\nS\tapi\nZ\n")
	want := []liveDefer{{name: "api", mark: "1", event: "beejax-roll"}, {name: "web"}}
	if !slices.Equal(p.defers, want) {
		t.Errorf("defers %+v, want %+v", p.defers, want)
	}
	args := strings.Join(lobbyPollArgs("", "beat"), " ")
	if !strings.Contains(args, lobbyTagDefer+"#{session_name}\t#{"+deferOption+"}\t#{"+deferEventOption+"}") {
		t.Errorf("poll does not list defers: %s", args)
	}
	if strings.Index(args, lobbyTagDefer) > strings.Index(args, "-F "+lobbyTagEnd) {
		t.Error("defer listing after the end marker")
	}
}

// A → panel lists its session's actions, filtered by the query; when its
// session leaves the fleet the main list comes back as it was.
func TestPalettePanel(t *testing.T) {
	m := palTestModel("api", "web")
	m.snap.Sessions[1].HeadPane = "%2"
	m.pal.savedQuery = "we"
	m.pal.panel = "web"
	if !m.pal.active() {
		t.Fatal("panel open: not active")
	}
	var got []string
	for _, it := range m.palItems() {
		got = append(got, it.act.label)
	}
	if want := labels(m.palCtx().sessionActions(m.snap.Sessions[1])); !slices.Equal(got, want) {
		t.Errorf("panel %v, want %v", got, want)
	}
	m.pal.query = "wrap"
	if items := m.palItems(); len(items) != 1 || items[0].act.kind != swActWrap {
		t.Errorf("wrap: %v", palTitles(m))
	}
	m.snap.Sessions = m.snap.Sessions[:1]
	m.palReselect()
	if m.pal.panel != "" || m.pal.query != "we" {
		t.Errorf("gone: panel %q query %q, want the main list back", m.pal.panel, m.pal.query)
	}
}
