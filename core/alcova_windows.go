//go:build windows

package main

import (
	"os"
	"os/exec"
	"strconv"
)

func ownGroup() {}

// endGroup ends this build and what it started.
func endGroup() {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(os.Getpid())).Run()
}
