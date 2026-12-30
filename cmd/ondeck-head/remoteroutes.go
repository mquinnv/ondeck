package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The /remote/ routes: what the Even G2 glasses app polls and presses. They
// sit inside webHandler's mux, so webGuard (tailnet only) runs first; then
// every request but a CORS preflight needs the bearer token. Nothing a request
// carries is ever typed into a pane: an answer names an option ID, and
// sendRemoteAnswer types only what the freshly rebuilt detail offers under
// that ID.

const (
	// remoteDeferReason is the blocker recorded for a defer from the glasses.
	remoteDeferReason = "deferred from glasses"
	// remoteBodyMax caps a POST body; the largest legitimate one is an
	// answer of three short strings.
	remoteBodyMax = 4 << 10
	// remoteTranscriptEvents is how far back the transcript is read for the
	// last assistant message.
	remoteTranscriptEvents = 200
	// remoteDeferTimeout bounds the wait for the lobby's Update to take a
	// defer; well inside the server's write timeout.
	remoteDeferTimeout = 5 * time.Second
)

// remoteHub is the remote's state and its seams to tmux, the lobby and the
// model. mu guards cursor, voice, busy, pending, answered, deferFn, screenFn,
// sleepSessionFn and wakeSessionFn. suggest, sum, texts and
// proposals carry their own locks. gather, rio, suggestFn, voiceDeskFn, spokeFn,
// tmuxFn and transferFn are set once at construction (tests replace them before
// serving).
type remoteHub struct {
	fleet *webFleet
	cfg   RemoteConfig
	// secret is the bearer token, which may arrive after the hub is built
	// (remotesecret.go): until it does, /remote/ answers 404 as it did when
	// the hub was not built at all.
	secret *remoteSecret

	mu       sync.Mutex
	cursor   remoteCursor
	voice    voiceCursor          // the voice routes' own place in the queue
	busy     map[string]bool      // one answer in flight per session
	pending  map[string]bool      // suggestion generations in flight, by remoteSuggestKey
	answered map[string]time.Time // session name -> the Since it was last answered in
	deferFn  func(swSession, string) error
	screenFn func(session, client string, release bool) voiceScreenResult // voicescreen.go
	// sleepSessionFn and wakeSessionFn are the lobby's sleep and wake
	// (setSleepWakeFns), as webRemote has them.
	sleepSessionFn func(name, reason string, edit bool) error
	wakeSessionFn  func(name, note string, undefer bool) error

	// markMu is held over each write of a priority mark by voice, his or its
	// own, with the look at askedFirst before it, so that the two cannot land
	// in the wrong order. It is not mu, which must not wait for tmux.
	markMu sync.Mutex
	// askedFirst is when he last had voice put a session first in line, by
	// name (voicePriorityHis). markMu guards it.
	askedFirst map[string]time.Time

	suggest suggestCache
	texts   remoteTextCache
	// transcriptFn finds the transcript of the claude in a pane
	// (remoteTranscriptPath).
	transcriptFn func(pane string) (string, bool)
	gather       func(swSession) (remoteInputs, error)                            // reads transcript and marker, captures the pane last
	rio          func(pane string, rebuild func() (remoteDetail, error)) remoteIO // the sender's tmux calls, bound to pane
	sum          *summarizerSource                                                // drafts the suggestions; its key may arrive later
	suggestFn    func(lastText string) ([]string, error)                          // set by tests, in place of sum
	// voiceDeskFn sets (on) a session's priority mark (the lobby's p) with
	// voiceDeskOption at its Since, which voice uses to put a desk-only
	// session first in the desk's queue, or clears both (off).
	voiceDeskFn func(swSession, bool) error

	proposals voiceProposals // voicepropose.go; has its own lock
	grants    voiceGrants    // voicegrant.go; has its own lock
	// voiceBgSent is voice's last message to each session that had only
	// background work running (voicebackground.go).
	voiceBgSent map[string]voiceBackgroundSent
	// spokeFn reports whether the user said anything on the call, or typed
	// anything to the conductor, after a time (voiceyes.go).
	spokeFn func(after time.Time) (bool, error)
	tmuxFn  voiceTmuxFn  // runs what voice proposes and looks at (voicetmux.go)
	acts    atomic.Int32 // voice actions in flight (voiceActing)
	// memory is the conductor's store (voicememory.go), one for the hub since
	// its lock is per value. Nil when the state directory can't be told.
	memory *voiceMemory

	// For a new session by voice (voicenew.go). projectDirs are
	// launch.project_dirs, as webRemote has them. launchMu is the phone
	// remote's when there is one, so that the two never launch together.
	// These and the functions are set before serving.
	projectDirs []string
	launchMu    *sync.Mutex
	launchFn    func(ctx context.Context, args []string) (string, error)
	nowFn       func() time.Time
	sleepFn     func(time.Duration)
	briefs      voiceBriefs // has its own lock

	// For a transfer by voice (voicemanage.go). claude, the accounts there
	// are, is set before serving.
	claude     ClaudeConfig
	transferFn func(name, account string, codex bool, client string) (string, error)
	// sideFn counts the open questions and the waiting messages that the phone
	// remote holds for a session (remoteSide.counts), nil without one. Set
	// before serving; it takes a lock of its own, and none of the hub's.
	sideFn func(swSession) (questions, waiting int)
}

