//go:build linux

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func readMountInfo() string {
	raw, _ := os.ReadFile("/proc/self/mountinfo")
	return string(raw)
}

// lockDatabaseSetup lets one process at a time create and migrate a database
// on a desktop share. The lock file is in the system's temporary folder, on
// the container's own storage. It is a safeguard: without it (no temporary
// folder, or a holder that takes over 30 s) setup goes ahead under SQLite's
// own locks.
func lockDatabaseSetup(path string) func() {
	name := fmt.Sprintf("stash-curator-%x.lock", sha256.Sum256([]byte(path)))
	file, err := os.OpenFile(filepath.Join(os.TempDir(), name), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return func() {}
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			break
		}
	}
	return func() { file.Close() }
}
