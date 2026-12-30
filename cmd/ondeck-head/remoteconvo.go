package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The remote's conversation view: a transcript read as display items. Only
// built item text is produced here — never raw JSON and never tool results,
// which can hold file contents and secrets. The one exception is the answers in
// a tool result shaped like AskUserQuestion's (questions that each carry
// options, and answers keyed by them). The tool's name is not checked, since
// its call may be outside the records read.

// convoTextRunes caps the Text of a prompt, text or plan item. The head is
// kept and Cut is set.
const convoTextRunes = 50_000

type convoItem struct {
	ID     string    `json:"id"`   // "<byte offset where the line starts>-<n>", n counting the line's items from 0; ids sort by position when the numeric prefix is compared
	Kind   string    `json:"kind"` // prompt | text | tool | question | plan | divider | end (convoEnd)
	Text   string    `json:"text,omitempty"`
	Tool   string    `json:"tool,omitempty"`    // kind tool: the tool's name
	ToolID string    `json:"tool_id,omitempty"` // question and plan: the call's id
	From   string    `json:"from,omitempty"`    // prompt: the session a brief came from
	QA     []convoQA `json:"qa,omitempty"`      // kind question
	Cut    bool      `json:"cut,omitempty"`     // Text was capped
	Phone  bool      `json:"phone,omitempty"`   // prompt: sent from the phone's conductor screen (phoneMark, not in Text)
	End    bool      `json:"end,omitempty"`     // text: the last words of a turn, so what follows is another turn's
	Short  bool      `json:"short,omitempty"`   // text: with End, the model ran out of room and the words stop short
	Aside  bool      `json:"aside,omitempty"`   // prompt: began no turn. A running one took it, or Claude Code answered it itself
}

// convoEnd is the kind of an item that is not shown: a turn ended here without
// last words that could carry End, as when he interrupted it.
const convoEnd = "end"

const convoInterrupted = "[Request interrupted by user"

type convoQA struct {
	Question string `json:"question"`
	Answer   string `json:"answer,omitempty"`
}

// convoRec is what one transcript line contributes. A line that contributes
// nothing gives no record.
type convoRec struct {
	Off                int64
	Items              []convoItem
	Resolved           []string // tool_use ids this line carries a result for (all tools)
	QueueOp, QueueText string
	// queued marks a record read from a queued_command attachment: the
	// delivery of a message that was waiting in the queue. convoItems uses it
	// to drop the twin the user turn can leave beside it.
	queued bool
}

// convoCap keeps the head of text when it passes convoTextRunes.
func convoCap(text string) (string, bool) {
	if r := []rune(text); len(r) > convoTextRunes {
		return string(r[:convoTextRunes]), true
	}
	return text, false
}

func convoPrompt(text, from string) convoItem {
	text, cut := convoCap(text)
	return convoItem{Kind: "prompt", Text: text, From: from, Cut: cut}
}

// convoUserText is the text a user turn or queued prompt shows: a bare
// string, or a block list whose text blocks are joined with a newline and
// whose images show as " [image]" unless the text already names them.
func convoUserText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return cleanCommandText(s)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var texts []string
	images := 0
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if b.Text != "" {
				texts = append(texts, cleanCommandText(b.Text))
			}
		case "image":
			images++
		}
	}
	text := strings.Join(texts, "\n")
	if !strings.Contains(text, "[Image #") {
		text += strings.Repeat(" [image]", images)
	}
	return strings.TrimSpace(text)
}

type convoOrigin struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	FromMode string `json:"fromMode"`
	Handback bool   `json:"handback"`
	Body     string `json:"body"`
}

// convoUserItem is the prompt a user turn (or a queued prompt) shows, if any.
func convoUserItem(content json.RawMessage, isMeta, isCompact bool, o convoOrigin) (convoItem, bool) {
	if isMeta && o.Kind == "peer" && o.FromMode == "prompting" && !o.Handback && strings.TrimSpace(o.Body) != "" {
		from := o.Name
		if from == "" {
			from = "another session"
		}
		return convoPrompt(o.Body, from), true
	}
	if isMeta || isCompact {
		return convoItem{}, false
	}
	text := convoUserText(content)
	if text == "" || strings.HasPrefix(text, "<") || strings.HasPrefix(text, convoInterrupted) {
		return convoItem{}, false
	}
	// Only a message he sent: what another session wrote may start with the
	// mark too.
	phone := false
	if o.Kind == "" || o.Kind == "human" {
		text, phone = strings.CutPrefix(text, phoneMark)
	}
	it := convoPrompt(text, "")
	it.Phone = phone
	it.Aside = !phone && clientOnlyCommand(text)
	return it, true
}

