package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// testConvoStore is a store whose panes are the transcripts' own paths.
func testConvoStore() *convoStore {
	return newConvoStore(func(pane string) (string, bool) { return pane, pane != "" })
}

// convoOnePane is a path function that knows only %1.
func convoOnePane(path string) func(string) (string, bool) {
	return func(pane string) (string, bool) { return path, pane == "%1" }
}

func mustPage(t *testing.T, c *convoStore, pane, id string, after, before int64) convoPage {
	t.Helper()
	p, err := c.page(pane, id, after, before)
	if err != nil {
		t.Fatalf("no page for after=%d before=%d: %v", after, before, err)
	}
	return p
}

func convoTexts(items []convoItem) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out
}

func wantTexts(t *testing.T, what string, items []convoItem, want ...string) {
	t.Helper()
	if got := convoTexts(items); !reflect.DeepEqual(got, append([]string{}, want...)) {
		t.Fatalf("%s: items %q, want %q", what, got, want)
	}
}

// convoFileRecs is every record of the file at path, read in one go.
func convoFileRecs(t *testing.T, path string) []convoRec {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var recs []convoRec
	off := int64(0)
	for _, l := range strings.SplitAfter(string(b), "\n") {
		if rec, ok := parseConvoLine([]byte(strings.TrimSuffix(l, "\n")), off); ok {
			recs = append(recs, rec)
		}
		off += int64(len(l))
	}
	return recs
}

func convoQueuedLine(text string) string {
	return fmt.Sprintf(`{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":%q}}`, text)
}

// countingConvoFile counts the bytes read through it.
type countingConvoFile struct {
	convoFile
	n *atomic.Int64
}

func (f countingConvoFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.convoFile.ReadAt(p, off)
	f.n.Add(int64(n))
	return n, err
}

func countConvoReads(c *convoStore) *atomic.Int64 {
	n := &atomic.Int64{}
	open := c.open
	c.open = func(path string) (convoFile, error) {
		f, err := open(path)
		if err != nil {
			return nil, err
		}
		return countingConvoFile{f, n}, nil
	}
	return n
}

func TestConvoStoreTail(t *testing.T) {
	c := testConvoStore()
	read := countConvoReads(c)
	path := writeTranscriptLines(t, userLine("start"))
	st, last, ok := c.stamp(path)
	if !ok || st.Rev != 0 || st.ID == "" || last != "" {
		t.Fatalf("stamp %+v %q %v", st, last, ok)
	}
	for i := 0; i < 5; i++ {
		prompt, reply := fmt.Sprint("p", i), fmt.Sprint("r", i)
		appendTranscript(t, path, userLine(prompt)+"\n")
		st, _, _ = c.stamp(path)
		read.Store(0)
		appendTranscript(t, path, assistantLine(reply)+"\n")
		p := mustPage(t, c, path, st.ID, st.Rev, -1)
		wantTexts(t, "after", p.Items, reply)
		if p.Reset || p.ID != st.ID || p.Rev <= st.Rev {
			t.Fatalf("page %+v after stamp %+v", p, st)
		}
		if n := read.Load(); n != int64(len(assistantLine(reply))+1) {
			t.Errorf("read %d bytes, want only the appended line", n)
		}
		read.Store(0)
		if _, last, _ := c.stamp(path); last != reply {
			t.Errorf("last text %q, want %q", last, reply)
		}
		if n := read.Load(); n != 0 {
			t.Errorf("an unchanged file cost a read of %d bytes", n)
		}
	}
	if n := c.seeds.Load(); n != 1 {
		t.Errorf("%d full reads, want 1", n)
	}
}

func TestConvoStorePartialLine(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, userLine("start"))
	st, _, _ := c.stamp(path)
	line := assistantLine("whole")
	appendTranscript(t, path, line[:len(line)/2])
	if p := mustPage(t, c, path, st.ID, st.Rev, -1); len(p.Items) != 0 || p.Rev != st.Rev || p.Reset {
		t.Fatalf("half a line gave %+v", p)
	}
	appendTranscript(t, path, line[len(line)/2:]+"\n")
	p := mustPage(t, c, path, st.ID, st.Rev, -1)
	wantTexts(t, "completed line", p.Items, "whole")
	wantTexts(t, "next poll", mustPage(t, c, path, st.ID, p.Rev, -1).Items)
	wantTexts(t, "newest page", mustPage(t, c, path, "", -1, -1).Items, "start", "whole")
}