// newRemoteHub builds a hub wired to the live pane, transcript and model.
// sum may be nil (summaries off), which means no suggestions.
func newRemoteHub(fleet *webFleet, cfg RemoteConfig, token string, sum *Summarizer) *remoteHub {
	return newRemoteHubWith(fleet, cfg, fixedRemoteSecret(token), fixedSummarizer(sum))
}

// newRemoteHubWith is newRemoteHub with a secret and a summarizer that may
// still be loading.
func newRemoteHubWith(fleet *webFleet, cfg RemoteConfig, secret *remoteSecret, sum *summarizerSource) *remoteHub {
	h := &remoteHub{
		fleet:       fleet,
		cfg:         cfg,
		secret:      secret,
		sum:         sum,
		busy:        map[string]bool{},
		pending:     map[string]bool{},
		answered:    map[string]time.Time{},
		askedFirst:  map[string]time.Time{},
		voiceBgSent: map[string]voiceBackgroundSent{},
		voice:       voiceCursor{desk: map[string]voiceDeskEntry{}},
		texts:       remoteTextCache{read: lastAssistantText},
		rio:         liveRemoteIO,
		voiceDeskFn: setVoiceDesk,
		tmuxFn:      voiceTmuxOn(),
		launchMu:    new(sync.Mutex),
		launchFn:    runLauncher,
		nowFn:       time.Now,
		sleepFn:     time.Sleep,
		transferFn:  swTransferRun,
	}
	h.spokeFn = h.conductorSpokeAfter
	if dir, err := voiceStateDir(); err == nil {
		h.memory = &voiceMemory{path: filepath.Join(dir, voiceMemoryFile)}
	}
	h.gather = func(s swSession) (remoteInputs, error) { return gatherRemote(s, h.texts.get) }
	h.transcriptFn = func(pane string) (string, bool) {
		return remoteTranscriptPath(paneMapDir(), claudeProjectsPath(), pane)
	}
	return h
}

// suggester drafts replies to a last message, or is nil while nothing can.
func (h *remoteHub) suggester() func(lastText string) ([]string, error) {
	if h.suggestFn != nil {
		return h.suggestFn
	}
	s := h.sum.get()
	if s == nil {
		return nil
	}
	return func(last string) ([]string, error) {
		return s.SuggestReplies(context.Background(), last)
	}
}

