package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The lobby's new-session picker (`n`, `N`), drawn as a dialog
// (swNewMorph). It used to be a bare text prompt: type a path or zoxide
// query, enter. Now it lists the same projects the phone remote's New picker
// does (listRemoteProjects over launch.project_dirs), filters them as you
// type, and, when more than one Claude account is configured, lets you choose which account the session
// runs on — the reason it exists: with the default account at its usage
// limit, the only way to start a session on another one used to be a shell.
// It does not start one on a maxed account by accident: ←→ skip those,
// launching on one takes a second Enter, and every launch is logged
// (launchLogf) with what the picker knew.
//
// m.creating still means "the picker is open" and m.createInput is still the
// typed text (now the filter), so every gate that holds off the conductor and
// the poll-driven restart while the prompt is open keeps working unchanged.
// When the filter matches no project, enter falls back to the old behaviour
// and hands the typed text to the launcher as a query, so a path,
// a project outside the roots or a zoxide query still works.

// swNewPicker is the picker's own state; the zero value is a closed picker.
type swNewPicker struct {
	// projects is the listing, read once when the picker opens (a quick dir
	// scan, but still filesystem work that has no business in every
	// keystroke). matches indexes into it in display order for the current
	// filter; cursor indexes into matches.
	projects []remoteProject
	matches  []int
	cursor   int
	// account is the chosen account, "" for "project default": no -a flag,
	// so the launcher picks the project's claude_account or
	// claude.default_account exactly as on the command line.
	account string
	// why records, at open, why account was preselected (the default was
	// maxed, or it is the least used). It drives the note after the account,
	// shown while the choice is still preselected, the one made at open.
	why         preselectWhy
	preselected string
	// source is how account was chosen, for the launch log: "preselect",
	// "arrows" or "list" (`N`).
	source string
	// maxedAsk is set by an Enter that would launch on a maxed account,
	// askAccount: the dialog says so, and the next Enter launches, if it
	// comes swEnterGap or more after the last one (enterQuiet). Any other
	// key withdraws it (update).
	maxedAsk   bool
	askAccount string
	// openMeters is meterSummary when the picker opened, for the launch log.
	openMeters string
	// accountsFocus is `N`'s first step: the account list has the keys
	// until enter picks one. acctCursor indexes swNewPickChoices.
	accountsFocus bool
	acctCursor    int
}

// The colon is outside accountNameRE. Never send this picker value to -a.
const codexChoice = ":codex"

// swNewPickChoices is the account cycle: "" (project default) and then every
// configured account, in ClaudeConfig.Names order.
func swNewPickChoices(cc ClaudeConfig) []string {
	choices := []string{""}
	if cc.Multi() {
		choices = append(choices, cc.Names()...)
	}
	return append(choices, codexChoice)
}

// swFilterProjects returns the indexes of projects whose name contains query
// (case-insensitive), name-prefix matches first, then the rest, each run in
// listing order so the result is deterministic and grouped as the listing
// is. An empty (or blank) query matches every project, in listing order.
func swFilterProjects(projects []remoteProject, query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	var prefix, other []int
	for i, p := range projects {
		n := strings.ToLower(p.Name)
		switch {
		case q == "" || strings.HasPrefix(n, q):
			prefix = append(prefix, i)
		case strings.Contains(n, q):
			other = append(other, i)
		}
	}
	return append(prefix, other...)
}

// swGroupMatches reorders matches so each folder's projects are together:
// folders in the order their first match appears, projects in their order
// within it. The first match stays first, so the best match still leads.
func swGroupMatches(projects []remoteProject, matches []int) []int {
	var order []string
	byGroup := map[string][]int{}
	for _, i := range matches {
		g := projects[i].Group
		if _, ok := byGroup[g]; !ok {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], i)
	}
	var out []int
	for _, g := range order {
		out = append(out, byGroup[g]...)
	}
	return out
}

// swAccountMaxed reports whether an account's meters say it is at its limit
// (rateLimitsMaxed on its cached rate limits). Unknown meters (no readable
// cache) are not maxed — we cannot say, and refusing to pick an account on
// no evidence would be worse.
func swAccountMaxed(a *swAccountMeters, now time.Time) bool {
	return a != nil && rateLimitsMaxed(a.rateLimits, a.rateOK, now)
}

