package main

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

var grantT0 = time.Date(2026, 12, 29, 16, 30, 0, 0, time.Local)

// grantHub is a hub with web (its Claude is %3, a shell is %6), api-2, the
// conductor and the lobby, all with empty prompts. Nobody has spoken unless
// spoke is set, and the clock is now.
type grantHub struct {
	*remoteHub
	h     http.Handler
	ft    *fakeVoiceTmux
	fr    *fakeRemote
	spoke bool
	now   time.Time
	// web's prompt shows what is typed into it, unless deaf.
	typed, synced string
	// phase is what web's head publishes now.
	phase    string
	headGone bool
	deaf     bool
	onType   func()
}

func newGrantHub(t *testing.T) *grantHub {
	t.Helper()
	g := &grantHub{now: grantT0, synced: "0"}
	voice := idleSess("voice", "%4", remoteT0)
	voice.VoiceConductor = true
	g.remoteHub, g.h, g.ft, g.fr = tmuxHub(t, idleSess("web", "%3", remoteT0), idleSess("api-2", "%2", remoteT0), voice, idleSess("deck", "%5", remoteT0))
	for _, p := range []string{"%2", "%3", "%4", "%5"} {
		g.fr.idlePane(t, p, "Done.")
	}
	live := g.tmuxFn
	g.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		if args[0] == "display-message" && args[len(args)-1] == "#{pane_synchronized}" {
			return voiceTmuxOut{Out: g.synced + "\n"}, nil
		}
		if args[len(args)-1] == headPhaseFormat {
			if g.headGone {
				return voiceTmuxOut{Out: " \n"}, nil // as tmux 3.8a says it
			}
			return voiceTmuxOut{Out: args[3] + " " + g.phase + "\n"}, nil
		}
		if args[0] == "send-keys" && !g.deaf && g.fr.captureE["%3"] != "" && strings.HasSuffix(args[2], "%3") {
			if args[len(args)-1] == "Enter" {
				g.typed = ""
				g.box(t, "%3", "")
			} else if args[3] == "-l" {
				g.typed += strings.ReplaceAll(args[len(args)-1], `\;`, ";")
				g.box(t, "%3", g.typed)
				if g.onType != nil {
					g.onType()
				}
			}
		}
		if args[0] == "display-message" && args[len(args)-1] == "#{pane_in_mode}" {
			mode := "0"
			for pane, m := range g.ft.modes {
				if strings.HasSuffix(args[3], pane) {
					mode = m
				}
			}
			return voiceTmuxOut{Out: mode + "\n"}, nil
		}
		return live(ctx, args...)
	}
	g.spokeFn = func(time.Time) (bool, error) { return g.spoke, nil }
	g.nowFn = func() time.Time { return g.now }
	g.sleepFn = func(time.Duration) {}
	return g
}

// allow grants with his yes, then goes silent again.
func (g *grantHub) allow(t *testing.T, name, until string) {
	t.Helper()
	id, _ := proposeID(t, g.h, "allow", name, until)
	g.spoke = true
	if code, r := runVoiceID(g.h, id); code != 200 || r.Result != "allowed" {
		t.Fatalf("allow %s: %d %+v", name, code, r)
	}
	g.spoke = false
}

func (g *grantHub) box(t *testing.T, pane, text string) {
	t.Helper()
	raw := boxScreen("❯\u00a0" + text)
	g.fr.captureE[pane], g.fr.capture[pane] = raw, ansi.Strip(raw)
}

func (g *grantHub) tryRun(t *testing.T, args ...string) (string, string) {
	t.Helper()
	id, lines := proposeID(t, g.h, "tmux", args...)
	_, r := runVoiceID(g.h, id)
	last := lines[len(lines)-1]
	word, _, _ := strings.Cut(last, " ")
	if word != "STANDING" && word != "ASK" {
		last = ""
	}
	return r.Result, last
}

