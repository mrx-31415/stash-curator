package main

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func storedPerformerRating(t *testing.T, db dbx) (rating sql.NullInt64, gender, birthdate sql.NullString) {
	t.Helper()
	if err := db.QueryRow(`SELECT rating100, gender, birthdate FROM source_performer WHERE performer_id = 'p'`).
		Scan(&rating, &gender, &birthdate); err != nil {
		t.Fatal(err)
	}
	return rating, gender, birthdate
}

// A rating or detail cleared in Stash is cleared here too.
func TestSyncClearsPerformerDetails(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	repo := newSyncRepository(db)
	rated := adaptSyncPerformer(jvObj(jvKey("id", jvStr("p")), jvKey("name", jvStr("P")),
		jvKey("rating100", jvInt(80)), jvKey("gender", jvStr("FEMALE")), jvKey("birthdate", jvStr("1990-01-01"))), true)
	if _, err := repo.upsertEntity(&rated); err != nil {
		t.Fatal(err)
	}
	if rating, _, _ := storedPerformerRating(t, db); rating.Int64 != 80 {
		t.Fatalf("rating = %v, want 80", rating)
	}
	cleared := adaptSyncPerformer(jvObj(jvKey("id", jvStr("p")), jvKey("name", jvStr("P"))), true)
	if _, err := repo.upsertEntity(&cleared); err != nil {
		t.Fatal(err)
	}
	if rating, gender, birthdate := storedPerformerRating(t, db); rating.Valid || gender.Valid || birthdate.Valid {
		t.Fatalf("kept cleared details: rating %v, gender %v, birthdate %v", rating, gender, birthdate)
	}
}

// Databases synced before the fix hold an old rating under the hash of the
// cleared one. After the migration an ordinary sync repairs them, even though
// nothing in Stash is newer than the watermark.
func TestPerformerResyncMigrationRepairsKeptRatings(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	raw := `{"id": "p", "name": "P", "rating100": null, "updated_at": "2026-01-01T00:00:00Z", "tags": []}`
	parsed, err := parseJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	cleared := adaptSyncPerformer(parsed, true)
	repo := newSyncRepository(db)
	if _, err := repo.upsertEntity(&cleared); err != nil {
		t.Fatal(err)
	}
	if err := repo.startRun("old", "full", "v", 1); err != nil {
		t.Fatal(err)
	}
	if err := repo.finishRun("old", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE source_performer SET rating100 = 80;
INSERT INTO sync_cursor(entity_type, watermark, page_cursor, state, updated_at_ms, run_id, baseline_watermark)
VALUES ('performer', '2026-02-01T00:00:00Z', NULL, 'complete', 1, 'old', '2026-01-15T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"data": {"findPerformers": {"count": 1, "performers": [` + raw + `]}}}`))
	}))
	defer server.Close()
	service, err := newSyncService(server.URL, nil, repo, 10)
	if err != nil {
		t.Fatal(err)
	}
	sync := func(runID string) {
		t.Helper()
		if err := repo.startRun(runID, "incremental", "v", 2); err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.syncEntity(runID, syncPerformerOperation, false, 0, 1); err != nil {
			t.Fatal(err)
		}
	}
	sync("before")
	if rating, _, _ := storedPerformerRating(t, db); !rating.Valid {
		t.Fatal("the fixture should reproduce the skipped row")
	}
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations {
		if strings.Contains(m.name, "resync_performers") {
			if _, err := db.Exec(m.sql); err != nil {
				t.Fatal(err)
			}
		}
	}
	sync("after")
	if rating, _, _ := storedPerformerRating(t, db); rating.Valid {
		t.Fatalf("rating = %v after the repair, want none", rating)
	}
}
