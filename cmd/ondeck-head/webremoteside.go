package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Messages beside a question. The remote's message box never answers what a
// session is asking: a message sent from it leaves the question open, to be
// answered later from the answers. Claude Code takes no message while a dialog
// is up, so an AskUserQuestion dialog is closed (Esc) and its question kept
// here as a heldAsk; the message says so to the session, and the answer names
// its question. A permission or plan dialog is an approval that Esc would
// refuse and no message can give, so there the message waits here instead
// (waitingSend) until the dialog has been answered. Not for the voice conductor
// (conductorNotLater).

// conductorNotLater refuses to type a message that waited for the voice
// conductor. Anything the user says after a proposal can count as a yes to it
// (voiceyes.go), so words written before one must not arrive after it. Nothing
// new waits for the conductor: this is for what was kept before it was known to
// be one, or by an older lobby.
const conductorNotLater = "the voice conductor may have a newer reply than this was written for; take it back, read the reply and send it again"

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
	// Answer is one already given from the page: closing the dialog threw it
	// away, or the late answer it was in was taken back.
	Answer string `json:"answer,omitempty"`
}

type heldAsk struct {
	ID        string         `json:"id"`
	Dialog    bool           `json:"dialog"` // asked in a dialog, not in a reply
	Questions []heldQuestion `json:"questions"`
	// Told is set once a message has told the session it is still open.
	Told bool `json:"told,omitempty"`
	// Reply is the Key of the session's last reply when it was held: the same
	// question in a later one has been asked again (viewLocked).
	// sideState.done is keyed on it.
	Reply uint32 `json:"reply,omitempty"`
	At    int64  `json:"at"` // when it was held, unix ms
}

type waitingSend struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Error string `json:"error,omitempty"` // set: it stopped trying
	// Ask is the held question this message answers, if any: held again
	// should the message be taken back.
	Ask *heldAsk `json:"ask,omitempty"`
	// Cleared is set once /clear has ended that question: it is not held again.
	Cleared bool `json:"cleared,omitempty"`
	// anyway is set once the user has tried it again knowing that: it is sent.
	anyway bool
	tries  int
}

// sideState is what is kept for one session.
type sideState struct {
	// Created is the tmux session it belongs to. What at returns may not be
	// known yet to be its caller's: compare Created before showing, sending or
	// changing what is kept, unless it is picked by its unique id or the
	// caller has just compared. The open dialog's answers go by its episode.
	Created int64         `json:"created,omitempty"`
	Claude  string        `json:"claude,omitempty"` // the claude session id last seen in its pane (claudeLocked)
	Asks    []heldAsk     `json:"asks,omitempty"`   // oldest first
	Waiting []waitingSend `json:"waiting,omitempty"`
	// done is the replies (heldAsk.Reply) whose questions were answered or let
	// go, until there is a newer one: they are not held again. It does not
	// survive a restart of the lobby.
	done map[uint32]bool
	// answers are those given from the page in the dialog of episode, by
	// question; typed is the last one typed, which Esc leaves in the prompt.
	// Read them after inDialog.
	episode string
	answers map[string]string
	typed   string
	// seen is set once the ticker has found the session listed. One read from
	// the file may be of a session not restored yet after a reboot.
	seen    bool
	missing time.Time // when a seen session was first not listed
}

type remoteSide struct {
	mu     sync.Mutex
	path   string
	loaded bool
	seq    int64
	m      map[string]*sideState
	dirty  bool // the last save failed: deliverWaiting tries again
	// taken is the last messages taken back, so that asking twice is no error.
	taken []takenBack
}

type takenBack struct{ id, back string } // back is remoteOK.Back

// remoteTakenMax is how many ids taken keeps.
const remoteTakenMax = 32

func remoteSidePath() string {
	dir, err := claudemuxStateDir()
	if err != nil {
		warnLogf("remote: no state directory: %v; open questions and waiting messages won't outlive the lobby", err)
		return ""
	}
	return filepath.Join(dir, "remote-side.json")
}

