package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Hold to talk, the Mac's side: the sound of one press comes in, a local
// `earshot transcribe` turns it into words, and the words go back to the page,
// which sends them as text.
//
// What he said stays in memory, on its way through. Neither the sound nor the
// words may reach a file, the log or an error: the log gets sizes, times and
// exit codes only, a line that can't be read is not quoted (nor is its JSON
// error, which quotes a character), and earshot's stderr is dropped.

const (
	// The sound is 16 kHz mono signed 16-bit little-endian, two bytes a sample.
	talkMaxBytes = 60 * 16000 * 2         // earshot takes no more
	talkMinBytes = 3 * 16000 * 2 / 10     // 0.3 s
	talkHeldMax  = 4                      // presses whose sound is held at once
	talkUpload   = 60 * time.Second       // for the sound to arrive
	earshotReady = 60 * time.Second       // the first start on a Mac is slow
	earshotAsk   = 30 * time.Second       // for one press
	earshotIdle  = 10 * time.Minute       // unused, then stopped
	earshotGrace = 500 * time.Millisecond // to exit by itself, for its exit code
	// earshotLineMax bounds a line it writes: a minute's words are far shorter.
	earshotLineMax = 64 << 10
)

// earshotEnv is all of the lobby's environment that earshot gets: the lobby
// holds secrets. XDG_STATE_HOME is where the stored names are, without which
// it could not mask them.
var earshotEnv = []string{"HOME", "PATH", "XDG_STATE_HOME", "TMPDIR", "USER"}

// earshotErrors are the errors of earshot's that are shown as it words them.
var earshotErrors = []string{
	"voices.json is damaged and was left as it is",
	"voices.json could not be read",
}

// talkError is a refusal, as remoteError takes it.
type talkError struct {
	status    int
	code, msg string
}

func earshotError(msg string) *talkError {
	return &talkError{http.StatusServiceUnavailable, "earshot", msg}
}

func talkTimeout(msg string) *talkError {
	return &talkError{http.StatusGatewayTimeout, "timeout", msg}
}

const (
	earshotTorn     = "earshot gave an answer that can't be read; hold the button and say it again"
	earshotStopping = "the lobby is stopping; try again in a moment"
	earshotSlow     = "earshot was not ready in time; try again in a moment"
	earshotSilent   = "earshot took too long; hold the button and say it again"
	earshotBusy     = "earshot is still busy with what was said before; try again in a moment"
)

// transcriber owns the one earshot process. It is started when first needed,
// answers one press at a time, and is stopped when it has not been used for
// idleLimit and with the lobby. A lobby that dies or re-execs closes its pipes,
// which ends it too.
type transcriber struct {
	path                                         string // voice.earshot, "" for earshot on PATH
	uploadLimit, readyLimit, askLimit, idleLimit time.Duration

	held chan struct{} // a slot for each press whose sound is held
	turn chan struct{} // held by the press earshot works on

	mu      sync.Mutex
	child   *earshotChild
	users   int // requests that have child in hand
	uses    int // how often it was taken, so an old idle timer is known
	idle    *time.Timer
	stopped bool
}

func newTranscriber(path string) *transcriber {
	return &transcriber{
		path: path, uploadLimit: talkUpload, readyLimit: earshotReady, askLimit: earshotAsk, idleLimit: earshotIdle,
		held: make(chan struct{}, talkHeldMax), turn: make(chan struct{}, 1),
	}
}

// find is the program to run, or why there is none.
func (t *transcriber) find() (path, why string) {
	name := t.path
	if name == "" {
		name = "earshot"
	}
	onPath := !strings.Contains(name, "/")
	if !onPath && !filepath.IsAbs(name) {
		// Whatever lies in the lobby's current folder must not run.
		return "", "voice.earshot in config.yml must be a full path, or one that starts with ~/"
	}
	path, err := exec.LookPath(name) // refuses what it finds by a relative PATH entry
	switch {
	case err == nil:
		return path, ""
	case onPath:
		return "", name + " was not found on the lobby's PATH; set voice.earshot in config.yml to its full path and restart the lobby"
	}
	return "", "voice.earshot in config.yml names a file that is not there or can't be run"
}

