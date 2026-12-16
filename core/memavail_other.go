//go:build !linux

package main

// memAvailable: no cheap, reliable figure here; the caller skips its check.
func memAvailable() (int64, bool) { return 0, false }