func TestVoiceAllowNeedsHisWords(t *testing.T) {
	g := newGrantHub(t)
	id, lines := proposeID(t, g.h, "allow", "web", "2h")
	if lines[0] != "ALLOW web (web) until 6:30 PM, in 2h 0m" {
		t.Errorf("read-back %q", lines)
	}
	if code, r := runVoiceID(g.h, id); code != 409 || r.Result != "no_yes" {
		t.Errorf("without a word from him: %d %+v", code, r)
	}
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", "go on then", "Enter"); res != "no_yes" {
		t.Errorf("before it was granted: %s", res)
	}
	g.allow(t, "web", "2h")
	// Neither a longer one nor one for another session comes out of it.
	for _, args := range [][]string{{"web", "4h"}, {"api-2", "1h"}} {
		id, _ := proposeID(t, g.h, "allow", args...)
		if _, r := runVoiceID(g.h, id); r.Result != "no_yes" {
			t.Errorf("allow %v under a standing permission: %+v", args, r)
		}
	}
	if gs := g.grants.list(g.now); len(gs) != 1 || !gs[0].until.Equal(grantT0.Add(2*time.Hour)) {
		t.Errorf("grants %+v", gs)
	}
}

func TestVoiceStandingCovers(t *testing.T) {
	for _, args := range [][]string{
		{"send-keys", "-t", "%3", "run the tests again", "Enter"},
		{"send-keys", "-t", "web", "run the tests again", "Enter"},
		{"send-keys", "-t", "%3", "run the tests again"},
		{"send-keys", "-t", "%3", "-l", "continue"},
		{"send-keys", "-l", "-t", "%3", "--", "- one more"},
		{"send-keys", "-t", "%3", `stop at one\;`, "Enter"},
	} {
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		res, line := g.tryRun(t, args...)
		if res != "done" || line != "STANDING no new yes needed: he allowed web until 6:30 PM" || len(g.ft.ran()) == 0 {
			t.Errorf("%q: %s %q, ran %q", args, res, line, g.ft.ran())
		}
		g.typed = ""
		g.box(t, "%3", "")
		// Each needs no new yes, not only the first.
		if res, _ := g.tryRun(t, args...); res != "done" {
			t.Errorf("%q again: %s", args, res)
		}
	}
	// Claude queues what is typed while it works.
	voice := idleSess("voice", "%4", remoteT0)
	voice.VoiceConductor = true
	busy := working("web", "%3")
	busy.HeadPane = "%30"
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	g.fleet.publish(swSnapshot{Lobby: "deck", Sessions: []swSession{busy, voice}}, RateLimits{}, false, nil, remoteT0)
	raw := "✻ Cogitating… (3s · esc to interrupt)\n" + g.fr.captureE["%3"]
	g.fr.captureE["%3"], g.fr.capture["%3"] = raw, ansi.Strip(raw)
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", "and the docs", "Enter"); res != "done" {
		t.Errorf("a working session: %s", res)
	}
}

