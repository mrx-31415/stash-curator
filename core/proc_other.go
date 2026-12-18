//go:build !darwin

package main

import (
	"fmt"
	"os"
	"strconv"
)

// processCmdline returns a process's NUL-separated argv from `/proc`.
func processCmdline(pid int) ([]byte, error) {
	return os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
}

// processPids lists live pids from `/proc`; nil where there is none
// (Windows, which relies on the pid file alone).
func processPids() []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}
