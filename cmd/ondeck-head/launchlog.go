package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// launchLogName is the log of what the New session picker launched, and on
// which account, kept beside the warning log (warnLogPath). It is there to
// explain, weeks later, a session that started on the wrong one.
const launchLogName = "launches.log"

var launchLogMu sync.Mutex

// launchLogf appends one dated line to the launch log, line breaks flattened
// as in the warning log. It has that log's cap too (warnLogMaxBytes, then
// renamed to launches.log.1), and like warnLogf it never writes to stdout or
// stderr: a failure goes to teardownLogf and the launch goes on.
func launchLogf(format string, args ...any) {
	msg := warnLogFlatten.Replace(fmt.Sprintf(format, args...))
	warnPath, _ := warnLogPath()
	path := filepath.Join(filepath.Dir(warnPath), launchLogName)
	launchLogMu.Lock()
	defer launchLogMu.Unlock()
	if info, err := os.Stat(path); err == nil && info.Size() > warnLogMaxBytes {
		// No file to rename is another lobby's rotation (see warnLogf).
		if err := os.Rename(path, path+".1"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			teardownLogf("launchLogf: rotating %s failed: %v", path, err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		teardownLogf("launchLogf: creating %s failed: %v", filepath.Dir(path), err)
		return
	}
	f, err := openTeardownLog(path) // append, private to the user
	if err != nil {
		teardownLogf("launchLogf: opening %s failed: %v", path, err)
		return
	}
	if _, err := fmt.Fprintf(f, "%s pid=%d %s\n", time.Now().Format(time.RFC3339), os.Getpid(), msg); err != nil {
		teardownLogf("launchLogf: writing to %s failed: %v", path, err)
	}
	if err := f.Close(); err != nil {
		teardownLogf("launchLogf: closing %s failed: %v", path, err)
	}
}
