package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Messages beside a question. The remote's message box never answers what a
// session is asking: a message sent from it leaves the question open, to be
// answered later from the answers. Claude Code takes no message while a dialog
// is up, so an AskUserQuestion dialog is closed (Esc) and its question kept
// here as a heldAsk; the message says so to the session, and the answer names
// its question. A permission or plan dialog is an approval that Esc would
// refuse and no message can give, so there the message waits here instead
// (waitingSend) until the dialog has been answered.

type heldOption struct {
	Label string `json:"label"`
	Desc  string `json:"desc,omitempty"`
	// Text is what choosing it answers, when that is not Label.
	Text string `json:"text,omitempty"`
}

type heldQuestion struct {
	Question string       `json:"question"`
	Header   string       `json:"header,omitempty"`
	Options  []heldOption `json:"options,omitempty"`
	Multi    bool         `json:"multi,omitempty"`
	// Answer is one already given in the dialog, which closing it threw away.
	Answer string `json:"answer,omitempty"`
}

type heldAsk struct {
	ID        string         `json:"id"`
	Dialog    bool           `json:"dialog"` // asked in a dialog, not in a reply
	Questions []heldQuestion `json:"questions"`
	// Told is set once a message has told the session it is still open.
	Told bool `json:"told,omitempty"`
	// Reply is the hash of the session's last reply when it was held: the same
	// question in a later one has been asked again (reasked).
	Reply uint32 `json:"reply,omitempty"`
	At    int64  `json:"at"` // when it was held, unix ms
}

type waitingSend struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Error string `json:"error,omitempty"` // set: it stopped trying
	// Ask is the held question this message answers, if any: held again
	// should the message be taken back.
	Ask   *heldAsk `json:"ask,omitempty"`
	tries int
}

// sideState is what is kept for one session.
type sideState struct {
	Created int64         `json:"created,omitempty"`
	Claude  string        `json:"claude,omitempty"` // the claude session id: /clear ends the question
	Ask     *heldAsk      `json:"ask,omitempty"`
	Waiting []waitingSend `json:"waiting,omitempty"`
	// answers are those given from the page in the dialog now open, by
	// question; typed is the last one typed, which Esc leaves in the prompt.
	answers map[string]string
	typed   string
	missing time.Time // when the session was first not listed
}

type remoteSide struct {
	mu     sync.Mutex
	path   string
	loaded bool
	seq    int64
	m      map[string]*sideState
}

func remoteSidePath() string {
	dir, err := claudemuxStateDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "remote-side.json")
}

// at is name's state, made when missing. The caller holds mu.
func (d *remoteSide) at(s swSession) *sideState {
	d.loadLocked()
	st := d.m[s.Name]
	if st == nil || st.Created != s.Created {
		st = &sideState{Created: s.Created}
		d.m[s.Name] = st
	}
	return st
}

func (d *remoteSide) loadLocked() {
	if d.loaded {
		return
	}
	d.loaded, d.m = true, map[string]*sideState{}
	if d.path == "" {
		return
	}
	blob, err := os.ReadFile(d.path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err == nil {
		err = json.Unmarshal(blob, &d.m)
	}
	if err != nil {
		warnLogf("remote: reading %s: %v; open questions and waiting messages are lost", d.path, err)
	}
	if d.m == nil {
		d.m = map[string]*sideState{}
	}
	for name, st := range d.m {
		if st == nil {
			delete(d.m, name)
		}
	}
}

func (d *remoteSide) saveLocked() {
	if d.path == "" {
		return
	}
	keep := map[string]*sideState{}
	for name, st := range d.m {
		if st.Ask != nil || len(st.Waiting) > 0 {
			keep[name] = st
		}
	}
	blob, err := json.Marshal(keep)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(d.path), 0o700)
	}
	if err == nil {
		err = writeHookFile(d.path, blob)
	}
	if err != nil {
		warnLogf("remote: saving %s: %v", d.path, err)
	}
}

func (d *remoteSide) idLocked() string {
	d.seq++
	return strconv.FormatInt(time.Now().UnixMilli(), 36) + "-" + strconv.FormatInt(d.seq, 36)
}

// hold keeps ask open for s, in place of any other.
func (d *remoteSide) hold(s swSession, claude string, ask heldAsk) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	ask.ID, ask.At = d.idLocked(), time.Now().UnixMilli()
	for i, q := range ask.Questions {
		ask.Questions[i].Answer = st.answers[sideKey(q.Question)]
	}
	st.Ask, st.Claude, st.answers = &ask, claude, nil
	d.saveLocked()
}

