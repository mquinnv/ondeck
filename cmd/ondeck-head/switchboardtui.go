package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// The switchboard's Bubble Tea shell: a full-screen fleet list that runs the
// poll/conduct loop. All decisions live in the conductor; this file only
// schedules polls, renders, and executes the returned action.

const swPollInterval = time.Second

// Lobby row column widths. Every row lays line 1 out on this fixed grid so the
// columns stack instead of drifting with each session's name, state string,
// and age. Fields wider than their column are truncated rather than allowed to
// push the grid.
//
// The topic sits second, immediately after the name, because it is the field
// the lobby is read FOR: name says which session, topic says what it is doing,
// and the two belong side by side. It used to trail the row, which put four
// columns of secondary data between the eye and the answer and made the topic
// the first thing a narrow pane clipped away. Everything after it — state,
// age, context, model — is what you check AFTER you have found the session you
// meant.
const (
	swNameColW = 24
	// swTopicColW is the topic's own domain bound, not a guess: sess.Topic is
	// the tmux window name, which tabtitle.go already clamps to
	// tabTitleMaxRunes before it is ever set. A well-formed topic therefore
	// arrives inside this column and never truncates here. (Runes are not
	// cells, so swCell still truncates by display width for CJK — a guard
	// that ASCII topics never reach.)
	swTopicColW = tabTitleMaxRunes
	// The action emoji and a space lead the state word, so the column is that
	// much wider than the word alone needs. "Tool:AskUserQuestion" and friends
	// still get clipped here.
	swStateColW = emojiCellW + 1 + 14
	swAgeColW   = 6 // widest formatDuration output in practice ("23h59m")
	swCtxBarW   = 5
	swCtxColW   = swCtxBarW + 5 // bar + " 100%"
	swModelColW = 13            // widest shortModel output ("sonnet 4.5 1M")

	// swTopicColMinW is the narrowest the topic column will squeeze to before
	// it stops yielding and lets clipLine take the right-hand columns
	// instead. Below this a topic is more ellipsis than word.
	swTopicColMinW = 14

	// swInlineReasonMinW is the least room worth cutting a defer reason to in
	// the compact list. Below this it is a stray ellipsis, not a reason.
	swInlineReasonMinW = 8

	// swRowChromeW is line 1's width with the topic column removed: the
	// leading space, the marker and badge cells (each plus a space), and every
	// fixed column after the topic, separators included. swTopicW subtracts it
	// from the pane width to see what the topic can afford.
	swRowChromeW = 1 + (swGutterW + 1) + (emojiCellW + 1) + swNameColW + 1 + 1 + swStateColW + swAgeColW + 2 + swCtxColW + 1 + swModelColW
)

// swTopicW is the topic column's width for one render — swTopicColW when the
// pane can afford it, less when it cannot. Every row in a render gets the same
// answer (it depends only on the pane width and reserve), so the grid holds
// either way.
//
// reserve is extra chrome to hold room for beyond swRowChromeW — the DEFER
// badge's width when any listed session is deferred, 0 otherwise. Without
// this, swTopicColW was sized to exactly fill the pane before the badge was
// appended, so clipLine (the final width guard) truncated the badge away on
// any pane not wide enough to spare its width for free; reserving it here
// means every row's topic column shrinks by the same amount, badge or no
// badge on that particular row, and the grid still holds.
//
// Shrink-only, deliberately: sess.Topic is already clamped to
// tabTitleMaxRunes upstream, so a wider column would buy trailing blanks
// rather than more topic. Yielding matters in the other direction — moving the
// topic to the second column put the context meters and the model at the right
// edge, and without this a lobby under swRowChromeW+swTopicColW cells would
// lose the meters entirely to make room for a topic that is mostly padding.
func swTopicW(width, reserve int) int {
	if width <= 0 {
		return swTopicColW
	}
	switch avail := width - swRowChromeW - reserve; {
	case avail >= swTopicColW:
		return swTopicColW
	case avail < swTopicColMinW:
		return swTopicColMinW
	default:
		return avail
	}
}

// swPad right-pads s to w display cells, measuring with lipgloss so ANSI
// styling and wide runes are counted correctly. Content wider than w is
// returned unchanged — callers truncate first when the column must hold.
func swPad(s string, w int) string {
	if n := w - lipgloss.Width(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}

// swFitTreePrefix splits the name column between a row's tree prefix and its
// name, returning the prefix to draw and the cells left for the name. The
// prefix grows 2 cells per level and nothing bounds a family's depth, so past
// swNameColW-1 cells it loses its LEADING cells: the glyphs nearest the name
// (the row's own tee or elbow) are the ones that say where it hangs, and the
// name always keeps at least one cell, so the columns after it never shear.
func swFitTreePrefix(prefix string) (string, int) {
	if over := lipgloss.Width(prefix) - (swNameColW - 1); over > 0 {
		prefix = ansi.TruncateLeft(prefix, over, "")
	}
	return prefix, swNameColW - lipgloss.Width(prefix)
}

// swCell renders text as a fixed-width column cell: truncated to w, styled,
// then padded to w. The padding is applied outside the style so a cell's
// color (or a reverse highlight) stops at the text rather than smearing
// across the gap to the next column. An empty text yields a blank cell of the
// same width, keeping the columns to its right aligned.
func swCell(text string, w int, st lipgloss.Style, right bool) string {
	if text == "" {
		return strings.Repeat(" ", w)
	}
	// Truncate by display width, not rune count: a cell of wide (CJK) runes
	// clipped to w RUNES can still measure past w CELLS, overrunning the
	// column and pushing every column after it.
	text = ansi.Truncate(text, w, "…")
	pad := ""
	if n := w - lipgloss.Width(text); n > 0 {
		pad = strings.Repeat(" ", n)
	}
	if right {
		return pad + st.Render(text)
	}
	return st.Render(text) + pad
}

type swTickMsg time.Time

type swSnapshotMsg struct {
	snap swSnapshot
	err  error
	// Account rate limits ride along on every poll, tmux error or not: the
	// meters are about the account, not the fleet, so a wedged tmux should
	// not blank them. Keyed by account name; each account read lands in
	// exactly one of the two maps.
	at    time.Time
	rl    map[string]RateLimits
	rlErr map[string]error
	// conductReq is the raw @claudemux_conduct_request value — a head's space
	// key asking for a mode flip. Like the meters it survives a fleet-listing
	// error: standby is a local flag, and a wedged tmux is no reason to drop a
	// key the user pressed.
	conductReq string
	// theme is the lobby's client's #{client_theme} ("light", "dark", or ""
	// when tmux cannot tell), read every poll so a system appearance switch
	// reaches the adaptive colours without a restart (see swApplyTheme).
	theme string
	// sleepers are the sleep records on disk and liveIDs each live session's
	// claude session id (from the pane map), read alongside the listings so
	// Update can merge them (mergeSleepers). Left empty on a listing error.
	sleepers []sleepRecord
	liveIDs  map[string]string
	// transfers are the transfers running now. They survive a listing error:
	// the records are files, and the clients they name are still waiting.
	transfers []inFlightTransfer
	// defers are each live session's defer mark and event, and stayArmed
	// the head panes with a stay armed: the palette's Emit and stay rows.
	// Left empty on a listing error.
	defers    []liveDefer
	stayArmed map[string]bool
	// beat is whether the poll's batch wrote the conduct heartbeat, and
	// beatMode the mode it wrote (see lobbyPollArgs).
	beat     bool
	beatMode string
}

// The foreground-only colors below are adaptive: the dark value is the
// bright ANSI 256 color, the light value the same hue darker, so it reads on
// white (4.5:1). Where a web page has a light color for the same meaning, the
// light value is that one.
var (
	swTitleStyle   = lipgloss.NewStyle().Bold(true)
	swWaitStyle    = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Dark: "214", Light: "#9A4D00"})
	swBusyStyle    = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Dark: "39", Light: "#0969da"})
	swUnknownStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	swSelStyle     = lipgloss.NewStyle().Reverse(true)
	// swSelRowBG is the bar laid under the whole selected row, so the cursor
	// reads across every column and not just the name. It is a background,
	// not a reverse: the cells after the name keep their own colors (orange
	// waiting, blue busy, the context bar's thresholds), which a reverse would
	// turn into a patchwork of colored blocks. Adaptive because one grey cannot
	// be a subtle-but-visible bar on both a dark and a light theme.
	swSelRowBG    = lipgloss.AdaptiveColor{Light: "254", Dark: "237"}
	swStatusStyle = lipgloss.NewStyle().Faint(true)
	// The topic is the field the lobby exists to show: with a fleet of
	// sessions all reporting "Thinking", it is the only thing on the row that
	// says which one you want. It gets weight and nothing else — no
	// Foreground, so it inherits the terminal's default, which is the most
	// prominent color available whichever theme is in use (near white on a
	// dark background, near black on a light one). A hardcoded bright color
	// would emphasize the row on one theme and erase it on the other. This
	// matches the head pane's promptEmphasisStyle and the arrival banner,
	// which has always drawn the topic bold and first.
	swTopicStyle = lipgloss.NewStyle().Bold(true)
	// swPRStyle tints a row's PR number in GitHub's open-PR green, so it reads
	// as a PR reference rather than one more grey column.
	swPRStyle = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Dark: "71", Light: "#1a7f37"})
	// Mode badge and status-line tints: conduct-vs-standby must be readable at
	// a glance from either end of the screen, not inferable from one faint
	// word at the bottom.
	swBadgeConductStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("232")).Background(lipgloss.Color("35"))
	swBadgeStandbyStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("232")).Background(lipgloss.Color("214"))
	swBadgePausedStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("254")).Background(lipgloss.Color("241"))
	swStatusConductStyle = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Dark: "35", Light: "#1a7f37"})
	swStatusStandbyStyle = lipgloss.NewStyle().Foreground(lipgloss.AdaptiveColor{Dark: "214", Light: "#9A4D00"})
)

// swNameStyle picks the style for a session's name cell.
//
// Only the name is tinted. The columns after it — state, age, context, model —
// carry their own meaning in color (orange waiting, blue busy, the context
// bar's thresholds), and tinting the whole row would put the project color in
// direct competition with all of them.
//
// Selection wins outright over the tint rather than compositing with it: the
// highlight has to stay legible against every color a project might pick,
// including one close to the terminal's own foreground.
//
// hex is a tmux user option, so anything at all can be in it. Only a bare
// 6-digit hex is honored — everything else renders plain, because handing junk
// to lipgloss.Color emits a broken escape sequence into the row.
func swNameStyle(hex string, selected bool) lipgloss.Style {
	if selected {
		return swSelStyle
	}
	if !isHex6(hex) {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color("#" + hex))
}

// swHighlightRow lays swSelRowBG under an already-rendered, already-clipped
// row and pads it out to width, so the bar runs edge to edge rather than
// stopping where the row's text does.
//
// The row is a patchwork of styled cells, each ending in an SGR reset that
// would cut a background wrapped around the outside off at the first cell.
// So the background is re-asserted after every reset inside the row; the
// cells' own foregrounds, bold and faint survive because only the background
// is added.
//
// With no color profile (a dumb terminal, tests) the style renders no escape
// at all and the row comes back unpadded and untouched — the name's reverse
// still marks the cursor there.
func swHighlightRow(line string, width int) string {
	const probe = "x"
	open, _, ok := strings.Cut(lipgloss.NewStyle().Background(swSelRowBG).Render(probe), probe)
	if !ok || open == "" {
		return line
	}
	if pad := width - lipgloss.Width(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	line = strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+open)
	line = strings.ReplaceAll(line, "\x1b[m", "\x1b[m"+open)
	return open + line + "\x1b[0m"
}

// swGutterW is the gutter cell's width: one glyph, no emoji.
const swGutterW = 1

// swGutterGlyph is the bar drawn down a family's left edge.
const swGutterGlyph = "▌"

// swGutter renders a row's gutter cell, exactly swGutterW wide: a bar in the
// family root's color on every line of a family's block, blank beside a lone
// session. It is the one thing in the lobby's leftmost column, so the eye
// scanning down that edge sees families as blocks rather than a flat list.
//
// It replaced an attention marker (● waiting, ◆ deferred) that only repeated
// what the state cell and the DEFER badge already say. The one thing only
// the marker told — a waiting session the user snoozed — now greys the state
// cell instead (see the row renderer).
func swGutter(sess swSession) string {
	if !isHex6(sess.FamilyColor) {
		return " "
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color("#" + sess.FamilyColor)).Render(swGutterGlyph)
}

// swStateText is the state cell's text: the action emoji, then the published
// state. An unknown state (a pre-publish head) keeps a blank glyph slot so its
// word starts in the same column as every other row's.
func swStateText(state string) string {
	if k, ok := publishedStateKind(state); ok {
		return stateEmoji(k) + " " + state
	}
	if state == "" {
		state = "unknown"
	}
	return emojiCell("") + " " + state
}

// swModeBadge renders the title-line mode badge. Escorting shows as
// CONDUCTING — it is the active form of it, and the status line below already
// names the escortee.
func swModeBadge(standby bool, phase swPhase) string {
	switch conductMode(standby, phase) {
	case "standby":
		return swBadgeStandbyStyle.Render(" STANDBY ")
	case "paused":
		return swBadgePausedStyle.Render(" PAUSED ")
	}
	return swBadgeConductStyle.Render(" CONDUCTING ")
}

// swAccountMeters is one account's budget meters, same source and shape as
// the head's: the rate-limits cache our `statusline` subcommand writes (or
// abtop's older file, while ours does not exist yet) re-read on every poll,
// plus the recent five-hour samples that feed the "empty in X" burn-rate ETA.
// rateLimitsPath is re-resolved on every tick while it holds that fallback —
// see refreshedRateLimitsPath.
//
// usageCachePath, modelWindows and usageQuietUntil mirror the head's: the
// per-model weekly rows come from the account's usage cache, refreshed by
// whichever pane's loop finds it stale first. Empty rows whenever that path
// is unavailable or broken, which must never affect the gauges above.
type swAccountMeters struct {
	rateLimitsPath  string
	rateLimits      RateLimits
	rateOK          bool
	pctSamples      []pctSample
	claudeConfigDir string
	usageCachePath  string
	modelWindows    []ModelWindow
	credits         PrepaidCredits
	creditsLoading  bool
	creditCheckedAt time.Time
	usageQuietUntil time.Time
}