func TestVoiceStandingNeverCovers(t *testing.T) {
	long := strings.Repeat("word ", 201)
	for _, args := range [][]string{
		// other sessions and panes
		{"send-keys", "-t", "%2", "run the tests", "Enter"},
		{"send-keys", "-t", "%6", "run the tests", "Enter"}, // web's shell
		{"send-keys", "-t", "voice", "yes do it", "Enter"},
		{"send-keys", "-t", "deck", "yes do it", "Enter"},
		{"swap-pane", "-s", "%3", "-t", "%2"},
		{"send-keys", "-K", "-c", "/dev/ttys001", "q"},
		// ending the session, or its program
		{"kill-session", "-t", "web"},
		{"kill-pane", "-t", "%3"},
		{"kill-window", "-t", "web"},
		{"respawn-pane", "-k", "-t", "%3"},
		{"kill-server"},
		{"send-keys", "-t", "%3", "/exit", "Enter"},
		{"send-keys", "-t", "%3", "-l", "/exit"},
		{"send-keys", "-t", "%3", "/done now please", "Enter"},
		{"send-keys", "-t", "%3", "-l", "exit"},
		{"send-keys", "-t", "%3", " exit ", "Enter"},
		{"send-keys", "-t", "%3", "-l", ":q"},
		{"send-keys", "-t", "%3", "-l", "Quit"},
		{"send-keys", "-t", "%3", "C-c"},
		{"send-keys", "-t", "%3", "C-d"},
		{"send-keys", "-t", "%3", "^D"},
		{"send-keys", "-t", "%3", "0x3 stop that"},                               // tmux types Ctrl-C
		{"send-keys", "-t", "%3", "User 42 cannot log in, please look", "Enter"}, // a user key
		{"send-keys", "-t", "%3", "User0 is failing, please look", "Enter"},
		{"send-keys", "-t", "%3", "run tmux kill-session -t api-2", "Enter"},
		{"send-keys", "-t", "%3", "use ondeck-head voice for that", "Enter"},
		{"send-keys", "-t", "%3", "-H", "03"},
		// keys: a mode change, an interrupt, a dialog's row
		{"send-keys", "-t", "%3", "BTab"},
		{"send-keys", "-t", "%3", "Escape"},
		{"send-keys", "-t", "%3", "1"},
		{"send-keys", "-t", "%3", "continue"}, // could be a key's name
		{"send-keys", "-t", "%3", "-N", "3", "go on then"},
		{"send-keys", "-t", "%3", "go on then", "C-c"},
		{"send-keys", "-t", "%3", "go on", "then go", "Enter"},
		{"send-keys", "-t", "%3", "-R", "go on then"},
		// other ways in
		{"paste-buffer", "-t", "%3"},
		{"send-prefix", "-t", "%3"},
		{"pipe-pane", "-I", "-t", "%3", "echo hi"},
		{"run-shell", "-t", "%3", "echo hi"},
		{"set-option", "-t", "web", "mouse", "on"},
		// text
		{"send-keys", "-t", "%3", "!rm -rf build", "Enter"},
		{"send-keys", "-t", "%3", "# remember this one", "Enter"},
		{"send-keys", "-t", "%3", "one\ntwo", "Enter"},
		{"send-keys", "-t", "%3", "now run gh pr merge 12", "Enter"},
		{"send-keys", "-t", "%3", long, "Enter"},
		// nothing typed, so Enter would send a suggestion
		{"send-keys", "-t", "%3", "Enter"},
	} {
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		id, lines := proposeID(t, g.h, "tmux", args...)
		if s := strings.Join(lines, "\n"); strings.Contains(s, "STANDING") {
			t.Errorf("%q is said to be covered: %q", args, lines)
		}
		if _, r := runVoiceID(g.h, id); r.Result != "no_yes" || len(g.ft.ran()) != 0 {
			t.Errorf("%q: %+v, ran %q", args, r, g.ft.ran())
		}
		// It still runs with his yes to it, and that yes makes nothing standing.
		g.spoke = true
		if _, r := runVoiceID(g.h, id); r.Result != "done" {
			t.Errorf("%q with his yes: %+v", args, r)
		}
	}
	// The other kinds never are, those yet to be written included.
	for kind := range voiceProposalKinds {
		if kind == "tmux" {
			continue
		}
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		g.box(t, "%3", "half a thought")
		head := g.ft.panes[1] // web's, which end, sleep and transfer look up
		head.pane, head.program = "%3h", "ondeck-head"
		g.ft.panes = append(g.ft.panes, head)
		args := map[string][]string{"clear": {"web"}, "allow": {"web", "1h"}, "remember": {"preference", "short answers", "", ""},
			"end": {"web", "--force"}, "sleep": {"web"}, "transfer": {"web", "codex"}}[kind]
		if args == nil {
			// new needs a project, and close a finished wrap-up
			// (TestVoiceCloseNeedsHisYes); standing is nil unless a kind sets it.
			if kind != "new" && kind != "close" {
				t.Errorf("%s: no arguments to try it with", kind)
			}
			continue
		}
		if id, _ := proposeID(t, g.h, kind, args...); id != "" {
			if _, r := runVoiceID(g.h, id); r.Result != "no_yes" {
				t.Errorf("%s: %+v", kind, r)
			}
		}
	}
}

