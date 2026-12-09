package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var remoteLogMu sync.Mutex

// Only fixed capture diagnostics are supplied by callers. Never write
// credentials, session IDs, desktop contents or arbitrary network errors.
func writeRemoteDiagnostic(enrollmentPath, message string) {
	if !filepath.IsAbs(enrollmentPath) || len(message) > 160 || strings.ContainsAny(message, "\r\n") {
		return
	}
	remoteLogMu.Lock()
	defer remoteLogMu.Unlock()
	path := filepath.Join(filepath.Dir(enrollmentPath), "capture.log")
	line := time.Now().UTC().Format(time.RFC3339Nano) + " " + message + "\n"
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return
		}
		if info.Size()+int64(len(line)) > 64*1024 {
			flags = os.O_WRONLY | os.O_TRUNC
		}
	} else if !os.IsNotExist(err) {
		return
	}
	file, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = file.WriteString(line)
}