type swModel struct {
	selfPane string
	snap     swSnapshot
	cond     conductor
	sel      int
	width    int
	height   int
	lastErr  string
	// accountWarn is the one-line account warning (dir links, shared logins)
	// from accountCheckCmd, which a multi-account lobby re-runs every
	// accountRecheckInterval; it shares the tmux error row and yields to a
	// live tmux error.
	accountWarn string
	accountDirs map[string]string
	// claude is the `claude:` block, read once at startup: which accounts
	// get meter rows and badges. The zero value is the implicit single
	// account.
	claude ClaudeConfig
	// The embedded meters are the default account's — the only account in
	// single mode, so a lobby without a `claude:` block keeps exactly the
	// state it always had. others holds every other configured account's,
	// keyed by name; nil in single mode.
	swAccountMeters
	others      map[string]*swAccountMeters
	helpVisible bool
	helpOffset  int
	// conductReq is the last head-requested toggle this lobby applied, kept as
	// the already-applied marker: the head leaves its request published, so
	// every poll re-reads the same press and only an unseen value may toggle.
	// Empty at startup, which needs no seeding — anything left in the option
	// from before this lobby existed is stale by then (see parseConductRequest).
	conductReq string
	// nextReq is the client "Next waiting session" asked to move on, "" when
	// none is pending: set by the palette, carried out where the conductor
	// steps, on the fresh snapshot (applyNextRequest).
	nextReq string
	// standby stops all conducting (space toggles it): the lobby keeps
	// showing live states but the conductor is never stepped, so the user
	// can sit and look at the fleet without being dispatched.
	standby bool
	// The preview of the selected session's claude pane. previewPane records
	// which pane previewOut came from; previewInFlight serializes captures so
	// a slow tmux cannot queue them up behind each other.
	previewPane     string
	previewOut      string
	previewErr      bool
	previewInFlight bool
	// previewHidden is the v toggle: no box and no captures, so the whole
	// pane below the chrome goes to the fleet list.
	previewHidden bool
	// previewPinned keeps the box open while it crowds the fleet. Without it
	// the box closes on its own whenever showing it would push sessions out of
	// sight (see previewOffFor); v on a box closed that way pins it open.
	// followSelection clears the pin once the fleet fits again.
	previewPinned bool
	// compact is the c toggle: one line a session, no detail lines. It is
	// remembered in compactPath (see swcompact.go); "" remembers nothing.
	compact     bool
	compactPath string
	// scroll is the index of the first session the list renders. It only
	// moves when the selection would otherwise leave the visible window (see
	// swListWindow), so j/k inside the window never shifts the rows under the
	// cursor.
	scroll int
	// New-session picker (`n`/`N`, swnewpicker.go): creating means the
	// picker's dialog is open with its filter as the input, where every
	// printable key is a literal character of createInput. newPick is the
	// picker's listing, highlight and account choice. createBusy marks a
	// launch in flight (one at a time); createErr keeps the last failed
	// launch's reason on the status line until the next attempt.
	creating    bool
	createInput string
	createBusy  bool
	createErr   string
	// reopenBusy marks the launch in flight as a reopen (u picker), and
	// createErrReopen that createErr holds a complete failure line, not to be
	// prefixed (a reopen's or the voice conductor's); voiceBusy marks it as
	// the voice conductor's start (swvoicestart.go). All only change the
	// wording.
	reopenBusy      bool
	voiceBusy       bool
	createErrReopen bool
	newPick         swNewPicker
	// reopen is the closed-session picker (`u`, swreopenpicker.go); nil = closed.
	reopen *swReopenPicker
	// transfer is the transfer target picker (the Transfer palette action,
	// swtransfer.go); nil = closed.
	// transferBusy marks the in-flight launch as a transfer (wording only).
	transfer     *swTransferPicker
	transferBusy bool
	// transferClient is the client the lobby's last transfer was told to take
	// along, "" for none and once it has been seen to leave or to stay after
	// transferEnded, when that transfer's result came (transferLeft).
	transferClient string
	transferEnded  time.Time
	// transfers are the transfers running now, whoever started them, as of
	// the last poll: the conductor leaves the clients they name alone
	// (transferHolds) and the status row says what is moving.
	transfers []inFlightTransfer
	// projectDirs are launch.project_dirs, the roots the picker lists, as
	// the phone remote's New picker gets them.
	projectDirs []string
	// Defer input mode (`d` on a row that isn't deferred, or `D` on any row):
	// a dialog collects the blocker, like creating does a query. The
	// name is captured at the keypress, not re-read from the selection on
	// enter — a poll can reorder the list while the user types. The pane is
	// looked up by it on enter: a session slept and woken meanwhile has a new
	// one.
	// deferEditing marks the `D`-on-a-deferred-row case, where the prompt
	// starts pre-filled and is wording-wise an edit rather than a new defer;
	// deferEditValue is that row's mark value ("1" or "wait"), "" for a new
	// defer: enter keeps it, and rewrites only the reason unless the text
	// names a session to relink to. deferComplete is the prompt's Tab cycle
	// (defercomplete.go).
	deferring      bool
	deferInput     string
	deferUntil     untilPicker // the time selector over the prompt, when open
	deferName      string
	deferEditing   bool
	deferEditValue string
	deferComplete  deferCompleter
	// deferClearing marks `d` on a deferred row: the prompt asks what
	// unblocked it, and enter tells the session. deferWas is the blocker
	// recorded when it opened, kept because the snapshot may move on while
	// the user types.
	deferClearing bool
	deferWas      string
	// The same prompt's sleep modes (sleepwakelobby.go). deferSleeping: `s`/`S`
	// on an awake row, enter sleeps it; sleepWait keeps a WAIT mark's wait
	// flag; sleepRefused is why enter was refused (shown in the prompt).
	// deferWaking: `s` on a sleeper, the unblocked prompt, enter wakes it.
	// deferSleeperEdit: `S` on a sleeper, enter rewrites its record.
	deferSleeping    bool
	sleepWait        bool
	sleepRefused     string
	deferWaking      bool
	deferSleeperEdit bool
	// waking names the wakes in flight, so a second wake of the same
	// sleeper is a no-op. pendingWake holds a woken session's note until
	// its prompt can take it.
	waking      map[string]bool
	pendingWake map[string]pendingWake
	// wakeWaiters are the phone's wake requests waiting on a wake in
	// flight, answered together when its swWokeMsg lands (sleepremote.go).
	wakeWaiters map[string][]chan error
	// undeferHoldUntil keeps the conductor from stepping until then — set when
	// an undefer sends text, see undeferHold.
	undeferHoldUntil time.Time
	// undeferNote says an undefer's message could not be delivered and the
	// session is still deferred. Shown on the status line until the next key
	// that is not a dialog's and finds it on screen (statusCovered).
	undeferNote string
	// undeferUnsent is, by session, what the user typed in an Undefer dialog
	// that could not be sent: that session's next one starts with it, until it
	// is sent or the defer goes. A lobby restart drops it: it can last for
	// days, too long to hold one for.
	undeferUnsent map[string]string
	// runErr is why the last palette run failed (palErrMsg), or a transfer
	// whose dialog is gone. It arrives late, when an unrelated dialog may be
	// open, so it is the status line's and never a dialog's, and is kept as
	// undeferNote is; a transfer's that nobody saw in its dialog (runErrUnread)
	// stays until esc or enter, as it may land mid-word. runErrOver is the
	// undeferNote it arrived over, so the status line can put the newer first.
	// Set by setRunErr.
	runErr       string
	runErrUnread bool
	runErrOver   string
	// events reads the named-event log for the blocker prompt's completion
	// and new-event note; nil when the log's path is unknown.
	events *eventLogReader
	// restart records that the user (R) or the binary watcher asked for a
	// re-exec rather than a quit; runSwitchboard checks it after Run
	// returns, mirroring the session head's flow in main().
	restart bool
	// fleetRestarting marks a ctrl+r sweep in flight: every head has been
	// (or is being) sent R, but self hasn't quit yet. Once a sweep is
	// dispatched, the ONLY allowed quit-to-restart path is swFleetRestartMsg's
	// completion — the auto-restart gate must not race the sweep out from
	// under it (a fresh build landing mid-sweep is exactly the situation a
	// fleet restart is usually pressed for), and a second ctrl+r must not
	// fire an overlapping sweep either.
	fleetRestarting bool
	// launchBin mirrors the session head's: the on-disk binary at launch,
	// re-stat'd each poll so a rebuilt lobby re-execs itself. This matters
	// MORE here than in the head — the lobby hosts the conductor, and a
	// stale conductor silently doesn't know newer published states.
	launchBin   binStamp
	launchBinOK bool
	// Reboot restore (swrestore.go). restore is the offer strip, nil when
	// there is none; restoreScanned stops the scan after the first
	// successful snapshot. restoreArchive is archiveRestoreOffer, a field
	// so tests don't touch ~/.claude.
	restore        *swRestoreOffer
	restoreScanned bool
	restoreArchive func(*swRestoreOffer)
	// The web status page (webserver.go). web is the holder every snapshot
	// is published to and headliner the worker poked after it — both nil
	// when web.listen is unset. webAddr is the bound address for the title
	// row; webErr is why the page could not start, kept apart from lastErr
	// because that one is cleared by every successful poll and this one
	// is not a poll's business.
	web       *webFleet
	headliner *webHeadlineWorker
	webAddr   string
	// webPublic is web.cloudflare_access.hostname, shown as a second URL.
	webPublic string
	webErr    string
	// remoteStatus says why the glasses' remote is off although
	// remote.enabled asked for it, or "" (swWeb.remoteStatus). It is asked
	// on every render, so the note clears by itself once a token that was
	// slow to read arrives. Nil when the page is off.
	remoteStatus func() string
	// voiceActing reports whether a voice run or brief is in flight, which a
	// restart would cut off (remoteHub.voiceActing). Nil when the page is off.
	voiceActing func() bool
	// sleepers is the last poll's shown sleep records by session name (not
	// the hidden, colliding ones); the wake keys read it. sleepCollisions
	// names records hidden because a live session now has their name, for
	// the status line.
	sleepers        map[string]sleepRecord
	sleepCollisions []string
	// sleepWatch is the grace machine for each sleeper's linked blocker
	// (sleepwatch.go), by sleeper name. deferAutoNudge is defer.auto_nudge,
	// as the head reads it: whether that watch's wake also types a nudge.
	sleepWatch     map[string]*deferWatch
	deferAutoNudge bool
	// deferPresets is defer.presets: keys in the blocker prompt.
	deferPresets []DeferPreset
	// banner is conductor.banner: which arrival card the conductor shows.
	banner string
	// sleeping names the sleeps in flight (sleepStart), cleared by their
	// sleptMsg or sleepFailedMsg, so a second sleep of the same session
	// cannot race the first.
	sleeping map[string]bool
	// autoWaking names the wakes in flight that the blocker watch started.
	// autoWakeFailed is each sleeper whose auto-wake failed to launch, keyed
	// to the record's SleptAt: the watch leaves it alone until a manual wake,
	// an edit to another event or time, or a new record of that name.
	autoWaking     map[string]bool
	autoWakeFailed map[string]int64
	// wakeSwitching names the wakes in flight that end in a switch of the
	// conductor's client (wakeSwitch): the conductor holds while any is,
	// so it does not move the client just before the wake does.
	wakeSwitching map[string]bool
	// pal is the palette: what the user has typed and what it lists
	// (swpalette.go). palDefers and stayArmed are the last poll's defers and
	// armed stays, for its Emit and stay rows; clipboard is whether Copy PR
	// link can work here.
	pal       swPalette
	palDefers []liveDefer
	// arrivedFrom is the session the conductor's client left to come to
	// the lobby (swArrivedFrom), where Esc, a quiet ⌫ and the Back row
	// return it (backToOrigin). "" once the client leaves the lobby.
	arrivedFrom string
	stayArmed   map[string]bool
	clipboard   bool
	// The palette's side effects: nil means the default
	// (switcherEndRequest, switcherEmit,
	// switcherStayArm, switcherOpenURL, switcherCopy; see palRun), so tests
	// can watch what a run does without tmux.
	endFn  func(pane string, verb endVerb) error
	emitFn func(name string) error
	stayFn func(pane, session string, arm bool) error
	openFn func(url string) error
	copyFn func(text string) error
	// clock is the palette's time source (nil: time.Now), and palBSAt the
	// last ⌫, for the quiet gap a ⌫ on an empty query needs to leave.
	clock   func() time.Time
	palBSAt time.Time
	// enterAt is the last Enter, zero once another key has followed it, and
	// enterQuiet whether the one being handled came swEnterGap or more after
	// it.
	enterAt    time.Time
	enterQuiet bool
	// underlay marks the lobby drawn below a dialog (underDialog).
	underlay bool
	// lobbyClientsFn lists tmux's clients for claimClient. Only the running
	// lobby has one (swLobbyClients); nil, as in tests, claims nothing.
	lobbyClientsFn func() (string, error)
}

func newSwModel(selfPane string) swModel {
	m := newSwModelFor(selfPane, loadClaudeConfig())
	m.clipboard = switcherHasClipboard()
	m.launchBin, m.launchBinOK = launchBinStamp()
	m.restoreArchive = archiveRestoreOffer
	return m
}

// newSwModelFor builds the lobby's model for a `claude:` block: the default
// account's meters embedded (the lobby runs outside any session, so its env
// names no account and the default stands in), and in multi mode one more
// set per other account, each on its own caches and config dir.
func newSwModelFor(selfPane string, cc ClaudeConfig) swModel {
	multi := cc.Multi()
	meters := func(acct string) swAccountMeters {
		return swAccountMeters{
			rateLimitsPath:  sessionRateLimitsPath(acct, multi),
			usageCachePath:  usageCachePathFor(acct, multi),
			claudeConfigDir: accountDirFor(cc, acct),
		}
	}
	m := swModel{
		selfPane:        selfPane,
		cond:            newConductor(),
		banner:          bannerScoreboard,
		claude:          cc,
		swAccountMeters: meters(cc.Default()),
		events:          eventReaderFor(eventLogPathFn()),
	}
	if multi {
		m.others = map[string]*swAccountMeters{}
		for _, n := range cc.Names() {
			if n != cc.Default() {
				a := meters(n)
				m.others[n] = &a
			}
		}
	}
	return m
}

// swAcctMsg tags a usage or credit message with the non-default account it
// belongs to. The default account's loops keep their plain messages, so a
// single-account lobby runs exactly the messages it always did.
type swAcctMsg struct {
	account string
	msg     tea.Msg
}

// swTagCmd wraps cmd so its message arrives as account's swAcctMsg.
func swTagCmd(account string, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg { return swAcctMsg{account: account, msg: cmd()} }
}

// meters is account's meter state: the embedded set for the default account,
// others' entry for any other, nil for a name the config does not know.
func (m *swModel) meters(account string) *swAccountMeters {
	if account == m.claude.Default() {
		return &m.swAccountMeters
	}
	return m.others[account]
}

// accountOrder is every configured account, default first, then the rest
// sorted — the order meter rows are drawn in.
func (m swModel) accountOrder() []string {
	return swDefaultFirst(m.claude, m.claude.Names())
}

// swDefaultFirst returns names (sorted) with cfg's default account moved to
// the front when present.
func swDefaultFirst(cfg ClaudeConfig, names []string) []string {
	def := cfg.Default()
	out := make([]string, 0, len(names))
	if slices.Contains(names, def) {
		out = append(out, def)
	}
	for _, n := range names {
		if n != def {
			out = append(out, n)
		}
	}
	return out
}

// swMeterAccounts is the accounts that get a meter row: every configured
// account, default first, then the rest sorted, whether or not any session is
// live on it. Single mode is always just the one account. snap is unused now
// that rows no longer follow live sessions; it stays for the callers.
func swMeterAccounts(cfg ClaudeConfig, _ swSnapshot) []string {
	if !cfg.Multi() {
		return []string{cfg.Default()}
	}
	return swDefaultFirst(cfg, cfg.Names())
}

// meterShown reports whether account has a meter row on screen right now.
func (m swModel) meterShown(account string) bool {
	return slices.Contains(swMeterAccounts(m.claude, m.snap), account)
}

// meterLineAccounts is the meter rows View draws. Single mode: the account
// when its rate-limit cache read cleanly (none otherwise, as always). Multi
// mode: every shown account; one whose cache is unreadable or missing keeps
// its row as "meters unavailable" rather than silently vanishing.
func (m swModel) meterLineAccounts() []string {
	var out []string
	for _, n := range swMeterAccounts(m.claude, m.snap) {
		if a := m.meters(n); a != nil && (a.rateOK || m.claude.Multi()) {
			out = append(out, n)
		}
	}
	return out
}

// meterRows is how many header lines the meters take.
func (m swModel) meterRows() int { return len(m.meterLineAccounts()) }

// usageAllowed is the spawn gate for account's usage loop: its own gauges
// render, it is outside its quiet window, and its row is on screen. In
// single mode a hidden account never pays for a Claude Code spawn; in multi
// mode every account's meter row is shown (swMeterAccounts), so every
// configured account is probed. In multi mode a missing
// cache does not block the spawn: the probe is what backfills an idle
// account's cache, and its row shows "meters unavailable" until then.
func (m swModel) usageAllowed(account string, now time.Time) bool {
	a := m.meters(account)
	return a != nil && usageMaySpawn(a.rateOK || m.claude.Multi(), a.usageQuietUntil, now) && m.meterShown(account)
}

