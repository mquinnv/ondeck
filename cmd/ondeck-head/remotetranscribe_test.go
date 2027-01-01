package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The fake earshot is this test binary run again, by a script that voice.earshot
// names: a child gets no variable of ours, so the script sets them. It is an
// init, not a test, so that it runs before TestMain makes its folders.
//
// A process run again must end by itself, whatever becomes of the test that
// started it: a test that is killed cleans nothing up.
func init() {
	if os.Getenv("FAKE_EARSHOT") != "" || os.Getenv("FAKE_LOBBY") != "" {
		time.AfterFunc(fakeLife, func() { os.Exit(95) })
	}
	switch {
	case os.Getenv("FAKE_EARSHOT") != "":
		fakeEarshotMain(os.Getenv("FAKE_EARSHOT"), os.Getenv("FAKE_EARSHOT_DIR"))
		os.Exit(0)
	case os.Getenv("FAKE_LOBBY") != "":
		fakeLobbyMain(os.Getenv("FAKE_LOBBY"), os.Getenv("FAKE_LOBBY_EARSHOT"), os.Getenv("FAKE_EARSHOT_DIR"))
		os.Exit(0)
	}
}

// fakeLife is longer than talkWaitFor waits, so that no test passes because a
// fake's time was up.
const fakeLife = 15 * time.Second

const (
	fakeWords = "the walrus plays bagpipes"
	fakeSound = "PCMPCMPC"
)

// What a press makes the fake do: the first byte of its sound.
const (
	pressSay      = 'a' // answer with the words and the press's second byte
	pressSlow     = 'b' // the same after a while
	pressHang     = 'c' // never answer
	pressBadLine  = 'd'
	pressExit     = 'e' // exit 3, unanswered
	pressError    = 'f' // an error line it may show
	pressOddError = 'g' // an error line it does not know
	pressQuiet    = 'h'
	pressTwice    = 'i' // answer, and again unasked
	pressCut      = 'j' // half a line, then exit 3
	pressHuge     = 'k' // a line without an end
	pressBoth     = 'l' // text and error in one
	pressEarly    = 'm' // a line before the whole press is read, as one late from the press before
)

// press is n bytes of sound.
func press(kind, mark byte, n int) []byte {
	b := bytes.Repeat([]byte(fakeSound), n/len(fakeSound)+1)[:n]
	b[0], b[1] = kind, mark
	return b
}

func fakeNote(dir, name, line string) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(90)
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func fakeEarshotMain(mode, dir string) {
	fakeNote(dir, "pids", strconv.Itoa(os.Getpid()))
	fakeNote(dir, "args", strings.Join(os.Args[1:], " "))
	for _, kv := range os.Environ() {
		fakeNote(dir, "env", kv)
	}
	fmt.Fprintln(os.Stderr, "earshot: stderr says "+fakeWords)
	switch mode {
	case "exit1":
		os.Exit(1)
	case "exit2":
		os.Exit(2)
	case "badready":
		fmt.Println(`{"text":"` + fakeWords + `"}`)
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	case "never":
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	case "slowstart":
		time.Sleep(400 * time.Millisecond)
	}
	fmt.Println(`{"ready":true}`)
	in := bufio.NewReader(os.Stdin)
	for {
		var n uint32
		if binary.Read(in, binary.BigEndian, &n) != nil {
			return
		}
		pcm := make([]byte, n)
		if b, err := in.Peek(2); err == nil && b[0] == pressEarly {
			fmt.Printf(`{"text":"%s of the press before"}`+"\n", fakeWords)
			time.Sleep(200 * time.Millisecond)
		}
		if _, err := io.ReadFull(in, pcm); err != nil {
			return
		}
		say := fmt.Sprintf(`{"text":"%s %c %d"}`, fakeWords, pcm[1], n)
		switch pcm[0] {
		case pressSay:
			fmt.Println(say)
		case pressSlow:
			fakeNote(dir, "asked", string(pcm[1]))
			time.Sleep(400 * time.Millisecond)
			fmt.Println(say)
		case pressHang:
			fakeNote(dir, "asked", string(pcm[1]))
			_, _ = io.Copy(io.Discard, in)
			return
		case pressBadLine:
			fmt.Println(fakeWords)
		case pressExit:
			os.Exit(3)
		case pressError:
			fmt.Println(`{"error":"voices.json could not be read"}`)
		case pressOddError:
			fmt.Println(`{"error":"no idea: ` + fakeWords + `"}`)
		case pressQuiet:
			fmt.Println(`{"text":""}`)
		case pressTwice:
			fmt.Println(say)
			fmt.Println(say)
		case pressCut:
			fmt.Print(`{"text":"` + fakeWords)
			os.Exit(3)
		case pressHuge:
			_, _ = os.Stdout.Write(bytes.Repeat([]byte("x"), 2*earshotLineMax))
		case pressBoth:
			fmt.Println(`{"text":"` + fakeWords + `","error":"x"}`)
		}
	}
}