// at is s's state, made when missing. A session that slept comes back under
// its name as a new tmux session with the same claude, and keeps its state;
// until its hooks have said which claude it is, so does any state that has a
// claude id recorded. Without one it counts as another session's.
// What is another session's stays, as s may be out of date: s then gets an
// empty state that is not stored, so keep nothing new in it (own).
// The caller holds mu.
func (d *remoteSide) at(s swSession) *sideState {
	d.loadLocked()
	st := d.m[s.Name]
	if st == nil {
		st = &sideState{Created: s.Created}
		d.m[s.Name] = st
	} else if !st.of(s) {
		return &sideState{Created: s.Created}
	}
	if st.Claude != "" && st.Created != s.Created && remoteClaudeID(s) == st.Claude {
		st.Created = s.Created
	}
	return st
}

// own is at for keeping something new: its state is stored, in place of one
// that is another session's or only may be s's.
func (d *remoteSide) own(s swSession) *sideState {
	st := d.at(s)
	if st != d.m[s.Name] || st.Created != s.Created {
		d.discardLocked(s.Name, "a new session has its name")
		st = &sideState{Created: s.Created}
		d.m[s.Name] = st
	}
	return st
}

// discardLocked forgets what is kept under name, and logs the open questions
// and each message lost with it.
func (d *remoteSide) discardLocked(name, why string) {
	st := d.m[name]
	if st == nil {
		return
	}
	open := 0
	for _, a := range st.Asks {
		open += len(a.Questions)
	}
	if open > 0 {
		warnLogf("remote: %d open questions held for %s are dropped: %s", open, name, why)
	}
	for _, m := range st.Waiting {
		warnLogf("remote: a message of %d chars waiting for %s is dropped: %s", len(m.Text), name, why)
	}
	delete(d.m, name)
	if st.view() != nil {
		d.saveLocked()
	}
}

// claudeLocked records that s's pane names claude now. Another one than before
// ends the held questions only when its record says /clear started it; it
// returns how many. Any other may be a `claude -p` run by the session's own
// Bash, which inherits TMUX_PANE and is recorded there until the next prompt,
// or claude restarted. An empty id is one not known, and changes nothing.
func (d *remoteSide) claudeLocked(st *sideState, s swSession, claude string) (cleared int) {
	if st.Created != s.Created || claude == "" || claude == st.Claude {
		return 0
	}
	kept := st.view() != nil
	rec, _ := readPaneRecord(paneMapDir(), s.ClaudePane)
	if st.Claude != "" && rec.SessionID == claude && rec.Source == "clear" {
		cleared = d.dropLocked(st, func(heldAsk, string) bool { return true })
		for i := range st.Waiting {
			st.Waiting[i].Cleared = st.Waiting[i].Ask != nil
		}
	}
	st.Claude = claude
	if kept {
		d.saveLocked()
	}
	return cleared
}

// inDialog forgets the answers of any dialog but the one s has open now. All
// the questions of one dialog share its episode.
func (st *sideState) inDialog(s swSession) {
	if ep := webRemoteEpisode(s); st.episode != ep {
		st.episode, st.answers, st.typed = ep, nil, ""
	}
}

// of reports that st is, or may be, s's: it is once Created agrees (at).
func (st *sideState) of(s swSession) bool {
	if st.Created == s.Created || s.Sleeping {
		return true
	}
	claude := remoteClaudeID(s)
	return st.Claude != "" && (claude == "" || claude == st.Claude)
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
		// Out of the way of the next save: it may be good, or mendable.
		bad := d.path + ".bad"
		if mvErr := os.Rename(d.path, bad); mvErr != nil {
			warnLogf("remote: reading %s: %v; open questions and waiting messages are lost, and it could not be kept as %s: %v", d.path, err, bad, mvErr)
		} else {
			warnLogf("remote: reading %s: %v; open questions and waiting messages are lost; the file is kept as %s", d.path, err, bad)
		}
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
		if len(st.Asks) > 0 || len(st.Waiting) > 0 {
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
	if err != nil && !d.dirty { // once, not at every retry
		warnLogf("remote: saving %s: %v; trying again until it works", d.path, err)
	}
	d.dirty = err != nil
}

func (d *remoteSide) idLocked() string {
	d.seq++
	return strconv.FormatInt(time.Now().UnixMilli(), 36) + "-" + strconv.FormatInt(d.seq, 36)
}

// hold keeps ask open for s, beside any others, and in place of an earlier
// asking of the same.
func (d *remoteSide) hold(s swSession, claude string, ask heldAsk) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.own(s)
	d.claudeLocked(st, s, claude)
	st.inDialog(s)
	ask.ID, ask.At = d.idLocked(), time.Now().UnixMilli()
	for i, q := range ask.Questions {
		ask.Questions[i].Answer = st.answers[sideKey(q.Question)]
	}
	d.dropLocked(st, func(_ heldAsk, q string) bool { return ask.asks(q) })
	st.Asks, st.answers = append(st.Asks, ask), nil
	d.saveLocked()
}

