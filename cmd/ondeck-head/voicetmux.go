package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// `voice propose tmux ARGS...` and `voice look ARGS...`: one tmux command,
// given as arguments and never as a shell string.
//
// tmux itself is loose about targets: it takes a name as a prefix or a
// pattern, falls back to the current pane, and with display-message answers
// for the active window when the one asked for is not there. So a target is
// resolved here, strictly, to IDs, and the command runs on those IDs: what
// was read back is what it acts on, even if a name moves in between.

const (
	// voiceOutputMax caps a command's output, in characters.
	voiceOutputMax = 4000
	// voiceTmuxRead caps what is read of it, in bytes: enough for
	// voiceOutputMax characters after the escapes are gone.
	voiceTmuxRead = 64 << 10
	// voiceNoteMax caps tmux's error text in a note, in characters.
	voiceNoteMax = 300
	// voiceWindowMax caps a window's name in a TARGET line.
	voiceWindowMax = 60
)

// voiceTmuxTimeout is how long a proposed command may take before it is
// reported as started. A variable for the tests.
var voiceTmuxTimeout = 15 * time.Second

// voiceTmuxOut is what one tmux command printed and its exit status. Cut
// means there was more than voiceTmuxRead.
type voiceTmuxOut struct {
	Out, Err string
	Exit     int
	Cut      bool
}

// voiceTmuxFn runs one tmux command. A non-zero exit is not an error; not
// getting to one is, context.DeadlineExceeded when the time ran out.
type voiceTmuxFn func(ctx context.Context, args ...string) (voiceTmuxOut, error)

// voiceTmuxOn runs tmux with the given options before each command. The
// lobby uses none; tests name a server of their own.
func voiceTmuxOn(server ...string) voiceTmuxFn {
	return func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		var stdout, stderr cappedBuffer
		cmd := exec.CommandContext(ctx, "tmux", append(append([]string{}, server...), args...)...)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		// Anything still holding the pipes must not hold the lobby.
		cmd.WaitDelay = 500 * time.Millisecond
		err := cmd.Run()
		out := voiceTmuxOut{Out: stdout.String(), Err: stderr.String(), Cut: stdout.cut || stderr.cut}
		if err != nil && ctx.Err() != nil {
			return out, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			// -1 is a client killed by a signal.
			out.Exit = exit.ExitCode()
			return out, nil
		}
		return out, err
	}
}

// cappedBuffer keeps the first voiceTmuxRead bytes written to it.
type cappedBuffer struct {
	bytes.Buffer
	cut bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := voiceTmuxRead - b.Len(); n > room {
		p, b.cut = p[:room], true
	}
	b.Buffer.Write(p)
	return n, nil
}

// voiceTmuxSpec is a tmux command's name and flags, from its own usage text.
type voiceTmuxSpec struct {
	name  string
	flags map[byte]bool   // flags that take no value
	vals  map[byte]string // flags that take one -> the usage's word for it
}

var (
	voiceUsageFlags = regexp.MustCompile(`\[-([A-Za-z0-9]+(?:\|-[A-Za-z0-9]+)*)\]`) // "[-ab]" or "[-a|-b]"
	voiceUsageVal   = regexp.MustCompile(`\[-([A-Za-z0-9]) ([^\]]+)\]`)
)

// voiceTmuxSpecOf looks a command up by name, alias or unique prefix, as
// tmux would.
func (h *remoteHub) voiceTmuxSpecOf(ctx context.Context, name string) (voiceTmuxSpec, string) {
	if name == "" || strings.HasPrefix(name, "-") {
		// An option of tmux itself, such as another server's -L.
		return voiceTmuxSpec{}, "bad request"
	}
	out, err := h.tmuxFn(ctx, "list-commands", "-F", "#{command_list_name}\t#{command_list_usage}", name)
	if err != nil {
		teardownLogf("remote: voice looking up tmux %q: %v", name, err)
		return voiceTmuxSpec{}, "error"
	}
	full, usage, ok := strings.Cut(strings.TrimRight(out.Out, "\n"), "\t")
	if out.Exit != 0 || !ok || full == "" || strings.Contains(usage, "\n") {
		return voiceTmuxSpec{}, "bad request"
	}
	s := voiceTmuxSpec{name: full, flags: map[byte]bool{}, vals: map[byte]string{}}
	for _, m := range voiceUsageFlags.FindAllStringSubmatch(usage, -1) {
		for i := range len(m[1]) {
			if f := m[1][i]; f != '|' && f != '-' {
				s.flags[f] = true
			}
		}
	}
	for _, m := range voiceUsageVal.FindAllStringSubmatch(usage, -1) {
		s.vals[m[1][0]] = m[2]
	}
	for _, f := range []byte(voiceUnlistedFlags[full]) {
		s.flags[f] = true
	}
	return s, ""
}

// voiceUnlistedFlags are flags tmux 3.8a takes, and its manual names, but its
// usage text leaves out.
var voiceUnlistedFlags = map[string]string{
	"choose-buffer": "y", "choose-client": "y", "choose-tree": "iy",
	"list-buffers": "r", "list-clients": "r", "load-buffer": "w",
}

// voiceOptionalVal are the flags whose value may be left out, which the usage
// text does not show (tmux 3.8a; every other flag with a value was checked to
// demand it).
var voiceOptionalVal = map[string]string{"resize-pane": "DLRU", "move-pane": "DLRU"}

// targetType says what kind of target flag f's value is: "session",
// "window", "pane", "client", or "" when it is not one.
func (s voiceTmuxSpec) targetType(f byte) string {
	from, what, _ := strings.Cut(s.vals[f], "-")
	switch from {
	case "target", "src", "dst", "source":
		switch what {
		case "session", "window", "pane", "client":
			return what
		}
	}
	return ""
}

// voiceTmuxCmd is one parsed command. args are those after the name, as given.
type voiceTmuxCmd struct {
	voiceTmuxSpec
	args    []string
	set     map[byte]bool
	targets []voiceTargetArg // in the order given
	lastAt  int              // switch-client: which of args holds -l
	first   int              // which of args is the first that is no flag, len(args) if none
	window  string           // new-window: the name of -n
}

// voiceTargetArg is a target the command names: args[at] is its value. With
// from set it names none, but still acts on one: the session its terminal was
// on before ("last") or is on ("on"). Then -t is added when it runs.
type voiceTargetArg struct {
	flag byte
	typ  string
	at   int
	from string
}

