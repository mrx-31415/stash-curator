//go:build windows

package main

// lowerPriority is a no-op on Windows, where there is no hook writer build.
func lowerPriority(int) {}
