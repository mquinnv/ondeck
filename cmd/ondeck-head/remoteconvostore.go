package main

import (
	"bytes"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The conversation view's data: each transcript the web remote shows is
// tailed into records (remoteconvo.go), and served a page at a time.

const (
	// convoHeld is how many of a transcript's newest records are served (up
	// to twice that many are held in memory).
	convoHeld = 800
	// convoNewestItems is the least the newest page holds, when there is that
	// much; convoOlderItems is when a page above it stops reading further up.
	convoNewestItems = 60
	convoOlderItems  = 40
	// An older page reads convoWindowMin back from where the last one started,
	// doubling to convoWindowMax, which is also all that one request reads.
	// convoWindowMax must exceed transcriptLineCap, so that a line that counts
	// always fits.
	convoWindowMin = 1 << 20
	convoWindowMax = 8 << 20

	remoteTailIdle = 10 * time.Minute
	remoteTailMax  = 16
)

// convoStamp says whether the page is up to date.
type convoStamp struct {
	ID  string `json:"id"`  // changes when the conversation is a different one
	Rev int64  `json:"rev"` // offset of the newest record
}

type convoPage struct {
	convoStamp
	Reset  bool        `json:"reset,omitempty"` // replaces everything the page holds
	Start  int64       `json:"start"`           // pass as before= for the page above
	More   bool        `json:"more"`            // there may be something above Start
	Items  []convoItem `json:"items"`
	Open   []string    `json:"open,omitempty"`
	Queued []string    `json:"queued,omitempty"`
}

// errNoConvo is the answer for a pane with no conversation to show: no
// transcript, or nothing in it yet. Any other error is a transcript that
// exists and could not be read.
var errNoConvo = errors.New("no conversation")

// convoFile is the part of *os.File the store reads with; tests count through it.
type convoFile interface {
	io.ReaderAt
	io.Closer
	Stat() (os.FileInfo, error)
}

// convoStore keeps the newest records of each transcript the web remote shows,
// so a page polling a busy session costs a read of what was appended, not of
// the whole file (which runs to hundreds of megabytes), and a poll of an
// unchanged one costs a pane-map lookup and one os.Stat of the transcript.
//
//   - A transcript that shrank, or a different file now at the path, is read
//     again from the start.
//   - The records of one nobody has asked about for remoteTailIdle are let go,
//     as are those of one that is gone, and at most remoteTailMax are held: the
//     least recently used goes first.
type convoStore struct {
	path  func(pane string) (string, bool)
	open  func(path string) (convoFile, error)
	now   func() time.Time
	seeds atomic.Int64 // full reads, for tests
	// between runs once an entry is marked held and before it is locked, which
	// is where another request may evict it. Tests set it.
	between func()

	mu sync.Mutex
	// m keeps an entry for good once a transcript was shown: eviction only
	// empties it. That keeps the shrink count, and so the conversation's id,
	// and leaves one lock per transcript. An empty entry is a few words.
	m map[string]*convoTail
}

type convoTail struct {
	used time.Time // under convoStore.mu
	held bool      // under convoStore.mu: recs may be loaded

	mu       sync.Mutex // serializes reads; taken under convoStore.mu only by TryLock
	loaded   bool
	recs     []convoRec // up to 2*convoHeld; see newest
	offset   int64      // past the last line read
	skipping bool       // the line at offset is oversized, its start already read
	// fi and size are the file as last seen, kept when recs are let go so that
	// a shrink in between still counts.
	fi      os.FileInfo
	size    int64
	shrinks int
}

// newConvoStore serves the transcripts path finds for a pane.
func newConvoStore(path func(pane string) (string, bool)) *convoStore {
	return &convoStore{
		path: path,
		open: func(path string) (convoFile, error) {
			f, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			return f, nil
		},
		now: time.Now,
		m:   map[string]*convoTail{},
	}
}

// stamp is the pane's conversation as it stands, and its newest assistant
// text. Not ok when there is no transcript, or nothing in it yet, or when it
// could not be read (logged only when ONDECK_TEARDOWN_LOG is set, and never
// for not-exist).
func (c *convoStore) stamp(pane string) (st convoStamp, lastText string, ok bool) {
	st, lastText, err := c.stampErr(pane)
	return st, lastText, err == nil
}

// stampErr is stamp with why it is not ok: errNoConvo for want of a
// conversation, else the error that kept the transcript from being read.
func (c *convoStore) stampErr(pane string) (convoStamp, string, error) {
	st, reply, err := c.replyErr(pane)
	return st, reply.Text, err
}

// convoReply is a session's last reply. Key tells it from any other, an
// earlier one in the same words too, and is the same after a lobby restart; it
// is 0 when there is none.
type convoReply struct {
	Text string
	Key  uint32
}

// replyErr is stampErr with the newest assistant text as a convoReply.
func (c *convoStore) replyErr(pane string) (convoStamp, convoReply, error) {
	e, path, err := c.acquire(pane)
	if err != nil {
		return convoStamp{}, convoReply{}, err
	}
	defer e.mu.Unlock()
	reply := convoReply{}
	if text, off := convoLastText(e.newest()); text != "" {
		reply = convoReply{Text: text, Key: replyKey(path, off, text)}
	}
	return e.stamp(path), reply, nil
}

func replyKey(path string, off int64, text string) uint32 {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s\n%d\n%s", filepath.Base(path), off, text)
	return h.Sum32()
}

// convoReadError is a short, path-free class for a transcript read error,
// for the page to show. Never the error text itself, which names files.
func convoReadError(err error) string {
	const base = "can't read the conversation"
	switch {
	case errors.Is(err, fs.ErrPermission):
		return base + ": permission denied"
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		return base + ": too many open files"
	case errors.Is(err, syscall.EIO):
		return base + ": input/output error"
	}
	return base
}

// page is part of the pane's conversation: what came after the record at
// after, what is above before, or the newest of it when both are negative. A
// ranged request (after or before) with an id other than the current one, or
// an after outside the held records (too old, or past Rev), gives the newest
// page marked Reset. errNoConvo means there is no conversation; any other
// error is a transcript that could not be read.
func (c *convoStore) page(pane, id string, after, before int64) (convoPage, error) {
	e, path, err := c.acquire(pane)
	if err != nil {
		return convoPage{}, err
	}
	defer e.mu.Unlock()
	recs := e.newest()
	p := convoPage{convoStamp: e.stamp(path)}
	ranged := after >= 0 || before >= 0
	switch {
	case ranged && id != p.ID, after >= 0 && (after < recs[0].Off || after > p.Rev):
		p.Reset = true
	case before >= 0:
		older, start, err := c.readBefore(path, e, min(before, e.offset))
		if err != nil {
			teardownLogf("remote: reading back in %s: %v", path, err)
			return convoPage{}, err
		}
		p.Items, p.Start, p.More = convoItemsFrom(older, 0), start, start > 0
		return p, nil
	}
	cut := 0
	if after >= 0 && !p.Reset {
		for cut < len(recs) && recs[cut].Off <= after {
			cut++
		}
	} else {
		cut = convoNewestCut(recs)
	}
	p.Start = p.Rev
	if cut < len(recs) {
		p.Start = recs[cut].Off
	}
	p.More = p.Start > 0
	p.Items = convoItemsFrom(recs, cut)
	p.Open, p.Queued = convoOpen(recs), convoQueued(recs)
	return p, nil
}

// acquire brings the pane's transcript up to date and returns it locked, with
// at least one record; the caller unlocks it. The error is errNoConvo when
// there is nothing to show, else why the transcript could not be read.
func (c *convoStore) acquire(pane string) (*convoTail, string, error) {
	path, ok := c.path(pane)
	if !ok {
		return nil, "", errNoConvo
	}
	now := c.now()
	c.mu.Lock()
	e := c.m[path]
	if e == nil {
		e = &convoTail{}
		c.m[path] = e
	}
	e.used, e.held = now, true
	c.evictLocked(now, e)
	c.mu.Unlock()
	if c.between != nil {
		c.between()
	}

	e.mu.Lock()
	err := c.refresh(path, e)
	if err != nil {
		if !os.IsNotExist(err) {
			teardownLogf("remote: reading %s: %v", path, err)
		}
		e.release()
	}
	// Another request may have evicted e before it was locked above; what is
	// loaded now is held again. Taking c.mu under e.mu is the order evictLocked
	// allows, as it only TryLocks e.mu under c.mu.
	c.mu.Lock()
	e.held = err == nil
	if e.held {
		c.evictLocked(now, e)
	}
	c.mu.Unlock()
	switch {
	case err != nil && !os.IsNotExist(err):
		e.mu.Unlock()
		return nil, "", err
	case len(e.recs) == 0:
		e.mu.Unlock()
		return nil, "", errNoConvo
	}
	return e, path, nil
}

// evictLocked lets go of the transcripts nobody asked about lately, then of
// the least recently used while more than remoteTailMax are held. keep stays,
// and so does one being read right now.
func (c *convoStore) evictLocked(now time.Time, keep *convoTail) {
	var held []*convoTail
	for _, e := range c.m {
		if e.held {
			held = append(held, e)
		}
	}
	slices.SortFunc(held, func(a, b *convoTail) int { return a.used.Compare(b.used) })
	n := len(held)
	for _, e := range held {
		if e == keep || (n <= remoteTailMax && now.Sub(e.used) < remoteTailIdle) || !e.mu.TryLock() {
			continue
		}
		e.release()
		e.mu.Unlock()
		e.held = false
		n--
	}
}

func (c *convoStore) holds(path string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.m[path]
	return e != nil && e.held
}

func (c *convoStore) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, e := range c.m {
		if e.held {
			n++
		}
	}
	return n
}