// parseVoiceTmux reads args as tmux's own parser does: flags may be joined,
// a value may follow its flag directly, and the first argument that is not a
// flag, or "--", ends them. A target is held to more: its flag stands alone
// and is given once, so there is no doubt what is named.
func parseVoiceTmux(s voiceTmuxSpec, args []string) (voiceTmuxCmd, string) {
	c := voiceTmuxCmd{voiceTmuxSpec: s, args: args, set: map[byte]bool{}, first: len(args)}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			c.first = i + 1
			break
		}
		if len(a) < 2 || a[0] != '-' {
			c.first = i
			break
		}
		for j := 1; j < len(a); j++ {
			f := a[j]
			if s.vals[f] == "" {
				if !s.flags[f] {
					return c, "bad request"
				}
				c.set[f] = true
				if f == 'l' {
					c.lastAt = i
				}
				continue
			}
			typ := s.targetType(f)
			if typ != "" && len(a) != 2 {
				return c, "no_target"
			}
			if typ != "" && c.set[f] {
				return c, "bad request"
			}
			c.set[f] = true
			if j+1 < len(a) {
				if f == 'n' {
					c.window = a[j+1:]
				}
				break // the rest of a is the value
			}
			if strings.IndexByte(voiceOptionalVal[s.name], f) >= 0 && (i+1 == len(args) || strings.HasPrefix(args[i+1], "-")) {
				break
			}
			if i++; i == len(args) {
				return c, "bad request"
			}
			if f == 'n' {
				c.window = args[i]
			}
			if typ != "" {
				c.targets = append(c.targets, voiceTargetArg{flag: f, typ: typ, at: i})
			}
			break
		}
	}
	if s.name == "switch-client" {
		return c.switchTarget()
	}
	if c.ignoresTarget() {
		return c, "bad request"
	}
	return c, ""
}

// any reports whether one of flags was given.
func (c voiceTmuxCmd) any(flags string) bool {
	for i := range len(flags) {
		if c.set[flags[i]] {
			return true
		}
	}
	return false
}

// ignoresTarget reports whether tmux would take the command and pass over a
// target it names, which would then be read out and not be what it acts on.
// Said without that target, the command does the same. The commands with a
// scope are checkVoiceScope's.
func (c voiceTmuxCmd) ignoresTarget() bool {
	switch c.name {
	case "show-environment":
		return c.set['t'] && c.set['g']
	case "swap-pane":
		return c.set['s'] && c.any("UD")
	case "move-window":
		return c.set['s'] && c.set['r']
	case "detach-client":
		return c.set['s'] && c.set['t']
	case "send-keys":
		return c.set['t'] && c.set['K'] // the keys go to the terminal of -c
	}
	return false
}

// voiceScoped are the commands that act on one session, window or pane unless
// a flag widens them.
var voiceScoped = map[string]bool{
	"set-option": true, "set-window-option": true, "set-environment": true, "set-hook": true,
	"show-options": true, "show-window-options": true, "show-hooks": true,
}

// checkVoiceScope holds a scoped command to naming its target. -g widens it to
// every session, and then tmux passes over a -t; but not beside -p, which
// still means one pane, -R, which runs a hook there, -F, which fills a format
// in from there, or -U, which reaches into its window. -s widens it only for
// a server option: any other is set on the current session all the same.
func (h *remoteHub) checkVoiceScope(ctx context.Context, c voiceTmuxCmd) string {
	if !voiceScoped[c.name] {
		return ""
	}
	wide := !c.any("pFUR")
	switch {
	case wide && c.set['g'] && c.set['t']:
		return "bad request"
	case c.set['t'], wide && c.set['g']:
		return ""
	case !wide || !c.set['s']:
		return "no_target"
	}
	if c.first >= len(c.args) {
		if c.name == "show-options" {
			return "" // lists the server's options
		}
		return "no_target"
	}
	server, err := h.isServerOption(ctx, c.args[c.first])
	switch {
	case err != nil:
		teardownLogf("remote: voice listing server options: %v", err)
		return "error"
	case !server:
		return "no_target"
	}
	return ""
}

// isServerOption reports whether tmux keeps the option name, written in full,
// for the whole server when it is given with -s. A user option (@x) it does.
func (h *remoteHub) isServerOption(ctx context.Context, name string) (bool, error) {
	if !voiceOptionName.MatchString(name) {
		return false, nil
	}
	if name[0] == '@' {
		return true, nil
	}
	names, err := h.serverOptions(ctx)
	name, _, _ = strings.Cut(name, "[")
	return slices.Contains(names, name), err
}

// serverOptions are the names of tmux's own options for the whole server,
// arrays without their index.
func (h *remoteHub) serverOptions(ctx context.Context) ([]string, error) {
	out, err := h.tmuxFn(ctx, "show-options", "-s")
	if err != nil {
		return nil, err
	}
	if out.Exit != 0 {
		return nil, fmt.Errorf("show-options: exit status %d", out.Exit)
	}
	var names []string
	for _, l := range strings.Split(out.Out, "\n") {
		name, _, _ := strings.Cut(l, " ")
		if name, _, _ = strings.Cut(name, "["); name != "" && name[0] != '@' {
			names = append(names, name)
		}
	}
	return names, nil
}

// setsServerOption reports whether c may set an option that tmux keeps for the
// whole server. Such a one it sets there whatever the flags and -t say, and it
// takes the beginning of a name for the name. When that can't be told, it may.
func (h *remoteHub) setsServerOption(ctx context.Context, c voiceTmuxCmd) bool {
	if c.name != "set-option" && c.name != "set-window-option" || c.first >= len(c.args) {
		return false
	}
	name := c.args[c.first]
	// prefix is a session's own option, and the one whose full name begins a
	// server option's (prefix-timeout). tmux takes a full name first.
	if name == "" || name[0] == '@' || name == "prefix" {
		return false
	}
	if strings.Contains(name, "#") {
		return true // a format, which tmux fills in first
	}
	names, err := h.serverOptions(ctx)
	if err != nil {
		teardownLogf("remote: voice listing server options: %v", err)
		return true
	}
	name, _, _ = strings.Cut(name, "[")
	return slices.ContainsFunc(names, func(s string) bool { return strings.HasPrefix(s, name) })
}

// switchTarget settles where a switch-client goes. tmux ignores -t beside -l,
// -n, -p or -T, so together they would read back a session it does not go to.
// With -r and nothing else it does not stay put, as one would think, but goes
// to the current session, which is the lobby's: there its own is meant.
func (c voiceTmuxCmd) switchTarget() (voiceTmuxCmd, string) {
	n := 0
	for _, f := range []byte("tlnpT") {
		if c.set[f] {
			n++
		}
	}
	switch {
	case n > 1:
		return c, "bad request"
	case c.set['l']:
		c.targets = append(c.targets, voiceTargetArg{flag: 't', typ: "session", from: "last"})
	case n == 0 && c.set['r']:
		c.targets = append(c.targets, voiceTargetArg{flag: 't', typ: "session", from: "on"})
	case n == 0:
		return c, "no_target"
	}
	return c, ""
}