// open is the question held for s, nil for none.
func (d *remoteSide) open(s swSession) *heldAsk {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ask := d.at(s).Ask; ask != nil {
		c := *ask
		return &c
	}
	return nil
}

// close drops the question id held for s; "" is whichever it is.
func (d *remoteSide) close(s swSession, id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if st.Ask == nil || id != "" && st.Ask.ID != id {
		return false
	}
	st.Ask = nil
	d.saveLocked()
	return true
}

func (d *remoteSide) told(s swSession) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if st := d.at(s); st.Ask != nil && !st.Ask.Told {
		st.Ask.Told = true
		d.saveLocked()
	}
}

// wait keeps text until s's dialog is answered. ask, when set, is the held
// question it answers, which is closed.
func (d *remoteSide) wait(s swSession, text string, ask *heldAsk) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	id := d.idLocked()
	st.Waiting = append(st.Waiting, waitingSend{ID: id, Text: text, Ask: ask})
	if ask != nil {
		st.Ask = nil
	}
	d.saveLocked()
	return id
}

// answered records an answer given in s's open dialog, for hold.
func (d *remoteSide) answered(s swSession, question, answer string, typed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if st.answers == nil {
		st.answers = map[string]string{}
	}
	st.answers[sideKey(question)] = answer
	if typed {
		st.typed = answer
	}
}

func (d *remoteSide) typed(s swSession) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.at(s).typed
}

// sideKey is a question as answered and hold compare it: the pane wraps it.
func sideKey(q string) string { return strings.Join(strings.Fields(q), " ") }

// remoteSideView is a session's side state as the page gets it.
type remoteSideView struct {
	Ask     *heldAsk      `json:"ask,omitempty"`
	Waiting []waitingSend `json:"waiting,omitempty"`
}

// sideView is s's held question and waiting messages, nil for neither. It
// lets go of a question that /clear ended, or that has been asked again: in a
// dialog, or in reply, the session's last text.
func (r *webRemote) sideView(s swSession, reply string) *remoteSideView {
	d := &r.side
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if !remoteDialog(s.State) {
		st.answers, st.typed = nil, ""
	}
	if ask := st.Ask; ask != nil {
		claude := remoteClaudeID(s.ClaudePane)
		again := reply != "" && replyHash(reply) != ask.Reply && ask.asks(lastQuestion(reply))
		// The marker of a question closed with Esc stays until the next prompt,
		// so only one written since is a new asking.
		if m, ok := readAskMarker(askMarkerDir(), claude); ok && remoteDialog(s.State) && askMarkerSince(claude, ask.At) {
			again = again || slices.ContainsFunc(m.Questions, func(q askQuestion) bool { return ask.asks(q.Question) })
		}
		if again || claude != "" && st.Claude != "" && claude != st.Claude {
			teardownLogf("remote: the question held for %s is let go (asked again: %v)", s.Name, again)
			st.Ask = nil
			d.saveLocked()
		}
	}
	return st.view()
}

// view is what is kept for s, as it stands.
func (d *remoteSide) view(s swSession) *remoteSideView {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.at(s).view()
}

func (st *sideState) view() *remoteSideView {
	if st.Ask == nil && len(st.Waiting) == 0 {
		return nil
	}
	v := &remoteSideView{Waiting: slices.Clone(st.Waiting)}
	if st.Ask != nil {
		c := *st.Ask
		v.Ask = &c
	}
	return v
}

// askMarkerSince reports that the session's ask marker was written after at.
func askMarkerSince(claude string, at int64) bool {
	fi, err := os.Stat(filepath.Join(askMarkerDir(), claude+".json"))
	return err == nil && fi.ModTime().UnixMilli() > at
}

func (a *heldAsk) asks(q string) bool {
	return q != "" && slices.ContainsFunc(a.Questions, func(h heldQuestion) bool { return sideKey(h.Question) == sideKey(q) })
}

// remoteClaudeID is the claude session id the pane's hook recorded, "" when
// there is none.
func remoteClaudeID(pane string) string {
	if pane == "" {
		return ""
	}
	id, _ := readPaneSession(paneMapDir(), pane)
	return id
}

func replyHash(s string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(s))
	return h.Sum32()
}

