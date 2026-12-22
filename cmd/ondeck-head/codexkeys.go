package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type codexSent struct{ err error }

var codexHelp = []string{
	"x Run /done, review result before x closes", "X Twice to force end, discarding drafts and active work", "Esc Cancel",
	"s Sleep", "S Sleep with current blocker", "d Defer / resume", "D Edit blocker", "Tab Complete blocker", "Ctrl+T/Ctrl+D Time",
	"t or ! Open terminal", "Enter Return to Codex", "Space Conduct/standby", "p Parent", "R Reload head", "q/Ctrl+C Quit head",
}

func (h *codexHead) clearWrap() {
	h.submitted = time.Time{}
	h.working, h.ready = false, false
}

// A Ready title alone proves neither submission nor successful cleanup.
// Require a working edge, then the user's review before closing.
func (h *codexHead) observe(now time.Time) {
	if h.submitted.IsZero() {
		return
	}
	switch h.v.state.Kind {
	case StateThinking:
		if h.ready {
			h.clearWrap()
			return
		}
		h.working = true
	case StateIdle:
		if h.working {
			h.ready = true
		}
	default:
		if h.ready {
			h.clearWrap()
		}
	}
	if !h.working && now.Sub(h.submitted) > teardownSubmitTimeout {
		h.clearWrap()
		h.note = "Wrap-up not confirmed — check Codex"
	}
}

func (h *codexHead) key(k tea.KeyMsg, now time.Time) tea.Cmd {
	key := k.String()
	m := &h.editor
	if h.pending {
		return nil
	}
	if h.help {
		switch key {
		case "esc", "?", "q":
			h.help = false
		case "ctrl+c":
			return tea.Quit
		default:
			h.offset = shortcutOffset(key, h.offset, len(shortcutLines(codexHelp, h.width)), helpBodyRows(h.height))
		}
		return nil
	}
	if m.deferPrompting {
		h.note = ""
		if key == "enter" && m.deferSleeping {
			if why := sleepRefusal(h.sess.State); why != "" {
				m.sleepNote = why
				return nil
			}
			self, rows := m.deferScope()
			reason, link, ev := deferSubmit(m.deferInput, self, rows, now)
			ev = keepEventSince(ev, m.currentEvent())
			if !ev.set() {
				link = sleepLinkFor(m.deferEditValue, link, m.deferMark.Link)
			}
			cmd := sleepSessionCmd(h.sess, reason, link, ev, m.sleepWait)
			m.closeDeferPrompt()
			h.pending = true
			return cmd
		}
		m.sleepNote = ""
		var cmd tea.Cmd
		*m, cmd = m.deferPromptKey(k)
		return cmd
	}
	if k.Paste || k.Alt {
		return nil
	}
	h.note = ""
	armed := now.Before(h.forceUntil)
	h.forceUntil = time.Time{}
	s := h.sess
	switch key {
	case "q", "ctrl+c":
		return tea.Quit
	case "R":
		h.restart = true
		return tea.Quit
	case "?":
		h.help = true
		h.offset = 0
	case "esc":
		if armed || !h.submitted.IsZero() {
			h.clearWrap()
			return nil
		}
		fallthrough
	case "enter":
		return func() tea.Msg { execTmux("select-pane", "-t", h.pane); return nil }
	case "t", "!":
		return splitShellCmd("", m.paneDir, h.pane, m.shellSplitSize)
	case "p":
		if s.Parent != "" {
			return switchToParentCmd(s.Parent)
		}
	case " ":
		if _, ok := parseConductValue(m.conductRaw, now); ok {
			return requestConductToggleCmd(now)
		}
	case "d", "D", "s", "S":
		if key == "d" && isDeferValue(m.deferMark.Raw) {
			if m.deferMark.Raw == deferWaitValue {
				h.note = "Manage WAIT in lobby"
				return nil
			}
			return setDeferCmd(h.self, false, "")
		}
		h.loadFleet()
		m.closeDeferPrompt()
		m.deferPrompting = true
		m.deferSleeping = key == "s" || key == "S"
		m.sleepNote = ""
		if (key == "S" || key == "D") && isDeferValue(m.deferMark.Raw) {
			m.deferEditValue = m.deferMark.Raw
			m.deferInput = sanitizeDeferReason(m.deferMark.Reason)
			m.sleepWait = m.deferMark.Raw == deferWaitValue
		}
	case "X":
		h.clearWrap()
		if !armed {
			h.forceUntil = now.Add(5 * time.Second)
			return nil
		}
		h.pending = true
		return func() tea.Msg {
			out, err := execTmux("display-message", "-p", "-t", s.HeadPane, "#{session_name}\t#{session_created}")
			if err != nil || strings.TrimSuffix(out, "\n") != s.Name+"\t"+strconv.FormatInt(s.Created, 10) {
				return codexSent{errors.New("session changed")}
			}
			return killSessionCmd(s.HeadPane)()
		}
	case "x":
		if !h.submitted.IsZero() && !h.ready {
			return nil
		}
		if s.State != "Idle" {
			h.note = "Wait for Codex to be ready"
			return nil
		}
		closeNow := h.ready
		h.clearWrap()
		h.pending = true
		return func() tea.Msg {
			if closeNow {
				if _, err := checkCodexBox(execTmux, s, ""); err != nil {
					return codexSent{err}
				}
				return killSessionCmd(s.ClaudePane)()
			}
			return codexSent{codexWrap(execTmux, s, time.Sleep)}
		}
	}
	return nil
}

func (h *codexHead) View() string {
	if h.help {
		return renderShortcutHelp("Codex keys", codexHelp, h.width, h.height, h.offset)
	}
	m := &h.editor
	rows := strings.Split(codexRows(h.v, h.repo, time.Since(h.since), m.deferMark.Raw, m.deferMark.Reason, h.width, h.height), "\r\n")
	line := h.note
	switch {
	case h.pending:
		line = "Working…"
	case m.deferPrompting:
		line = m.deferChipText()
	case time.Now().Before(h.forceUntil):
		line = "X again to force end — lose drafts and interrupt work · Esc cancel"
	case h.ready:
		line = "Review Codex result · x end session · Esc cancel"
	case !h.submitted.IsZero():
		line = "Waiting for /done · Esc stop watching"
	}
	if line != "" {
		rows[len(rows)-1] = ansi.Truncate("  "+line, max(1, h.width-1), "…")
	}
	return strings.Join(rows, "\n")
}