// refresh reads what was appended to the transcript, or all of it, streaming,
// when there is nothing to continue from. Called with e.mu held, and the stat
// is taken under it too: one from before another reader's turn could look like
// a shrink.
func (c *convoStore) refresh(path string, e *convoTail) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if e.loaded && os.SameFile(e.fi, fi) && fi.Size() == e.fi.Size() && fi.ModTime().Equal(e.fi.ModTime()) {
		return nil
	}
	f, err := c.open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err = f.Stat(); err != nil {
		return err
	}
	switch {
	case e.fi == nil || !os.SameFile(e.fi, fi):
		e.release()
	case fi.Size() < e.size:
		e.shrinks++
		e.release()
	}
	e.fi, e.size = fi, fi.Size()
	if !e.loaded {
		c.seeds.Add(1)
	}

	base := e.offset
	ls := newLineScan(io.NewSectionReader(f, base, math.MaxInt64-base), e.skipping)
	for {
		rec, ok, more := nextConvoRec(ls, base)
		if !more {
			break
		}
		if !ok {
			continue
		}
		if len(e.recs) == 2*convoHeld {
			// Compact, so that never more than twice convoHeld are kept.
			n := copy(e.recs, e.recs[convoHeld:])
			clear(e.recs[n:])
			e.recs = e.recs[:n]
		}
		e.recs = append(e.recs, rec)
	}
	if ls.err != nil {
		return ls.err
	}
	consumed, skipping := ls.settle()
	e.offset, e.skipping, e.loaded = base+consumed, skipping, true
	// The file may have grown since the stat, and that much was read.
	e.size = max(e.size, e.offset)
	return nil
}