// voiceNoTargetNeeded are the commands that may leave -t out: they act on the
// whole server, make something new, or only show something. server-access is
// here because its usage lists a -t that tmux then refuses.
var voiceNoTargetNeeded = map[string]bool{
	"run-shell": true, "if-shell": true, "display-message": true, "new-session": true, "source-file": true,
	"bind-key": true, "server-access": true,
}

// namesTarget reports whether the command names everything it acts on. What
// it left out tmux would fill in with the current pane or client, which is
// the lobby's or whichever was used last, and nobody would have read it back.
// checkVoiceScope does the same for the commands with a scope.
func (c voiceTmuxCmd) namesTarget() bool {
	if c.targetType('t') == "" || c.set['t'] || voiceNoTargetNeeded[c.name] || voiceScoped[c.name] ||
		strings.HasPrefix(c.name, "list-") || strings.HasPrefix(c.name, "show-") {
		return c.namesSource()
	}
	switch c.name {
	case "detach-client":
		return c.set['s'] // every client of a session
	case "send-keys":
		return c.set['K'] && c.set['c']
	case "set-buffer", "load-buffer":
		return !c.set['w'] // only -w goes to a terminal's clipboard
	case "switch-client":
		return c.set['c'] // switchTarget has seen to the rest
	}
	return false
}

// namesSource is namesTarget for the other thing some commands act on.
func (c voiceTmuxCmd) namesSource() bool {
	switch c.name {
	case "join-pane", "link-window", "swap-window", "break-pane":
		return c.set['s']
	case "swap-pane": // -U and -D swap with a neighbour
		return c.any("sUD")
	case "move-window": // -r renumbers
		return c.any("sr")
	case "move-pane": // the others move a floating pane in place
		return c.any("sDLRUXYPMz")
	case "switch-client", "display-popup", "display-menu":
		return c.set['c']
	}
	return true
}

// voiceTarget is what a target resolved to. Two are the same target only if
// they are equal in all but what is only read out, and the episode when either
// has none (same).
type voiceTarget struct {
	session, sid, wid, pane string
	pid, program            string
	winIndex, winName       string // to read out; wid says which window it is
	index                   string // where a window will be made: a free index, or voiceNextFree
	mode                    string // pane_in_mode, "0" for none; only typing cares (readVoiceTargets)
	client, on, last        string // a terminal, the session on it and the one before
	screen                  string // what the agent's prompt or dialog shows (voiceScreenOf)
	episode                 string // since when the agent waits at that dialog, "" when it is not known to
	pin                     string // what the command is given: IDs, not names
}

func (t voiceTarget) same(u voiceTarget) bool {
	// He may look at another session without it being another terminal.
	t.on, u.on, t.last, u.last = "", "", "", ""
	// A window's name follows its topic, and its index the others'.
	t.winIndex, u.winIndex, t.winName, u.winName = "", "", "", ""
	t.mode, u.mode = "", ""
	// A background agent's dialog can be up for a while before the state says
	// so, and any record hides it again: only two waits can be told apart.
	if t.episode == "" || u.episode == "" {
		t.episode, u.episode = "", ""
	}
	return t == u
}

// line reads the target out. role is "", or which of two it is.
func (t voiceTarget) line(role string) string {
	if t.client != "" {
		return fmt.Sprintf("TARGET terminal %s, on %s", stripControls(t.client), stripControls(t.on))
	}
	if role != "" {
		role = "(" + role + ") "
	}
	name := stripControls(t.session)
	if t.index == voiceNextFree {
		return fmt.Sprintf("TARGET %s%s (%s), a new window at the next free index", role, name, spokenName(name))
	}
	if t.index != "" {
		return fmt.Sprintf("TARGET %s%s (%s), window %s, not there yet", role, name, spokenName(name), t.index)
	}
	return fmt.Sprintf("TARGET %s%s (%s), window %s (%s), pane %s running %s", role, name, spokenName(name),
		t.winIndex, voiceOneLine(t.winName, voiceWindowMax), t.pane, stripControls(t.program))
}

// role is which of the command's two ends target i is, "" when it has one.
func (c voiceTmuxCmd) role(i int) string {
	source := false
	for _, a := range c.targets {
		source = source || c.isSource(a)
	}
	switch {
	case c.isSource(c.targets[i]):
		return "source"
	case source, c.name == "switch-client":
		return "destination"
	}
	return ""
}

func (c voiceTmuxCmd) isSource(a voiceTargetArg) bool {
	return strings.HasPrefix(c.vals[a.flag], "src-") || strings.HasPrefix(c.vals[a.flag], "source-")
}

var (
	voiceIDTarget  = regexp.MustCompile(`^(?:%\d+|@\d+(?:\.[^.:]*)?)$`)
	voiceSessionID = regexp.MustCompile(`^\$\d+$`)
	voiceDigits    = regexp.MustCompile(`^\d+$`)
	// voiceWindowWord is a window by ID or in tmux's own words. In full: tmux
	// takes "{las" or "^x" for the beginning of a name.
	voiceWindowWord = regexp.MustCompile(`^(?:@\d+|[\^$!]|[+-]\d*|\{(?:start|end|last|next|previous)\})$`)
)

// voiceNextFree is the index of a window that goes wherever there is room.
const voiceNextFree = "next"

// voiceTargetUse is how a command reads a target, beyond its type.
type voiceTargetUse int

const (
	useThing   voiceTargetUse = iota // the thing itself
	usePlace                         // where a window will go, which may be a free index
	useBeside                        // the window another will go next to
	useSession                       // only the session, whatever else is named
)

// selects reports whether the command may go to a window that is there rather
// than make one: new-window -S with a name. Given a session it looks for the
// name; given a window that exists it goes to that, and -k does nothing.
func (c voiceTmuxCmd) selects() bool {
	return c.name == "new-window" && c.set['S'] && c.window != ""
}

// use is how the command reads target a.
func (c voiceTmuxCmd) use(a voiceTargetArg) voiceTargetUse {
	if a.flag != 't' {
		return useThing
	}
	switch c.name {
	case "move-window", "new-window", "link-window", "break-pane":
		switch {
		case c.name == "move-window" && c.set['r']:
			return useSession
		case c.any("ab") && !c.selects():
			return useBeside
		}
		return usePlace
	case "select-window":
		if c.any("lnp") {
			return useSession
		}
	}
	return useThing
}