// rateLimitsMaxed is the maxed rule on raw rate-limit facts: the five-hour or
// the weekly window at 100% and not yet reset. It is the same per-window test
// (exhaustedWindow) the prepaid-credit gauges use to decide a budget is
// spent; per-model weekly rows are left out, since one model's cap does not
// stop a session from starting. ok false (no readable cache) is not maxed.
// The lobby (from its meters) and the phone remote (from the facts the lobby
// publishes) both decide through this, so they agree on what "maxed" means.
func rateLimitsMaxed(rl RateLimits, ok bool, now time.Time) bool {
	return ok && (exhaustedWindow(rl.FiveHour, now) || exhaustedWindow(rl.SevenDay, now))
}

// acctMeterState is what the preselect rule needs to know about one account.
type acctMeterState int

const (
	acctUnknown acctMeterState = iota // no readable rate-limit cache
	acctFree                          // meters read, not maxed
	acctMaxed                         // meters read, at a limit
)

// acctStateOf folds rate-limit facts into an acctMeterState.
func acctStateOf(rl RateLimits, ok bool, now time.Time) acctMeterState {
	switch {
	case !ok:
		return acctUnknown
	case rateLimitsMaxed(rl, ok, now):
		return acctMaxed
	}
	return acctFree
}

// preselectWhy says why a picker preselected what it did, for the note
// beside the account line.
type preselectWhy int

const (
	preselectNone         preselectWhy = iota // nothing worth a note
	preselectDefaultMaxed                     // project mode: the default is maxed
	preselectLeastUsed                        // least_used mode: not the default
)

// preselectAccount is the account a new-session picker starts on, shared by
// the lobby's picker and the phone remote's so the two can't drift.
// In least_used mode it is leastUsedAccount, with preselectLeastUsed when
// that is not the default account.
// In project mode it is normally "" (the project default). When cc's default
// account is maxed it is the first other account (in cc.Names order) known
// not to be maxed, else the first whose meters are unknown, else still "" --
// there is nothing better to offer -- with preselectDefaultMaxed for the
// "(default maxed)" note. Single-account configs never preselect: there is
// no other account to move to.
func preselectAccount(cc ClaudeConfig, meter func(name string) acctMeter) (account string, why preselectWhy) {
	if !cc.Multi() {
		return "", preselectNone
	}
	def := cc.Default()
	if cc.LeastUsed() {
		best := leastUsedAccount(cc, meter)
		if best != def {
			return best, preselectLeastUsed
		}
		return best, preselectNone
	}
	if meter(def).State != acctMaxed {
		return "", preselectNone
	}
	unknown := ""
	for _, n := range cc.Names() {
		if n == def {
			continue
		}
		switch meter(n).State {
		case acctFree:
			return n, preselectDefaultMaxed
		case acctUnknown:
			if unknown == "" {
				unknown = n
			}
		}
	}
	return unknown, preselectDefaultMaxed
}

// swPreselectAccount is preselectAccount over the lobby's own meters.
func (m *swModel) swPreselectAccount(now time.Time) (account string, why preselectWhy) {
	return preselectAccount(m.claude, m.acctMeters(now))
}

// acctMeters is the lobby's own meters as account ranking reads them.
func (m *swModel) acctMeters(now time.Time) func(name string) acctMeter {
	return func(n string) acctMeter {
		a := m.meters(n)
		if a == nil {
			return acctMeter{}
		}
		return acctMeterOf(a.rateLimits, a.rateOK, now)
	}
}

// resolvePick is the account a launch of choice in dir would run on, by the
// launcher's rules (resolveAccount), and whether it is maxed. With dir ""
// (not known, or not worth reading its project file for) the project default
// is the configured one. note is the launcher's complaint about a project
// account it cannot use, "" when it has none.
func (m swModel) resolvePick(choice, dir string, now time.Time) (account string, maxed bool, note string) {
	if choice == codexChoice {
		return choice, false, ""
	}
	meter := m.acctMeters(now)
	account = choice
	if account == "" && m.claude.LeastUsed() {
		account = leastUsedAccount(m.claude, meter)
	}
	if account == "" && dir != "" {
		var said strings.Builder
		account = projectAccountFor(m.claude, dir, &said)
		note = strings.TrimSpace(strings.TrimPrefix(said.String(), "ondeck: "))
	}
	if account == "" {
		account = m.claude.Default()
	}
	return account, meter(account).State == acctMaxed, note
}

// meterSummary is every account's state and its 5h and weekly used percent,
// as account ranking counts them, for the launch log.
func (m swModel) meterSummary(now time.Time) string {
	var out []string
	for _, n := range m.claude.Names() {
		state := "free"
		switch m.acctMeters(now)(n).State {
		case acctUnknown:
			out = append(out, n+":unknown")
			continue
		case acctMaxed:
			state = "maxed"
		}
		rl := m.meters(n).rateLimits
		out = append(out, fmt.Sprintf("%s:%s 5h=%d wk=%d", n, state,
			acctWindowPct(rl.FiveHour, now), acctWindowPct(rl.SevenDay, now)))
	}
	return strings.Join(out, ", ")
}