// fakeEarshot writes the script and returns its path and the folder of notes.
func fakeEarshot(t *testing.T, mode string) (path, dir string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	path = filepath.Join(dir, "earshot")
	script := fmt.Sprintf("#!/bin/sh\nFAKE_EARSHOT='%s' FAKE_EARSHOT_DIR='%s' exec '%s' \"$@\"\n", mode, dir, self)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, dir
}

func fakeNotes(dir, name string) []string {
	data, _ := os.ReadFile(filepath.Join(dir, name))
	return strings.Fields(string(data))
}

func talkWaitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

func fakeAlive(pid string) bool {
	n, err := strconv.Atoi(pid)
	return err == nil && syscall.Kill(n, 0) == nil
}

// noFakeLeft waits until every fake started has gone, reaped too.
func noFakeLeft(t *testing.T, dir string) {
	t.Helper()
	talkWaitFor(t, "every earshot gone", func() bool { return !slices.ContainsFunc(fakeNotes(dir, "pids"), fakeAlive) })
}

// newTalkRemote is a remote whose earshot is a fake in the given mode.
func newTalkRemote(t *testing.T, mode string) (r *webRemote, h http.Handler, dir string) {
	t.Helper()
	path, dir := fakeEarshot(t, mode)
	r, _, h = newTestRemote(t, testFleet(), nil)
	r.talk.path = path
	t.Cleanup(func() {
		r.talk.stop()
		noFakeLeft(t, dir)
	})
	return r, h, dir
}

const (
	talkPath     = "/api/remote/talk"
	talkWarmPath = "/api/remote/talk/warm"
)

func talkRequest(body io.Reader) *http.Request {
	req := httptest.NewRequest("POST", talkPath, body)
	req.RemoteAddr, req.Host = "127.0.0.1:5555", "localhost:7474"
	req.Header.Set("Authorization", "Bearer "+testRemoteToken)
	req.Header.Set("Content-Type", "audio/l16")
	return req
}

func talk(h http.Handler, pcm []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, talkRequest(bytes.NewReader(pcm)))
	return rec
}

func warm(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	return remoteDoRaw(t, h, "POST", talkWarmPath, "Bearer "+testRemoteToken, "{}")
}

func wantTalk(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, code, has string) {
	t.Helper()
	if rec.Code != status || remoteCode(t, rec) != code || !strings.Contains(rec.Body.String(), has) {
		t.Errorf("%s: %d %s, want %d %q with %q", what, rec.Code, rec.Body, status, code, has)
	}
	if code != "" && (strings.Contains(rec.Body.String(), "walrus") || strings.Contains(rec.Body.String(), fakeSound)) {
		t.Errorf("%s: the refusal holds what was said: %s", what, rec.Body)
	}
}

func said(mark byte, n int) string { return fmt.Sprintf(`{"text":"%s %c %d"}`, fakeWords, mark, n) }

func TestTalkTurnsSoundIntoWords(t *testing.T) {
	t.Setenv(remoteTokenKey, "a-secret-of-the-lobby")
	t.Setenv("ANTHROPIC_API_KEY", "another-secret")
	t.Setenv("XDG_STATE_HOME", "/tmp/some-state")
	_, h, dir := newTalkRemote(t, "ok")
	for i, n := range []int{talkMinBytes, 200_000, talkMaxBytes} {
		mark := byte('1' + i)
		wantTalk(t, "press", talk(h, press(pressSay, mark, n)), 200, "", said(mark, n))
	}
	if pids := fakeNotes(dir, "pids"); len(pids) != 1 {
		t.Errorf("started %d times, want once", len(pids))
	}
	if args := fakeNotes(dir, "args"); !slices.Equal(args, []string{"transcribe"}) {
		t.Errorf("arguments %q", args)
	}
	allowed := []string{"HOME", "PATH", "XDG_STATE_HOME", "TMPDIR", "USER",
		"FAKE_EARSHOT", "FAKE_EARSHOT_DIR", "PWD", "SHLVL", "_", "OLDPWD", "__CF_USER_TEXT_ENCODING"} // the script's shell adds its own
	env, _ := os.ReadFile(filepath.Join(dir, "env"))
	for _, kv := range strings.Split(strings.TrimSpace(string(env)), "\n") {
		if name, _, _ := strings.Cut(kv, "="); !slices.Contains(allowed, name) {
			t.Errorf("the child was given %s", name)
		}
	}
	if !strings.Contains(string(env), "XDG_STATE_HOME=/tmp/some-state\n") {
		t.Error("the child was not told where the stored names are")
	}
}