// dialogAskOf is the ask in the dialog on s's pane, every question of it when
// the hook recorded them, else the one showing.
func dialogAskOf(s swSession, dlg paneDialog) heldAsk {
	ask := heldAsk{Dialog: true}
	if m, ok := readAskMarker(askMarkerDir(), remoteClaudeID(s.ClaudePane)); ok &&
		slices.ContainsFunc(m.Questions, func(q askQuestion) bool { return sideKey(q.Question) == sideKey(dlg.Prompt) }) {
		for _, q := range m.Questions {
			h := heldQuestion{Question: q.Question, Header: q.Header, Multi: q.MultiSelect}
			for _, o := range q.Options {
				h.Options = append(h.Options, heldOption{Label: o.Label, Desc: o.Description})
			}
			ask.Questions = append(ask.Questions, h)
		}
		return ask
	}
	h := heldQuestion{Question: strings.TrimSpace(dlg.Prompt)}
	for _, row := range dlg.Rows {
		if row.FreeText {
			continue
		}
		label := dialogBoxRe.ReplaceAllString(row.Label, "")
		h.Multi = h.Multi || label != row.Label
		h.Options = append(h.Options, heldOption{Label: label, Desc: row.Desc})
	}
	ask.Questions = []heldQuestion{h}
	return ask
}

// replyAskOf is the ask at the end of s's last reply, with the replies drafted
// for it; ok is false when it asks nothing.
func (r *webRemote) replyAskOf(s swSession, reply string) (heldAsk, bool) {
	q := lastQuestion(reply)
	if q == "" {
		return heldAsk{}, false
	}
	h := heldQuestion{Question: q}
	sug := s
	if remoteResting(s.State) {
		sug = restingAsIdle(s, restingTurn(s, reply))
	}
	for _, it := range r.suggest.get(sug).Items {
		if it.Key != "" || it.Text == "" {
			continue
		}
		o := heldOption{Label: it.Label}
		if it.Text != it.Label {
			o.Desc, o.Text = it.Text, it.Text
		}
		h.Options = append(h.Options, o)
	}
	return heldAsk{Questions: []heldQuestion{h}, Reply: replyHash(reply)}, true
}

var (
	fencedRe   = regexp.MustCompile("(?ms)^[ \t]*```.*?(^[ \t]*```[ \t]*$|\\z)")
	askLeadRe  = regexp.MustCompile(`^(?:[-*+>#]+\s+|\d+[.)]\s+)+`)
	askStopRe  = regexp.MustCompile("[.!?:][*_\"'”’)`]*\\s+")
	askQuestRe = regexp.MustCompile("\\?[*_\"'”’)`]*(?:\\s|$)")
)

// lastQuestion is the last question near the end of a reply (its last two
// paragraphs), without its markdown; "" when it ends asking nothing.
func lastQuestion(reply string) string {
	var lines []string
	paras := 0
	all := strings.Split(strings.TrimSpace(fencedRe.ReplaceAllString(reply, "")), "\n")
	for i := len(all) - 1; i >= 0 && paras < 2; i-- {
		if l := strings.TrimSpace(all[i]); l != "" {
			lines = append(lines, l)
		} else if len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, "")
			paras++
		}
	}
	for _, l := range lines {
		at := askQuestRe.FindAllStringIndex(l, -1)
		if len(at) == 0 {
			continue
		}
		q := l[:at[len(at)-1][0]+1]
		if stops := askStopRe.FindAllStringIndex(q, -1); len(stops) > 0 {
			q = q[stops[len(stops)-1][1]:]
		}
		q = strings.TrimSpace(strings.NewReplacer("**", "", "`", "").Replace(askLeadRe.ReplaceAllString(q, "")))
		if q != "?" {
			return headRunes(q, 240)
		}
	}
	return ""
}

// sideCommand reports text Claude Code reads as a command, which nothing may
// be put before or after.
func sideCommand(text string) bool {
	return strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") || strings.HasPrefix(text, "#")
}

// sideNote is text as sent while ask is open: it says so, once.
func sideNote(text string, ask *heldAsk) string {
	if ask == nil || ask.Told || sideCommand(text) || text == "" {
		return text
	}
	var qs []string
	for _, q := range ask.Questions {
		qs = append(qs, `"`+q.Question+`"`)
	}
	note := "(Your question " + qs[0] + " is still open. I'll answer it separately, so don't assume an answer.)"
	if len(qs) > 1 {
		note = "(Your questions " + strings.Join(qs[:len(qs)-1], ", ") + " and " + qs[len(qs)-1] + " are still open. I'll answer them separately, so don't assume answers.)"
	}
	if strings.Contains(text, "\n") {
		return text + "\n\n" + note
	}
	return text + " " + note
}