// What the prompt shows decides too, when proposed and again when run.
func TestVoiceStandingReadsThePrompt(t *testing.T) {
	send := []string{"send-keys", "-t", "%3", "go on then", "Enter"}
	screens := map[string]func(g *grantHub){
		"a permission prompt": func(g *grantHub) { g.fr.commandPane(t, "%3", "go test ./...") },
		"a question": func(g *grantHub) {
			g.fr.captureE["%3"], g.fr.capture["%3"] = testCapture(t, "dialog_ask_single_ansi.txt"), testCapture(t, "dialog_ask_single.txt")
		},
		"a plan": func(g *grantHub) {
			g.fr.captureE["%3"], g.fr.capture["%3"] = testCapture(t, "dialog_plan_ansi.txt"), testCapture(t, "dialog_plan.txt")
		},
		"his unsent text": func(g *grantHub) { g.box(t, "%3", "wait, before that") },
		"vim's normal mode": func(g *grantHub) {
			raw := testCapture(t, "prompt_normal.txt")
			g.fr.captureE["%3"], g.fr.capture["%3"] = raw, ansi.Strip(raw)
		},
		"copy mode": func(g *grantHub) { g.ft.modes = map[string]string{"%3": "1"} },
		"no prompt": func(g *grantHub) { g.fr.captureE["%3"], g.fr.capture["%3"] = "$ ls\n", "$ ls\n" },
		"another program": func(g *grantHub) {
			g.ft.panes[1].program = "fish"
		},
		"synchronized panes": func(g *grantHub) { g.synced = "1" },
		"another process":    func(g *grantHub) { g.ft.panes[1].pid = "999" },
	}
	for name, show := range screens {
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		show(g)
		if res, line := g.tryRun(t, send...); res != "no_yes" || !strings.HasPrefix(line, "ASK ") {
			t.Errorf("%s: %s %q", name, res, line)
		}
		g = newGrantHub(t)
		g.allow(t, "web", "2h")
		id, _ := proposeID(t, g.h, "tmux", send...)
		show(g)
		// He was not asked, so what he says meanwhile is no yes to it.
		g.spoke = true
		if _, r := runVoiceID(g.h, id); r.Result != "changed" {
			t.Errorf("%s, up after the proposal: %+v", name, r)
		}
		if ran := g.ft.ran(); len(ran) != 0 {
			t.Errorf("%s: ran %q", name, ran)
		}
	}
}

// Enter that did not take can be sent again, but only on the same text.
func TestVoiceStandingEnter(t *testing.T) {
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	enter := []string{"send-keys", "-t", "%3", "Enter"}
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", "go on then", "Enter"); res != "done" {
		t.Fatal(res)
	}
	g.box(t, "%3", "go on\n  then")
	if res, line := g.tryRun(t, enter...); res != "done" {
		t.Errorf("Enter on its own text: %s %q", res, line)
	}
	for _, text := range []string{"go on then, and merge it", "yes", ""} {
		g.box(t, "%3", text)
		if res, _ := g.tryRun(t, enter...); res != "no_yes" {
			t.Errorf("Enter on %q: %s", text, res)
		}
	}
}

func TestVoiceStandingEnds(t *testing.T) {
	send := []string{"send-keys", "-t", "%3", "go on then", "Enter"}
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	id, _ := proposeID(t, g.h, "tmux", send...)
	g.now = grantT0.Add(2 * time.Hour)
	g.spoke = true
	if _, r := runVoiceID(g.h, id); r.Result != "changed" || len(g.ft.ran()) != 0 {
		t.Errorf("at its end: %+v, ran %q", r, g.ft.ran())
	}
	if _, r := runVoiceID(g.h, id); r.Result != "expired" {
		t.Errorf("the same again: %+v", r)
	}
	g.spoke = false
	g.now = grantT0
	if res, _ := g.tryRun(t, send...); res != "no_yes" {
		t.Errorf("an ended one came back with the clock: %s", res)
	}
	g.allow(t, "web", "2h")
	g.now = grantT0.Add(-time.Minute)
	if res, _ := g.tryRun(t, send...); res != "no_yes" {
		t.Errorf("the clock was set back: %s", res)
	}

	revoke := func(g *grantHub, body map[string]any, code int, want string) {
		t.Helper()
		if rec := postVoice(g.h, "revoke", body); rec.Code != code || resultOf(t, rec) != want {
			t.Errorf("revoke %v: %d %s", body, rec.Code, rec.Body)
		}
	}
	for _, body := range []map[string]any{{"session": "web"}, {"all": true}} {
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		g.allow(t, "api-2", "1h")
		revoke(g, map[string]any{"session": "we"}, 200, "nothing allowed")
		id, _ := proposeID(t, g.h, "tmux", send...)
		revoke(g, body, 200, "withdrawn")
		// "Stop that" is speech after the proposal. It must not run it.
		g.spoke = true
		if _, r := runVoiceID(g.h, id); r.Result != "expired" {
			t.Errorf("the waiting proposal after %v: %+v", body, r)
		}
		g.spoke = false
		if res, _ := g.tryRun(t, send...); res != "no_yes" {
			t.Errorf("after %v: %s", body, res)
		}
		if res, _ := g.tryRun(t, "send-keys", "-t", "%2", "go on then"); (res == "done") != (body["session"] == "web") {
			t.Errorf("api-2 after %v: %s", body, res)
		}
		revoke(g, body, 200, "nothing allowed")
	}
	revoke(g, map[string]any{}, 400, "bad request")
	revoke(g, map[string]any{"session": "web", "all": true}, 400, "bad request")
}