// rateLimitsPaths is every account's rate-limits cache, for swPollCmd.
func (m swModel) rateLimitsPaths() map[string]string {
	paths := map[string]string{m.claude.Default(): m.rateLimitsPath}
	for n, a := range m.others {
		paths[n] = a.rateLimitsPath
	}
	return paths
}

// applyRateLimits takes account's rate-limit read from a poll. Sample
// bookkeeping mirrors the head's dataMsg handling — record a sample only
// when the percentage moves, trim to the last hour plus the baseline
// (trimSamples). An account the poll did not read is left as it was.
func (a *swAccountMeters) applyRateLimits(msg swSnapshotMsg, account string) {
	if msg.rlErr[account] != nil {
		a.rateOK = false
		return
	}
	rl, ok := msg.rl[account]
	if !ok {
		return
	}
	a.rateLimits = rl
	a.rateOK = true
	if used := rl.FiveHour.usedExact(); len(a.pctSamples) == 0 || a.pctSamples[len(a.pctSamples)-1].pct != used {
		a.pctSamples = append(a.pctSamples, pctSample{at: msg.at, pct: used})
	}
	a.pctSamples = trimSamples(a.pctSamples, msg.at.Add(-1*time.Hour))
}

func (a *swAccountMeters) applyCredits(msg creditMsg) {
	a.credits = mergeCreditResult(a.credits, msg.credits, time.Now())
	a.creditsLoading = false
	a.creditCheckedAt = creditReadStamp(msg.credits, time.Now())
}

// applyUsage takes one usage loop answer for the account.
func (a *swAccountMeters) applyUsage(msg usageMsg) {
	if msg.err != nil {
		// Keep whatever rows we already have and try again next tick; the
		// lobby says nothing about a failed usage pull.
		return
	}
	if !usageAnswered(msg.usage) {
		// A lost single-flight race with an empty cache on disk — see
		// usageAnswered. Keep the rows we have rather than blanking them.
		return
	}
	if !msg.usage.Fetched {
		// A cache read — take the rows and leave the spawn window alone.
		// See the head's usageMsg case for why that split matters.
		a.modelWindows = msg.usage.Models
		return
	}
	if !msg.usage.Available {
		// This account's own credentials, not the machine's. Quiet the
		// spawns, keep the rows, keep ticking.
		a.usageQuietUntil = msg.usage.FetchedAt.Add(usageQuietPeriod)
		return
	}
	a.modelWindows = msg.usage.Models
	if usageNothingToShow(msg.usage) {
		a.usageQuietUntil = msg.usage.FetchedAt.Add(usageQuietPeriod)
	} else {
		a.usageQuietUntil = time.Time{}
	}
}

// creditRefreshCmd starts a prepaid-credit read for every shown account that
// needs one (startCreditRefresh's gates), each through its own config dir.
// The snapshot judged is the poll's own when
// it listed the fleet, else the last good one.
func (m *swModel) creditRefreshCmd(msg swSnapshotMsg) tea.Cmd {
	snap := m.snap
	if msg.err == nil {
		snap = msg.snap
	}
	var cmds []tea.Cmd
	for _, acct := range swMeterAccounts(m.claude, snap) {
		a := m.meters(acct)
		if a == nil {
			continue
		}
		cmd := startCreditRefresh(a.rateOK, a.rateLimits, a.modelWindows, &a.creditsLoading, a.creditCheckedAt, msg.at, a.claudeConfigDir)
		if acct != m.claude.Default() {
			cmd = swTagCmd(acct, cmd)
		}
		if cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	switch len(cmds) {
	case 0:
		return nil
	case 1:
		return cmds[0]
	}
	return tea.Batch(cmds...)
}

// usageColor is the named account's badge colour from its meters
// (accountUsageColor), "" when the lobby has none for it.
func (m swModel) usageColor(name string, now time.Time) string {
	a := m.meters(name)
	if a == nil {
		return ""
	}
	return accountUsageColor(a.rateLimits, a.rateOK, now)
}

// webAccounts is the per-account facts for the web page, nil in single mode
// so the page keeps its legacy shape: the same meter rows the lobby draws
// (an unreadable cache is a row with no budget). Every configured account has
// a row now, so the badge-only tail below is a fallback that stays empty.
// A badge-only account still carries its rate limits when the lobby has
// them: it draws no meter row, but the phone's New picker reads them to show
// its usage and decide whether it is maxed (remoteAccountChoices).
func (m swModel) webAccounts() []webAccountFacts {
	if !m.claude.Multi() {
		return nil
	}
	now := time.Now()
	var out []webAccountFacts
	rows := m.meterLineAccounts()
	for _, n := range rows {
		a := m.meters(n)
		out = append(out, webAccountFacts{Name: n, Label: m.claude.Label(n), Color: m.usageColor(n, now),
			RL: a.rateLimits, RLOK: a.rateOK, Windows: a.modelWindows, Samples: append([]pctSample{}, a.pctSamples...)})
	}
	for _, n := range m.accountOrder() {
		if !slices.Contains(rows, n) {
			f := webAccountFacts{Name: n, Label: m.claude.Label(n), Color: m.usageColor(n, now), BadgeOnly: true}
			if a := m.meters(n); a != nil {
				f.RL, f.RLOK = a.rateLimits, a.rateOK
			}
			out = append(out, f)
		}
	}
	return out
}

// webSnapshot is the fleet as the web page gets it. In multi mode each
// session's Account is resolved through RowAccount (so an account-less
// Claude session is badged as the ~/.claude account, like its lobby row); the
// sessions are copied, leaving the lobby's snapshot untouched. Single mode
// returns m.snap as is.
func (m swModel) webSnapshot() swSnapshot {
	snap := m.snap
	if !m.claude.Multi() {
		return snap
	}
	snap.Sessions = append([]swSession(nil), m.snap.Sessions...)
	for i := range snap.Sessions {
		snap.Sessions[i].Account = m.claude.RowAccount(snap.Sessions[i])
	}
	return snap
}

// shouldAutoRestart reports whether this poll may re-exec into a rebuilt
// binary. The in-memory state that cannot survive a re-exec is the transient
// UI: the create prompt, an in-flight create, the defer prompt, a
// fleet-restart sweep whose sends run in a goroutine outside this model, and
// a restore offer being picked or actively launching sessions. Those still
// hold the gate shut — startRestore archives every offered record before the
// first launch, so a re-exec mid-restore would drop the rest of the queue
// silently (the rescan finds nothing left to offer, and no failure is ever
// shown); picking is held too, so a rebuild mid-decision doesn't discard the
// user's checklist. So is a failure nobody has read yet (runErrUnread), a
// voice run or brief in flight, which would lose the approved brief, and a woken
// session whose defer is still to be cleared (pendingWake), which is dropped
// after pendingWakeMaxAge at the latest.
//
// The conductor's own state no longer does. It used to: this waited for
// swParked with no live snoozes, because discarding conductor.snoozed would
// re-escort the user to the session they had just walked away from. But a user
// who works inside sessions leaves the conductor escorting or paused with
// snoozes live indefinitely, so the gate never opened and the lobby ran a
// binary eight days older than the fleet's heads. writeConductHandoff carries
// phase, the driven client, escortee, snoozes and the paused observation
// across the exec instead. Standby went the same way, for the same reason: a
// lobby left in standby never upgraded (nor its web remote); the handoff now
// carries it too.
func (m *swModel) shouldAutoRestart(now time.Time) bool {
	restoring := m.restore != nil && (m.restore.busy || m.restore.picking)
	return !m.creating && m.reopen == nil && m.transfer == nil && !m.pal.active() && !m.createBusy && !m.deferring && !m.fleetRestarting && !restoring && !m.runErrUnread &&
		(m.voiceActing == nil || !m.voiceActing()) && len(m.pendingWake) == 0 &&
		m.launchBinOK && swBinChanged(m.launchBin, now)
}

// togglePreview hides or restores the preview box (the Hide/Show preview
// action, the old `v`). Showing it again requests a capture straight away
// rather than leaving the box blank until the next poll. Restoring also pins it, so a box that closed
// itself because the fleet outgrew it really does reopen.
func (m *swModel) togglePreview() tea.Cmd {
	if m.previewOff() {
		m.previewHidden, m.previewPinned = false, true
	} else {
		m.previewHidden, m.previewPinned = true, false
	}
	m.followSelection()
	return m.previewCmd()
}

// toggleCompact flips the compact list (the Compact/Full list action, the
// old `c`): every row loses or regains its detail line. followSelection
// re-derives the window for the new row heights, so the selection stays on
// screen.
func (m *swModel) toggleCompact() tea.Cmd {
	m.compact = !m.compact
	m.followSelection()
	return saveLobbyCompactCmd(m.compactPath, m.compact)
}

// swBinChanged is binChanged, swappable in tests.
var swBinChanged = binChanged

// toggleStandby flips conduct mode. Shared by the lobby's own space key and by
// head-requested toggles (conductRequestOption) so a head's space and the
// lobby's cannot drift into meaning different things.
func (m *swModel) toggleStandby() {
	m.standby = !m.standby
	if m.standby {
		// The user asked to stop conducting, not to skip: neutralize the
		// conductor without snoozing whatever it was escorting. Paused
		// self-heals to Parked at the lobby once standby ends.
		// step() never runs while standby is on, so the client can move around
		// invisibly (elsewhere and back) before standby ends. A hand-back
		// latched before standby started can't be trusted to still describe
		// what happened at this session — standDown clears it too, so resuming
		// re-observes from scratch.
		m.cond.standDown()
	}
}

// Init starts the fleet poll and, alongside it, the same usage loop the head
// runs: a self-rescheduling usageMsg → usageTick → usageTickMsg cycle, kept
// out of swPollCmd so a tmux listing failure can never stall the per-model
// rows and a usage spawn can never delay a fleet poll.
func (m swModel) Init() tea.Cmd {
	now := time.Now()
	cmds := []tea.Cmd{accountCheckCmd(m.accountDirs), swPollCmd(m.selfPane, m.rateLimitsPaths(), conductMode(m.standby, m.cond.phase)),
		usageCmd(m.usageCachePath, m.rateLimitsPath, m.claudeConfigDir, m.usageAllowed(m.claude.Default(), now))}
	for _, n := range m.accountOrder() {
		if a := m.others[n]; a != nil {
			cmds = append(cmds, swTagCmd(n, usageCmd(a.usageCachePath, a.rateLimitsPath, a.claudeConfigDir, m.usageAllowed(n, now))))
		}
	}
	return tea.Batch(cmds...)
}

// usageMaySpawn is the lobby's half of the head's gate: it may spawn a Claude
// Code only when the account's own gauges render and it is not inside a quiet
// window. usageAllowed adds the lobby's own condition, a visible row.
func (a swAccountMeters) usageMaySpawn(now time.Time) bool {
	return usageMaySpawn(a.rateOK, a.usageQuietUntil, now)
}

// selectedPane returns the claude pane of the previewed session (previewSel):
// "" when there is no selection, or when that session has no claude pane to
// capture.
func (m swModel) selectedPane() string {
	i := m.previewSel()
	if i < 0 || i >= len(m.snap.Sessions) {
		return ""
	}
	return m.snap.Sessions[i].ClaudePane
}

// previewCmd requests a capture of the current selection, returning nil when
// there is nothing to capture or one is already running. Moving off the pane
// the held capture came from clears it, so the box never shows one session's
// screen under another's title while the new capture is in flight.
func (m *swModel) previewCmd() tea.Cmd {
	pane := m.selectedPane()
	if m.previewOff() {
		pane = ""
	}
	if pane != m.previewPane {
		m.previewOut, m.previewPane, m.previewErr = "", "", false
	}
	if pane == "" || m.previewInFlight {
		return nil
	}
	m.previewInFlight = true
	return swPreviewCmd(pane)
}

// swSessionListFormat is the lobby's list-sessions -F format: 24
// tab-separated fields, in the order buildSwSnapshot reads them (the account
// 19th, the session path 20th, the priority mark 21st, the end result 22nd,
// the voice conductor mark 23rd, the voice desk mark last).
// TestSwSessionListFormatMatchesParser ties the two together.
const swSessionListFormat = "#{session_name}	#{" + statePublishOption + "}	#{" + statePublishSinceOption + "}	#{" + infoContextOption + "}	#{" + infoSummaryOption + "}	#{" + infoPromptOption + "}	#{" + infoModelOption + "}	#{" + infoColorOption + "}	#{" + deferOption + "}	#{" + deferReasonOption + "}	#{" + infoEmojiOption + "}	#{" + stayMarkerOption + "}	#{" + infoDescriptionOption + "}	#{" + closingOption + "}	#{session_created}	#{" + parentOption + "}	#{" + parentCreatedOption + "}	#{" + infoPROption + "}	#{" + accountOption + "}	#{session_path}	#{" + priorityOption + "}	#{" + endResultOption + "}	#{" + voiceConductorOption + "}	#{" + voiceDeskOption + "}"

// swPollCmd reads the fleet off the update loop, in one tmux call that also
// writes the conduct heartbeat for mode (see lobbypoll.go). A listing that
// fails returns the error instead of a snapshot — the model keeps its
// previous data on screen and simply tries again next tick. Every account's
// rate-limits cache is read up front so every message carries them, even the
// tmux-error ones.
func swPollCmd(selfPane string, rlPaths map[string]string, mode string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
		defer cancel()
		rls, rlErrs := map[string]RateLimits{}, map[string]error{}
		for acct, path := range rlPaths {
			if rl, err := readRateLimits(path); err != nil {
				rlErrs[acct] = err
			} else {
				rls[acct] = rl
			}
		}
		// Sleep records before the listings: sleepCmd writes the record and
		// then kills, so a record seen here was written before the listing
		// that may still show its session (see swSleepStaleGrace).
		sleepers := readSleepRecords(sleepDirFn())
		at := time.Now()
		// Likewise the transfer records: a transfer switches its clients and
		// then removes its record, so with one missing here the listing
		// already shows them where they landed.
		transfers := readInFlight(transferInFlightDirFn(), at)
		out, err := swTmux(ctx, lobbyPollArgs(selfPane, conductPublishValue(mode, at))...)
		// And again after: a transfer names its clients in the record and then
		// moves them, so one the listing already shows in the lobby may have
		// been added since the first read.
		transfers = mergeInFlight(transfers, readInFlight(transferInFlightDirFn(), at))
		p := parseLobbyPoll(out)
		// The globals are read ahead of the listings, so a head's toggle
		// still lands on a poll whose fleet listing fails — see
		// swSnapshotMsg.conductReq.
		msg := swSnapshotMsg{at: at, rl: rls, rlErr: rlErrs, conductReq: p.conductReq,
			theme: p.theme, beat: p.beat, beatMode: mode, transfers: transfers}
		if !p.listed {
			if err == nil {
				err = errors.New("tmux listing incomplete")
			}
			msg.err = err
			return msg
		}
		msg.snap = swAttachDeferEvents(buildSwSnapshot(p.sessOut, p.paneOut, p.clientOut, selfPane), p.defers)
		attachPRStatuses(msg.snap.Sessions, msg.at)
		msg.sleepers = sleepers
		msg.defers = p.defers
		msg.stayArmed = readStayArmed(stayArmDirFn(), at)
		if len(sleepers) > 0 {
			msg.liveIDs = swLiveSessionIDs(msg.snap.Sessions, paneMapDir())
		}
		return msg
	}
}

// swApplyTheme points lipgloss's adaptive colours (swSelRowBG and friends)
// at tmux's word for the client's theme. lipgloss asks the terminal for its
// background once, at startup, so a lobby started dark stayed dark after the
// system went light: the selected row's bar stayed dark grey and its
// reversed name drew black on black. tmux tracks the appearance itself, so
// each poll corrects it. An unknown theme ("" from an older tmux) leaves
// lipgloss's own guess alone. Called from Update, where View reads it.
func swApplyTheme(theme string) {
	switch theme {
	case "light":
		lipgloss.SetHasDarkBackground(false)
	case "dark":
		lipgloss.SetHasDarkBackground(true)
	}
}