// dropLocked lets go of the held questions gone reports. What is left of a set
// is a new one: the page keeps its choices by id and position.
func (d *remoteSide) dropLocked(st *sideState, gone func(a heldAsk, question string) bool) (dropped int) {
	var keep []heldAsk
	for _, a := range st.Asks {
		left := slices.DeleteFunc(slices.Clone(a.Questions), func(q heldQuestion) bool { return gone(a, q.Question) })
		if n := len(a.Questions) - len(left); n > 0 {
			dropped += n
			a.ID, a.Questions = d.idLocked(), left
		}
		if len(left) > 0 {
			keep = append(keep, a)
		}
	}
	st.Asks = keep
	return dropped
}

// held names the questions held for s, and the messages that wait here to go to
// it. A set of questions gets a new ID as some are answered, so a question goes
// by when it was held and its text.
func (d *remoteSide) held(s swSession) (side voiceSide) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if st.Created != s.Created {
		return voiceSide{}
	}
	d.claudeLocked(st, s, remoteClaudeID(s))
	for _, a := range st.Asks {
		for _, q := range a.Questions {
			side.questions = append(side.questions, fmt.Sprintf("%d %s", a.At, sideKey(q.Question)))
		}
	}
	for _, m := range st.Waiting {
		side.messages = append(side.messages, m.ID)
	}
	return side
}

// open is the questions held for s, oldest first, without those /clear ended.
func (d *remoteSide) open(s swSession) []heldAsk {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if st.Created != s.Created {
		return nil
	}
	if n := d.claudeLocked(st, s, remoteClaudeID(s)); n > 0 {
		teardownLogf("remote: %d questions held for %s are let go (cleared)", n, s.Name)
	}
	return slices.Clone(st.Asks)
}

// find is the question id held for s, nil when it is not (or no longer).
func (d *remoteSide) find(s swSession, id string) *heldAsk {
	for _, a := range d.open(s) {
		if a.ID == id {
			return &a
		}
	}
	return nil
}

// close drops the question id held for s. moved is set when it is not held but
// others are: what is left of a set, or asked again, has a new id.
func (d *remoteSide) close(s swSession, id string) (moved bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	d.claudeLocked(st, s, remoteClaudeID(s)) // what /clear ended is not held
	n := len(st.Asks)
	st.closeLocked(id)
	d.saveLocked()
	return st.Created == s.Created && n > 0 && len(st.Asks) == n
}

// closeQuestion drops only question from what is held for s: the rest of its
// set stays open.
func (d *remoteSide) closeQuestion(s swSession, question string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if st.Created != s.Created {
		return // the same words may be another session's question
	}
	if d.dropLocked(st, func(_ heldAsk, q string) bool { return sideKey(q) == sideKey(question) }) > 0 {
		d.saveLocked()
	}
}

func (st *sideState) closeLocked(id string) {
	st.Asks = slices.DeleteFunc(st.Asks, func(a heldAsk) bool {
		if a.ID == id {
			st.markDone(a.Reply)
		}
		return a.ID == id
	})
}

func (st *sideState) markDone(reply uint32) {
	if st.done == nil {
		st.done = map[uint32]bool{}
	}
	st.done[reply] = true
}

// answeredReply marks what reply asks as answered, held or not.
func (d *remoteSide) answeredReply(s swSession, reply convoReply) {
	if reply.Text == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.at(s).Created == s.Created {
		d.own(s).markDone(reply.Key)
	}
}

