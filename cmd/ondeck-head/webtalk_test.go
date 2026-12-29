package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestWebRemoteHTMLHasTalk(t *testing.T) {
	page := string(webRemoteHTML)
	convo, talk := strings.Index(page, "const WebConvo"), strings.Index(page, "const WebTalk")
	if talk < 0 {
		t.Fatal("served page lacks const WebTalk")
	}
	if talk < convo {
		t.Fatal("WebTalk reads WebConvo as the page loads, so it must come after it")
	}
	if strings.Contains(page, "@@WEBTALK@@") {
		t.Fatal("served page still has the splice marker")
	}
}

func TestWebTalkJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "--test", "webtalk_test.mjs").CombinedOutput(); err != nil {
		t.Fatalf("node tests failed: %v\n%s", err, out)
	}
}
