package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func runVoiceVerb(c *voiceClient, verb string, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := c.run(context.Background(), verb, args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestVoiceCmdErrors(t *testing.T) {
	// RF 5: no token.
	code, out, errs := runVoiceVerb(&voiceClient{base: "http://127.0.0.1:1", http: http.DefaultClient}, "next")
	if code != 1 || out != "" || errs != "ondeck voice: ONDECK_REMOTE_TOKEN isn't set\n" {
		t.Errorf("no token: code %d out %q err %q", code, out, errs)
	}
	// Nothing listening.
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close()
	code, out, errs = runVoiceVerb(&voiceClient{base: base, token: "t", http: http.DefaultClient}, "next")
	if code != 1 || out != "" || errs != "ondeck voice: the lobby isn't running or web.listen is off\n" {
		t.Errorf("refused: code %d out %q err %q", code, out, errs)
	}
}

func TestVoiceCmdAnswerAndRefusal(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Path != "/remote/voice/answer" {
			t.Errorf("bad request %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		json.NewDecoder(r.Body).Decode(&got)
		if got["option"] == "key:9" {
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"result":"desk"}`))
			return
		}
		w.Write([]byte(`{"result":"sent"}`))
	}))
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}

	if code, out, _ := runVoiceVerb(c, "answer", "ondeck-3", "ep1", "key:1"); code != 0 || out != "SENT\n" || got["session"] != "ondeck-3" || got["option"] != "key:1" {
		t.Errorf("answer: code %d out %q body %v", code, out, got)
	}
	if code, out, _ := runVoiceVerb(c, "say", "ondeck-3", "ep1", "yes", "please"); code != 0 || out != "SENT\n" || got["text"] != "yes please" {
		t.Errorf("say: code %d out %q body %v", code, out, got)
	}
	if code, out, errs := runVoiceVerb(c, "answer", "ondeck-3", "ep1", "key:9"); code != 1 || out != "" || errs != "ondeck voice: refused (desk)\n" {
		t.Errorf("refused: code %d out %q err %q", code, out, errs)
	}
}

// Something reached the pane but was not confirmed: not a refusal, but not
// SENT either. A server error stays a refusal.
func TestVoiceCmdUnconfirmedOutcomes(t *testing.T) {
	for _, c := range []struct {
		code      int
		result    string
		exit      int
		out, errs string
	}{
		{409, "unverified", 0, "PRESSED, NOT CONFIRMED\n", ""},
		{409, "stuck", 0, "PRESSED, NOT CONFIRMED\n", ""},
		{409, "typed", 0, "TYPED, NOT SUBMITTED\n", ""},
		{500, "error", 1, "", "ondeck voice: refused (error)\n"},
		{409, "changed", 1, "", "ondeck voice: refused (changed)\n"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.code)
			w.Write([]byte(`{"result":"` + c.result + `"}`))
		}))
		vc := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
		for _, args := range [][]string{{"answer", "a", "ep", "key:1"}, {"say", "a", "ep", "go"}} {
			if code, out, errs := runVoiceVerb(vc, args[0], args[1:]...); code != c.exit || out != c.out || errs != c.errs {
				t.Errorf("%s %s: code %d out %q err %q, want %d %q %q", c.result, args[0], code, out, errs, c.exit, c.out, c.errs)
			}
		}
		srv.Close()
	}
}

func TestVoiceCmdListAndNext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/remote/fleet":
			w.Write([]byte(`{"sessions":[{"name":"ondeck-3","state":"idle","waiting":true},{"name":"remix-6","state":"working"}]}`))
		case "/remote/voice/next":
			w.Write([]byte(`{"working":2,"queue":{"pos":0,"total":0},"detail":null}`))
		}
	}))
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
	if _, out, _ := runVoiceVerb(c, "list"); out != "SESSION ondeck-3 (ondeck three): waiting\nSESSION remix-6 (remix six): working\n" {
		t.Errorf("list: %q", out)
	}
	if _, out, _ := runVoiceVerb(c, "next"); out != "NOTHING WAITING, 2 working, 0 at the desk\n" {
		t.Errorf("next: %q", out)
	}
}

// watch reports each desk episode once, however many polls list it, and a
// new episode of the same session again.
func TestVoiceWatchDesk(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		desk := map[int32]string{
			1: `[{"session":"remix-6","note":"needs the desk: a merge","episode":"D1"}]`,
			2: `[{"session":"remix-6","note":"needs the desk: a merge","episode":"D1"},{"session":"api","note":"answer at the desk","episode":"D2"}]`,
			3: `[{"session":"remix-6","note":"needs the desk: a deploy","episode":"D3"}]`,
		}[n.Add(1)]
		if desk == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write([]byte(`{"detail":null,"desk_waiting":` + desk + `}`))
	}))
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
	var out, errb bytes.Buffer
	c.watch(context.Background(), time.Millisecond, &out, &errb)
	want := "DESK remix-6 (remix six): needs the desk: a merge\n" +
		"DESK api (api): answer at the desk\n" +
		"DESK remix-6 (remix six): needs the desk: a deploy\n"
	if out.String() != want {
		t.Errorf("out %q, want %q", out.String(), want)
	}
}

func TestVoiceWatchDedupes(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := n.Add(1)
		ep := map[int32]string{1: "A", 2: "A", 3: "B"}[i]
		if ep == "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write([]byte(`{"detail":{"session":"ondeck-3","kind":"ask","episode":"` + ep + `"}}`))
	}))
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
	var out, errb bytes.Buffer
	code := c.watch(context.Background(), time.Millisecond, &out, &errb)
	if want := "NEW ondeck three: ask\nNEW ondeck three: ask\n"; out.String() != want {
		t.Errorf("out %q, want %q", out.String(), want)
	}
	if code != 1 || !strings.HasPrefix(errb.String(), "ondeck voice: refused") {
		t.Errorf("exit after failures: code %d err %q", code, errb.String())
	}
	if n.Load() != 6 {
		t.Errorf("polled %d times, want 6 (3 good, 3 failing)", n.Load())
	}
}

func TestVoiceCmdMemoryVerbs(t *testing.T) {
	p := newMemoryHub(t)
	srv := httptest.NewServer(p.h)
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: remoteTestToken, http: srv.Client()}
	last := func() voiceMemoryEntry {
		entries := stored(t, p)
		return entries[len(entries)-1]
	}

	for _, a := range [][]string{
		{"parked", "--limits", "today", "--session", "ondeck-3", "ask", "--about", "it"},
		{"--limits", "today", "parked", "--session", "ondeck-3", "ask", "--about", "it"},
	} {
		code, out, errs := runVoiceVerb(c, "remember", a...)
		e := last()
		if code != 0 || out != "SAVED "+e.ID+"\n" || errs != "" {
			t.Errorf("remember %q: %d %q %q", a, code, out, errs)
		}
		if e.Kind != "parked" || e.Text != "ask --about it" || e.Limits != "today" || e.Session != "ondeck-3" {
			t.Errorf("remember %q stored %+v", a, e)
		}
	}
	first := stored(t, p)[0].ID
	second := last().ID
	for _, v := range []struct{ verb, id, out, errs string }{
		{"done", first, "DONE\n", ""},
		{"drop", second, "CANCELLED\n", ""},
		{"forget", first, "FORGOTTEN\n", ""},
		{"forget", first, "", "ondeck voice: refused (gone)\n"},
	} {
		if _, out, errs := runVoiceVerb(c, v.verb, v.id); out != v.out || errs != v.errs {
			t.Errorf("%s: %q %q, want %q %q", v.verb, out, errs, v.out, v.errs)
		}
	}
	if code, _, errs := runVoiceVerb(c, "remember", "person", "Ana"); code != 1 || errs != "ondeck voice: refused (needs_yes)\n" {
		t.Errorf("remember a person: %d %q", code, errs)
	}

	code, out, errs := runVoiceVerb(c, "propose", "remember", "--limits", "calls", "preference", "be", "brief")
	id, lines, _ := strings.Cut(strings.TrimPrefix(out, "PROPOSAL "), "\n")
	if code != 0 || errs != "" || lines != "REMEMBER preference\nTEXT be brief\nLIMITS calls\n" {
		t.Fatalf("propose: %d %q %q", code, out, errs)
	}
	code, out, errs = runVoiceVerb(c, "run", id)
	if e := last(); code != 0 || out != "SAVED "+e.ID+"\n" || errs != "" || e.Text != "be brief" {
		t.Errorf("run: %d %q %q %+v", code, out, errs, e)
	}
}

func TestVoiceCmdMemoryUsage(t *testing.T) {
	for _, args := range [][]string{
		{"remember"},
		{"remember", "parked"},
		{"remember", "parked", "--limits", "x"},
		{"remember", "parked", "--limits"},
		{"remember", "parked", "--nope", "x", "text"},
		{"remember", "parked", "--limits", "--session", "ondeck-3", "call", "Ana"},
		{"remember", "parked", "--session", "--limits", "today", "call", "Ana"},
		{"propose", "remember", "person", "--session", "--nope", "Ana"},
		{"remember", "--session", "a", "parked"},
		{"propose", "remember", "preference"},
		{"propose", "remember", "--nope", "preference", "x"},
		{"done"},
		{"done", "a", "b"},
		{"drop"},
		{"forget", "a", "b"},
		{"memory", "x"},
		{"memory", "--all", "x"},
		{"memory", "--all", "--all"},
		{"memory", "--al"},
	} {
		var out, errb bytes.Buffer
		if code := runVoice(args, &out, &errb); code != 2 || out.Len() != 0 || errb.String() != voiceUsage+"\n" {
			t.Errorf("%q: %d %q %q", args, code, out.String(), errb.String())
		}
	}
}

// memory reads the file itself: no lobby, config or token.
func TestVoiceCmdMemory(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("ONDECK_REMOTE_TOKEN", "")
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := runVoice(append([]string{"memory"}, args...), &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, out, errs := run(); code != 0 || out != "MEMORY EMPTY\n" || errs != "" {
		t.Errorf("no file: %d %q %q", code, out, errs)
	}
	m := &voiceMemory{path: filepath.Join(state, "ondeck", "voice", "memory.json")}
	now := time.Now()
	if _, err := m.add(voiceMemoryEntry{Kind: "parked", Text: "the logo"}, now); err != nil {
		t.Fatal(err)
	}
	entries, err := m.load()
	if err != nil {
		t.Fatal(err)
	}
	if code, out, errs := run(); code != 0 || out != renderVoiceMemory(entries, now) || errs != "" {
		t.Errorf("one entry: %d %q %q", code, out, errs)
	}
	if _, plain, _ := run(); plain == "" {
		t.Error("nothing printed")
	} else if code, out, errs := run("--all"); code != 0 || out != plain || errs != "" {
		t.Errorf("one entry with --all: %d %q %q", code, out, errs)
	}
	for i := range 59 {
		if _, err := m.add(voiceMemoryEntry{Kind: "parked", Text: strings.Repeat("x", 300)}, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if entries, err = m.load(); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := run(); len(out) > voiceMemoryRenderMax || !strings.Contains(out, "\nMORE ") {
		t.Errorf("60 entries: %d bytes", len(out))
	}
	code, out, errs := run("--all")
	if code != 0 || errs != "" || strings.Count(out, "\n") != 61 || strings.Contains(out, "\nMORE ") {
		t.Errorf("60 entries with --all: %d, %d lines, %q", code, strings.Count(out, "\n"), errs)
	}
	for _, e := range entries {
		if !strings.Contains(out, "\nPARKED "+e.ID+" ") {
			t.Errorf("--all leaves out %s", e.ID)
		}
	}
	if err := os.WriteFile(m.path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := run(); code != 1 || out != "" || errs != "ondeck voice: the memory can't be read\n" {
		t.Errorf("damaged: %d %q %q", code, out, errs)
	}
}

func TestVoiceCmdWrap(t *testing.T) {
	for _, c := range []struct {
		code      int
		body      string
		exit      int
		out, errs string
	}{
		{200, `{"result":"wrapping up"}`, 0, "WRAPPING UP\n", ""},
		{200, `{"result":"failed","note":"claude is\u001b still starting"}`, 1, "FAILED: claude is still starting\n", ""},
		{200, `{"result":"not confirmed","note":"its status pane did not answer; check with list"}`, 0,
			"NOT CONFIRMED: its status pane did not answer; check with list\n", ""},
		{409, `{"result":"draft"}`, 1, "", "ondeck voice: refused (draft)\n"},
		{409, `{"result":"desk"}`, 1, "", "ondeck voice: refused (desk)\n"},
		{404, `{"result":"gone"}`, 1, "", "ondeck voice: refused (gone)\n"},
	} {
		vc, path, got := voiceStub(t, c.code, c.body)
		code, out, errs := runVoiceVerb(vc, "wrap", "api")
		if code != c.exit || out != c.out || errs != c.errs {
			t.Errorf("%s: %d %q %q", c.body, code, out, errs)
		}
		if *path != "/remote/voice/wrap" || got["session"] != "api" || len(got) != 1 {
			t.Errorf("sent %s %v", *path, got)
		}
	}
	// A lost answer: the wrap-up may have started.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer srv.Close()
	vc := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
	if code, out, errs := runVoiceVerb(vc, "wrap", "api"); code != 1 || out != "" || errs != voiceErrWrapNoAnswer+"\n" {
		t.Errorf("dropped: %d %q %q", code, out, errs)
	}
	for _, args := range [][]string{{"wrap"}, {"wrap", "a", "b"}} {
		var out, errb bytes.Buffer
		if code := runVoice(args, &out, &errb); code != 2 || errb.String() != voiceUsage+"\n" {
			t.Errorf("%q: %d %q", args, code, errb.String())
		}
	}
	if !strings.Contains(voiceUsage, " | wrap NAME | ") {
		t.Error("the usage text leaves wrap out")
	}
}

func TestVoiceCmdProposeEnd(t *testing.T) {
	for _, args := range [][]string{{"end", "api"}, {"end", "api", "--force"}} {
		vc, path, got := voiceStub(t, 200, `{"id":"abc234","lines":["TARGET api (api)","END x"]}`)
		if code, out, errs := runVoiceVerb(vc, "propose", args...); code != 0 || out != "PROPOSAL abc234\nTARGET api (api)\nEND x\n" || errs != "" {
			t.Errorf("%q: %d %q %q", args, code, out, errs)
		}
		sent := []any{}
		for _, a := range args[1:] {
			sent = append(sent, a)
		}
		if *path != "/remote/voice/propose" || got["kind"] != "end" || !reflect.DeepEqual(got["args"], sent) {
			t.Errorf("sent %s %v", *path, got)
		}
	}
	for _, args := range [][]string{{"end"}, {"end", "--force"}, {"end", "--force", "api"}, {"end", "api", "--now"},
		{"end", "api", "web"}, {"end", "api", "--force", "x"}} {
		var out, errb bytes.Buffer
		if code := runVoice(append([]string{"propose"}, args...), &out, &errb); code != 2 || errb.String() != voiceUsage+"\n" {
			t.Errorf("%q: %d %q", args, code, errb.String())
		}
	}
	if !strings.Contains(voiceUsage, " | propose end NAME [--force] | ") {
		t.Error("the usage text leaves propose end out")
	}
	for _, c := range []struct {
		code      int
		body      string
		exit      int
		out, errs string
	}{
		{200, `{"result":"ended"}`, 0, "ENDED\n", ""},
		{200, `{"result":"failed","note":"not ready"}`, 1, "FAILED: not ready\n", ""},
		{200, `{"result":"not confirmed","note":"it is still there; check with list"}`, 0, "NOT CONFIRMED: it is still there; check with list\n", ""},
		{409, `{"result":"changed"}`, 1, "", "ondeck voice: refused (changed)\n"},
	} {
		vc, _, _ := voiceStub(t, c.code, c.body)
		if code, out, errs := runVoiceVerb(vc, "run", "abc234"); code != c.exit || out != c.out || errs != c.errs {
			t.Errorf("%s: %d %q %q", c.body, code, out, errs)
		}
	}
}
