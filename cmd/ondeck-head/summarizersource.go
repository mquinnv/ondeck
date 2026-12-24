package main

import (
	"sync"
	"time"
)

// summarizerSource is the lobby's summarizer, which may not be there yet. The
// phone's suggestions, the glasses' and the fleet headline all ask it at the
// moment they need one. The API key is read once at lobby start, as it always
// was, but a failed read is no longer final: the key file is usually a FIFO
// that 1Password serves, and a lobby that started while it was locked, or
// while a dozen restarted heads all opened it, used to run with all three off
// until its next restart. Now a background loop re-reads until a read
// succeeds, as remoteSecret does for the token.
//
// Once there, a summarizer is kept for the life of the process. A nil source
// is one with nothing to offer and nothing to say.
type summarizerSource struct {
	on bool // summary.enabled; set at construction

	mu  sync.Mutex
	sum *Summarizer
	how envLookup // how the last read ended

	arrivedc chan struct{} // closed when a background read succeeds
	stopOnce sync.Once
	stopc    chan struct{}
	done     chan struct{}
}

// summarizerRetryDelays are the waits between background re-reads after a
// failed one; the last repeats. Not a const so tests can shorten it.
var summarizerRetryDelays = remoteSecretRetryDelays

// fixedSummarizer is a source that never reads: sum, or nil for none.
func fixedSummarizer(sum *Summarizer) *summarizerSource {
	if sum == nil {
		return nil
	}
	return &summarizerSource{on: true, sum: sum}
}

// loadSummarizer reads the key now and, if that fails, keeps re-reading in
// the background until a read succeeds or stop is called. With
// summary.enabled false it reads nothing at all.
func loadSummarizer(cfg SummaryConfig) *summarizerSource {
	read := func() (*Summarizer, envLookup) {
		creds, how := lookupSummarizerCreds(cfg.APIKeyFile)
		if how != envFound {
			return nil, how
		}
		return newSummarizer(cfg, creds.options()...), envFound
	}
	return startSummarizerSource(cfg.Enabled, read, summarizerRetryDelays)
}

// startSummarizerSource is loadSummarizer with the read and delays injectable.
func startSummarizerSource(on bool, read func() (*Summarizer, envLookup), delays []time.Duration) *summarizerSource {
	s := &summarizerSource{on: on}
	if !on {
		return s
	}
	s.sum, s.how = read()
	if s.sum != nil {
		return s
	}
	s.arrivedc, s.stopc, s.done = make(chan struct{}), make(chan struct{}), make(chan struct{})
	teardownLogf("summaries: %s", s.offReason())
	go s.retry(read, delays)
	return s
}

func (s *summarizerSource) retry(read func() (*Summarizer, envLookup), delays []time.Duration) {
	defer close(s.done)
	type result struct {
		sum *Summarizer
		how envLookup
	}
	for i := 0; ; i++ {
		select {
		case <-s.stopc:
			return
		case <-time.After(delays[min(i, len(delays)-1)]):
		}
		// The read has its own goroutine so that stop need not wait out a
		// FIFO nobody is serving; the read ends by itself (envFileTimeout).
		ch := make(chan result, 1)
		go func() {
			sum, how := read()
			ch <- result{sum, how}
		}()
		var r result
		select {
		case <-s.stopc:
			return
		case r = <-ch:
		}
		prev := s.offReason()
		s.mu.Lock()
		s.sum, s.how = r.sum, r.how
		s.mu.Unlock()
		if r.sum != nil {
			teardownLogf("summaries: API key read; suggestions and the headline are on")
			close(s.arrivedc)
			return
		}
		if now := s.offReason(); now != prev {
			teardownLogf("summaries: %s", now)
		}
	}
}

// get is the summarizer, or nil while there is none. Nil-safe.
func (s *summarizerSource) get() *Summarizer {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sum
}

// enabled reports whether there is or may yet be a summarizer. Nil-safe.
func (s *summarizerSource) enabled() bool { return s != nil && s.on }

// arrived is closed when a summarizer that was missing at start arrives; nil,
// so never ready, when there was nothing to wait for. Nil-safe.
func (s *summarizerSource) arrived() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.arrivedc
}

// offReason is why there is no summarizer, or "" once there is one. It
// reaches the phone page, so it names no path. Nil-safe.
func (s *summarizerSource) offReason() string {
	if s == nil {
		return ""
	}
	if !s.on {
		return "turned off in the config (summary.enabled is false)"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.sum != nil:
		return ""
	case s.how == envUnreadable:
		return "couldn't read the API key yet (is 1Password locked?); retrying"
	}
	return "no API key found (looked for ANTHROPIC_API_KEY in the environment and the summary key file); still looking"
}

// stop ends the background re-reads. Nil-safe and idempotent.
func (s *summarizerSource) stop() {
	if s == nil || s.stopc == nil {
		return
	}
	s.stopOnce.Do(func() { close(s.stopc) })
	<-s.done
}