// take gives the running earshot, or a new one, which may not be ready yet.
// give must follow.
func (t *transcriber) take() (*earshotChild, *talkError) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stopped {
		return nil, earshotError(earshotStopping)
	}
	if t.child == nil || t.child.isOver() {
		path, why := t.find()
		if why != "" {
			return nil, earshotError(why)
		}
		c, err := startEarshot(path, t.readyLimit)
		if err != nil {
			teardownLogf("remote: earshot could not be started: %v", err)
			return nil, earshotError("earshot could not be started; check voice.earshot in config.yml")
		}
		t.child = c
	}
	t.users++
	t.uses++
	return t.child, nil
}

func (t *transcriber) give() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.users--; t.users > 0 || t.stopped {
		return
	}
	if t.idle != nil {
		t.idle.Stop()
	}
	uses := t.uses
	t.idle = time.AfterFunc(t.idleLimit, func() { t.stopIdle(uses) })
}

// stopIdle stops earshot unless it was taken since uses was read. A press that
// comes after finds none and starts one.
func (t *transcriber) stopIdle(uses int) {
	t.mu.Lock()
	c := t.child
	if t.users > 0 || t.uses != uses || c == nil || c.isOver() {
		t.mu.Unlock()
		return
	}
	t.child = nil
	t.mu.Unlock()
	teardownLogf("remote: earshot has not been used for a while, stopping it")
	c.kill()
}

// stop ends earshot for good, and whatever waits for it. Nil-safe.
func (t *transcriber) stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.stopped = true
	c := t.child
	t.child = nil
	if t.idle != nil {
		t.idle.Stop()
	}
	t.mu.Unlock()
	if c == nil {
		return
	}
	c.fail(earshotError(earshotStopping))
	select {
	case <-c.gone:
	case <-time.After(webShutdownBudget):
		teardownLogf("remote: earshot has not gone yet")
	}
}

// warm starts earshot if need be and waits until it is ready.
func (t *transcriber) warm(ctx context.Context) *talkError {
	c, terr := t.take()
	if terr != nil {
		return terr
	}
	defer t.give()
	return c.waitReady(ctx)
}

// words is what is said in pcm, "" for nothing. The wait for its turn and for
// earshot to be ready count in the time it may take. When ctx ends first the
// error means nothing to anybody.
func (t *transcriber) words(ctx context.Context, pcm []byte) (string, *talkError) {
	ctx, cancel := context.WithTimeout(ctx, t.readyLimit+t.askLimit)
	defer cancel()
	select {
	case t.turn <- struct{}{}:
		defer func() { <-t.turn }()
	case <-ctx.Done():
		return "", talkTimeout(earshotBusy)
	}
	c, terr := t.take()
	if terr != nil {
		return "", terr
	}
	defer t.give()
	if terr := c.waitReady(ctx); terr != nil {
		return "", terr
	}
	line, terr := c.ask(ctx, pcm, t.askLimit)
	if terr != nil {
		return "", terr
	}
	var reply struct {
		Text  *string `json:"text"`
		Error *string `json:"error"`
	}
	if err := json.Unmarshal(line, &reply); err != nil || (reply.Text == nil) == (reply.Error == nil) {
		teardownLogf("remote: earshot wrote a line that can't be read (%d bytes), stopping it", len(line))
		c.kill()
		return "", earshotError(earshotTorn)
	}
	if reply.Error != nil {
		for _, known := range earshotErrors {
			if *reply.Error == known {
				return "", earshotError("earshot: " + known)
			}
		}
		return "", earshotError("the sound could not be turned into words; hold the button and say it again")
	}
	return strings.TrimSpace(*reply.Text), nil
}