// setDeferFn installs the lobby's defer path once the tea.Program exists.
// Nil-safe, so the lobby can call it whether or not the remote is on.
func (h *remoteHub) setDeferFn(fn func(swSession, string) error) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.deferFn = fn
}

// setSleepWakeFns installs the lobby's sleep and wake paths, as setDeferFn does
// its defer.
func (h *remoteHub) setSleepWakeFns(sleep func(name, reason string, edit bool) error, wake func(name, note string, undefer bool) error) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sleepSessionFn, h.wakeSessionFn = sleep, wake
}

// remoteDeferMsg asks the lobby's Update to defer sess; the result goes to
// done, which must be buffered.
type remoteDeferMsg struct {
	sess   swSession
	reason string
	done   chan error
}

// remoteDeferVia is the hub's deferFn in the lobby: it hands the defer to
// Update through send (tea.Program.Send) and waits up to timeout for it.
func remoteDeferVia(send func(tea.Msg), timeout time.Duration) func(swSession, string) error {
	return func(sess swSession, reason string) error {
		done := make(chan error, 1)
		// Send blocks until the program reads it; after the program has
		// exited it returns at once. Either way the wait below is bounded.
		go send(remoteDeferMsg{sess: sess, reason: reason, done: done})
		select {
		case err := <-done:
			return err
		case <-time.After(timeout):
			return errors.New("the lobby did not take the defer")
		}
	}
}

// remoteDeferCmd is Update's handling of remoteDeferMsg: the same toggle the
// lobby's own defer key writes, reported on done.
func remoteDeferCmd(msg remoteDeferMsg) tea.Cmd {
	return func() tea.Msg {
		setDeferCmd(swDeferTarget(msg.sess), true, msg.reason)()
		msg.done <- nil
		return nil
	}
}

// Wire shapes; glasses/src/types.ts mirrors them.
type remoteQueue struct {
	Pos   int `json:"pos"`
	Total int `json:"total"`
}

type remoteNextView struct {
	TakenAt string        `json:"taken_at"`
	Queue   remoteQueue   `json:"queue"`
	Working int           `json:"working"`
	Detail  *remoteDetail `json:"detail"`
}

type remoteFleetSession struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	State    string `json:"state"`
	Waiting  bool   `json:"waiting"`
	Deferred bool   `json:"deferred"`
	// Closing says how far a wrap-up has got (voiceClosingText).
	Closing string `json:"closing,omitempty"`
}

type remoteFleetView struct {
	Sessions []remoteFleetSession `json:"sessions"`
}

type remoteResult struct {
	Result string `json:"result"`
}