func TestTalkRefusesSoundItCannotUse(t *testing.T) {
	_, h, dir := newTalkRemote(t, "ok")
	wantTalk(t, "too long", talk(h, press(pressSay, '1', talkMaxBytes+2)), 413, "long", "60 seconds")
	req := talkRequest(io.MultiReader(bytes.NewReader(press(pressSay, '1', talkMaxBytes+2)))) // no length told
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	wantTalk(t, "too long, unannounced", rec, 413, "long", "60 seconds")
	wantTalk(t, "odd", talk(h, press(pressSay, '1', talkMinBytes+1)), 400, "audio", "")
	wantTalk(t, "short", talk(h, press(pressSay, '1', talkMinBytes-2)), 400, "audio", "")
	wantTalk(t, "empty", talk(h, nil), 400, "audio", "")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, talkRequest(io.MultiReader(bytes.NewReader(press(pressSay, '1', 20_000)), errReader{})))
	wantTalk(t, "cut off", rec, 400, "audio", "whole")
	if n := len(fakeNotes(dir, "pids")); n != 0 {
		t.Errorf("earshot was started %d times for nothing", n)
	}
}

func decodeJSONBody(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body, err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("unexpected EOF") }

func TestTalkLimits(t *testing.T) {
	r := newTranscriber("")
	if r.readyLimit != time.Minute || r.askLimit != 30*time.Second || r.idleLimit != 10*time.Minute {
		t.Errorf("limits %v, %v, %v", r.readyLimit, r.askLimit, r.idleLimit)
	}
	if talkMaxBytes != 1_920_000 || talkMinBytes != 9600 {
		t.Errorf("sizes %d, %d", talkMaxBytes, talkMinBytes)
	}
}

// Every way a press can fail: what he is told, and whether the same earshot may
// be asked again. The next press always works.
func TestTalkFailures(t *testing.T) {
	for _, c := range []struct {
		what   string
		kind   byte
		status int
		code   string
		has    string
		starts int // after the next press
	}{
		{"silence", pressQuiet, 422, "silence", "", 1},
		{"an error it may show", pressError, 503, "earshot", "voices.json could not be read", 1},
		{"an unknown error", pressOddError, 503, "earshot", "could not be turned into words", 1},
		{"a bad line", pressBadLine, 503, "earshot", "", 2},
		{"text and error", pressBoth, 503, "earshot", "", 2},
		{"an endless line", pressHuge, 503, "earshot", "", 2},
		{"an exit", pressExit, 503, "earshot", "code 3", 2},
		{"half a line, then an exit", pressCut, 503, "earshot", "code 3", 2},
		{"a line before it had the whole press", pressEarly, 503, "earshot", "can't be read", 2},
		{"no answer", pressHang, 504, "timeout", "", 2},
	} {
		t.Run(c.what, func(t *testing.T) {
			r, h, dir := newTalkRemote(t, "ok")
			wantTalk(t, "warm", warm(t, h), 200, "", `{"ok":true}`)
			if c.kind == pressHang {
				r.talk.askLimit = 200 * time.Millisecond
			}
			wantTalk(t, c.what, talk(h, press(c.kind, '1', 100_000)), c.status, c.code, c.has)
			r.talk.askLimit = 10 * time.Second
			wantTalk(t, "the next", talk(h, press(pressSay, '2', 10_000)), 200, "", said('2', 10_000))
			if n := len(fakeNotes(dir, "pids")); n != c.starts {
				t.Errorf("%d starts, want %d", n, c.starts)
			}
		})
	}
}

// An answer nobody asked for must not become the next press's words.
func TestTalkDropsAnUnaskedAnswer(t *testing.T) {
	r, h, _ := newTalkRemote(t, "ok")
	wantTalk(t, "first", talk(h, press(pressTwice, '1', 10_000)), 200, "", said('1', 10_000))
	talkWaitFor(t, "the second line read", func() bool {
		r.talk.mu.Lock()
		defer r.talk.mu.Unlock()
		return r.talk.child.isOver()
	})
	for range 2 {
		rec := talk(h, press(pressSay, '2', 10_000))
		if strings.Contains(rec.Body.String(), " 1 ") {
			t.Fatalf("got the first press's words: %s", rec.Body)
		}
		wantTalk(t, "after", rec, 200, "", said('2', 10_000))
	}
}

