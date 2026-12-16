//go:build linux

package main

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// memAvailable returns the memory the kernel says can be used without
// swapping (MemAvailable), in bytes; ok is false when it can't tell. In a
// container this is the host's figure unless the cgroup limit is lower,
// which memAvailable also checks.
func memAvailable() (int64, bool) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer file.Close()
	var avail int64 = -1
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[0] == "MemAvailable:" {
			kb, err := strconv.ParseInt(fields[1], 10, 64)
			if err == nil {
				avail = kb * 1024
			}
			break
		}
	}
	if avail < 0 {
		return 0, false
	}
	// cgroup v2 (Docker): a memory limit below the host's free memory is
	// what counts. Its usage includes page cache (Stash reading files fills
	// it, active or not), which the kernel drops under the limit before it
	// fails anyone, so file pages count as free; dirty ones still have to be
	// written first.
	if limit, ok := cgroupBytes("/sys/fs/cgroup/memory.max"); ok {
		if used, ok := cgroupBytes("/sys/fs/cgroup/memory.current"); ok {
			stat := "/sys/fs/cgroup/memory.stat"
			used -= cgroupStat(stat, "file") - cgroupStat(stat, "file_dirty") - cgroupStat(stat, "shmem")
			if limit > used {
				avail = min(avail, limit-used)
			} else {
				avail = 0
			}
		}
	}
	return avail, true
}

func cgroupStat(path, key string) int64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == key {
			value, _ := strconv.ParseInt(fields[1], 10, 64)
			return value
		}
	}
	return 0
}

func cgroupBytes(path string) (int64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	value, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return value, err == nil
}