// parseConvoLine reads one transcript line. The second result is false when
// the line contributes nothing, which includes a line that is not JSON.
func parseConvoLine(line []byte, off int64) (convoRec, bool) {
	var raw struct {
		Type        string          `json:"type"`
		Subtype     string          `json:"subtype"`
		IsMeta      bool            `json:"isMeta"`
		IsSidechain bool            `json:"isSidechain"`
		IsCompact   bool            `json:"isCompactSummary"`
		Message     json.RawMessage `json:"message"`
		Content     json.RawMessage `json:"content"`   // top level; queue-operation and system
		Operation   string          `json:"operation"` // queue-operation only
		Origin      convoOrigin     `json:"origin"`
		Attachment  struct {
			Type        string          `json:"type"`
			CommandMode string          `json:"commandMode"`
			Prompt      json.RawMessage `json:"prompt"`
			IsMeta      bool            `json:"isMeta"`
			Origin      convoOrigin     `json:"origin"`
		} `json:"attachment"`
		ToolUseResult json.RawMessage `json:"toolUseResult"`
	}
	if json.Unmarshal(line, &raw) != nil || raw.IsSidechain {
		return convoRec{}, false
	}
	rec := convoRec{Off: off}
	switch raw.Type {
	case "queue-operation":
		if raw.Operation == "" {
			return convoRec{}, false
		}
		rec.QueueOp, rec.QueueText = raw.Operation, flattenText(raw.Content)
		return rec, true
	case "attachment":
		a := raw.Attachment
		if a.Type != "queued_command" || a.CommandMode != "prompt" {
			return convoRec{}, false
		}
		it, ok := convoUserItem(a.Prompt, a.IsMeta, false, a.Origin)
		if !ok {
			return convoRec{}, false
		}
		// Claude Code writes this one when a running turn takes the message.
		it.Aside = true
		rec.Items, rec.queued = []convoItem{it}, true
	case "system":
		var content string
		_ = json.Unmarshal(raw.Content, &content)
		switch {
		case raw.Subtype == "compact_boundary":
			rec.Items = []convoItem{{Kind: "divider", Text: "Conversation compacted"}}
		case raw.Subtype == "local_command":
			if m := commandNameRe.FindStringSubmatch(content); m == nil || strings.TrimSpace(m[1]) == "" {
				return convoRec{}, false
			}
			it := convoPrompt(cleanCommandText(content), "")
			it.Aside = true
			rec.Items = []convoItem{it}
		default:
			return convoRec{}, false
		}
	case "assistant":
		rec.Items = convoAssistantItems(raw.Message)
	case "user":
		var msg struct {
			Content json.RawMessage `json:"content"`
		}
		_ = json.Unmarshal(raw.Message, &msg)
		if ids := convoResultIDs(msg.Content); len(ids) > 0 {
			rec.Resolved = ids
			if it, ok := convoAnswerItem(ids[0], raw.ToolUseResult); ok {
				rec.Items = []convoItem{it}
			}
		} else if it, ok := convoUserItem(msg.Content, raw.IsMeta, raw.IsCompact, raw.Origin); ok {
			rec.Items = []convoItem{it}
		}
		if !raw.IsMeta && strings.HasPrefix(convoUserText(msg.Content), convoInterrupted) {
			rec.Items = append(rec.Items, convoItem{Kind: convoEnd})
		}
	}
	if len(rec.Items) == 0 && len(rec.Resolved) == 0 {
		return convoRec{}, false
	}
	for i := range rec.Items {
		rec.Items[i].ID = fmt.Sprintf("%d-%d", off, i)
	}
	return rec, true
}

// convoAssistantItems turns an assistant message's blocks into items, in
// order. Thinking and anything unrecognised is dropped.
func convoAssistantItems(message json.RawMessage) []convoItem {
	var msg struct {
		Content    []json.RawMessage `json:"content"`
		StopReason string            `json:"stop_reason"`
	}
	if json.Unmarshal(message, &msg) != nil {
		return nil
	}
	var items []convoItem
	blank := false // the last block is text with no words
	for _, b := range msg.Content {
		var blk struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if json.Unmarshal(b, &blk) != nil {
			continue
		}
		blank = blk.Type == "text" && strings.TrimSpace(blk.Text) == ""
		switch blk.Type {
		case "text":
			if blank {
				continue
			}
			text, cut := convoCap(blk.Text)
			items = append(items, convoItem{Kind: "text", Text: text, Cut: cut})
		case "tool_use":
			var in map[string]interface{}
			_ = json.Unmarshal(blk.Input, &in)
			switch blk.Name {
			case "AskUserQuestion":
				var q struct {
					Questions []struct {
						Question string `json:"question"`
					} `json:"questions"`
				}
				_ = json.Unmarshal(blk.Input, &q)
				it := convoItem{Kind: "question", ToolID: blk.ID}
				for _, x := range q.Questions {
					it.QA = append(it.QA, convoQA{Question: x.Question})
				}
				items = append(items, it)
			case "ExitPlanMode":
				plan, _ := in["plan"].(string)
				plan, cut := convoCap(plan)
				items = append(items, convoItem{Kind: "plan", Text: plan, ToolID: blk.ID, Cut: cut})
			default:
				items = append(items, convoItem{Kind: "tool", Tool: blk.Name,
					Text: remoteToolLabel(ToolUse{ID: blk.ID, Name: blk.Name, Input: in})})
			}
		}
	}
	// The same stop reasons as endsTurn. Every record of a message carries the
	// message's own, so text before a tool call says tool_use. A record of
	// thinking alone ends nothing: the words come in the next one, and when
	// there are none Claude Code asks for them.
	switch msg.StopReason {
	case "", "tool_use", "pause_turn":
	default:
		if n := len(items); n > 0 && items[n-1].Kind == "text" {
			items[n-1].End = true
			items[n-1].Short = msg.StopReason == "max_tokens" || msg.StopReason == "model_context_window_exceeded"
		} else if n == 0 && blank {
			items = append(items, convoItem{Kind: convoEnd})
		}
	}
	return items
}