func swTmux(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "tmux", args...).Output()
	return string(out), err
}

type swCreateMsg struct {
	name string // created session's name; "" on error
	err  error
}

// swLastLine is the last non-empty line of a command's output, trimmed —
// ondeck -d prints exactly the session name, but taking the last line keeps
// this robust against anything else that learns to chat on the same stream.
func swLastLine(out string) string {
	last := ""
	for _, l := range strings.Split(out, "\n") {
		if s := strings.TrimSpace(l); s != "" {
			last = s
		}
	}
	return last
}

// swCreateCmd launches a new ondeck session for query (on account, or
// the project's own account when "") via the launcher script: `ondeck -n -d` builds the session (forcing a new one on a name
// collision, exactly like the user's own `ondeck -n`) and prints its name
// instead of attaching — attaching is impossible from inside tmux, and the
// caller here wants to switch-client anyway. The query resolves the same way
// it does on the command line: a real directory, else a project named exactly
// the query, else the best zoxide match, else the best prefix/substring project
// under launch.project_dirs.
// The fleet list needs no help picking the session up; the next poll sees it.
func swCreateCmd(query, account string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), swLaunchTimeout)
		defer cancel()
		if account == codexChoice {
			name, err := runLauncher(ctx, codexLaunchArgs(query))
			return swCreateMsg{name: name, err: err}
		}
		name, err := swLaunch(ctx, query, account)
		return swCreateMsg{name: name, err: err}
	}
}

// swLaunch is the launch swCreateCmd runs: launchSession, swapped out by
// tests that check what the picker launched.
var swLaunch = launchSession

// swLaunchTimeout is generous: the launcher shells out to tmux, git, and
// config lookups. Its op_env wait (1Password prompt + read) is backgrounded
// and doesn't hold the -d exit up.
const swLaunchTimeout = 30 * time.Second

// swLaunchWaitDelay bounds how long Run waits for the launcher's stdout and
// stderr to close once it has exited or been killed.
const swLaunchWaitDelay = 2 * time.Second

// errLauncherNotRun marks a launchSession failure where the ondeck
// launcher never started (e.g. not on the lobby's PATH under launchd), so no
// session can exist and the caller can say so instead of "check the list".
var errLauncherNotRun = errors.New("can't run ondeck")

// launchArgs is the launcher's argv for launchSession: `-n -d`, then
// `-a account` when one was chosen (the launcher's getopts flag; it outranks
// the project's claude_account and claude.default_account, and an unknown
// name fails the launch), then `--` so the query can never be read as a
// flag. An empty account passes no -a, leaving the choice to the launcher.
func launchArgs(query, account string) []string {
	args := []string{"-n", "-d"}
	if account != "" {
		args = append(args, "-a", account)
	}
	return append(args, "--", query)
}

// launchSession runs `ondeck -n -d [-a account] -- query` and returns the
// new session's name. The lobby's new-session picker and the phone remote's
// New button (webnewsession.go) both launch
// through it.
func launchSession(ctx context.Context, query, account string) (string, error) {
	return runLauncher(ctx, launchArgs(query, account))
}

// runLauncher runs `ondeck args...` and returns the session name the
// launcher prints. launchSession and the lobby's reopen share it.
func runLauncher(ctx context.Context, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, launcherCommand(), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// A child of the launcher that inherited the pipes must not keep Run
	// blocked: after the launcher exits, or is stopped at the deadline (the
	// signal reaches only the launcher), Run waits at most WaitDelay for the
	// pipes to close. That is also the time a stopped launcher has to clean up.
	stopLauncherGently(cmd)
	cmd.WaitDelay = swLaunchWaitDelay
	err := cmd.Run()
	// The launcher exited 0 (a child may still hold its pipes): the session
	// was started and its name is already on stdout, so that is a success —
	// even if the WaitDelay pushed Run past the deadline.
	if cmd.ProcessState != nil && cmd.ProcessState.Success() && (err == nil || errors.Is(err, exec.ErrWaitDelay)) {
		if name := swLastLine(stdout.String()); name != "" {
			return name, nil
		}
		if ctx.Err() == nil {
			err = nil
		}
	}
	if err != nil {
		detail := swLastLine(stderr.String())
		// A killed launcher says only "signal: killed" (or whatever it last
		// printed), neither of which tells the user it ran out of time — nor
		// that it may have got as far as creating the session first.
		if cerr := ctx.Err(); cerr != nil {
			what := "cancelled"
			if errors.Is(cerr, context.DeadlineExceeded) {
				what = "timed out"
			}
			if detail != "" {
				return "", fmt.Errorf("ondeck -d %s; a session may still have started: %w (%s)", what, cerr, detail)
			}
			return "", fmt.Errorf("ondeck -d %s; a session may still have started: %w", what, cerr)
		}
		// The launcher never started (not found, not executable): there is
		// no session to look for.
		if cmd.ProcessState == nil {
			return "", fmt.Errorf("%w: %w", errLauncherNotRun, err)
		}
		// The launcher's stderr says why — an unresolved query, a tmux
		// failure — and its last line beats a bare exit status.
		if detail != "" {
			return "", errors.New(detail)
		}
		return "", err
	}
	name := swLastLine(stdout.String())
	if name == "" {
		return "", errors.New("ondeck -d printed no session name")
	}
	return name, nil
}

// swSwitchClient moves a client to a tmux target and says whether tmux did.
func swSwitchClient(client, target string) error {
	ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "tmux", "switch-client", "-c", client, "-t", target).Run()
}

// swSwitchCmd moves a client. Fire-and-forget: if tmux refuses (client went
// away mid-tick), the next poll sees reality and the conductor re-decides.
// With a card, a successful switch is followed by the arrival popup on the
// target session (see banner.go) — only successful, so a vanished client
// doesn't get a banner announcing a move that never happened. A nil card is a
// move that needs no announcement.
func swSwitchCmd(client, target string, card *bannerCard) tea.Cmd {
	return func() tea.Msg {
		if err := swSwitchClient(client, swSwitchTarget(target)); err != nil || card == nil {
			return nil
		}
		self, err := os.Executable()
		if err != nil {
			return nil
		}
		// The popup blocks for up to swBannerHold by design; give it its own
		// timeout with headroom rather than sharing the switch's 2s budget.
		bctx, bcancel := context.WithTimeout(context.Background(), swBannerHold+3*time.Second)
		defer bcancel()
		out, _ := swTmux(bctx, "display-message", "-p", "-c", client, swThemeVersionFormat)
		theme, version := splitThemeVersion(out)
		_ = exec.CommandContext(bctx, "tmux", swBannerPopupArgs(self, client, theme, version, *card)...).Run()
		return nil
	}
}

// bannerFor is the arrival card for a switch to target, or nil when the move
// needs no announcement (see swWantsBanner).
//
// Everything on the card comes from the snapshot the conductor just decided on,
// so the popup — a separate process that would otherwise have to re-query tmux
// during the second it is on screen — is handed the facts already in hand. A
// session the snapshot doesn't know (raced away between decision and switch)
// still gets a card: its name is the one fact that is certainly true.
//
// Topic falls back to the summary for the same reason the fleet rows show both:
// a head that has not yet named its tab has usually still published what it is
// doing right now, and that beats a blank line.
//
// Next is the head of the conductor's own queue, with its snoozes, leaving out
// the session just arrived at. conductor.banner none shows no card.
func (m swModel) bannerFor(target string, now time.Time) *bannerCard {
	if m.banner == bannerNone || !swWantsBanner(target, m.snap.Lobby) {
		return nil
	}
	card := bannerCard{Style: m.banner, Session: target, Context: -1}
	var queue []string
	for _, s := range m.snap.waitingQueue(m.cond.snoozed, now) {
		if s.Name != target {
			queue = append(queue, s.Name)
		}
	}
	if len(queue) > 0 {
		card.Next, card.More = queue[0], len(queue)-1
	}
	if sess, ok := m.snap.session(target); ok {
		card.Topic = sess.Topic
		if card.Topic == "" {
			card.Topic = sess.Summary
		}
		card.Color, card.Model, card.Context = sess.Color, sess.Model, sess.Context
	}
	return &card
}

// arriveCmd takes the conductor's client to a session that a launch, reopen or
// wake has just finished bringing up. Not when that client is held on another
// session by voice: he asked for this one earlier, and to be kept where he is
// since. The new session is in the list for him.
func (m swModel) arriveCmd(name string) tea.Cmd {
	if m.cond.client == "" || m.cond.client == m.cond.hold.client {
		return nil
	}
	return swSwitchCmd(m.cond.client, name, nil)
}

// swSwitchLastCmd sends a client back to its last session — tmux's own
// per-client "last session", which is wherever the client was before it landed
// on the lobby. Fire-and-forget like swSwitchCmd: a client with no last
// session (attached straight to the lobby) makes tmux refuse, and the lobby
// simply stays put.
func swSwitchLastCmd(client string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
		defer cancel()
		_ = exec.CommandContext(ctx, "tmux", "switch-client", "-c", client, "-l").Run()
		return nil
	}
}

// swFleetRestartMsg reports that every session head has been sent the R
// restart key; the lobby restarts itself only on receipt, so the sends are
// complete before this process quits.
type swFleetRestartMsg struct{}

// swFleetRestartArgs builds one tmux send-keys argv per session head pane.
// Sessions with no recorded head pane are skipped — send-keys to an empty
// target would land in whatever pane tmux resolves, which could be a claude
// prompt.
func swFleetRestartArgs(sessions []swSession) [][]string {
	var argvs [][]string
	for _, sess := range sessions {
		// A sleeper has no head to restart.
		if sess.HeadPane == "" || sess.Sleeping {
			continue
		}
		argvs = append(argvs, []string{"send-keys", "-t", sess.HeadPane, "R"})
	}
	return argvs
}

// swRestartFleetCmd types the R restart key into every session head, then
// reports completion. R has been the head's restart key for months, so this
// reaches heads running binaries too old to auto-restart themselves — which
// is exactly when a fleet restart is wanted. Sends run sequentially with the
// same per-call deadline as every other tmux shell-out; a send that fails
// (dead pane, wedged tmux) is skipped rather than aborting the sweep.
func swRestartFleetCmd(sessions []swSession) tea.Cmd {
	argvs := swFleetRestartArgs(sessions)
	return func() tea.Msg {
		for _, args := range argvs {
			ctx, cancel := context.WithTimeout(context.Background(), tmuxCallTimeout)
			_ = exec.CommandContext(ctx, "tmux", args...).Run()
			cancel()
		}
		return swFleetRestartMsg{}
	}
}

func swNextTick() tea.Cmd {
	return tea.Tick(swPollInterval, func(t time.Time) tea.Msg { return swTickMsg(t) })
}

func (m swModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	sm, ok := next.(swModel)
	if !ok {
		return next, cmd
	}
	// A morph goes with the picker under it, however that closed: a launch,
	// or anything else that shut it.
	if sm.pal.morph != nil && !sm.morphOpen() {
		sm.palClear()
	}
	return sm, cmd
}

