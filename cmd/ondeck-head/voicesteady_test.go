package main

import (
	"fmt"
	"regexp"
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
	bash2 := readFixture(t, "dialog_v2_permit_bash.txt")
	untitled := readFixture(t, "dialog_v2_plan_narrow.txt") // its title has scrolled off
	ruled := strings.Replace(bash, "╌\n touch spike-marker.txt\n", "╌\n touch spike-marker.txt\n "+strings.Repeat("─", 40)+"\n echo done\n", 1)
	titled := strings.Replace(plan, "Add one line to README.md", "Add one line to README.md\n Ready to code?", 1)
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
		{"text above, newer layout", waiting, bash2, "Which toppings? (Ham", "Which sauces? (Ham", 0, "done"},
		{"another tip", waiting, bash, "Tip: auto mode handles", "Tip: plan mode handles", 0, "done"},

		{"another prompt of the same words", waiting, bash, "", "", time.Minute, "changed"},
		{"another command", busy, bash, " touch spike-marker.txt\n╌", " rm -rf build\n╌", 0, "changed"},
		{"another command, for an agent", busy, agent, `grep -v "ui/generated`, `xargs rm "ui/generated`, 0, "changed"},
		{"another agent asks", busy, agent, "pr-review-toolkit:pr-te", "pr-review-toolkit:co-re", 0, "changed"},
		{"another reason", waiting, agent, "is a sensitive file", "is a public file", 0, "changed"},
		{"another choice", waiting, bash, "Yes, and switch to auto mode", "Yes, and never ask", 0, "changed"},
		{"another row picked", waiting, agent, " ❯ 1. Yes\n   2. No", "   1. Yes\n ❯ 2. No", 0, "changed"},
		{"a command with a rule in it", busy, ruled, " touch spike-marker.txt\n ─", " rm -rf build\n ─", 0, "changed"},
		{"a plan with the title in it", busy, titled, "Add one line to README.md", "Delete README.md", 0, "changed"},
		{"a row amended", waiting, bash, " · Tab to amend", "", 0, "changed"},
		{"another title", waiting, auto, "Teach auto mode about", "Tell Anthropic about", 0, "changed"},
		{"another plan", waiting, plan, "Add one line to README.md", "Delete README.md", 0, "changed"},
		{"another plan, newer layout", waiting, plan2, "Context: add", "Context: delete", 0, "changed"},
		{"another plan, its title scrolled off", busy, untitled, "add notes2.txt", "delete notes2.txt", 0, "changed"},
		{"another command, newer layout", busy, bash2, "echo \"exit=$?\"\n╌", "rm -rf build\n╌", 0, "changed"},
		{"another file, newer layout", busy, readFixture(t, "dialog_v2_permit_write.txt"), "  1 hi\n", "  1 bye\n", 0, "changed"},
		{"another question", busy, ask, "\nWhich colour do you choose?", "\nWhich colour do you delete?", 0, "changed"},
		{"other answers to submit", busy, readFixture(t, "dialog_v2_ask_two_submit.txt"), "  Size:   Small", "  Size:   Large", 0, "changed"},
		{"a box ticked", busy, readFixture(t, "dialog_v2_ask_multi.txt"), "1. [ ] Ham", "1. [✔] Ham", 0, "changed"},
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

// The published state can move under a dialog that stays: a background agent's
// prompt is only noticed after a while, and any record hides it again. Two
// readings that both wait, but since another moment, are two prompts. That is
// deliberate: it also refuses one prompt noticed twice, but nothing tells that
// from the same words asked again.
func TestVoiceApprovalStateMoves(t *testing.T) {
	screen := readFixture(t, "dialog_permit_subagent.txt")
	for _, c := range []struct {
		from, to string
		later    time.Duration
		change   bool
		want     string
	}{
		{"Tool:Bash", "Awaiting", time.Minute, false, "done"},
		{"Awaiting", "Tool:Bash", time.Minute, false, "done"},
		{"Idle", "Awaiting", time.Minute, false, "done"}, // it came up before the state said so
		{"Awaiting", "Awaiting", time.Minute, false, "changed"},
		{"Tool:Bash", "Awaiting", time.Minute, true, "changed"},
	} {
		sess := waitingSess("web", "%3", remoteT0)
		sess.State = c.from
		hub, h, ft, fr := tmuxHub(t, sess)
		fr.capture["%3"], fr.captureE["%3"] = screen, screen
		id, _ := proposeID(t, h, "tmux", "send-keys", "-t", "web", "1")
		if c.change {
			s := strings.Replace(screen, `grep -v "ui/generated`, `xargs rm "ui/generated`, 1)
			fr.capture["%3"], fr.captureE["%3"] = s, s
		}
		sess.State, sess.Since = c.to, sess.Since.Add(c.later)
		showWrap(hub, sess)
		if _, r := runVoiceID(h, id); r.Result != c.want || (len(ft.ran()) == 1) != (c.want == "done") {
			t.Errorf("%s to %s, changed %v: %+v, ran %q, want %q", c.from, c.to, c.change, r, ft.ran(), c.want)
		}
	}
}

// A terminal of another width redraws the dialog's rules, not what it asks.
// Text that wraps anew does count as a change.
func TestVoiceApprovalResize(t *testing.T) {
	for _, f := range []string{"dialog_permit_bash.txt", "dialog_plan.txt", "dialog_ask_single.txt", "dialog_v2_permit_bash.txt"} {
		screen := readFixture(t, f)
		_, h, _, fr := tmuxHub(t, waitingSess("web", "%3", remoteT0))
		fr.capture["%3"], fr.captureE["%3"] = screen, screen
		id, _ := proposeID(t, h, "tmux", "send-keys", "-t", "web", "1")
		s := regexp.MustCompile(`(?m)([─╌])[─╌]{19,}$`).ReplaceAllStringFunc(screen, func(r string) string {
			return strings.Repeat(string([]rune(r)[0]), len([]rune(r))-7)
		})
		if s == screen {
			t.Fatalf("%s has no rule", f)
		}
		fr.capture["%3"], fr.captureE["%3"] = s, s
		if _, r := runVoiceID(h, id); r.Result != "done" {
			t.Errorf("%s: %+v", f, r)
		}
	}
}

// A command so long that the prompt's top has scrolled off: what is left of it
// must still tell one command from another.
func TestVoiceApprovalTopScrolledOff(t *testing.T) {
	bash := readFixture(t, "dialog_permit_bash.txt")
	_, bash, _ = strings.Cut(bash, " Create empty marker file\n")
	var long strings.Builder
	for i := range 30 {
		fmt.Fprintf(&long, " touch file-%d.txt\n", i)
	}
	_, bash, _ = strings.Cut(bash, " touch spike-marker.txt\n")
	screen := long.String() + bash
	for _, state := range []string{"Awaiting", "Tool:Bash"} {
		for _, c := range []struct {
			old   string
			later time.Duration
			want  string
		}{
			{"", 0, "done"},
			{"touch file-0.txt", 0, "changed"},
			{"touch file-0.txt", time.Minute, "changed"},
			{"touch file-29.txt", 0, "changed"},
		} {
			sess := waitingSess("web", "%3", remoteT0)
			sess.State = state
			hub, h, ft, fr := tmuxHub(t, sess)
			fr.capture["%3"], fr.captureE["%3"] = screen, screen
			id, _ := proposeID(t, h, "tmux", "send-keys", "-t", "web", "1")
			s := screen
			if c.old != "" {
				s = strings.Replace(screen, c.old, "rm -rf build", 1)
			}
			fr.capture["%3"], fr.captureE["%3"] = s, s
			sess.Since = sess.Since.Add(c.later)
			showWrap(hub, sess)
			if _, r := runVoiceID(h, id); r.Result != c.want || (len(ft.ran()) == 1) != (c.want == "done") {
				t.Errorf("%s, %q after %v: %+v, ran %q, want %q", state, c.old, c.later, r, ft.ran(), c.want)
			}
		}
	}
}

// A rule with nothing under it is no opening rule: the title still counts.
func TestDialogOnScreenBlankUnderRule(t *testing.T) {
	const title = " Teach auto mode about your environment?\n"
	s := strings.Replace(readFixture(t, "dialog_unknown_automode.txt"), title, title+strings.Repeat("─", 80)+"\n", 1)
	if block, ok := dialogOnScreen(s); !ok || !strings.HasPrefix(block, strings.TrimSuffix(title, "\n")) {
		t.Errorf("%v %q", ok, block)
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