// reopenLocked holds a again, in its old place, without what has been held
// anew meanwhile.
func (d *remoteSide) reopenLocked(st *sideState, a heldAsk) {
	delete(st.done, a.Reply)
	left := slices.DeleteFunc(slices.Clone(a.Questions), func(q heldQuestion) bool {
		return slices.ContainsFunc(st.Asks, func(h heldAsk) bool { return h.asks(q.Question) })
	})
	if len(left) == 0 {
		return
	}
	if len(left) < len(a.Questions) {
		a.ID, a.Questions = d.idLocked(), left // a new set, as in dropLocked
	}
	i := slices.IndexFunc(st.Asks, func(h heldAsk) bool { return h.At > a.At })
	if i < 0 {
		i = len(st.Asks)
	}
	st.Asks = slices.Insert(st.Asks, i, a)
}

// told marks every question held for s as one the session knows is open.
func (d *remoteSide) told(s swSession) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	for i := range st.Asks {
		st.Asks[i].Told = true
	}
	d.saveLocked()
}

// question is what reply asks, "" once that has been answered or let go.
func (d *remoteSide) question(s swSession, reply convoReply) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if reply.Text == "" {
		return ""
	}
	st := d.at(s)
	if st.Created != s.Created {
		return lastQuestion(reply.Text) // what is done there may not be its
	}
	if st.done[reply.Key] {
		return ""
	}
	st.done = nil
	return lastQuestion(reply.Text)
}

// wait keeps text until s's dialog is answered, or what waits before it has
// gone in. ask, when set, is the held question it answers, which is closed.
func (d *remoteSide) wait(s swSession, text string, ask *heldAsk) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.own(s)
	id := d.idLocked()
	st.Waiting = append(st.Waiting, waitingSend{ID: id, Text: text, Ask: ask})
	if ask != nil {
		st.closeLocked(ask.ID)
	}
	d.claudeLocked(st, s, remoteClaudeID(s))
	d.saveLocked()
	return id
}

// answered records an answer given in s's open dialog, for hold.
func (d *remoteSide) answered(s swSession, question, answer string, typed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if st.Created == s.Created {
		st = d.own(s)
	}
	st.inDialog(s)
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
	st := d.at(s)
	st.inDialog(s)
	return st.typed
}

// sideKey is a question as answered and hold compare it: the pane wraps it,
// and shows no control characters.
func sideKey(q string) string { return strings.Join(strings.Fields(sideText(q)), " ") }

// sideText is a question or option without the control characters that may not
// be typed (hasControlRunes), as an answer repeats it.
func sideText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case !hasControlRunes(string(r)):
			return r
		case unicode.IsSpace(r):
			return ' '
		}
		return -1
	}, s)
}

// remoteSideView is a session's side state as the page gets it.
type remoteSideView struct {
	Asks    []heldAsk     `json:"asks,omitempty"`
	Waiting []waitingSend `json:"waiting,omitempty"`
}

// sideView is s's held questions and waiting messages, nil for neither. It
// lets go of a question that /clear ended, or that has been asked again: in a
// dialog, or in reply, the session's last text.
func (r *webRemote) sideView(s swSession, reply convoReply) *remoteSideView {
	d := &r.side
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.viewLocked(s, reply)
}

// viewLocked is sideView. The caller holds mu.
func (d *remoteSide) viewLocked(s swSession, reply convoReply) *remoteSideView {
	st := d.at(s)
	if st.Created != s.Created {
		return nil // not known yet to be its
	}
	claude := remoteClaudeID(s)
	cleared := d.claudeLocked(st, s, claude)
	again := 0
	if len(st.Asks) > 0 {
		marker, asking := readAskMarker(askMarkerDir(), claude)
		last := sideKey(lastQuestion(reply.Text))
		again = d.dropLocked(st, func(a heldAsk, q string) bool {
			// The marker of a question closed with Esc stays until the next
			// prompt, so only one written since is a new asking.
			return reply.Key != a.Reply && sideKey(q) == last ||
				asking && remoteDialog(s.State) && askMarkerSince(claude, a.At) &&
					slices.ContainsFunc(marker.Questions, func(m askQuestion) bool { return sideKey(m.Question) == sideKey(q) })
		})
		if again > 0 {
			d.saveLocked()
		}
	}
	if n := cleared + again; n > 0 {
		teardownLogf("remote: %d questions held for %s are let go (cleared: %v, else asked again)", n, s.Name, cleared > 0)
	}
	return st.view()
}

