package main

import (
	"reflect"
	"strings"
	"testing"
)

func rcQ(op, text string) convoRec { return convoRec{QueueOp: op, QueueText: text} }

func TestParseEventQueueOp(t *testing.T) {
	ev, ok := parseEvent(`{"type":"queue-operation","operation":"enqueue","content":"hi"}`)
	if !ok {
		t.Fatal("parse failed")
	}
	if ev.QueueOp != "enqueue" || ev.QueueText != "hi" {
		t.Errorf("QueueOp = %q, QueueText = %q, want enqueue / hi", ev.QueueOp, ev.QueueText)
	}
}

func TestRemoteToolLabel(t *testing.T) {
	in := func(k string, v interface{}) map[string]interface{} { return map[string]interface{}{k: v} }
	long := strings.Repeat("x", 300)
	tests := []struct {
		name string
		u    ToolUse
		want string
	}{
		{"bash first line", ToolUse{Name: "Bash", Input: in("command", "echo a\necho SECRET")}, "echo a"},
		{"bash long", ToolUse{Name: "Bash", Input: in("command", long)}, strings.Repeat("x", 120)},
		{"edit", ToolUse{Name: "Edit", Input: in("file_path", "/a/b/main.tf")}, "main.tf"},
		{"read", ToolUse{Name: "Read", Input: in("file_path", "/a/b/r.go")}, "r.go"},
		{"write", ToolUse{Name: "Write", Input: in("file_path", "/a/b/w.go")}, "w.go"},
		{"notebook", ToolUse{Name: "NotebookEdit", Input: in("file_path", "/a/n.ipynb")}, "n.ipynb"},
		{"grep", ToolUse{Name: "Grep", Input: in("pattern", "foo.*")}, "foo.*"},
		{"glob", ToolUse{Name: "Glob", Input: in("pattern", "**/*.go")}, "**/*.go"},
		{"agent", ToolUse{Name: "Agent", Input: in("description", "Review X")}, "Review X"},
		{"task", ToolUse{Name: "Task", Input: in("description", "Review X")}, "Review X"},
		{"webfetch", ToolUse{Name: "WebFetch", Input: in("url", "https://example.com/x?y")}, "example.com"},
		{"websearch", ToolUse{Name: "WebSearch", Input: in("query", "q")}, "q"},
		{"unknown", ToolUse{Name: "Unknown", Input: map[string]interface{}{}}, ""},
		{"bash no command", ToolUse{Name: "Bash", Input: map[string]interface{}{}}, ""},
		{"nil input", ToolUse{Name: "Bash"}, ""},
		{"non-string", ToolUse{Name: "Bash", Input: in("command", 42)}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := remoteToolLabel(tc.u); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRemoteQueued(t *testing.T) {
	eq := func(t *testing.T, got, want []string) {
		t.Helper()
		if len(got) == 0 && len(want) == 0 {
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
	t.Run("enqueue dequeue remove", func(t *testing.T) {
		evs := []convoRec{rcQ("enqueue", "a"), rcQ("enqueue", "b")}
		eq(t, convoQueued(evs), []string{"a", "b"})
		evs = append(evs, rcQ("dequeue", ""))
		eq(t, convoQueued(evs), []string{"b"})
		evs = append(evs, rcQ("remove", "b"))
		eq(t, convoQueued(evs), nil)
	})
	t.Run("popAll", func(t *testing.T) {
		eq(t, convoQueued([]convoRec{rcQ("enqueue", "a"), rcQ("enqueue", "b"), rcQ("popAll", "a\nb")}), nil)
	})
	t.Run("dequeue on empty", func(t *testing.T) {
		eq(t, convoQueued([]convoRec{rcQ("dequeue", "")}), nil)
	})
	t.Run("harness skipped", func(t *testing.T) {
		eq(t, convoQueued([]convoRec{rcQ("enqueue", "<cross-session-message from=x>hi</cross-session-message>")}), nil)
	})
	t.Run("oldest ten", func(t *testing.T) {
		var evs []convoRec
		var want []string
		for i := 0; i < 12; i++ {
			m := string(rune('a' + i))
			evs = append(evs, rcQ("enqueue", m))
			if i < 10 {
				want = append(want, m)
			}
		}
		eq(t, convoQueued(evs), want)
	})
	t.Run("cap 500", func(t *testing.T) {
		got := convoQueued([]convoRec{rcQ("enqueue", strings.Repeat("z", 900))})
		if len(got) != 1 || len([]rune(got[0])) != 500 {
			t.Errorf("got %v items", len(got))
		}
	})
}

func TestRemoteQueuedHarnessKeepsAlignment(t *testing.T) {
	got := convoQueued([]convoRec{
		rcQ("enqueue", "<task-notification>x</task-notification>"),
		rcQ("enqueue", "also x"),
		rcQ("dequeue", ""),
	})
	if !reflect.DeepEqual(got, []string{"also x"}) {
		t.Errorf("got %v, want [also x]", got)
	}
}

// Real harness entries are removed with text that differs from what was
// enqueued (here an extra hop-chain attribute on enqueue). The remove must
// still take the harness entry out, so the next dequeue pops the human one.
func TestRemoteQueuedHarnessRemoveMismatch(t *testing.T) {
	base := []convoRec{
		rcQ("enqueue", `<cross-session-message from="x" hop-chain="a">hi</cross-session-message>`),
		rcQ("enqueue", "also x"),
		rcQ("remove", `<cross-session-message from="x">hi</cross-session-message>`),
	}
	if got := convoQueued(base); !reflect.DeepEqual(got, []string{"also x"}) {
		t.Errorf("human still pending: got %v, want [also x]", got)
	}
	if got := convoQueued(append(base, rcQ("dequeue", ""))); len(got) != 0 {
		t.Errorf("human delivered: got %v, want []", got)
	}
}

func TestRemoteQueueRemovePrefersSameTag(t *testing.T) {
	q := []string{"<task-notification>a</task-notification>", "<agent-message to=b>m</agent-message>", "h"}
	got := remoteQueueRemove(q, "<agent-message>m</agent-message>")
	want := []string{"<task-notification>a</task-notification>", "h"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("same tag: got %v, want %v", got, want)
	}
	got = remoteQueueRemove([]string{"<task-notification>a</task-notification>", "h"}, "<agent-message>m</agent-message>")
	if !reflect.DeepEqual(got, []string{"h"}) {
		t.Errorf("fallback to any harness entry: got %v, want [h]", got)
	}
	if got := remoteQueueRemove([]string{"h"}, "<x>y</x>"); !reflect.DeepEqual(got, []string{"h"}) {
		t.Errorf("no harness entry: got %v, want [h]", got)
	}
	if got := remoteQueueRemove([]string{"a", "b"}, "c"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("unmatched human remove: got %v, want [a b]", got)
	}
}
