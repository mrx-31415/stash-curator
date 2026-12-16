//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCgroupStatReadsReclaimableCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.stat")
	if err := os.WriteFile(path, []byte("anon 100\nfile 4103\ninactive_file 4096\nactive_file 7\nfile_dirty 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := cgroupStat(path, "file"); got != 4103 {
		t.Fatalf("file = %d", got)
	}
	if got := cgroupStat(path, "file_dirty"); got != 3 {
		t.Fatalf("file_dirty = %d", got)
	}
	if got := cgroupStat(path, "missing"); got != 0 {
		t.Fatalf("missing = %d", got)
	}
}
