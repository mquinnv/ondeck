package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// `ondeck-head voice` is the client a Claude Code session on a voice call
// runs to work the lobby's /remote/voice routes. Its output is read aloud, so
// it is short, line-oriented and speakable; every failure is one speakable
// line on stderr.

const (
	voiceWatchInterval = 2 * time.Second
	voiceWatchFailures = 3
)

const (
	voiceErrLobby = "ondeck voice: the lobby isn't running or web.listen is off"
	voiceErrToken = "ondeck voice: ONDECK_REMOTE_TOKEN isn't set"
	// voiceErrNoAnswer is a run whose answer never came: the action may have
	// been carried out, or have ended the lobby itself.
	voiceErrNoAnswer = "ondeck voice: the lobby didn't answer; the action may have run, so check before proposing it again"
	// voiceErrMemoryNoAnswer is the same for a change to the memory.
	voiceErrMemoryNoAnswer = "ondeck voice: the lobby didn't answer; the memory may have changed, so check with voice memory before trying again"
	// voiceErrWrapNoAnswer is the same for a wrap-up.
	voiceErrWrapNoAnswer = "ondeck voice: the lobby didn't answer; the wrap-up may have started, so check with list"
	// voiceErrActNoAnswer is the same for the rest.
	voiceErrActNoAnswer    = "ondeck voice: the lobby didn't answer; it may have been done, so check before trying again"
	voiceErrRevokeNoAnswer = "ondeck voice: the lobby didn't answer; the permission may still stand, so check with voice allowed"
	voiceErrBadReply       = "ondeck voice: the lobby sent something unreadable"

	voiceRunPath      = "/remote/voice/run"
	voiceBriefPath    = "/remote/voice/brief"
	voiceRememberPath = "/remote/voice/remember"
	voiceFinishPath   = "/remote/voice/finish"
	voiceForgetPath   = "/remote/voice/forget"
	voiceWrapPath     = "/remote/voice/wrap"
	voiceWakePath     = "/remote/voice/wake"
	voiceDeferPath    = "/remote/voice/defer"
	voiceUndeferPath  = "/remote/voice/undefer"
	voicePriorityPath = "/remote/voice/priority"
	voiceRevokePath   = "/remote/voice/revoke"
)

// voiceLostReply is what to say when a request may have been carried out but
// its answer never came. A path that isn't here changes nothing that matters.
var voiceLostReply = map[string]string{
	voiceRunPath:      voiceErrNoAnswer,
	voiceBriefPath:    voiceErrNoAnswer,
	voiceRememberPath: voiceErrMemoryNoAnswer,
	voiceFinishPath:   voiceErrMemoryNoAnswer,
	voiceForgetPath:   voiceErrMemoryNoAnswer,
	voiceWrapPath:     voiceErrWrapNoAnswer,
	voiceWakePath:     voiceErrActNoAnswer,
	voiceDeferPath:    voiceErrActNoAnswer,
	voiceUndeferPath:  voiceErrActNoAnswer,
	voicePriorityPath: voiceErrActNoAnswer,
	voiceRevokePath:   voiceErrRevokeNoAnswer,
}

// voiceClient talks to the lobby. base is e.g. "http://100.1.2.3:7474".
type voiceClient struct {
	base  string
	token string
	http  *http.Client
}

// voiceError is a failure already phrased for the caller to hear.
type voiceError struct{ msg string }

func (e *voiceError) Error() string { return e.msg }

func voiceRefused(result string) error {
	return &voiceError{fmt.Sprintf("ondeck voice: refused (%s)", result)}
}

// newVoiceClient builds the client from the config: the lobby's web.listen
// and the remote token.
func newVoiceClient() (*voiceClient, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, &voiceError{"ondeck voice: the config can't be read"}
	}
	l, on, err := parseWebListen(cfg.Web.Listen)
	if err != nil || !on {
		return nil, &voiceError{voiceErrLobby}
	}
	tok := remoteToken(cfg)
	if tok == "" {
		return nil, &voiceError{voiceErrToken}
	}
	addr, err := resolveWebListen(l, tailscaleIPv4)
	if err != nil {
		return nil, &voiceError{voiceErrLobby}
	}
	return &voiceClient{base: "http://" + addr, token: tok, http: &http.Client{Timeout: 20 * time.Second}}, nil
}