// voiceRelativeWindow counts from the current window. Where a window is to
// be placed tmux counts indexes, and elsewhere windows, so the same words
// name two places.
var voiceRelativeWindow = regexp.MustCompile(`^(?:[+-]\d*|\{(?:next|previous)\})$`)

// plainIndex writes a window index the one way tmux prints it: "02" is 2.
// Not ok is a number too large to be one.
func plainIndex(digits string) (string, bool) {
	n, err := strconv.ParseInt(digits, 10, 32)
	return strconv.FormatInt(n, 10), err == nil
}

// resolveVoiceTarget finds what given means as a target of type typ, read
// as use says. The refusal is "gone" when it is not there, or when tmux would
// have taken it for something else, and "bad request" when it says more or
// other than tmux would read.
func (h *remoteHub) resolveVoiceTarget(ctx context.Context, typ, given string, use voiceTargetUse) (voiceTarget, string) {
	if typ == "client" {
		return h.resolveVoiceClient(ctx, given)
	}
	// query is given with the session's name marked exact ("=name:"), which
	// also stops tmux trying it as a window's name first.
	var query, name, id, rest string
	switch {
	case voiceIDTarget.MatchString(given):
		query, id = given, given
	default:
		bare, exact := strings.CutPrefix(given, "=")
		var colon bool
		if name, rest, colon = strings.Cut(bare, ":"); !colon {
			var dot bool
			if name, rest, dot = strings.Cut(bare, "."); dot {
				rest = "." + rest
			}
		}
		if name == "" {
			return voiceTarget{}, "gone"
		}
		query = "=" + name + ":"
		if !exact && name[0] == '$' {
			if !voiceSessionID.MatchString(name) {
				return voiceTarget{}, "gone"
			}
			query, id = name+":", name
		}
	}
	window, pane, hasPane := strings.Cut(rest, ".")
	window = strings.TrimPrefix(window, "=")
	// An index too: when there is none, tmux looks for a window whose name
	// begins with it or, marked exact, is it. winIndex below tells them apart.
	index := voiceDigits.MatchString(window)
	if index {
		var ok bool
		if window, ok = plainIndex(window); !ok {
			return voiceTarget{}, "gone"
		}
	}
	places := use == usePlace || use == useBeside
	if use == useSession && (name == "" || rest != "") || places && voiceRelativeWindow.MatchString(window) {
		return voiceTarget{}, "bad request"
	}
	exactWindow := window
	if window != "" && !voiceWindowWord.MatchString(window) {
		exactWindow = "=" + window
	}
	if hasPane {
		pane = "." + pane
	}

	t, found, err := h.voiceTmuxFacts(ctx, query+exactWindow+pane)
	if index && t.winIndex != window {
		found = false
	}
	if err == nil && !found && use == usePlace && !hasPane && index {
		if t, found, err = h.voiceTmuxFacts(ctx, query); found {
			t = voiceTarget{session: t.session, sid: t.sid, index: window}
		}
	}
	if err != nil {
		teardownLogf("remote: voice resolving %q: %v", given, err)
		return voiceTarget{}, "error"
	}
	// The queries are exact already; this is the check that they were.
	byID := id != "" && (id == t.sid || id == t.pane || id == t.wid || strings.HasPrefix(id, t.wid+"."))
	if !found || !byID && (id != "" || t.session != name) {
		return voiceTarget{}, "gone"
	}
	whole := name != "" && rest == "" // names a session, not a window or pane of it
	if use == usePlace && whole {
		t = voiceTarget{session: t.session, sid: t.sid, index: voiceNextFree}
	}
	switch {
	case t.index == voiceNextFree:
		t.pin = t.sid + ":"
	case t.index != "":
		t.pin = t.sid + ":" + t.index
	case places:
		// The index found, not the words given: tmux reads digits here as an
		// index and nothing else.
		t.pin = t.sid + ":" + t.winIndex
	case typ == "session" && whole || use == useSession:
		t.pin = t.sid
	case typ == "window":
		t.pin = t.sid + ":" + t.wid
		// A window can be linked twice into one session, and its ID then
		// means the first.
		at, there, err := h.voiceTmuxFacts(ctx, t.pin)
		if err != nil {
			teardownLogf("remote: voice resolving %q: %v", given, err)
			return voiceTarget{}, "error"
		}
		if !there {
			return voiceTarget{}, "gone"
		}
		if at.winIndex != t.winIndex {
			t.pin = t.sid + ":=" + t.winIndex
		}
	default:
		t.pin = t.sid + ":" + t.wid + "." + t.pane
	}
	return t, ""
}

const voiceFactsFormat = "#{session_id}\t#{window_id}\t#{pane_id}\t#{pane_pid}\t#{window_index}\t#{window_name}\t#{pane_current_command}\t#{pane_in_mode}\t#{session_name}"

// voiceTmuxFacts asks tmux what query is. display-message alone would answer
// for the active pane when the window or pane named is not there, so
// has-session goes first: it fails on any part that is missing, and then the
// rest of the line does not run.
func (h *remoteHub) voiceTmuxFacts(ctx context.Context, query string) (voiceTarget, bool, error) {
	out, err := h.tmuxFn(ctx, "has-session", "-t", query, ";", "display-message", "-p", "-t", query, voiceFactsFormat)
	if err != nil || out.Exit != 0 {
		return voiceTarget{}, false, err
	}
	f := strings.SplitN(strings.TrimSuffix(out.Out, "\n"), "\t", 9)
	if len(f) != 9 || f[0] == "" || f[1] == "" || f[2] == "" {
		return voiceTarget{}, false, nil
	}
	return voiceTarget{sid: f[0], wid: f[1], pane: f[2], pid: f[3], winIndex: f[4], winName: f[5], program: f[6], mode: f[7], session: f[8]}, true, nil
}

// resolveVoiceClient finds the attached terminal with exactly that name.
func (h *remoteHub) resolveVoiceClient(ctx context.Context, given string) (voiceTarget, string) {
	out, err := h.tmuxFn(ctx, "list-clients", "-F", "#{client_name}\t#{client_pid}\t#{client_last_session}\t#{client_session}")
	if err != nil {
		teardownLogf("remote: voice listing terminals: %v", err)
		return voiceTarget{}, "error"
	}
	for _, l := range strings.Split(out.Out, "\n") {
		if f := strings.SplitN(l, "\t", 4); out.Exit == 0 && len(f) == 4 && f[0] != "" && f[0] == given {
			return voiceTarget{client: f[0], pid: f[1], last: f[2], on: f[3], pin: f[0]}, ""
		}
	}
	return voiceTarget{}, "gone"
}