// openNewPicker opens the picker: `n` with accountsFirst false, `N` with it
// true (in single-account mode `N` is just `n`, there is nothing to choose).
// The project listing is read here, once.
func (m *swModel) openNewPicker(accountsFirst bool, now time.Time) {
	m.creating = true
	m.createInput = ""
	m.createErr = ""
	m.createErrReopen = false
	p := swNewPicker{projects: listRemoteProjects(m.projectDirs)}
	p.account, p.why = m.swPreselectAccount(now)
	p.preselected, p.source = p.account, "preselect"
	p.openMeters = m.meterSummary(now)
	if accountsFirst && m.claude.Multi() {
		p.accountsFocus = true
		// Start on the preselection, so enter alone takes the suggestion.
		for i, c := range swNewPickChoices(m.claude) {
			if c == p.account {
				p.acctCursor = i
			}
		}
	}
	p.matches = swGroupMatches(p.projects, swFilterProjects(p.projects, ""))
	m.newPick = p
}

// closeNewPicker leaves the picker, resetting it so the next one starts clean.
func (m *swModel) closeNewPicker() {
	m.creating = false
	m.createInput = ""
	m.newPick = swNewPicker{}
}

// refilter recomputes the matches for the current input and puts the
// highlight back on the best one: a changed filter makes the old position
// meaningless.
func (m *swModel) refilter() {
	m.newPick.matches = swGroupMatches(m.newPick.projects, swFilterProjects(m.newPick.projects, m.createInput))
	m.newPick.cursor = 0
}

// cycleAccount moves the account choice by step through swNewPickChoices,
// wrapping between Claude and ChatGPT even with one Claude account. With
// more it skips the maxed ones, and "" when that comes to one (a project's
// own claude_account is not read here, only at Enter). ChatGPT never is, so
// with every account maxed it ends there.
func (m *swModel) cycleAccount(step int) {
	now := time.Now()
	choices := swNewPickChoices(m.claude)
	i := 0
	for j, c := range choices {
		if c == m.newPick.account {
			i = j
		}
	}
	for range choices {
		i = (i + step + len(choices)) % len(choices)
		if _, maxed, _ := m.resolvePick(choices[i], "", now); !maxed || !m.claude.Multi() {
			m.newPick.account, m.newPick.source = choices[i], "arrows"
			return
		}
	}
}

// completeProject puts the highlighted project's name in the filter; when it
// is already there, it moves the highlight by step (wrapping) and puts that
// one in. The matches stay those of the text as typed, so repeated tabs walk
// them, and enter launches the highlighted one even if another folder has a
// project of the same name.
func (m *swModel) completeProject(step int) {
	p := &m.newPick
	n := len(p.matches)
	if n == 0 {
		return
	}
	if m.createInput == p.projects[p.matches[p.cursor]].Name {
		p.cursor = (p.cursor + step + n) % n
	}
	m.createInput = p.projects[p.matches[p.cursor]].Name
}