// remoteHandler serves /remote/. CORS headers go on every response (the app
// is served from a phone-local origin), a preflight is answered without a
// token, and everything else needs the bearer token.
func remoteHandler(h *remoteHub) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /remote/next", h.serveNext)
	mux.HandleFunc("GET /remote/fleet", h.serveFleet)
	mux.HandleFunc("POST /remote/answer", h.serveAnswer)
	mux.HandleFunc("POST /remote/skip", h.serveSkip)
	mux.HandleFunc("POST /remote/defer", h.serveDefer)
	mux.HandleFunc("GET /remote/voice/next", h.serveVoiceNext)
	mux.HandleFunc("GET /remote/voice/show", h.serveVoiceShow)
	mux.HandleFunc("POST /remote/voice/answer", h.serveVoiceAnswer)
	mux.HandleFunc("POST /remote/voice/skip", h.serveVoiceSkip)
	mux.HandleFunc("POST /remote/voice/defer", h.serveVoiceDefer)
	mux.HandleFunc("POST /remote/voice/undefer", h.serveVoiceUndefer)
	mux.HandleFunc("POST /remote/voice/wake", h.serveVoiceWake)
	mux.HandleFunc("POST /remote/voice/priority", h.serveVoicePriority)
	mux.HandleFunc("POST /remote/voice/wrap", h.serveVoiceWrap)
	mux.HandleFunc("POST /remote/voice/screen", h.serveVoiceScreen)
	mux.HandleFunc("POST /remote/voice/remember", h.serveVoiceRemember)
	mux.HandleFunc("POST /remote/voice/finish", h.serveVoiceFinish)
	mux.HandleFunc("POST /remote/voice/forget", h.serveVoiceForget)
	mux.HandleFunc("POST /remote/voice/release", h.serveVoiceRelease)
	mux.HandleFunc("POST /remote/voice/propose", h.serveVoicePropose)
	mux.HandleFunc("POST /remote/voice/run", h.serveVoiceRun)
	mux.HandleFunc("POST /remote/voice/cancel", h.serveVoiceCancel)
	mux.HandleFunc("POST /remote/voice/revoke", h.serveVoiceRevoke)
	mux.HandleFunc("GET /remote/voice/allowed", h.serveVoiceAllowed)
	mux.HandleFunc("POST /remote/voice/brief", h.serveVoiceBrief)
	mux.HandleFunc("POST /remote/voice/look", h.serveVoiceLook)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Access-Control-Allow-Origin", "*")
		hd.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		hd.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		hd.Set("Access-Control-Max-Age", "600")
		hd.Set("Cache-Control", "no-store")
		hd.Set("X-Content-Type-Options", "nosniff")
		tok := h.secret.token()
		if tok == "" {
			// No token yet (or ever): refuse rather than accept any token.
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !remoteBearerOK(r, tok) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// remoteBearerOK compares the bearer token with tok in constant time.
func remoteBearerOK(r *http.Request, tok string) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || tok == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(tok)) == 1
}

func writeRemoteJSON(w http.ResponseWriter, code int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		teardownLogf("remote: encoding response: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(body)
}

// decodeRemoteBody reads one JSON object into v: size-limited, unknown fields
// refused, nothing after it. It writes the error response itself.
func decodeRemoteBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeRemoteBodyMax(w, r, v, remoteBodyMax)
}

// decodeRemoteBodyMax is decodeRemoteBody for a body of up to limit bytes.
func decodeRemoteBodyMax(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if dec.Decode(&struct{}{}) != io.EOF {
			err = errors.New("trailing data after the JSON object")
		}
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeRemoteJSON(w, http.StatusRequestEntityTooLarge, remoteResult{"too large"})
		} else {
			writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		}
		return false
	}
	return true
}

// remoteSnapshot is the unfiltered fleet and when it was taken, read
// together. The remote is the owner's own view, so private sessions show.
func (w *webFleet) remoteSnapshot() ([]swSession, time.Time) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return append([]swSession(nil), w.raw...), w.taken
}

// lobbySession is the name of the session the lobby runs in, "" if unknown.
func (w *webFleet) lobbySession() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.snap.Lobby
}

func (h *remoteHub) lookup(name string) (swSession, bool) {
	sessions, _ := h.fleet.remoteSnapshot()
	return swSnapshot{Sessions: sessions}.session(name)
}

// detail builds what the glasses show for sess. Suggestions come only from
// the cache, never the model, so the same episode rebuilds to the same
// options; that is what lets an answer's Rebuild match the episode the
// glasses saw.
func (h *remoteHub) detail(sess swSession) (remoteDetail, remoteInputs, error) {
	in := remoteInputs{Sess: sess}
	if sess.ClaudePane != "" {
		var err error
		if in, err = h.gather(sess); err != nil {
			return remoteDetail{}, in, err
		}
	}
	in.Replies = append([]string{}, h.cfg.Replies...)
	in.Suggested = nil
	if h.cfg.Suggest {
		in.Suggested, _ = h.suggest.get(sess.Name, sess.Since)
	}
	return buildRemoteDetail(in), in, nil
}

func remoteSuggestKey(name string, since time.Time) string {
	return fmt.Sprintf("%s\x00%d", name, since.UnixNano())
}