// An unreadable transcript refuses, whatever stands.
func TestVoiceStandingNeedsTheConductor(t *testing.T) {
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	g.spokeFn = func(time.Time) (bool, error) { return false, context.DeadlineExceeded }
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", "go on then", "Enter"); res != "no_yes" {
		t.Error(res)
	}
}

func TestVoiceAllowRefusals(t *testing.T) {
	g := newGrantHub(t)
	for _, c := range []struct {
		want string
		args []string
	}{
		{"bad request", []string{"web"}}, {"bad request", []string{"", "2h"}},
		{"gone", []string{"we", "2h"}}, {"gone", []string{"web-2", "2h"}},
		{"not_allowed", []string{"voice", "2h"}}, {"not_allowed", []string{"deck", "2h"}},
		{"bad_time", []string{"web", "forever"}}, {"bad_time", []string{"web", "13h"}},
		{"bad_time", []string{"web", "-1h"}}, {"bad_time", []string{"web", "0m"}},
		{"bad_time", []string{"web", "today 3pm"}}, {"bad_time", []string{"web", "5"}},
	} {
		if rec := postVoice(g.h, "propose", map[string]any{"kind": "allow", "args": c.args}); resultOf(t, rec) != c.want {
			t.Errorf("%q: %d %s, want %s", c.args, rec.Code, rec.Body, c.want)
		}
	}
	// The session was replaced between the read-back and his yes.
	id, _ := proposeID(t, g.h, "allow", "web", "2h")
	g.ft.panes[1].pid = "999"
	g.spoke = true
	if _, r := runVoiceID(g.h, id); r.Result != "changed" || len(g.grants.list(g.now)) != 0 {
		t.Errorf("%+v", r)
	}
}

func TestParseVoiceUntil(t *testing.T) {
	day := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.Local) }
	for text, want := range map[string]time.Time{
		"90m": day(29, 18, 0), "2h": day(29, 18, 30), "1h 30m": day(29, 18, 0), "12h": day(30, 4, 30),
		"6:30pm": day(29, 18, 30), "until 6:30 PM": day(29, 18, 30), "tomorrow 4am": day(30, 4, 0), "2am": day(30, 2, 0),
	} {
		if got, ok := parseVoiceUntil(text, grantT0); !ok || !got.Equal(want) {
			t.Errorf("%q = %v %v, want %v", text, got, ok, want)
		}
	}
}

