//go:build windows

package main

import "syscall"

// createNoWindow: a CreateProcess flag package syscall does not name.
const createNoWindow = 0x08000000

// llamaSysProcAttr starts the hook writer below Stash's priority and
// without a console window of its own.
func llamaSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | belowNormalPriorityClass}
}

// lowerPriority: on Windows the priority is set at start (llamaSysProcAttr).
func lowerPriority(int) {}
