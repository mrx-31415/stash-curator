package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Files synced before migration 0055 get their dimensions once from Stash;
// later syncs do not ask again.
func TestBackfillFileQualityFillsOlderRowsOnce(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1_700_000_000_000); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO source_scene(scene_id, source_hash) VALUES ('1', 'fixture')`,
		`INSERT INTO source_file(file_id, scene_id, source_hash) VALUES ('10', '1', 'fixture'), ('11', '1', 'fixture')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	// Without a floor nothing is fetched.
	if err := backfillFileQuality(db, "http://127.0.0.1:1", map[string]string{}, nil); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`UPDATE curator_config SET config_json='{"min_video_height":1080}' WHERE singleton=1`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":{"findScenes":{"count":1,"scenes":[{"id":"1","files":[
{"id":"10","width":1920,"height":1080,"bit_rate":8000000},
{"id":"11","width":640,"height":360,"bit_rate":null}]}]}}}`)
	}))
	defer server.Close()
	for range 2 {
		if err := backfillFileQuality(db, server.URL, map[string]string{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("Stash queried %d times, want once", calls)
	}
	var width, height, bitRate sql.NullInt64
	if err := db.QueryRow(`SELECT width, height, bit_rate FROM source_file WHERE file_id='11'`).Scan(&width, &height, &bitRate); err != nil {
		t.Fatal(err)
	}
	if width.Int64 != 640 || height.Int64 != 360 || bitRate.Valid {
		t.Fatalf("file 11 = %v x %v @ %v", width, height, bitRate)
	}
	if err := db.QueryRow(`SELECT bit_rate FROM source_file WHERE file_id='10'`).Scan(&bitRate); err != nil || bitRate.Int64 != 8000000 {
		t.Fatalf("file 10 bit_rate = %v, %v", bitRate, err)
	}
}

// Setting a floor is enough: the next Curator request queues the resolution
// read in the worker, once, and nothing is queued without a floor.
func TestEnsureFileQualityQueuesOnceWithFloor(t *testing.T) {
	db, path := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	payload := taskPayload(path, "get_slate")
	pluginDir := t.TempDir()
	previousSpawn := spawnWorkerFn
	spawnWorkerFn = func(string) error { return nil }
	defer func() { spawnWorkerFn = previousSpawn }()
	jobs := func() int {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM curator_job WHERE job_type=?`, fileQualityTask).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	ensureFileQuality(pluginDir, payload, jvObj(), db)
	if jobs() != 0 {
		t.Fatal("queued without a quality floor")
	}
	if _, err := db.Exec(`UPDATE curator_config SET config_json='{"min_video_height":1080}' WHERE singleton=1`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		ensureFileQuality(pluginDir, payload, jvObj(), db)
	}
	if jobs() != 1 {
		t.Fatalf("file-quality jobs = %d, want 1", jobs())
	}
}
