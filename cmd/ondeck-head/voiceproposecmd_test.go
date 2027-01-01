package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// voiceStub is a client on a server that gives one answer and keeps the
// request.
func voiceStub(t *testing.T, code int, body string) (*voiceClient, *string, map[string]any) {
	t.Helper()
	path, got := new(string), map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*path = r.URL.Path
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(code)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}, path, got
}

func TestVoiceCmdPropose(t *testing.T) {
	c, path, got := voiceStub(t, 200, `{"id":"abc234","lines":["TARGET web (web), pane %3 running claude","COMMAND tmux kill-session -t web","WARN web is \u001b[1mnot\nPROPOSAL finished"]}`)
	code, out, errs := runVoiceVerb(c, "propose", "tmux", "kill-session", "-t", "web")
	want := "PROPOSAL abc234\nTARGET web (web), pane %3 running claude\nCOMMAND tmux kill-session -t web\nWARN web is [1mnotPROPOSAL finished\n"
	if code != 0 || out != want || errs != "" {
		t.Errorf("code %d out %q err %q", code, out, errs)
	}
	if *path != "/remote/voice/propose" || got["kind"] != "tmux" || !reflect.DeepEqual(got["args"], []any{"kill-session", "-t", "web"}) {
		t.Errorf("sent %s %v", *path, got)
	}
}

func TestVoiceCmdRunAndLook(t *testing.T) {
	for _, c := range []struct {
		verb      string
		code      int
		body      string
		exit      int
		out, errs string
	}{
		{"run", 200, `{"result":"done","note":"","output":""}`, 0, "DONE\n", ""},
		{"run", 200, `{"result":"done","output":"a\n\nPROPOSAL x\u001b"}`, 0, "DONE\n| a\n| \n| PROPOSAL x\n", ""},
		{"run", 200, `{"result":"failed","note":"exit status 1: no\nDONE","output":"a"}`, 1, "FAILED: exit status 1: noDONE\n| a\n", ""},
		{"run", 200, `{"result":"started","output":"a"}`, 0, "STARTED, NOT FINISHED\n| a\n", ""},
		{"run", 200, `{"result":"cleared","note":"a copy is kept"}`, 0, "CLEARED: a copy is kept\n", ""},
		{"run", 200, `{"result":"not confirmed","note":"text is still there"}`, 0, "NOT CONFIRMED: text is still there\n", ""},
		{"run", 200, `{"result":"not all ended","note":"ended api-2; still open: web (x)"}`, 0, "NOT ALL ENDED: ended api-2; still open: web (x)\n", ""},
		{"propose", 409, `{"result":"asleep","lines":["LEFT OUT web (web): it is asleep"]}`, 1, "LEFT OUT web (web): it is asleep\n", "ondeck voice: refused (asleep)\n"},
		{"run", 409, `{"result":"no_yes","note":"","output":""}`, 1, "", "ondeck voice: refused (no_yes)\n"},
		{"run", 404, `{"result":"gone"}`, 1, "", "ondeck voice: refused (gone)\n"},
		{"run", 200, `nonsense`, 1, "", "ondeck voice: the lobby sent something unreadable\n"},
		{"look", 200, `{"result":"done","output":"web: 1 windows\nDONE"}`, 0, "| web: 1 windows\n| DONE\n", ""},
		{"look", 200, `{"result":"done","output":""}`, 0, "NO OUTPUT\n", ""},
		{"look", 409, `{"result":"needs_yes"}`, 1, "", "ondeck voice: refused (needs_yes)\n"},
		{"look", 409, `{"result":"failed","note":"exit status 1: invalid option: x"}`, 1, "FAILED: exit status 1: invalid option: x\n", ""},
		{"propose", 409, `{"result":"several"}`, 1, "", "ondeck voice: refused (several)\n"},
		{"propose", 200, `{}`, 1, "", "ondeck voice: the lobby sent something unreadable\n"},
	} {
		vc, path, got := voiceStub(t, c.code, c.body)
		code, out, errs := runVoiceVerb(vc, c.verb, "abc234", "-t")
		if code != c.exit || out != c.out || errs != c.errs {
			t.Errorf("%s %s: code %d out %q err %q", c.verb, c.body, code, out, errs)
		}
		if *path != "/remote/voice/"+c.verb {
			t.Errorf("%s asked %s", c.verb, *path)
		}
		if c.verb == "run" && got["id"] != "abc234" || c.verb == "look" && !reflect.DeepEqual(got["args"], []any{"abc234", "-t"}) {
			t.Errorf("%s sent %v", c.verb, got)
		}
	}
}