// The tail keeps its place, and its offsets, past an oversized line.
func TestConvoStoreOversizedLine(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, userLine("start"))
	st, _, _ := c.stamp(path)
	big := oversizedLine()
	appendTranscript(t, path, big[:len(big)-5])
	if p := mustPage(t, c, path, st.ID, st.Rev, -1); len(p.Items) != 0 {
		t.Fatalf("half an oversized line gave %d items", len(p.Items))
	}
	appendTranscript(t, path, big[len(big)-5:]+"\n"+assistantLine("later")+"\n")
	p := mustPage(t, c, path, st.ID, st.Rev, -1)
	if want := convoFileRecs(t, path); p.Rev != want[len(want)-1].Off || !reflect.DeepEqual(p.Items, want[len(want)-1].Items) {
		t.Fatalf("got %+v", p)
	}
}

// A window of newest items reaches back to the last prompt.
func TestConvoStoreNewestPage(t *testing.T) {
	c := testConvoStore()
	var lines []string
	for i := 0; i < 100; i++ {
		lines = append(lines, assistantLine(fmt.Sprint("old", i)))
	}
	lines = append(lines, userLine("the prompt"))
	for i := 0; i < 10; i++ {
		lines = append(lines, assistantLine(fmt.Sprint("new", i)))
	}
	path := writeTranscriptLines(t, lines...)
	p := mustPage(t, c, path, "", -1, -1)
	if len(p.Items) != convoNewestItems || !p.More || p.Start <= 0 || p.Reset {
		t.Fatalf("%d items, start %d, more %v, reset %v", len(p.Items), p.Start, p.More, p.Reset)
	}
	for i := 10; i < 100; i++ {
		lines = append(lines, assistantLine(fmt.Sprint("new", i)))
	}
	path = writeTranscriptLines(t, lines...)
	p = mustPage(t, c, path, "", -1, -1)
	if len(p.Items) != 101 || p.Items[0].Text != "the prompt" {
		t.Fatalf("%d items from %q, want 101 from the prompt", len(p.Items), p.Items[0].Text)
	}
}

func TestConvoStoreOpenAndQueued(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, userLine("go"), convoAskLine, `{"type":"queue-operation","operation":"enqueue","content":"and then"}`)
	p := mustPage(t, c, path, "", -1, -1)
	if !reflect.DeepEqual(p.Open, []string{"q1"}) || !reflect.DeepEqual(p.Queued, []string{"and then"}) {
		t.Fatalf("open %v queued %v", p.Open, p.Queued)
	}
	if b := mustPage(t, c, path, p.ID, -1, p.Rev); b.Open != nil || b.Queued != nil || len(b.Items) != 3 {
		t.Fatalf("before page: %+v", b)
	}
	// The answer to a question the page already has comes by itself.
	appendTranscript(t, path, convoAnsLine+"\n")
	a := mustPage(t, c, path, p.ID, p.Rev, -1)
	if len(a.Items) != 1 || a.Items[0].ToolID != "q1" || a.Items[0].QA[0].Answer != "A" || len(a.Open) != 0 {
		t.Fatalf("answer: %+v", a)
	}
}