// earshotChild is one run of `earshot transcribe`. It writes {"ready":true},
// then one line for each press it is given.
type earshotChild struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	replies chan []byte   // lines after the ready line; one at most is owed
	ready   chan struct{} // closed at the ready line
	gone    chan struct{} // closed when it has ended and been waited for
	exit    int           // set before gone is closed; -1 when a signal ended it

	mu   sync.Mutex
	owed bool       // it has a whole press, or all but its end, and has not answered
	over bool       // killed, or its output has ended: not to be asked again
	why  *talkError // why the lobby ended it, nil when it did not say
}

// startEarshot starts the program at path.
//
// The pipes are close-on-exec, so no other child of the lobby holds an end of
// them, nor does a re-exec'd lobby.
func startEarshot(path string, readyLimit time.Duration) (*earshotChild, error) {
	cmd := exec.Command(path, "transcribe")
	cmd.Env = []string{} // nil would be all of the lobby's
	for _, name := range earshotEnv {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &earshotChild{
		cmd: cmd, stdin: stdin, stdout: stdout,
		replies: make(chan []byte, 1), ready: make(chan struct{}), gone: make(chan struct{}),
	}
	go c.run(readyLimit)
	return c, nil
}

func (c *earshotChild) run(readyLimit time.Duration) {
	began := time.Now()
	late := time.AfterFunc(readyLimit, func() { c.fail(talkTimeout(earshotSlow)) })
	c.read(func() {
		if late.Stop() {
			teardownLogf("remote: earshot is ready after %v", time.Since(began).Round(time.Millisecond))
			close(c.ready)
		}
	})
	late.Stop()
	c.setOver()
	// Its output has ended, so it is ending or no use. Left alone for a moment
	// it gives its exit code.
	_ = c.stdin.Close()
	end := time.AfterFunc(earshotGrace, c.kill)
	_ = c.cmd.Wait() // the exit code says it
	end.Stop()
	c.exit = c.cmd.ProcessState.ExitCode()
	teardownLogf("remote: earshot ended after %v, exit code %d", time.Since(began).Round(time.Millisecond), c.exit)
	close(c.gone)
}

// read takes its lines until there are no more, or one is out of place.
func (c *earshotChild) read(ready func()) {
	r := bufio.NewReaderSize(c.stdout, earshotLineMax)
	for first := true; ; first = false {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			c.fail(earshotError(earshotTorn))
			return
		}
		if err != nil {
			return // half a line is no answer
		}
		if first {
			var hello struct {
				Ready bool `json:"ready"`
			}
			if json.Unmarshal(line, &hello) != nil || !hello.Ready {
				c.fail(earshotError("the program at voice.earshot does not answer as earshot does; update earshot, or check the path"))
				return
			}
			ready()
			continue
		}
		c.mu.Lock()
		owed := c.owed
		c.owed = false
		c.mu.Unlock()
		if !owed { // it would pass for the next press's words
			c.fail(earshotError(earshotTorn))
			return
		}
		c.replies <- append([]byte(nil), line...) // has room: one is owed at a time
	}
}

// kill ends it at once, which is safe at any time: it writes no files. Closing
// the pipes frees whatever waits on them, and ends an earshot that was started
// by a script at voice.earshot.
func (c *earshotChild) kill() {
	c.setOver()
	_ = c.cmd.Process.Kill()
	_ = c.stdin.Close()
	_ = c.stdout.Close()
}

func (c *earshotChild) setOver() {
	c.mu.Lock()
	c.over = true
	c.mu.Unlock()
}

func (c *earshotChild) isOver() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.over
}

// fail kills it and keeps the first reason, for whoever waits.
func (c *earshotChild) fail(why *talkError) {
	c.mu.Lock()
	if c.why == nil {
		c.why = why
	}
	c.mu.Unlock()
	c.kill()
}