func (m swModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.followSelection()
	case remoteDeferMsg:
		return m, remoteDeferCmd(msg)
	case voiceScreenMsg:
		cmd := m.voiceScreen(msg, time.Now())
		return m, cmd
	case voiceScreenSwitchedMsg:
		m.voiceScreenSwitched(msg)
		return m, nil
	case remoteSleepMsg:
		cmd := m.remoteSleep(msg)
		return m, cmd
	case remoteWakeMsg:
		cmd := m.remoteWake(msg)
		return m, cmd
	case remoteVoiceMsg:
		cmd := m.remoteVoice(msg)
		return m, cmd
	case swTickMsg:
		// Re-resolved every tick while the lobby is still on abtop's file, for
		// the reason the head does it — see refreshedRateLimitsPath.
		m.rateLimitsPath = refreshedRateLimitsPath(m.rateLimitsPath)
		return m, swPollCmd(m.selfPane, m.rateLimitsPaths(), conductMode(m.standby, m.cond.phase))
	case swSnapshotMsg:
		// Rate limits first, before the tmux-error early return: the meters
		// track the accounts and stay fresh even when tmux is misbehaving.
		// Each account separately, so one account's unreadable cache blanks
		// only its own row (applyRateLimits).
		for _, acct := range m.accountOrder() {
			if a := m.meters(acct); a != nil {
				a.applyRateLimits(msg, acct)
			}
		}
		// Apply a head's space before publishing below, so the mode this poll
		// announces already includes a toggle this same poll picked up rather
		// than lagging it by a beat. The token is the raw request value: the
		// head leaves it published, so every poll re-reads the same press, and
		// only a value this lobby hasn't applied yet counts as a new one.
		swApplyTheme(msg.theme)
		if tok, ok := parseConductRequest(msg.conductReq, msg.at); ok && tok != m.conductReq {
			m.conductReq = tok
			m.toggleStandby()
		}
		// The conduct-mode heartbeat goes out on every poll, tmux error or
		// not: the heads' staleness window (conductStaleAfter) is sized
		// against this beat, and mode toggles republish immediately on their
		// own. The poll's batch normally wrote it already (lobbyHeartbeatCmd).
		pub := lobbyHeartbeatCmd(msg, conductMode(m.standby, m.cond.phase))
		creditCmd := m.creditRefreshCmd(msg)
		m.transfers = msg.transfers
		// Schedule the next tick from here, not from swTickMsg: polls never
		// overlap, and a slow tmux stretches the interval instead of queueing.
		if msg.err != nil {
			m.lastErr = msg.err.Error()
			return m, tea.Batch(swNextTick(), pub, creditCmd)
		}
		m.lastErr = ""
		m.palDefers, m.stayArmed = msg.defers, msg.stayArmed
		// Sleepers join the fleet before anything reads it, so the
		// selection, the conductor and the web page all see one list.
		merged, stale, collisions := mergeSleepers(msg.snap, msg.sleepers, msg.liveIDs)
		msg.snap = merged
		msg.snap.At = msg.at
		m.sleepCollisions = collisions
		m.sleepers = map[string]sleepRecord{}
		for _, r := range msg.sleepers {
			// Only the records shown as rows; a hidden one's name is a live row.
			if s, ok := merged.session(r.SessionName); ok && s.Sleeping {
				m.sleepers[r.SessionName] = r
			}
		}
		// A stale record's session is running again with the same claude, so
		// the record is only a leftover. Its waiters are relinked to the live
		// session before it is deleted, which reads tmux: a Cmd, not here.
		reconcile := m.staleReconcile(stale, msg.sleepers)
		// The selection follows the session, not the index it used to sit at:
		// deferring a row sinks it below the others (swArrangeFamilies), and an
		// index kept through that reshuffle would silently leave the cursor —
		// and the preview, and the next keystroke — on a different session
		// than the one the user was looking at. A session that left the fleet
		// has no row to follow, so its index stays and is clamped below.
		selName := ""
		if m.sel >= 0 && m.sel < len(m.snap.Sessions) {
			selName = m.snap.Sessions[m.sel].Name
		}
		// ...except when a client has just come back to the lobby: then the
		// cursor jumps to the session it left (swArrivedFrom).
		// A defer prompt open for a session (m.deferring) keeps the cursor on
		// the session it is for, which need not be the one left.
		if from := swArrivedFrom(m.snap, msg.snap, m.cond.client); from != "" {
			// Back goes where the conductor's client came from, so only its
			// own arrival is recorded: another client's would send it astray.
			if c := m.cond.client; c != "" && msg.snap.Clients[c] == msg.snap.Lobby && m.snap.Clients[c] != m.snap.Lobby {
				m.arrivedFrom = from
			}
			selName = from
			if m.deferring && m.deferName != "" {
				selName = m.deferName
			}
		}
		if c := m.cond.client; c != "" && msg.snap.Clients[c] != msg.snap.Lobby {
			m.arrivedFrom = ""
		}
		// An origin that ended, or went to sleep (mergeSleepers keeps it as a
		// row), while the client sat in the lobby has nothing to go back to: drop it, so the Back row goes and Esc/⌫ fall back.
		if m.arrivedFrom != "" {
			if s, live := msg.snap.session(m.arrivedFrom); !live || s.Sleeping {
				m.arrivedFrom = ""
			}
		}
		m.snap = msg.snap
		m.transferLeft(msg.at)
		// An unsent note is about the defer it was typed for.
		for name := range m.undeferUnsent {
			if s, ok := m.snap.session(name); !ok || !s.Deferred {
				delete(m.undeferUnsent, name)
			}
		}
		if m.web != nil {
			m.web.setSamples(m.pctSamples)
			m.web.publish(m.webSnapshot(), m.rateLimits, m.rateOK, m.modelWindows, msg.at, m.webAccounts()...)
			m.headliner.poke()
		}
		// The scan needs the live fleet to exclude sessions already running
		// again, so it waits for the first successful snapshot rather than
		// running at startup — and runs only once per lobby.
		var restoreScan tea.Cmd
		if !m.restoreScanned {
			m.restoreScanned = true
			restoreScan = swRestoreScanCmd(m.snap.Sessions)
		}
		if selName != "" {
			for i, sess := range m.snap.Sessions {
				if sess.Name == selName {
					m.sel = i
					break
				}
			}
		}
		if m.sel >= len(m.snap.Sessions) {
			m.sel = len(m.snap.Sessions) - 1
		}
		if m.sel < 0 {
			m.sel = 0
		}
		m.followSelection()
		if m.pal.active() {
			m.palReselect()
		}
		if m.shouldAutoRestart(time.Now()) {
			m.restart = true
			return m, tea.Quit
		}
		// Refresh the preview on the same beat as the fleet. tea.Batch drops
		// nil commands, so this is a no-op when there is nothing to capture.
		// The conductor also sits out the create and defer prompts, and the
		// restore picker: dispatching the client away mid-typing (or
		// mid-checklist) would yank the user off the prompt, and dispatching
		// while a launch is in flight would race the switch the launch is
		// about to issue itself. It also sits out undeferHold: the session the
		// user just told why it is unblocked would otherwise pull them in.
		// Only while a client is on the lobby: nobody sees the preview
		// otherwise. Moving the selection still captures (the keys), and a
		// client arriving gets one on the poll that sees it arrive.
		var pv tea.Cmd
		if lobbyWatched(m.snap) {
			pv = m.previewCmd()
		}
		now := time.Now()
		// Before the conductor: a note typed now starts undeferHold, which
		// must already count when the conductor decides below.
		wakes := tea.Batch(m.firePendingWakes(now), reconcile,
			// A sleeper's blocker watch runs on the poll's own clock, the
			// time its rows were read.
			m.watchSleepers(msg.at, msg.sleepers))
		// An enter-wake in flight is about to switch the client itself
		// (woke): stepping now would move it first, and the wake's switch
		// would then yank it back.
		// The palette's "Next waiting session" goes first: it is a decision the
		// user just made, and the step below would otherwise judge the same
		// client on the old phase.
		if act, ok := m.applyNextRequest(now); ok {
			return m, tea.Batch(swNextTick(),
				swSwitchCmd(act.Client, act.Target, m.bannerFor(act.Target, now)), pv, pub, restoreScan, creditCmd, wakes)
		}
		// A client waiting for its session to be transferred is left alone.
		// Not part of conductorFree, which would turn the request above, the
		// user's own, into a trip to the lobby.
		held := m.transferHolds()
		// So is one held on a session by voice, for the same reason not part
		// of conductorFree. Asked on every poll, standby or not, since asking
		// is also what notices that the hold has ended.
		voiceHeld := m.voiceHolds()
		if m.conductorFree(now) && !held && !voiceHeld {
			if act, ok := m.cond.step(m.snap, now); ok {
				return m, tea.Batch(swNextTick(),
					swSwitchCmd(act.Client, act.Target, m.bannerFor(act.Target, now)), pv, pub, restoreScan, creditCmd, wakes)
			}
		} else if held {
			// step() isn't there to replace a client that has gone, and the
			// lobby's keys need the one that is waiting.
			m.cond.resolveClient(m.snap)
			// What the conductor knew was about the old session. The new one,
			// or a restored source, can come up busy, and an escort or a
			// hand-back carried over would take the user straight out of it.
			// Paused with nothing seen makes the landing a first look.
			m.cond.phase, m.cond.escortee = swPaused, ""
			m.cond.clearPaused()
		} else if m.standby && !voiceHeld {
			// step() is what keeps the driven client current, and in standby
			// it never runs. The client can still be replaced meanwhile — the
			// user restarts their terminal while the lobby sits in standby —
			// and enter/esc hand tmux whatever name the conductor last saw,
			// so a stale one makes them silent no-ops. Re-resolve here.
			// Consuming the change signal is harmless: toggleStandby already
			// reset the phase and dropped the escortee, which is all step()
			// would have done with it. The create prompt is left alone — the
			// conductor may be mid-escort there, and its own resolve on the
			// next step is what tells a replaced client from a walk-away.
			m.cond.resolveClient(m.snap)
		}
		return m, tea.Batch(swNextTick(), pv, pub, restoreScan, creditCmd, wakes)
	case swRestoreScanMsg:
		m.restore = msg.offer
		if m.pal.active() {
			m.palReselect() // its choices are rows
		}
		return m, nil
	case swRestoreCheckMsg:
		if o := m.restore; o != nil && o.busy {
			o.queue, o.held = msg.ready, msg.held
			cmd := m.nextRestore()
			return m, cmd
		}
		return m, nil
	case swRestoreStepMsg:
		if m.restore != nil && m.restore.busy {
			cmd := m.restoreStepped(msg)
			return m, cmd
		}
		return m, nil
	case swRestoreConfirmMsg:
		if m.restore != nil && m.restore.busy {
			cmd := m.restoreConfirmed(msg.missing)
			return m, cmd
		}
		return m, nil
	case creditMsg:
		m.swAccountMeters.applyCredits(msg)
		return m, nil
	case usageTickMsg:
		// See the head's usageTickMsg case: the tick is a file read and never
		// stops; usageAllowed is the only gate on spawning.
		return m, usageCmd(m.usageCachePath, m.rateLimitsPath, m.claudeConfigDir, m.usageAllowed(m.claude.Default(), time.Now()))
	case usageMsg:
		m.swAccountMeters.applyUsage(msg)
		return m, usageTick()
	case swAcctMsg:
		// The same three cases for a non-default account, on its own state,
		// with every follow-up tagged back to it.
		a := m.others[msg.account]
		if a == nil {
			return m, nil
		}
		switch inner := msg.msg.(type) {
		case creditMsg:
			a.applyCredits(inner)
		case usageTickMsg:
			return m, swTagCmd(msg.account, usageCmd(a.usageCachePath, a.rateLimitsPath, a.claudeConfigDir, m.usageAllowed(msg.account, time.Now())))
		case usageMsg:
			a.applyUsage(inner)
			return m, swTagCmd(msg.account, usageTick())
		}
		return m, nil
	case swFleetRestartMsg:
		// Self last: every head has been told to restart; now pick up the
		// new binary here too, via the same after-Run re-exec as R.
		m.restart = true
		return m, tea.Quit
	case swPreviewMsg:
		// Always clear the flag, stale or not: a dropped result that left the
		// flag set would wedge the preview for the rest of the session.
		m.previewInFlight = false
		if msg.pane != m.selectedPane() {
			// The selection moved on before this capture landed. Re-issue for
			// wherever the cursor is NOW rather than dropping it entirely:
			// previewCmd clears previewOut on a pane change, so without this
			// the box goes blank until the next poll — up to a full second
			// behind a fast j/k, exactly the lag the selection-change
			// trigger exists to remove. This terminates: previewCmd returns
			// nil once the selection settles (or has no claude pane), and
			// the in-flight guard still allows only one capture at a time.
			return m, m.previewCmd()
		}
		m.previewPane = msg.pane
		m.previewErr = msg.err != nil
		m.previewOut = msg.out
		return m, nil
	case swAccountWarnMsg:
		m.accountWarn = msg.warn
		// Only a multi-account lobby has a login that can drift onto another
		// account's; a single account keeps the one startup check.
		if !m.claude.Multi() {
			return m, nil
		}
		return m, tea.Tick(accountRecheckInterval, func(time.Time) tea.Msg { return swAccountRecheckMsg{} })
	case swAccountRecheckMsg:
		return m, accountCheckCmd(m.accountDirs)
	case swTransferMsg:
		return m.transferDone(msg), nil
	case swReopenMsg:
		m.createBusy = false
		m.reopenBusy = false
		if msg.err != nil {
			m.createErr = "reopen " + msg.name + " failed: " + msg.err.Error()
			m.createErrReopen = true
			return m, nil
		}
		m.createErr = ""
		m.createErrReopen = false
		return m, m.arriveCmd(msg.name)
	case swVoiceMsg:
		return m.voiceStarted(msg)
	case swCreateMsg:
		m.createBusy = false
		if msg.err != nil {
			m.createErr = msg.err.Error()
			m.createErrReopen = false
			return m, nil
		}
		m.createErr = ""
		m.createErrReopen = false
		// Jump straight to the new session; the next poll adds it to the
		// list. Same shape as an enter-jump: the conductor sees the client
		// moved and pauses until the user returns to the lobby — and like an
		// enter-jump, no arrival banner: the user asked to go there.
		return m, m.arriveCmd(msg.name)
	case undeferDoneMsg:
		// The message could not be typed, so the session is still deferred:
		// say so, and let the conductor go again — nothing was sent for it
		// to wait out.
		if !msg.sent {
			m.undeferNote = msg.name + " " + undeferNotSent
			m.undeferHoldUntil = time.Time{}
			if msg.text != "" {
				if m.undeferUnsent == nil {
					m.undeferUnsent = map[string]string{}
				}
				m.undeferUnsent[msg.name] = msg.text
			}
			return m, nil
		}
		// Sent: restart the hold from now. A slow tmux can take longer than
		// undeferHold between enter and the mark clearing.
		m.undeferHoldUntil = time.Now().Add(undeferHold)
		return m, nil
	case swWokeMsg:
		cmd := m.woke(msg)
		return m, cmd
	case swStaleReconciledMsg:
		m.staleReconciled(msg)
		return m, nil
	case sleepFailedMsg:
		delete(m.sleeping, msg.name)
		m.undeferNote = "sleep " + msg.name + " failed: " + msg.err.Error()
		return m, nil
	case sleptMsg:
		// The next poll shows the record as a SLEEP row.
		delete(m.sleeping, msg.name)
		return m, nil
	case sleepSettledMsg:
		delete(m.sleeping, msg.name)
		return m, nil

	case palErrMsg:
		m.setRunErr(msg.err.Error(), false)
		return m, nil

	case tea.KeyMsg:
		// Any key acknowledges what the status line said, but one in a dialog:
		// that arrived behind it, and is kept until the dialog closes. So is
		// what anything else hides (statusCovered).
		if _, open := m.dialogOps(); !open && !m.statusCovered() {
			m.undeferNote, m.runErrOver = "", ""
			if !m.runErrUnread || msg.Type == tea.KeyEsc || msg.Type == tea.KeyEnter {
				m.runErr, m.runErrUnread = "", false
			}
		}
		if msg.Type == tea.KeyEnter {
			m.stampEnter()
		} else {
			// The next Enter is not this one held or bounced.
			m.enterAt = time.Time{}
		}
		// Here, as the morph keeps some keys from the picker.
		if msg.Type != tea.KeyEnter || msg.Alt {
			m.newPick.maxedAsk, m.newPick.askAccount = false, ""
		}
		if m.helpVisible {
			return m.switchboardHelpKey(msg)
		}
		if m.pal.morph != nil {
			next, cmd := m.morphKey(msg)
			cmd = next.previewFollow(m, cmd)
			return next, cmd
		}
		if m.creating {
			return m.newPickKey(msg)
		}
		if m.reopen != nil {
			return m.reopenKey(msg)
		}
		if m.transfer != nil {
			return m.transferKey(msg)
		}
		if m.deferring {
			return m.deferKey(msg)
		}
		if o := m.restore; o != nil && !o.busy {
			if o.picking {
				switch msg.String() {
				case "esc":
					o.picking = false
				case "j", "down":
					o.moveCursor(1)
				case "k", "up":
					o.moveCursor(-1)
				case " ", "space":
					o.toggle()
				case "enter":
					cmd := m.startRestore()
					return m, cmd
				case "ctrl+c":
					return m, tea.Quit
				}
				return m, nil
			}
			// The strip takes no letters of its own: every printable key is
			// search text, and its choices are palette rows found by its old
			// r, s and x (palRestoreActions).
		}
		next, cmd := m.paletteKey(msg)
		cmd = next.previewFollow(m, cmd)
		return next, cmd
	}
	return m, nil
}

// setRunErr puts text on the status line. unread keeps it there until esc or
// enter, not just the next key. One still unread is kept behind it.
func (m *swModel) setRunErr(text string, unread bool) {
	if m.runErrUnread {
		text += " · " + m.runErr
	}
	m.runErr, m.runErrUnread = text, unread || m.runErrUnread
	m.runErrOver = m.undeferNote
}

// previewFollow is cmd, with a capture when a key moved the preview onto
// another session than was's (previewSel).
func (m *swModel) previewFollow(was swModel, cmd tea.Cmd) tea.Cmd {
	if m.selectedPane() == was.selectedPane() {
		return cmd
	}
	return tea.Batch(cmd, m.previewCmd())
}

// deferKey is a key while the defer, blocker, sleep or wake prompt is open.
// A morph (swmorph.go) hands it every key but esc, ctrl+c and the ⌫ that
// goes back.
func (m swModel) deferKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "ctrl+c":
		m.closeDeferPrompt()
	case "enter":
		switch {
		case m.deferWaking:
			return m.wakePromptEnter()
		case m.deferClearing:
			return m.undeferEnter()
		case m.deferSleeping:
			return m.sleepPromptEnter()
		case m.deferSleeperEdit:
			return m.sleeperEditEnter()
		}
		// Gone or put to sleep while the prompt was open: say so and keep
		// the text, rather than write to a pane that is not there.
		sess, ok := m.snap.session(m.deferName)
		if !ok {
			m.pal.err = m.deferName + " is gone"
			return m, nil
		} else if sess.Sleeping {
			m.pal.err = m.deferName + " is already asleep"
			return m, nil
		}
		// An empty blocker still defers: the reason is a note, not a
		// gate. Clearing an edited blocker back to empty is therefore
		// a real outcome, not a cancel — esc is the way to keep it.
		target, input, editValue := swDeferTarget(sess), m.deferInput, m.deferEditValue
		name := m.deferName
		m.closeDeferPrompt()
		rows := fleetFromSnapshot(m.snap.Sessions)
		if note, _ := newEventNote(m.events, input, name, rows); note != "" {
			m.undeferNote = note
		}
		return m, lobbyDeferCmd(target, editValue, input, name, rows, time.Now())
	default:
		// An edit answers a refused sleep: the note goes until
		// the next enter.
		m.sleepRefused = ""
		if !m.deferClearing {
			if in, ok := untilPromptKey(&m.deferUntil, m.deferInput, msg, time.Now(), m.deferPresets); ok {
				m.deferComplete.reset()
				m.deferInput = in
				return m, nil
			}
		}
		if m.deferClearing {
			// What unblocked it is free text: no session names
			// to complete.
			m.deferInput = deferInputKey(m.deferInput, msg)
			return m, nil
		}
		m.deferInput = deferPromptEdit(m.deferInput, &m.deferComplete, msg,
			deferCandidates(m.deferName, fleetFromSnapshot(m.snap.Sessions), eventNamesOf(m.events)))
	}
	return m, nil
}

