//go:build unix

package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestProcZombie(t *testing.T) {
	if !procZombie([]byte("42 (curator core) Z 1 2 3")) {
		t.Fatal("zombie process not detected")
	}
	if procZombie([]byte("42 (curator core) S 1 2 3")) {
		t.Fatal("live process reported as zombie")
	}
}

// A live daemon must be recognized from its argv on every Unix, including
// macOS, which has no /proc. When it was not, every Curator invocation
// spawned another daemon and they piled up by the hundreds.
func TestWorkerPidIsWorkerRecognizesLiveDaemon(t *testing.T) {
	pluginDir := t.TempDir()
	// `; :` keeps the shell from exec'ing sleep, so its argv stays
	// `sh -c ... sh <pluginDir> daemon` for the life of the process.
	cmd := exec.Command("sh", "-c", "sleep 30; :", "sh", pluginDir, "daemon")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	pid := cmd.Process.Pid

	if !workerPidIsWorker(pid, pluginDir) {
		t.Fatalf("live daemon %d not recognized as a worker", pid)
	}
	if workerPidIsWorker(pid, t.TempDir()) {
		t.Fatal("daemon recognized as a worker of another plugin dir")
	}
	if workerPidIsWorker(os.Getpid(), pluginDir) {
		t.Fatal("test process recognized as a worker")
	}
	found := false
	for _, listed := range listWorkerDaemons(pluginDir) {
		found = found || listed == pid
	}
	if !found {
		t.Fatalf("listWorkerDaemons did not find live daemon %d", pid)
	}
}
