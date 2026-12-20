package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRemotePreviewServer serves the real remote page over fake sessions, for
// visual checks. It is skipped unless CLAUDEMUX_REMOTE_PREVIEW names a listen
// address:
//
//	CLAUDEMUX_REMOTE_PREVIEW=127.0.0.1:7499 go test ./cmd/ondeck-head -run TestRemotePreviewServer -timeout 0
//
// then open http://127.0.0.1:7499/remote#token=0123456789abcdef-test
func TestRemotePreviewServer(t *testing.T) {
	addr := os.Getenv("CLAUDEMUX_REMOTE_PREVIEW")
	if addr == "" {
		t.Skip("set CLAUDEMUX_REMOTE_PREVIEW=127.0.0.1:7499 to serve the preview")
	}
	var scroll []string
	for i := 1; i <= 120; i++ {
		scroll = append(scroll, fmt.Sprintf("  scrollback line %03d: building the docs index", i))
	}
	docs := strings.Join(scroll, "\n") + "\n" + idleScreen("")

	since := time.Now().Add(-3 * time.Minute)
	mk := func(name, state, pane string) swSession {
		return swSession{Name: name, State: state, Since: since, Context: 42, ClaudePane: pane,
			Model: "opus", Topic: name, Summary: "Working on " + name}
	}
	api := mk("api-refactor", "Awaiting", "%1")
	schema := mk("schema-pick", "Asking", "%2")
	docsS := mk("docs-pass", "Idle", "%3")
	build := mk("phenix-build", "Thinking", "%4")
	old := mk("old-spike", "Idle", "%5")
	old.Deferred = true
	old.DeferReason = "waiting on the schema review"
	withPR := func(s *swSession, n int, st PRStatus) {
		s.PRRepo, s.PRNumber, s.PRStatus, s.PRStatusKnown = "acme/app", n, st, true
	}
	withPR(&api, 101, PRStatus{State: "OPEN", Checks: prChecksPass})
	withPR(&schema, 102, PRStatus{State: "OPEN", Draft: true, Checks: prChecksPending})
	withPR(&build, 103, PRStatus{State: "OPEN", Checks: prChecksFail})
	withPR(&old, 99, PRStatus{State: "MERGED"})
	long := mk("crm-901-softphone-hold-call-waiting", "Idle", "%6")
	withPR(&long, 1085, PRStatus{State: "CLOSED"})
	// Projects, for the sidebar's group-by-project view; docs-pass has none.
	api.Project, schema.Project, old.Project = "acme-app", "acme-app", "acme-app"
	build.Project, long.Project = "phenix", "phenix"
	build.Emoji, long.Emoji = "📞", "📞"

	// What a real fleet looks like: one project description shared by every
	// session in the repo, with the topic and summary telling them apart; and
	// one session too new to have either, which shows its prompt.
	const desc = "Order service behind the storefronts"
	api.Description, api.Topic, api.Summary = desc, "flaky handler tests on ci", "swapping the real ticker for the injected sleep; about to leave the marker file"
	schema.Description, schema.Topic, schema.Summary = desc, "orders schema v2 pick", "compared both schemas; asking which one to keep"
	docsS.Description, docsS.Topic, docsS.Summary = desc, "", ""
	docsS.Prompt = "rebuild the docs index and tell me which pages still link to the old API"

	// The header's meters. CLAUDEMUX_REMOTE_PREVIEW_ACCOUNTS=1 draws them for
	// two accounts instead of one.
	now := time.Now()
	var rl RateLimits
	rl.FiveHour.UsedPercent, rl.FiveHour.ResetsAt = 38, now.Add(2*time.Hour+10*time.Minute)
	rl.SevenDay.UsedPercent, rl.SevenDay.ResetsAt = 61, now.Add(3*24*time.Hour)
	windows := []ModelWindow{{Name: "Fable", UsedPercent: 24, ResetsAt: now.Add(3 * 24 * time.Hour)}}
	var accounts []webAccountFacts
	if os.Getenv("CLAUDEMUX_REMOTE_PREVIEW_ACCOUNTS") != "" {
		other := rl
		other.FiveHour.UsedPercent, other.SevenDay.UsedPercent = 4, 88
		accounts = []webAccountFacts{
			{Name: "work", Color: "#ff4d4d", RL: rl, RLOK: true, Windows: windows},
			{Name: "personal", Color: "#ffd24d", RL: other, RLOK: true, Windows: windows},
		}
	}
	fleet := newWebFleet()
	fleet.publish(swSnapshot{Sessions: []swSession{api, schema, docsS, build, old, long}}, rl, true, windows, now, accounts...)
	r, ft, h := newTestRemote(t, fleet, &fakeSuggester{out: []remoteSuggestion{
		{Label: "Continue", Text: "Continue with the plan"},
		{Label: "Hold", Text: "No, stop and wait for me"},
	}})
	// Escapes kept, as capture -e gives them, so the page draws the colors.
	ft.screens["%1"] = readFixture(t, "dialog_permit_bash_ansi.txt")
	ft.screens["%2"] = readFixture(t, "dialog_ask_single_ansi.txt")
	ft.screens["%3"] = docs
	ft.screens["%4"] = "● Running the build...\n"
	ft.screens["%5"] = idleScreen("")
	ft.screens["%6"] = idleScreen("")
	r.convo = newConvoStore(previewTranscripts(t))

	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "127.0.0.1:5555"
		r.Host = "localhost:7474"
		h.ServeHTTP(w, r)
	})
	t.Logf("serving http://%s/remote#token=%s", addr, testRemoteToken)
	if err := http.ListenAndServe(addr, wrapped); err != nil {
		t.Fatal(err)
	}
}

