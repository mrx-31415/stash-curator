package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestMountType(t *testing.T) {
	info := strings.Join([]string{
		`1 0 0:50 / / rw,relatime - overlay overlay rw`,
		`2 1 0:60 /Users/me/stash /root/.stash rw - fakeowner /run/host_mark/Users rw`,
		`3 1 8:1 /vol /root/.stash/data rw master:1 - ext4 /dev/vda1 rw`,
		`4 1 0:61 /x /with\040space rw - virtiofs share rw`,
		`5 1 0:62 / /mnt/user rw - fuse.shfs shfs rw`,
		`6 1 0:63 / /twice rw - ext4 a rw`,
		`7 6 0:64 / /twice rw - 9p b rw`,
		`broken line`,
	}, "\n")
	for dir, want := range map[string]string{
		"/":                         "overlay",
		"/root/.stash-other":        "overlay",
		"/root/.stash":              "fakeowner",
		"/root/.stash/plugins/x":    "fakeowner",
		"/root/.stash/data/curator": "ext4",
		"/with space/data":          "virtiofs",
		"/mnt/user/appdata":         "fuse.shfs",
		"/twice/data":               "9p",
	} {
		if got := mountType(info, dir); got != want {
			t.Errorf("mountType(%q) = %q, want %q", dir, got, want)
		}
	}
	if got := mountType("", "/data"); got != "" {
		t.Errorf("unknown mounts = %q, want none", got)
	}
}

// A database on a desktop share uses the rollback journal, also one created
// in WAL mode by an earlier version, once nobody else has it open.
func TestDesktopShareUsesRollbackJournal(t *testing.T) {
	previous := onDesktopShare
	t.Cleanup(func() { onDesktopShare = previous })
	path := filepath.Join(t.TempDir(), "curator.sqlite3")
	open := func(desktop bool) (dbx, string) {
		t.Helper()
		onDesktopShare = func(string) bool { return desktop }
		db, err := openDatabase(path, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		var mode string
		if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
			t.Fatal(err)
		}
		return db, mode
	}
	first, mode := open(false)
	if mode != "wal" {
		t.Fatalf("local storage uses %q, want wal", mode)
	}
	if _, err := first.Exec("CREATE TABLE kept (x); INSERT INTO kept VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	busy, mode := open(true)
	if mode != "wal" {
		t.Fatalf("a database in use switched to %q", mode)
	}
	busy.Close()
	first.Close()
	db, mode := open(true)
	defer db.Close()
	if mode != "delete" {
		t.Fatalf("desktop share uses %q, want delete", mode)
	}
	var kept int
	if err := db.QueryRow("SELECT x FROM kept").Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("lost data in the switch: %d, %v", kept, err)
	}
}
