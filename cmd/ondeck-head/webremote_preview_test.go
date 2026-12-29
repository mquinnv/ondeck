package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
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
	// The conversation view's own cases (previewTranscripts has their text).
	guide := mk("style-guide", "Idle", "%7")
	trip := mk("trip-plan", "Asking", "%8")
	plan := mk("readme-plan", "Asking", "%9")
	fetch := mk("fetch-prompt", "Awaiting", "%10")
	account := mk("other-account", blockedPublishPrefix+blockedAccount, "%11")
	fresh := mk("brand-new", "Idle", "%12")
	planOdd := mk("plan-reworded", "Asking", "%13")
	fleet := newWebFleet()
	fleet.publish(swSnapshot{Sessions: []swSession{api, schema, docsS, build, old, long, guide, trip, plan, fetch, account, fresh, planOdd}}, rl, true, windows, now, accounts...)
	r, ft, h := newTestRemote(t, fleet, previewSuggester{})
	// Escapes kept, as capture -e gives them, so the page draws the colors.
	ft.screens["%1"] = readFixture(t, "dialog_permit_bash_ansi.txt")
	ft.screens["%2"] = readFixture(t, "dialog_ask_single_ansi.txt")
	ft.screens["%3"] = docs
	ft.screens["%4"] = "● Running the build...\n"
	ft.screens["%5"] = idleScreen("")
	ft.screens["%6"] = idleScreen("")
	ft.screens["%7"] = idleScreen("")
	ft.screens["%8"] = readFixture(t, "dialog_ask_two_questions_ansi.txt")
	ft.screens["%9"] = readFixture(t, "dialog_plan_ansi.txt")
	// A prompt whose title the page has no layout for.
	ft.screens["%10"] = strings.Replace(readFixture(t, "dialog_permit_bash.txt"), "\n Bash command\n", "\n Fetch\n", 1)
	ft.screens["%11"] = readFixture(t, "dialog_account.txt")
	ft.screens["%12"] = idleScreen("")
	// A plan's prompt in words the page has no layout for.
	ft.screens["%13"] = strings.Replace(readFixture(t, "dialog_plan.txt"), "is ready to execute. Would you like to proceed?", "can start now. Go ahead?", 1)
	r.convo = newConvoStore(previewTranscripts(t))
	r.sleep = time.Sleep
	// What trip-plan's hooks recorded: both of its questions.
	ask, _ := json.Marshal(askMarker{SessionID: "trip", Questions: []askQuestion{
		{Question: "Which size do you want?", Options: []askOption{{Label: "Small", Description: "Small size"}, {Label: "Large", Description: "Large size"}}},
		{Question: "Which shape do you want?", Options: []askOption{{Label: "Round", Description: "Round shape"}, {Label: "Square", Description: "Square shape"}}},
	}})
	for path, blob := range map[string][]byte{
		filepath.Join(paneMapDir(), "8.json"):      []byte(`{"session_id":"trip"}`),
		filepath.Join(askMarkerDir(), "trip.json"): ask,
	} {
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, blob, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stop := make(chan struct{})
	defer close(stop)
	go r.runWaiting(stop)
	// Esc or a choice closes a dialog, as in a real session, except that a
	// real two-question one goes on to its second question at a choice.
	ft.onKeys = func(pane, key string) {
		list := fleet.rawSessions()
		i := slices.IndexFunc(list, func(s swSession) bool { return s.ClaudePane == pane })
		if i < 0 || !remoteDialog(list[i].State) || key != "Escape" && (key < "1" || key > "3") {
			return
		}
		list = slices.Clone(list)
		list[i].State, list[i].Since = "Idle", time.Now()
		ft.screens[pane] = idleScreen("")
		fleet.publish(swSnapshot{Sessions: list}, rl, true, windows, now, accounts...)
	}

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
// (api-refactor), a long one up to a question (schema-pick), an idle one
// whose last text is the focus message (docs-pass), a busy one that gains a
// line every 3 seconds (phenix-build), one with every kind of formatting over
// 300 older turns (style-guide), and ones up to a two-question ask
// (trip-plan), a plan (readme-plan), an unrecognised prompt
// (fetch-prompt) and one about a plan (plan-reworded). brand-new has none.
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

	busyLines := []string{
		userLine("Run the whole build and tell me what is slow."),
		assistantLine("Starting with the module graph, then each package in turn."),
	}
	for i := 1; i <= 20; i++ {
		busyLines = append(busyLines, tool("Bash", in("command", fmt.Sprintf("go vet ./internal/pkg%03d", i))),
			tool("Read", in("file_path", fmt.Sprintf("/work/app/internal/pkg%03d/doc.go", i))),
			assistantLine(fmt.Sprintf("Package %d vets clean. Its tests come next, once the graph is warm.", i)))
	}
	busy := writeTranscriptLines(t, busyLines...)
	go func() {
		for i := 1; ; i++ {
			time.Sleep(3 * time.Second)
			line := tool("Bash", in("command", fmt.Sprintf("go build ./internal/pkg%03d", i)))
			if i%2 == 0 {
				line = assistantLine(fmt.Sprintf("Package %d built in %d ms. Nothing stands out yet.", i/2, 180+i*7%90))
			}
			f, err := os.OpenFile(busy, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return // the test's directory is gone
			}
			fmt.Fprintln(f, line)
			f.Close()
		}
	}()

	var guide []string
	for i := 1; i <= 300; i++ {
		guide = append(guide, userLine(fmt.Sprintf("Older question %d: does section %d still hold?", i, i)))
		if i%3 == 0 {
			guide = append(guide, tool("Read", in("file_path", fmt.Sprintf("/work/guide/section_%03d.md", i))), tool("Grep", in("pattern", "deprecated")))
		}
		guide = append(guide, assistantLine(fmt.Sprintf("Section %d still holds. It was last changed in release %d, and nothing since touches it.", i, i/10+1)))
	}
	guide = append(guide,
		`{"type":"system","subtype":"compact_boundary","content":"Conversation compacted"}`,
		userLine("Show me every kind of formatting the guide uses,\non one page."),
		tool("Read", in("file_path", "/work/guide/formatting.md")),
		tool("Grep", in("pattern", "^#+ ")),
		tool("Bash", in("command", "wc -l guide/*.md | sort -n | tail -5")),
		assistantLine(previewMarkdown),
		userLine("And one very long line?"),
		assistantLine(strings.Repeat("abcdefghij", 500)),
		assistantLine("That is all of it. Want it as a page in the guide?"),
	)

	trip := writeTranscriptLines(t,
		userLine("Order the sample parts. Ask me if anything is unclear."),
		assistantLine("The order form needs a size and a shape, and the request has neither."),
		tool("AskUserQuestion", map[string]any{"questions": []any{in("question", "Which size do you want?"), in("question", "Which shape do you want?")}}),
	)
	plan := writeTranscriptLines(t,
		userLine("Add a line to the README. Plan it first."),
		tool("Read", in("file_path", "/work/app/README.md")),
		tool("ExitPlanMode", in("plan", "# Add one line to README.md\n\n1. Enter a worktree named `readme-add-line`.\n2. Append **one line** to the end of `README.md`, creating the file if it doesn't exist.\n3. Verify:\n\n   ```sh\n   tail -n 1 README.md\n   git diff README.md\n   ```\n\n## Not in this plan\n\n- Any other file\n- Pushing the branch")),
	)
	fetch := writeTranscriptLines(t,
		userLine("Read the release notes and tell me what changed."),
		assistantLine("I'll fetch the page."),
	)

	byPane := map[string]string{"%1": api, "%2": writeTranscriptLines(t, long...), "%3": docs, "%4": busy,
		"%7": writeTranscriptLines(t, guide...), "%8": trip, "%9": plan, "%10": fetch, "%13": plan}
	return func(pane string) (string, bool) {
		path, ok := byPane[pane]
		return path, ok
	}
}