// fillSuggestions starts at most one background generation per session
// episode, for an idle session with an empty prompt whose suggestions are not
// cached yet. The result lands in the cache for a later poll. A failure is
// cached as no suggestions, so a broken model is not asked again every poll.
func (h *remoteHub) fillSuggestions(d remoteDetail, in remoteInputs) {
	if !h.cfg.Suggest || d.Kind != "idle" || d.Note != "" {
		return
	}
	suggest := h.suggester()
	if suggest == nil {
		return // not cached: the key may still arrive
	}
	name, since := in.Sess.Name, in.Sess.Since
	if _, ok := h.suggest.get(name, since); ok {
		return
	}
	if !h.claimSuggest(name, since) {
		return
	}
	key := remoteSuggestKey(name, since)
	last := strings.TrimSpace(in.LastText)
	go func() {
		var v []string
		if last != "" {
			var err error
			if v, err = suggest(last); err != nil {
				teardownLogf("remote: suggesting replies for %s: %v", name, err)
				v = nil
			}
		}
		h.suggest.put(name, since, v)
		h.mu.Lock()
		delete(h.pending, key)
		h.mu.Unlock()
	}()
}

// claimSuggest marks a generation for (name, since) pending, unless one is
// already pending or its result is already cached. The cache is checked
// again here, under mu: a generation fills the cache before it clears its
// pending mark (both under mu at the clear), so a caller whose own unlocked
// check missed cannot start a second generation for the same episode.
func (h *remoteHub) claimSuggest(name string, since time.Time) bool {
	key := remoteSuggestKey(name, since)
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.suggest.get(name, since); ok || h.pending[key] {
		return false
	}
	h.pending[key] = true
	return true
}

func (h *remoteHub) serveNext(w http.ResponseWriter, r *http.Request) {
	sessions, taken := h.fleet.remoteSnapshot()
	now := time.Now()
	h.mu.Lock()
	if name := r.URL.Query().Get("session"); name != "" {
		h.cursor.open(name)
	}
	sess, pos, total, ok := h.cursor.pick(sessions, now)
	h.pruneAnsweredLocked(sessions)
	sent := ok && h.answeredLocked(sess)
	h.mu.Unlock()

	v := remoteNextView{TakenAt: webTime(taken), Queue: remoteQueue{Pos: pos, Total: total}, Working: remoteWorking(sessions)}
	if ok {
		d, in, err := h.detail(sess)
		switch {
		case err != nil:
			// Still shown, so the wearer can skip or defer it.
			teardownLogf("remote: reading %s: %v", sess.Name, err)
			d = remoteDeskDetail(sess, noteCannotRead)
		case sent:
			d = remoteSentDetail(d, sess.Since)
		default:
			h.fillSuggestions(d, in)
		}
		v.Detail = &d
	}
	writeRemoteJSON(w, http.StatusOK, v)
}

// remoteSentDetail is d for a session answered moments ago, whose snapshot
// has not caught up. Offering the same options again would let a second tap
// repeat the answer.
func remoteSentDetail(d remoteDetail, since time.Time) remoteDetail {
	d.Note, d.Options = noteSent, []remoteOption{}
	d.Episode = remoteEpisode(since, d.Kind, noteSent+"\x00"+d.Body, nil)
	return d
}

// remoteDeskDetail is a detail that offers nothing, with note saying why.
func remoteDeskDetail(sess swSession, note string) remoteDetail {
	return remoteDetail{
		Session: sess.Name,
		Title:   remoteTitle(sess),
		Kind:    "desk",
		Note:    note,
		Options: []remoteOption{},
		Episode: remoteEpisode(sess.Since, "desk", note, nil),
	}
}

// answeredLocked reports whether sess was answered in its current episode.
// The caller holds mu.
func (h *remoteHub) answeredLocked(sess swSession) bool {
	since, ok := h.answered[sess.Name]
	return ok && since.Equal(sess.Since)
}

