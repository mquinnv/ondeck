package main

import (
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestWebRemoteHTMLHasPalette(t *testing.T) {
	page := string(webRemoteHTML)
	if !strings.Contains(page, "const WebPalette") {
		t.Fatal("served page lacks const WebPalette")
	}
	if strings.Contains(page, "@@WEBPALETTE@@") {
		t.Fatal("served page still has the splice marker")
	}
}

func TestWebPaletteJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "--test", "webpalette_test.mjs").CombinedOutput(); err != nil {
		t.Fatalf("node tests failed: %v\n%s", err, out)
	}
}

// The web palette ranks nothing of its own: over the same sessions, actions
// and queries its scores are the lobby's.
func TestWebPaletteMatchesLobby(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	sessions := []swSession{
		{Name: "remix-3"},
		{Name: "api-refactor"},
		{Name: "s-w swap"},
		{Name: "newWave"},
		{Name: "Ünïcode-session"},
		{Name: "quiet", PRNumber: 311, Topic: "New Ünicode checks", Prompt: "fix the api retry, then swap"},
	}
	actions := switcherNewActions()
	queries := []string{"n", "N", "new", "sw", "rf", "311", "#", "#31", "api r", "ü", "zzz"}

	type session struct {
		Name   string `json:"name"`
		PR     string `json:"pr,omitempty"`
		Topic  string `json:"topic,omitempty"`
		Prompt string `json:"prompt,omitempty"`
	}
	type action struct {
		Label string   `json:"label"`
		Match []string `json:"match"`
		Keys  string   `json:"keys"`
	}
	var in struct {
		Sessions []session `json:"sessions"`
		Actions  []action  `json:"actions"`
		Queries  []string  `json:"queries"`
	}
	in.Queries = queries
	for _, s := range sessions {
		pr := ""
		if s.PRNumber > 0 {
			pr = "#" + strconv.Itoa(s.PRNumber)
		}
		in.Sessions = append(in.Sessions, session{s.Name, pr, s.Topic, s.Prompt})
	}
	for _, a := range actions {
		in.Actions = append(in.Actions, action{a.label, a.match, a.keys})
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}

	// One row of scores per query: every session, then every action.
	cmd := exec.Command(node, "-e", `
const P = require('./webpalette.js');
const { sessions, actions, queries } = JSON.parse(require('fs').readFileSync(0, 'utf8'));
console.log(JSON.stringify(queries.map(q => [
  ...sessions.map(s => P.sessionScore(s, q)),
  ...actions.map(a => P.actionScore(a, q)),
])));`)
	cmd.Stdin = strings.NewReader(string(data))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var got [][]int
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("node output %q: %v", out, err)
	}
	if len(got) != len(queries) {
		t.Fatalf("got %d rows for %d queries", len(got), len(queries))
	}
	for i, q := range queries {
		if len(got[i]) != len(sessions)+len(actions) {
			t.Fatalf("query %q: %d scores", q, len(got[i]))
		}
		for j, s := range sessions {
			if want := switcherSessionScore(s, q); got[i][j] != want {
				t.Errorf("query %q, session %q: web %d, lobby %d", q, s.Name, got[i][j], want)
			}
		}
		for j, a := range actions {
			if want, g := switcherActionScore(a, q), got[i][len(sessions)+j]; g != want {
				t.Errorf("query %q, action %q: web %d, lobby %d", q, a.label, g, want)
			}
		}
	}
}