// swSessionRows is how many lines a session's row occupies: two when it has a
// detail line (see swDetailLine) to show under it, one when it has none.
// Derived from the same function View renders, so the two cannot disagree —
// if they did, the list cap below would be wrong by one row per session.
// reasonInline says the blocker is drawn on line 1 (swInlineReason), so it
// does not by itself earn the row a second line.
func swSessionRows(sess swSession, reasonInline bool) int {
	if swDetailLine(sess, reasonInline) != "" {
		return 2
	}
	return 1
}

// swDividerLabel and its siblings are the dividers' own text, rule
// segment included. The rule character is part of each deliberately: the
// status line already ends in "· N closing · N deferred", and the words alone
// would not tell a divider from that.
const (
	swDividerLabel         = "─ deferred "
	swClosingDividerLabel  = "─ closing "
	swUpcomingDividerLabel = "─ upcoming "
	// swActionsDividerLabel is the filtered list's, above its actions
	// (swfilter.go).
	swActionsDividerLabel = "── actions "
)

// swDividerAt is the label of the divider drawn above row i, "" when there is
// none. A divider marks where the closing, upcoming or deferred group begins.
// The closing and upcoming ones are drawn even when their group opens the
// list: closing the last running session must not silently drop the word
// saying what its row is doing, and an upcoming row's badge does not say it
// has a return time. A deferred group that opens the list still goes
// unlabelled — it has nothing above it to be divided from, and each row carries
// its defer badge.
//
// Derived from the neighbouring rows rather than assumed from the sort: the
// rule marks wherever a group actually starts, so a snapshot that somehow
// arrived unsorted still draws its rules in places that mean something. The
// group compared is FamilyGroup, where the row is drawn, not swGroupOf: a
// deferred child under an active parent sits in the active block, and a rule
// above it would cut a family in two.
func swDividerAt(sessions []swSession, i int) string {
	if i < 0 || i >= len(sessions) {
		return ""
	}
	g := sessions[i].FamilyGroup
	if i == 0 {
		switch g {
		case swGroupClosing:
			return swClosingDividerLabel
		case swGroupUpcoming:
			return swUpcomingDividerLabel
		}
		return ""
	}
	if g == sessions[i-1].FamilyGroup {
		return ""
	}
	switch g {
	case swGroupClosing:
		return swClosingDividerLabel
	case swGroupUpcoming:
		return swUpcomingDividerLabel
	case swGroupDeferred:
		return swDividerLabel
	}
	return ""
}

// swDividerLine renders a boundary: a labelled rule spanning the pane, in the
// hue its group's badge already uses; the actions, no group, in none.
func swDividerLine(label string, width int) string {
	body := " " + label
	if pad := width - lipgloss.Width(body); pad > 0 {
		body += strings.Repeat("─", pad)
	}
	if label == swClosingDividerLabel {
		return swCloseStyle.Render(body)
	}
	if label == swActionsDividerLabel {
		return swStatusStyle.Render(body)
	}
	return swDeferStyle.Render(body)
}

// swDetailLine is a row's styled second line, unclipped: the teardown phase
// first, then the defer blocker, then the summary, then the prompt, joined by
// " · " and omitting whichever are empty; "" when all are. The phase and the
// blocker lead because clipLine truncates from the right — on a narrow lobby
// it is the summary that gives way, not the one thing saying why the session
// is listed where it is. reasonInline drops the blocker here because line 1
// already carries it after the badge (swInlineReason).
func swDetailLine(sess swSession, reasonInline bool) string {
	parts := swDetailParts(sess, reasonInline)
	styled := make([]string, len(parts))
	for i, p := range parts {
		styled[i] = swDetailPartStyle(p.Kind).Render(p.Text)
	}
	return strings.Join(styled, swStatusStyle.Render(" · "))
}

// swDetailPart is one segment of a row's detail line: its text and the kind
// that picks its style (swDetailPartStyle) in the terminal and its class on
// the web page.
type swDetailPart struct {
	Text, Kind string
}

// Detail part kinds.
const (
	swDetailFrom    = "from"    // an orphan's launcher tag
	swDetailClosing = "closing" // the teardown phase
	swDetailBlocker = "blocker" // the defer blocker
	swDetailText    = "text"    // summary and prompt
)

// swDetailPartStyle is the terminal style of a detail part kind.
func swDetailPartStyle(kind string) lipgloss.Style {
	switch kind {
	case swDetailClosing:
		return swCloseStyle
	case swDetailBlocker:
		return swDeferStyle
	}
	return swStatusStyle
}

// swDetailParts is swDetailLine's content as unstyled parts, in order, so the
// terminal and the web remote draw the same line.
func swDetailParts(sess swSession, reasonInline bool) []swDetailPart {
	var parts []swDetailPart
	// An orphan's tag leads: its parent's name is why the session is not
	// drawn under anything, and it has nowhere else on the row to say so.
	if sess.From != "" {
		parts = append(parts, swDetailPart{"← " + sess.From, swDetailFrom})
	}
	if phase := swClosingText(sess.Closing, sess.State); phase != "" {
		parts = append(parts, swDetailPart{phase, swDetailClosing})
	}
	// The blocker is in the defer hue, loud like the badge it explains, but
	// with no ◆: a second ◆ one line down read as another deferred session
	// nested under this one.
	if _, limited := publishedLimit(sess.State); (sess.Deferred || limited) && !reasonInline {
		if reason := swRowBlocker(sess); reason != "" {
			parts = append(parts, swDetailPart{reason, swDetailBlocker})
		}
	}
	for _, s := range []string{sess.Summary, sess.Prompt} {
		if s != "" {
			parts = append(parts, swDetailPart{s, swDetailText})
		}
	}
	return parts
}

// swMetersLine renders the account budget gauges as a full-width line — the
// head's renderMetersLine minus the per-session ctx gauge, since the lobby
// has no session of its own. Same degradation and growth rules: when the
// line overflows the pane width, gauges drop from the end in the head's
// order (eta, then the per-model rows, then wk; 5h always stays), and the
// surviving bars then widen past defaultBarW to consume the leftover columns.
//
// In multi mode it is one line per meterLineAccounts entry, joined by
// newlines, each led by its account badge (accountBadge, as the head draws
// it) padded to the widest shown name so the gauges start in one column.
func swMetersLine(m swModel, now time.Time) string {
	if !m.claude.Multi() {
		return swAccountMetersLine(m.swAccountMeters, "", m.width, now, fiveHourModeFor(m.swAccountMeters.rateLimits))
	}
	names := m.meterLineAccounts()
	nameW := 0
	for _, n := range names {
		nameW = max(nameW, lipgloss.Width(m.claude.Label(n)))
	}
	lines := make([]string, len(names))
	badges := make([]string, len(names))
	// The 5h slot collapses to "5h off" only when every row with readable
	// meters is off; with a mix, off rows keep padded slots so the columns
	// still line up.
	mode, anyOff, anyOn := fiveHourOn, false, false
	for _, n := range names {
		if a := m.meters(n); a != nil && a.rateOK {
			if fiveHourOff(a.rateLimits) {
				anyOff = true
			} else {
				anyOn = true
			}
		}
	}
	if anyOff && !anyOn {
		mode = fiveHourOffCollapsed
	}
	rowMode := func(a *swAccountMeters) fiveHourMode {
		if mode == fiveHourOn && fiveHourOff(a.rateLimits) {
			return fiveHourOffPadded
		}
		return mode
	}
	var builds []func(int) gaugeSet
	var rows []int // index into lines for each build
	for i, n := range names {
		badges[i] = swPad(accountBadge(m.claude.Label(n), m.usageColor(n, now)), nameW+1)
		a := m.meters(n)
		if !a.rateOK {
			lines[i] = swUnavailableMetersLine(badges[i], m.width)
			continue
		}
		if m.width <= 0 {
			lines[i] = swAccountMetersLine(*a, badges[i], m.width, now, rowMode(a))
			continue
		}
		rm := rowMode(a)
		builds = append(builds, func(barW int) gaugeSet {
			return creditGaugesMode(a.rateLimits, a.modelWindows, a.pctSamples, now, barW, a.credits, rm)
		})
		rows = append(rows, i)
	}
	// The available rows are fitted together so their gauges line up in
	// columns (every badge is padded to nameW+1, so all get the same room).
	if len(builds) > 0 {
		avail := max(1, m.width-2-(nameW+1))
		for j, l := range fitAlignedGaugeLines(builds, avail) {
			i := rows[j]
			lines[i] = statusbarStyle.Width(m.width).Render(clipLine(" "+badges[i]+l+" ", m.width))
		}
	}
	return strings.Join(lines, "\n")
}

// swUnavailableMetersLine is a multi-mode meter row for an account whose
// rate-limits cache cannot be read: its badge, then a dim notice.
func swUnavailableMetersLine(badge string, width int) string {
	text := swStatusStyle.Render("meters unavailable")
	if width <= 0 {
		return " " + badge + text
	}
	return statusbarStyle.Width(width).Render(clipLine(" "+badge+text+" ", width))
}

// swAccountMetersLine is one account's meter row, badge first ("" for none).
func swAccountMetersLine(a swAccountMeters, badge string, width int, now time.Time, mode fiveHourMode) string {
	build := func(barW int) gaugeSet {
		return creditGaugesMode(a.rateLimits, a.modelWindows, a.pctSamples, now, barW, a.credits, mode)
	}
	if width <= 0 {
		return " " + badge + strings.Join(build(defaultBarW).parts, " · ")
	}
	avail := max(1, width-2-lipgloss.Width(badge))
	return statusbarStyle.Width(width).Render(clipLine(" "+badge+fitGaugeLine(build, avail)+" ", width))
}

// rowTopicW is the topic column's width for this render. One width for the
// whole render, so the topic column is a column. The badge's width is
// reserved whenever ANY session in the fleet is deferred, closing or the voice
// conductor, not just on that session's own row — every row must agree on
// topicW, so a per-row reserve would shear the grid the same way an unreserved
// one truncates the badge (see swTopicW). One reserve covers all three: a row
// wears at most one, and the reserve is the widest. View and listWindow both
// call it, so the row count listWindow budgets (which depends on where
// blockers fit) matches View.
func (m swModel) rowTopicW() int {
	reserve := 0
	for _, sess := range m.snap.Sessions {
		if sess.Deferred || sess.Closing != "" || sess.VoiceConductor {
			reserve = max(lipgloss.Width(swDeferBadgeText(swSession{})), swCloseBadgeW)
			break
		}
	}
	return swTopicW(m.width, reserve+m.rowIdentW())
}

// swPRText is a row's PR cell text, "#N", or "" when the session has linked
// no PR.
func swPRText(sess swSession) string {
	if sess.PRNumber <= 0 {
		return ""
	}
	return fmt.Sprintf("#%d", sess.PRNumber)
}

// swPRChecks is the checks glyph a row's PR cell appends, "" when there is
// none to show: the status is unknown, the PR is merged or closed (its checks
// no longer matter, as on the head's chip), or it has no checks.
func swPRChecks(sess swSession) string {
	switch prStateWord(sess.PRStatus, sess.PRStatusKnown) {
	case "open", "draft":
		return prChecksGlyph(sess.PRStatus.Checks)
	}
	return ""
}

// swPRCellText is the PR cell's plain text, "#N" plus " ✓"/" ●"/" ✗" when
// swPRChecks has a glyph: what rowPRW measures.
func swPRCellText(sess swSession) string {
	t := swPRText(sess)
	if g := swPRChecks(sess); t != "" && g != "" {
		t += " " + g
	}
	return t
}

// swPRCell renders a row's PR cell padded to w: the number tinted by the PR's
// state the way the head's chip tints it (open green, draft grey, merged
// purple, closed red; open green while the status is unknown), then the
// checks glyph in its own colour. The state is colour only here — the
// head's words ("draft", "merged") would widen the fleet-wide column for
// every row.
func swPRCell(sess swSession, w int) string {
	num := swPRText(sess)
	if num == "" {
		return strings.Repeat(" ", w)
	}
	plain := swPRCellText(sess)
	if lipgloss.Width(plain) > w {
		return swCell(num, w, swPRStyle, false)
	}
	out := prStateStyle(prStateWord(sess.PRStatus, sess.PRStatusKnown)).Render(num)
	if g := swPRChecks(sess); g != "" {
		out += " " + prChecksStyle(sess.PRStatus.Checks).Render(g)
	}
	return out + strings.Repeat(" ", w-lipgloss.Width(plain))
}

// rowPRW is the PR column's width for this render, its leading space
// included: 0 when no session in the fleet has a PR, so a fleet without PRs
// lays out exactly as it did before the column existed. Fleet-wide for the
// same reason as rowTopicW's badge reserve — every row must agree on it, or
// the badges after it shear.
func (m swModel) rowPRW() int {
	w := 0
	for _, sess := range m.snap.Sessions {
		w = max(w, lipgloss.Width(swPRCellText(sess)))
	}
	if w == 0 {
		return 0
	}
	return 1 + w
}

// rowAccount is the account a row's badge names (ClaudeConfig.RowAccount): a
// Claude session with no account wears the ~/.claude account's badge; an
// unknown name and a Codex session wear none. "" in single mode.
func (m swModel) rowAccount(sess swSession) string { return m.claude.RowAccount(sess) }

// rowAcctW is the account column's width, its leading space included: 0 in
// single mode or when no row names an account, so those lobbies lay out
// exactly as before. Fleet-wide like rowPRW, so the columns after it hold.
func (m swModel) rowAcctW() int {
	w := 0
	for _, sess := range m.snap.Sessions {
		w = max(w, lipgloss.Width(m.rowAccount(sess)))
	}
	if w == 0 {
		return 0
	}
	return 1 + w
}

// rowIdentW is the PR and account columns together: the room the topic
// column yields to what identifies the session.
func (m swModel) rowIdentW() int { return m.rowPRW() + m.rowAcctW() }

// swInlineReason is the defer blocker to draw on line 1, after the DEFER or
// WAIT badge, or "" when it goes on line 2 instead: no blocker, a row that
// wears no defer badge (closing wins the badge), an unknown width, or a pane
// too narrow for the whole blocker past the badge. All or nothing — a blocker
// cut short on line 1 would hide words line 2 had room for. The compact list
// has no line 2, so there it is cut to the room past the badge instead.
func swInlineReason(sess swSession, width, topicW int, compact bool) string {
	if width <= 0 || swGroupOf(sess) != swGroupDeferred {
		return ""
	}
	reason := swRowBlocker(sess)
	if reason == "" {
		return ""
	}
	// Line 1 is exactly swRowChromeW, the topic column, and the badge.
	used := swRowChromeW + topicW + lipgloss.Width(swDeferBadgeText(sess))
	room := width - used - 1
	if lipgloss.Width(reason) <= room {
		return reason
	}
	if compact && room >= swInlineReasonMinW {
		return clipLine(reason, room)
	}
	return ""
}

// swRowCols is the width of each column that depends on the fleet. It is
// taken over the whole fleet whatever rows are drawn, so nothing shifts
// sideways as a query hides some.
type swRowCols struct{ topicW, prW, acctW int }

// rowCols is this render's swRowCols.
func (m swModel) rowCols() swRowCols {
	return swRowCols{topicW: m.rowTopicW(), prW: m.rowPRW(), acctW: m.rowAcctW()}
}

