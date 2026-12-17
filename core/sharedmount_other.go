//go:build !linux

package main

// Desktop shares only appear inside Docker Desktop's Linux containers.
func readMountInfo() string { return "" }

func lockDatabaseSetup(string) func() { return func() {} }
