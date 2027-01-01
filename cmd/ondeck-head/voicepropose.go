package main

import (
	"context"
	"crypto/rand"
	"net/http"
	"strings"
	"sync"
	"time"
)

// `voice propose` and `voice run`: any action, once the user has said yes to
// it. A proposal is one exact action the lobby holds under an ID; running the
// ID runs that action and nothing else, once, and only after the user has
// spoken. `voice cancel` drops it. `voice look` (voicetmux.go) reads without either.

const (
	// voiceProposalLife is how long a proposal may be run for.
	voiceProposalLife = 10 * time.Minute
	// voiceBodyMax caps these routes' bodies: a tmux command or a brief can
	// be longer than any answer.
	voiceBodyMax = 32 << 10
	// voiceProposeBudget bounds the tmux calls behind a proposal or a look.
	// The pane captures they may add have their own limits, and all of it
	// must fit in the client's 20 seconds.
	voiceProposeBudget = 10 * time.Second
	// voiceRunBudget bounds a run of any kind. voiceRunClientTimeout, what
	// the client waits, is a little longer, so that it hears the outcome.
	voiceRunBudget        = 90 * time.Second
	voiceRunClientTimeout = 100 * time.Second
)

// voiceRunResult is how a run ended, and the run route's response body.
type voiceRunResult struct {
	Result string `json:"result"`
	Note   string `json:"note"`
	Output string `json:"output"`
	// Session is the session a run started, "" for any other run.
	Session string `json:"session,omitempty"`
}

// voiceProposal is one action waiting for the user's yes. run carries it
// out, first checking that its target is still what was read back.
type voiceProposal struct {
	ID, Kind string
	At       time.Time
	Lines    []string
	run      func(ctx context.Context) voiceRunResult
	standing voiceStandingFn
	// runStanding is run under that permission.
	runStanding func(ctx context.Context, g voiceGrant) voiceRunResult
	// unasked: it was said to be covered, so he was never asked.
	unasked bool
}

// voiceDraft is what a kind makes of its arguments: the lines to read back
// and the action. With a refusal the lines are what there is to choose from.
type voiceDraft struct {
	lines []string
	run   func(ctx context.Context) voiceRunResult
	// standing says whether his standing permission covers it (voicegrant.go).
	// Nil, as for every kind that does not set it, means it never can.
	standing    voiceStandingFn
	runStanding func(ctx context.Context, g voiceGrant) voiceRunResult
	unasked     bool
}

// voiceProposalKinds maps `propose KIND` to what builds it. A kind changes
// nothing itself, and returns a refusal word when it will not propose.
var voiceProposalKinds = map[string]func(h *remoteHub, ctx context.Context, args []string) (voiceDraft, string){
	"tmux":  (*remoteHub).proposeTmux,
	"clear": (*remoteHub).proposeClear,
	// voicememoryroutes.go
	"remember": (*remoteHub).proposeRemember,
	"new":      (*remoteHub).proposeNew,
	"end":      (*remoteHub).proposeEnd,
	"close":    (*remoteHub).proposeClose, // voiceclose.go
	// voicemanage.go
	"sleep":    (*remoteHub).proposeSleep,
	"transfer": (*remoteHub).proposeTransfer,
	"allow":    (*remoteHub).proposeAllow, // voicegrant.go
}

// voiceProposals holds the one proposal that may be run. The zero value is
// ready to use.
type voiceProposals struct {
	mu  sync.Mutex
	cur *voiceProposal
}

// put makes a proposal, in place of any other.
func (ps *voiceProposals) put(kind string, lines []string, run func(context.Context) voiceRunResult, now time.Time) voiceProposal {
	return ps.putDraft(kind, voiceDraft{lines: lines, run: run}, now)
}

func (ps *voiceProposals) putDraft(kind string, d voiceDraft, now time.Time) voiceProposal {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	id := voiceProposalID()
	for ps.cur != nil && ps.cur.ID == id {
		id = voiceProposalID()
	}
	// Round drops the monotonic clock, which stops while the Mac sleeps: ten
	// minutes are ten minutes on the wall.
	p := voiceProposal{ID: id, Kind: kind, At: now.Round(0), Lines: d.lines, run: d.run, standing: d.standing, runStanding: d.runStanding, unasked: d.unasked}
	ps.cur = &p
	return p
}

// peek returns the proposal under id without using it up.
func (ps *voiceProposals) peek(id string, now time.Time) (voiceProposal, bool) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.liveLocked(id, now)
}

// take returns the proposal under id and removes it, so that no other call
// can have it. The refusal is "expired" for an ID that is unknown, used,
// replaced or too old.
func (ps *voiceProposals) take(id string, now time.Time) (voiceProposal, string) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, ok := ps.liveLocked(id, now)
	if !ok {
		return voiceProposal{}, "expired"
	}
	ps.cur = nil
	return p, ""
}

