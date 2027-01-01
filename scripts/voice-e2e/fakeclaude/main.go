// Command fakeclaude stands in for Claude Code in scripts/voice-e2e.sh. It is
// built under the name "claude", because the lobby finds a session's claude
// pane by the pane's program name, and it draws one of the screens the lobby's
// pane parser knows (modelled on cmd/ondeck-head/testdata), then reacts to
// keys the way Claude Code does, closely enough for the voice routes:
//
//	fakeclaude SOCKET SESSION ask           an AskUserQuestion, one question
//	fakeclaude SOCKET SESSION permit CMD    a Bash permission prompt for CMD
//	fakeclaude SOCKET SESSION idle [FILE]   an idle session, empty prompt
//
// With FILE, what is submitted at the idle prompt is also written there, as
// Claude Code writes a typed prompt to its transcript.
//
// A digit on a dialog closes it; text then Enter at the idle prompt is
// submitted and stays on screen, and C-u clears it unsent. Either way the session goes to work: the
// fake publishes @claudemux_state Thinking on its own tmux server (-L
// SOCKET), as a real session's head would, so the lobby stops offering it.
// It never touches the network.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
)

const banner = ` ▐▛███▛█   Claude Code v2.1.353
▝▜██████▀  Opus 5.5 · Claude
 ▝▝   ▝▝   ~/project`

type fake struct {
	socket, session, kind, command string
	transcript                     string // where idle prompts are written, "" for nowhere
	width                          int
	typed                          string   // the idle prompt's text so far
	history                        []string // idle prompts already submitted
	done                           bool     // the dialog was answered
}

func main() {
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: fakeclaude SOCKET SESSION ask|permit CMD|idle")
		os.Exit(2)
	}
	f := &fake{socket: os.Args[1], session: os.Args[2], kind: os.Args[3], width: 100}
	if f.kind == "permit" {
		if len(os.Args) < 5 {
			os.Exit(2)
		}
		f.command = os.Args[4]
	}
	if f.kind == "idle" && len(os.Args) > 4 {
		f.transcript = os.Args[4]
	}
	if w, _, err := term.GetSize(os.Stdout.Fd()); err == nil && w > 20 {
		f.width = w
	}
	if st, err := term.MakeRaw(os.Stdin.Fd()); err == nil {
		defer term.Restore(os.Stdin.Fd(), st)
	}
	f.draw()
	buf := make([]byte, 256)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		for _, b := range buf[:n] {
			if b == 3 { // ^C
				return
			}
			f.key(b)
		}
		f.draw()
	}
}

func (f *fake) key(b byte) {
	switch f.kind {
	case "ask", "permit":
		if !f.done && b >= '1' && b <= '9' {
			f.done = true
			f.working()
		}
	case "idle":
		switch {
		case b == '\r' || b == '\n':
			if f.typed != "" {
				f.history = append(f.history, f.typed)
				f.record(f.typed)
				f.typed = ""
				f.working()
			}
		case b == 0x7f:
			if f.typed != "" {
				f.typed = f.typed[:len(f.typed)-1]
			}
		case b == 0x15: // C-u; the cursor is always at the end, so C-k does nothing
			f.typed = ""
		case b >= 0x20:
			f.typed += string(b)
		}
	}
}

// record writes a submitted prompt to the transcript.
func (f *fake) record(text string) {
	if f.transcript == "" {
		return
	}
	line, _ := json.Marshal(map[string]any{
		"type": "user", "promptSource": "typed", "origin": map[string]string{"kind": "human"},
		"timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"message":   map[string]string{"role": "user", "content": text},
	})
	out, err := os.OpenFile(f.transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer out.Close()
	_, _ = out.Write(append(line, '\n'))
}

// working publishes the session as busy, as its head would once Claude Code
// moves on.
func (f *fake) working() {
	t := "=" + f.session + ":"
	_ = exec.Command("tmux", "-L", f.socket, "set-option", "-t", t, "@claudemux_state", "Thinking").Run()
	_ = exec.Command("tmux", "-L", f.socket, "set-option", "-t", t, "@claudemux_state_since", strconv.FormatInt(time.Now().Unix(), 10)).Run()
}

func (f *fake) draw() {
	rule := strings.Repeat("─", f.width)
	dash := strings.Repeat("╌", f.width)
	lines := strings.Split(banner, "\n")
	lines = append(lines, "")
	switch {
	case f.kind == "ask" && !f.done:
		lines = append(lines,
			"❯ Pick the cache backend before you start.",
			"",
			rule,
			" ☐ Cache",
			"",
			"Which cache backend should I use?",
			"",
			"❯ 1. Redis",
			"     Fast, needs a server",
			"  2. In-memory",
			"     Simplest, lost on restart",
			"  3. SQLite",
			"     On disk, no server",
			"  4. Type something.",
			rule,
			"  5. Chat about this",
			"",
			"Enter to select · ↑/↓ to navigate · Esc to cancel",
		)
	case f.kind == "permit" && !f.done:
		lines = append(lines,
			"❯ Carry on.",
			"",
			"  ⎿  $ "+f.command,
			"",
			rule,
			" Bash command",
			" Run it",
			dash,
			" "+f.command,
			dash,
			" Do you want to proceed?",
			" ❯ 1. Yes",
			"   2. Yes, and always allow access to project from this project",
			"   3. Yes, and switch to auto mode · auto mode handles these prompts for you",
			"   4. No",
			"",
			" Esc to cancel · Tab to amend",
		)
	case f.done:
		lines = append(lines, "⏺ Answer received; working on it.", "", "✻ Working…")
	default: // idle
		lines = append(lines, "⏺ The tests pass. Want me to open a draft PR?", "")
		for _, h := range f.history {
			lines = append(lines, "❯ "+h, "", "✻ Working…", "")
		}
		lines = append(lines, rule, "❯ "+f.typed, rule, "  ? for shortcuts")
	}
	os.Stdout.WriteString("\x1b[H\x1b[2J" + strings.Join(lines, "\r\n"))
}
