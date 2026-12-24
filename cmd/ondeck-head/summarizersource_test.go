package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// scriptedSummarizer is a key read whose answer the test changes.
type scriptedSummarizer struct {
	mu    sync.Mutex
	sum   *Summarizer
	how   envLookup
	calls int
}

func (r *scriptedSummarizer) set(sum *Summarizer, how envLookup) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sum, r.how = sum, how
}

func (r *scriptedSummarizer) read() (*Summarizer, envLookup) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.sum, r.how
}

func (r *scriptedSummarizer) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

var fastRetry = []time.Duration{time.Millisecond}

// The key arrives on a later attempt, the reason says what is wrong until
// then, and the reads stop once it is there.
func TestSummarizerSourceRecovers(t *testing.T) {
	r := &scriptedSummarizer{how: envUnreadable}
	s := startSummarizerSource(true, r.read, fastRetry)
	defer s.stop()
	if s.get() != nil || !s.enabled() {
		t.Fatalf("locked start: get=%v enabled=%v", s.get(), s.enabled())
	}
	if got := s.offReason(); got != "couldn't read the API key yet (is 1Password locked?); retrying" {
		t.Errorf("unreadable reason = %q", got)
	}
	r.set(nil, envAbsent)
	waitForSecret(t, "the reason to change", func() bool { return strings.Contains(s.offReason(), "no API key found") })

	want := &Summarizer{}
	r.set(want, envFound)
	waitForSecret(t, "the key", func() bool { return s.get() == want })
	if s.offReason() != "" {
		t.Errorf("reason after recovery = %q", s.offReason())
	}
	select {
	case <-s.arrived():
	case <-time.After(2 * time.Second):
		t.Error("arrived was not signalled")
	}
	s.stop()
	n := r.count()
	time.Sleep(20 * time.Millisecond)
	if r.count() != n {
		t.Errorf("kept reading after the key arrived: %d -> %d", n, r.count())
	}
}

// summary.enabled false: nothing is read, then or later.
func TestSummarizerSourceDisabledNeverReads(t *testing.T) {
	r := &scriptedSummarizer{sum: &Summarizer{}, how: envFound}
	s := startSummarizerSource(false, r.read, fastRetry)
	time.Sleep(20 * time.Millisecond)
	if r.count() != 0 {
		t.Errorf("reads = %d, want 0", r.count())
	}
	if s.get() != nil || s.enabled() || !strings.Contains(s.offReason(), "summary.enabled is false") {
		t.Errorf("get=%v enabled=%v reason=%q", s.get(), s.enabled(), s.offReason())
	}
	s.stop()

	var none *summarizerSource
	none.stop()
	if none.get() != nil || none.enabled() || none.arrived() != nil || none.offReason() != "" {
		t.Error("a nil source is not empty")
	}
}

// A key found at start is one read and no background work.
func TestSummarizerSourceFoundAtStart(t *testing.T) {
	r := &scriptedSummarizer{sum: &Summarizer{}, how: envFound}
	s := startSummarizerSource(true, r.read, fastRetry)
	if s.get() == nil || r.count() != 1 {
		t.Errorf("get=%v reads=%d", s.get(), r.count())
	}
	s.stop()
	s.stop() // idempotent
}

// stop ends the wait between attempts, and does not wait out a read that is
// blocked on the FIFO; what that read finds later is not installed.
func TestSummarizerSourceStop(t *testing.T) {
	r := &scriptedSummarizer{how: envUnreadable}
	s := startSummarizerSource(true, r.read, []time.Duration{time.Hour})
	stopsWithin(t, s, time.Second)
	if r.count() != 1 {
		t.Errorf("reads = %d, want the one at start", r.count())
	}

	reading, release := make(chan struct{}), make(chan struct{})
	first, finished := true, make(chan struct{})
	s = startSummarizerSource(true, func() (*Summarizer, envLookup) {
		if first {
			first = false
			return nil, envUnreadable
		}
		defer close(finished)
		close(reading)
		<-release
		return &Summarizer{}, envFound
	}, fastRetry)
	<-reading
	stopsWithin(t, s, time.Second)
	close(release)
	<-finished
	if s.get() != nil {
		t.Error("a read that finished after stop was installed")
	}
}

func stopsWithin(t *testing.T, s *summarizerSource, d time.Duration) {
	t.Helper()
	done := make(chan struct{})
	go func() { s.stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatal("stop hung")
	}
}