// newPickKey is a key while the picker is open.
func (m swModel) newPickKey(msg tea.KeyMsg) (swModel, tea.Cmd) {
	p := &m.newPick
	key := msg.String()
	if key == "esc" || key == "ctrl+c" {
		m.closeNewPicker()
		return m, nil
	}
	if p.accountsFocus {
		n := len(swNewPickChoices(m.claude))
		switch key {
		case "up", "ctrl+p", "k", "shift+tab":
			p.acctCursor = (p.acctCursor - 1 + n) % n
		case "down", "ctrl+n", "j", "tab":
			p.acctCursor = (p.acctCursor + 1) % n
		case "enter":
			p.account = swNewPickChoices(m.claude)[p.acctCursor]
			p.source = "list"
			p.accountsFocus = false
		}
		return m, nil
	}
	switch key {
	case "enter":
		if p.maxedAsk && !m.enterQuiet {
			// A double tap or a held Enter is not an answer to a warning
			// nobody has read yet.
			return m, nil
		}
		target, dir := "", ""
		if len(p.matches) > 0 {
			target = p.projects[p.matches[p.cursor]].Path
			dir = target
		} else {
			// Nothing listed matches: the old prompt's behaviour, the typed
			// text resolved by the launcher (a path, a zoxide query, a
			// project outside the roots).
			target = strings.TrimSpace(m.createInput)
			d := expandTilde(target)
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				dir = d
			}
		}
		if target == "" {
			m.closeNewPicker()
			return m, nil
		}
		now := time.Now()
		account := p.account
		resolved, maxed, note := m.resolvePick(account, dir, now)
		// A yes is to the account it was asked about: the automatic choice
		// can move to another maxed one in between.
		if maxed && (!p.maxedAsk || p.askAccount != resolved) {
			p.maxedAsk, p.askAccount = true, resolved
			return m, nil
		}
		logged := resolved
		switch {
		case account != "":
		case m.claude.LeastUsed():
			// Named, so the launcher cannot pick another than the one
			// checked here.
			account = resolved
		case m.claude.Multi() && dir == "":
			// The launcher finds the project, and the account it names.
			logged = "(launcher)"
		}
		m.logLaunch(target, logged, note, maxed, now)
		if note != "" {
			m.undeferNote = note
		}
		m.closeNewPicker()
		m.claimClient()
		m.createBusy = true
		m.createErr = ""
		m.createErrReopen = false
		return m, swCreateCmd(target, account)
	case "up", "ctrl+p":
		if p.cursor > 0 {
			p.cursor--
		}
	case "down", "ctrl+n":
		if p.cursor < len(p.matches)-1 {
			p.cursor++
		}
	case "tab":
		m.completeProject(1)
	case "shift+tab":
		m.completeProject(-1)
	case "right":
		m.cycleAccount(1)
	case "left":
		m.cycleAccount(-1)
	case "backspace":
		if r := []rune(m.createInput); len(r) > 0 {
			m.createInput = string(r[:len(r)-1])
			m.refilter()
		}
	default:
		// Only literal text lands in the filter — navigation chords and
		// function keys are ignored rather than typed. Space is its own key
		// type in Bubble Tea, and a zoxide query can legitimately contain
		// one, so j, k, q and space are all just text here.
		switch {
		case msg.Type == tea.KeyRunes && !msg.Alt:
			m.createInput += string(msg.Runes)
			m.refilter()
		case msg.Type == tea.KeySpace:
			m.createInput += " "
			m.refilter()
		}
	}
	return m, nil
}

// logLaunch writes the launch log's line for the launch the open picker is
// about to make on target. resolved is the account it runs on, "(launcher)"
// when only the launcher can tell; note is resolvePick's, why resolved is not
// the account the project names; confirmed is whether a maxed warning was
// answered.
func (m swModel) logLaunch(target, resolved, note string, confirmed bool, now time.Time) {
	p := m.newPick
	// Parentheses are outside accountNameRE, so "" cannot read as a name.
	chosen := func(account string) string {
		switch {
		case account != "":
			return account
		case m.claude.LeastUsed():
			return "(auto)"
		}
		return "(default)"
	}
	if note != "" {
		note = fmt.Sprintf(" note=%q", note)
	}
	launchLogf("account=%s resolved=%s source=%s preselected=%s confirmed=%t target=%q open=[%s] launch=[%s]%s",
		chosen(p.account), resolved, p.source, chosen(p.preselected), confirmed, target, p.openMeters, m.meterSummary(now), note)
}

// swWindowPct is a window's used percent as the picker shows it: 0 once the
// window has reset, since the cached figure then describes a spent window,
// not the one the new session would draw on.
func swWindowPct(w Window, now time.Time) int {
	if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) {
		return 0
	}
	return w.UsedPercent
}

// accountUsage is the short usage text after an account's badge: the same
// five-hour and weekly figures the meter rows draw, "maxed" when
// swAccountMaxed says so, "no meters" when its cache is unreadable.
func (m swModel) accountUsage(name string, now time.Time) string {
	a := m.meters(name)
	if a == nil || !a.rateOK {
		return "no meters"
	}
	fh := fmt.Sprintf("5h %d%%", swWindowPct(a.rateLimits.FiveHour, now))
	if fiveHourOff(a.rateLimits) {
		fh = "5h off"
	}
	s := fmt.Sprintf("%s · wk %d%%", fh, swWindowPct(a.rateLimits.SevenDay, now))
	if swAccountMaxed(a, now) {
		s += " · maxed"
	}
	return s
}

// accountChoiceText renders one account choice: "project default", or the
// account's colour badge and usage.
func (m swModel) accountChoiceText(name string, now time.Time) string {
	if name == codexChoice {
		return "ChatGPT"
	}
	if name == "" {
		if !m.claude.Multi() {
			return "Claude"
		}
		if m.claude.LeastUsed() {
			return "auto (least used)"
		}
		return "project default"
	}
	return "Claude " + accountBadge(m.claude.Label(name), m.usageColor(name, now)) + swStatusStyle.Render(m.accountUsage(name, now))
}

