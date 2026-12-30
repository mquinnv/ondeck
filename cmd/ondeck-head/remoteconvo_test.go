package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseConvoLine(t *testing.T) {
	asst := func(blocks string) string {
		return `{"type":"assistant","message":{"content":[` + blocks + `]}}`
	}
	prompt := func(text, from string) []convoItem {
		return []convoItem{{ID: "7-0", Kind: "prompt", Text: text, From: from}}
	}
	// aside is a prompt that began no turn.
	aside := func(text, from string) []convoItem {
		items := prompt(text, from)
		items[0].Aside = true
		return items
	}
	ended := func(stop, blocks string) string {
		return `{"type":"assistant","message":{"stop_reason":"` + stop + `","content":[` + blocks + `]}}`
	}
	endMark := convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "end"}}}
	peer := `"origin":{"kind":"peer","name":"sess","fromMode":"prompting","body":"do the thing"}`
	huge := strings.Repeat("x", convoTextRunes+5)
	hugeJSON, _ := json.Marshal(huge)
	rows := []struct {
		name string
		line string
		want convoRec
		ok   bool
	}{
		{"sidechain", `{"type":"user","isSidechain":true,"message":{"content":"hi"}}`, convoRec{}, false},
		{"not json", `{"type":`, convoRec{}, false},
		{"user string", `{"type":"user","message":{"content":"hello"}}`, convoRec{Off: 7, Items: prompt("hello", "")}, true},
		{"slash command", `{"type":"user","message":{"content":"<command-message>x</command-message><command-name>/review</command-name><command-args>pr 4</command-args>"}}`,
			convoRec{Off: 7, Items: prompt("/review pr 4", "")}, true},
		{"user blocks", `{"type":"user","message":{"content":[{"type":"text","text":"a"},{"type":"text","text":"b"},{"type":"image","source":{}}]}}`,
			convoRec{Off: 7, Items: prompt("a\nb [image]", "")}, true},
		{"image already named", `{"type":"user","message":{"content":[{"type":"text","text":"see [Image #1]"},{"type":"image"}]}}`,
			convoRec{Off: 7, Items: prompt("see [Image #1]", "")}, true},
		{"image only", `{"type":"user","message":{"content":[{"type":"image"}]}}`, convoRec{Off: 7, Items: prompt("[image]", "")}, true},
		{"meta", `{"type":"user","isMeta":true,"message":{"content":"caveat"}}`, convoRec{}, false},
		{"compact summary", `{"type":"user","isCompactSummary":true,"message":{"content":"summary"}}`, convoRec{}, false},
		{"harness text", `{"type":"user","message":{"content":"<task-notification>x</task-notification>"}}`, convoRec{}, false},
		{"interrupt", `{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`, endMark, true},
		{"interrupt beside a result", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"},{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`,
			convoRec{Off: 7, Items: endMark.Items, Resolved: []string{"t1"}}, true},
		{"interrupt, meta", `{"type":"user","isMeta":true,"message":{"content":"[Request interrupted by user]"}}`, convoRec{}, false},
		{"command Claude Code answers", `{"type":"user","message":{"content":"<command-name>/color</command-name><command-args>red</command-args>"}}`,
			convoRec{Off: 7, Items: aside("/color red", "")}, true},
		{"peer brief", `{"type":"user","isMeta":true,` + peer + `,"message":{"content":"<x>"}}`,
			convoRec{Off: 7, Items: prompt("do the thing", "sess")}, true},
		{"peer brief unnamed", `{"type":"user","isMeta":true,"origin":{"kind":"peer","fromMode":"prompting","body":"b"},"message":{"content":"<x>"}}`,
			convoRec{Off: 7, Items: prompt("b", "another session")}, true},
		{"peer handback", `{"type":"user","isMeta":true,"origin":{"kind":"peer","fromMode":"prompting","handback":true,"body":"b"},"message":{"content":"<x>"}}`, convoRec{}, false},
		{"peer blank body", `{"type":"user","isMeta":true,"origin":{"kind":"peer","fromMode":"prompting","body":"  "},"message":{"content":"<x>"}}`, convoRec{}, false},
		{"peer wrong mode", `{"type":"user","isMeta":true,"origin":{"kind":"peer","fromMode":"other","body":"b"},"message":{"content":"<x>"}}`, convoRec{}, false},
		{"attachment string", `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"later"}}`,
			convoRec{Off: 7, Items: aside("later", ""), queued: true}, true},
		{"attachment blocks", `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":[{"type":"text","text":"p"},{"type":"image"}]}}`,
			convoRec{Off: 7, Items: aside("p [image]", ""), queued: true}, true},
		{"attachment peer", `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"<x>","isMeta":true,"origin":{"kind":"peer","name":"n","fromMode":"prompting","body":"brief"}}}`,
			convoRec{Off: 7, Items: aside("brief", "n"), queued: true}, true},
		{"attachment meta", `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"x","isMeta":true}}`, convoRec{}, false},
		{"attachment harness", `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"<task-notification>x"}}`, convoRec{}, false},
		{"attachment other type", `{"type":"attachment","attachment":{"type":"hook_success","commandMode":"prompt","prompt":"x"}}`, convoRec{}, false},
		{"attachment other mode", `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"bash","prompt":"x"}}`, convoRec{}, false},
		{"assistant blocks", asst(`{"type":"thinking","thinking":"hm"},{"type":"text","text":"  "},{"type":"text","text":"ok"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls -la\nmore"}}`),
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "ok"}, {ID: "7-1", Kind: "tool", Tool: "Bash", Text: "ls -la"}}}, true},
		{"reply's last words", `{"type":"assistant","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"a"},{"type":"text","text":"b"}]}}`,
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "a"}, {ID: "7-1", Kind: "text", Text: "b", End: true}}}, true},
		{"API error", `{"type":"assistant","isApiErrorMessage":true,"message":{"stop_reason":"stop_sequence","content":[{"type":"text","text":"API Error: 500"}]}}`,
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "API Error: 500", End: true}}}, true},
		{"a subagent's last words", `{"type":"assistant","isSidechain":true,"message":{"stop_reason":"end_turn","content":[{"type":"text","text":"a"}]}}`, convoRec{}, false},
		{"thinking after the last words", ended("end_turn", `{"type":"text","text":"a"},{"type":"thinking","thinking":"hm"}`),
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "a", End: true}}}, true},
		// Its words are in the next record, or Claude Code asks for them.
		{"thinking alone at the end", ended("end_turn", `{"type":"thinking","thinking":"hm"}`), convoRec{}, false},
		{"blank words at the end", ended("end_turn", `{"type":"text","text":" "}`), endMark, true},
		{"out of tokens", ended("max_tokens", `{"type":"text","text":"a"}`),
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "a", End: true, Short: true}}}, true},
		{"out of context", ended("model_context_window_exceeded", `{"type":"text","text":"a"}`),
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "a", End: true, Short: true}}}, true},
		{"words before a tool", `{"type":"assistant","message":{"stop_reason":"tool_use","content":[{"type":"text","text":"a"}]}}`,
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "a"}}}, true},
		{"words before a pause", `{"type":"assistant","message":{"stop_reason":"pause_turn","content":[{"type":"text","text":"a"}]}}`,
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: "a"}}}, true},
		{"assistant thinking only", asst(`{"type":"thinking","thinking":"hm"}`), convoRec{}, false},
		{"question call", asst(`{"type":"tool_use","id":"q1","name":"AskUserQuestion","input":{"questions":[{"question":"Which?","options":[]},{"question":"Why?","options":[{"label":"x"}]}]}}`),
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "question", ToolID: "q1", QA: []convoQA{{Question: "Which?"}, {Question: "Why?"}}}}}, true},
		{"plan call", asst(`{"type":"tool_use","id":"p1","name":"ExitPlanMode","input":{"plan":"step one"}}`),
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "plan", ToolID: "p1", Text: "step one"}}}, true},
		{"empty plan kept", asst(`{"type":"tool_use","id":"p2","name":"ExitPlanMode","input":{}}`),
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "plan", ToolID: "p2"}}}, true},
		{"text capped", `{"type":"assistant","message":{"content":[{"type":"text","text":` + string(hugeJSON) + `}]}}`,
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "text", Text: huge[:convoTextRunes], Cut: true}}}, true},
		{"tool result", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"},{"type":"tool_result","tool_use_id":"t2"}]},"toolUseResult":"plain string"}`,
			convoRec{Off: 7, Resolved: []string{"t1", "t2"}}, true},
		{"tool result array", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]},"toolUseResult":[{"a":1}]}`,
			convoRec{Off: 7, Resolved: []string{"t1"}}, true},
		{"answer", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q1"}]},"toolUseResult":{"questions":[{"question":"Why?","options":[{"label":"x"}]},{"question":"Which?","options":[{"label":"x"}]}],"answers":{"Which?":"A","Why?":"because"}}}`,
			convoRec{Off: 7, Resolved: []string{"q1"}, Items: []convoItem{{ID: "7-0", Kind: "question", ToolID: "q1",
				QA: []convoQA{{Question: "Why?", Answer: "because"}, {Question: "Which?", Answer: "A"}}}}}, true},
		{"multi-select answer", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q1"}]},"toolUseResult":{"questions":[{"question":"Which?","options":[{"label":"A"},{"label":"B"}]}],"answers":{"Which?":["A","B"]}}}`,
			convoRec{Off: 7, Resolved: []string{"q1"}, Items: []convoItem{{ID: "7-0", Kind: "question", ToolID: "q1",
				QA: []convoQA{{Question: "Which?", Answer: "A, B"}}}}}, true},
		{"answers, questions without options", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]},"toolUseResult":{"questions":[{"question":"Which?"}],"answers":{"Which?":"secret"}}}`,
			convoRec{Off: 7, Resolved: []string{"t1"}}, true},
		{"answers without questions", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1"}]},"toolUseResult":{"answers":{"DB_PASSWORD":"x"}}}`,
			convoRec{Off: 7, Resolved: []string{"t1"}}, true},
		{"answer to no question asked", `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q1"}]},"toolUseResult":{"questions":[{"question":"Which?","options":[{"label":"x"}]}],"answers":{"Which?":"A","DB_PASSWORD":"x"}}}`,
			convoRec{Off: 7, Resolved: []string{"q1"}, Items: []convoItem{{ID: "7-0", Kind: "question", ToolID: "q1", QA: []convoQA{{Question: "Which?", Answer: "A"}}}}}, true},
		{"compact boundary", `{"type":"system","subtype":"compact_boundary","content":"Conversation compacted"}`,
			convoRec{Off: 7, Items: []convoItem{{ID: "7-0", Kind: "divider", Text: "Conversation compacted"}}}, true},
		{"local command", `{"type":"system","subtype":"local_command","content":"<command-name>/color</command-name><command-args>red</command-args>"}`,
			convoRec{Off: 7, Items: aside("/color red", "")}, true},
		{"local command, no name", `{"type":"system","subtype":"local_command","content":"<command-name></command-name><command-args>red</command-args>"}`, convoRec{}, false},
		{"local command output", `{"type":"system","subtype":"local_command","content":"<local-command-stdout>x</local-command-stdout>"}`, convoRec{}, false},
		{"system other", `{"type":"system","subtype":"informational","content":"x"}`, convoRec{}, false},
		{"queue op", `{"type":"queue-operation","operation":"enqueue","content":"hi"}`, convoRec{Off: 7, QueueOp: "enqueue", QueueText: "hi"}, true},
		{"api request blob", `{"type":"api-request-blob","message":{"content":"x"}}`, convoRec{}, false},
		{"last prompt", `{"type":"last-prompt","lastPrompt":"x"}`, convoRec{}, false},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got, ok := parseConvoLine([]byte(r.line), 7)
			if ok != r.ok || !reflect.DeepEqual(got, r.want) {
				t.Fatalf("got %v %+v\nwant %v %+v", ok, got, r.ok, r.want)
			}
		})
	}
}

