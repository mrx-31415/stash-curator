// Ordered, checksummed SQLite migrations — a port of
// curator/storage/migrations.py with identical checksums and status
// semantics, so a sidecar migrated by either implementation is accepted by
// the other. The SQL files under migrations/ are byte-identical copies of
// curator/storage/sql/ (guarded by tests/core/test_backend.py), which makes
// the sha256 checksums match by construction.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

type migration struct {
	version  int
	name     string
	sql      string
	checksum string
}

type migrationStatus struct {
	currentVersion int
	latestVersion  int
	applied        []int
	pending        []int
	// ahead lists versions applied by a newer Curator that this build does
	// not ship. They are tolerated unless one raised schema_compat's
	// min_reader_version above latestVersion (see readerTooOldError).
	ahead []int
}

// readerTooOldError is the message for a sidecar that a newer Curator changed
// in a way this build cannot read. isSchemaSkewError matches it.
const readerTooOldError = "Curator data needs a newer Curator"

// schemaVersion is the highest schema version applied to the sidecar,
// including versions from a newer Curator.
func (s migrationStatus) schemaVersion() int {
	if len(s.ahead) > 0 {
		return s.ahead[len(s.ahead)-1]
	}
	return s.currentVersion
}

// minReaderVersion reads the oldest schema a Curator build must know to use
// this sidecar. Migrations that break older builds (dropping or renaming
// something they use) raise it; a sidecar without the table has had none.
func minReaderVersion(db dbx) (int, error) {
	var exists int
	err := db.QueryRow(`SELECT 1 FROM sqlite_master WHERE type='table' AND name='schema_compat'`).Scan(&exists)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var version int
	err = db.QueryRow(`SELECT min_reader_version FROM schema_compat WHERE id=1`).Scan(&version)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return version, err
}

var loadedMigrations []migration

func loadMigrations() ([]migration, error) {
	if loadedMigrations != nil {
		return loadedMigrations, nil
	}
	entries, err := migrationFS.ReadDir("migrations")
	if err != nil {
		return nil, err
	}
	var migrations []migration
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "_") || !strings.HasSuffix(name, ".sql") {
			continue
		}
		prefix, rest, found := strings.Cut(name, "_")
		if !found || prefix == "" || !allDigits(prefix) {
			return nil, fmt.Errorf("invalid migration filename: %s", name)
		}
		version, err := strconv.Atoi(prefix)
		if err != nil {
			return nil, fmt.Errorf("invalid migration filename: %s", name)
		}
		content, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			return nil, err
		}
		sqlText := string(content)
		sum := sha256.Sum256(content)
		migrations = append(migrations, migration{
			version:  version,
			name:     strings.TrimSuffix(rest, ".sql"),
			sql:      sqlText,
			checksum: hex.EncodeToString(sum[:]),
		})
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].version < migrations[j].version })
	versions := make([]int, len(migrations))
	for i := range migrations {
		versions[i] = migrations[i].version
	}
	if len(migrations) == 0 || versions[0] != 1 {
		return nil, fmt.Errorf("migration versions must be contiguous from 1: %v", versions)
	}
	for i := 1; i < len(migrations); i++ {
		if versions[i] != versions[i-1]+1 {
			return nil, fmt.Errorf("migration versions must be contiguous from 1: %v", versions)
		}
	}
	loadedMigrations = migrations
	return migrations, nil
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// completeStatement mirrors Python's sqlite3.complete_statement: true only
// when a statement is terminated by a top-level semicolon. Input that ends
// without one is incomplete (verified against sqlite3.complete_statement).
func completeStatement(buffer string) bool {
	state := 0 // 0 normal, 1 line comment, 2 block comment, 3 string, 4 quoted ident, 5 bracket ident, 6 backtick ident
	previousWord, beforePreviousWord := "", ""
	trigger, afterSemicolon, triggerEnd := false, false, false
	for i := 0; i < len(buffer); i++ {
		c := buffer[i]
		next := byte(0)
		if i+1 < len(buffer) {
			next = buffer[i+1]
		}
		switch state {
		case 1: // line comment
			if c == '\n' {
				state = 0
			}
		case 2: // block comment
			if c == '*' && next == '/' {
				state = 0
				i++
			}
		case 3: // 'string'
			if c == '\'' {
				if next == '\'' {
					i++
				} else {
					state = 0
				}
			}
		case 4: // "quoted ident"
			if c == '"' {
				if next == '"' {
					i++
				} else {
					state = 0
				}
			}
		case 5: // [bracket ident]
			if c == ']' {
				state = 0
			}
		case 6: // `backtick ident`
			if c == '`' {
				state = 0
			}
		default:
			switch {
			case c == '-' && next == '-':
				state = 1
				i++
			case c == '/' && next == '*':
				state = 2
				i++
			case c == '\'':
				afterSemicolon, triggerEnd = false, false
				state = 3
			case c == '"':
				afterSemicolon, triggerEnd = false, false
				state = 4
			case c == '[':
				afterSemicolon, triggerEnd = false, false
				state = 5
			case c == '`':
				afterSemicolon, triggerEnd = false, false
				state = 6
			case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_':
				start := i
				for i+1 < len(buffer) && (buffer[i+1] >= 'a' && buffer[i+1] <= 'z' || buffer[i+1] >= 'A' && buffer[i+1] <= 'Z' || buffer[i+1] >= '0' && buffer[i+1] <= '9' || buffer[i+1] == '_') {
					i++
				}
				word := strings.ToUpper(buffer[start : i+1])
				if word == "TRIGGER" && (previousWord == "CREATE" || beforePreviousWord == "CREATE" && (previousWord == "TEMP" || previousWord == "TEMPORARY")) {
					trigger = true
				}
				// A trigger finishes at ; END ;, including bodies containing CASE END.
				triggerEnd = word == "END" && afterSemicolon
				afterSemicolon = false
				beforePreviousWord, previousWord = previousWord, word
			case c == ';':
				if !trigger || triggerEnd {
					return true
				}
				afterSemicolon = true
			default:
				if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
					afterSemicolon, triggerEnd = false, false
				}
			}
		}
	}
	return false
}

