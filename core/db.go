// SQLite connection setup for the backend ops, mirroring
// curator/storage/database.py connect_database: WAL for writable connections
// (a rollback journal on Docker Desktop shares, see sharedmount.go),
// foreign keys on, a shared 128 MiB page cache, and the read-only mmap for
// artifacts. Connections opened under an active trace are wrapped so every
// statement records a sqlite span, matching Python's ProfiledConnection.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

// dbx is the SQLite surface the backend ops use. *sql.DB satisfies it;
// tracedDB adds span recording while an operation trace is active.
type dbx interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
	Conn(ctx context.Context) (*sql.Conn, error)
	Close() error
}

// traceOf returns the span recorder attached to a traced connection, if any.
func traceOf(db dbx) *trace {
	if traced, ok := db.(*tracedDB); ok {
		return traced.t
	}
	return nil
}

// databasePath mirrors backend.py's _database_path: args.database_path, then
// settings.databasePath, then the plugin data directory.
func databasePath(pluginDir string, payload, settings jVal) string {
	configured := ""
	if args := payload.get("args"); args.kind == jObj {
		if v := args.get("database_path"); v.kind == jStr {
			configured = strings.TrimSpace(v.s)
		}
	}
	if configured == "" && settings.kind == jObj {
		if v := settings.get("databasePath"); v.kind == jStr {
			configured = strings.TrimSpace(v.s)
		}
	}
	if configured == "" {
		return filepath.Join(pluginDir, "data", "curator.sqlite3")
	}
	return expandUser(configured)
}

func expandUser(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	return path
}

