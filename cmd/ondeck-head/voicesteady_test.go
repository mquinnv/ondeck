package main

import (
	"strings"
	"testing"
	"time"
)

// Between his read-back and his yes the screen goes on moving. Only the prompt
// he was read decides whether his yes still holds.
func TestVoiceApprovalSteady(t *testing.T) {
	const (
		waiting = "Awaiting"
		busy    = "Tool:Bash" // the main turn, under a subagent's prompt
	)
	bash := readFixture(t, "dialog_permit_bash.txt")
	agent := readFixture(t, "dialog_permit_subagent.txt")
	auto := readFixture(t, "dialog_unknown_automode.txt")
	plan := readFixture(t, "dialog_plan.txt")
	plan2 := readFixture(t, "dialog_v2_plan.txt")
	ask := readFixture(t, "dialog_ask_single.txt")
	for _, c := range []struct {
		name, state, screen string
		old, new            string        // what changes on it, "" for nothing
		later               time.Duration // how far the state's Since moves on
		want                string
	}{
		{"a list scrolls by above", waiting, bash, "⏺ Declined to answer Claude's questions:", "  1. Read the file", 0, "done"},
		{"an agent finishes above", waiting, agent, "⏺ Agent \"Code review PR 1058\" finished · 1m 12s", "⏺ Agent \"Tests\" finished · 2m 3s", 0, "done"},
		{"fewer agents to wait for", busy, agent, "Waiting for 2 background agents", "Waiting for 1 background agent", 0, "done"},
		{"no agents left to stop", busy, agent, " · ctrl+x ctrl+k twice to stop background agents", "", 0, "done"},
		{"the main turn goes on under it", busy, agent, "", "", time.Minute, "done"},
		{"the same, a dialog it knows", busy, bash, "", "", time.Minute, "done"},
		{"text above a dialog it doesn't know", waiting, auto, "Ready for the next step.", "Ready for another step.", 0, "done"},
		{"text above a plan", waiting, plan, "/plan to preview", "3. to preview", 0, "done"},
		{"another tip", waiting, bash, "Tip: auto mode handles", "Tip: plan mode handles", 0, "done"},

		{"another prompt of the same words", waiting, bash, "", "", time.Minute, "changed"},
		{"another command", busy, bash, " touch spike-marker.txt\n╌", " rm -rf build\n╌", 0, "changed"},
		{"another command, for an agent", busy, agent, `grep -v "ui/generated`, `xargs rm "ui/generated`, 0, "changed"},
		{"another agent asks", busy, agent, "pr-review-toolkit:pr-te", "pr-review-toolkit:co-re", 0, "changed"},
		{"another reason", waiting, agent, "is a sensitive file", "is a public file", 0, "changed"},
		{"another choice", waiting, bash, "Yes, and switch to auto mode", "Yes, and never ask", 0, "changed"},
		{"another row picked", waiting, agent, " ❯ 1. Yes\n   2. No", "   1. Yes\n ❯ 2. No", 0, "changed"},
		{"a row amended", waiting, bash, " · Tab to amend", "", 0, "changed"},
		{"another title", waiting, auto, "Teach auto mode about", "Tell Anthropic about", 0, "changed"},
		{"another plan", waiting, plan, "Add one line to README.md", "Delete README.md", 0, "changed"},
		{"another plan, newer layout", waiting, plan2, "Context: add", "Context: delete", 0, "changed"},
		{"another description", waiting, ask, "Choose green", "Choose blue-green", 0, "changed"},
	} {
		sess := waitingSess("web", "%3", remoteT0)
		sess.State = c.state
		hub, h, ft, fr := tmuxHub(t, sess)
		show := func(s string) { fr.capture["%3"], fr.captureE["%3"] = s, s }
		show(c.screen)
		if c.old != "" && !strings.Contains(c.screen, c.old) {
			t.Fatalf("%s: the screen has no %q", c.name, c.old)
		}
		id, _ := proposeID(t, h, "tmux", "send-keys", "-t", "web", "1")
		show(strings.Replace(c.screen, c.old, c.new, 1))
		sess.Since = sess.Since.Add(c.later)
		showWrap(hub, sess)
		if _, r := runVoiceID(h, id); r.Result != c.want || (len(ft.ran()) == 1) != (c.want == "done") {
			t.Errorf("%s: %+v, ran %q, want %q", c.name, r, ft.ran(), c.want)
		}
	}
}

// A dialog that comes up under a running turn's indicator is what keys go to.
func TestVoiceApprovalDialogOverWork(t *testing.T) {
	sess := working("web", "%3")
	_, h, ft, fr := tmuxHub(t, sess)
	spin := "* Thinking (3s · esc to interrupt)\n"
	fr.capture["%3"], fr.captureE["%3"] = spin, spin
	id, _ := proposeID(t, h, "tmux", "send-keys", "-t", "web", "1")
	s := spin + readFixture(t, "dialog_unknown_automode.txt")
	fr.capture["%3"], fr.captureE["%3"] = s, s
	if _, r := runVoiceID(h, id); r.Result != "changed" || len(ft.ran()) != 0 {
		t.Errorf("%+v, ran %q", r, ft.ran())
	}
}
