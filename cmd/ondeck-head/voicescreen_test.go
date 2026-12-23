package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// screenTmux replaces the tmux switch, recording "client target" per call.
func screenTmux(t *testing.T, err error) *[]string {
	t.Helper()
	var calls []string
	old := voiceScreenSwitch
	voiceScreenSwitch = func(client, target string) error {
		calls = append(calls, client+" "+target)
		return err
	}
	t.Cleanup(func() { voiceScreenSwitch = old })
	return &calls
}

// askScreen runs msg through the lobby's Update, and whatever its command
// reports back, and returns the answer.
func askScreen(t *testing.T, m swModel, msg voiceScreenMsg) (swModel, voiceScreenResult) {
	t.Helper()
	msg.done = make(chan voiceScreenResult, 1)
	msg.expires = time.Now().Add(time.Minute)
	next, cmd := m.Update(msg)
	m = next.(swModel)
	if cmd != nil {
		select {
		case r := <-msg.done:
			t.Fatalf("answered %+v before the switch ran", r)
		default:
		}
		next, _ = m.Update(cmd())
		m = next.(swModel)
	}
	select {
	case r := <-msg.done:
		return m, r
	default:
		t.Fatal("no answer")
		return m, voiceScreenResult{}
	}
}

func screenModel(client string, clients map[string]string) swModel {
	m := swTestModel()
	m.snap = snapAt("switchboard", waiting("a", 100), waiting("api-2", 200),
		swSession{Name: "zzz", Sleeping: true})
	m.snap.Clients = clients
	m.cond.client = client
	return m
}

func TestVoiceScreenPicksClient(t *testing.T) {
	two := map[string]string{"/dev/ttys002": "b", "/dev/ttys001": "x"}
	for _, c := range []struct {
		name, conducted string
		clients         map[string]string
		session, client string
		result, held    string
	}{
		{"the conducted one", "/dev/ttys002", two, "a", "", "held", "/dev/ttys002"},
		{"the only one", "", map[string]string{"/dev/ttys005": "x"}, "a", "", "held", "/dev/ttys005"},
		{"the only one left", "/dev/ttys009", map[string]string{"/dev/ttys005": "x"}, "a", "", "held", "/dev/ttys005"},
		{"the named one", "/dev/ttys002", two, "a", "/dev/ttys001", "held", "/dev/ttys001"},
		{"several", "", two, "a", "", "which_screen", ""},
		{"none", "", nil, "a", "", "no_screen", ""},
		{"named, not attached", "/dev/ttys002", two, "a", "/dev/ttys00", "gone", ""},
		{"unknown session", "/dev/ttys002", two, "nope", "", "gone", ""},
		{"prefix of a session", "/dev/ttys002", two, "api", "", "gone", ""},
		{"the lobby", "/dev/ttys002", two, "switchboard", "", "gone", ""},
		{"sleeping", "/dev/ttys002", two, "zzz", "", "asleep", ""},
	} {
		calls := screenTmux(t, nil)
		m, r := askScreen(t, screenModel(c.conducted, c.clients), voiceScreenMsg{session: c.session, client: c.client})
		if r.Result != c.result || m.cond.hold.client != c.held {
			t.Errorf("%s: result %q held %q, want %q %q", c.name, r.Result, m.cond.hold.client, c.result, c.held)
		}
		var want []string
		if c.held != "" {
			// "=" so tmux cannot take the name as a prefix of another.
			want = []string{c.held + " =a:"}
		}
		if !reflect.DeepEqual(*calls, want) {
			t.Errorf("%s: switches %v, want %v", c.name, *calls, want)
		}
		var list []voiceScreenClient
		if c.result == "which_screen" {
			list = []voiceScreenClient{{"/dev/ttys001", "x"}, {"/dev/ttys002", "b"}}
		}
		if !reflect.DeepEqual(r.Clients, list) {
			t.Errorf("%s: clients %v, want %v", c.name, r.Clients, list)
		}
	}
}