// pruneAnsweredLocked forgets answers whose session left or whose Since
// moved on. The caller holds mu.
func (h *remoteHub) pruneAnsweredLocked(sessions []swSession) {
	for name, since := range h.answered {
		s, ok := swSnapshot{Sessions: sessions}.session(name)
		if !ok || !s.Since.Equal(since) {
			delete(h.answered, name)
		}
	}
}

func (h *remoteHub) serveFleet(w http.ResponseWriter, r *http.Request) {
	sessions, _ := h.fleet.remoteSnapshot()
	v := remoteFleetView{Sessions: []remoteFleetSession{}}
	for _, s := range sessions {
		v.Sessions = append(v.Sessions, remoteFleetSession{
			Name:     s.Name,
			Title:    remoteTitle(s),
			State:    s.State,
			Waiting:  isWaiting(s.State) && !voiceIdle(s),
			Deferred: s.Deferred,
			Closing:  h.voiceClosing(s),
		})
	}
	writeRemoteJSON(w, http.StatusOK, v)
}

// remoteAnswerStatus maps sendRemoteAnswer's error to the response. Order
// matters: an unverified error wraps the rebuild failure that caused it, which
// may itself be errRemoteChanged.
func remoteAnswerStatus(err error) (int, string) {
	switch {
	case err == nil:
		return http.StatusOK, "sent"
	case errors.Is(err, errRemoteUnverified):
		return http.StatusConflict, "unverified"
	case errors.Is(err, errRemoteTyped):
		return http.StatusConflict, "typed"
	case errors.Is(err, errRemoteUnsafe):
		return http.StatusConflict, "unsafe"
	case errors.Is(err, errRemoteStuck):
		return http.StatusConflict, "stuck"
	case errors.Is(err, errRemoteDraft):
		return http.StatusConflict, "draft"
	case errors.Is(err, errRemoteNotIdle):
		return http.StatusConflict, "not_idle"
	case errors.Is(err, errRemoteChanged), errors.Is(err, errRemoteNoOpt):
		// An option the rebuilt detail does not offer: the glasses' view is
		// stale. Nothing was sent.
		return http.StatusConflict, "changed"
	}
	return http.StatusInternalServerError, "error"
}

func (h *remoteHub) serveAnswer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Session string `json:"session"`
		Episode string `json:"episode"`
		Option  string `json:"option"`
	}
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.Session == "" || req.Episode == "" || req.Option == "" {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	sess, ok := h.lookup(req.Session)
	if !ok || sess.ClaudePane == "" {
		writeRemoteJSON(w, http.StatusNotFound, remoteResult{"gone"})
		return
	}
	if sess.VoiceConductor && !strings.HasPrefix(req.Option, "key:") {
		// A reply is typed, and what is typed to the conductor counts as his
		// yes to whatever it has proposed (voiceyes.go).
		writeRemoteJSON(w, http.StatusConflict, remoteResult{"unsafe"})
		return
	}
	if refused := h.claimAnswer(sess); refused != "" {
		writeRemoteJSON(w, http.StatusConflict, remoteResult{refused})
		return
	}
	defer h.releaseAnswer(sess)

	// sess is fixed for the whole answer, so Rebuild reads the same pane
	// SendKey and Nudge act on, and both rebuilds hash the same Since.
	pane := sess.ClaudePane
	rebuild := func() (remoteDetail, error) {
		d, _, err := h.detail(sess)
		return d, err
	}
	err := sendRemoteAnswer(pane, req.Episode, req.Option, h.rio(pane, rebuild))
	code, result := remoteAnswerStatus(err)
	if code == http.StatusInternalServerError {
		teardownLogf("remote: answering %s: %v", sess.Name, err)
	}
	h.noteAnswer(sess, result, &h.cursor)
	writeRemoteJSON(w, code, remoteResult{result})
}