// answerText is an answer that names the question it is for.
func answerText(question, answer string, earlier bool) string {
	if question == "" || sideCommand(answer) {
		return answer
	}
	if earlier {
		return `Answering your earlier question "` + question + `": ` + answer
	}
	return `Answering your question "` + question + `": ` + answer
}

// lateAnswer is the answers to ask as one message, in the order asked.
func lateAnswer(ask *heldAsk, answers []string) (string, error) {
	if len(answers) != len(ask.Questions) || slices.Contains(answers, "") {
		return "", errors.New("answer every question first")
	}
	if len(answers) == 1 {
		return answerText(ask.Questions[0].Question, answers[0], true), nil
	}
	out := "Answering your earlier questions:"
	for i, q := range ask.Questions {
		out += "\n- \"" + q.Question + `": ` + answers[i]
	}
	return out, nil
}

// lastReply is the last text in s's transcript, "" when it can't be read.
func (r *webRemote) lastReply(s swSession) string {
	if r.convo == nil || s.ClaudePane == "" {
		return ""
	}
	_, text, err := r.convo.stampErr(s.ClaudePane)
	if err != nil {
		return ""
	}
	return text
}

type remoteLateReq struct {
	Name    string   `json:"name"`
	ID      string   `json:"id"`
	Answers []string `json:"answers"` // one a question, in order
	Replace bool     `json:"replace"`
	Drop    bool     `json:"drop"` // let the question go unanswered
}

// handleLate answers a held question, or lets it go.
func (r *webRemote) handleLate(w http.ResponseWriter, req *http.Request) {
	var body remoteLateReq
	if !decodeRemote(w, req, &body) {
		return
	}
	s, ok := r.lookup(body.Name)
	if !ok {
		remoteError(w, http.StatusNotFound, "gone", "no session named "+strconv.Quote(body.Name))
		return
	}
	if body.Drop {
		r.side.close(s, body.ID)
		remoteJSON(w, remoteOK{OK: true})
		return
	}
	ask := r.side.open(s)
	if ask == nil || ask.ID != body.ID {
		remoteError(w, http.StatusConflict, "moved", "that question is no longer open; nothing was sent")
		return
	}
	for i, a := range body.Answers {
		body.Answers[i] = strings.TrimSpace(a)
	}
	text, err := lateAnswer(ask, body.Answers)
	if err != nil {
		remoteError(w, http.StatusBadRequest, "empty", err.Error())
		return
	}
	r.send(w, req.Context(), remoteSendReq{Name: body.Name, Text: text, Replace: body.Replace, late: ask})
}

type remoteOtherReq struct {
	Name     string `json:"name"`
	Episode  string `json:"episode"`
	Question string `json:"question"`
	Text     string `json:"text"`
}

