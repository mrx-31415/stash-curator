package main

import (
	"database/sql"
	"fmt"
	"testing"
)

func TestSetSceneThumbReplacesAndClears(t *testing.T) {
	db := viewingDB(t)
	calls := 0
	set := func(thumb string, now int64) {
		t.Helper()
		calls++
		if err := withTxn(db, func(conn *sql.Conn) error {
			return setSceneThumb(conn, "s1", thumb, fmt.Sprintf("f%d", calls), now)
		}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(want string) {
		t.Helper()
		_, types, _, err := activeSceneThumbs(db, "s1")
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(types); got != want {
			t.Fatalf("thumbs = %s, want %s", got, want)
		}
	}
	pruning := func(want int) {
		t.Helper()
		if got := len(stringsFrom(t, db, `SELECT scene_id FROM pruning_candidate`)); got != want {
			t.Fatalf("pruning candidates = %d, want %d", got, want)
		}
	}
	set("", 100)
	expect("[]")
	// Two thumbs from lane cards, the later one stamped by a fast clock.
	mustExecT(t, db, `INSERT INTO feedback(feedback_id, scene_id, feedback_type, occurred_at_ms, payload_json)
VALUES ('a', 's1', 'thumb_up', 100, '{}'), ('b', 's1', 'thumb_up', 9000, '{}')`)
	set("thumb_up", 200)
	expect("[thumb_up thumb_up]")
	set("thumb_down", 200)
	expect("[thumb_down]")
	pruning(1)
	set("thumb_up", 300)
	expect("[thumb_up]")
	pruning(0)
	set("", 400)
	expect("[]")
	set("thumb_down", 9500)
	expect("[thumb_down]")
	pruning(1)
	if got := len(stringsFrom(t, db, `SELECT feedback_id FROM feedback WHERE feedback_id IN ('a', 'b')`)); got != 2 {
		t.Fatalf("earlier thumbs kept = %d, want 2", got)
	}
}