// claimAnswer marks an answer to sess in flight. It returns "" once claimed,
// or the refusal: "changed" when sess was already answered in this episode
// (what the device saw is stale), "busy" when another answer is in flight.
// A claim is given back with releaseAnswer.
func (h *remoteHub) claimAnswer(sess swSession) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.answeredLocked(sess) {
		return "changed"
	}
	if h.busy[sess.Name] {
		return "busy"
	}
	h.busy[sess.Name] = true
	return ""
}

func (h *remoteHub) releaseAnswer(sess swSession) {
	h.mu.Lock()
	delete(h.busy, sess.Name)
	h.mu.Unlock()
}

// noteAnswer records an answer's result. When something reached the pane it
// remembers the episode as answered, and lets cur's opened session go so the
// device moves on to the queue.
func (h *remoteHub) noteAnswer(sess swSession, result string, cur *remoteCursor) {
	switch result {
	case "sent", "unverified", "typed":
		h.mu.Lock()
		h.answered[sess.Name] = sess.Since
		cur.release(sess.Name)
		h.mu.Unlock()
	}
}

type remoteSessionReq struct {
	Session string `json:"session"`
}

func (h *remoteHub) serveSkip(w http.ResponseWriter, r *http.Request) {
	h.skip(w, r, &h.cursor)
}

// skip walks cur (which mu guards) away from the named session's episode.
func (h *remoteHub) skip(w http.ResponseWriter, r *http.Request, cur *remoteCursor) {
	var req remoteSessionReq
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.Session == "" {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	sess, ok := h.lookup(req.Session)
	if !ok {
		writeRemoteJSON(w, http.StatusNotFound, remoteResult{"gone"})
		return
	}
	h.mu.Lock()
	cur.skip(sess.Name, sess.Since, time.Now())
	h.mu.Unlock()
	writeRemoteJSON(w, http.StatusOK, remoteResult{"skipped"})
}

// serveDefer defers the named session, then lets the glasses' cursor go of it if
// it was opened.
func (h *remoteHub) serveDefer(w http.ResponseWriter, r *http.Request) {
	var req remoteSessionReq
	if !decodeRemoteBody(w, r, &req) {
		return
	}
	if req.Session == "" {
		writeRemoteJSON(w, http.StatusBadRequest, remoteResult{"bad request"})
		return
	}
	sess, ok := h.lookup(req.Session)
	if !ok {
		writeRemoteJSON(w, http.StatusNotFound, remoteResult{"gone"})
		return
	}
	// A sleeper has no tmux session to hold the mark; it is already
	// deferred anyway.
	if sess.Sleeping {
		writeRemoteJSON(w, http.StatusConflict, remoteResult{"asleep"})
		return
	}
	h.mu.Lock()
	fn := h.deferFn
	h.mu.Unlock()
	if fn == nil {
		writeRemoteJSON(w, http.StatusServiceUnavailable, remoteResult{"error"})
		return
	}
	if err := fn(sess, remoteDeferReason); err != nil {
		teardownLogf("remote: deferring %s: %v", sess.Name, err)
		writeRemoteJSON(w, http.StatusInternalServerError, remoteResult{"error"})
		return
	}
	h.mu.Lock()
	h.cursor.release(sess.Name)
	h.mu.Unlock()
	writeRemoteJSON(w, http.StatusOK, remoteResult{"deferred"})
}

// gatherRemote reads what buildRemoteDetail needs for sess. The transcript
// and marker reads come first and the pane captures last, the plain one
// (which decides the keys) at the very end: the time between that capture and
// a keypress is the window in which the dialog can change. lastText reads a
// transcript's last assistant text (the hub's cache).
func gatherRemote(sess swSession, lastText func(path string) string) (remoteInputs, error) {
	pane := sess.ClaudePane
	if pane == "" {
		return remoteInputs{}, errors.New("session has no claude pane")
	}
	in := remoteInputs{Sess: sess}
	dir := paneMapDir()
	if path, ok := remoteTranscriptPath(dir, claudeProjectsPath(), pane); ok {
		in.LastText = lastText(path)
	}
	if id, ok := readPaneSession(dir, pane); ok {
		in.Marker, in.MarkerOK = readAskMarker(askMarkerDir(), id)
	}
	home, _ := os.UserHomeDir()
	in.VimMode = claudeVimMode(os.Getenv, home)

	capture := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), teardownTmuxTimeout)
		defer cancel()
		return swTmux(ctx, append([]string{"capture-pane"}, args...)...)
	}
	var err error
	if in.CaptureE, err = capture("-e", "-p", "-t", pane); err != nil {
		return remoteInputs{}, fmt.Errorf("capture -e %s: %w", pane, err)
	}
	if in.Capture, err = capture("-p", "-t", pane); err != nil {
		return remoteInputs{}, fmt.Errorf("capture %s: %w", pane, err)
	}
	return in, nil
}