func TestVoiceScreenRefusedByTmux(t *testing.T) {
	for _, standby := range []bool{false, true} {
		screenTmux(t, errors.New("can't find session: a"))
		m := screenModel("/dev/ttys001", map[string]string{"/dev/ttys001": "switchboard"})
		m.standby = standby
		m, r := askScreen(t, m, voiceScreenMsg{session: "a"})
		if r.Result != "error" || m.cond.hold != (swHold{}) || m.cond.escortee != "" {
			t.Errorf("standby %v: result %q hold %+v escortee %q", standby, r.Result, m.cond.hold, m.cond.escortee)
		}
		if n, _ := askScreen(t, screenModel("/dev/ttys001", map[string]string{"/dev/ttys001": "x", "/dev/ttys002": "x"}),
			voiceScreenMsg{session: "a", client: "/dev/ttys002"}); n.cond.client != "/dev/ttys001" {
			t.Errorf("a refused switch left the lobby conducting %q", n.cond.client)
		}
		m = holdPoll(m, holdSnap("switchboard", 1, 0, busy("a")))
		if len(m.cond.snoozed) != 0 {
			t.Errorf("standby %v: a session he never saw is snoozed", standby)
		}
	}
}

// The hold is in place before the switch runs, so a poll in between does not
// move the client elsewhere.
func TestVoiceScreenHoldsDuringSwitch(t *testing.T) {
	screenTmux(t, nil)
	m := screenModel("/dev/ttys001", map[string]string{"/dev/ttys001": "switchboard"})
	done := make(chan voiceScreenResult, 1)
	next, _ := m.Update(voiceScreenMsg{session: "a", expires: time.Now().Add(time.Minute), done: done})
	m = next.(swModel)
	s := snapAt("switchboard", waiting("a", 100), waiting("b", 50))
	s.At = time.Now()
	if m = holdPoll(m, s); m.cond.escortee != "a" || m.cond.hold.session != "a" {
		t.Errorf("escortee %q hold %+v", m.cond.escortee, m.cond.hold)
	}
}

func TestVoiceRelease(t *testing.T) {
	calls := screenTmux(t, nil)
	m := screenModel("/dev/ttys001", map[string]string{"/dev/ttys001": "switchboard"})
	if _, r := askScreen(t, m, voiceScreenMsg{release: true}); r.Result != "nothing held" {
		t.Errorf("nothing held: %q", r.Result)
	}
	m, _ = askScreen(t, m, voiceScreenMsg{session: "a"})
	m, r := askScreen(t, m, voiceScreenMsg{release: true})
	if r.Result != "released" || m.cond.hold != (swHold{}) || m.cond.escortee != "a" {
		t.Errorf("%q %+v", r.Result, m.cond)
	}
	if len(*calls) != 1 {
		t.Errorf("release moved the client: %v", *calls)
	}
	m.standby = true
	m, _ = askScreen(t, m, voiceScreenMsg{session: "a"})
	if m, _ = askScreen(t, m, voiceScreenMsg{release: true}); m.cond.phase != swPaused || m.cond.escortee != "" {
		t.Errorf("standby: phase %v escortee %q", m.cond.phase, m.cond.escortee)
	}
}

// A launch, reopen or wake asked for before the hold finishes after it: its
// switch would take him off the session he asked to be kept on.
func TestHoldOutlastsFinishedLaunch(t *testing.T) {
	for name, done := range map[string]tea.Msg{
		"create": swCreateMsg{name: "new"},
		"reopen": swReopenMsg{name: "new"},
		"wake":   swWokeMsg{name: "new", then: wakeSwitch},
	} {
		m := screenModel(holdTestClient, map[string]string{holdTestClient: "a"})
		if _, cmd := m.Update(done); cmd == nil {
			t.Errorf("%s: no switch with nothing held", name)
		}
		m.cond.holdOn(m.snap, holdTestClient, "a", holdT0)
		held := m.cond.hold
		next, cmd := m.Update(done)
		if got := next.(swModel).cond; cmd != nil || got.hold != held || got.escortee != "a" {
			t.Errorf("%s: cmd %v hold %+v escortee %q, want the client left alone", name, cmd != nil, got.hold, got.escortee)
		}
		// He drives another terminal by now: that one still follows.
		m.cond.client = "/dev/ttys002"
		if _, cmd := m.Update(done); cmd == nil {
			t.Errorf("%s: another terminal's switch was skipped", name)
		}
	}
}

