package main

import "time"

const (
	// voiceConductorOption marks the voice conductor's own session, so the
	// voice cursor never offers it as something to answer.
	voiceConductorOption = "@claudemux_voice"
	// voiceDeskOption records that voice set a session's priority mark
	// because only the desk can answer it: its value is the Since of the
	// waiting episode it was set in (RFC 3339, nanoseconds). Voice clears the
	// mark and the option once that episode moves; a priority mark without
	// this option is the user's own.
	voiceDeskOption = "@claudemux_voice_desk"
)

// voiceDeskWaiting is a session voice passed over because only the desk can
// answer it, still waiting in the episode it was found in.
type voiceDeskWaiting struct {
	Session string `json:"session"`
	Title   string `json:"title"`
	Note    string `json:"note"`
	Episode string `json:"episode"`
}

// voiceDeskEntry is one desk-only session: the Since it was found desk-only
// in, and what to report about it.
type voiceDeskEntry struct {
	since time.Time
	desk  voiceDeskWaiting
}

// voiceCursor is the voice routes' own place in the waiting queue, separate
// from the glasses' remoteCursor: skipping on one never moves the other. It
// also hides the conductor's own session and sessions found desk-only (only
// the desk can answer them) until their waiting episode moves. Pure state;
// the caller holds the lock.
type voiceCursor struct {
	remoteCursor
	desk map[string]voiceDeskEntry // session name -> the episode it was found desk-only in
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
		if e, ok := c.desk[s.Name]; ok && e.since.Equal(s.Since) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// markDesk hides d's session until its waiting episode moves off since.
func (c *voiceCursor) markDesk(d remoteDetail, since time.Time) {
	if c.desk == nil {
		c.desk = map[string]voiceDeskEntry{}
	}
	c.desk[d.Session] = voiceDeskEntry{since: since, desk: voiceDeskWaiting{
		Session: d.Session, Title: d.Title, Note: d.Note, Episode: d.Episode,
	}}
}

// deskWaiting lists, in sessions' order, every session hidden as desk-only
// that is still waiting in the episode it was found in. Never nil.
func (c *voiceCursor) deskWaiting(sessions []swSession) []voiceDeskWaiting {
	out := []voiceDeskWaiting{}
	for _, s := range sessions {
		if e, ok := c.desk[s.Name]; ok && e.since.Equal(s.Since) && isWaiting(s.State) {
			out = append(out, e.desk)
		}
	}
	return out
}

// prune drops skips as remoteCursor does, and desk entries whose session left,
// stopped waiting or whose Since moved.
func (c *voiceCursor) prune(s swSnapshot, now time.Time) {
	c.remoteCursor.prune(s, now)
	for name, e := range c.desk {
		if sess, ok := s.session(name); !ok || !isWaiting(sess.State) || !sess.Since.Equal(e.since) {
			delete(c.desk, name)
		}
	}
}
