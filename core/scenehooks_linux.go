//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// llamaSysProcAttr: the kernel kills the hook writer when the worker dies,
// even by SIGKILL, so it cannot outlive a killed task. Pdeathsig follows
// the OS thread that started it; nothing here pins goroutines to threads
// (runtime.LockOSThread), so the Go runtime keeps that thread alive.
func llamaSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

// stopStaleLlamaServers kills hook writers left running by an earlier
// worker that died before it could stop them: processes running this
// server binary that this process did not start. Only one writer job runs
// at a time, so any other is a leftover.
func stopStaleLlamaServers(serverPath string) {
	want := serverPath
	if resolved, err := filepath.EvalSymlinks(serverPath); err == nil {
		want = resolved
	}
	ours := map[int]bool{os.Getpid(): true}
	liveLlamaServers.Lock()
	for server := range liveLlamaServers.set {
		ours[server.cmd.Process.Pid] = true
	}
	liveLlamaServers.Unlock()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || ours[pid] {
			continue
		}
		exe, err := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if err != nil {
			continue // gone, or not ours to inspect
		}
		// A binary replaced by a plugin update reads as "path (deleted)".
		if strings.TrimSuffix(exe, " (deleted)") == want {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}
