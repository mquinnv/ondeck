package main

import (
	"regexp"
	"strings"
	"time"
)

// noteVoiceDesk prefixes the note on a permit that voice may not answer.
const noteVoiceDesk = "needs the desk: "

// voiceOpts matches option tokens between a tool and its verb, each with an
// optional value: "-n beejax", "--context c", "-chdir=infra", "-C dir". A
// value never starts with "-", so "-u -f" is two flags.
const voiceOpts = `(?:\s+-{1,2}[^\s=]+(?:[ =][^-\s]\S*)?)*`

// voicePrivileged lists the commands a voice-relayed answer must never
// approve. It is meant to grow: add a pattern and a short spoken reason.
// Database clients (psql, mysql, ...) are deliberately absent; writes
// through them are not privileged here. git push is judged by
// pushPrivileged, from its refspecs.
var voicePrivileged = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`\bprisma\s+migrate\s+(?:deploy|dev|reset)\b`), "a database migration"},
	{regexp.MustCompile(`\balembic\s+(?:upgrade|downgrade)\b`), "a database migration"},
	{regexp.MustCompile(`\brails\s+db:migrate\b`), "a database migration"},
	{regexp.MustCompile(`\bhelm` + voiceOpts + `\s+(?:upgrade|install|uninstall|rollback)\b`), "a deploy"},
	{regexp.MustCompile(`\bkubectl` + voiceOpts + `\s+(?:rollout|delete|apply|scale|edit|patch|replace)\b`), "a deploy"},
	{regexp.MustCompile(`\bfly\s+deploy\b`), "a deploy"},
	{regexp.MustCompile(`\bgh` + voiceOpts + `\s+workflow` + voiceOpts + `\s+run\b`), "a deploy"},
	{regexp.MustCompile(`\b(?:terraform|tofu)` + voiceOpts + `\s+(?:apply|destroy)\b`), "an infrastructure apply"},
	{regexp.MustCompile(`\bgh` + voiceOpts + `\s+pr` + voiceOpts + `\s+merge\b`), "a merge"},
}

// gitPush finds a git push and captures its arguments, up to the end of the
// line or a shell separator.
var gitPush = regexp.MustCompile(`\bgit` + voiceOpts + `\s+push\b([^\n;&|]*)`)

// pushPrivileged judges one git push from its arguments. A refspec whose
// destination is main or master (bare, forced with +, HEAD:main,
// refs/heads/main, or :main to delete it) is a push to main. With no
// refspec, a bare HEAD or @, or --all/--mirror, the branch it lands on is
// not on screen, so it fails closed.
func pushPrivileged(args string) (string, bool) {
	var pos []string
	for _, a := range strings.Fields(args) {
		switch {
		case a == "--all" || a == "--mirror":
			return "a push that may go to main", true
		case strings.HasPrefix(a, "-"):
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) < 2 {
		return "a push that may go to main", true
	}
	for _, ref := range pos[1:] {
		dst := strings.TrimPrefix(ref, "+")
		if i := strings.LastIndex(dst, ":"); i >= 0 {
			dst = dst[i+1:]
		}
		switch strings.TrimPrefix(dst, "refs/heads/") {
		case "main", "master":
			return "a push to main", true
		case "HEAD", "@":
			return "a push that may go to main", true
		}
	}
	return "", false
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
	for _, m := range gitPush.FindAllStringSubmatch(prompt, -1) {
		if reason, ok := pushPrivileged(m[1]); ok {
			return reason, true
		}
	}
	return "", false
}

// voiceDetail narrows d to what a voice answer may press: broad options go,
// and a permit for a privileged command, or one where only No is left,
// becomes a desk-only detail. since is
// the session start of the waiting episode, as for the glasses path.
func voiceDetail(d remoteDetail, dlg paneDialog, since time.Time) remoteDetail {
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
	if !ok && len(opts) == 1 && opts[0].Label == "No" {
		// Yes was broad because the command is too long to show whole:
		// voice could only refuse it.
		reason, ok = "a long command", true
	}
	if !ok {
		return d
	}
	d.Kind, d.Note = "desk", noteVoiceDesk+reason
	d.Options = []remoteOption{}
	d.Episode = remoteEpisode(since, d.Kind, d.Body, nil)
	return d
}