// convoResultIDs are the tool_use ids of the tool_result blocks in a user
// message's content.
func convoResultIDs(content json.RawMessage) []string {
	var blocks []struct {
		Type      string `json:"type"`
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return nil
	}
	var ids []string
	for _, b := range blocks {
		if b.Type == "tool_result" && b.ToolUseID != "" {
			ids = append(ids, b.ToolUseID)
		}
	}
	return ids
}

// convoAnswerItem is the question item a result shaped like AskUserQuestion's
// carries: the user's answers, in the order of the questions. This is a shape
// check, not a name check (the call may be outside the records read): the
// result must have questions that each carry a non-empty options array, and
// only answers keyed by those questions are taken, since any tool's result can
// have an "answers" object with anything in it. toolUseResult is often a
// string or an array, so a failed decode is normal.
// The line's toolUseResult is not tied to one of its tool_result blocks, so
// the caller's first id is taken (assumed: AskUserQuestion is the only call in
// its turn).
func convoAnswerItem(toolID string, toolUseResult json.RawMessage) (convoItem, bool) {
	var res struct {
		Questions []struct {
			Question string            `json:"question"`
			Options  []json.RawMessage `json:"options"`
		} `json:"questions"`
		Answers map[string]interface{} `json:"answers"`
	}
	if json.Unmarshal(toolUseResult, &res) != nil || res.Answers == nil {
		return convoItem{}, false
	}
	for _, q := range res.Questions {
		if len(q.Options) == 0 {
			return convoItem{}, false
		}
	}
	answer := func(v interface{}) string {
		switch a := v.(type) {
		case string:
			return a
		case []interface{}:
			var parts []string
			for _, p := range a {
				if s, ok := p.(string); ok {
					parts = append(parts, s)
				}
			}
			return strings.Join(parts, ", ")
		}
		return ""
	}
	it := convoItem{Kind: "question", ToolID: toolID}
	seen := map[string]bool{}
	for _, q := range res.Questions {
		if v, ok := res.Answers[q.Question]; ok && !seen[q.Question] {
			seen[q.Question] = true
			it.QA = append(it.QA, convoQA{Question: q.Question, Answer: answer(v)})
		}
	}
	return it, len(it.QA) > 0
}

// convoItems lays the records out in display order. An answer joins its
// question: the call's item keeps its place and ID and takes the answers. An
// answer whose call is not in the records stands alone. A queued message is
// delivered as an attachment and also written as a user turn; when the two
// sit side by side with nothing between, only the first is kept. Two queued
// deliveries in a row are two messages, not twins.
func convoItems(recs []convoRec) []convoItem {
	var out []convoItem
	question := map[string]int{} // tool id -> index in out of its question item
	lastRec, lastQueued := -1, false
	for ri, rec := range recs {
		for _, it := range rec.Items {
			if it.Kind == "question" {
				if i, ok := question[it.ToolID]; ok {
					// Not the call written a second time, which has no answers.
					if slices.Contains(rec.Resolved, it.ToolID) {
						out[i].QA = it.QA
					}
					continue
				}
			}
			if n := len(out); it.Kind == "prompt" && n > 0 && lastRec != ri && rec.queued != lastQueued &&
				out[n-1].Kind == "prompt" && out[n-1].Text == it.Text && out[n-1].From == it.From && out[n-1].Phone == it.Phone {
				continue
			}
			if it.Kind == "question" && it.ToolID != "" {
				if _, ok := question[it.ToolID]; !ok {
					question[it.ToolID] = len(out)
				}
			}
			out = append(out, it)
			lastRec, lastQueued = ri, rec.queued
		}
	}
	return out
}

// convoOpen lists the question and plan calls with no result yet.
func convoOpen(recs []convoRec) []string {
	done := map[string]bool{}
	for _, r := range recs {
		for _, id := range r.Resolved {
			done[id] = true
		}
	}
	var open []string
	seen := map[string]bool{}
	for _, r := range recs {
		for _, it := range r.Items {
			if (it.Kind == "question" || it.Kind == "plan") && it.ToolID != "" && !done[it.ToolID] && !seen[it.ToolID] {
				seen[it.ToolID] = true
				open = append(open, it.ToolID)
			}
		}
	}
	return open
}

// convoLastText is the newest assistant text, and the Off of its record.
func convoLastText(recs []convoRec) (string, int64) {
	for i := len(recs) - 1; i >= 0; i-- {
		for j := len(recs[i].Items) - 1; j >= 0; j-- {
			if recs[i].Items[j].Kind == "text" {
				return recs[i].Items[j].Text, recs[i].Off
			}
		}
	}
	return "", 0
}
