package main

import (
	"os"
	"strconv"
	"strings"
)

// cgroupMemoryLimitFiles are checked in order: cgroup v2, then cgroup v1.
var cgroupMemoryLimitFiles = []string{
	"/sys/fs/cgroup/memory.max",
	"/sys/fs/cgroup/memory/memory.limit_in_bytes",
}

// cgroupMemoryLimit returns the container memory limit in bytes, or false
// when there is none. cgroup v1 reports "unlimited" as a huge number.
func cgroupMemoryLimit(paths []string) (int64, bool) {
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		value := strings.TrimSpace(string(data))
		if value == "max" {
			return 0, false
		}
		limit, err := strconv.ParseInt(value, 10, 64)
		if err != nil || limit <= 0 || limit >= 1<<62 {
			return 0, false
		}
		return limit, true
	}
	return 0, false
}

// softMemoryLimit leaves headroom below the container limit for non-heap
// memory, so the GC works harder before the kernel OOM-kills the process.
func softMemoryLimit(containerLimit int64) int64 {
	return containerLimit / 10 * 9
}
