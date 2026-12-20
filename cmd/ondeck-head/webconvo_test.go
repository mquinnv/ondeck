package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestWebRemoteHTMLHasConvo(t *testing.T) {
	page := string(webRemoteHTML)
	if !strings.Contains(page, "const WebConvo") {
		t.Fatal("served page lacks const WebConvo")
	}
	if strings.Contains(page, "@@WEBCONVO@@") {
		t.Fatal("served page still has the splice marker")
	}
}

func TestWebConvoJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	if out, err := exec.Command(node, "--test", "webconvo_test.mjs").CombinedOutput(); err != nil {
		t.Fatalf("node tests failed: %v\n%s", err, out)
	}
}