// do sends one request and returns the status and body. A transport failure
// (nothing listening) is the lobby-isn't-running line.
func (c *voiceClient) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	if c.token == "" {
		return 0, nil, &voiceError{voiceErrToken}
	}
	var rd io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return 0, nil, &voiceError{voiceErrLobby}
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	lost, acts := voiceLostReply[path]
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		var op *net.OpError
		if acts && !(errors.As(err, &op) && op.Op == "dial") {
			return 0, nil, &voiceError{lost}
		}
		return 0, nil, &voiceError{voiceErrLobby}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil && acts {
		return 0, nil, &voiceError{lost}
	}
	if err != nil {
		return 0, nil, &voiceError{voiceErrLobby}
	}
	return resp.StatusCode, data, nil
}

// get fetches a view; any status but 200 is a refusal naming the result.
func (c *voiceClient) get(ctx context.Context, path string, into any) error {
	code, data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		return voiceRefused(voiceResultOf(code, data))
	}
	if err := json.Unmarshal(data, into); err != nil {
		return &voiceError{voiceErrBadReply}
	}
	return nil
}

// voiceResultOf is the {"result": ...} word of a response, or a stand-in for one
// that carried none (a 401 has no JSON body).
func voiceResultOf(code int, data []byte) string {
	var r remoteResult
	if json.Unmarshal(data, &r) == nil && r.Result != "" {
		return r.Result
	}
	if code == http.StatusUnauthorized {
		return "bad token"
	}
	return fmt.Sprintf("status %d", code)
}

func (c *voiceClient) next(ctx context.Context) (voiceNextView, error) {
	var v voiceNextView
	err := c.get(ctx, "/remote/voice/next", &v)
	return v, err
}

const voiceUsage = "usage: ondeck-head voice next | list | show NAME | answer NAME EPISODE OPTION | say NAME EPISODE TEXT... | start | skip NAME | defer NAME ['REASON'] | undefer NAME | wake NAME | priority NAME [--off] | wrap NAME | screen NAME [CLIENT] | release | look ARGS... | propose tmux ARGS... | propose clear NAME | propose end NAME [--force] | propose close NAME... | propose sleep NAME ['REASON'] | propose transfer NAME ACCOUNT | propose remember KIND [--limits TEXT] [--session NAME] TEXT... | propose allow NAME UNTIL | propose new PROJECT 'BRIEF' | run ID | brief ID | cancel | revoke NAME | revoke --all | allowed | remember KIND [--limits TEXT] [--session NAME] TEXT... | done ID | drop ID | forget ID | memory [--all] | watch"