// sessionLines draws row i of sessions, the whole fleet or the part of it a
// query matches: the divider above it if a group starts there, the row, and
// its detail line. sel is the highlighted row, -1 for none. Its line count
// is what sessionRows budgets.
func (m swModel) sessionLines(sessions []swSession, i, sel int, cols swRowCols, now time.Time) (lines []string) {
	sess := sessions[i]
	// The rule goes above a group's first row even when the window
	// opens on it — scrolled to the bottom of a long fleet, that is the
	// one place the boundary still needs saying.
	if label := swDividerAt(sessions, i); label != "" {
		lines = append(lines, m.dividerLine(label))
	}
	gutter := swGutter(sess)
	state, style := swRowState(sess, now, m.cond.isSnoozed(sess, now))
	age := ""
	if !sess.Since.IsZero() {
		age = formatDuration(now.Sub(sess.Since))
	}
	// An upcoming row says when it comes back and how long that is, where it
	// would say how long it has been parked.
	if at, ok := swTimedRow(sess); ok {
		state, style = emojiCell("")+" "+swReturnClock(at, now), swDeferStyle
		age = swCountdown(at, now)
	}
	// Unset context (-1, pre-publish head or unparseable) renders a blank
	// cell rather than a misleading "-1%" — and a blank of the same width,
	// so one contextless session doesn't shift the rows under it.
	ctx := ""
	if sess.Context >= 0 {
		pct := float64(sess.Context)
		ctx = renderBar(swCtxBarW, pct, thresholdColor(pct)) + fmt.Sprintf(" %3d%%", sess.Context)
	}
	// Unset model (pre-publish head) renders a blank cell of the same
	// width, like context, so the grid holds on every row.
	modelTxt := ""
	if sess.Model != "" {
		modelTxt = shortModel(sess.Model)
	}
	// The name cell is padded before styling so the selection highlight
	// covers the whole column, not just the name's own runes. Truncated
	// by display width (not rune count) for the same reason as swCell: a
	// CJK name clipped to swNameColW runes still overruns the column in
	// cells.
	// A child's tree prefix is dim and drawn ahead of the emoji, so a
	// child steps right at the row's left edge, not only inside the name
	// column; its width still comes out of the name column, so the name
	// shrinks by the prefix's width and the grid holds.
	prefix, nameW := swFitTreePrefix(sess.TreePrefix)
	nameStyle := swNameStyle(sess.Color, i == sel)
	name := nameStyle.Render(swPad(ansi.Truncate(sess.Name, nameW, "…"), nameW))
	// The badge names the group the row is listed in (swGroupOf), so a
	// session that is both closing and deferred wears the closing badge.
	badge := ""
	switch swGroupOf(sess) {
	case swGroupClosing:
		badge = swCloseBadgeText(sess.Closing, sess.State)
	case swGroupDeferred:
		badge = swDeferBadgeText(sess)
	default:
		if sess.VoiceConductor {
			badge = swVoiceBadgeText()
		}
	}
	if sess.Priority {
		badge = swPriorityBadgeText() + badge
	}
	// The blocker rides after the badge when the whole of it fits there,
	// and moves to line 2 when it does not (compact: is cut to fit).
	inline := swInlineReason(sess, m.width-cols.prW-cols.acctW, cols.topicW, m.compact)
	if inline != "" {
		badge += " " + swDeferStyle.Render(inline)
	}
	prCell := ""
	if cols.prW > 0 {
		prCell = " " + swPRCell(sess, cols.prW-1)
	}
	// The account badge follows the PR: one more thing that says which
	// session this is, drawn like the head's (accountBadge) less its
	// trailing space, which the column's own padding replaces.
	if cols.acctW > 0 {
		acct := m.rowAccount(sess)
		cell := ""
		if acct != "" {
			cell = strings.TrimSuffix(accountBadge(m.claude.Label(acct), m.usageColor(acct, now)), " ")
		}
		prCell += " " + swPad(cell, cols.acctW-1)
	}
	// The PR sits right after the name: it identifies the session as much
	// as the name does, and there the topic column yields the room for it
	// (rowTopicW) instead of clipLine cutting it off the right edge.
	line := fmt.Sprintf(" %s %s%s %s%s %s %s%s  %s %s%s", gutter, swStatusStyle.Render(prefix), emojiCell(sess.Emoji), name,
		prCell,
		swCell(sess.Topic, cols.topicW, swTopicStyle, false),
		swCell(state, swStateColW, style, false),
		swCell(age, swAgeColW, swUnknownStyle, true),
		swPad(ctx, swCtxColW),
		swCell(modelTxt, swModelColW, swUnknownStyle, false),
		badge)
	if m.width > 0 {
		line = clipLine(line, m.width)
	}
	if i == sel {
		line = swHighlightRow(line, m.width)
	}
	lines = append(lines, line)

	// Line 2: defer blocker · summary · prompt, whichever are set;
	// omitted entirely when none are (see swDetailLine), and always in
	// compact mode (listRows counts one line a session there).
	if detail := swDetailLine(sess, inline != ""); detail != "" && !m.compact {
		// Same width guard as line 1: a rune count is not a cell count,
		// and an unclipped line here wraps in the terminal and shifts
		// every row below it, destroying the column grid.
		// It opens with the gutter bar, so a family's block has no gaps,
		// then the tree's bars continuing down under the glyphs they
		// extend (clipped by the same leading cells line 1's prefix
		// lost), and its text starts in this row's name column, so it
		// reads as this row's continuation and never as a child.
		dprefix := ansi.TruncateLeft(sess.DetailPrefix, lipgloss.Width(sess.TreePrefix)-lipgloss.Width(prefix), "")
		lead := swPad(swStatusStyle.Render(dprefix), lipgloss.Width(prefix)+emojiCellW+1)
		line2 := " " + gutter + " " + lead + detail
		if m.width > 0 {
			line2 = clipLine(line2, m.width)
		}
		if i == sel {
			line2 = swHighlightRow(line2, m.width)
		}
		lines = append(lines, line2)
	}
	return lines
}

// dividerLine is a divider clipped to the pane.
func (m swModel) dividerLine(label string) string {
	rule := swDividerLine(label, m.width)
	if m.width > 0 {
		rule = clipLine(rule, m.width)
	}
	return rule
}

// moreLine is the list's overflow line (swMoreText) as drawn.
func (m swModel) moreLine(more string) string {
	// Same width guard as every other line here: this text is short, but
	// consistency is cheaper to maintain than a special case.
	line := "    " + swStatusStyle.Render(more)
	if m.width > 0 {
		line = clipLine(line, m.width)
	}
	return line
}

// statusCovered reports whether, with no dialog open, runErr and undeferNote
// are off screen: View returns before the status line for the help and the
// restore checklist, and a refusal (pal.err) takes the line. Keep it in step
// with View.
func (m swModel) statusCovered() bool {
	return m.helpVisible || (m.restore != nil && m.restore.picking) || m.pal.err != ""
}

// withUndeferNote is status, already styled, sharing the line with
// undeferNote when there is one. The newer goes first, as a narrow pane cuts
// the end off: noteNewer says that is the note.
func (m swModel) withUndeferNote(status string, noteNewer bool) string {
	if m.undeferNote == "" {
		return status
	}
	note, sep := swDeferStyle.Render(m.undeferNote), swStatusStyle.Render(" · ")
	if noteNewer {
		return note + sep + status
	}
	return status + sep + note
}

func (m swModel) View() string {
	if m.helpVisible {
		return renderShortcutHelp("Switchboard shortcuts", switchboardShortcuts, m.width, m.height, m.helpOffset)
	}
	if box := m.dialogBox(); box != nil {
		return swOverlayCenter(swDimmed(m.underDialog().View()), box, m.width, m.height)
	}
	now := time.Now()
	var b strings.Builder
	title := swTitleStyle.Render("ondeck switchboard") + "  " + swModeBadge(m.standby, m.cond.phase)
	// public is the Cloudflare URL beside the local one, dropped first
	// when the row is too narrow for everything.
	public := ""
	switch {
	case m.webAddr != "":
		title += "  " + swStatusStyle.Render("http://"+m.webAddr+"/")
		if m.webPublic != "" {
			public = "  " + swStatusStyle.Render("https://"+m.webPublic+"/")
		}
	case m.webErr != "":
		title += "  " + swWaitStyle.Render("web: "+m.webErr)
	}
	rest := ""
	if m.remoteStatus != nil {
		if msg := m.remoteStatus(); msg != "" {
			rest = "  " + swWaitStyle.Render(msg)
		}
	}
	if m.width > 0 && lipgloss.Width(title+public+rest) > m.width {
		public = ""
	}
	title += public + rest
	if m.width > 0 {
		title = clipLine(title, m.width)
	}
	b.WriteString(title + "\n")
	// The account budget meters sit under the title, where the head keeps its
	// meters line: full-width 5h/wk gauges with reset times, plus the ETA when
	// there's burn-rate signal — one row per shown account in multi mode.
	// Omitted entirely (no blank placeholder) when no cache is readable —
	// computePreviewLayout is told the row count either way.
	if m.meterRows() > 0 {
		b.WriteString(swMetersLine(m, now) + "\n")
	}
	if o := m.restore; o != nil {
		if o.picking {
			// The strip's own hint text ("r restore all · s select · x
			// dismiss") names keys that do nothing in picking mode — the
			// picker's own header line already says what does, so the strip
			// itself is skipped rather than drawn above the checklist.
			b.WriteString("\n")
			for _, l := range swRestorePickerLines(o, now, m.width) {
				b.WriteString(l + "\n")
			}
			return b.String()
		}
		strip := swWaitStyle.Render(swRestoreStripText(o))
		if m.width > 0 {
			strip = clipLine(strip, m.width)
		}
		b.WriteString(strip + "\n")
	}
	b.WriteString(m.searchLine(m.width) + "\n")
	if len(m.snap.Sessions) == 0 && !m.filtering() {
		b.WriteString(swUnknownStyle.Render("no ondeck sessions") + "\n")
	}

	lay, start, end := m.listWindow()
	if m.filtering() {
		// The filtered list takes the list area; the window over the whole
		// fleet below is empty.
		_, want := m.listRows()
		_, limit := m.listLimit(want)
		for _, l := range m.filterLines(limit, now) {
			b.WriteString(l + "\n")
		}
	}
	cols := m.rowCols()
	for i := start; i < end; i++ {
		for _, l := range m.sessionLines(m.snap.Sessions, i, m.sel, cols, now) {
			b.WriteString(l + "\n")
		}
	}
	if more := swMoreText(start, len(m.snap.Sessions)-end); more != "" && !m.filtering() {
		b.WriteString(m.moreLine(more) + "\n")
	}

	if ps := m.previewSel(); lay.Show && ps >= 0 && ps < len(m.snap.Sessions) {
		var lines []string
		switch {
		case m.snap.Sessions[ps].Sleeping:
			// No pane to capture: the record's summary and blocker instead.
			lines = swSleeperPreviewLines(m.snap.Sessions[ps])
		case m.selectedPane() == "":
			lines = []string{swStatusStyle.Render("no claude pane")}
		case m.previewErr:
			lines = []string{swStatusStyle.Render("preview unavailable")}
		default:
			lines = previewTail(m.previewOut, lay.Content)
		}
		// The box is full pane width, not the row's swNameColW column, so its
		// title gets the box's own room to breathe — renderPreview clips it
		// (display-width aware) to whatever previewTopBorder has left after
		// the frame. Real session names cross swNameColW (24) in normal use,
		// so passing the untruncated name here means the box can show more
		// of it than the row can.
		title := m.snap.Sessions[ps].Name
		// renderPreview's lines are already exactly m.width display cells (or
		// nil for a box too small to draw). Emit the separator only when the
		// box will actually render — otherwise a sub-8-column pane gets a
		// blank row where the box would have been.
		box := renderPreview(title, lines, m.width, lay.Content)
		if box != nil {
			b.WriteString("\n")
			for _, l := range box {
				b.WriteString(l + "\n")
			}
		}
	}

	status := m.cond.statusLine(m.snap, now)
	if m.standby {
		status = fmt.Sprintf("standby · %d waiting — space to conduct",
			len(m.snap.waitingQueue(m.cond.snoozed, now)))
		if on := m.cond.hold.session; on != "" {
			status += " · held by voice on " + on
		}
	}
	if c := swSleepCollisionText(m.sleepCollisions); c != "" {
		status += " · " + c
	}
	// The status texts below borrow the status line rather than adding one,
	// so the layout (and computePreviewLayout's accounting of it) never
	// shifts.
	statusStyled := true
	// Tinted to match the title badge — conducting green, standby orange — so
	// both ends of the screen agree about the mode. The create texts keep the
	// neutral faint style: they are about the launch, not the conductor.
	statusStyle := swStatusStyle
	switch conductMode(m.standby, m.cond.phase) {
	case "conducting":
		statusStyle = swStatusConductStyle
	case "standby":
		statusStyle = swStatusStandbyStyle
	}
	switch {
	case m.pal.err != "":
		status = swWaitStyle.Render(m.pal.err)
		statusStyled = false
	case m.runErr != "":
		status = m.withUndeferNote(swWaitStyle.Render(m.runErr), m.undeferNote != m.runErrOver)
		statusStyled = false
	// The lobby's own transfer falls through to the line that names it, once
	// a poll has read its record.
	case m.createBusy && !(m.transferBusy && len(m.transfers) > 0):
		status = "creating session…"
		if m.reopenBusy {
			status = "reopening session…"
		}
		if m.voiceBusy {
			status = "starting the voice conductor…"
		}
		if m.transferBusy {
			status = "transferring session…"
		}
		// Work still going on: a note beside it is taken as the newer.
		status = m.withUndeferNote(swStatusStyle.Render(status), true)
		statusStyled = false
	case m.createErr != "":
		status = "create failed: " + m.createErr
		if m.createErrReopen {
			status = m.createErr
		}
		// No key clears this one, so a note beside it is taken as the newer.
		status = m.withUndeferNote(swStatusStyle.Render(status), true)
		statusStyled = false
	case len(m.transfers) > 0:
		status = m.withUndeferNote(swStatusStyle.Render(m.transfersStatus()), true)
		statusStyled = false
	case m.undeferNote != "":
		status = swDeferStyle.Render(m.undeferNote)
		statusStyled = false
	}
	statusLine := status
	if statusStyled {
		statusLine = statusStyle.Render(status)
	}
	if m.width > 0 {
		statusLine = clipLine(statusLine, m.width)
	}
	b.WriteString("\n" + statusLine + "\n")
	if m.hasNoticeRow() {
		errLine := swStatusStyle.Render(m.noticeText())
		if m.width > 0 {
			errLine = clipLine(errLine, m.width)
		}
		b.WriteString(errLine + "\n")
	}
	// Cosmetic footer, but clipped for the same reason as the rows above it:
	// consistency, and a narrow pane shouldn't wrap it either.
	footerText := "type to search sessions and actions · ↑↓ select · enter jump · → actions · esc back · space conduct/standby · ^R restart all"
	if m.filtering() {
		footerText = "↑↓ select · enter run · → actions · esc clear"
	}
	footer := swStatusStyle.Render(footerText)
	if m.width > 0 {
		footer = clipLine(footer, m.width)
	}
	b.WriteString(footer)
	return b.String()
}

// listWindow is the one place a render's list geometry is decided: the preview
// layout, and the [start, end) slice of sessions the list shows. View and
// followSelection both call it, so the scroll offset Update stores and the
// rows View draws cannot disagree.
//
// The list is capped whenever the pane has a known height — not only when the
// box is drawn. Before, a hidden or crowded-out box left the list uncapped, and
// a large fleet simply ran off the bottom of the pane with the status and
// footer lines, where no key could reach it.
//
// Under a dialog it is the lobby below that is laid out.
func (m swModel) listWindow() (lay swLayout, start, end int) {
	m = m.underDialog()
	rows, want := m.listRows()
	lay, limit := m.listLimit(want)
	if m.filtering() {
		// The filtered list has the list area, windowed by filterLines;
		// the lobby's scroll is kept for when its list comes back.
		return lay, m.scroll, m.scroll
	}
	if limit <= 0 || want <= limit {
		return lay, 0, len(rows)
	}
	// One row is held back for the "↑/↓ more" line announcing what is off
	// screen, so that line does not itself push the box off the bottom.
	start, end = swListWindow(rows, limit-1, m.sel, m.scroll)
	return lay, start, end
}

