package main

import (
	"bytes"
	_ "embed"
)

// webcountdown.js is the web pages' countdown to an upcoming session's return
// time. Both pages carry its marker inside their own script.
//
//go:embed webcountdown.js
var webCountdownJS []byte

const webCountdownMarker = "/*@@WEBCOUNTDOWN@@*/"

func spliceWebCountdown(page []byte) []byte {
	return bytes.Replace(page, []byte(webCountdownMarker), webCountdownJS, 1)
}
