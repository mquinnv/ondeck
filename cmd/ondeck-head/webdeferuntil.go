package main

import (
	"errors"
	"fmt"
	"time"
)

// The web remote's date and time picker. The page sends the moment it shows in
// Unix seconds, so a phone in another time zone sets that moment, and it is
// written here as the usual blocker text: everything past the handlers reads it
// as it would a typed "until …". See
// docs/superpowers/specs/2026-12-29-web-defer-until-design.md.

// remoteBlockerText is the blocker a phone defer or sleep writes: reason as
// typed when until is 0 (no time), else that moment leading the reason, in
// place of any time the reason already leads with.
func remoteBlockerText(reason string, until int64, now time.Time) (string, error) {
	if until == 0 {
		return reason, nil
	}
	// The text holds minutes, so the moment is checked at that grain.
	at := time.Unix(until, 0).In(now.Location()).Truncate(time.Minute)
	if !at.After(now) {
		return "", errors.New("that time has passed")
	}
	if at.After(now.AddDate(0, 0, untilMaxDays)) {
		return "", fmt.Errorf("that is more than %d days away", untilMaxDays)
	}
	if _, rest, ok := untilInText(reason, now); ok {
		reason = rest
	} else {
		// A stored date more than a week past no longer parses.
		reason = afterUntilText(reason)
	}
	// Always dated: a time that passes on the way reads as due, not as the
	// same time tomorrow.
	return joinUntil(at.Format("Mon Jan 2 3:04 PM"), reason), nil
}
