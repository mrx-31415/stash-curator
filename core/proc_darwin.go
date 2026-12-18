//go:build darwin

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// processCmdline returns a process's NUL-separated argv. macOS has no
// `/proc`, so it comes from the `kern.procargs2` sysctl. Without this the
// worker ownership checks never recognize a live daemon and every Curator
// invocation spawns another one.
func processCmdline(pid int) ([]byte, error) {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, err
	}
	return parseProcArgs2(buf)
}

// processPids lists this user's processes. Worker daemons always run as the
// user that runs Stash, so other users' processes are never candidates.
func processPids() []int {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil {
		return nil
	}
	pids := make([]int, 0, len(procs))
	for _, p := range procs {
		if pid := int(p.Proc.P_pid); pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids
}