func TestTalkStartFailures(t *testing.T) {
	for _, c := range []struct {
		mode   string
		status int
		code   string
		has    string
	}{
		{"exit1", 503, "earshot", "`earshot models`"},
		{"exit2", 503, "earshot", "update"},
		{"badready", 503, "earshot", ""},
		{"never", 504, "timeout", ""},
	} {
		t.Run(c.mode, func(t *testing.T) {
			r, h, dir := newTalkRemote(t, c.mode)
			if c.mode == "never" {
				r.talk.readyLimit = 300 * time.Millisecond
			}
			wantTalk(t, "warm", warm(t, h), c.status, c.code, c.has)
			wantTalk(t, "talk", talk(h, press(pressSay, '1', 10_000)), c.status, c.code, c.has)
			if n := len(fakeNotes(dir, "pids")); n != 2 {
				t.Errorf("%d starts, want a new one for each", n)
			}
		})
	}
}

func TestTalkFindsEarshot(t *testing.T) {
	r, h, dir := newTalkRemote(t, "ok")
	good := r.talk.path
	view := func(change func(*http.Request)) remoteTalkView {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/remote/queue", nil)
		req.RemoteAddr, req.Host = "127.0.0.1:5555", "localhost:7474"
		req.Header.Set("Authorization", "Bearer "+testRemoteToken)
		if change != nil {
			change(req)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var v remoteQueueView
		decodeJSONBody(t, rec, &v)
		return v.Talk
	}
	if v := view(nil); !v.OK || v.Why != "" {
		t.Errorf("found: %+v", v)
	}
	if n := len(fakeNotes(dir, "pids")); n != 0 {
		t.Error("asking whether it can work started it")
	}
	notExec := filepath.Join(t.TempDir(), "earshot")
	if err := os.WriteFile(notExec, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{notExec, filepath.Dir(notExec), filepath.Join(t.TempDir(), "none")} {
		r.talk.path = p
		if v := view(nil); v.OK || !strings.Contains(v.Why, "voice.earshot") {
			t.Errorf("%s: %+v", p, v)
		}
		wantTalk(t, p, talk(h, press(pressSay, '1', 10_000)), 503, "earshot", "voice.earshot")
	}
	r.talk.path = ""
	t.Setenv("PATH", t.TempDir())
	if v := view(nil); v.OK || !strings.Contains(v.Why, "voice.earshot") {
		t.Errorf("not on PATH: %+v", v)
	}
	wantTalk(t, "warm", warm(t, h), 503, "earshot", "voice.earshot")
	t.Setenv("PATH", filepath.Dir(good)+":/usr/bin:/bin")
	if v := view(nil); !v.OK {
		t.Errorf("on PATH: %+v", v)
	}
	wantTalk(t, "from PATH", talk(h, press(pressSay, '1', 10_000)), 200, "", said('1', 10_000))
}

func TestVoiceEarshotIsResolved(t *testing.T) {
	home, _ := os.UserHomeDir()
	for written, want := range map[string]string{
		`" ~/bin/earshot "`: filepath.Join(home, "bin", "earshot"),
		"/opt/earshot":      "/opt/earshot",
		"earshot":           "earshot",
		"bin/earshot":       "bin/earshot", // refused when it is looked for
		`""`:                "",
	} {
		writeVoiceConfig(t, "voice:\n  earshot: "+written+"\n")
		if cfg, err := loadConfig(); err != nil || cfg.Voice.Earshot != want {
			t.Errorf("%s = %q, %v, want %q", written, cfg.Voice.Earshot, err, want)
		}
	}
}

// The lobby's folder is often a project of somebody's. What lies there under
// the right name must never run.
func TestEarshotIsNotTakenFromTheCurrentFolder(t *testing.T) {
	path, _ := fakeEarshot(t, "ok")
	here := filepath.Dir(path)
	t.Chdir(here)
	t.Setenv("PATH", t.TempDir())
	for name, has := range map[string]string{
		"":                                       "not found on the lobby's PATH",
		"earshot":                                "not found on the lobby's PATH",
		"./earshot":                              "full path",
		"../" + filepath.Base(here) + "/earshot": "full path",
		"~someone/earshot":                       "full path",
	} {
		if got, why := newTranscriber(name).find(); got != "" || !strings.Contains(why, has) || !strings.Contains(why, "voice.earshot") {
			t.Errorf("%q: found %q, why %q", name, got, why)
		}
	}
	t.Setenv("PATH", ".")
	if got, why := newTranscriber("").find(); got != "" || why == "" {
		t.Errorf("by a PATH with the current folder in it: %q, %q", got, why)
	}
	t.Setenv("PATH", here)
	if got, why := newTranscriber("earshot").find(); got != path || why != "" {
		t.Errorf("a name on PATH: %q, %q", got, why)
	}
}

func TestTalkIdleStopAfterACrash(t *testing.T) {
	r, h, dir := newTalkRemote(t, "ok")
	wantTalk(t, "a crash", talk(h, press(pressExit, '1', 10_000)), 503, "earshot", "code 3")
	noFakeLeft(t, dir)
	log := captureTeardown(t)
	r.talk.mu.Lock()
	uses := r.talk.uses
	r.talk.mu.Unlock()
	r.talk.stopIdle(uses)
	if got := log(); got != "" {
		t.Errorf("logged about an earshot long gone: %s", got)
	}
}

// readSpy says whether the request's body was touched.
type readSpy struct{ read bool }

func (s *readSpy) Read([]byte) (int, error) { s.read = true; return 0, io.EOF }

func TestTalkIsRefusedThroughCloudflare(t *testing.T) {
	key := newAccessTestKey(t, "k1")
	srv := newAccessKeyServer(t, key)
	jwt := signAccessToken(t, key, accessClaims(srv.URL))
	path, dir := fakeEarshot(t, "ok")
	r, _, _ := newTestRemote(t, testFleet(), nil)
	r.talk.path = path
	r.accessHost = accessTestHost
	allow := webAllow{Access: newAccessVerifier(accessTestConfig(), srv.URL)}
	h := webHandlerWith(r.fleet, allow, nil, func(mux *http.ServeMux) { r.register(mux, nil) })
	forms := map[string]func(*http.Request){
		"by name":            func(q *http.Request) { q.Host = accessTestHost },
		"by name and port":   func(q *http.Request) { q.Host = strings.ToUpper(accessTestHost) + ":443" },
		"a rewritten Host":   func(*http.Request) {},
		"the address header": func(q *http.Request) { q.Header.Set("Cf-Connecting-Ip", "203.0.113.5") },
		"the ray header":     func(q *http.Request) { q.Header.Set("Cf-Ray", "x") },
	}
	for what, change := range forms {
		for _, p := range []string{talkPath, talkWarmPath} {
			spy := &readSpy{}
			req := httptest.NewRequest("POST", p, spy)
			req.RemoteAddr, req.Host = "127.0.0.1:5555", "localhost:7474"
			req.Header.Set("Authorization", "Bearer "+testRemoteToken)
			req.Header.Set("Content-Type", "audio/l16")
			if p == talkWarmPath {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set(accessJWTHeader, jwt)
			change(req)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			wantTalk(t, what+" "+p, rec, 403, "cloudflare", "Cloudflare")
			if spy.read {
				t.Errorf("%s %s: the body was read", what, p)
			}
			// Else net/http reads the rest of the body itself, to reuse the connection.
			if rec.Header().Get("Connection") != "close" {
				t.Errorf("%s %s: the connection stays open", what, p)
			}
		}
		req := httptest.NewRequest("GET", "/api/remote/queue", nil)
		req.RemoteAddr, req.Host = "127.0.0.1:5555", "localhost:7474"
		req.Header.Set("Authorization", "Bearer "+testRemoteToken)
		req.Header.Set(accessJWTHeader, jwt)
		change(req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var v remoteQueueView
		decodeJSONBody(t, rec, &v)
		if v.Talk.OK || !strings.Contains(v.Talk.Why, "Cloudflare") {
			t.Errorf("%s: talk %+v", what, v.Talk)
		}
	}
	// Each sign on its own, whatever the guard lets through.
	for _, name := range []string{accessJWTHeader, "Cf-Connecting-Ip", "Cf-Ray"} {
		req := talkRequest(&readSpy{})
		req.Header.Set(name, "x")
		rec := httptest.NewRecorder()
		r.handleTalk(rec, req)
		wantTalk(t, name, rec, 403, "cloudflare", "Cloudflare")
	}
	if n := len(fakeNotes(dir, "pids")); n != 0 {
		t.Errorf("earshot was started %d times", n)
	}
}

func TestTalkAccess(t *testing.T) {
	_, h, dir := newTalkRemote(t, "ok")
	for _, p := range []string{talkPath, talkWarmPath} {
		kind := map[string]string{talkPath: "audio/l16", talkWarmPath: "application/json"}[p]
		do := func(change func(*http.Request)) (int, bool) {
			spy := &readSpy{}
			req := httptest.NewRequest("POST", p, spy)
			req.RemoteAddr, req.Host = "127.0.0.1:5555", "localhost:7474"
			req.Header.Set("Authorization", "Bearer "+testRemoteToken)
			req.Header.Set("Content-Type", kind)
			change(req)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Code, spy.read
		}
		for what, c := range map[string]struct {
			change func(*http.Request)
			want   int
		}{
			"no token":        {func(q *http.Request) { q.Header.Del("Authorization") }, 401},
			"a wrong token":   {func(q *http.Request) { q.Header.Set("Authorization", "Bearer wrong-token-wrong-token") }, 401},
			"off the tailnet": {func(q *http.Request) { q.RemoteAddr = "203.0.113.9:4444" }, 403},
			"another host":    {func(q *http.Request) { q.Host = "example.com" }, 403},
			"Funnel":          {func(q *http.Request) { q.Header.Set(webFunnelHeader, "?1") }, 403},
			"a form's type":   {func(q *http.Request) { q.Header.Set("Content-Type", "text/plain") }, 415},
			"GET":             {func(q *http.Request) { q.Method = "GET" }, 405},
		} {
			if code, read := do(c.change); code != c.want || read {
				t.Errorf("%s, %s: %d (body read: %v), want %d", p, what, code, read, c.want)
			}
		}
	}
	if n := len(fakeNotes(dir, "pids")); n != 0 {
		t.Errorf("earshot was started %d times", n)
	}
}

// Two at once: the second waits its turn, and each gets its own words.
func TestTalkOneAtATime(t *testing.T) {
	_, h, dir := newTalkRemote(t, "slowstart")
	var wg sync.WaitGroup
	for _, mark := range []byte("123") {
		wg.Go(func() {
			wantTalk(t, "press "+string(mark), talk(h, press(pressSlow, mark, 50_000)), 200, "", said(mark, 50_000))
		})
	}
	wg.Go(func() { wantTalk(t, "warm", warm(t, h), 200, "", "") })
	wg.Wait()
	if n := len(fakeNotes(dir, "pids")); n != 1 {
		t.Errorf("%d starts, want 1", n)
	}
}

func TestTalkWaitsOnlySoLong(t *testing.T) {
	r, h, dir := newTalkRemote(t, "ok")
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- talk(h, press(pressHang, '1', 10_000)) }()
	talkWaitFor(t, "the first one asked", func() bool { return len(fakeNotes(dir, "asked")) == 1 })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := r.talk.words(ctx, press(pressSay, '2', 10_000)); err == nil || err.status != 504 || err.code != "timeout" {
		t.Errorf("the second: %+v", err)
	}
	// And no more than a few hold their sound meanwhile.
	for range cap(r.talk.held) - 1 {
		r.talk.held <- struct{}{}
	}
	spy := &readSpy{}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, talkRequest(spy))
	wantTalk(t, "one too many", rec, 503, "earshot", "busy")
	if spy.read {
		t.Error("one too many was read")
	}
	r.talk.stop()
	wantTalk(t, "the first", <-first, 503, "earshot", "stopping")
}

// He leaves the page: the answer to what he said there is nobody's.
func TestTalkClientLeaves(t *testing.T) {
	for _, kind := range []byte{pressSlow, pressHang} {
		_, h, dir := newTalkRemote(t, "ok")
		srv := httptest.NewServer(h)
		defer srv.Close()
		ctx, cancel := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+talkPath, bytes.NewReader(press(kind, '1', 100_000)))
		req.Header = talkRequest(nil).Header
		done := make(chan error, 1)
		go func() {
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				resp.Body.Close()
			}
			done <- err
		}()
		talkWaitFor(t, "asked", func() bool { return len(fakeNotes(dir, "asked")) == 1 })
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("the client got %v", err)
		}
		wantTalk(t, "the next", talk(h, press(pressSay, '2', 10_000)), 200, "", said('2', 10_000))
		first := fakeNotes(dir, "pids")[0]
		talkWaitFor(t, "the abandoned one gone", func() bool { return !fakeAlive(first) })
	}
}