// runVoice dispatches the voice verbs.
func runVoice(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	verb, rest := args[0], args[1:]
	if verb == "start" {
		if len(rest) != 0 {
			fmt.Fprintln(stderr, voiceUsage)
			return 2
		}
		dir, err := voiceStateDir()
		if err == nil {
			err = voiceStart(dir, stdout, execRun, execOut)
		}
		if err != nil {
			return voiceFail(stderr, err)
		}
		return 0
	}
	if verb == "memory" {
		all := len(rest) == 1 && rest[0] == "--all"
		if len(rest) != 0 && !all {
			fmt.Fprintln(stderr, voiceUsage)
			return 2
		}
		return runVoiceMemory(all, stdout, stderr)
	}
	need := map[string]int{"done": 1, "drop": 1, "forget": 1, "next": 0, "list": 0, "watch": 0, "show": 1, "skip": 1, "undefer": 1, "wake": 1, "wrap": 1, "answer": 3, "release": 0, "run": 1, "cancel": 0, "brief": 1, "revoke": 1, "allowed": 0}
	if n, ok := need[verb]; ok && len(rest) != n {
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	least := map[string]int{"defer": 1, "priority": 1, "say": 3, "look": 1, "propose": 2, "remember": 2}
	if n, ok := least[verb]; ok && len(rest) < n {
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	if verb == "propose" && (rest[0] == "clear" && len(rest) != 2 || rest[0] == "new" && len(rest) != 3 || rest[0] == "allow" && len(rest) < 3) {
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	if !voiceManageArgsOK(verb, rest) {
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	var remembered []string
	switch {
	case verb == "remember":
		remembered = rest
	case verb == "propose" && rest[0] == "remember":
		remembered = rest[1:]
	}
	if remembered != nil {
		if _, ok := parseVoiceRemember(remembered); !ok {
			fmt.Fprintln(stderr, voiceUsage)
			return 2
		}
	}
	if verb == "screen" && len(rest) != 1 && len(rest) != 2 {
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	if _, ok := need[verb]; !ok && least[verb] == 0 && verb != "screen" {
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	c, err := newVoiceClient()
	if err != nil {
		return voiceFail(stderr, err)
	}
	return c.run(context.Background(), verb, rest, stdout, stderr)
}

// voiceManageArgsOK checks the arguments of the commands on a session that take
// one more, which may be left out for some: true for any other command. A flag
// in the place of a name means that the name was left out.
func voiceManageArgsOK(verb string, a []string) bool {
	flag := func(s string) bool { return strings.HasPrefix(s, "-") }
	switch verb {
	case "defer":
		return len(a) <= 2
	case "priority":
		return !flag(a[0]) && (len(a) == 1 || len(a) == 2 && a[1] == "--off")
	case "propose":
		switch a[0] {
		case "end":
			return !flag(a[1]) && (len(a) == 2 || len(a) == 3 && a[2] == "--force")
		case "close":
			return !slices.ContainsFunc(a[1:], flag)
		case "sleep":
			return !flag(a[1]) && len(a) <= 3
		case "transfer":
			return !flag(a[1]) && len(a) == 3 && !flag(a[2])
		}
	}
	return true
}

func voiceFail(stderr io.Writer, err error) int {
	var ve *voiceError
	if errors.As(err, &ve) {
		fmt.Fprintln(stderr, ve.msg)
	} else {
		fmt.Fprintln(stderr, "ondeck voice: "+err.Error())
	}
	return 1
}

// run executes one verb whose arguments runVoice has counted.
func (c *voiceClient) run(ctx context.Context, verb string, a []string, stdout, stderr io.Writer) int {
	var err error
	switch verb {
	case "next":
		var v voiceNextView
		if v, err = c.next(ctx); err == nil {
			fmt.Fprint(stdout, renderBrief(v))
		}
	case "show":
		var v voiceNextView
		if err = c.get(ctx, "/remote/voice/show?session="+url.QueryEscape(a[0]), &v); err == nil {
			fmt.Fprint(stdout, renderBrief(v))
		}
	case "list":
		var f remoteFleetView
		if err = c.get(ctx, "/remote/fleet", &f); err == nil {
			fmt.Fprint(stdout, renderFleet(f))
		}
	case "answer":
		err = c.act(ctx, stdout, "/remote/voice/answer", map[string]string{"session": a[0], "episode": a[1], "option": a[2]})
	case "say":
		err = c.act(ctx, stdout, "/remote/voice/answer", map[string]string{"session": a[0], "episode": a[1], "text": strings.Join(a[2:], " ")})
	case "skip":
		err = c.act(ctx, stdout, "/remote/voice/skip", map[string]string{"session": a[0]})
	case "defer":
		body := map[string]string{"session": a[0]}
		if len(a) > 1 {
			body["reason"] = a[1]
		}
		return c.runLong(ctx, stdout, stderr, voiceDeferPath, body)
	case "undefer":
		return c.runLong(ctx, stdout, stderr, voiceUndeferPath, map[string]string{"session": a[0]})
	case "wake":
		return c.runLong(ctx, stdout, stderr, voiceWakePath, map[string]string{"session": a[0]})
	case "priority":
		return c.runLong(ctx, stdout, stderr, voicePriorityPath, map[string]any{"session": a[0], "off": len(a) > 1})
	case "wrap":
		return c.runLong(ctx, stdout, stderr, voiceWrapPath, map[string]string{"session": a[0]})
	case "screen":
		err = c.screen(ctx, stdout, a)
	case "release":
		err = c.act(ctx, stdout, "/remote/voice/release", nil)
	case "propose":
		args := a[1:]
		if a[0] == "remember" {
			m, ok := parseVoiceRemember(args)
			if !ok {
				fmt.Fprintln(stderr, voiceUsage)
				return 2
			}
			args = []string{m.Kind, m.Text, m.Limits, m.Session}
		}
		err = c.propose(ctx, stdout, a[0], args)
	case "remember":
		m, ok := parseVoiceRemember(a)
		if !ok {
			fmt.Fprintln(stderr, voiceUsage)
			return 2
		}
		err = c.remember(ctx, stdout, m)
	case "done":
		err = c.act(ctx, stdout, voiceFinishPath, map[string]string{"id": a[0], "state": "done"})
	case "drop":
		err = c.act(ctx, stdout, voiceFinishPath, map[string]string{"id": a[0], "state": "cancelled"})
	case "forget":
		err = c.act(ctx, stdout, voiceForgetPath, map[string]string{"id": a[0]})
	case "run":
		return c.runProposal(ctx, stdout, stderr, voiceRunPath, a[0])
	case "revoke":
		body := map[string]any{"session": a[0]}
		if a[0] == "--all" {
			body = map[string]any{"all": true}
		}
		err = c.act(ctx, stdout, voiceRevokePath, body)
	case "allowed":
		var v voiceAllowedView
		if err = c.get(ctx, "/remote/voice/allowed", &v); err == nil {
			fmt.Fprint(stdout, renderAllowed(v, time.Now()))
		}
	case "cancel":
		err = c.act(ctx, stdout, "/remote/voice/cancel", nil)
	case "brief":
		return c.runProposal(ctx, stdout, stderr, voiceBriefPath, a[0])
	case "look":
		return c.look(ctx, stdout, stderr, a)
	case "watch":
		return c.watch(ctx, voiceWatchInterval, stdout, stderr)
	default:
		fmt.Fprintln(stderr, voiceUsage)
		return 2
	}
	if err != nil {
		return voiceFail(stderr, err)
	}
	return 0
}

// voiceUnconfirmed is what act prints for a result where something reached
// the pane but did not take for certain: not a refusal, since it may well
// have worked, and not SENT.
var voiceUnconfirmed = map[string]string{
	"unverified": "PRESSED, NOT CONFIRMED", // a key went in; what it did is unknown
	"stuck":      "PRESSED, NOT CONFIRMED", // a key went in; the dialog is still up
	"typed":      "TYPED, NOT SUBMITTED",   // text sits in the prompt, not sent
}

// act posts and prints the result word, upper-cased: "SENT". An unconfirmed
// result prints its voiceUnconfirmed line and succeeds; any other non-200
// is a refusal.
func (c *voiceClient) act(ctx context.Context, stdout io.Writer, path string, body any) error {
	code, data, err := c.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	res := voiceResultOf(code, data)
	if line, ok := voiceUnconfirmed[res]; ok && code == http.StatusConflict {
		fmt.Fprintln(stdout, line)
		return nil
	}
	if code != http.StatusOK {
		return voiceRefused(res)
	}
	fmt.Fprintln(stdout, strings.ToUpper(res))
	return nil
}

// screen asks for a session on the user's screen, a[1] naming the terminal
// when given. When the lobby cannot tell which terminal is meant, the choices
// are printed before the refusal.
func (c *voiceClient) screen(ctx context.Context, stdout io.Writer, a []string) error {
	body := map[string]string{"session": a[0], "client": ""}
	if len(a) > 1 {
		body["client"] = a[1]
	}
	code, data, err := c.do(ctx, http.MethodPost, "/remote/voice/screen", body)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
		var r voiceScreenResult
		_ = json.Unmarshal(data, &r) // voiceResultOf has a word for no JSON
		for _, s := range r.Clients {
			fmt.Fprintf(stdout, "SCREEN %s on %s\n", stripControls(s.Client), stripControls(s.Session))
		}
		return voiceRefused(voiceResultOf(code, data))
	}
	fmt.Fprintf(stdout, "HELD %s\n", a[0])
	return nil
}

// propose asks for one action to be held and prints its ID and what it would
// do, to be read back to the user.
func (c *voiceClient) propose(ctx context.Context, stdout io.Writer, kind string, args []string) error {
	code, data, err := c.do(ctx, http.MethodPost, "/remote/voice/propose", map[string]any{"kind": kind, "args": args})
	if err != nil {
		return err
	}
	var p struct {
		ID    string   `json:"id"`
		Lines []string `json:"lines"`
	}
	bad := json.Unmarshal(data, &p) != nil || p.ID == ""
	refused := code != http.StatusOK
	if bad && !refused {
		return &voiceError{voiceErrBadReply}
	}
	if !refused {
		fmt.Fprintf(stdout, "PROPOSAL %s\n", p.ID)
	}
	for _, l := range p.Lines {
		fmt.Fprintln(stdout, stripControls(l))
	}
	if refused { // the lines were what there is to choose from
		return voiceRefused(voiceResultOf(code, data))
	}
	return nil
}

// parseVoiceRemember reads "KIND TEXT..." with --limits and --session before
// or after the kind. TEXT starts at the second word that is neither, and is
// the rest of the line whatever it holds.
func parseVoiceRemember(args []string) (voiceMemoryEntry, bool) {
	var m voiceMemoryEntry
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--limits" || a == "--session":
			// A flag here means the value was left out; taking it would
			// save the wrong thing.
			if i++; i == len(args) || strings.HasPrefix(args[i], "--") {
				return m, false
			}
			if a == "--limits" {
				m.Limits = args[i]
			} else {
				m.Session = args[i]
			}
		case strings.HasPrefix(a, "--"):
			return m, false
		case m.Kind == "":
			m.Kind = a
		default:
			m.Text = strings.Join(args[i:], " ")
			return m, true
		}
	}
	return m, false
}

// remember saves what needs no yes and prints its ID.
func (c *voiceClient) remember(ctx context.Context, stdout io.Writer, m voiceMemoryEntry) error {
	code, data, err := c.do(ctx, http.MethodPost, voiceRememberPath,
		map[string]string{"kind": m.Kind, "text": m.Text, "limits": m.Limits, "session": m.Session})
	if err != nil {
		return err
	}
	var r voiceRunResult
	if code != http.StatusOK {
		return voiceRefused(voiceResultOf(code, data))
	}
	if json.Unmarshal(data, &r) != nil || r.Note == "" {
		return &voiceError{voiceErrBadReply}
	}
	fmt.Fprintf(stdout, "SAVED %s\n", stripControls(r.Note))
	return nil
}

// runVoiceMemory prints what is saved, read from the file itself so that it
// works with the lobby down. Without all, it stays within what a hook may
// print.
func runVoiceMemory(all bool, stdout, stderr io.Writer) int {
	dir, err := voiceStateDir()
	var entries []voiceMemoryEntry
	if err == nil {
		entries, err = (&voiceMemory{path: filepath.Join(dir, voiceMemoryFile)}).load()
	}
	if err != nil {
		return voiceFail(stderr, &voiceError{"ondeck voice: the memory can't be read"})
	}
	render := renderVoiceMemory
	if all {
		render = renderAllVoiceMemory
	}
	fmt.Fprint(stdout, render(entries, time.Now()))
	return 0
}

// runProposal runs the action held under id, or with voiceBriefPath the rest
// of one, and prints how it ended.
func (c *voiceClient) runProposal(ctx context.Context, stdout, stderr io.Writer, path, id string) int {
	return c.runLong(ctx, stdout, stderr, path, map[string]string{"id": id})
}

// runLong posts what may take longer than the client otherwise waits, and
// prints how it ended.
func (c *voiceClient) runLong(ctx context.Context, stdout, stderr io.Writer, path string, body any) int {
	long := *c.http
	long.Timeout = voiceRunClientTimeout
	patient := *c
	patient.http = &long
	code, data, err := patient.do(ctx, http.MethodPost, path, body)
	if err != nil {
		return voiceFail(stderr, err)
	}
	return printVoiceRun(code, data, stdout, stderr, true)
}

// look runs a command that only reads and prints what it said.
func (c *voiceClient) look(ctx context.Context, stdout, stderr io.Writer, args []string) int {
	code, data, err := c.do(ctx, http.MethodPost, "/remote/voice/look", map[string]any{"args": args})
	if err != nil {
		return voiceFail(stderr, err)
	}
	return printVoiceRun(code, data, stdout, stderr, false)
}

// printVoiceRun prints a voiceRunResult: a line for how it ended (left out
// for a look that worked), then the output, each line behind "| " so that
// none of it can pass for a line of ours. A failure is an outcome, not a
// refusal, but still exits 1. A result without a line of its own prints as
// its word, upper-cased, with its note.
func printVoiceRun(code int, data []byte, stdout, stderr io.Writer, outcome bool) int {
	var r voiceRunResult
	bad := json.Unmarshal(data, &r) != nil || r.Result == ""
	if r.Result != "failed" && code != http.StatusOK {
		return voiceFail(stderr, voiceRefused(voiceResultOf(code, data)))
	}
	if bad {
		return voiceFail(stderr, &voiceError{voiceErrBadReply})
	}
	exit := 0
	note := stripControls(r.Note)
	switch {
	case r.Result == "failed":
		exit = 1
		fmt.Fprintf(stdout, "FAILED: %s\n", note)
	case r.Result == "saved": // the note is the entry's ID
		fmt.Fprintf(stdout, "SAVED %s\n", note)
	case r.Result == "started":
		fmt.Fprintln(stdout, "STARTED, NOT FINISHED")
	case !outcome:
		if r.Output == "" {
			fmt.Fprintln(stdout, "NO OUTPUT")
		}
	default:
		line := strings.ToUpper(stripControls(r.Result))
		if r.Session != "" {
			line = "STARTED " + stripControls(r.Session) + ", " + line
		}
		if note != "" {
			line += ": " + note
		}
		fmt.Fprintln(stdout, line)
	}
	if r.Output != "" {
		for _, l := range strings.Split(r.Output, "\n") {
			fmt.Fprintln(stdout, "| "+stripControls(l))
		}
	}
	return exit
}

// renderFleet is one line per session: "ondeck three: waiting".
func renderFleet(f remoteFleetView) string {
	if len(f.Sessions) == 0 {
		return "NO SESSIONS\n"
	}
	var b strings.Builder
	for _, s := range f.Sessions {
		state := spokenState(s.State)
		switch {
		case s.Deferred:
			state = "deferred"
		case s.Waiting:
			state = "waiting"
		}
		if s.Closing != "" {
			state += ", " + s.Closing
		}
		fmt.Fprintf(&b, "SESSION %s (%s): %s\n", s.Name, spokenName(s.Name), state)
	}
	return b.String()
}

// watch polls next every interval and prints one NEW line when the head's
// (session, episode) changes, and one DESK line for each desk-waiting
// (session, episode) it has not printed yet. It exits 1 once the lobby has
// failed voiceWatchFailures polls in a row, and 0 when ctx ends.
func (c *voiceClient) watch(ctx context.Context, interval time.Duration, stdout, stderr io.Writer) int {
	seen := map[[2]string]bool{}
	seenDesk := map[[2]string]bool{}
	fails := 0
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		v, err := c.next(ctx)
		switch {
		case ctx.Err() != nil:
			return 0
		case err != nil:
			fails++
			if fails >= voiceWatchFailures {
				return voiceFail(stderr, err)
			}
		default:
			fails = 0
			if d := v.Detail; d != nil && !seen[[2]string{d.Session, d.Episode}] {
				seen[[2]string{d.Session, d.Episode}] = true
				fmt.Fprintf(stdout, "NEW %s: %s\n", spokenName(d.Session), d.Kind)
			}
			for _, m := range v.DeskWaiting {
				if k := [2]string{m.Session, m.Episode}; !seenDesk[k] {
					seenDesk[k] = true
					fmt.Fprintln(stdout, deskLine(m))
				}
			}
		}
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
	}
}
