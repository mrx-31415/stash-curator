//go:build !linux && !windows

package main

import "syscall"

func llamaSysProcAttr() *syscall.SysProcAttr { return nil }