// A queued message's two records stay one item when a page ends between them.
func TestConvoStoreQueuedTwinAcrossPages(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, assistantLine("hi"), convoQueuedLine("also this"))
	p := mustPage(t, c, path, "", -1, -1)
	wantTexts(t, "delivery", p.Items, "hi", "also this")
	appendTranscript(t, path, userLine("also this")+"\n"+assistantLine("ok")+"\n")
	wantTexts(t, "after", mustPage(t, c, path, p.ID, p.Rev, -1).Items, "ok")

	// Going up: the first window starts between the two records.
	pad := strings.Repeat("x", 600<<10)
	path = writeTranscriptLines(t, convoQueuedLine("twin"), `{"type":"progress","pad":"`+pad+`"}`,
		userLine("twin"), assistantLine("ok"), `{"type":"progress","pad":"`+pad+`"}`)
	for i := 0; i < 50; i++ {
		appendTranscript(t, path, assistantLine(fmt.Sprint(i))+"\n")
	}
	st, _, _ := c.stamp(path)
	var joined []convoItem
	for at := st.Rev; at > 0; {
		p := mustPage(t, c, path, st.ID, -1, at)
		joined = append(p.Items, joined...)
		if p.Start >= at {
			t.Fatalf("start %d did not fall below %d", p.Start, at)
		}
		at = p.Start
	}
	recs := convoFileRecs(t, path)
	if want := convoItems(recs[:len(recs)-1]); !reflect.DeepEqual(joined, want) {
		t.Fatalf("joined %q", convoTexts(joined))
	}
}

func TestConvoStorePaging(t *testing.T) {
	c := testConvoStore()
	pad := strings.Repeat("z", 6000) // so a 1 MiB window holds only part
	var lines []string
	for i := 0; i < 500; i++ {
		lines = append(lines, userLine(fmt.Sprint("p", i)), assistantLine(fmt.Sprint("r", i, pad)))
	}
	path := writeTranscriptLines(t, lines...)
	p := mustPage(t, c, path, "", -1, -1)
	joined, pages := p.Items, 0
	for p.More {
		was := p.Start
		p = mustPage(t, c, path, p.ID, -1, was)
		if p.Start >= was {
			t.Fatalf("start %d did not fall below %d", p.Start, was)
		}
		joined = append(append([]convoItem{}, p.Items...), joined...)
		pages++
	}
	if want := convoItems(convoFileRecs(t, path)); !reflect.DeepEqual(joined, want) {
		t.Fatalf("joined %d items, want the file's %d", len(joined), len(want))
	}
	seen := map[string]bool{}
	for _, it := range joined {
		if seen[it.ID] {
			t.Fatalf("item %s twice", it.ID)
		}
		seen[it.ID] = true
	}
	if pages < 2 {
		t.Errorf("%d older pages: the test did not page", pages)
	}
}