// "Next waiting session" waits for a poll; one pressed before the hold must
// not be carried out after it.
func TestHoldDropsPendingNext(t *testing.T) {
	screenTmux(t, nil)
	m := screenModel(holdTestClient, map[string]string{holdTestClient: "switchboard"})
	m.nextReq = holdTestClient
	m, _ = askScreen(t, m, voiceScreenMsg{session: "a"})
	s := snapAt("a", waiting("a", 100), waiting("b", 50))
	s.At = time.Now()
	if m = holdPoll(m, s); m.cond.hold.session != "a" || m.cond.escortee != "a" {
		t.Errorf("hold %+v escortee %q", m.cond.hold, m.cond.escortee)
	}
}

// The caller has been told it failed, so it must not happen afterwards.
func TestVoiceScreenExpired(t *testing.T) {
	calls := screenTmux(t, nil)
	m := screenModel(holdTestClient, map[string]string{holdTestClient: "switchboard"})
	past := time.Now().Add(-time.Millisecond)
	done := make(chan voiceScreenResult, 1)
	next, cmd := m.Update(voiceScreenMsg{session: "a", expires: past, done: done})
	if m = next.(swModel); cmd != nil || m.cond.hold != (swHold{}) || len(*calls) != 0 {
		t.Errorf("expired request acted: cmd %v hold %+v", cmd != nil, m.cond.hold)
	}
	select {
	case r := <-done:
		if r.Result != "error" {
			t.Errorf("answer %+v", r)
		}
	default:
		t.Error("no answer")
	}
	m.cond.holdOn(m.snap, holdTestClient, "a", holdT0)
	next, _ = m.Update(voiceScreenMsg{release: true, expires: past, done: done})
	if next.(swModel).cond.hold.session != "a" {
		t.Error("expired release acted")
	}
	// One taken at the last moment can still answer before the caller goes.
	setTmuxTimeout(t, 2*time.Second)
	at := time.Now()
	voiceScreenVia(func(msg tea.Msg) {
		m := msg.(voiceScreenMsg)
		if left := m.expires.Sub(at); left < 3*time.Second || left > 4*time.Second {
			t.Errorf("expires after %v", left)
		}
		m.done <- voiceScreenResult{Result: "held"}
	}, remoteDeferTimeout)("a", "", false)
}

func TestVoiceScreenVia(t *testing.T) {
	fn := voiceScreenVia(func(msg tea.Msg) {
		m := msg.(voiceScreenMsg)
		m.done <- voiceScreenResult{Result: m.session + m.client}
	}, time.Second)
	if r := fn("a", "c", false); r.Result != "ac" {
		t.Errorf("%+v", r)
	}
	slow := voiceScreenVia(func(tea.Msg) {}, 10*time.Millisecond)
	if r := slow("a", "", false); r.Result != "error" {
		t.Errorf("a lobby that does not answer: %+v", r)
	}
}