// handleOther answers an AskUserQuestion dialog in its own "Type something"
// row, so that Claude Code gives it to the session as that question's answer.
func (r *webRemote) handleOther(w http.ResponseWriter, req *http.Request) {
	var body remoteOtherReq
	if !decodeRemote(w, req, &body) {
		return
	}
	text := remoteSendText(body.Text)
	if status, code, msg := remoteTextComplaint(text); status != 0 {
		remoteError(w, status, code, msg)
		return
	}
	if body.Episode == "" {
		remoteError(w, http.StatusBadRequest, "episode", "this answer has no episode; reload the page")
		return
	}
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	if req.Context().Err() != nil {
		teardownLogf("remote: answer to %s dropped, client gone", body.Name)
		return
	}
	s, ok := r.target(w, body.Name, body.Episode, false)
	if !ok {
		return
	}
	screen := func() (string, error) {
		raw, err := r.tmux.capture(s.ClaudePane, true, remoteScreenLines)
		plain := remoteScreenText(raw, remoteScreenLines)
		if err == nil && paneBlank(plain) {
			err = errPaneBlank
		}
		return plain, err
	}
	plain, err := screen()
	if err != nil {
		remoteError(w, http.StatusBadGateway, "tmux", "couldn't read "+s.Name+"'s screen, so nothing was typed: "+err.Error())
		return
	}
	if accountDialogUp(plain) {
		remoteError(w, http.StatusConflict, "blocked", s.Name+" is "+blockedWhy(blockedAccount)+": answer it on its screen. Nothing was typed")
		return
	}
	dlg := parsePaneDialog(plain)
	row := slices.IndexFunc(dlg.Rows, func(x dialogRow) bool {
		return strings.HasPrefix(dialogBoxRe.ReplaceAllString(x.Label, ""), "Type something")
	})
	if dlg.Kind != dialogAsk && dlg.Kind != dialogAskComplex || row < 0 || body.Question == "" || dialogQuestion(plain) != body.Question {
		remoteError(w, http.StatusConflict, "moved", "the question in "+s.Name+" changed, or someone is typing an answer there; nothing was typed")
		return
	}
	n := dlg.Rows[row].N
	multi := strings.HasPrefix(dlg.Rows[row].Label, "[")
	// A digit opens the row to type in. In a multi-select it only ticks it, so
	// there the marker is walked to it.
	press := []string{strconv.Itoa(n)}
	if multi {
		at := selectedRow(plain)
		if at == 0 || at > n {
			remoteError(w, http.StatusConflict, "moved", "couldn't find the marker in "+s.Name+"'s question; nothing was typed")
			return
		}
		press = slices.Repeat([]string{"Down"}, n-at)
	}
	fail := func(what string, err error) {
		teardownLogf("remote: answer to %s stopped, %s: %v", s.Name, what, err)
		remoteError(w, http.StatusBadGateway, "partial", "your answer may not have gone in ("+what+"); check "+s.Name+"'s screen")
	}
	for _, k := range press {
		if err := r.tmux.keys(s.ClaudePane, k); err != nil {
			fail("moving to its row failed", err)
			return
		}
		r.sleep(teardownKeyDelay)
	}
	if plain, err = screen(); err != nil || selectedRow(plain) != n {
		fail("its row to type in did not open", err)
		return
	}
	if err := r.tmux.typeText(s.ClaudePane, text); err != nil {
		fail("typing failed", err)
		return
	}
	r.sleep(teardownKeyDelay)
	if multi {
		if err := r.tmux.keys(s.ClaudePane, "Down"); err != nil {
			fail("it is typed, but not submitted", err)
			return
		}
		r.sleep(teardownKeyDelay)
		// The row after it is Submit (or Next), which has no number.
		if plain, err = screen(); err != nil || !submitRowRe.MatchString(plain) {
			fail("it is typed, but not submitted", err)
			return
		}
	}
	if err := r.tmux.keys(s.ClaudePane, "Enter"); err != nil {
		fail("it is typed, but not submitted", err)
		return
	}
	r.side.answered(s, body.Question, text, true)
	r.suggest.keyPressed(s.Name)
	teardownLogf("remote: answered %s with %d chars of its own", s.Name, len(text))
	remoteJSON(w, remoteOK{OK: true})
}

// submitRowRe is a multi-select's submit row with the marker on it.
var submitRowRe = regexp.MustCompile(`(?m)^\s*❯\s+(?:Submit|Next)\b`)

type remoteWaitingReq struct {
	Name  string `json:"name"`
	ID    string `json:"id"`
	Retry bool   `json:"retry"`
}

// handleWaiting takes back a message waiting for a dialog, or tries one that
// failed again.
func (r *webRemote) handleWaiting(w http.ResponseWriter, req *http.Request) {
	var body remoteWaitingReq
	if !decodeRemote(w, req, &body) {
		return
	}
	// One being typed right now is past taking back.
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	s, ok := r.lookup(body.Name)
	if !ok {
		remoteError(w, http.StatusNotFound, "gone", "no session named "+strconv.Quote(body.Name))
		return
	}
	d := &r.side
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	i := slices.IndexFunc(st.Waiting, func(x waitingSend) bool { return x.ID == body.ID })
	if i < 0 {
		remoteError(w, http.StatusConflict, "moved", "that message is no longer waiting: it has been sent")
		return
	}
	if body.Retry {
		st.Waiting[i].Error, st.Waiting[i].tries = "", 0
	} else {
		if st.Ask == nil {
			st.Ask = st.Waiting[i].Ask
		}
		st.Waiting = slices.Delete(st.Waiting, i, i+1)
	}
	d.saveLocked()
	remoteJSON(w, remoteOK{OK: true})
}

const (
	remoteWaitingPoll  = time.Second
	remoteWaitingTries = 30
	// remoteWaitingGone is how long a session may be missing from the fleet
	// before what is kept for it goes.
	remoteWaitingGone = time.Minute
)