// newPickAccountLine shows the selected provider and any Claude usage, and
// beside the preselected account why it was.
func (m swModel) newPickAccountLine(now time.Time) string {
	line := "account: " + m.accountChoiceText(m.newPick.account, now)
	if m.newPick.account != m.newPick.preselected {
		return line
	}
	switch m.newPick.why {
	case preselectDefaultMaxed:
		line += swWaitStyle.Render("  (default maxed)")
	case preselectLeastUsed:
		line += swWaitStyle.Render("  (least used)")
	}
	return line
}

// swPickWindow is the [start, end) slice of n rows to draw in rows lines
// with cursor visible: the cursor centred where it can be, clamped at the
// ends. Stateless, so View needs no scroll offset kept in step with Update.
func swPickWindow(n, rows, cursor int) (start, end int) {
	if n <= rows {
		return 0, n
	}
	start = min(max(0, cursor-rows/2), n-rows)
	return start, start + rows
}

// swPickLine is one line of the picker's project list: a folder heading
// (match < 0) or the project at matches[match].
type swPickLine struct {
	group string
	match int
}

// swPickList lays matches (grouped by swGroupMatches) out under their folder
// headings, and returns the line the cursor is on.
func swPickList(projects []remoteProject, matches []int, cursor int) (list []swPickLine, at int) {
	for k, i := range matches {
		g := projects[i].Group
		if k == 0 || g != projects[matches[k-1]].Group {
			list = append(list, swPickLine{g, -1})
		}
		if k == cursor {
			at = len(list)
		}
		list = append(list, swPickLine{g, k})
	}
	return list, at
}

const swNoProjectsText = "no projects under launch.project_dirs: type a path or zoxide query"

// newPickRows is the picker's list, at most rows lines: the account choices
// while they have the focus, else the matching projects or why there are none.
func (m swModel) newPickRows(rows, inner int, now time.Time) []string {
	p := m.newPick
	row := func(on bool, text string) string {
		if !on {
			return "  " + text
		}
		return swHighlightRow(ansi.Truncate("▸ "+text, inner, "…"), inner)
	}
	var lines []string
	if p.accountsFocus {
		choices := swNewPickChoices(m.claude)
		start, end := swPickWindow(len(choices), rows, p.acctCursor)
		for i := start; i < end; i++ {
			lines = append(lines, row(i == p.acctCursor, m.accountChoiceText(choices[i], now)))
		}
		return lines
	}
	switch {
	case len(p.projects) == 0:
		return []string{swStatusStyle.Render(swNoProjectsText)}
	case len(p.matches) == 0:
		return []string{swStatusStyle.Render("no match — enter launches this as a query")}
	}
	list, at := swPickList(p.projects, p.matches, p.cursor)
	start, end := 0, len(list)
	moreRow := false
	if len(list) > rows {
		// One row goes to the "more" line, as the fleet list does, unless
		// there is only room for the cursor's own row.
		moreRow = rows > 1
		if moreRow {
			rows--
		}
		start, end = swPickWindow(len(list), rows, at)
	}
	shown := append([]swPickLine(nil), list[start:end]...)
	if shown[0].match >= 0 && start != at {
		// The window opens partway through a folder: its heading takes the
		// first row, so every project on screen is under its folder's name.
		shown[0] = swPickLine{shown[0].group, -1}
	}
	first, last := -1, -1
	for _, l := range shown {
		if l.match < 0 {
			head := "── " + l.group + " "
			head += strings.Repeat("─", max(inner-ansi.StringWidth(head), 0))
			lines = append(lines, swStatusStyle.Render(head))
			continue
		}
		if first < 0 {
			first = l.match
		}
		last = l.match
		name := p.projects[p.matches[l.match]].Name
		if l.match == p.cursor {
			name = swTitleStyle.Render(name)
		}
		lines = append(lines, row(l.match == p.cursor, name))
	}
	if moreRow {
		lines = append(lines, swStatusStyle.Render(swMoreText(first, len(p.matches)-1-last)))
	}
	return lines
}

// newPickFooter is the key hints while the picker is open. ←→ cycle the
// Claude accounts and ChatGPT even with one account.
func (m swModel) newPickFooter() string {
	if m.newPick.accountsFocus {
		return "enter choose · esc back · ↑↓ account"
	}
	return "enter create · esc back · ↑↓ select · tab complete · ←→ account"
}
