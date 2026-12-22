package main

import "testing"

func TestSpokenNumber(t *testing.T) {
	for in, want := range map[string]string{
		"1306": "thirteen oh six", "1320": "thirteen twenty", "42": "forty-two", "7": "seven",
		"100": "one hundred", "2000": "two thousand", "306": "three oh six", "1100": "eleven hundred",
		"0": "zero", "12345": "one two three four five", "x": "x",
	} {
		if got := spokenNumber(in); got != want {
			t.Errorf("spokenNumber(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSpokenName(t *testing.T) {
	for in, want := range map[string]string{"ondeck-3": "ondeck three", "remix-6": "remix six", "phenix-crm-12": "phenix crm twelve"} {
		if got := spokenName(in); got != want {
			t.Errorf("spokenName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderBrief(t *testing.T) {
	detail := func(kind, body string, opts ...remoteOption) *remoteDetail {
		return &remoteDetail{Session: "ondeck-3", Kind: kind, Body: body, Episode: "ep1", Options: opts}
	}
	cases := []struct {
		name string
		v    voiceNextView
		want string
	}{
		{"ask", voiceNextView{remoteNextView: remoteNextView{Queue: remoteQueue{Pos: 1, Total: 2}, Working: 3,
			Detail: detail("ask", "Merge PR #1306 now?\nOr wait?", remoteOption{ID: "key:1", Label: "Yes"}, remoteOption{ID: "key:2", Label: "No"})}},
			"SESSION ondeck-3 (ondeck three)\nHANDLE ondeck-3 ep1\nKIND ask\nASKS Merge PR thirteen oh six now? Or wait?\n" +
				"OPTION key:1 option one: Yes\nOPTION key:2 option two: No\nQUEUE 1 of 2, 3 working\n"},
		{"permit", voiceNextView{remoteNextView: remoteNextView{Queue: remoteQueue{Pos: 1, Total: 1},
			Detail: detail("permit", "Run go test?", remoteOption{ID: "key:1", Label: "Allow once"})}},
			"SESSION ondeck-3 (ondeck three)\nHANDLE ondeck-3 ep1\nKIND permit\nASKS Run go test?\nOPTION key:1 option one: Allow once\nQUEUE 1 of 1, 0 working\n"},
		{"idle", voiceNextView{remoteNextView: remoteNextView{Queue: remoteQueue{Pos: 1, Total: 1}, Working: 1,
			Detail: detail("idle", "Done with PR 42.")}},
			"SESSION ondeck-3 (ondeck three)\nHANDLE ondeck-3 ep1\nKIND idle\nASKS Done with PR forty-two.\nQUEUE 1 of 1, 1 working\n"},
		{"empty", voiceNextView{remoteNextView: remoteNextView{Working: 4}}, "NOTHING WAITING, 4 working\n"},
		{"desk moved", voiceNextView{remoteNextView: remoteNextView{Queue: remoteQueue{Pos: 1, Total: 1},
			Detail: detail("idle", "ok")},
			DeskMoved: []voiceDeskMoved{{Session: "remix-6", Note: "answer at the desk"}}},
			"SESSION ondeck-3 (ondeck three)\nHANDLE ondeck-3 ep1\nKIND idle\nASKS ok\nQUEUE 1 of 1, 0 working\nDESK remix six: answer at the desk\n"},
		{"empty with desk", voiceNextView{DeskMoved: []voiceDeskMoved{{Session: "remix-6", Note: "answer at the desk"}}},
			"NOTHING WAITING, 0 working\nDESK remix six: answer at the desk\n"},
	}
	for _, c := range cases {
		if got := renderBrief(c.v); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