// previewMarkdown uses every construct the page formats.
const previewMarkdown = "# Formatting in the guide\n\nA paragraph with **bold**, *italic*, ~~struck~~ and `inline code`, a [link](https://example.com/guide) and a bare one: https://example.com/a/rather/long/path/that/has/to/break/somewhere/on/a/phone.\n\n" +
	"## Lists\n\n- First point, long enough that it wraps on a phone and shows how the second line hangs under the first\n- Second point\n  - Nested under it\n  - And another\n- Third point\n\n1. Build\n2. Test\n3. Ship\n\n- [x] Write the draft\n- [ ] Review it\n\n" +
	"### Code\n\n```go\nfunc (c *convoStore) stamp(pane string) (st convoStamp, lastText string, ok bool) { return c.read(pane, time.Now()) }\n\nvar held = 800\n```\n\n" +
	"> Quoted text, with a second sentence so that it runs on to another line when the page is narrow.\n\n" +
	"| Package | Tests | Time | Notes |\n|---|--:|:-:|---|\n| cmd/ondeck-head | 812 | 80 s | The slow one; most of it is the terminal fixtures |\n| internal/state | 64 | 1 s | Fine | an extra cell |\n\n---\n\n#### What is not formatted\n\nTags stay text: <b>not bold</b>, and [this](javascript:alert(1)) is no link.\n"

// previewSuggester drafts what the model would for each pane: a key pick for
// a pane at a dialog (its first numbered option, named as the screen names
// it), and text replies for a plain prompt, so the page shows the pick as a
// mark on the answer and the replies as chips. The lobby stamps the question
// the screen asks on the draft itself. The text is invented.
type previewSuggester struct{}

var previewFirstOption = regexp.MustCompile(`(?m)^\W*1\.\s+(\S.*)$`)

func (previewSuggester) SuggestWebReplies(_ context.Context, _ swSession, screen string, _ []string) ([]remoteSuggestion, error) {
	if m := previewFirstOption.FindStringSubmatch(ansi.Strip(screen)); m != nil {
		return []remoteSuggestion{{Label: strings.TrimSpace(m[1]), Key: "1"}}, nil
	}
	return []remoteSuggestion{
		{Label: "Continue", Text: "Continue with the plan"},
		{Label: "Hold", Text: "No, stop and wait for me"},
	}, nil
}

// The preview's invented drafts fit the pane: a key pick at a dialog, text
// replies at a plain prompt (the cleaner drops the wrong kind for each).
func TestPreviewSuggesterFitsPane(t *testing.T) {
	var g previewSuggester
	got, _ := g.SuggestWebReplies(context.Background(), swSession{}, readFixture(t, "dialog_permit_bash.txt"), nil)
	if len(got) != 1 || got[0].Key != "1" || got[0].Label == "" || got[0].Text != "" {
		t.Errorf("dialog draft = %+v, want one key pick named after option 1", got)
	}
	got, _ = g.SuggestWebReplies(context.Background(), swSession{}, idleScreen(""), nil)
	if len(got) != 2 || got[0].Key != "" || got[0].Text == "" {
		t.Errorf("prompt draft = %+v, want text replies", got)
	}
}