// splitStatements mirrors migrations._statements: accumulate lines until
// complete, then strip and emit; trailing non-empty buffer is an error.
func splitStatements(sql string) ([]string, error) {
	var statements []string
	buffer := ""
	start := 0
	for i := 0; i <= len(sql); i++ {
		if i == len(sql) || sql[i] == '\n' {
			end := i
			if i < len(sql) {
				end = i + 1 // keep the newline, like splitlines(keepends=True)
			}
			line := sql[start:end]
			start = i + 1
			buffer += line
			if completeStatement(buffer) {
				statement := strings.TrimSpace(buffer)
				if statement != "" {
					statements = append(statements, statement)
				}
				buffer = ""
			}
		}
	}
	if strings.TrimSpace(buffer) != "" {
		return nil, fmt.Errorf("migration ends with an incomplete SQL statement")
	}
	return statements, nil
}

// movedMigrations are migrations whose number changed before release: a
// pre-release build applied `name` as version `from`, and the packaged
// version is `to`. Only a row matching the name and the packaged checksum is
// moved, so the migration now numbered `from` still runs afterwards.
var movedMigrations = []struct {
	from, to int
	name     string
}{
	// Performer matchups were tried as 0056 before 0056 went to external
	// dismissals.
	{56, 57, "performer_matchup"},
}

func movedVersion(version int, name, checksum string, known map[int]migration) int {
	for _, moved := range movedMigrations {
		packaged, ok := known[moved.to]
		if version == moved.from && name == moved.name && ok && packaged.name == moved.name && checksum == packaged.checksum {
			return moved.to
		}
	}
	return version
}

// renumberMovedMigrations rewrites the moved rows. It writes, so only
// migrate calls it, after the bookkeeping table exists.
func renumberMovedMigrations(db dbx, migrations []migration) error {
	for _, moved := range movedMigrations {
		var packaged *migration
		for i := range migrations {
			if migrations[i].version == moved.to && migrations[i].name == moved.name {
				packaged = &migrations[i]
			}
		}
		if packaged == nil {
			continue
		}
		if _, err := db.Exec(`UPDATE schema_migration SET version=?
WHERE version=? AND name=? AND checksum=?
  AND NOT EXISTS (SELECT 1 FROM schema_migration WHERE version=?)`,
			moved.to, moved.from, moved.name, packaged.checksum, moved.to); err != nil {
			return err
		}
	}
	return nil
}

