package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// launchLogName is the log of what the New session picker launched, and on
// which account, kept beside the warning log (warnLogPath). It is there to
// explain, weeks later, a session that started on the wrong one.
const launchLogName = "launches.log"

var launchLogMu sync.Mutex

// launchLogPath is the launch log's path. In the shared temp dir (no state
// dir, warnLogPath) its name carries the uid, as warnLogFallbackName does, so
// one user's 0600 file does not shut out another's.
func launchLogPath() string {
	warnPath, fallbackReason := warnLogPath()
	name := launchLogName
	if fallbackReason != nil {
		name = fmt.Sprintf("claudemux-launches-%d.log", os.Getuid())
	}
	return filepath.Join(filepath.Dir(warnPath), name)
}

// launchLogf appends one dated line to the launch log, line breaks flattened
// as in the warning log. The two share their cap and rotation (appendCapped).
// It never writes to stdout or stderr, and a log that cannot be written does
// not stop the launch: any failure is reported, with the line, to the warning
// log, which unlike teardownLogf is always on.
func launchLogf(format string, args ...any) {
	msg := warnLogFlatten.Replace(fmt.Sprintf(format, args...))
	path := launchLogPath()
	if err := appendLaunchLine(path, msg); err != nil {
		// Outside launchLogMu: warnLogf takes its own lock and does file I/O.
		// It never calls back here, and ignores its own log's failures.
		warnLogf("launch log %s could not be written (%v); may be missing there: %s", path, err, msg)
	}
}

// appendLaunchLine is appendCapped on the log at path, under its mutex.
func appendLaunchLine(path, msg string) error {
	launchLogMu.Lock()
	defer launchLogMu.Unlock()
	return appendCapped("launchLogf", path, msg, nil)
}