func TestVoiceCmdAllow(t *testing.T) {
	c, path, got := voiceStub(t, 200, `{"id":"abc234","lines":["ALLOW web"]}`)
	if code, out, errs := runVoiceVerb(c, "propose", "allow", "web", "tomorrow", "7am"); code != 0 || out != "PROPOSAL abc234\nALLOW web\n" || got["kind"] != "allow" ||
		!reflect.DeepEqual(got["args"], []any{"web", "tomorrow", "7am"}) {
		t.Errorf("%d %q %q sent %v", code, out, errs, got)
	}
	c, path, got = voiceStub(t, 200, `{"result":"withdrawn"}`)
	if code, out, _ := runVoiceVerb(c, "revoke", "web"); code != 0 || out != "WITHDRAWN\n" || *path != voiceRevokePath || got["session"] != "web" || got["all"] != nil {
		t.Errorf("%d %q %s %v", code, out, *path, got)
	}
	c, _, got = voiceStub(t, 200, `{"result":"withdrawn"}`)
	if runVoiceVerb(c, "revoke", "--all"); got["all"] != true || got["session"] != nil {
		t.Errorf("--all sent %v", got)
	}
	c, _, _ = voiceStub(t, 200, `{"allowed":[]}`)
	if _, out, _ := runVoiceVerb(c, "allowed"); out != "NOTHING ALLOWED\n" {
		t.Errorf("%q", out)
	}
	v := voiceAllowedView{Allowed: []voiceAllowed{{"api-2", grantT0.Add(2 * time.Hour), ""}, {"web", grantT0.Add(time.Hour), "the session is asleep"}}}
	if out := renderAllowed(v, grantT0); out != "ALLOWED api-2 (api two) until 6:30 PM\nALLOWED web (web) until 5:30 PM, not usable now: the session is asleep\n" {
		t.Errorf("%q", out)
	}
}

// Enter goes in only once the prompt holds just that text.
func TestVoiceStandingPressesEnterOnlyOnItsText(t *testing.T) {
	send := []string{"send-keys", "-t", "%3", "go on then", "Enter"}
	entered := func(g *grantHub) bool {
		for _, a := range g.ft.ran() {
			if strings.HasSuffix(strings.TrimSpace(strings.Join(a, " ")), " Enter") {
				return true
			}
		}
		return false
	}
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	if res, _ := g.tryRun(t, send...); res != "done" || !entered(g) {
		t.Fatalf("%s, ran %q", res, g.ft.ran())
	}
	for name, onType := range map[string]func(g *grantHub){
		"a permission prompt came up": func(g *grantHub) { g.fr.commandPane(t, "%3", "go test ./...") },
		"he typed too":                func(g *grantHub) { g.box(t, "%3", "go on then wait") },
		"withdrawn meanwhile":         func(g *grantHub) { g.grants.revoke("web", g.now) },
		"its time ran out":            func(g *grantHub) { g.now = g.now.Add(3 * time.Hour) },
		"it began to wrap up":         func(g *grantHub) { g.phase = "wrapup" },
	} {
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		g.onType = func() { onType(g) }
		if res, _ := g.tryRun(t, send...); res != "typed, not submitted" || entered(g) {
			t.Errorf("%s: %s, ran %q", name, res, g.ft.ran())
		}
	}
	g = newGrantHub(t)
	g.allow(t, "web", "2h")
	g.deaf = true
	if res, _ := g.tryRun(t, send...); res != "typed, not submitted" || entered(g) {
		t.Errorf("no echo: %s, ran %q", res, g.ft.ran())
	}
}

// Long text goes in as say sends it, so Claude does not take it for a paste.
func TestVoiceStandingTypesInPieces(t *testing.T) {
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	text := strings.TrimSpace(strings.Repeat("caf\u00e9 au lait ", 60))
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", text, "Enter"); res != "done" {
		t.Fatal(res)
	}
	got := ""
	for _, a := range g.ft.ran() {
		if last := a[len(a)-1]; last != "Enter" {
			if len(last) > 400 {
				t.Errorf("a piece of %d bytes", len(last))
			}
			got += last
		}
	}
	if got != text {
		t.Errorf("typed %q", got)
	}
	// A dialog after the first piece gets none of the rest.
	g = newGrantHub(t)
	g.allow(t, "web", "2h")
	g.onType = func() { g.fr.commandPane(t, "%3", "go test ./...") }
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", text, "Enter"); res != "typed, not submitted" || len(g.ft.ran()) != 1 {
		t.Errorf("%s, ran %d commands", res, len(g.ft.ran()))
	}
}