func TestConvoStorePagingBounded(t *testing.T) {
	c := testConvoStore()
	result := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"` + strings.Repeat("x", 20<<20) + `"}]}}`
	path := writeTranscriptLines(t, userLine("older"), assistantLine("working"), result, userLine("newer"))
	st, _, ok := c.stamp(path)
	if !ok {
		t.Fatal("no stamp")
	}
	read := countConvoReads(c)
	var got []convoItem
	requests := 0
	for at := st.Rev; at > 0; requests++ {
		read.Store(0)
		p := mustPage(t, c, path, st.ID, -1, at)
		if n := read.Load(); n > 8<<20 {
			t.Fatalf("request %d read %d bytes", requests, n)
		}
		if p.Start >= at || p.More != (p.Start > 0) {
			t.Fatalf("before=%d gave start %d more %v", at, p.Start, p.More)
		}
		got, at = append(p.Items, got...), p.Start
	}
	wantTexts(t, "older items", got, "older", "working")
	if requests < 3 {
		t.Errorf("%d requests crossed 20 MiB", requests)
	}
}

func TestConvoStoreReset(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, userLine("a"), assistantLine("first"), userLine("b"), assistantLine("second"))
	st, _, _ := c.stamp(path)
	all := []string{"a", "first", "b", "second"}

	for _, at := range [][2]int64{{st.Rev, -1}, {-1, st.Rev}} {
		p := mustPage(t, c, path, "other", at[0], at[1])
		if !p.Reset || p.ID != st.ID {
			t.Fatalf("wrong id: %+v", p)
		}
		wantTexts(t, "wrong id", p.Items, all...)
	}

	if err := os.WriteFile(path, []byte(assistantLine("short")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := mustPage(t, c, path, st.ID, st.Rev, -1)
	if !p.Reset || p.ID == st.ID {
		t.Fatalf("truncated: %+v", p)
	}
	wantTexts(t, "truncated", p.Items, "short")

	repl := filepath.Join(filepath.Dir(path), "new.jsonl")
	if err := os.WriteFile(repl, []byte(assistantLine("replaced, and longer than what was there")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(repl, path); err != nil {
		t.Fatal(err)
	}
	was := p
	p = mustPage(t, c, path, was.ID, was.Rev, -1)
	if !p.Reset || p.ID == was.ID {
		t.Fatalf("replaced: %+v", p)
	}
	wantTexts(t, "replaced", p.Items, "replaced, and longer than what was there")
	if n := c.seeds.Load(); n != 3 {
		t.Errorf("%d full reads, want 3", n)
	}

	var lines []string
	for i := 0; i < convoHeld+10; i++ {
		lines = append(lines, userLine(fmt.Sprint(i)))
	}
	path = writeTranscriptLines(t, lines...)
	st, _, _ = c.stamp(path)
	if p = mustPage(t, c, path, st.ID, 0, -1); !p.Reset || len(p.Items) != convoNewestItems {
		t.Fatalf("too old: reset %v, %d items", p.Reset, len(p.Items))
	}
	oldest := convoFileRecs(t, path)[10].Off
	if p = mustPage(t, c, path, st.ID, oldest, -1); p.Reset || len(p.Items) != convoHeld-1 {
		t.Fatalf("oldest held: reset %v, %d items", p.Reset, len(p.Items))
	}
}

// A transcript nobody has asked about for remoteTailIdle is let go, and the
// number held is bounded.
func TestConvoStoreEvict(t *testing.T) {
	c := testConvoStore()
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	a := writeTranscriptLines(t, assistantLine("a"))
	c.stamp(a)
	now = now.Add(remoteTailIdle + time.Second)
	b := writeTranscriptLines(t, assistantLine("b"))
	c.stamp(b)
	if c.holds(a) || !c.holds(b) {
		t.Errorf("holds idle %v, fresh %v", c.holds(a), c.holds(b))
	}
	for i := 0; i < remoteTailMax+5; i++ {
		now = now.Add(time.Second)
		c.stamp(writeTranscriptLines(t, assistantLine(fmt.Sprint(i))))
	}
	if n := c.count(); n != remoteTailMax {
		t.Errorf("%d transcripts held, want %d", n, remoteTailMax)
	}
	if c.holds(b) {
		t.Error("the least recently used is still held")
	}
	c.stamp(b)
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	if st, last, ok := c.stamp(b); ok || last != "" || st != (convoStamp{}) {
		t.Errorf("a deleted transcript still has a stamp: %+v %q", st, last)
	}
	if c.holds(b) {
		t.Error("a deleted transcript is still held")
	}
}

func TestConvoStoreIDSurvivesEviction(t *testing.T) {
	c := testConvoStore()
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	path := writeTranscriptLines(t, userLine("a"), assistantLine("b"))
	other := writeTranscriptLines(t, userLine("x"))
	evict := func() {
		t.Helper()
		now = now.Add(remoteTailIdle + time.Second)
		c.stamp(other)
		if c.holds(path) {
			t.Fatal("not evicted")
		}
	}
	first, _, _ := c.stamp(path)
	if !strings.HasPrefix(first.ID, "s-") || !strings.HasSuffix(first.ID, "-0") {
		t.Errorf("id %q", first.ID)
	}
	evict()
	if st, _, _ := c.stamp(path); st != first {
		t.Errorf("after eviction %+v, want %+v", st, first)
	}
	if st, _, _ := testConvoStore().stamp(path); st != first {
		t.Errorf("fresh store %+v, want %+v", st, first)
	}

	// A shrink counts even when it happened while the transcript was let go,
	// and the count is kept.
	evict()
	if err := os.WriteFile(path, []byte(userLine("c")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	shrunk, _, _ := c.stamp(path)
	if !strings.HasSuffix(shrunk.ID, "-1") {
		t.Errorf("after a shrink, id %q", shrunk.ID)
	}
	evict()
	if st, _, _ := c.stamp(path); st != shrunk {
		t.Errorf("after eviction %+v, want %+v", st, shrunk)
	}
}

func TestConvoStoreNoRecords(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, `{"type":"progress"}`)
	if st, _, ok := c.stamp(path); ok {
		t.Errorf("stamp %+v for a transcript with no records", st)
	}
	if _, err := c.page(path, "", -1, -1); !errors.Is(err, errNoConvo) {
		t.Errorf("page for a transcript with no records: %v", err)
	}
	if _, _, ok := c.stamp(""); ok {
		t.Error("a stamp for a pane with no transcript")
	}
}

func TestConvoStoreConcurrent(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, userLine("start"), assistantLine("r"))
	first, _, _ := c.stamp(path)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rev := first.Rev
			got := 0
			for i := 0; i < 1000 && got < 100; i++ {
				if st, _, ok := c.stamp(path); !ok || st.ID != first.ID {
					t.Errorf("stamp %+v %v, want id %s", st, ok, first.ID)
					return
				}
				p, err := c.page(path, first.ID, rev, -1)
				if err != nil || p.Reset {
					t.Errorf("page err %v reset %v", err, p.Reset)
					return
				}
				got, rev = got+len(p.Items), p.Rev
				if _, err := c.page(path, first.ID, -1, p.Rev); err != nil {
					t.Errorf("no older page: %v", err)
					return
				}
				time.Sleep(time.Millisecond)
			}
			if got != 100 {
				t.Errorf("followed %d items, want 100", got)
			}
		}()
	}
	for i := 0; i < 100; i++ {
		appendTranscript(t, path, assistantLine(fmt.Sprint(i))+"\n")
		time.Sleep(time.Millisecond)
	}
	wg.Wait()
	if n := c.seeds.Load(); n != 1 {
		t.Errorf("%d full reads, want 1", n)
	}
}

func TestRemoteConversationEndpoint(t *testing.T) {
	asleep := idleSession()
	asleep.Name, asleep.Sleeping = "asleep", true
	noPane := idleSession()
	noPane.Name, noPane.ClaudePane = "nopane", ""
	noFile := idleSession()
	noFile.Name, noFile.ClaudePane = "nofile", "%9"
	r, _, h := newTestRemote(t, testFleet(idleSession(), asleep, noPane, noFile), nil)
	path := writeTranscriptLines(t, userLine("fix it"), assistantLine("done"))
	r.convo = newConvoStore(convoOnePane(path))
	const base = "/api/remote/conversation?name="

	if rec := remoteDo(t, h, "GET", base+"a", "", nil); rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "fix it") {
		t.Fatalf("no token: %d %s", rec.Code, rec.Body)
	}
	get := func(q string) convoPage {
		t.Helper()
		rec := remoteDo(t, h, "GET", base+q, testRemoteToken, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", q, rec.Code, rec.Body)
		}
		var p convoPage
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := get("a")
	wantTexts(t, "newest", p.Items, "fix it", "done")
	if p.ID == "" || p.Rev != int64(len(userLine("fix it"))+1) {
		t.Fatalf("stamp %+v", p.convoStamp)
	}
	wantTexts(t, "after=0", get("a&after=0&id="+p.ID).Items, "done")
	wantTexts(t, "before", get(fmt.Sprintf("a&before=%d&id=%s", p.Rev, p.ID)).Items, "fix it")
	if p := get("a&after=0&id=x"); !p.Reset {
		t.Errorf("another id: %+v", p)
	}
	for _, name := range []string{"asleep", "nopane", "nofile"} {
		rec := remoteDo(t, h, "GET", base+name, testRemoteToken, nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) || !strings.Contains(rec.Body.String(), `"id":""`) {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	// No new items is still a list.
	if rec := remoteDo(t, h, "GET", fmt.Sprintf("%sa&after=%d&id=%s", base, p.Rev, p.ID), testRemoteToken, nil); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("nothing new: %s", rec.Body)
	}
	bad := func(q string, status int, code string) {
		t.Helper()
		rec := remoteDo(t, h, "GET", base+q, testRemoteToken, nil)
		var e remoteErrorBody
		_ = json.Unmarshal(rec.Body.Bytes(), &e)
		if rec.Code != status || e.Code != code {
			t.Errorf("%s: %d %s, want %d %s", q, rec.Code, rec.Body, status, code)
		}
	}
	bad("nobody", http.StatusNotFound, "gone")
	for _, q := range []string{"after=1&before=2", "after=-1", "before=-1", "after=x", "before=", "after=1.5", "after=99999999999999999999"} {
		bad("a&"+q, http.StatusBadRequest, "range")
	}
}

func TestRemoteSessionCarriesStamp(t *testing.T) {
	r, ft, h := newTestRemote(t, testFleet(idleSession()), nil)
	ft.screens["%1"] = idleScreen("")
	path := writeTranscriptLines(t, userLine("fix it"), assistantLine("done"))
	asked := 0
	r.convo = newConvoStore(func(pane string) (string, bool) {
		asked++
		return path, pane == "%1"
	})
	get := func(q string) string {
		t.Helper()
		rec := remoteDo(t, h, "GET", "/api/remote/session?name=a"+q, testRemoteToken, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	if body := get(""); !strings.Contains(body, `"conversation":{"id":`) || strings.Contains(body, `"context"`) {
		t.Errorf("body %s", body)
	}
	asked = 0
	if body := get("&preview=1"); strings.Contains(body, `"conversation"`) || asked != 0 {
		t.Errorf("a preview looked for a transcript %d times: %s", asked, body)
	}
	r.convo = newConvoStore(func(string) (string, bool) { return "", false })
	if body := get(""); strings.Contains(body, `"conversation"`) || strings.Contains(body, `"context"`) {
		t.Errorf("no transcript: body %s", body)
	}
}

// A transcript that exists but can't be read is an error, not an empty
// conversation; a session poll just leaves the conversation out.
func TestRemoteConversationReadFailure(t *testing.T) {
	r, ft, h := newTestRemote(t, testFleet(idleSession()), nil)
	ft.screens["%1"] = idleScreen("")
	path := writeTranscriptLines(t, userLine("fix it"), assistantLine("done"))
	r.convo = newConvoStore(convoOnePane(path))
	// An unclassified error (not wrapping a known errno) gets the base message.
	r.convo.open = func(string) (convoFile, error) {
		return nil, fmt.Errorf("open %s: permission denied", path)
	}
	if _, err := r.convo.page("%1", "", -1, -1); err == nil || errors.Is(err, errNoConvo) {
		t.Errorf("page error %v, want a read error", err)
	}
	rec := remoteDo(t, h, "GET", "/api/remote/conversation?name=a", testRemoteToken, nil)
	var e remoteErrorBody
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != http.StatusInternalServerError || e.Code != "read" || e.Message == "" || strings.Contains(rec.Body.String(), path) || !strings.Contains(rec.Body.String(), "can't read the conversation") || strings.Contains(rec.Body.String(), "denied") {
		t.Errorf("conversation: %d %s", rec.Code, rec.Body)
	}
	rec = remoteDo(t, h, "GET", "/api/remote/session?name=a", testRemoteToken, nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"conversation"`) {
		t.Errorf("session: %d %s", rec.Code, rec.Body)
	}
}