// resolveVoiceTargets resolves every target c names, in order.
func (h *remoteHub) resolveVoiceTargets(ctx context.Context, c voiceTmuxCmd) ([]voiceTarget, string) {
	var out []voiceTarget
	for _, a := range c.targets {
		var given string
		switch a.from {
		case "":
			given = c.args[a.at]
		default: // the terminal is the only other target, and before this one
			if given = "=" + out[0].last + ":"; a.from == "on" {
				given = "=" + out[0].on + ":"
			}
		}
		t, refused := h.resolveVoiceTarget(ctx, a.typ, given, c.use(a))
		if refused != "" {
			return nil, refused
		}
		out = append(out, t)
	}
	return out, ""
}

// pinned is the argv to run: c with each target given as the IDs it
// resolved to.
func (c voiceTmuxCmd) pinned(targets []voiceTarget) []string {
	args, added := append([]string{}, c.args...), []string(nil)
	for i, a := range c.targets {
		if a.from == "" {
			args[a.at] = targets[i].pin
			continue
		}
		added = []string{"-t", targets[i].pin}
		if a.from == "last" {
			// -t in place of -l, which would look again.
			if args[c.lastAt] = strings.Replace(args[c.lastAt], "l", "", 1); args[c.lastAt] == "-" {
				args = append(args[:c.lastAt:c.lastAt], args[c.lastAt+1:]...)
			}
		}
	}
	return append(append([]string{c.name}, added...), args...)
}

// voiceSeparates reports whether tmux would read arg as the end of a command:
// it ends in a ";" with no backslash before it.
func voiceSeparates(arg string) bool {
	return strings.HasSuffix(arg, ";") && !strings.HasSuffix(arg, `\;`)
}

// checkVoiceArgs refuses what cannot be one tmux command.
func checkVoiceArgs(args []string) string {
	if len(args) == 0 {
		return "bad request"
	}
	for _, a := range args {
		if strings.Contains(a, "\x00") {
			return "bad request"
		}
	}
	for _, a := range args {
		if voiceSeparates(a) {
			return "several"
		}
	}
	return ""
}

// proposeTmux is the "tmux" kind: any one tmux command.
func (h *remoteHub) proposeTmux(ctx context.Context, args []string) (voiceDraft, string) {
	if refused := checkVoiceArgs(args); refused != "" {
		return voiceDraft{}, refused
	}
	spec, refused := h.voiceTmuxSpecOf(ctx, args[0])
	if refused != "" {
		return voiceDraft{}, refused
	}
	c, refused := parseVoiceTmux(spec, append([]string{}, args[1:]...))
	if refused != "" {
		return voiceDraft{}, refused
	}
	if !c.namesTarget() {
		return voiceDraft{}, "no_target"
	}
	if refused := h.checkVoiceScope(ctx, c); refused != "" {
		return voiceDraft{}, refused
	}
	targets, warns, refused := h.readVoiceTargets(ctx, c)
	if refused != "" {
		return voiceDraft{}, refused
	}
	var lines []string
	for i, t := range targets {
		line := t.line(c.role(i))
		if t.index == voiceNextFree && c.selects() {
			name := stripControls(t.session)
			line = fmt.Sprintf("TARGET %s (%s), window %s if it exists, else a new one", name, spokenName(name), voiceOneLine(c.window, voiceWindowMax))
		}
		lines = append(lines, line)
	}
	command := "COMMAND tmux " + c.name
	for _, a := range c.args {
		command += " " + voiceShellQuote(a)
	}
	lines = append(lines, command)
	for _, w := range append(h.voiceEndWarnings(ctx, c, targets), warns...) {
		lines = append(lines, "WARN "+w)
	}
	if c.name == "send-keys" && !c.set['l'] {
		for _, a := range c.args[min(c.first, len(c.args)):] {
			if strings.ContainsRune(a, ' ') && voiceMaybeKey.MatchString(a) {
				lines = append(lines, "WARN tmux may read that text as a key and not type it; give it with -l")
				break
			}
		}
	}
	return voiceDraft{lines: lines, run: func(ctx context.Context) voiceRunResult {
		return h.runVoiceTmux(ctx, c, targets)
	}, standing: func(ctx context.Context) (voiceGrant, string, bool) {
		return h.voiceStanding(ctx, c, targets)
	}, runStanding: func(ctx context.Context, g voiceGrant) voiceRunResult {
		return h.runVoiceStanding(ctx, c, targets, g)
	}}, ""
}

// readVoiceTargets resolves c's targets and reads what the agent's prompt
// shows wherever c could reach it, with the warnings that calls for.
func (h *remoteHub) readVoiceTargets(ctx context.Context, c voiceTmuxCmd) (targets []voiceTarget, warns []string, refused string) {
	targets, refused = h.resolveVoiceTargets(ctx, c)
	seen := map[string]bool{}
	for i := range targets {
		t := &targets[i]
		types, copying := c.types(c.targets[i]), false
		if types {
			var w []string
			w, copying = h.voiceTypingWarnings(c, *t)
			warns = append(warns, w...)
		}
		if copying {
			t.screen = "copy mode"
		}
		sess, ok := h.lookup(t.session)
		if !ok || t.client != "" || sess.ClaudePane == "" || t.index != "" || c.targets[i].typ == "pane" && t.pane != sess.ClaudePane {
			continue
		}
		mark, episode, w := h.voiceScreenOf(sess, types)
		t.screen += "\x00" + mark
		t.episode = episode
		if !seen[sess.Name] {
			warns = append(warns, w...)
		}
		seen[sess.Name] = true
	}
	return targets, warns, refused
}

// runVoiceTmux runs c if every target is still what was read back. It
// resolves them again from what was given, so a name that now means something
// else is noticed, and then runs on the IDs.
func (h *remoteHub) runVoiceTmux(ctx context.Context, c voiceTmuxCmd, was []voiceTarget) voiceRunResult {
	if refused := h.checkVoiceTargets(ctx, c, was); refused != "" {
		return voiceRunResult{Result: refused}
	}
	run, cancel := context.WithTimeout(ctx, voiceTmuxTimeout)
	defer cancel()
	out, err := h.tmuxFn(run, c.pinned(was)...)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return voiceRunResult{Result: "started", Output: voiceTmuxText(out.Out, out.Err, out.Cut)}
	case err != nil:
		return voiceRunResult{Result: "failed", Note: voiceOneLine(err.Error(), voiceNoteMax), Output: voiceTmuxText(out.Out, out.Err, out.Cut)}
	case out.Exit != 0:
		return voiceTmuxFailed(out)
	}
	return voiceRunResult{Result: "done", Output: voiceTmuxText(out.Out, out.Err, out.Cut)}
}