func TestConvoNeverCarriesToolResults(t *testing.T) {
	line := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"SECRET=hunter2"}]},"toolUseResult":{"stdout":"SECRET=hunter2"}}`
	rec, ok := parseConvoLine([]byte(line), 10)
	b, _ := json.Marshal(rec)
	if !ok || len(rec.Items) != 0 || !slices.Equal(rec.Resolved, []string{"t1"}) || bytes.Contains(b, []byte("hunter2")) {
		t.Fatalf("got %v %s", ok, b)
	}
}

func mustConvo(t *testing.T, off int64, line string) convoRec {
	t.Helper()
	rec, ok := parseConvoLine([]byte(line), off)
	if !ok {
		t.Fatalf("no record for %s", line)
	}
	return rec
}

const (
	convoAskLine = `{"type":"assistant","message":{"content":[{"type":"text","text":"asking"},{"type":"tool_use","id":"q1","name":"AskUserQuestion","input":{"questions":[{"question":"Which?","options":[{"label":"x"}]}]}}]}}`
	convoAnsLine = `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q1"}]},"toolUseResult":{"questions":[{"question":"Which?","options":[{"label":"x"}]}],"answers":{"Which?":"A"}}}`
)

func TestConvoItemsJoinsAnswer(t *testing.T) {
	recs := []convoRec{mustConvo(t, 0, convoAskLine), mustConvo(t, 1, `{"type":"assistant","message":{"content":[{"type":"text","text":"waiting"}]}}`), mustConvo(t, 2, convoAnsLine)}
	got := convoItems(recs)
	want := []convoItem{
		{ID: "0-0", Kind: "text", Text: "asking"},
		{ID: "0-1", Kind: "question", ToolID: "q1", QA: []convoQA{{Question: "Which?", Answer: "A"}}},
		{ID: "1-0", Kind: "text", Text: "waiting"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	alone := convoItems(recs[2:])
	if len(alone) != 1 || alone[0].ID != "2-0" || alone[0].QA[0].Answer != "A" {
		t.Fatalf("standalone answer: %+v", alone)
	}
	// An empty answer is an answer.
	empty := mustConvo(t, 2, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"q1"}]},"toolUseResult":{"questions":[{"question":"Which?","options":[{"label":"x"}]},{"question":"Why?","options":[{"label":"x"}]}],"answers":{"Which?":"","Why?":"so"}}}`)
	got = convoItems([]convoRec{recs[0], empty})
	if len(got) != 2 || !reflect.DeepEqual(got[1], convoItem{ID: "0-1", Kind: "question", ToolID: "q1", QA: []convoQA{{Question: "Which?"}, {Question: "Why?", Answer: "so"}}}) {
		t.Fatalf("empty first answer: %+v", got)
	}
	// The call written again does not take the answers back.
	got = convoItems([]convoRec{recs[0], recs[2], mustConvo(t, 3, convoAskLine)})
	if n := len(got); n != 3 || got[1].QA[0].Answer != "A" {
		t.Fatalf("repeated call: %+v", got)
	}
}

func TestConvoOpen(t *testing.T) {
	ask := mustConvo(t, 0, convoAskLine)
	plan := mustConvo(t, 1, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"p1","name":"ExitPlanMode","input":{"plan":"x"}},{"type":"tool_use","id":"b1","name":"Bash","input":{}}]}}`)
	if got := convoOpen([]convoRec{ask, plan}); !slices.Equal(got, []string{"q1", "p1"}) {
		t.Fatalf("both open: %v", got)
	}
	ans := mustConvo(t, 2, convoAnsLine)
	if got := convoOpen([]convoRec{ask, plan, ans}); !slices.Equal(got, []string{"p1"}) {
		t.Fatalf("question answered: %v", got)
	}
	rej := mustConvo(t, 3, `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"p1","is_error":true,"content":"no"}]}}`)
	if got := convoOpen([]convoRec{ask, plan, ans, rej}); len(got) != 0 {
		t.Fatalf("plan rejected: %v", got)
	}
}

