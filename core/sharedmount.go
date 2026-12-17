package main

import (
	"path/filepath"
	"strings"
)

// Docker Desktop shares folders from a Mac or Windows host through a file
// layer on which memory mapped by several processes is not reliably shared.
// SQLite's WAL index lives in such memory: processes there miss each other's
// commits and overwrite them, which corrupts the database. The rollback
// journal needs only file locks, so databases on these mounts use that.
//
// Network shares are left on WAL: every Curator process runs on the same
// machine, where the mapping is coherent. So are other FUSE mounts, which
// include Unraid's and mergerfs.
var desktopShareTypes = map[string]bool{
	"fakeowner":     true,
	"virtiofs":      true,
	"fuse.grpcfuse": true,
	"grpcfuse":      true,
	"fuse.osxfs":    true,
	"osxfs":         true,
	"9p":            true,
}

// onDesktopShare reports whether the database is on such a mount; a variable
// so tests can pin it.
var onDesktopShare = func(path string) bool {
	return desktopShareTypes[mountType(readMountInfo(), realpath(filepath.Dir(path)))]
}

var mountPathUnescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// mountType returns the filesystem type of the mount holding dir, from the
// text of /proc/self/mountinfo; "" when unknown.
func mountType(mountinfo, dir string) string {
	best, kind := -1, ""
	for _, line := range strings.Split(mountinfo, "\n") {
		left, right, ok := strings.Cut(line, " - ")
		fields, after := strings.Fields(left), strings.Fields(right)
		if !ok || len(fields) < 5 || len(after) < 1 {
			continue
		}
		point := mountPathUnescape.Replace(fields[4])
		if dir != point && !strings.HasPrefix(dir, strings.TrimSuffix(point, "/")+"/") {
			continue
		}
		// A later mount on the same point hides the earlier one.
		if len(point) >= best {
			best, kind = len(point), after[0]
		}
	}
	return kind
}