// checkVoiceTargets refuses when any target is not what was read back.
func (h *remoteHub) checkVoiceTargets(ctx context.Context, c voiceTmuxCmd, was []voiceTarget) (refused string) {
	ctx, cancel := context.WithTimeout(ctx, voiceProposeBudget)
	defer cancel()
	now, _, refused := h.readVoiceTargets(ctx, c)
	if refused != "" {
		return refused
	}
	for i := range was {
		if !was[i].same(now[i]) {
			return "changed"
		}
	}
	return ""
}

func voiceTmuxFailed(out voiceTmuxOut) voiceRunResult {
	note := fmt.Sprintf("exit status %d", out.Exit)
	if msg := voiceOneLine(out.Err, voiceNoteMax); msg != "" {
		note += ": " + msg
	}
	return voiceRunResult{Result: "failed", Note: note, Output: voiceTmuxText(out.Out, "", out.Cut)}
}

// types reports whether the command types into what target a names, as keys or
// as a paste. Keys sent with -X are copy mode's own commands, and pipe-pane
// only reads without -I.
func (c voiceTmuxCmd) types(a voiceTargetArg) bool {
	switch c.name {
	case "send-keys":
		return !c.any("XM") && (a.flag == 't' || a.flag == 'c' && c.set['K'])
	case "send-prefix", "paste-buffer":
		return a.flag == 't'
	case "pipe-pane":
		return a.flag == 't' && c.set['I']
	}
	return false
}

// voiceTypingWarnings is what to read out before c types into t, other than
// what the agent there shows. copying reports a pane in copy mode, where keys
// go to tmux. A paste goes past it to the program.
func (h *remoteHub) voiceTypingWarnings(c voiceTmuxCmd, t voiceTarget) (warns []string, copying bool) {
	name := t.session
	if t.client != "" {
		name = t.on // the keys go to whatever that terminal shows
	}
	sess, ok := h.lookup(name)
	switch {
	case name == h.fleet.lobbySession():
		warns = append(warns, "This types into ondeck itself.")
	case ok && sess.VoiceConductor && (t.client != "" || sess.ClaudePane == "" || t.pane == sess.ClaudePane):
		warns = append(warns, "This types into the voice conductor's own prompt, where it would count as something you typed.")
	}
	copying = t.client == "" && t.mode != "0" && (c.name == "send-keys" || c.name == "send-prefix")
	if copying {
		warns = append(warns, fmt.Sprintf("%s is in tmux's copy mode, so the keys go to that, not to %s.", stripControls(name), stripControls(t.program)))
	}
	return warns, copying
}

// voiceDialogMark is the mark of a dialog that shows as block, and the episode
// of an agent that waits. What scrolls by above the dialog is in neither, nor
// is the state of an agent that works on while a subagent asks. The episode is
// for the same words asked twice: his yes was to the first.
func voiceDialogMark(sess swSession, block string) (mark, episode string) {
	// An idle agent's Since is when its turn ended, not when the dialog came up.
	if kind, _ := publishedStateKind(sess.State); teardownAwaitingAnswer(kind) {
		episode = strconv.FormatInt(sess.Since.UnixNano(), 10)
	}
	return "dialog\x00" + block, episode
}

// voiceScreenOf reads what sess's agent shows: a mark that differs whenever
// the dialog, its picked row or the unsent text does, the episode of a dialog
// (voiceDialogMark), and the warnings to read out. types says that the command
// types there. While the agent works its transcript and spinner move on by
// themselves, so only the prompt counts then, and of a dialog only the dialog.
// What dialogOnScreen finds no dialog in is judged by its rows or its last lines.
func (h *remoteHub) voiceScreenOf(sess swSession, types bool) (mark, episode string, warns []string) {
	d, in, err := h.detail(sess)
	if err != nil {
		teardownLogf("remote: voice reading %s: %v", sess.Name, err)
		return "unreadable", "", []string{fmt.Sprintf("What %s shows could not be read.", stripControls(sess.Name))}
	}
	name := stripControls(sess.Name)
	parts := []string{d.Kind, d.Note}
	dlg := parsePaneDialog(in.Capture)
	block, whole := dialogOnScreen(in.Capture)
	if dlg.Kind == dialogNone {
		if d.Note != noteWorking {
			parts = append(parts, d.Episode)
		}
		_, prompt := remotePromptState(in.CaptureE, in.VimMode)
		text, ok := promptDraft(in.CaptureE)
		// "unrecognized" also when the box found is too far up to be the one in
		// use: an old prompt, with something else below it.
		ok = ok && prompt != "unrecognized" && !accountDialogUp(in.Capture) && !remoteDialogUp(in.Capture)
		switch {
		case ok:
			parts = append(parts, "prompt", text)
			if text != "" {
				warns = append(warns, fmt.Sprintf("The prompt of %s already holds unsent text: %s", name, voiceOneLine(text, remoteBodyRunes)))
			}
			if types && prompt == "vim_normal" {
				parts = append(parts, prompt)
				warns = append(warns, fmt.Sprintf("The prompt of %s is in vim's normal mode, so typed text would run as vim commands.", name))
			}
		// The state alone can be behind: a dialog that fires no hook leaves it
		// at work. Starting is no work: one can come up before the first prompt.
		case !whole && d.Note == noteWorking && !isBooting(sess.State) && claudeWorkingUp(in.Capture):
			parts = append(parts, "not a prompt")
		default:
			tail := voiceScreenTail(in.Capture)
			parts = append(parts, "screen", tail)
			if whole {
				mark, episode = voiceDialogMark(sess, block)
				parts = []string{mark}
			}
			// A Codex prompt is not one promptDraft can tell.
			w := name + " shows something other than an empty prompt"
			if sess.Codex {
				w = name + " may show something other than an empty prompt"
			}
			if types {
				w += ", and keys may go to it"
			}
			if tail = voiceOneLine(tail, remoteBodyRunes); tail != "" {
				w += ": " + tail
			} else {
				w += "."
			}
			warns = append(warns, w)
		}
		return strings.Join(parts, "\x00"), episode, warns
	}

	parts = append(parts, d.Episode, dlg.Header)
	for _, l := range strings.Split(in.Capture, "\n") {
		if dialogRowRe.MatchString(l) {
			parts = append(parts, strings.TrimSpace(l)) // with the pointer that shows the picked row
		}
	}
	what, asks := "a prompt", d.Body
	switch dlg.Kind {
	case dialogAsk, dialogAskComplex:
		what = "a question"
	case dialogPermit:
		what = "a permission prompt"
	case dialogPlan:
		what = "a plan to approve"
	}
	if dlg.Kind == dialogUnknown || strings.TrimSpace(asks) == "" {
		// Nothing was made of it, so the bottom of the screen stands for it.
		tail := voiceScreenTail(in.Capture)
		parts, asks = append(parts, tail), tail
	}
	if whole {
		mark, episode = voiceDialogMark(sess, block)
		parts = []string{mark}
	}
	warns = append(warns, fmt.Sprintf("%s shows %s: %s", name, what, voiceOneLine(asks, remoteBodyRunes)))
	return strings.Join(parts, "\x00"), episode, warns
}