// ended is why it is gone. gone must be closed.
func (c *earshotChild) ended() *talkError {
	c.mu.Lock()
	why := c.why
	c.mu.Unlock()
	if why != nil {
		return why
	}
	select {
	case <-c.ready:
		return earshotError(fmt.Sprintf("earshot stopped before it answered (exit code %d); hold the button and say it again", c.exit))
	default:
	}
	switch c.exit {
	case 1: // nearly always the models, and its own words are not read
		return earshotError("earshot could not start (exit code 1). Its speech models are probably not on this Mac yet: run `earshot models` once in a terminal there")
	case 2:
		return earshotError("this earshot does not know `transcribe` (exit code 2); update it")
	}
	return earshotError(fmt.Sprintf("earshot could not start (exit code %d)", c.exit))
}

// waitReady waits until it can be asked. It goes on loading when ctx ends: the
// next press wants it too, and readyLimit bounds it.
func (c *earshotChild) waitReady(ctx context.Context) *talkError {
	select {
	case <-c.ready:
		return nil
	case <-c.gone:
	case <-ctx.Done():
		return talkTimeout(earshotSlow)
	}
	select {
	case <-c.ready: // and gone since; ask finds that out
		return nil
	default:
		return c.ended()
	}
}

// ask gives it one press and waits for the line. One at a time (transcriber.turn).
// After an error it has been killed or is gone, so an answer that comes late is nobody's.
func (c *earshotChild) ask(ctx context.Context, pcm []byte, limit time.Duration) ([]byte, *talkError) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	wrote := make(chan error, 1)
	go func() {
		last := max(len(pcm)-2, 0)
		err := binary.Write(c.stdin, binary.BigEndian, uint32(len(pcm)))
		if err == nil {
			_, err = c.stdin.Write(pcm[:last])
		}
		if err == nil {
			// It can't answer before it has the last sample. A line from before
			// that is a late one of an earlier press.
			c.mu.Lock()
			c.owed = true
			c.mu.Unlock()
			_, err = c.stdin.Write(pcm[last:])
		}
		wrote <- err
	}()
	var replies chan []byte // nil until it has the whole press
	for {
		select {
		case err := <-wrote:
			if wrote = nil; err == nil {
				replies = c.replies
			} // else it is ending: gone follows
		case line := <-replies:
			return line, nil
		case <-c.gone:
			select {
			case line := <-replies: // answered, then ended
				return line, nil
			default:
			}
			return nil, c.ended()
		case <-ctx.Done():
			c.kill()
			return nil, talkTimeout(earshotSilent)
		}
	}
}

// remoteTalkView is whether hold to talk can work for the request that asked:
// that it did not come through Cloudflare, and that there is an earshot to run.
// It does not start earshot, so missing models show only at warm or talk. The
// page itself must see to the rest: whether it is a secure page (HTTPS, or
// localhost), and whether it may use a microphone.
type remoteTalkView struct {
	OK  bool   `json:"ok"`
	Why string `json:"why,omitempty"`
}

const talkCloudflare = "hold to talk does not work through Cloudflare, which could hear it; open the remote over Tailscale, or type"

func (r *webRemote) talkView(req *http.Request) remoteTalkView {
	if r.throughCloudflare(req) {
		return remoteTalkView{Why: talkCloudflare}
	}
	_, why := r.talk.find()
	return remoteTalkView{OK: why == "", Why: why}
}

// throughCloudflare is the guard's own test (cameThroughCloudflare), and the
// identity that only the guard's Cloudflare path sets.
func (r *webRemote) throughCloudflare(req *http.Request) bool {
	var v *accessVerifier
	if r.accessHost != "" {
		v = &accessVerifier{hostname: r.accessHost}
	}
	return accessIdentity(req) != "" || cameThroughCloudflare(req, v)
}

// refuseCloudflare answers a request that came through Cloudflare. Its body is
// not read: not here, and not by net/http either, which would read the rest of
// it to use the connection again.
func (r *webRemote) refuseCloudflare(w http.ResponseWriter, req *http.Request) bool {
	if !r.throughCloudflare(req) {
		return false
	}
	w.Header().Set("Connection", "close")
	remoteError(w, http.StatusForbidden, "cloudflare", talkCloudflare)
	return true
}