func TestVoiceStandingNeedsAConductor(t *testing.T) {
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	id, _ := proposeID(t, g.h, "tmux", "send-keys", "-t", "%3", "go on then", "Enter")
	g.fleet.publish(swSnapshot{Lobby: "deck", Sessions: []swSession{idleSess("web", "%3", remoteT0)}}, RateLimits{}, false, nil, remoteT0)
	if _, r := runVoiceID(g.h, id); r.Result != "changed" || len(g.ft.ran()) != 0 {
		t.Errorf("%+v, ran %q", r, g.ft.ran())
	}
}

// Setting the clock back does not add time, and a revoke wins over an allow
// that was already on its way.
func TestVoiceGrantsClockAndRevoke(t *testing.T) {
	var gs voiceGrants
	now := time.Now()
	g := voiceGrant{session: "web", at: now.Round(0), until: now.Round(0).Add(time.Hour), began: now}
	if !gs.put(g, gs.mark()) || !gs.stands(g, now.Add(59*time.Minute)) {
		t.Fatal("not in force")
	}
	// An hour on by the monotonic clock, whatever the wall clock says.
	g.until, g.began = now.Round(0).Add(time.Hour), now.Add(-time.Hour)
	gs.put(g, gs.mark())
	if _, ok := gs.live("web", now.Add(time.Minute)); ok {
		t.Error("the wall clock gave it more time")
	}
	mark := gs.mark()
	gs.revoke("", now)
	if gs.put(g, mark) || len(gs.list(now)) != 0 {
		t.Error("granted after it was withdrawn")
	}
}

// On a call he says things that are no yes to this. A covered run stays the
// careful one, and a lone Enter after it is still covered.
func TestVoiceStandingWhileHeTalks(t *testing.T) {
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	g.spoke = true
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", "-l", "continue"); res != "done" {
		t.Fatal(res)
	}
	g.spoke = false
	if res, line := g.tryRun(t, "send-keys", "-t", "%3", "Enter"); res != "done" {
		t.Errorf("Enter after it: %s %q", res, line)
	}
	g = newGrantHub(t)
	g.allow(t, "web", "2h")
	g.spoke = true
	g.onType = func() { g.fr.commandPane(t, "%3", "go test ./...") }
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", "go on then", "Enter"); res != "typed, not submitted" || len(g.ft.ran()) != 1 {
		t.Errorf("a prompt came up: %s, ran %q", res, g.ft.ran())
	}
}

func TestVoiceTmuxWarnsOfTextReadAsAKey(t *testing.T) {
	g := newGrantHub(t)
	for text, want := range map[string]bool{"User 42 cannot log in": true, "0x3 stop that": true, "the user 42 is out": false} {
		_, lines := proposeID(t, g.h, "tmux", "send-keys", "-t", "%3", text, "Enter")
		if got := strings.Contains(strings.Join(lines, "\n"), "read that text as a key"); got != want {
			t.Errorf("%q: %q", text, lines)
		}
	}
}