// voiceScreenTail is the bottom of a plain capture without its rules, which
// say nothing and would fill what can be read out.
func voiceScreenTail(capture string) string {
	var out []string
	for _, l := range previewTail(capture, 15) {
		if !isRuleLine(l) && !promptMoreRe.MatchString(l) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// ends reports whether the command ends what its -t names, or with -a the
// others beside it.
func (c voiceTmuxCmd) ends() bool {
	switch c.name {
	case "kill-window", "kill-pane":
		return true
	case "kill-session":
		return !c.set['C'] // -C only clears alerts
	case "respawn-pane", "respawn-window", "unlink-window", "new-window", "move-window", "link-window":
		return c.set['k'] && !c.selects()
	}
	return false
}

// voiceEndWarnings says in plain words what a command would reach beyond the
// target read out: above all what one that ends sessions, windows or panes
// would take with it.
func (h *remoteHub) voiceEndWarnings(ctx context.Context, c voiceTmuxCmd, targets []voiceTarget) []string {
	sessions, _ := h.fleet.remoteSnapshot()
	lobby := h.fleet.lobbySession()
	unfinished := func(s swSession) bool { return s.State != "" && !isWaiting(s.State) && !s.VoiceConductor }

	if c.name == "kill-server" {
		n := 0
		for _, s := range sessions {
			if unfinished(s) {
				n++
			}
		}
		return []string{"This ends every session, the lobby and this call." + voiceStillWorking(n)}
	}
	if c.name == "switch-client" && (c.set['n'] || c.set['p']) {
		way := "next"
		if c.set['p'] {
			way = "previous"
		}
		return []string{"tmux picks which session the terminal goes to: the " + way + " in its list."}
	}
	var warns []string
	if voiceScoped[c.name] && strings.HasPrefix(c.name, "set-") && (c.any("gs") || h.setsServerOption(ctx, c)) {
		// Which it is depends on the option: tmux takes some of them no
		// narrower than -g or -s says, whatever -t names.
		w := "This changes it for every session."
		if len(targets) > 0 {
			w = "This can change it for every session, not only " + stripControls(targets[0].session) + "."
		}
		warns = append(warns, w)
	}
	switch c.name {
	case "source-file":
		warns = append(warns, "This runs the commands in a file, which was not read back. They may act on anything.")
	case "run-shell", "if-shell", "bind-key", "set-hook":
		if c.name != "set-hook" || !c.set['u'] { // -u only takes a hook away
			warns = append(warns, "The commands in this may act on more than was read out.")
		}
	}
	if !c.ends() {
		return warns
	}
	for i, t := range targets {
		if c.targets[i].flag != 't' || t.index != "" {
			continue
		}
		name := stripControls(t.session)
		if c.name == "kill-session" && c.set['a'] {
			n, with := 0, []string{}
			if t.session != lobby {
				with = append(with, "the lobby")
			}
			for _, s := range sessions {
				if s.Name == t.session {
					continue
				}
				if s.VoiceConductor {
					with = append(with, "this call")
				}
				if unfinished(s) {
					n++
				}
			}
			w := "This ends every session except " + name
			if c.set['f'] {
				w = "This ends every session its filter matches, except " + name
			}
			if len(with) > 0 {
				w += ", with " + strings.Join(with, " and ")
			}
			warns = append(warns, w+"."+voiceStillWorking(n))
			continue
		}
		if c.name == "kill-session" && c.set['g'] {
			warns = append(warns, "This also ends every session grouped with "+name+".")
		}
		if c.set['a'] && (c.name == "kill-window" || c.name == "kill-pane") {
			what := "pane of the window"
			if c.name == "kill-window" {
				what = "window of " + name
			}
			warns = append(warns, "This ends every "+what+" except the target.")
		}
		if t.session == lobby {
			warns = append(warns, name+" is the lobby: this can end it, and voice with it.")
		}
		s, ok := h.lookup(t.session)
		switch {
		case !ok:
		case s.VoiceConductor:
			warns = append(warns, name+" is the voice conductor: this can end this call.")
		case !unfinished(s):
		default:
			word := "ends"
			switch in, known := h.endsAgent(ctx, c, c.targets[i].typ, t, s.ClaudePane); {
			case !known:
				word = "can end"
			case !in:
				continue
			}
			warns = append(warns, fmt.Sprintf("%s is not finished (%s), and this %s it.", name, stripControls(spokenState(s.State)), word))
		}
		// Not where `propose end` would refuse it as desk (voiceEndRefusal).
		if ok && c.name == "kill-session" && s.HeadPane != "" && !s.Codex && !s.VoiceConductor {
			warns = append(warns, "End session is the ordinary way to close this. kill-session skips its checks.")
		}
	}
	return warns
}

// endsAgent reports whether ending t (a session, window or pane, as typ says),
// or with -a everything beside it, ends the agent in pane. known is false
// when that can't be told.
func (h *remoteHub) endsAgent(ctx context.Context, c voiceTmuxCmd, typ string, t voiceTarget, pane string) (in, known bool) {
	if pane == "" && typ != "session" {
		return false, false // tmux would answer for some current pane
	}
	if c.any("ab") && !strings.HasPrefix(c.name, "kill-") {
		return false, false // the new window goes beside it, and what gives way is up to tmux
	}
	others := c.set['a'] && (c.name == "kill-window" || c.name == "kill-pane")
	if typ == "session" || typ == "pane" && !others {
		return typ == "session" || t.pane == pane, true
	}
	agent, found, err := h.voiceTmuxFacts(ctx, pane)
	if err != nil || !found {
		return false, false
	}
	if typ == "pane" {
		return agent.wid == t.wid && t.pane != pane, true
	}
	return (agent.wid == t.wid) != others, true
}

func voiceStillWorking(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return " One of them is still working."
	}
	return fmt.Sprintf(" %d of them are still working.", n)
}

// voiceOneLine is s as one line without control characters, at most n runes.
func voiceOneLine(s string, n int) string {
	return headRunes(stripControls(strings.Join(strings.Fields(s), " ")), n)
}

// voiceTmuxText is what a command printed, made safe to show: no control
// characters, no blank end, at most voiceOutputMax characters.
func voiceTmuxText(stdout, stderr string, cut bool) string {
	const mark = "\n(output cut)"
	if stdout != "" && stderr != "" && !strings.HasSuffix(stdout, "\n") {
		stdout += "\n"
	}
	lines := strings.Split(stdout+stderr, "\n")
	for i, l := range lines {
		l = strings.NewReplacer("\t", " ", "\u2028", " ", "\u2029", " ").Replace(l)
		lines[i] = strings.TrimRight(stripControls(l), " ")
	}
	text := strings.TrimRight(strings.Join(lines, "\n"), "\n")
	if r := []rune(text); len(r) > voiceOutputMax || cut && len(r) > voiceOutputMax-len(mark) {
		text, cut = string(r[:voiceOutputMax-len(mark)]), true
	}
	if cut {
		text += mark
	}
	return text
}

var voiceBareArg = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// voiceShellQuote writes arg the way a shell would need it. Anything that
// does not show, a line break above all, is written as an escape, so that an
// argument cannot pass for another line of the proposal.
func voiceShellQuote(arg string) string {
	if voiceBareArg.MatchString(arg) {
		return arg
	}
	plain := utf8.ValidString(arg)
	for _, r := range arg {
		plain = plain && unicode.IsPrint(r)
	}
	if plain {
		return shQuote(arg)
	}
	var b strings.Builder
	b.WriteString("$'")
	open := false // the last escape would take a hex digit after it as its own
	for i := 0; i < len(arg); {
		r, n := utf8.DecodeRuneInString(arg[i:])
		if open && n == 1 && strings.IndexByte("0123456789abcdefABCDEF", arg[i]) >= 0 {
			b.WriteString("'$'")
		}
		open = false
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\\' || r == '\'':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == utf8.RuneError && n == 1 || r < 0x80 && !unicode.IsPrint(r):
			fmt.Fprintf(&b, `\x%02x`, arg[i])
			open = true
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r > 0xffff:
			fmt.Fprintf(&b, `\U%08x`, r)
			open = true
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
			open = true
		}
		i += n
	}
	b.WriteString("'")
	return b.String()
}

