//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCgroupStatReadsReclaimableCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.stat")
	if err := os.WriteFile(path, []byte("anon 100\ninactive_file 4096\nactive_file 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := cgroupStat(path, "inactive_file"); got != 4096 {
		t.Fatalf("inactive_file = %d", got)
	}
	if got := cgroupStat(path, "missing"); got != 0 {
		t.Fatalf("missing = %d", got)
	}
}