// A wrap-up's own question is always his to answer, so no permission covers
// anything typed while the session closes, whichever phase that is in.
func TestVoiceStandingNeverAnswersAWrapUp(t *testing.T) {
	send := []string{"send-keys", "-t", "%3", "yes, delete them", "Enter"}
	show := func(g *grantHub, closing string) {
		voice := idleSess("voice", "%4", remoteT0)
		voice.VoiceConductor = true
		web := idleSess("web", "%3", remoteT0)
		web.Closing = closing
		g.fleet.publish(swSnapshot{Lobby: "deck", Sessions: []swSession{web, voice}}, RateLimits{}, false, nil, remoteT0)
	}
	for _, phase := range []string{"wrapup", "blocked", "ready", "exiting", "direct"} {
		// The lobby's list has it, or only the head does yet.
		for from, start := range map[string]func(*grantHub){
			"list": func(g *grantHub) { show(g, phase) },
			"head": func(g *grantHub) { g.phase = phase },
		} {
			g := newGrantHub(t)
			g.allow(t, "web", "2h")
			start(g)
			if res, line := g.tryRun(t, send...); res != "no_yes" || !strings.HasPrefix(line, "ASK ") {
				t.Errorf("%s in the %s: %s %q", phase, from, res, line)
			}
			g = newGrantHub(t)
			g.allow(t, "web", "2h")
			id, _ := proposeID(t, g.h, "tmux", send...)
			start(g)
			if _, r := runVoiceID(g.h, id); r.Result != "changed" || len(g.ft.ran()) != 0 {
				t.Errorf("%s in the %s since: %+v, ran %q", phase, from, r, g.ft.ran())
			}
		}
	}
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	g.fleet.publish(swSnapshot{Lobby: "deck", Sessions: []swSession{idleSess("api-2", "%2", remoteT0)}}, RateLimits{}, false, nil, remoteT0)
	if why := g.voiceClosingWhy(context.Background(), "web"); why == "" {
		t.Error("a session that is not listed is covered")
	}

	// Nobody to ask whether it is wrapping up.
	for name, do := range map[string]func(*grantHub){
		"no head": func(g *grantHub) {
			voice, web := idleSess("voice", "%4", remoteT0), idleSess("web", "%3", remoteT0)
			voice.VoiceConductor, web.HeadPane = true, ""
			g.fleet.publish(swSnapshot{Lobby: "deck", Sessions: []swSession{web, voice}}, RateLimits{}, false, nil, remoteT0)
		},
		"its head has gone": func(g *grantHub) { g.headGone = true },
	} {
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		do(g)
		if res, line := g.tryRun(t, send...); res != "no_yes" || !strings.Contains(line, "couldn't be checked") {
			t.Errorf("%s: %s %q", name, res, line)
		}
	}
}

// A wrap-up that begins as a lone Enter goes in gets no answer by it.
func TestVoiceStandingEnterWhileAWrapUpBegins(t *testing.T) {
	g := newGrantHub(t)
	g.allow(t, "web", "2h")
	if res, _ := g.tryRun(t, "send-keys", "-t", "%3", "go on then"); res != "done" {
		t.Fatal(res)
	}
	ran, live, asked := len(g.ft.ran()), g.tmuxFn, 0
	id, _ := proposeID(t, g.h, "tmux", "send-keys", "-t", "%3", "Enter")
	g.tmuxFn = func(ctx context.Context, args ...string) (voiceTmuxOut, error) {
		if args[len(args)-1] == headPhaseFormat {
			if asked++; asked > 1 {
				g.phase = "wrapup"
			}
		}
		return live(ctx, args...)
	}
	if _, r := runVoiceID(g.h, id); r.Result != "changed" || len(g.ft.ran()) != ran {
		t.Errorf("%+v after %d looks, ran %q", r, asked, g.ft.ran()[ran:])
	}
}

// The list has all that stands, and says what can't be used at the moment.
func TestVoiceAllowedListsWhatStands(t *testing.T) {
	for name, tc := range map[string]struct {
		do     func(*grantHub)
		stands bool
		idle   string
	}{
		"as it was":       {nil, true, ""},
		"another process": {func(g *grantHub) { g.ft.panes[1].pid = "999" }, false, ""},
		"off the list": {func(g *grantHub) {
			g.fleet.publish(swSnapshot{Lobby: "deck"}, RateLimits{}, false, nil, remoteT0)
		}, true, "its Claude can't be found"},
		"asleep": {func(g *grantHub) {
			web := idleSess("web", "%3", remoteT0)
			web.Sleeping = true
			g.fleet.publish(swSnapshot{Lobby: "deck", Sessions: []swSession{web}}, RateLimits{}, false, nil, remoteT0)
		}, true, "the session is asleep"},
	} {
		g := newGrantHub(t)
		g.allow(t, "web", "2h")
		if tc.do != nil {
			tc.do(g)
		}
		body := serve(g.h, remoteReq("GET", "/remote/voice/allowed", "", remoteTestToken)).Body.String()
		if listed := strings.Contains(body, `"web"`); listed != tc.stands || strings.Contains(body, `"idle"`) != (tc.idle != "") || !strings.Contains(body, tc.idle) {
			t.Errorf("%s: %s", name, body)
		}
		if _, ok := g.grants.live("web", g.now); ok != tc.stands {
			t.Errorf("%s: stands %v", name, ok)
		}
	}
}