// runWaiting delivers waiting messages until stop is closed.
func (r *webRemote) runWaiting(stop <-chan struct{}) {
	t := time.NewTicker(remoteWaitingPoll)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			r.deliverWaiting(time.Now())
		}
	}
}

// deliverWaiting tries the first waiting message of each session: send finds
// out whether its dialog is gone. It forgets sessions that have ended.
func (r *webRemote) deliverWaiting(now time.Time) {
	fleet := r.fleet.rawSessions()
	if len(fleet) == 0 {
		return // no listing yet
	}
	d := &r.side
	type job struct {
		s swSession
		m waitingSend
	}
	var jobs []job
	d.mu.Lock()
	d.loadLocked()
	for name, st := range d.m {
		i := slices.IndexFunc(fleet, func(s swSession) bool { return s.Name == name && s.Created == st.Created })
		if i < 0 {
			if st.missing.IsZero() {
				st.missing = now
			} else if now.Sub(st.missing) > remoteWaitingGone {
				for _, m := range st.Waiting {
					warnLogf("remote: %s ended with a message of %d chars still waiting", name, len(m.Text))
				}
				delete(d.m, name)
				d.saveLocked()
			}
			continue
		}
		st.missing = time.Time{}
		s := fleet[i]
		if len(st.Waiting) == 0 || st.Waiting[0].Error != "" || s.Sleeping || s.ClaudePane == "" {
			continue
		}
		if _, blocked := publishedBlocked(s.State); !blocked {
			jobs = append(jobs, job{s, st.Waiting[0]})
		}
	}
	d.mu.Unlock()
	for _, j := range jobs {
		res := &sideResult{}
		r.send(res, context.Background(), remoteSendReq{Name: j.s.Name, Text: j.m.Text, waiting: j.m.ID})
		if res.status == 0 || res.status == http.StatusOK {
			continue
		}
		var e remoteErrorBody
		_ = json.Unmarshal(res.body.Bytes(), &e)
		d.mu.Lock()
		st := d.at(j.s)
		if i := slices.IndexFunc(st.Waiting, func(x waitingSend) bool { return x.ID == j.m.ID }); i >= 0 {
			m := &st.Waiting[i]
			if e.Code == "dialog" {
				d.mu.Unlock()
				continue // what it waits for
			}
			m.tries++
			// The screen may still be on its way from the dialog to the prompt.
			if e.Code != "unrecognized" && e.Code != "tmux" || m.tries >= remoteWaitingTries {
				m.Error = e.Message
				d.saveLocked()
			}
		}
		d.mu.Unlock()
	}
}

// isWaiting is whether message id still waits: it may have been taken back.
func (d *remoteSide) isWaiting(s swSession, id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.ContainsFunc(d.at(s).Waiting, func(x waitingSend) bool { return x.ID == id })
}

// waitingDone takes message id out once it has been sent.
func (d *remoteSide) waitingDone(s swSession, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	st.Waiting = slices.DeleteFunc(st.Waiting, func(x waitingSend) bool { return x.ID == id })
	d.saveLocked()
}

// sideResult is the reply to a send no page is waiting on.
type sideResult struct {
	h      http.Header
	status int
	body   bytes.Buffer
}

func (r *sideResult) Header() http.Header {
	if r.h == nil {
		r.h = http.Header{}
	}
	return r.h
}
func (r *sideResult) WriteHeader(s int)           { r.status = s }
func (r *sideResult) Write(b []byte) (int, error) { return r.body.Write(b) }

// remoteSendText is a message as typed: no trailing blanks, one kind of line
// end.
func remoteSendText(text string) string {
	return strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n \t")
}

// remoteTextComplaint is why text may not be typed; status 0 for none.
func remoteTextComplaint(text string) (status int, code, msg string) {
	switch {
	case strings.TrimSpace(text) == "":
		return http.StatusBadRequest, "empty", "nothing to send"
	case len([]rune(text)) > remoteTextMaxRunes:
		return http.StatusBadRequest, "long", fmt.Sprintf("message is over %d characters", remoteTextMaxRunes)
	case hasControlRunes(text):
		// A raw \x03 or \x1b would reach the pane through send-keys -l, and
		// "\x1b[201~" would end a bracketed paste early and run the rest as
		// keystrokes.
		return http.StatusBadRequest, "control", "the message contains control characters"
	}
	return 0, "", ""
}