func TestVoiceScreenRoutes(t *testing.T) {
	hub, h := remoteTestHub(t, nil, newFakeRemote())
	post := func(path, body string) *httptest.ResponseRecorder {
		return serve(h, remoteReq("POST", path, body, remoteTestToken))
	}
	if rec := post("/remote/voice/screen", `{"session":"a"}`); rec.Code != 503 || resultOf(t, rec) != "error" {
		t.Errorf("no lobby: %d %s", rec.Code, rec.Body)
	}
	var asked []string
	var answer voiceScreenResult
	hub.setScreenFn(func(session, client string, release bool) voiceScreenResult {
		if release {
			session = "RELEASE"
		}
		asked = append(asked, session+"|"+client)
		return answer
	})
	for _, body := range []string{`{}`, `{"client":"c"}`, `{"session":"a","x":1}`, `nope`} {
		if rec := post("/remote/voice/screen", body); rec.Code != 400 || resultOf(t, rec) != "bad request" {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if len(asked) != 0 {
		t.Fatalf("a bad request reached the lobby: %v", asked)
	}
	for result, code := range map[string]int{"held": 200, "gone": 404, "asleep": 409, "no_screen": 409, "which_screen": 409, "error": 500} {
		answer = voiceScreenResult{Result: result}
		if rec := post("/remote/voice/screen", `{"session":"a","client":"c"}`); rec.Code != code || resultOf(t, rec) != result {
			t.Errorf("%s: %d %s", result, rec.Code, rec.Body)
		}
	}
	answer = voiceScreenResult{Result: "which_screen", Clients: []voiceScreenClient{{"c1", "a"}}}
	if rec := post("/remote/voice/screen", `{"session":"a"}`); strings.TrimSpace(rec.Body.String()) != `{"result":"which_screen","clients":[{"client":"c1","session":"a"}]}` {
		t.Errorf("body %s", rec.Body)
	}
	asked = nil
	for _, result := range []string{"released", "nothing held"} {
		answer = voiceScreenResult{Result: result}
		if rec := post("/remote/voice/release", ""); rec.Code != 200 || resultOf(t, rec) != result {
			t.Errorf("%s: %d %s", result, rec.Code, rec.Body)
		}
	}
	if !reflect.DeepEqual(asked, []string{"RELEASE|", "RELEASE|"}) {
		t.Errorf("asked %v", asked)
	}
	if rec := serve(h, remoteReq("POST", "/remote/voice/release", "", "")); rec.Code != 401 {
		t.Errorf("no token: %d", rec.Code)
	}
}

func TestVoiceCmdScreenAndRelease(t *testing.T) {
	var code int
	var reply, path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		path, body = r.URL.Path, string(sent)
		w.WriteHeader(code)
		w.Write([]byte(reply))
	}))
	defer srv.Close()
	c := &voiceClient{base: srv.URL, token: "tok", http: srv.Client()}
	for _, tc := range []struct {
		args       []string
		code       int
		reply      string
		exit       int
		out, errs  string
		path, body string
	}{
		{[]string{"screen", "ondeck-3"}, 200, `{"result":"held"}`, 0, "HELD ondeck-3\n", "", "/remote/voice/screen", `{"client":"","session":"ondeck-3"}`},
		{[]string{"screen", "ondeck-3", "/dev/ttys001"}, 200, `{"result":"held"}`, 0, "HELD ondeck-3\n", "", "/remote/voice/screen", `{"client":"/dev/ttys001","session":"ondeck-3"}`},
		{[]string{"screen", "a"}, 409, `{"result":"which_screen","clients":[{"client":"/dev/ttys001","session":"x"},{"client":"/dev/ttys002","session":"y\u001b"}]}`, 1,
			"SCREEN /dev/ttys001 on x\nSCREEN /dev/ttys002 on y\n", "ondeck voice: refused (which_screen)\n", "/remote/voice/screen", `{"client":"","session":"a"}`},
		{[]string{"screen", "a"}, 409, `{"result":"no_screen"}`, 1, "", "ondeck voice: refused (no_screen)\n", "/remote/voice/screen", `{"client":"","session":"a"}`},
		{[]string{"screen", "a"}, 404, `{"result":"gone"}`, 1, "", "ondeck voice: refused (gone)\n", "/remote/voice/screen", `{"client":"","session":"a"}`},
		{[]string{"screen", "a"}, 409, `{"result":"asleep"}`, 1, "", "ondeck voice: refused (asleep)\n", "/remote/voice/screen", `{"client":"","session":"a"}`},
		{[]string{"screen", "a"}, 500, `{"result":"error"}`, 1, "", "ondeck voice: refused (error)\n", "/remote/voice/screen", `{"client":"","session":"a"}`},
		{[]string{"release"}, 200, `{"result":"released"}`, 0, "RELEASED\n", "", "/remote/voice/release", ""},
		{[]string{"release"}, 200, `{"result":"nothing held"}`, 0, "NOTHING HELD\n", "", "/remote/voice/release", ""},
		{[]string{"release"}, 500, `{"result":"error"}`, 1, "", "ondeck voice: refused (error)\n", "/remote/voice/release", ""},
	} {
		code, reply = tc.code, tc.reply
		exit, out, errs := runVoiceVerb(c, tc.args[0], tc.args[1:]...)
		if exit != tc.exit || out != tc.out || errs != tc.errs || path != tc.path || body != tc.body {
			t.Errorf("%v %s: exit %d out %q err %q path %s body %s", tc.args, tc.reply, exit, out, errs, path, body)
		}
	}
}

func TestVoiceCmdScreenUsage(t *testing.T) {
	for _, args := range [][]string{{"screen"}, {"screen", "a", "b", "c"}, {"release", "a"}} {
		var out, errb strings.Builder
		if code := runVoice(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "screen NAME [CLIENT] | release") {
			t.Errorf("%v: code %d err %q", args, code, errb.String())
		}
	}
}
