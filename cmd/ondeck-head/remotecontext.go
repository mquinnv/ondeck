package main

import (
	"net/url"
	"path/filepath"
	"strings"
)

// What the conversation view (remoteconvo.go) shows beside the messages
// themselves: a tool call's one-line label, and the messages still queued.
const (
	remoteToolLabelRunes = 120
	remoteQueuedRunes    = 500
	remoteQueuedMax      = 10
)

// remoteToolLabel is the one-line detail a tool chip shows beside the tool
// name; empty when the tool has no useful one or its input is not shaped as
// expected.
func remoteToolLabel(u ToolUse) string {
	str := func(key string) string {
		s, _ := u.Input[key].(string)
		return s
	}
	var label string
	switch u.Name {
	case "Bash":
		label = strings.TrimSpace(str("command"))
		if i := strings.IndexAny(label, "\r\n"); i >= 0 {
			label = label[:i]
		}
	case "Edit", "Write", "Read", "NotebookEdit":
		if p := str("file_path"); p != "" {
			label = filepath.Base(p)
		}
	case "Grep", "Glob":
		label = str("pattern")
	case "Agent", "Task":
		label = str("description")
	case "WebFetch":
		if pu, err := url.Parse(str("url")); err == nil {
			label = pu.Hostname()
		}
	case "WebSearch":
		label = str("query")
	}
	label = strings.Join(strings.Fields(label), " ")
	if r := []rune(label); len(r) > remoteToolLabelRunes {
		label = string(r[:remoteToolLabelRunes])
	}
	return label
}

// convoQueued replays queue-operation records into the messages still waiting
// in Claude Code's queue, oldest first, at most remoteQueuedMax of them. A
// dequeue on an empty list is a no-op. Harness traffic (content empty or
// starting with "<": task notifications, agent and cross-session messages) is
// not the user's message: it is replayed, so dequeues stay aligned, and only
// filtered out of the result.
func convoQueued(recs []convoRec) []string {
	var q []string
	for _, e := range recs {
		switch e.QueueOp {
		case "enqueue":
			// Harness entries are enqueued too, so later dequeues (which
			// pop the front) stay aligned; they are filtered at output.
			q = append(q, strings.TrimSpace(e.QueueText))
		case "dequeue":
			if len(q) > 0 {
				q = q[1:]
			}
		case "remove":
			q = remoteQueueRemove(q, strings.TrimSpace(e.QueueText))
		case "popAll":
			q = nil
		}
	}
	var human []string
	for _, s := range q {
		if s != "" && !strings.HasPrefix(s, "<") {
			human = append(human, s)
		}
	}
	if len(human) > remoteQueuedMax {
		human = human[:remoteQueuedMax]
	}
	for i, s := range human {
		if r := []rune(s); len(r) > remoteQueuedRunes {
			human[i] = string(r[:remoteQueuedRunes])
		}
	}
	return human
}

// remoteQueueRemove drops text from q: the exact entry if there is one.
// Otherwise, for harness text (starting with "<"), whose remove record can
// differ from its enqueue record (an extra attribute on enqueue), it drops
// the first pending harness entry, preferring one with the same leading tag
// name. Leaving it in place would let the next dequeue pop a human message
// instead, keeping a delivered message listed as queued.
func remoteQueueRemove(q []string, text string) []string {
	drop := func(i int) []string { return append(q[:i:i], q[i+1:]...) }
	for i, s := range q {
		if s == text {
			return drop(i)
		}
	}
	if !strings.HasPrefix(text, "<") {
		return q
	}
	tag, first := remoteLeadingTag(text), -1
	for i, s := range q {
		if !strings.HasPrefix(s, "<") {
			continue
		}
		if remoteLeadingTag(s) == tag {
			return drop(i)
		}
		if first < 0 {
			first = i
		}
	}
	if first >= 0 {
		return drop(first)
	}
	return q
}

// remoteLeadingTag is the element name s opens with ("task-notification" for
// "<task-notification>..."); s must start with "<".
func remoteLeadingTag(s string) string {
	s = s[1:]
	if i := strings.IndexAny(s, " \t\r\n>/"); i >= 0 {
		s = s[:i]
	}
	return s
}