// drop forgets the proposal that could still be run, and reports whether there
// was one.
func (ps *voiceProposals) drop(now time.Time) bool {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	live := false
	if ps.cur != nil {
		_, live = ps.liveLocked(ps.cur.ID, now)
	}
	ps.cur = nil
	return live
}

func (ps *voiceProposals) liveLocked(id string, now time.Time) (voiceProposal, bool) {
	if ps.cur == nil || ps.cur.ID != id {
		return voiceProposal{}, false
	}
	// A negative age is a clock that was set back: how old it is, is unknown.
	if age := now.Round(0).Sub(ps.cur.At); age < 0 || age >= voiceProposalLife {
		return voiceProposal{}, false
	}
	return *ps.cur, true
}

// voiceProposalID is six random characters, without those that are easily
// taken for one another.
func voiceProposalID() string {
	const letters = "abcdefghjkmnpqrstuvwxyz23456789"
	b := make([]byte, 6)
	_, _ = rand.Read(b) // never fails: crypto/rand ends the program instead
	for i := range b {
		b[i] = letters[int(b[i])%len(letters)]
	}
	return string(b)
}

// voiceRefusals are the results that mean nothing was done, with the status
// each is answered with. Any other result is an outcome, answered 200.
var voiceRefusals = map[string]int{
	"bad request":   http.StatusBadRequest,
	"gone":          http.StatusNotFound,
	"error":         http.StatusInternalServerError,
	"no_yes":        http.StatusConflict,
	"several":       http.StatusConflict,
	"changed":       http.StatusConflict,
	"no_target":     http.StatusConflict,
	"needs_yes":     http.StatusConflict,
	"asleep":        http.StatusConflict,
	"no_project":    http.StatusConflict,
	"which_project": http.StatusConflict,
	"empty":         http.StatusConflict,
	"unreadable":    http.StatusConflict,
	"expired":       http.StatusConflict,
	"busy":          http.StatusConflict,
	"private":       http.StatusConflict,
	"long":          http.StatusConflict,
	"desk":          http.StatusConflict,
	"draft":         http.StatusConflict,
	"not_ready":     http.StatusConflict,
	"which_account": http.StatusConflict,
	"codex":         http.StatusConflict,
	"awake":         http.StatusConflict,
	"not_deferred":  http.StatusConflict,
	"unsafe":        http.StatusBadRequest,
	"bad_time":      http.StatusBadRequest,
	"not_allowed":   http.StatusConflict,
}

func writeVoiceRun(w http.ResponseWriter, r voiceRunResult) {
	code, refused := voiceRefusals[r.Result]
	if !refused {
		code = http.StatusOK
	}
	writeRemoteJSON(w, code, r)
}

// allowVoiceTime gives this one response longer than the server's write
// timeout, as handleNew does for a launch.
func allowVoiceTime(w http.ResponseWriter, d time.Duration) {
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d)); err != nil {
		teardownLogf("remote: voice: can't extend the write deadline, so the response may be cut at the server's timeout: %v", err)
	}
}

func (h *remoteHub) serveVoicePropose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind string   `json:"kind"`
		Args []string `json:"args"`
	}
	if !decodeRemoteBodyMax(w, r, &req, voiceBodyMax) {
		return
	}
	propose, ok := voiceProposalKinds[req.Kind]
	if !ok {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	allowVoiceTime(w, 2*voiceProposeBudget)
	ctx, cancel := context.WithTimeout(r.Context(), voiceProposeBudget)
	defer cancel()
	d, refused := propose(h, ctx, req.Args)
	if refused != "" {
		code, ok := voiceRefusals[refused]
		if !ok {
			code = http.StatusConflict
		}
		writeRemoteJSON(w, code, struct {
			Result string   `json:"result"`
			Lines  []string `json:"lines,omitempty"`
		}{refused, d.lines})
		return
	}
	if l, covered := voiceStandingLine(ctx, d.standing, h.nowFn()); l != "" {
		d.lines = append(d.lines, l)
		d.unasked = covered
	}
	// Timed once everything is resolved: words said before the proposal
	// existed cannot be a yes to it.
	p := h.proposals.putDraft(req.Kind, d, time.Now())
	writeRemoteJSON(w, http.StatusOK, struct {
		ID    string   `json:"id"`
		Lines []string `json:"lines"`
	}{p.ID, p.Lines})
}

// voiceActLimit is how long one run or brief may hold off the lobby's restart:
// by then its client has given up. A variable for the tests.
var voiceActLimit = voiceRunClientTimeout

// beginVoiceAct marks a run, a brief, a wrap-up request or a wake as in flight
// until the returned func is called, or until voiceActLimit has passed: one
// that hangs must not hold the restart for good.
func (h *remoteHub) beginVoiceAct() (end func()) { return h.beginVoiceActFor(voiceActLimit) }