// Leaving while the models load stops nothing: the next press wants them too.
func TestTalkClientLeavesDuringTheStart(t *testing.T) {
	_, h, dir := newTalkRemote(t, "slowstart")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, talkRequest(bytes.NewReader(press(pressSay, '1', 10_000))).WithContext(ctx))
	if strings.Contains(rec.Body.String(), "walrus") {
		t.Errorf("answered: %s", rec.Body)
	}
	wantTalk(t, "the next", talk(h, press(pressSay, '2', 10_000)), 200, "", said('2', 10_000))
	if n := len(fakeNotes(dir, "pids")); n != 1 {
		t.Errorf("%d starts, want 1", n)
	}
}

func TestTalkStopsWhenIdle(t *testing.T) {
	r, h, dir := newTalkRemote(t, "ok")
	r.talk.idleLimit = 300 * time.Millisecond
	warm(t, h)
	noFakeLeft(t, dir)
	wantTalk(t, "after", talk(h, press(pressSay, '1', 10_000)), 200, "", said('1', 10_000))
	if n := len(fakeNotes(dir, "pids")); n != 2 {
		t.Errorf("%d starts, want 2", n)
	}
	// One in hand is not idle, however long it takes.
	r.talk.idleLimit = 50 * time.Millisecond
	wantTalk(t, "a slow one", talk(h, press(pressSlow, '2', 10_000)), 200, "", said('2', 10_000))
}