// The headline worker runs from the start and writes its first headline as
// soon as the key arrives, with nothing else to wake it.
func TestHeadlineWorkerStartsWhenKeyArrives(t *testing.T) {
	r := &scriptedSummarizer{how: envUnreadable}
	src := startSummarizerSource(true, r.read, fastRetry)
	defer src.stop()
	f := newWebFleet()
	f.publish(webTestSnapshot(), RateLimits{}, false, nil, time.Now())
	f.noteViewed(time.Now()) // the page is open
	w := startHeadlineWorkerWith(f, src, 0)
	defer w.stop()
	w.poke()
	time.Sleep(20 * time.Millisecond)
	if f.view().Headline != nil {
		t.Fatal("a headline with no key")
	}
	r.set(testSummarizer(&fakeDoer{body: headlineResponse("On it.")}), envFound)
	waitForSecret(t, "the headline", func() bool { h := f.view().Headline; return h != nil && h.Text == "On it." })
}

// startSwitchboardWeb with a key file that has no key yet: the lobby comes up,
// and once the file has one, the phone, the headline and the glasses all turn
// on in the same process.
func TestStartSwitchboardWebKeyArrivesLater(t *testing.T) {
	prev := summarizerRetryDelays
	summarizerRetryDelays = []time.Duration{5 * time.Millisecond}
	defer func() { summarizerRetryDelays = prev }()

	var mu sync.Mutex
	tools := map[string]bool{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		for _, tool := range body.Tools {
			tools[tool.Name] = true
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(headlineResponse("On it.")))
	}))
	defer api.Close()

	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_BASE_URL", "")
	t.Setenv(remoteTokenKey, testRemoteToken)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	envFile := filepath.Join(t.TempDir(), "env")
	t.Setenv("ONDECK_ENV", envFile)

	cfg := defaultConfig()
	cfg.Web.Listen = "127.0.0.1:0"
	cfg.Web.Control = true
	cfg.Remote.Enabled = true
	cfg.Summary.Enabled = true
	cfg.Summary.APIKeyFile = envFile
	w, err := startSwitchboardWeb(cfg,
		func() (string, error) { return "", errors.New("unused") },
		func() (webAllow, error) { return webAllow{}, nil })
	if err != nil || w == nil {
		t.Fatalf("got %+v, %v", w, err)
	}
	defer w.stop()
	queue := func() (on bool, reason string) {
		t.Helper()
		v := w.phone.queueView()
		return v.Suggest, v.SuggestOff
	}

	if on, reason := queue(); on || !strings.Contains(reason, "no API key found") || strings.Contains(reason, envFile) {
		t.Errorf("no key: suggest=%v reason=%q", on, reason)
	}
	if w.remote.suggester() != nil {
		t.Error("no key: the glasses have a suggester")
	}
	if w.worker == nil {
		t.Fatal("no key yet: no headline worker to wake")
	}
	w.fleet.publish(webTestSnapshot(), RateLimits{}, false, nil, time.Now())
	w.fleet.noteViewed(time.Now())

	// Written aside and renamed, so no attempt reads half a file.
	tmp := envFile + ".tmp"
	if err := os.WriteFile(tmp, []byte("ANTHROPIC_BASE_URL="+api.URL+"\nANTHROPIC_API_KEY=test-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, envFile); err != nil {
		t.Fatal(err)
	}
	waitForSecret(t, "the phone's suggestions", func() bool { on, reason := queue(); return on && reason == "" })
	waitForSecret(t, "the headline", func() bool { return w.fleet.view().Headline != nil })
	suggest := w.remote.suggester()
	if suggest == nil {
		t.Fatal("the glasses have no suggester")
	}
	_, _ = suggest("All done.")
	_, _ = w.phone.suggest.suggester().SuggestWebReplies(context.Background(), waitingSession("Idle"), "screen", nil)
	mu.Lock()
	defer mu.Unlock()
	if !tools[headlineToolName] || !tools[webSuggestToolName] || len(tools) != 3 {
		t.Errorf("tools the API was asked for = %v, want one per user", tools)
	}
}

// summary.enabled false through the whole lobby: the page says so.
func TestStartSwitchboardWebSummariesDisabled(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "test-key")
	t.Setenv(remoteTokenKey, testRemoteToken)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	cfg := defaultConfig()
	cfg.Web.Listen = "127.0.0.1:0"
	cfg.Web.Control = true
	cfg.Remote.Enabled = true
	cfg.Summary.Enabled = false
	cfg.Summary.APIKeyFile = filepath.Join(t.TempDir(), "env")
	w, err := startSwitchboardWeb(cfg,
		func() (string, error) { return "", errors.New("unused") },
		func() (webAllow, error) { return webAllow{}, nil })
	if err != nil || w == nil {
		t.Fatalf("got %+v, %v", w, err)
	}
	defer w.stop()
	v := w.phone.queueView()
	if v.Suggest || !strings.Contains(v.SuggestOff, "summary.enabled is false") {
		t.Errorf("suggest=%v reason=%q", v.Suggest, v.SuggestOff)
	}
	if w.worker != nil || w.remote.suggester() != nil {
		t.Error("summaries are disabled but something would still call the model")
	}
}