// view is what is kept for s, as it stands.
func (d *remoteSide) view(s swSession) *remoteSideView {
	d.mu.Lock()
	defer d.mu.Unlock()
	if st := d.at(s); st.Created == s.Created {
		return st.view()
	}
	return nil // not known yet to be its
}

func (st *sideState) view() *remoteSideView {
	if len(st.Asks) == 0 && len(st.Waiting) == 0 {
		return nil
	}
	return &remoteSideView{Asks: slices.Clone(st.Asks), Waiting: slices.Clone(st.Waiting)}
}

// askMarkerSince reports that the session's ask marker was written after at.
func askMarkerSince(claude string, at int64) bool {
	fi, err := os.Stat(filepath.Join(askMarkerDir(), claude+".json"))
	return err == nil && fi.ModTime().UnixMilli() > at
}

func (a *heldAsk) asks(q string) bool {
	return q != "" && slices.ContainsFunc(a.Questions, func(h heldQuestion) bool { return sideKey(h.Question) == sideKey(q) })
}

// remoteClaudeID is the claude session id the hook recorded for s's pane, ""
// when it is not known. Pane numbers restart with the tmux server, so a record
// older than s is of another session (liveSessionIDs).
func remoteClaudeID(s swSession) string {
	if s.ClaudePane == "" {
		return ""
	}
	dir := paneMapDir()
	info, err := os.Stat(filepath.Join(dir, strings.TrimPrefix(s.ClaudePane, "%")+".json"))
	if err != nil || info.ModTime().Unix() < s.Created {
		return ""
	}
	id, _ := readPaneSession(dir, s.ClaudePane)
	return id
}

// dialogAskOf is the ask in the dialog on s's pane, every question of it when
// the hook recorded them, else the one showing; ok is false when neither says
// what is asked (the review of the answers, which has no question of its own),
// or a question is blank.
func dialogAskOf(s swSession, dlg paneDialog) (_ heldAsk, ok bool) {
	ask := heldAsk{Dialog: true}
	if m, ok := readAskMarker(askMarkerDir(), remoteClaudeID(s)); ok &&
		(len(dlg.Rows) == 0 && len(m.Questions) > 0 ||
			slices.ContainsFunc(m.Questions, func(q askQuestion) bool { return sideKey(q.Question) == sideKey(dlg.Prompt) })) {
		for _, q := range m.Questions {
			h := heldQuestion{Question: sideText(q.Question), Header: sideText(q.Header), Multi: q.MultiSelect}
			if sideKey(h.Question) == "" {
				return heldAsk{}, false
			}
			for _, o := range q.Options {
				h.Options = append(h.Options, heldOption{Label: sideText(o.Label), Desc: sideText(o.Description)})
			}
			ask.Questions = append(ask.Questions, h)
		}
		return ask, true
	}
	h := heldQuestion{Question: strings.TrimSpace(sideText(dlg.Prompt))}
	if len(dlg.Rows) == 0 || h.Question == "" {
		return heldAsk{}, false
	}
	for _, row := range dlg.Rows {
		if row.FreeText {
			continue
		}
		label := dialogBoxRe.ReplaceAllString(row.Label, "")
		h.Multi = h.Multi || label != row.Label
		h.Options = append(h.Options, heldOption{Label: sideText(label), Desc: sideText(row.Desc)})
	}
	ask.Questions = []heldQuestion{h}
	teardownLogf("remote: the question open in %s is read from its screen alone: no hook record matches it", s.Name)
	return ask, true
}

