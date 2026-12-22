package main

import (
	"fmt"
	"path/filepath"
	"sync"
)

// launchLogName is the log of what the New session picker launched, and on
// which account, kept beside the warning log (warnLogPath). It is there to
// explain, weeks later, a session that started on the wrong one.
const launchLogName = "launches.log"

var launchLogMu sync.Mutex

// launchLogf appends one dated line to the launch log, line breaks flattened
// as in the warning log. The two share their cap, rotation and handling of
// failures (appendCapped): it never writes to stdout or stderr, and a log
// that cannot be written does not stop the launch.
func launchLogf(format string, args ...any) {
	msg := warnLogFlatten.Replace(fmt.Sprintf(format, args...))
	warnPath, _ := warnLogPath()
	launchLogMu.Lock()
	defer launchLogMu.Unlock()
	appendCapped("launchLogf", filepath.Join(filepath.Dir(warnPath), launchLogName), msg, nil)
}
