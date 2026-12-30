package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Helpers that turn what the voice routes return into lines a text-to-speech
// voice reads naturally: numbers as words, names without hyphens.

var (
	onesWords = []string{"zero", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine",
		"ten", "eleven", "twelve", "thirteen", "fourteen", "fifteen", "sixteen", "seventeen", "eighteen", "nineteen"}
	tensWords = []string{"", "", "twenty", "thirty", "forty", "fifty", "sixty", "seventy", "eighty", "ninety"}

	digitRun = regexp.MustCompile(`\d+`)
	// prRef is a pull request reference: "#1306", "PR #1306" or "PR 1306".
	prRef = regexp.MustCompile(`(?i)\b(?:PRs? ?)?#(\d+)|\bPRs? (\d+)`)
)

// spokenBelow100 says n (0-99): "forty-two".
func spokenBelow100(n int) string {
	if n < 20 {
		return onesWords[n]
	}
	if n%10 == 0 {
		return tensWords[n/10]
	}
	return tensWords[n/10] + "-" + onesWords[n%10]
}

// spokenPair says the two-digit half of a year-style number: "oh six" for 06.
func spokenPair(n int) string {
	if n < 10 {
		return "oh " + onesWords[n]
	}
	return spokenBelow100(n)
}

// spokenNumber says a run of digits the way a person reads it aloud:
// "1306" is "thirteen oh six", "1320" "thirteen twenty", "42" "forty-two",
// "100" "one hundred", "2000" "two thousand". Anything that is not plain
// digits comes back unchanged. Numbers with a leading zero or more than four
// digits are read digit by digit.
func spokenNumber(s string) string {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return s
	}
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	if len(s) > 1 && s[0] == '0' || len(s) > 4 {
		words := make([]string, 0, len(s))
		for _, c := range s {
			words = append(words, onesWords[c-'0'])
		}
		return strings.Join(words, " ")
	}
	switch {
	case n < 100:
		return spokenBelow100(n)
	case n < 1000:
		if n%100 == 0 {
			return onesWords[n/100] + " hundred"
		}
		return onesWords[n/100] + " " + spokenPair(n%100)
	}
	if n%1000 == 0 {
		return onesWords[n/1000] + " thousand"
	}
	if n%100 == 0 {
		return spokenBelow100(n/100) + " hundred"
	}
	return spokenBelow100(n/100) + " " + spokenPair(n%100)
}

// spokenName says a session name: "ondeck-3" is "ondeck three".
func spokenName(name string) string {
	name = digitRun.ReplaceAllStringFunc(name, func(d string) string { return " " + spokenNumber(d) + " " })
	return strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == ' ' }), " ")
}

// spokenText one-lines s and speaks its pull request numbers: "PR #1306"
// becomes "PR thirteen oh six".
func spokenText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return prRef.ReplaceAllStringFunc(s, func(m string) string {
		sub := prRef.FindStringSubmatch(m)
		num := sub[1]
		if num == "" {
			num = sub[2]
		}
		return "PR " + spokenNumber(num)
	})
}

// renderBrief is the line-oriented text a voice session reads aloud. Every
// session waiting at the desk is listed each time, as a DESK line.
func renderBrief(v voiceNextView) string {
	var b strings.Builder
	d := v.Detail
	if d == nil {
		fmt.Fprintf(&b, "NOTHING WAITING, %d working, %d at the desk\n", v.Working, len(v.DeskWaiting))
		writeDeskLines(&b, v)
		return b.String()
	}
	fmt.Fprintf(&b, "SESSION %s (%s)\n", d.Session, spokenName(d.Session))
	fmt.Fprintf(&b, "HANDLE %s %s\n", d.Session, d.Episode)
	fmt.Fprintf(&b, "KIND %s\n", d.Kind)
	if v.Closing != "" {
		fmt.Fprintf(&b, "CLOSING %s\n", v.Closing)
	}
	fmt.Fprintf(&b, "ASKS %s\n", spokenText(d.Body))
	if v.Cut {
		b.WriteString("CUT the start is missing; read it all with look\n")
	}
	if d.Note != "" {
		fmt.Fprintf(&b, "NOTE %s\n", spokenText(d.Note))
	}
	for i, o := range d.Options {
		fmt.Fprintf(&b, "OPTION %s option %s: %s\n", o.ID, spokenNumber(fmt.Sprint(i+1)), spokenText(o.Label))
	}
	fmt.Fprintf(&b, "QUEUE %d of %d, %d working\n", v.Queue.Pos, v.Queue.Total, v.Working)
	writeDeskLines(&b, v)
	return b.String()
}

// writeDeskLines lists the sessions waiting at the desk.
func writeDeskLines(b *strings.Builder, v voiceNextView) {
	for _, m := range v.DeskWaiting {
		fmt.Fprintln(b, deskLine(m))
	}
}

// deskLine is one session waiting at the desk: "DESK remix-6 (remix six): note".
func deskLine(m voiceDeskWaiting) string {
	return fmt.Sprintf("DESK %s (%s): %s", m.Session, spokenName(m.Session), spokenText(m.Note))
}

// spokenState says a published state (statePublishValue's format) in words:
// "Background:1" is "idle, one background task running". A value it does not
// know comes back unchanged, so a new state reads raw rather than vanishing.
func spokenState(raw string) string {
	kind, arg, _ := strings.Cut(raw, ":")
	count := func(one, many string) string {
		if arg == "1" {
			return "one " + one
		}
		return spokenNumber(arg) + " " + many
	}
	switch kind {
	case "":
		return "unknown"
	case "Idle", "Thinking", "Compacting":
		return strings.ToLower(kind)
	case "Awaiting":
		return "waiting on a permission prompt"
	case "Asking":
		return "asking a question"
	case "Error":
		return "stopped on an error"
	case "Starting":
		return "starting up"
	case "Tool":
		if arg == "" {
			return "running a tool"
		}
		return "running " + arg
	case "Background":
		if arg == "0" || arg == "" {
			return "idle"
		}
		return "idle, " + count("background task", "background tasks") + " running"
	case "Unsure":
		if arg == "0" || arg == "" {
			return "probably idle"
		}
		return "probably idle, " + count("background task", "background tasks") + " may be running"
	case "Blocked":
		return "blocked on " + arg + ", needs the desk"
	case "Limited":
		if secs, err := strconv.ParseInt(arg, 10, 64); err == nil {
			return "at its usage limit until " + time.Unix(secs, 0).Local().Format("3:04 PM")
		}
		return "at its usage limit"
	}
	return raw
}