// replyAskOf is the ask at the end of s's last reply, with the replies drafted
// for it; ok is false when it asks nothing.
func (r *webRemote) replyAskOf(s swSession, reply convoReply) (heldAsk, bool) {
	q := r.side.question(s, reply)
	if q == "" {
		return heldAsk{}, false
	}
	h := heldQuestion{Question: q}
	sug := s
	if remoteResting(s.State) {
		sug = restingAsIdle(s, restingTurn(s, reply.Text))
	}
	for _, it := range r.suggest.get(sug).Items {
		if it.Key != "" || it.Text == "" {
			continue
		}
		o := heldOption{Label: sideText(it.Label)}
		if it.Text != it.Label {
			o.Desc, o.Text = sideText(it.Text), sideText(it.Text)
		}
		h.Options = append(h.Options, o)
	}
	return heldAsk{Questions: []heldQuestion{h}, Reply: reply.Key}, true
}

// unheldAsk is what s's last reply asks while s sits at its prompt, nil when
// that is nothing or is among held already.
func (r *webRemote) unheldAsk(s swSession, held []heldAsk) *heldAsk {
	if remoteDialog(s.State) || !isWaiting(s.State) && !remoteResting(s.State) {
		return nil
	}
	reply := r.lastReply(s)
	if slices.ContainsFunc(held, func(a heldAsk) bool { return a.Reply == reply.Key }) {
		return nil
	}
	if a, ok := r.replyAskOf(s, reply); ok {
		return &a
	}
	return nil
}

var (
	fencedRe   = regexp.MustCompile("(?ms)^[ \t]*```.*?(^[ \t]*```[ \t]*$|\\z)")
	askLeadRe  = regexp.MustCompile(`^(?:[-*+>#]+\s+|\d+[.)]\s+)+`)
	askStopRe  = regexp.MustCompile("[.!?:][*_\"'”’)`]*\\s+")
	askQuestRe = regexp.MustCompile("\\?[*_\"'”’)`]*(?:\\s|$)")
)