// The idle stop firing just as a press arrives: whichever is first, the press works.
func TestTalkIdleStopDoesNotRaceAPress(t *testing.T) {
	r, h, _ := newTalkRemote(t, "ok")
	wantTalk(t, "first", talk(h, press(pressSay, '1', 10_000)), 200, "", "")
	r.talk.mu.Lock()
	old := r.talk.uses
	r.talk.mu.Unlock()
	c, err := r.talk.take() // a press starting
	if err != nil {
		t.Fatal(err)
	}
	r.talk.stopIdle(old) // the timer set before it
	r.talk.give()
	r.talk.stopIdle(old)
	r.talk.mu.Lock()
	kept := r.talk.child == c
	r.talk.mu.Unlock()
	if !kept {
		t.Error("a late idle stop took the child from a press")
	}
	r.talk.idleLimit = time.Millisecond
	for i := range 5 {
		time.Sleep(time.Duration(i) * 500 * time.Microsecond)
		wantTalk(t, "press", talk(h, press(pressSay, '2', 10_000)), 200, "", said('2', 10_000))
	}
}

func TestTalkStop(t *testing.T) {
	r, h, dir := newTalkRemote(t, "ok")
	warm(t, h)
	pid := fakeNotes(dir, "pids")[0]
	if !fakeAlive(pid) {
		t.Fatal("not running")
	}
	r.talk.stop()
	if fakeAlive(pid) {
		t.Error("still there after stop")
	}
	r.talk.stop() // twice is fine
	wantTalk(t, "after stop", talk(h, press(pressSay, '1', 10_000)), 503, "earshot", "stopping")
	wantTalk(t, "after stop", warm(t, h), 503, "earshot", "stopping")
	if n := len(fakeNotes(dir, "pids")); n != 1 {
		t.Error("started again after stop")
	}
	(*transcriber)(nil).stop()
}