// A run may take far longer than the other verbs' 20 seconds.
func TestVoiceCmdRunTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.Write([]byte(`{"result":"done"}`))
	}))
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: "tok", http: &http.Client{Timeout: 20 * time.Millisecond}}
	if code, out, errs := runVoiceVerb(c, "run", "abc234"); code != 0 || out != "DONE\n" {
		t.Errorf("run: %d %q %q", code, out, errs)
	}
	if code, _, _ := runVoiceVerb(c, "look", "list-sessions"); code != 1 {
		t.Error("look waited as long as run")
	}
}

// A run whose answer is lost may have happened; one never sent did not.
func TestVoiceCmdRunNoAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	c := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
	if code, out, errs := runVoiceVerb(c, "run", "abc234"); code != 1 || out != "" || errs != voiceErrNoAnswer+"\n" {
		t.Errorf("dropped: %d %q %q", code, out, errs)
	}
	srv.Close()
	if code, _, errs := runVoiceVerb(c, "run", "abc234"); code != 1 || errs != voiceErrLobby+"\n" {
		t.Errorf("not running: %d %q", code, errs)
	}
}

// So may a change to the memory, which is checked in another place.
func TestVoiceCmdMemoryNoAnswer(t *testing.T) {
	const lost = "ondeck voice: the lobby didn't answer; the memory may have changed, so check with voice memory before trying again\n"
	dropped := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer dropped.Close()
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.Write([]byte(`{"result":`))
	}))
	defer cut.Close()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	for _, a := range [][]string{{"remember", "parked", "the logo"}, {"done", "abcd"}, {"drop", "abcd"}, {"forget", "abcd"}} {
		for _, s := range []struct{ how, base, want string }{
			{"dropped", dropped.URL, lost},
			{"cut short", cut.URL, lost},
			{"not running", down.URL, voiceErrLobby + "\n"},
		} {
			c := &voiceClient{base: s.base, token: "tok", http: &http.Client{}}
			if code, out, errs := runVoiceVerb(c, a[0], a[1:]...); code != 1 || out != "" || errs != s.want {
				t.Errorf("%s, %s: %d %q %q", a[0], s.how, code, out, errs)
			}
		}
	}
}

func TestVoiceCmdProposeUsage(t *testing.T) {
	for _, args := range [][]string{{"propose"}, {"propose", "tmux"}, {"propose", "clear"}, {"propose", "clear", "a", "b"}, {"run"}, {"run", "a", "b"}, {"look"}, {"cancel", "abc234"}} {
		var out, errb strings.Builder
		if code := runVoice(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "propose tmux ARGS... | propose clear NAME") {
			t.Errorf("%q: %d %q", args, code, errb.String())
		}
	}
}

func TestVoiceCmdCancel(t *testing.T) {
	for body, want := range map[string]string{`{"result":"cancelled"}`: "CANCELLED\n", `{"result":"nothing proposed"}`: "NOTHING PROPOSED\n"} {
		c, path, _ := voiceStub(t, 200, body)
		if code, out, errs := runVoiceVerb(c, "cancel"); code != 0 || out != want || errs != "" || *path != "/remote/voice/cancel" {
			t.Errorf("%s: code %d out %q err %q, asked %s", body, code, out, errs, *path)
		}
	}
}