// talkDeadlines replaces the server's deadlines: for the body to arrive, and
// for the longest wait on earshot after it.
func (r *webRemote) talkDeadlines(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	by := time.Now().Add(r.talk.uploadLimit)
	answer := by.Add(r.talk.readyLimit + r.talk.askLimit + webWriteTimeout)
	if err := errors.Join(rc.SetReadDeadline(by), rc.SetWriteDeadline(answer)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		teardownLogf("remote: talk: deadlines: %v", err)
	}
}

// handleTalkWarm is POST /api/remote/talk/warm: it answers when earshot is
// ready, so that the page can say what is wrong before he has spoken.
func (r *webRemote) handleTalkWarm(w http.ResponseWriter, req *http.Request) {
	if r.refuseCloudflare(w, req) {
		return
	}
	r.talkDeadlines(w)
	if !decodeRemote(w, req, &struct{}{}) {
		return
	}
	if terr := r.talk.warm(req.Context()); terr != nil {
		remoteError(w, terr.status, terr.code, terr.msg)
		return
	}
	remoteJSON(w, remoteOK{OK: true})
}

type remoteTalkOK struct {
	Text string `json:"text"`
}

// handleTalk is POST /api/remote/talk: the sound of one press in, its words
// out. Nothing reaches a session: the page sends the words.
func (r *webRemote) handleTalk(w http.ResponseWriter, req *http.Request) {
	if r.refuseCloudflare(w, req) {
		return
	}
	refuse := func(e *talkError) { remoteError(w, e.status, e.code, e.msg) }
	tooLong := &talkError{http.StatusRequestEntityTooLarge, "long", "that was over 60 seconds; say it in parts"}
	if req.ContentLength > talkMaxBytes {
		w.Header().Set("Connection", "close")
		refuse(tooLong)
		return
	}
	select {
	case r.talk.held <- struct{}{}:
		defer func() { <-r.talk.held }()
	default:
		w.Header().Set("Connection", "close")
		refuse(earshotError(earshotBusy))
		return
	}
	r.talkDeadlines(w)
	began := time.Now()
	pcm, err := io.ReadAll(http.MaxBytesReader(w, req.Body, talkMaxBytes))
	if err != nil {
		var big *http.MaxBytesError
		switch {
		case errors.As(err, &big):
			refuse(tooLong)
		case errors.Is(err, os.ErrDeadlineExceeded):
			refuse(talkTimeout("the sound took too long to arrive; hold the button and say it again"))
		default:
			refuse(&talkError{http.StatusBadRequest, "audio", "the sound did not arrive whole; hold the button and say it again"})
		}
		return
	}
	switch {
	case len(pcm) < talkMinBytes:
		refuse(&talkError{http.StatusBadRequest, "audio", "that was too short; hold the button while you speak"})
		return
	case len(pcm)%2 != 0:
		refuse(&talkError{http.StatusBadRequest, "audio", "the sound is not 16 kHz mono 16-bit"})
		return
	}
	arrived := time.Now()
	text, terr := r.talk.words(req.Context(), pcm)
	outcome := "ok"
	switch {
	case req.Context().Err() != nil:
		outcome = "the page left"
	case terr != nil:
		outcome = terr.code
	case text == "":
		outcome = "silence"
	}
	teardownLogf("remote: talk: %d bytes in %v, answered in %v: %s", len(pcm),
		arrived.Sub(began).Round(time.Millisecond), time.Since(arrived).Round(time.Millisecond), outcome)
	switch {
	case terr != nil:
		refuse(terr)
	case text == "":
		refuse(&talkError{http.StatusUnprocessableEntity, "silence", "no words were heard; hold the button and say it again"})
	default:
		remoteJSON(w, remoteTalkOK{Text: text})
	}
}