func TestTheLobbyStopsEarshot(t *testing.T) {
	path, dir := fakeEarshot(t, "ok")
	t.Setenv(remoteTokenKey, testRemoteToken)
	cfg := defaultConfig()
	cfg.Web.Listen, cfg.Web.Control, cfg.Voice.Earshot, cfg.Summary.Enabled = "127.0.0.1:0", true, path, false
	w, err := startSwitchboardWeb(cfg, func() (string, error) { return "", errors.New("unused") }, func() (webAllow, error) { return webAllow{}, nil })
	if err != nil || w == nil {
		t.Fatalf("%v, %v", w, err)
	}
	defer w.stop()
	talkWaitFor(t, "the token", func() bool { return w.secret.token() != "" })
	req, _ := http.NewRequest("POST", "http://"+w.addr()+talkPath, bytes.NewReader(press(pressHang, '1', 10_000)))
	req.Header = talkRequest(nil).Header
	status := make(chan int, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			status <- 0
			return
		}
		resp.Body.Close()
		status <- resp.StatusCode
	}()
	talkWaitFor(t, "asked", func() bool { return len(fakeNotes(dir, "asked")) == 1 })
	w.stop()
	if fakeAlive(fakeNotes(dir, "pids")[0]) {
		t.Error("earshot outlived the lobby's stop")
	}
	if got := <-status; got != 503 {
		t.Errorf("the press in hand got %d, want 503", got)
	}
}

// fakeEnv is this process's environment with vars in place of its own by those
// names. Added at the end they would lose: syscall.Exec keeps both, and Getenv
// gives the first.
func fakeEnv(vars ...string) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(vars, func(v string) bool { return strings.HasPrefix(v, name+"=") })
	})
	return append(env, vars...)
}

// fakeLobbyMain is a lobby that starts earshot and another child, and then goes
// without stopping either.
func fakeLobbyMain(how, earshot, dir string) {
	if how == "after" {
		fakeNote(dir, "after", strconv.Itoa(os.Getpid()))
		time.Sleep(8 * time.Second) // the re-exec'd lobby lives on
		return
	}
	// Before anything is started: a lobby that execs itself again and again
	// would start more children each time.
	if os.Getenv("FAKE_LOBBY_EXECED") != "" {
		os.Exit(94)
	}
	tr := newTranscriber(earshot)
	if err := tr.warm(context.Background()); err != nil {
		os.Exit(91)
	}
	other := exec.Command("/bin/sleep", "8")
	if other.Start() != nil {
		os.Exit(92)
	}
	fakeNote(dir, "other", strconv.Itoa(other.Process.Pid))
	switch how {
	case "crash":
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	case "exec":
		self, _ := os.Executable()
		_ = syscall.Exec(self, []string{self}, fakeEnv("FAKE_LOBBY=after", "FAKE_LOBBY_EXECED=1"))
	}
	os.Exit(93)
}

