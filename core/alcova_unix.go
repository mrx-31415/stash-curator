//go:build !windows

package main

import "syscall"

// ownGroup puts this build and what it starts in a process group of its own.
func ownGroup() { _ = syscall.Setpgid(0, 0) }

// endGroup ends that group, this process included.
func endGroup() {
	if syscall.Getpgrp() == syscall.Getpid() {
		_ = syscall.Kill(0, syscall.SIGKILL)
	}
}
