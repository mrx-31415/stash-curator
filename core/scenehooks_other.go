//go:build !linux

package main

// stopStaleLlamaServers: on Windows and macOS the exit paths stop the
// writer (stopLlamaServers); there is no leftover sweep.
func stopStaleLlamaServers(string) {}
