package main

import (
	"regexp"
	"testing"
)

// On the switchboard every letter is search text, so its help, and the chords
// listed under both views, must not promise a letter that acts by itself.
func TestRemoteHelpClaimsNoUnboundKey(t *testing.T) {
	page := string(webRemoteHTML)
	for _, name := range []string{"SWITCHBOARD_HELP", "CHORD_HELP"} {
		body := webKeyMapBody(t, page, name)
		for _, re := range []string{`\b\w always\b`, `\[\[[^\]]*'[A-Za-z?/]'`} {
			if m := regexp.MustCompile(re).FindString(body); m != "" {
				t.Errorf("%s claims a bare key: %q", name, m)
			}
		}
	}
}
