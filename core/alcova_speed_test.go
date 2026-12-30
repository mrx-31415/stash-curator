package main

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// alcovaFilled gives every row the copies leave in a store, table by table,
// and how many rows the last copy wrote.
func alcovaFilled(t *testing.T, libraries ...string) (map[string][]string, int) {
	t.Helper()
	store := t.TempDir()
	db, err := openDatabase(filepath.Join(store, "curator.sqlite3"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(db, alcovaNow*1000); err != nil {
		t.Fatal(err)
	}
	wrote := 0
	for _, library := range libraries {
		before := alcovaCount(t, db, `SELECT total_changes()`)
		if _, _, err := alcovaFill(db, library, store); err != nil {
			t.Fatal(err)
		}
		wrote = alcovaCount(t, db, `SELECT total_changes()`) - before
	}
	if n := alcovaCount(t, db, `SELECT count(*) FROM pragma_foreign_key_check`); n != 0 {
		t.Errorf("%d rows point at nothing", n)
	}
	tables := map[string][]string{}
	names := []string{"scene_tag", "direct_tag_preference", "direct_tag_preference_history"}
	for _, table := range alcovaTables {
		names = append(names, table.table)
	}
	for _, table := range alcovaCopied {
		names = append(names, table.table)
	}
	for _, name := range names {
		rows, err := db.Query(`SELECT * FROM ` + name)
		if err != nil {
			t.Fatal(err)
		}
		columns, _ := rows.Columns()
		list := []string{}
		for rows.Next() {
			values := make([]any, len(columns))
			into := make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				t.Fatal(err)
			}
			list = append(list, fmt.Sprintf("%#v", values))
		}
		rows.Close()
		seen := map[string][]string{}
		for _, row := range list {
			seen[row] = append(seen[row], row)
		}
		tables[name] = sortedStringKeys(seen)
	}
	return tables, wrote
}

// Only what changed is written, and that must leave the same as a new store.
func TestAlcovaCopyingWhatChangedGivesTheSameAsCopyingAll(t *testing.T) {
	first := alcovaLibrary(t, 60)
	changed := alcovaLibrary(t, 70, `DELETE FROM scenes WHERE id IN (3, 8)`, `DELETE FROM scene_tags WHERE scene_id IN (3, 8) OR scene_id=12`,
		`DELETE FROM scene_performers WHERE scene_id IN (3, 8)`, `DELETE FROM history WHERE scene_id IN (3, 8)`,
		`UPDATE scenes SET title=NULL, height=NULL, rating=40 WHERE id=5`, `UPDATE scenes SET playable=0 WHERE id=6`, `UPDATE scenes SET duration=NULL WHERE id=7`,
		`INSERT INTO scene_tags VALUES(15, 4), (16, 4)`, `INSERT INTO performers(id, name, favorite) VALUES(11, 'New', 0)`,
		// The person before the others moves the places of the rest.
		`DELETE FROM scene_performers WHERE scene_id=21 AND performer_id=(SELECT min(performer_id) FROM scene_performers WHERE scene_id=21)`, `INSERT INTO scene_performers VALUES(22, 11)`,
		`INSERT INTO tag_ids VALUES(1, 'https://stashdb.org/graphql', 'a-lower-one'), (3, 'https://example.org/graphql', 'x')`, `DELETE FROM tag_ids WHERE tag_id=2`,
		`UPDATE tag_parents SET parent_id=2 WHERE tag_id=3`, `UPDATE moments SET seconds=31, end_seconds=40 WHERE id=1`, `UPDATE moments SET tag_id=2 WHERE id=2`,
		`INSERT INTO moments VALUES(3, 2, 5, NULL, 4)`, `INSERT INTO moment_tags VALUES(3, 1), (1, 4)`, `DELETE FROM moment_tags WHERE moment_id=2`,
		`INSERT INTO history VALUES(4, 'play', 1690000001), (4, 'play', 1690000001)`, `UPDATE tags SET favorite=0, name='Bike' WHERE id=1`, `UPDATE studios SET favorite=0, parent_id=2 WHERE id=1`)
	for _, step := range [][]string{{first, changed}, {changed, first}} {
		after, _ := alcovaFilled(t, step...)
		anew, _ := alcovaFilled(t, step[1])
		for name, rows := range anew {
			if !reflect.DeepEqual(after[name], rows) {
				t.Errorf("%s after a change:\n%s\nand anew:\n%s", name, strings.Join(after[name], "\n"), strings.Join(rows, "\n"))
			}
		}
		if len(anew["scene_tag"]) < 50 || len(anew["marker_tag"]) == 0 {
			t.Errorf("too little to compare: %d tags", len(anew["scene_tag"]))
		}
	}
	// What one says of the two tags is written anew: two rows out of two tables and in again.
	if _, wrote := alcovaFilled(t, first, first); wrote > 8 {
		t.Errorf("copying the same library again wrote %d rows", wrote)
	}
}

// Leaving out what the lists never show changes neither the lists nor their reasons.
func TestAlcovaStoringFewerReasonsKeepsTheLists(t *testing.T) {
	buildMaps = false
	defer func() { buildMaps, storeEveryReason = true, true }()
	library := alcovaLibrary(t, 120)
	var lists [2]map[string][]alcovaPick
	for i, every := range []bool{true, false} {
		storeEveryReason = every
		store, out := t.TempDir(), t.TempDir()
		if err := alcovaBuild(alcovaInput{Library: library, Store: store, Out: out, At: alcovaNow}, func(float64) {}); err != nil {
			t.Fatal(err)
		}
		lists[i] = alcovaLists(t, out)
		db, err := openDatabase(filepath.Join(store, "curator.sqlite3"), false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := attachActiveArtifacts(db); err != nil {
			t.Fatal(err)
		}
		listed := alcovaCount(t, db, `SELECT count(DISTINCT scene_id) FROM model_lane_order WHERE ordering='varied'`)
		with := alcovaCount(t, db, `SELECT count(*) FROM model_scene_score WHERE components_json<>'{}'`)
		if every && with != 120 || !every && with != listed || listed == 0 || listed == 120 {
			t.Errorf("every reason %v: %d scenes have theirs, %d are in a list", every, with, listed)
		}
		db.Close()
	}
	if !reflect.DeepEqual(lists[0], lists[1]) {
		t.Errorf("the lists differ:\n%v\n%v", lists[0], lists[1])
	}
}