// openDatabase opens the sidecar with Python-equivalent PRAGMAs and URI
// filenames; trace, when non-nil, records every statement as a sqlite span.
// The caller resolves the path (realpath) first, matching connect_database's
// path.expanduser().resolve().
func openDatabase(path string, readonly bool, trace *trace) (dbx, error) {
	uri := fileURI(path, readonly)
	db, err := sql.Open("sqlite3", uri)
	if err != nil {
		return nil, err
	}
	// Python uses one sqlite3.Connection per op; pin the pool to a single
	// connection so the binary never contends with itself (a read on one
	// pooled connection blocking this process's own write on another — a
	// failure mode the Python backend cannot hit and that NFS-backed
	// sidecars make more likely).
	db.SetMaxOpenConns(1)
	var out dbx = db
	if trace != nil {
		out = &tracedDB{db: db, t: trace}
	}
	// sql.Open does not connect; force a real connection so PRAGMA failures
	// surface here rather than on the first op.
	if _, err := out.Exec("SELECT 1"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := out.Exec("PRAGMA foreign_keys = ON"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := out.Exec("PRAGMA busy_timeout = 30000"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := out.Exec("PRAGMA cache_size = -131072"); err != nil {
		db.Close()
		return nil, err
	}
	if readonly {
		if _, err := out.Exec("PRAGMA mmap_size = 536870912"); err != nil {
			db.Close()
			return nil, err
		}
	} else {
		if err := setJournalMode(out, onDesktopShare(path)); err != nil {
			db.Close()
			return nil, err
		}
	}
	return out, nil
}

// setJournalMode puts a writable database in WAL mode, or in rollback-journal
// mode when its mount can't share WAL's index (see sharedmount.go). Leaving
// WAL needs the database to itself; while others have it open it stays in WAL,
// and a later open tries again.
func setJournalMode(db dbx, rollback bool) error {
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	wal := strings.EqualFold(mode, "wal")
	if rollback {
		if wal {
			if _, err := db.Exec("PRAGMA busy_timeout = 0"); err != nil {
				return err
			}
			_, err := db.Exec("PRAGMA journal_mode = DELETE")
			if _, restoreErr := db.Exec("PRAGMA busy_timeout = 30000"); restoreErr != nil {
				return restoreErr
			}
			if err != nil && !isBusyError(err) {
				return err
			}
		}
		// NORMAL is only safe against power loss in WAL mode.
		_, err := db.Exec("PRAGMA synchronous = FULL")
		return err
	}
	if !wal {
		if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
			return err
		}
	}
	_, err := db.Exec("PRAGMA synchronous = NORMAL")
	return err
}

// fileURI builds a Python-connect-style file URI: file:///abs/path with the
// mode=ro query for read-only opens.
func fileURI(path string, readonly bool) string {
	path = filepath.ToSlash(path)
	// SQLite expects /C:/...; without the slash Go emits C: as the authority.
	if len(path) >= 2 && path[1] == ':' {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path}
	if readonly {
		u.RawQuery = "mode=ro"
	}
	return u.String()
}

// openSidecar mirrors backend.py's _open: connect, migrate, apply settings.
// A SQLite busy failure can surface during the open/setup phase itself —
// concurrent first opens of a WAL sidecar race on the -shm recovery lock,
// which does not always invoke the busy handler. Migrations and plugin
// settings are transactional/idempotent, so the whole open is retried with
// backoff (the #109 mitigation), matching withTxn/execImmediate.
func openSidecar(pluginDir string, payload, settings jVal, attachArtifacts bool) (dbx, error) {
	opened := time.Now()
	defer func() {
		currentTrace().record("core", "sidecar.open", opened.UnixNano(), time.Since(opened).Nanoseconds(), jvNull())
	}()
	path := realpath(databasePath(pluginDir, payload, settings))
	parent := filepath.Dir(path)
	if _, err := os.Stat(parent); os.IsNotExist(err) {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, fmt.Errorf("could not create database directory: %v", err)
		}
	}
	unlock := func() {}
	if onDesktopShare(path) {
		unlock = lockDatabaseSetup(path)
	}
	defer unlock()
	var lastErr error
	for attempt := range busyRetryAttempts {
		stage := time.Now()
		db, err := openDatabase(path, false, currentTrace())
		currentTrace().record("core", "sidecar.connect", stage.UnixNano(), time.Since(stage).Nanoseconds(), jvNull())
		if err != nil {
			if isBusyError(err) && attempt < busyRetryAttempts-1 {
				lastErr = err
				time.Sleep(busyRetryBackoff(attempt))
				continue
			}
			return nil, err
		}
		stage = time.Now()
		err = migrate(db, nowMs())
		currentTrace().record("core", "sidecar.migrate", stage.UnixNano(), time.Since(stage).Nanoseconds(), jvNull())
		if err != nil {
			db.Close()
			if isBusyError(err) && attempt < busyRetryAttempts-1 {
				lastErr = err
				time.Sleep(busyRetryBackoff(attempt))
				continue
			}
			return nil, err
		}
		stage = time.Now()
		err = applyPluginSettings(db, settings, nowMs())
		if err == nil {
			err = syncLearningPause(db, settings, nowMs())
		}
		currentTrace().record("core", "sidecar.settings", stage.UnixNano(), time.Since(stage).Nanoseconds(), jvNull())
		if err != nil {
			db.Close()
			if isBusyError(err) && attempt < busyRetryAttempts-1 {
				lastErr = err
				time.Sleep(busyRetryBackoff(attempt))
				continue
			}
			return nil, err
		}
		if attachArtifacts {
			stage = time.Now()
			err = attachActiveArtifacts(db)
			currentTrace().record("core", "sidecar.artifacts", stage.UnixNano(), time.Since(stage).Nanoseconds(), jvNull())
			if err != nil {
				db.Close()
				if isBusyError(err) && attempt < busyRetryAttempts-1 {
					lastErr = err
					time.Sleep(busyRetryBackoff(attempt))
					continue
				}
				return nil, err
			}
		}
		return db, nil
	}
	return nil, lastErr
}

func nowMs() int64 {
	return timeNowUnixMilli()
}

// openSidecarReadPool opens a read-only, pooled connection to the sidecar
// for parallel bulk reads (the similar path's independent sidecar-table
// loads). The main sidecar connection stays pinned to a single connection
// (writes + artifact attaches); WAL allows unlimited concurrent readers, so
// the pool's readers never contend with the writer. Artifact generations are
// NOT attached here — those reads stay on the main connection, which is the
// only one that carries the ATTACHes.
func openSidecarReadPool(pluginDir string, payload, settings jVal) (dbx, error) {
	path := realpath(databasePath(pluginDir, payload, settings))
	db, err := sql.Open("sqlite3", fileURI(path, true))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	var out dbx = db
	if t := currentTrace(); t != nil {
		out = &tracedDB{db: db, t: t}
	}
	// sql.Open does not connect; force a real connection so open failures
	// surface here rather than on the first read.
	if _, err := out.Exec("SELECT 1"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := out.Exec("PRAGMA busy_timeout = 30000"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := out.Exec("PRAGMA cache_size = -131072"); err != nil {
		db.Close()
		return nil, err
	}
	return out, nil
}

// timeNowUnixMilli is injectable so Go tests can pin timestamps that the
// byte-identical differential comparisons depend on.
var timeNowUnixMilli = func() int64 { return time.Now().UnixMilli() }
