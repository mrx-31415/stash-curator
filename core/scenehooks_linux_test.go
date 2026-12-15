//go:build linux

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// alive reports whether pid is a running (not zombie) process.
func alive(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z"
}

func waitGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d still running", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func sleepBinary(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep binary")
	}
	return path
}

// The cancel and SIGTERM paths end the worker with os.Exit: the servers it
// still runs are stopped first.
func TestStopLlamaServersStopsEveryTrackedServer(t *testing.T) {
	server, err := trackLlamaServer(exec.Command(sleepBinary(t), "60"))
	if err != nil {
		t.Fatal(err)
	}
	stopLlamaServers()
	select {
	case <-server.done:
	case <-time.After(10 * time.Second):
		t.Fatal("tracked server still running")
	}
	liveLlamaServers.Lock()
	left := len(liveLlamaServers.set)
	liveLlamaServers.Unlock()
	if left != 0 {
		t.Fatalf("%d servers still registered", left)
	}
}

// A worker killed without any cleanup (os.Exit, SIGKILL) takes its writer
// with it.
func TestLlamaServerDiesWithItsWorker(t *testing.T) {
	if os.Getenv("CURATOR_TEST_WRITER_PARENT") == "1" {
		cmd := exec.Command(sleepBinary(t), "60")
		cmd.SysProcAttr = llamaSysProcAttr()
		if err := cmd.Start(); err != nil {
			fmt.Println("error", err)
			os.Exit(2)
		}
		fmt.Println(cmd.Process.Pid)
		os.Exit(0) // like daemonExitOnCancel before the fix: no stop
	}
	parent := exec.Command(os.Args[0], "-test.run=^TestLlamaServerDiesWithItsWorker$")
	parent.Env = append(os.Environ(), "CURATOR_TEST_WRITER_PARENT=1")
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	_, _ = io.Copy(io.Discard, out)
	_ = parent.Wait()
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("helper said %q", line)
	}
	waitGone(t, pid)
}

// Writers left by an earlier worker (one that died before this fix) are
// stopped before a new one starts; other programs are left alone.
func TestStaleLlamaServersAreStopped(t *testing.T) {
	src := sleepBinary(t)
	dir := t.TempDir()
	server := filepath.Join(dir, "llama-server")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(server, data, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := exec.Command(server, "60")
	if err := stale.Start(); err != nil {
		t.Fatal(err)
	}
	other := exec.Command(src, "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	go func() { _ = stale.Wait() }()
	stopStaleLlamaServers(server)
	waitGone(t, stale.Process.Pid)
	if !alive(other.Process.Pid) {
		t.Fatal("an unrelated process was stopped")
	}
	if err := other.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("unrelated process gone: %v", err)
	}
}
