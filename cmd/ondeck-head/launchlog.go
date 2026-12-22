package main

import (
	"fmt"
	"io"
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
// as in the warning log. The two share their cap, rotation and handling of
// failures (appendCapped): it never writes to stdout or stderr, and a log
// that cannot be written does not stop the launch. One that cannot be opened
// is reported, with the lost line, to the warning log.
func launchLogf(format string, args ...any) {
	msg := warnLogFlatten.Replace(fmt.Sprintf(format, args...))
	path := launchLogPath()
	if !appendLaunchLine(path, msg) {
		// Outside launchLogMu: warnLogf takes its own lock and does file I/O.
		warnLogf("launch log %s could not be opened; not recorded there: %s", path, msg)
	}
}

// appendLaunchLine appends msg to the log at path and reports whether the log
// opened: appendCapped calls its note only once it has.
func appendLaunchLine(path, msg string) (opened bool) {
	launchLogMu.Lock()
	defer launchLogMu.Unlock()
	appendCapped("launchLogf", path, msg, func(io.Writer, string) { opened = true })
	return opened
}
