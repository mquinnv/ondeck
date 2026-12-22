package main

import (
	"encoding/json"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func voiceSession(state string) swSession {
	s := idleSession()
	s.Name, s.State, s.VoiceConductor = "voice", state, true
	return s
}

// VOICE takes the group badge's place: a deferred voice session shows DEFER
// only, and FIRST rides ahead of either.
func TestVoiceBadges(t *testing.T) {
	deferred, first := voiceSession("Idle"), voiceSession("Idle")
	deferred.Deferred, first.Priority = true, true
	for _, c := range []struct {
		sess swSession
		want []remoteBadge
	}{
		{voiceSession("Idle"), []remoteBadge{{"VOICE", "voice"}}},
		{deferred, []remoteBadge{{"DEFER", "defer"}}},
		{first, []remoteBadge{{"FIRST", "first"}, {"VOICE", "voice"}}},
	} {
		if got := swBadges(c.sess); !reflect.DeepEqual(got, c.want) {
			t.Errorf("swBadges(%+v) = %v, want %v", c.sess, got, c.want)
		}
	}
	// The topic column reserves DEFER's width, so VOICE must fit in it.
	if v, d := lipgloss.Width(swVoiceBadgeText()), lipgloss.Width(swDeferBadgeText(swSession{})); v > d {
		t.Errorf("VOICE badge is %d wide, over DEFER's %d", v, d)
	}
}

// Idle, the voice session is not drawn as your turn; a question in it is.
func TestVoiceRowState(t *testing.T) {
	for _, c := range []struct {
		state string
		want  lipgloss.Style
	}{{"Idle", swUnknownStyle}, {"Awaiting", swWaitStyle}} {
		_, style := swRowState(voiceSession(c.state), rt0, false)
		if got, want := style.GetForeground(), c.want.GetForeground(); got != want {
			t.Errorf("%s: foreground %v, want %v", c.state, got, want)
		}
	}
}

// The lobby row wears VOICE, with room for it left out of the topic column.
func TestVoiceLobbyRow(t *testing.T) {
	m := swTestModel()
	m.width = 120
	deferred := swSession{Name: "admin", State: "Idle", Context: -1, Deferred: true}
	m.snap.Sessions = []swSession{deferred}
	want := m.rowTopicW()
	m.snap.Sessions = []swSession{voiceSession("Idle")}
	if got := m.rowTopicW(); got != want {
		t.Errorf("rowTopicW = %d with a voice session, want %d as with a deferred one", got, want)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, " VOICE ") {
		t.Errorf("no VOICE badge in the lobby:\n%s", view)
	}
}

// The status page neither colours nor counts an idle voice session as waiting.
func TestVoiceStatusPageFleet(t *testing.T) {
	for _, c := range []struct {
		state   string
		waiting bool
		count   int
	}{{"Idle", false, 0}, {"Awaiting", true, 1}} {
		v := buildWebFleetView(swSnapshot{Sessions: []swSession{voiceSession(c.state)}}, RateLimits{}, false, nil, rt0, webHeadline{})
		if s := v.Sessions[0]; !s.Voice || s.Waiting != c.waiting || v.Counts.Waiting != c.count {
			t.Errorf("%s: voice %v waiting %v count %d, want true %v %d", c.state, s.Voice, s.Waiting, v.Counts.Waiting, c.waiting, c.count)
		}
	}
}

// A voice row with a deferred or closing badge wears no VOICE badge.
func TestVoiceLobbyRowOtherBadgeWins(t *testing.T) {
	deferred, closing := voiceSession("Idle"), voiceSession("Idle")
	deferred.Deferred, closing.Closing = true, "running"
	for _, sess := range []swSession{deferred, closing} {
		m := swTestModel()
		m.width = 160
		m.snap.Sessions = []swSession{sess}
		if view := ansi.Strip(m.View()); strings.Contains(view, "VOICE") {
			t.Errorf("closing %q deferred %v wears VOICE:\n%s", sess.Closing, sess.Deferred, view)
		}
	}
}

// The status page's pill follows the lobby's badge: off a closing, deferred or
// usage-limited row.
func TestVoiceStatusPagePill(t *testing.T) {
	page := string(webPageHTML)
	fn := regexp.MustCompile(`(?m)^  function voicePillShown\(s\) \{.*\}$`).FindString(page)
	if fn == "" {
		t.Fatal("webpage.html has no voicePillShown")
	}
	got := runPageHarness(t, fn+`
const s = { voice: true, state_raw: 'Idle' };
console.log(JSON.stringify({ shown: [s, { ...s, voice: false }, { ...s, closing: 'running' }, { ...s, deferred: true },
  { ...s, state_raw: 'Limited:1796140000', state: 'Limited' }].map(voicePillShown) }));
`)
	wantHarness(t, got, map[string]any{"shown": []any{true, false, false, false, false}})
	if !strings.Contains(page, "if (voicePillShown(s)) c.appendChild(voicePill());") {
		t.Error("nameCell does not draw the VOICE pill")
	}
}

// The glasses' and voice's fleet list does not call an idle voice session
// waiting; a question in it is.
func TestVoiceRemoteFleetWaiting(t *testing.T) {
	for state, waiting := range map[string]bool{"Idle": false, "Awaiting": true} {
		_, h := remoteTestHub(t, []swSession{voiceSession(state)}, newFakeRemote())
		var v remoteFleetView
		rec := serve(h, remoteReq("GET", "/remote/fleet", "", remoteTestToken))
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		if len(v.Sessions) != 1 || v.Sessions[0].Waiting != waiting {
			t.Errorf("%s: %+v, want waiting %v", state, v.Sessions, waiting)
		}
	}
}
