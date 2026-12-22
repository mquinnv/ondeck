package main

import (
	"regexp"
	"strings"
	"time"
)

// noteVoiceDesk prefixes the note on a permit that voice may not answer.
const noteVoiceDesk = "needs the desk: "

// voicePrivileged lists the commands a voice-relayed answer must never
// approve. It is meant to grow: add a pattern and a short spoken reason.
// Database clients (psql, mysql, ...) are deliberately absent; writes
// through them are not privileged here.
var voicePrivileged = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`\bprisma\s+migrate\s+(?:deploy|dev|reset)\b`), "a database migration"},
	{regexp.MustCompile(`\balembic\s+(?:upgrade|downgrade)\b`), "a database migration"},
	{regexp.MustCompile(`\brails\s+db:migrate\b`), "a database migration"},
	{regexp.MustCompile(`\bhelm\s+(?:upgrade|install|uninstall|rollback)\b`), "a deploy"},
	{regexp.MustCompile(`\bkubectl\s+(?:rollout|delete|apply|scale|edit|patch|replace)\b`), "a deploy"},
	{regexp.MustCompile(`\bfly\s+deploy\b`), "a deploy"},
	{regexp.MustCompile(`\bgh\s+workflow\s+run\b`), "a deploy"},
	{regexp.MustCompile(`\b(?:terraform|tofu)\s+(?:apply|destroy)\b`), "an infrastructure apply"},
	{regexp.MustCompile(`\bgh\s+pr\s+merge\b`), "a merge"},
	// only a refspec naming main or master (bare or HEAD:main) counts
	{regexp.MustCompile(`\bgit\s+push\b[^\n]*[\s:](?:main|master)(?:\s|$)`), "a push to main"},
}

// privilegedCommand reports whether prompt holds a command voice must not
// approve, with a short spoken reason. A command line cut off with "…" is
// unreadable, so it counts as privileged too.
func privilegedCommand(prompt string) (reason string, ok bool) {
	for _, line := range strings.Split(prompt, "\n") {
		if strings.HasSuffix(strings.TrimSpace(line), "…") {
			return "a truncated command", true
		}
	}
	for _, p := range voicePrivileged {
		if p.re.MatchString(prompt) {
			return p.reason, true
		}
	}
	return "", false
}

// voiceDetail narrows d to what a voice answer may press: broad options go,
// and a permit for a privileged command becomes a desk-only detail.
func voiceDetail(d remoteDetail, dlg paneDialog) remoteDetail {
	opts := make([]remoteOption, 0, len(d.Options))
	for _, o := range d.Options {
		if !o.Broad {
			opts = append(opts, o)
		}
	}
	d.Options = opts
	if dlg.Kind != dialogPermit {
		return d
	}
	reason, ok := privilegedCommand(dlg.Prompt)
	if !ok {
		return d
	}
	d.Kind, d.Note = "desk", noteVoiceDesk+reason
	d.Options = []remoteOption{}
	// The episode start is not known here; the zero time still makes the
	// episode change with kind and body.
	d.Episode = remoteEpisode(time.Time{}, d.Kind, d.Body, nil)
	return d
}