// nextConvoRec reads one line of a scan that began at base; ok is false when
// the line gives no record, more when there is no further line.
func nextConvoRec(ls *lineScan, base int64) (rec convoRec, ok, more bool) {
	line, more := ls.next()
	if !more {
		return convoRec{}, false, false
	}
	rec, ok = parseConvoLine(line, base+ls.consumed-int64(len(line))-1)
	return rec, ok, true
}

// release lets go of what was read; called with e.mu held.
func (e *convoTail) release() {
	e.loaded, e.recs, e.offset, e.skipping = false, nil, 0, false
}

// newest is the records to show: the last convoHeld.
func (e *convoTail) newest() []convoRec {
	return e.recs[max(0, len(e.recs)-convoHeld):]
}

// stamp names the conversation by its file, not by anything remembered, so it
// is the same after a lobby restart (unless it had shrunk) and the page keeps its place.
func (e *convoTail) stamp(path string) convoStamp {
	var inode uint64
	if sys, ok := e.fi.Sys().(*syscall.Stat_t); ok {
		inode = uint64(sys.Ino)
	}
	return convoStamp{
		ID:  fmt.Sprintf("%s-%x-%d", strings.TrimSuffix(filepath.Base(path), ".jsonl"), inode, e.shrinks),
		Rev: e.recs[len(e.recs)-1].Off,
	}
}

// readBefore reads the records above s, upwards until convoOlderItems items
// are found, at most convoWindowMax bytes of them. start is where the first
// line used begins, or where the reading stopped when it met no line start (it
// was inside an oversized line), so it is always below s.
func (c *convoStore) readBefore(path string, e *convoTail, s int64) (recs []convoRec, start int64, err error) {
	if s <= 0 {
		return nil, 0, nil
	}
	f, err := c.open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return nil, 0, err
	} else if !os.SameFile(fi, e.fi) {
		return nil, 0, fmt.Errorf("the file was replaced")
	}

	// Lines from start up to s are in recs; frag is the bytes from lo up to
	// start, the end of a line whose beginning is not read yet.
	start = s
	lo := s
	var frag []byte
	for size := int64(convoWindowMin); ; size *= 2 {
		from := max(0, s-size)
		buf := make([]byte, lo-from, lo-from+int64(len(frag)))
		if _, err := io.ReadFull(io.NewSectionReader(f, from, lo-from), buf); err != nil {
			return nil, 0, err
		}
		buf = append(buf, frag...)
		skip := 0
		if from > 0 {
			if skip = bytes.IndexByte(buf, '\n') + 1; skip == 0 {
				skip = len(buf)
			}
		}
		var upper []convoRec
		base := from + int64(skip)
		ls := newLineScan(bytes.NewReader(buf[skip:]), false)
		for {
			rec, ok, more := nextConvoRec(ls, base)
			if !more {
				break
			}
			if ok {
				upper = append(upper, rec)
			}
		}
		recs = append(upper, recs...)
		start, lo, frag = base, from, buf[:skip]
		if from == 0 || size >= convoWindowMax || len(convoItems(recs)) >= convoOlderItems {
			break
		}
	}
	if start >= s {
		return nil, lo, nil
	}
	if start > 0 {
		recs, start = convoTrimPrompts(recs, start)
	}
	return recs, start, nil
}

