package main

import (
	"regexp"
	"strings"
	"testing"
)

func addFutureMigration(t *testing.T, db dbx, version int) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO schema_migration(version, name, checksum, applied_at_ms)
VALUES (?, 'future', 'unknown', 1)`, version); err != nil {
		t.Fatal(err)
	}
}

// A sidecar a newer Curator migrated still opens when its newer migrations
// left older builds able to read it (the downgrade or dev-build case).
func TestNewerCompatibleSchemaStillOpens(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1_700_000_000_000); err != nil {
		t.Fatal(err)
	}
	status, err := queryMigrationStatus(db)
	if err != nil {
		t.Fatal(err)
	}
	latest := status.latestVersion
	addFutureMigration(t, db, latest+1)
	addFutureMigration(t, db, latest+2)
	if err := migrate(db, 1_700_000_000_001); err != nil {
		t.Fatalf("migrate against a newer compatible schema: %v", err)
	}
	status, err = queryMigrationStatus(db)
	if err != nil {
		t.Fatal(err)
	}
	if status.schemaVersion() != latest+2 || status.currentVersion != latest || len(status.pending) != 0 || len(status.ahead) != 2 {
		t.Fatalf("unexpected status: %+v", status)
	}
}

// A newer migration that breaks older builds raises min_reader_version, and
// then this build refuses with a message that tells the user what to do.
func TestNewerIncompatibleSchemaIsRefused(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1_700_000_000_000); err != nil {
		t.Fatal(err)
	}
	status, _ := queryMigrationStatus(db)
	future := status.latestVersion + 1
	addFutureMigration(t, db, future)
	if _, err := db.Exec(`CREATE TABLE schema_compat (id INTEGER PRIMARY KEY CHECK (id = 1), min_reader_version INTEGER NOT NULL) STRICT`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_compat VALUES (1, ?)`, future); err != nil {
		t.Fatal(err)
	}
	_, err := queryMigrationStatus(db)
	if err == nil || !isSchemaSkewError(err) || !strings.Contains(err.Error(), "Update Curator") {
		t.Fatalf("want a reader-too-old error, got %v", err)
	}
}

// Older builds keep working against newer data only while migrations are
// additive. A migration after this check landed that drops or renames
// something must say so: raise schema_compat.min_reader_version, or explain in
// a comment naming min_reader_version why older builds are unaffected.
func TestBreakingMigrationsRaiseMinReaderVersion(t *testing.T) {
	const checkedFrom = 56
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	breaking := regexp.MustCompile(`(?i)\bDROP\s+(TABLE|COLUMN|VIEW|TRIGGER)\b|\bRENAME\b`)
	for _, m := range migrations {
		if m.version < checkedFrom || !breaking.MatchString(m.sql) {
			continue
		}
		if !strings.Contains(m.sql, "min_reader_version") {
			t.Errorf("migration %d drops or renames schema but does not raise schema_compat.min_reader_version", m.version)
		}
	}
}