func TestConvoLastText(t *testing.T) {
	recs := []convoRec{
		mustConvo(t, 0, `{"type":"assistant","message":{"content":[{"type":"text","text":"one"}]}}`),
		mustConvo(t, 1, `{"type":"assistant","message":{"content":[{"type":"text","text":"two"},{"type":"tool_use","id":"t","name":"Bash","input":{}}]}}`),
	}
	if got, _ := convoLastText(recs); got != "two" {
		t.Fatalf("got %q", got)
	}
	if got, _ := convoLastText(nil); got != "" {
		t.Fatalf("got %q", got)
	}
}

func TestConvoQueuedDelivery(t *testing.T) {
	enq := mustConvo(t, 0, `{"type":"queue-operation","operation":"enqueue","content":"run tests"}`)
	rm := mustConvo(t, 1, `{"type":"queue-operation","operation":"remove","content":"run tests"}`)
	att := mustConvo(t, 2, `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"run tests"}}`)
	recs := []convoRec{enq, rm, att}
	if got := convoQueued(recs); len(got) != 0 {
		t.Fatalf("queued: %v", got)
	}
	items := convoItems(recs)
	if len(items) != 1 || items[0].Kind != "prompt" || items[0].Text != "run tests" {
		t.Fatalf("items: %+v", items)
	}
	turn := mustConvo(t, 3, `{"type":"user","message":{"content":"run tests"}}`)
	if got := convoItems(append(recs[:3:3], turn)); len(got) != 1 {
		t.Fatalf("turn after attachment: %+v", got)
	}
	if got := convoItems([]convoRec{turn, att}); len(got) != 1 {
		t.Fatalf("turn before attachment: %+v", got)
	}
	reply := mustConvo(t, 4, `{"type":"assistant","message":{"content":[{"type":"text","text":"ok"}]}}`)
	if got := convoItems([]convoRec{att, reply, turn}); len(got) != 3 {
		t.Fatalf("an item between keeps both: %+v", got)
	}
	if got := convoItems([]convoRec{turn, mustConvo(t, 5, `{"type":"user","message":{"content":"run tests"}}`)}); len(got) != 2 {
		t.Fatalf("two plain turns stay two: %+v", got)
	}
	att2 := mustConvo(t, 6, `{"type":"attachment","attachment":{"type":"queued_command","commandMode":"prompt","prompt":"run tests"}}`)
	if got := convoItems([]convoRec{att, att2}); len(got) != 2 {
		t.Fatalf("two queued deliveries stay two: %+v", got)
	}
}