// convoTrimPrompts leaves prompts at the top of an older page to the next page
// up, where the record above them can be seen: it may be the same queued
// message, which convoItems shows once. Prompts are all kept when there is
// nothing else, so that every page gets further up.
func convoTrimPrompts(recs []convoRec, start int64) ([]convoRec, int64) {
	prompts := false
	for i, rec := range recs {
		if len(rec.Items) == 0 {
			continue
		}
		if rec.Items[0].Kind != "prompt" {
			if prompts {
				return recs[i:], rec.Off
			}
			break
		}
		prompts = true
	}
	return recs, start
}

// convoNewestCut is where the newest page starts in recs: far enough back for
// the last prompt and convoNewestItems items, or at the oldest record.
func convoNewestCut(recs []convoRec) int {
	items := convoItems(recs)
	prompt := len(items) - 1
	for prompt > 0 && items[prompt].Kind != "prompt" {
		prompt--
	}
	at := min(prompt, len(items)-convoNewestItems)
	if at <= 0 {
		return 0
	}
	return slices.IndexFunc(recs, func(r convoRec) bool {
		return slices.ContainsFunc(r.Items, func(it convoItem) bool { return it.ID == items[at].ID })
	})
}

// convoItemsFrom is the items recs[cut:] add to a page that shows what comes
// before. The earlier records are laid out too, so that a queued message's
// second record is dropped when its first is already shown; but an answer to
// an earlier question stands alone, for the page to join.
func convoItemsFrom(recs []convoRec, cut int) []convoItem {
	late := map[string]bool{}
	for _, r := range recs[cut:] {
		for _, it := range r.Items {
			if it.Kind == "question" {
				late[it.ToolID] = true
			}
		}
	}
	all := slices.Clone(recs)
	for i, r := range all[:cut] {
		for j, it := range r.Items {
			if it.Kind == "question" && late[it.ToolID] {
				all[i].Items = slices.Clone(all[i].Items)
				all[i].Items[j].ToolID = "" // not there to be joined
			}
		}
	}
	// The earlier items come first and are as many with or without the rest.
	shown := len(convoItems(all[:cut]))
	return append([]convoItem{}, convoItems(all)[shown:]...)
}

// handleConversation is GET /api/remote/conversation?name=&id=&after=|before=:
// a page of the session's conversation (convoStore.page). A session with
// nothing to read (asleep, no pane, no transcript) gives an empty page with no
// id; a transcript that can't be read is an error.
func (r *webRemote) handleConversation(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	s, ok := r.lookup(q.Get("name"))
	if !ok {
		remoteError(w, http.StatusNotFound, "gone", "no session named "+strconv.Quote(q.Get("name")))
		return
	}
	after, okAfter := convoOffsetParam(q, "after")
	before, okBefore := convoOffsetParam(q, "before")
	if !okAfter || !okBefore || (after >= 0 && before >= 0) {
		remoteError(w, http.StatusBadRequest, "range", "send after or before, not both, as a whole number")
		return
	}
	p := convoPage{Items: []convoItem{}}
	if r.convo != nil && !s.Sleeping && s.ClaudePane != "" {
		switch got, err := r.convo.page(s.ClaudePane, q.Get("id"), after, before); {
		case err == nil:
			p = got
		case !errors.Is(err, errNoConvo):
			// The body carries only the class of the error: the full cause
			// names files, and is logged only when ONDECK_TEARDOWN_LOG is set.
			remoteError(w, http.StatusInternalServerError, "read", convoReadError(err))
			return
		}
	}
	remoteJSON(w, p)
}

// convoOffsetParam is the offset in q under key, -1 when it is not there.
func convoOffsetParam(q url.Values, key string) (int64, bool) {
	if !q.Has(key) {
		return -1, true
	}
	n, err := strconv.ParseUint(q.Get(key), 10, 63)
	return int64(n), err == nil
}