func queryMigrationStatus(db dbx) (migrationStatus, error) {
	migrations, err := loadMigrations()
	if err != nil {
		return migrationStatus{}, err
	}
	if _, err := db.Exec(`
CREATE TABLE IF NOT EXISTS schema_migration (
    version INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    checksum TEXT NOT NULL,
    applied_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return migrationStatus{}, err
	}
	rows, err := db.Query(`SELECT version, name, checksum, applied_at_ms FROM schema_migration ORDER BY version`)
	if err != nil {
		return migrationStatus{}, err
	}
	defer rows.Close()
	known := make(map[int]migration, len(migrations))
	for i := range migrations {
		known[migrations[i].version] = migrations[i]
	}
	var applied []int
	var unknown []int
	for rows.Next() {
		var version int
		var name, checksum string
		var appliedAtMs int64
		if err := rows.Scan(&version, &name, &checksum, &appliedAtMs); err != nil {
			return migrationStatus{}, err
		}
		// A moved migration still under its old number reads as its new one
		// (migrate renumbers it), so read-only checks such as backup
		// validation accept it.
		version = movedVersion(version, name, checksum, known)
		if _, ok := known[version]; !ok {
			unknown = append(unknown, version)
			continue
		}
		expected := known[version]
		if name != expected.name || checksum != expected.checksum {
			return migrationStatus{}, fmt.Errorf("migration %d does not match the packaged checksum", version)
		}
		applied = append(applied, version)
	}
	if err := rows.Err(); err != nil {
		return migrationStatus{}, err
	}
	rows.Close()
	latest := migrations[len(migrations)-1].version
	if len(unknown) > 0 {
		// Known versions run contiguously from 1, so every unknown one is newer.
		sort.Ints(unknown)
		minReader, err := minReaderVersion(db)
		if err != nil {
			return migrationStatus{}, err
		}
		if minReader > latest {
			return migrationStatus{}, fmt.Errorf(
				"%s: it was updated to schema %d, which needs schema %d or later, and this version reads up to %d. Update Curator, or restore a backup made with this version",
				readerTooOldError, unknown[len(unknown)-1], minReader, latest)
		}
	}
	sort.Ints(applied)
	appliedSet := make(map[int]bool, len(applied))
	for _, version := range applied {
		appliedSet[version] = true
	}
	var pending []int
	for _, m := range migrations {
		if !appliedSet[m.version] {
			pending = append(pending, m.version)
		}
	}
	current := 0
	if len(applied) > 0 {
		current = applied[len(applied)-1]
	}
	return migrationStatus{
		currentVersion: current,
		latestVersion:  latest,
		applied:        applied,
		pending:        pending,
		ahead:          unknown,
	}, nil
}

// migrate applies every pending migration transactionally, mirroring
// MigrationRunner.migrate: re-check inside the transaction because another
// plugin operation may have applied a version while this one waited for the
// writer lock.
func migrate(db dbx, appliedAtMs int64) error {
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	status, err := queryMigrationStatus(db)
	if err != nil {
		return err
	}
	if err := renumberMovedMigrations(db, migrations); err != nil {
		return err
	}
	pending := make(map[int]bool, len(status.pending))
	for _, version := range status.pending {
		pending[version] = true
	}
	for i := range migrations {
		m := migrations[i]
		if !pending[m.version] {
			continue
		}
		if err := migrateOne(db, m, appliedAtMs); err != nil {
			return err
		}
	}
	return nil
}

func migrateOne(db dbx, m migration, appliedAtMs int64) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err
	}
	defer conn.ExecContext(ctx, "ROLLBACK")
	var present int
	err = conn.QueryRowContext(ctx, `SELECT 1 FROM schema_migration WHERE version=?`, m.version).Scan(&present)
	if err == nil {
		// Another operation applied it while this one waited for the lock.
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	statements, err := splitStatements(m.sql)
	if err != nil {
		return err
	}
	for _, statement := range statements {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("migration %d: %v", m.version, err)
		}
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO schema_migration(version, name, checksum, applied_at_ms) VALUES (?, ?, ?, ?)`,
		m.version, m.name, m.checksum, appliedAtMs); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, "COMMIT")
	return err
}
