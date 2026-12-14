//go:build !windows

package main

import "syscall"

// lowerPriority runs the hook writer below Stash (nice 10), best effort.
func lowerPriority(pid int) {
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, pid, 10)
}

func llamaSysProcAttr() *syscall.SysProcAttr { return nil }