// previewTranscripts writes the preview's conversations as transcripts and
// finds them by pane: a run up to a permission with messages queued
// (api-refactor), a long one up to a question (schema-pick), and an idle one
// whose last text is the focus message (docs-pass).
func previewTranscripts(t *testing.T) func(pane string) (string, bool) {
	tool := func(name string, input map[string]any) string {
		b, err := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "toolu_" + name, "name": name, "input": input},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	in := func(key, value string) map[string]any { return map[string]any{key: value} }
	queued := func(text string) string {
		return fmt.Sprintf(`{"type":"queue-operation","operation":"enqueue","content":%q}`, text)
	}

	api := writeTranscriptLines(t,
		userLine("The handler tests are flaky on CI. Find out why, fix it, and leave a marker file so I know the spike ran."),
		assistantLine("I'll start by reading the handler and its test to see where timing could leak in."),
		tool("Read", in("file_path", "/work/app/webremote.go")),
		tool("Grep", in("pattern", `time\.Sleep|ticker`)),
		assistantLine("The test waits on a real ticker. Swapping it for the injected sleep makes it deterministic:\n\n```go\nr.sleep = ft.sleep\nr.convo = nil\n```\n\nThat matches how `newTestRemote` builds the other fakes."),
		tool("Edit", in("file_path", "/work/app/webremote_test.go")),
		assistantLine("The tests pass locally now. Next I'll create the marker file you asked for."),
		tool("Bash", in("command", "touch spike-marker.txt")),
		queued("also run the whole package with -race before you stop"),
		queued("and don't push yet"),
	)

	long := []string{userLine("Compare the two order schemas and recommend one.")}
	for i := 1; i <= 120; i++ {
		switch i % 3 {
		case 0:
			long = append(long, assistantLine(fmt.Sprintf("Step %d: compared the two schemas; the second keeps the foreign keys but drops the audit columns.", i)))
		case 1:
			long = append(long, tool("Read", in("file_path", fmt.Sprintf("/work/app/%04d_schema.sql", i))))
		default:
			long = append(long, tool("Bash", in("command", fmt.Sprintf(`psql -c '\d+ orders_v%d' --no-psqlrc --pset=pager=off --set ON_ERROR_STOP=1 | head -40`, i))))
		}
		if i%40 == 0 {
			long = append(long, userLine(fmt.Sprintf("Keep going, batch %d next.", i/40+1)))
		}
	}
	long = append(long, tool("AskUserQuestion", map[string]any{"questions": []any{in("question", "Which colour do you choose?")}}))

	docs := writeTranscriptLines(t,
		userLine("Rebuild the docs index and check the links."),
		tool("Bash", in("command", "make docs-index")),
		assistantLine("Rebuilding now; this takes about a minute."),
		tool("Bash", in("command", "make linkcheck")),
		assistantLine("The docs index is rebuilt: 120 pages, no broken links. Want me to publish it?"),
	)

	byPane := map[string]string{"%1": api, "%2": writeTranscriptLines(t, long...), "%3": docs}
	return func(pane string) (string, bool) {
		path, ok := byPane[pane]
		return path, ok
	}
}