// remoteTranscriptPath finds pane's current transcript the way the head does:
// by the session id the hook recorded, under projectsDir, because the map's
// transcript_path goes stale when a session moves into a worktree. The map's
// own path is the fallback.
func remoteTranscriptPath(dir, projectsDir, pane string) (string, bool) {
	if id, ok := readPaneSession(dir, pane); ok {
		if path, found := transcripts.find(projectsDir, id, ""); found {
			return path, true
		}
	}
	if path, _, ok := readPaneMap(dir, pane); ok {
		return path, true
	}
	return "", false
}

// remoteTextCacheMax bounds the cache: one entry per transcript polled, and
// a long-lived lobby sees many.
const remoteTextCacheMax = 64

// remoteTextCache keeps the last assistant text per transcript, keyed by the
// file's size and mtime: a poll of an unchanged transcript costs one os.Stat.
type remoteTextCache struct {
	mu   sync.Mutex
	m    map[string]remoteTextEntry
	read func(path string) string
}

type remoteTextEntry struct {
	size int64
	mod  time.Time
	text string
}

func (c *remoteTextCache) get(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	c.mu.Lock()
	e, ok := c.m[path]
	c.mu.Unlock()
	if ok && e.size == fi.Size() && e.mod.Equal(fi.ModTime()) {
		return e.text
	}
	text := c.read(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil || len(c.m) >= remoteTextCacheMax {
		c.m = map[string]remoteTextEntry{}
	}
	c.m[path] = remoteTextEntry{size: fi.Size(), mod: fi.ModTime(), text: text}
	return text
}

// lastAssistantText is the newest main-chain assistant text in the
// transcript at path, "" when there is none or it cannot be read.
func lastAssistantText(path string) string {
	r := newEventReader(path)
	r.SeedFromEnd(remoteTranscriptEvents)
	events, err := r.Seeded()
	if err != nil {
		return ""
	}
	for i := len(events) - 1; i >= 0; i-- {
		if mainChainText(events[i]) {
			return events[i].UserText
		}
	}
	return ""
}

// liveRemoteIO is the sender's tmux seam for pane. SendKey refuses any other
// pane, so a key can only land where Rebuild looked.
func liveRemoteIO(pane string, rebuild func() (remoteDetail, error)) remoteIO {
	return remoteIO{
		Rebuild: rebuild,
		SendKey: func(p, key string) error {
			if p != pane {
				return fmt.Errorf("send key: pane %s is not the answered pane %s", p, pane)
			}
			ctx, cancel := context.WithTimeout(context.Background(), teardownTmuxTimeout)
			defer cancel()
			_, err := swTmux(ctx, "send-keys", "-t", pane, "-l", "--", key)
			return err
		},
		Nudge: func(p, text string) nudgeOutcome {
			if p != pane {
				return nudgeRefused
			}
			return nudgeClaudePaneOutcome(p, text)
		},
		Sleep: time.Sleep,
	}
}
