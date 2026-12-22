package main

import "time"

// voiceConductorOption marks the voice conductor's own session, so the voice
// cursor never offers it as something to answer.
const voiceConductorOption = "@claudemux_voice"

// voiceCursor is the voice routes' own place in the waiting queue, separate
// from the glasses' remoteCursor: skipping on one never moves the other. It
// also hides the conductor's own session and sessions found desk-only (only
// the desk can answer them) until their waiting episode moves. Pure state;
// the caller holds the lock.
type voiceCursor struct {
	remoteCursor
	desk map[string]time.Time // session name -> the Since it was found desk-only in
}

// pick is remoteCursor.pick over the sessions voice may offer.
func (c *voiceCursor) pick(sessions []swSession, now time.Time) (swSession, int, int, bool) {
	return c.remoteCursor.pick(c.offered(sessions), now)
}

// offered is sessions less the conductor itself and those found desk-only in
// their current waiting episode.
func (c *voiceCursor) offered(sessions []swSession) []swSession {
	out := make([]swSession, 0, len(sessions))
	for _, s := range sessions {
		if s.VoiceConductor {
			continue
		}
		if since, ok := c.desk[s.Name]; ok && since.Equal(s.Since) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// markDesk hides name until its waiting episode moves off since.
func (c *voiceCursor) markDesk(name string, since time.Time) {
	if c.desk == nil {
		c.desk = map[string]time.Time{}
	}
	c.desk[name] = since
}

// prune drops skips as remoteCursor does, and desk entries whose session left
// or whose Since moved.
func (c *voiceCursor) prune(s swSnapshot, now time.Time) {
	c.remoteCursor.prune(s, now)
	for name, since := range c.desk {
		if sess, ok := s.session(name); !ok || !sess.Since.Equal(since) {
			delete(c.desk, name)
		}
	}
}