// An open error that wraps fs.ErrPermission is classed, without the path.
func TestRemoteConversationReadPermission(t *testing.T) {
	r, ft, h := newTestRemote(t, testFleet(idleSession()), nil)
	ft.screens["%1"] = idleScreen("")
	path := writeTranscriptLines(t, userLine("fix it"), assistantLine("done"))
	r.convo = newConvoStore(convoOnePane(path))
	r.convo.open = func(p string) (convoFile, error) {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrPermission}
	}
	v := decodeSessionView(t, remoteDo(t, h, "GET", "/api/remote/session?name=a", testRemoteToken, nil))
	if v.Conversation != nil || v.ConversationError != "can't read the conversation: permission denied" {
		t.Fatalf("conversation = %+v, error = %q", v.Conversation, v.ConversationError)
	}
	rec := remoteDo(t, h, "GET", "/api/remote/conversation?name=a", testRemoteToken, nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), path) {
		t.Fatalf("conversation answer = %d %s", rec.Code, rec.Body.String())
	}
}

func TestConvoReadError(t *testing.T) {
	const p = "/home/x/.claude/projects/secret/abc.jsonl"
	for _, c := range []struct {
		err  error
		want string
	}{
		{&fs.PathError{Op: "open", Path: p, Err: syscall.EMFILE}, "can't read the conversation: too many open files"},
		{&fs.PathError{Op: "read", Path: p, Err: syscall.EIO}, "can't read the conversation: input/output error"},
		{errors.New("boom " + p), "can't read the conversation"},
	} {
		got := convoReadError(c.err)
		if got != c.want || strings.Contains(got, p) {
			t.Errorf("convoReadError(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// An entry evicted after it was marked held but before it was locked is held
// again once read, so that it counts toward the cap and can go idle.
func TestConvoStoreEvictedBeforeLocked(t *testing.T) {
	c := testConvoStore()
	now := time.Unix(1_800_000_000, 0)
	c.now = func() time.Time { return now }
	a := writeTranscriptLines(t, assistantLine("a"))
	b := writeTranscriptLines(t, assistantLine("b"))
	c.between = func() {
		c.between = nil
		now = now.Add(remoteTailIdle + time.Second)
		c.stamp(b) // a is idle now, and nobody holds its lock
	}
	if _, _, ok := c.stamp(a); !ok {
		t.Fatal("no stamp")
	}
	if !c.holds(a) || !c.holds(b) || c.count() != 2 {
		t.Errorf("holds a %v, b %v, count %d", c.holds(a), c.holds(b), c.count())
	}
}

// Records appended past 2*convoHeld in batches, read incrementally, compact
// the held window without losing or repeating a record, and the window's
// edge still decides what continues and what resets.
func TestConvoStoreCompaction(t *testing.T) {
	c := testConvoStore()
	path := writeTranscriptLines(t, userLine("r0"))
	st, _, _ := c.stamp(path)
	rev := st.Rev

	const total = 2*convoHeld + 50
	want := []string{}
	var got []string
	next := 1
	for next <= total {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		for n := 0; n < 100 && next <= total; n++ {
			want = append(want, fmt.Sprintf("r%d", next))
			if _, err := f.WriteString(userLine(fmt.Sprintf("r%d", next)) + "\n"); err != nil {
				t.Fatal(err)
			}
			next++
		}
		f.Close()
		p := mustPage(t, c, path, st.ID, rev, -1)
		if p.Reset {
			t.Fatalf("incremental page after %d reset", rev)
		}
		got = append(got, convoTexts(p.Items)...)
		rev = p.Rev
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incremental pages: %d items, want %d; they differ", len(got), len(want))
	}
	recs := convoFileRecs(t, path)
	if len(recs) != total+1 {
		t.Fatalf("%d records in the file, want %d", len(recs), total+1)
	}
	if rev != recs[len(recs)-1].Off {
		t.Fatalf("rev %d, want the last record's offset %d", rev, recs[len(recs)-1].Off)
	}

	held := recs[len(recs)-convoHeld:]
	heldItems := convoItems(held)
	newest := mustPage(t, c, path, st.ID, -1, -1)
	if newest.Reset || newest.Rev != rev || len(newest.Items) != convoNewestItems ||
		!reflect.DeepEqual(convoTexts(newest.Items), convoTexts(heldItems[len(heldItems)-convoNewestItems:])) {
		t.Fatalf("newest page: reset %v rev %d, %d items", newest.Reset, newest.Rev, len(newest.Items))
	}
	if p := mustPage(t, c, path, st.ID, held[0].Off, -1); p.Reset ||
		!reflect.DeepEqual(convoTexts(p.Items), convoTexts(convoItems(held[1:]))) {
		t.Fatalf("after the oldest held record: reset %v, %d items", p.Reset, len(p.Items))
	}
	if p := mustPage(t, c, path, st.ID, recs[len(recs)-convoHeld-1].Off, -1); !p.Reset {
		t.Fatalf("after one record below the oldest held did not reset")
	}
	if n := c.seeds.Load(); n != 1 {
		t.Errorf("%d full reads, want 1", n)
	}
}