// voiceLooks are the commands that may run without a yes, with the flags each
// may take, and only those: -F and -f take formats, and a format can run a
// shell command. "t:" is a flag with a value, as in getopt.
var voiceLooks = map[string]struct{ flags, target string }{
	"list-sessions": {"", ""},
	"list-windows":  {"at:", "session"},
	"list-panes":    {"ast:", "window"},
	"list-clients":  {"t:", "session"},
	"has-session":   {"t:", "session"},
	"show-options":  {"gswpAqvt:", "pane"},
	"capture-pane":  {"pJt:S:E:", "pane"},
}

// voiceOptionName is one option's literal name. show-options expands it as a
// format, and a format can run a shell command.
var voiceOptionName = regexp.MustCompile(`^@?[A-Za-z0-9_-]+(?:\[\d+\])?$`)

// voiceLine is a -S or -E value: a line number, or "-" for the end.
var voiceLine = regexp.MustCompile(`^(?:-|-?\d+)$`)

// parseVoiceLook reads args as one of voiceLooks. Every flag is an argument
// of its own; anything not listed is "needs_yes".
func parseVoiceLook(args []string) (voiceTmuxCmd, string) {
	if refused := checkVoiceArgs(args); refused != "" {
		return voiceTmuxCmd{}, refused
	}
	look, ok := voiceLooks[args[0]]
	if !ok {
		return voiceTmuxCmd{}, "needs_yes"
	}
	c := voiceTmuxCmd{voiceTmuxSpec: voiceTmuxSpec{name: args[0]}, args: append([]string{}, args[1:]...), set: map[byte]bool{}}
	c.first = len(c.args)
	for i := 0; i < len(c.args); i++ {
		a := c.args[i]
		if len(a) != 2 || a[0] != '-' {
			// The name of one option, last.
			if c.name == "show-options" && i == len(c.args)-1 && !strings.HasPrefix(a, "-") && voiceOptionName.MatchString(a) {
				c.first = i
				break
			}
			return c, "needs_yes"
		}
		at := strings.IndexByte(look.flags, a[1])
		if at < 0 || a[1] == ':' {
			return c, "needs_yes"
		}
		if at+1 == len(look.flags) || look.flags[at+1] != ':' {
			c.set[a[1]] = true
			continue
		}
		if i++; i == len(c.args) || c.set[a[1]] {
			return c, "bad request"
		}
		c.set[a[1]] = true
		if a[1] == 't' {
			c.targets = append(c.targets, voiceTargetArg{flag: 't', typ: look.target, at: i})
		} else if !voiceLine.MatchString(c.args[i]) {
			return c, "bad request"
		}
	}
	switch {
	case c.name == "capture-pane" && !c.set['p']:
		return c, "needs_yes" // it would write a buffer
	case (c.name == "capture-pane" || c.name == "has-session") && !c.set['t']:
		return c, "no_target"
	}
	return c, ""
}

// serveVoiceLook runs a command that only reads, without a yes.
func (h *remoteHub) serveVoiceLook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Args []string `json:"args"`
	}
	if !decodeRemoteBodyMax(w, r, &req, voiceBodyMax) {
		return
	}
	c, refused := parseVoiceLook(req.Args)
	if refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	allowVoiceTime(w, 2*voiceProposeBudget)
	ctx, cancel := context.WithTimeout(r.Context(), voiceProposeBudget)
	defer cancel()
	if refused := h.checkVoiceScope(ctx, c); refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	targets, refused := h.resolveVoiceTargets(ctx, c)
	if refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	out, err := h.tmuxFn(ctx, c.pinned(targets)...)
	switch {
	case err != nil:
		teardownLogf("remote: voice look %q: %v", req.Args, err)
		writeVoiceRun(w, voiceRunResult{Result: "error"})
	case out.Exit != 0:
		writeRemoteJSON(w, http.StatusConflict, voiceTmuxFailed(out))
	default:
		writeVoiceRun(w, voiceRunResult{Result: "done", Output: voiceTmuxText(out.Out, out.Err, out.Cut)})
	}
}