// lastQuestion is the last question near the end of a reply (its last two
// paragraphs), without its markdown or control characters and cut to 240
// runes; "" when it ends asking nothing.
func lastQuestion(reply string) string {
	var lines []string
	paras := 0
	all := strings.Split(strings.TrimSpace(fencedRe.ReplaceAllString(sideText(reply), "")), "\n")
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

// sideNote is text as sent while asks are open: it says so once for each.
func sideNote(text string, asks []heldAsk) string {
	var qs []string
	for _, a := range asks {
		for _, q := range a.Questions {
			if !a.Told {
				qs = append(qs, `"`+q.Question+`"`)
			}
		}
	}
	if len(qs) == 0 || sideCommand(text) || text == "" {
		return text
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
func answerText(question, answer string) string {
	if question == "" || sideCommand(answer) {
		return answer
	}
	return `Answering your question "` + question + `": ` + answer
}

// lateAnswer is the answers to ask as one message, in the order asked.
func lateAnswer(ask *heldAsk, answers []string) (string, error) {
	if len(answers) != len(ask.Questions) || slices.Contains(answers, "") {
		return "", errors.New("answer every question first")
	}
	if len(answers) == 1 {
		// Never bare: a choice called /clear is no command.
		return `Answering your earlier question "` + ask.Questions[0].Question + `": ` + answers[0], nil
	}
	out := "Answering your earlier questions:"
	for i, q := range ask.Questions {
		out += "\n- \"" + q.Question + `": ` + answers[i]
	}
	return out, nil
}

// lastReply is the last text in s's transcript, none when it can't be read.
func (r *webRemote) lastReply(s swSession) convoReply {
	if r.convo == nil || s.ClaudePane == "" {
		return convoReply{}
	}
	_, reply, err := r.convo.replyErr(s.ClaudePane)
	if err != nil {
		if !errors.Is(err, errNoConvo) {
			warnLogf("remote: reading the last reply of %s: %v", s.Name, err)
		}
		return convoReply{}
	}
	return reply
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
		if r.side.close(s, body.ID) {
			remoteError(w, http.StatusConflict, "moved", "that question has changed since you looked, or is no longer open; nothing was let go")
			return
		}
		remoteJSON(w, remoteOK{OK: true})
		return
	}
	ask := r.side.find(s, body.ID)
	if ask == nil {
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
	// Kept with the question should this wait and be taken back. On a clone:
	// find's copy shares its questions with what is held.
	ask.Questions = slices.Clone(ask.Questions)
	for i, a := range body.Answers {
		ask.Questions[i].Answer = a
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
	stopped := func(what string, err error, msg string) {
		if err == nil { // the screen was read
			err = errors.New("the screen is not as expected")
		}
		teardownLogf("remote: answer to %s stopped, %s: %v", s.Name, what, err)
		remoteError(w, http.StatusBadGateway, "partial", msg)
	}
	fail := func(what string, err error) {
		stopped(what, err, "your answer may not have gone in ("+what+"); check "+s.Name+"'s screen")
	}
	for _, k := range press {
		if err := r.tmux.keys(s.ClaudePane, k); err != nil {
			fail("moving to its row failed", err)
			return
		}
		r.sleep(teardownKeyDelay)
	}
	if plain, err = screen(); err != nil || selectedRow(plain) != n {
		what := "its row to type in did not open"
		stopped(what, err, "your answer did not go in: "+what+". Check "+s.Name+"'s screen; nothing was typed")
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
	if req.Context().Err() != nil {
		teardownLogf("remote: change to a message waiting for %s dropped, client gone", body.Name)
		return
	}
	s, ok := r.lookup(body.Name)
	reply := convoReply{}
	if ok {
		reply = r.lastReply(s)
	}
	d := &r.side
	d.mu.Lock()
	defer d.mu.Unlock()
	if i := slices.IndexFunc(d.taken, func(x takenBack) bool { return x.id == body.ID }); i >= 0 && !body.Retry {
		remoteJSON(w, remoteOK{OK: true, Back: d.taken[i].back}) // the page did not hear it the first time
		return
	}
	if !ok {
		remoteError(w, http.StatusNotFound, "gone", "no session named "+strconv.Quote(body.Name))
		return
	}
	st := d.at(s)
	i := slices.IndexFunc(st.Waiting, func(x waitingSend) bool { return x.ID == body.ID })
	if i < 0 || st.Created != s.Created {
		remoteError(w, http.StatusConflict, "moved", "that message is no longer waiting: it was sent, or its session ended")
		return
	}
	back := ""
	if body.Retry && s.VoiceConductor {
		remoteError(w, http.StatusConflict, "moved", conductorNotLater)
		return
	}
	if body.Retry {
		m := &st.Waiting[i]
		m.Error, m.tries, m.anyway = "", 0, m.Cleared
	} else {
		d.claudeLocked(st, s, remoteClaudeID(s)) // /clear may be news
		m := st.Waiting[i]
		st.Waiting = slices.Delete(st.Waiting, i, i+1)
		if m.Ask != nil && !m.Cleared {
			d.reopenLocked(st, *m.Ask)
			d.viewLocked(s, reply) // lets go of it again when it is asked anew
		}
		back = st.lostAnswer(m)
		d.taken = append(d.taken, takenBack{body.ID, back})
		d.taken = d.taken[max(0, len(d.taken)-remoteTakenMax):]
	}
	d.saveLocked()
	remoteJSON(w, remoteOK{OK: true, Back: back})
}

// lostAnswer is what m, just taken back, answers to questions that are not
// held with that answer again, "" when there are none: ended by /clear, or
// asked again since.
func (st *sideState) lostAnswer(m waitingSend) string {
	if m.Ask == nil {
		return ""
	}
	lost, answers := heldAsk{}, []string{}
	for _, q := range m.Ask.Questions {
		if !slices.ContainsFunc(st.Asks, func(a heldAsk) bool {
			return slices.ContainsFunc(a.Questions, func(h heldQuestion) bool {
				return sideKey(h.Question) == sideKey(q.Question) && h.Answer == q.Answer
			})
		}) {
			lost.Questions, answers = append(lost.Questions, q), append(answers, q.Answer)
		}
	}
	if len(answers) == 0 {
		return ""
	}
	text, err := lateAnswer(&lost, answers)
	if err != nil {
		return m.Text // the whole of it, rather than none
	}
	return text
}

const (
	remoteWaitingPoll  = time.Second
	remoteWaitingTries = 30
	// remoteWaitingGone is how long a session this lobby has seen may be
	// missing from the fleet before what is kept for it goes.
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
// out whether its dialog is gone. It notices a /clear, forgets sessions that
// have ended, but not one it has yet to see (a reboot, not restored yet) nor
// one that only lost its head pane, and retries a save that failed.
func (r *webRemote) deliverWaiting(now time.Time) {
	d := &r.side
	d.mu.Lock()
	if d.dirty {
		d.saveLocked()
	}
	d.mu.Unlock()
	fleet := r.fleet.rawSessions()
	if len(fleet) == 0 {
		return // no listing yet
	}
	headless := r.fleet.headless()
	type job struct {
		s swSession
		m waitingSend
	}
	var jobs []job
	d.mu.Lock()
	d.loadLocked()
	for name, st := range d.m {
		i := slices.IndexFunc(fleet, func(s swSession) bool { return s.Name == name && st.of(s) })
		if i < 0 {
			switch {
			case slices.Contains(headless, name):
				st.missing = time.Time{} // still there, without its head pane
			case !st.seen:
			case st.missing.IsZero():
				st.missing = now
			case now.Sub(st.missing) > remoteWaitingGone:
				d.discardLocked(name, "its session ended")
			}
			continue
		}
		st.missing = time.Time{}
		s := fleet[i]
		if d.at(s); st.Created != s.Created {
			continue // a new session of the name, or the one that slept: not known yet
		}
		st.seen = true
		// Every tick: a nested claude may soon overwrite the record of a /clear.
		if st.view() != nil {
			if n := d.claudeLocked(st, s, remoteClaudeID(s)); n > 0 {
				teardownLogf("remote: %d questions held for %s are let go (cleared)", n, name)
			}
		}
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
		// Not at: j.s may be old by now, and at could take a new session's
		// state for its own.
		st := d.m[j.s.Name]
		if st == nil || st.Created != j.s.Created {
			d.mu.Unlock()
			continue
		}
		if i := slices.IndexFunc(st.Waiting, func(x waitingSend) bool { return x.ID == j.m.ID }); i >= 0 {
			m := &st.Waiting[i]
			if e.Code == "dialog" || e.Code == "blocked" {
				m.tries = 0
				d.mu.Unlock()
				continue // what it waits for, published yet or not
			}
			m.tries++
			// The screen may still be on its way from the dialog to the prompt.
			if e.Code != "unrecognized" && e.Code != "tmux" || m.tries >= remoteWaitingTries {
				m.Error = e.Message
				// No error of send quotes the message, so neither does the log.
				warnLogf("remote: the message waiting for %s is not sent (%s, %d chars): %s", j.s.Name, e.Code, len(m.Text), e.Message)
				d.saveLocked()
			}
		}
		d.mu.Unlock()
	}
}

// isWaiting is whether message id still waits (it may have been taken back),
// and whether it is an answer to a held question.
func (d *remoteSide) isWaiting(s swSession, id string) (ok, answers bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	if st.Created != s.Created {
		return false, false
	}
	for _, x := range st.Waiting {
		if x.ID == id {
			return true, x.Ask != nil
		}
	}
	return false, false
}

// ended is whether /clear has ended the question waiting message id answers,
// and the user has not tried it again since: it is not to be sent.
func (d *remoteSide) ended(s swSession, id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	d.claudeLocked(st, s, remoteClaudeID(s)) // /clear may be news
	return slices.ContainsFunc(st.Waiting, func(m waitingSend) bool { return m.ID == id && m.Cleared && !m.anyway })
}

// queued is whether a message waits for s that is still to go in, so that a
// new one must not overtake it. One that has stopped trying holds up those
// behind it (deliverWaiting), and a new one joins them; with none behind it, it
// holds up nothing.
func (d *remoteSide) queued(s swSession) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.at(s)
	return st.Created == s.Created &&
		slices.ContainsFunc(st.Waiting, func(m waitingSend) bool { return m.Error == "" })
}

// unsent is whether a message waiting for s has stopped trying.
func (d *remoteSide) unsent(s swSession) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loadLocked()
	st := d.m[s.Name]
	return st != nil && st.Created == s.Created &&
		slices.ContainsFunc(st.Waiting, func(m waitingSend) bool { return m.Error != "" })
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