func TestEarshotGoesWithTheLobby(t *testing.T) {
	for _, how := range []string{"crash", "exec"} {
		t.Run(how, func(t *testing.T) {
			path, dir := fakeEarshot(t, "ok")
			self, _ := os.Executable()
			cmd := exec.Command(self)
			cmd.Env = fakeEnv("FAKE_LOBBY="+how, "FAKE_LOBBY_EARSHOT="+path, "FAKE_EARSHOT_DIR="+dir)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				for _, p := range fakeNotes(dir, "other") {
					if n, err := strconv.Atoi(p); err == nil {
						_ = syscall.Kill(n, syscall.SIGKILL)
					}
				}
			})
			talkWaitFor(t, "the other child", func() bool { return len(fakeNotes(dir, "other")) == 1 })
			pid := fakeNotes(dir, "pids")[0]
			talkWaitFor(t, "earshot gone", func() bool { return !pidRunning(pid) })
			if !pidRunning(fakeNotes(dir, "other")[0]) {
				t.Error("the other child went too, so this shows nothing")
			}
			if how == "exec" {
				talkWaitFor(t, "the re-exec'd lobby", func() bool { return len(fakeNotes(dir, "after")) == 1 })
			}
			if p, o := fakeNotes(dir, "pids"), fakeNotes(dir, "other"); len(p) != 1 || len(o) != 1 {
				t.Errorf("started earshot %d times and the other child %d times, want once each", len(p), len(o))
			}
		})
	}
}

// pidRunning is fakeAlive, but false for a process that has ended and waits for
// its parent: the re-exec'd lobby does not know its old children.
func pidRunning(pid string) bool {
	out, err := exec.Command("/bin/ps", "-o", "stat=", "-p", pid).Output()
	return err == nil && !strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

// The server's own deadlines are far shorter than a first start.
func TestTalkOutlastsTheServersDeadlines(t *testing.T) {
	_, h, _ := newTalkRemote(t, "slowstart")
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 150*time.Millisecond, 150*time.Millisecond
	srv.Start()
	defer srv.Close()
	for _, p := range []string{talkWarmPath, talkPath} {
		body, kind := []byte("{}"), "application/json"
		if p == talkPath {
			body, kind = press(pressSlow, '1', 100_000), "audio/l16"
		}
		req, _ := http.NewRequest("POST", srv.URL+p, bytes.NewReader(body))
		req.Header = talkRequest(nil).Header
		req.Header.Set("Content-Type", kind)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if resp.Body.Close(); resp.StatusCode != 200 {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
}

func TestTalkSlowUpload(t *testing.T) {
	r, h, dir := newTalkRemote(t, "ok")
	r.talk.uploadLimit = 200 * time.Millisecond
	srv := httptest.NewServer(h)
	defer srv.Close()
	body, feed := io.Pipe()
	defer feed.Close()
	go func() { _, _ = feed.Write(press(pressSay, '1', 1000)) }()
	req, _ := http.NewRequest("POST", srv.URL+talkPath, body)
	req.Header = talkRequest(nil).Header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 504 || !strings.Contains(string(got), `"timeout"`) {
		t.Errorf("%d %s", resp.StatusCode, got)
	}
	if n := len(fakeNotes(dir, "pids")); n != 0 {
		t.Error("earshot was started for half a press")
	}
}

func TestTalkLogsNoWordsAndNoSound(t *testing.T) {
	log := captureTeardown(t)
	r, h, _ := newTalkRemote(t, "ok")
	r.talk.askLimit = 2 * time.Second
	for _, k := range []byte{pressSay, pressQuiet, pressError, pressOddError, pressBadLine, pressBoth, pressExit, pressCut, pressTwice, pressSay, pressHuge} {
		talk(h, press(k, '1', 10_000))
	}
	r.talk.askLimit = 100 * time.Millisecond
	talk(h, press(pressHang, '1', 10_000))
	r.talk.stop()
	got := log()
	for _, bad := range []string{"walrus", "bagpipes", "PCM", "stderr says"} {
		if strings.Contains(got, bad) {
			t.Errorf("the log holds %q:\n%s", bad, got)
		}
	}
	for _, want := range []string{"10000 bytes", "exit code 3"} {
		if !strings.Contains(got, want) {
			t.Errorf("the log lacks %q:\n%s", want, got)
		}
	}
}