// listLimit is the layout for a list wanting want rows, and the rows the
// list area may take: the box's ListRows when it is drawn, else what the
// pane leaves, 0 when the height is unknown.
func (m swModel) listLimit(want int) (lay swLayout, limit int) {
	if !m.previewOffFor(want) {
		lay = m.boxLayout(want)
	}
	limit = lay.ListRows
	if !lay.Show {
		lay = swLayout{}
		limit = 0
		if m.height > 0 {
			// No box: the blank row above it is not spent either.
			limit = m.height - (swChromeRows - 1)
			if m.hasNoticeRow() {
				limit--
			}
			limit -= m.meterRows()
			if m.restore != nil && !m.restore.picking {
				limit--
			}
			if limit < 1 {
				limit = 1
			}
		}
	}
	return lay, limit
}

// boxLayout is the layout with the preview box drawn, for a list that wants
// want rows.
func (m swModel) boxLayout(want int) swLayout {
	return computePreviewLayout(m.height, m.hasNoticeRow(), m.meterRows(), m.restore != nil && !m.restore.picking, want)
}

// previewCrowds reports whether drawing the box would leave the fleet too few
// rows to render whole, scrolling part of it out of sight under the box.
func (m swModel) previewCrowds(want int) bool {
	lay := m.boxLayout(want)
	return lay.Show && lay.ListRows < want
}

// previewOffFor reports whether the box is off for a list wanting want rows:
// hidden with v, or closed on its own because it would crowd the fleet.
// Seeing every session matters more than seeing one session's screen, so a
// crowding box closes unless the user reopened it with v (previewPinned).
func (m swModel) previewOffFor(want int) bool {
	if m.previewHidden {
		return true
	}
	return !m.previewPinned && m.previewCrowds(want)
}

// previewOff is previewOffFor the fleet as it stands.
func (m swModel) previewOff() bool {
	_, want := m.listRows()
	return m.previewOffFor(want)
}

// listRows is each session's row count in the list, its divider included, and
// their total: what the fleet needs to render whole. While a query is typed
// the total is what the filtered list needs (filterWant), and the lobby's own
// list has no rows. Under a dialog it is the list below that counts.
func (m swModel) listRows() (rows []int, want int) {
	m = m.underDialog()
	if m.filtering() {
		return nil, m.filterWant()
	}
	return m.sessionRows(m.snap.Sessions)
}

// sessionRows is the lines each of sessions takes, as sessionLines draws
// them, and their total.
func (m swModel) sessionRows(sessions []swSession) (rows []int, want int) {
	topicW := m.rowTopicW()
	rows = make([]int, len(sessions))
	for i, sess := range sessions {
		rows[i] = 1
		if !m.compact {
			rows[i] = swSessionRows(sess, swInlineReason(sess, m.width-m.rowIdentW(), topicW, m.compact) != "")
		}
		// A divider rides on the row it sits above, so it is budgeted
		// wherever that row is: View draws it whenever that row is drawn, and
		// an unbudgeted line here would push the bottom of the pane off.
		if swDividerAt(sessions, i) != "" {
			rows[i]++
		}
		want += rows[i]
	}
	return rows, want
}

// followSelection re-derives the scroll offset after anything that can move
// the selection or change the list's room: a key, a poll, a resize, a toggle.
// It also drops a p-pin once the fleet fits beside the box again, so the next
// time the fleet outgrows it the box closes on its own once more. The whole
// fleet counts, also while a query shows less of it.
func (m *swModel) followSelection() {
	if m.previewPinned {
		if _, want := m.sessionRows(m.snap.Sessions); !m.previewCrowds(want) {
			m.previewPinned = false
		}
	}
	_, m.scroll, _ = m.listWindow()
}

// swListWindow picks the [start, end) run of sessions to show in budget rows,
// given each session's row count. It keeps sel visible while moving start as
// little as possible from prev, so the list scrolls only when the selection
// reaches an edge. When the window reaches the end of the fleet, start is
// pulled back to use any room left over — a shrinking fleet or a growing pane
// fills in from above rather than leaving blank rows under the last session.
// A single selected session taller than budget is still shown: the cursor is
// never scrolled out of sight.
func swListWindow(rows []int, budget, sel, prev int) (start, end int) {
	n := len(rows)
	if n == 0 {
		return 0, 0
	}
	sel = min(max(sel, 0), n-1)
	start = min(max(prev, 0), sel)
	sum := func(a, b int) int {
		t := 0
		for _, r := range rows[a:b] {
			t += r
		}
		return t
	}
	for start < sel && sum(start, sel+1) > budget {
		start++
	}
	used := 0
	end = start
	for end < n && used+rows[end] <= budget {
		used += rows[end]
		end++
	}
	if end <= sel {
		end = sel + 1
		return start, end
	}
	if end == n {
		for start > 0 && used+rows[start-1] <= budget {
			start--
			used += rows[start]
		}
	}
	return start, end
}

// swMoreText is the list's overflow line — how many sessions sit above and
// below the visible window — or "" when the whole fleet is on screen.
func swMoreText(above, below int) string {
	var parts []string
	if above > 0 {
		parts = append(parts, fmt.Sprintf("↑ %d more", above))
	}
	if below > 0 {
		parts = append(parts, fmt.Sprintf("↓ %d more", below))
	}
	if len(parts) == 0 {
		return ""
	}
	return "… " + strings.Join(parts, " · ")
}

// runSwitchboard is the `ondeck-head switchboard` entry point.
func runSwitchboard(stderr io.Writer) int {
	selfPane := os.Getenv("TMUX_PANE")
	if selfPane == "" {
		fmt.Fprintln(stderr, "ondeck-head switchboard must run inside tmux (start it with `ondeck switch`)")
		return 1
	}
	cfg, err := loadConfig()
	if err != nil {
		// Same rule as the session head: a config that exists but does not
		// parse must not be silently replaced by defaults.
		fmt.Fprintf(stderr, "Error loading config: %v\n", err)
		return 1
	}
	m := newSwModel(selfPane)
	m.lobbyClientsFn = swLobbyClients
	m.compactPath = lobbyCompactPath()
	m.compact = readLobbyCompact(m.compactPath)
	m.accountDirs = accountDirsOf(cfg.Claude)
	m.deferAutoNudge = cfg.Defer.AutoNudge
	m.deferPresets = cfg.Defer.Presets
	m.banner = cfg.Conductor.Banner
	m.projectDirs = slices.Clone(cfg.Launch.ProjectDirs)
	web, werr := startSwitchboardWeb(cfg, tailscaleIPv4, tailscaleStatusAllow)
	if werr != nil {
		m.webErr = werr.Error()
	} else if web != nil {
		m.web, m.headliner, m.webAddr = web.fleet, web.worker, web.addr()
		m.webPublic = cfg.Web.CloudflareAccess.Hostname
		m.remoteStatus = web.remoteStatus
		m.voiceActing = web.remote.voiceActing
	}
	// The quit path stops the page here; the restart path below stops it
	// explicitly before exec, since a deferred call never runs past one.
	defer web.stop()
	// A handoff file means the process this one is replacing wrote its
	// conductor state on the way out, seconds ago. Adopt it so the snoozes and
	// the escort survive an upgrade; anything stale is ignored and removed by
	// readConductHandoff itself.
	if c, standby, ok := readConductHandoff(defaultConductHandoffPath(), time.Now()); ok {
		m.cond = c
		m.standby = standby
	}
	p := tea.NewProgram(m, statusProgramOptions()...)
	// A defer from the glasses goes through Update like the lobby's own key;
	// answers do not (they run in the request goroutine, see serveAnswer).
	// Sleep and wake, from the phone or by voice, go through Update the same way.
	if web != nil {
		web.remote.setDeferFn(remoteDeferVia(p.Send, remoteDeferTimeout))
		web.remote.setScreenFn(voiceScreenVia(p.Send, remoteDeferTimeout))
		web.setSleepWake(p.Send)
		web.phone.setVoiceFn(remoteVoiceVia(p.Send, remoteVoiceTimeout))
	}
	final, runErr := p.Run()
	if runErr != nil {
		fmt.Fprintf(stderr, "Error: %v\n", runErr)
		return 1
	}
	// Same re-exec-after-Run contract as main()'s session-head path: the
	// terminal is restored before the replacement starts, and a failed
	// exec leaves the pane open with the reason visible.
	if fm, ok := final.(swModel); ok && fm.restart {
		_ = writeConductHandoff(defaultConductHandoffPath(), fm.cond, fm.standby, time.Now())
		web.stop()
		restartSelf(stderr)
		return 1
	}
	// A quit for good: drop the conduct option now so heads lose their chip
	// immediately instead of waiting out the staleness window. A restarting
	// lobby skips this (above) — its replacement is publishing again well
	// inside that window, so the chips never blink.
	unsetConductOption()
	return 0
}

// closeDeferPrompt leaves whichever defer prompt is open, resetting all of its
// state so the next one starts clean.
func (m *swModel) closeDeferPrompt() {
	m.deferring = false
	m.deferInput = ""
	m.deferUntil = untilPicker{}
	m.deferEditing = false
	m.deferClearing = false
	m.deferWas = ""
	m.deferEditValue = ""
	m.deferComplete.reset()
	m.deferSleeping = false
	m.sleepWait = false
	m.sleepRefused = ""
	m.deferWaking = false
	m.deferSleeperEdit = false
}

// undeferEnter is enter in the undefer prompt. A blank line clears the defer
// and says nothing; with text, the session is told why. Either way it is
// looked up by name, as the row may have moved while the user typed: gone or
// asleep, it has no pane to write to, and the prompt stays open and says so.
// It also stays, with its input, when the session cannot take typed text right
// now, since typing into a permission prompt would answer it.
func (m swModel) undeferEnter() (tea.Model, tea.Cmd) {
	input := m.deferInput
	sess, ok := m.snap.session(m.deferName)
	if !ok {
		m.pal.err = m.deferName + " is gone"
		return m, nil
	} else if sess.Sleeping {
		m.pal.err = m.deferName + " is already asleep"
		return m, nil
	}
	target := swDeferTarget(sess)
	if strings.TrimSpace(input) == "" {
		delete(m.undeferUnsent, sess.Name)
		m.closeDeferPrompt()
		return m, setDeferCmd(target, false, "")
	}
	if undeferBlocked(sess.State, sess.ClaudePane) != "" {
		return m, nil
	}
	delete(m.undeferUnsent, sess.Name) // a send that fails stores it again
	send := swUndeferCmd(target, sess.ClaudePane, sess.Name, undeferMessage(m.deferWas, input))
	m.closeDeferPrompt()
	m.undeferHoldUntil = time.Now().Add(undeferHold)
	return m, func() tea.Msg {
		msg := send()
		if done, ok := msg.(undeferDoneMsg); ok && !done.sent {
			done.text = input
			return done
		}
		return msg
	}
}

// undeferHold is how long the conductor sits out after an undefer that sends
// text. undeferCmd types the note, waits teardownKeyDelay, then presses Enter,
// and only then clears the defer mark; the head still has to publish the new
// working state on its next poll. Until then the session can read as waiting
// and undeferred, and the conductor would carry the user into the session they
// just unblocked. 3s covers the Enter delay plus that publish. A blank-enter
// clear sets no hold: carrying the user to a silently cleared session is the
// intended behaviour.
const undeferHold = 3 * time.Second

// openDeferPrompt is `d` on sess, and the switcher's Defer…/Undefer…. Both
// directions ask first: deferring for the blocker, clearing for what
// unblocked it (so the session can be told).
func (m *swModel) openDeferPrompt(sess swSession) {
	m.deferring = true
	m.deferInput = ""
	m.deferUntil = untilPicker{}
	m.deferEditing = false
	m.deferClearing = sess.Deferred
	m.deferWas = ""
	if sess.Deferred {
		m.deferWas = sess.DeferReason
		m.deferInput = m.undeferUnsent[sess.Name]
	}
	m.deferEditValue = ""
	m.deferComplete.reset()
	m.deferName = sess.Name
}

// openDeferEdit is `D` on sess, and the switcher's "Edit blocker…": edit the
// blocker without clearing the defer. The same prompt `d` opens, pre-filled
// with what is recorded now, so a blocker that moved on ("waiting on Ana" →
// "waiting on CI") can be corrected in place instead of cleared and
// re-typed. On a session that isn't deferred there is nothing to edit, so
// this is `d`'s prompt with an empty line.
func (m *swModel) openDeferEdit(sess swSession) {
	m.deferring = true
	m.deferInput = ""
	m.deferUntil = untilPicker{}
	m.deferClearing = false
	m.deferWas = ""
	m.deferEditing = sess.Deferred
	m.deferEditValue = ""
	m.deferComplete.reset()
	if sess.Deferred {
		m.deferInput = sanitizeDeferReason(sess.DeferReason)
		m.deferEditValue = deferOnValue
		if sess.DeferWait {
			m.deferEditValue = deferWaitValue
		}
	}
	m.deferName = sess.Name
}

// restartFleet is ctrl+r, and the palette's "Restart all heads": restart
// every session head, then self. A second press while a sweep is already in
// flight is a no-op (nil): dispatching another would race two goroutines'
// send-keys against each other and double the sends.
func (m *swModel) restartFleet() tea.Cmd {
	if m.fleetRestarting {
		return nil
	}
	m.fleetRestarting = true
	return swRestartFleetCmd(m.snap.Sessions)
}

// conductorFree reports whether nothing in the lobby asks the conductor to
// sit out: standby, a prompt or picker open, a launch or wake in flight, the
// undefer hold.
func (m swModel) conductorFree(now time.Time) bool {
	return !m.standby && !m.creating && m.reopen == nil && m.transfer == nil && !m.pal.active() && !m.createBusy && !m.deferring &&
		!m.undeferHeld(now) && !m.helpVisible && !(m.restore != nil && m.restore.picking) && len(m.wakeSwitching) == 0
}

// applyNextRequest carries out a pending "Next waiting session": the
// conductor's next (conductor.next) when it is free to act, else the lobby,
// which is where leaving for the lobby would have landed too. ok=false with
// nothing pending.
func (m *swModel) applyNextRequest(now time.Time) (swAction, bool) {
	client := m.nextReq
	if client == "" {
		return swAction{}, false
	}
	m.nextReq = ""
	if _, ok := m.snap.Clients[client]; !ok || m.snap.Lobby == "" {
		return swAction{}, false
	}
	if !m.conductorFree(now) {
		return swAction{Client: client, Target: m.snap.Lobby}, true
	}
	return m.cond.next(m.snap, client, now)
}

// undeferHeld reports whether an undefer's hold is still live at now.
func (m swModel) undeferHeld(now time.Time) bool {
	return now.Before(m.undeferHoldUntil)
}

// swDeferTarget is the tmux target the lobby toggles @claudemux_defer on.
// The head pane id, not the session name: set-option's -t is a target-PANE,
// and tmux resolves a bare name by trying a window-name PREFIX match in the
// caller's own session before it tries session names. The lobby's window is
// "ondeck-head" ("claudemux-head" before the rename), so a session named
// "claudemux" resolved to the lobby's own window and the toggle landed on the switchboard session instead —
// the only session in the fleet it could happen to, and the one it did. A
// pane id is unambiguous; the head's own d key already targets one. The
// fallback is the explicit "=name:" session form for a row that has no head
// pane recorded, which tmux resolves as a session and nothing else. The "="
// keeps it to that name: without it, once "web" has closed, "web:" is "web-2".
func swDeferTarget(sess swSession) string {
	if sess.HeadPane != "" {
		return sess.HeadPane
	}
	return "=" + sess.Name + ":"
}

// swSwitchTarget is the tmux target the lobby switches a client to. The
// trailing colon is required for the same reason swDeferTarget takes a pane id:
// tmux resolves a bare name by window-name PREFIX in the caller's session
// before session names, and the lobby's window is the head's name — so a
// session named "ondeck", or "claudemux" with a lobby started before the
// rename, can resolve to the lobby's own window. Empty in, empty out: ":"
// alone means "the current session", which would be a silent no-op escort
// rather than a visible failure.
func swSwitchTarget(session string) string {
	if session == "" {
		return ""
	}
	return session + ":"
}