// beginVoiceActFor is beginVoiceAct with a limit of its own, for a transfer.
func (h *remoteHub) beginVoiceActFor(d time.Duration) (end func()) {
	h.acts.Add(1)
	once := sync.OnceFunc(func() { h.acts.Add(-1) })
	limit := time.AfterFunc(d, once)
	return func() { limit.Stop(); once() }
}

// voiceActing reports whether anything beginVoiceAct marks is in flight. It
// takes no lock: the lobby's Update asks it. Nil-safe, like setDeferFn.
func (h *remoteHub) voiceActing() bool { return h != nil && h.acts.Load() > 0 }

// serveVoiceCancel drops the proposal after a no. Any speech lets a run through,
// so one left in place could be carried out later by mistake. A brief waiting
// under an ID already run was approved, and stays.
func (h *remoteHub) serveVoiceCancel(w http.ResponseWriter, _ *http.Request) {
	res := "nothing proposed"
	if h.proposals.drop(time.Now()) {
		res = "cancelled"
	}
	writeRemoteJSON(w, http.StatusOK, remoteResult{res})
}

// serveVoiceRun runs the proposal under an ID. Without speech it refuses and
// leaves the proposal to be run later, unless his standing permission covers it
// now; past that the ID is used up before anything else happens, whatever comes
// of it.
func (h *remoteHub) serveVoiceRun(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.ID == "" {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	p, ok := h.proposals.peek(req.ID, time.Now())
	if !ok {
		writeVoiceRun(w, voiceRunResult{Result: "expired"})
		return
	}
	spoke, err := h.spokeFn(p.At)
	if err != nil {
		teardownLogf("remote: voice run %s: whether he spoke can't be told: %v", p.ID, err)
	}
	// Without a conductor, or a transcript of its to read, there is no telling
	// whose call this is, so a standing permission does not stand in for one.
	var g voiceGrant
	covered := false
	if err == nil && p.standing != nil && h.hasVoiceConductor() {
		allowVoiceTime(w, voiceRunClientTimeout)
		check, cancel := context.WithTimeout(r.Context(), voiceProposeBudget)
		var why string
		g, why, covered = p.standing(check)
		covered = covered && why == ""
		cancel()
	}
	if err != nil || !spoke && !covered && !p.unasked {
		writeVoiceRun(w, voiceRunResult{Result: "no_yes"})
		return
	}
	defer h.beginVoiceAct()()
	p, refused := h.proposals.take(req.ID, time.Now())
	if refused != "" {
		writeVoiceRun(w, voiceRunResult{Result: refused})
		return
	}
	if p.unasked && !covered {
		// It was not read back to him, so nothing he said since is a yes to it.
		writeVoiceRun(w, voiceRunResult{Result: "changed"})
		return
	}
	allowVoiceTime(w, voiceRunClientTimeout)
	// The run outlives the request: a caller that hangs up must not cut an
	// action off half way.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), voiceRunBudget)
	defer cancel()
	ctx = context.WithValue(ctx, voiceRunIDKey{}, p.ID)
	// Logged before as well: the action may end the lobby.
	what := voiceRunLogText(p)
	if covered {
		what += "; under his standing permission until " + g.until.Format(time.RFC3339)
	}
	teardownLogf("remote: voice run %s (%s) starting: %s", p.ID, p.Kind, what)
	var res voiceRunResult
	if covered {
		// Also when he has spoken: on a call he says things that are no yes to
		// this, and the careful way does the same.
		res = p.runStanding(ctx, g)
	} else {
		res = p.run(ctx)
	}
	teardownLogf("remote: voice run %s (%s): %s %s: %s", p.ID, p.Kind, res.Result, res.Note, what)
	writeVoiceRun(w, res)
}

// voiceRunIDKey is the context key of the ID a run was approved under.
type voiceRunIDKey struct{}

func voiceRunID(ctx context.Context) string {
	id, _ := ctx.Value(voiceRunIDKey{}).(string)
	return id
}

// voiceRunLogText is what the log says of p: what was read back, but never
// his words: of a clear only the target and the number of rows, of a new
// session only the project, of a remember only the kind, of an end only the
// target and whether it is forced, of a sleep only the target, of a transfer
// also where to, and of a tmux command no warnings, which can quote his unsent
// text or a dialog. A close quotes nothing of his, so all of it is logged.
func voiceRunLogText(p voiceProposal) string {
	lines := p.Lines
	switch p.Kind {
	case "clear", "end", "sleep", "transfer":
		lines = lines[:min(len(lines), 2)]
	case "remember", "new":
		lines = lines[:min(len(lines), 1)]
	case "tmux":
		var kept []string
		for _, l := range lines {
			if !strings.HasPrefix(l, "WARN ") {
				kept = append(kept, l)
			}
		}
		lines = kept
	}
	return strings.Join(lines, "; ")
}
