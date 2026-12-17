package main

import (
	"strings"
	"testing"
)

const performerTakeLong = "She runs the front desk of a small hotel and keeps finding reasons to check on the guest in room nine, long after the bags are up."

// A small library: Mia Rae (a favourite) in six described scenes, two with
// Ana Vale, one with a man; Zoe Quinn elsewhere in the library.
func performerTakeTestDB(t *testing.T) dbx {
	t.Helper()
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`UPDATE curator_config SET config_json = '{"scene_hooks": true, "performer_takes": true}' WHERE singleton = 1`)
	exec(`INSERT INTO source_studio (studio_id, name, source_hash) VALUES ('st', 'Front Desk', 'h'), ('own', 'Mia Rae', 'h')`)
	exec(`INSERT INTO source_performer (performer_id, source_hash, name, gender, favorite, hair_color, eye_color, height_cm,
  measurements, augmentation, tattoos) VALUES
  ('mia', 'h', 'Mia Rae', 'FEMALE', 1, 'Red', 'Green', 170, '34C-25-36', 'Natural', 'Wrist, Star; Back, Script; Ankle, Moon'),
  ('ana', 'h', 'Ana Vale', 'FEMALE', 0, 'Blonde', NULL, NULL, NULL, NULL, NULL),
  ('zoe', 'h', 'Zoe Quinn', 'FEMALE', 0, NULL, NULL, NULL, NULL, NULL, NULL),
  ('tom', 'h', 'Tom Holt', 'MALE', 0, NULL, NULL, NULL, NULL, NULL, NULL),
  ('kai', 'h', 'Kai Moss', 'FEMALE', 0, NULL, NULL, NULL, NULL, NULL, NULL)`)
	for k, title := range []string{"Room Nine", "Late Checkout", "Night Shift", "Wake Up Call", "Room Service", "Lost Key"} {
		id := string(rune('a' + k))
		studio := "st"
		if k == 5 {
			studio = "own"
		}
		exec(`INSERT INTO source_scene (scene_id, source_hash, title, details, scene_date, studio_id, play_count) VALUES (?, 'h', ?, ?, ?, ?, 0)`,
			id, title, performerTakeLong, "2019-05-01", studio)
		exec(`INSERT INTO scene_performer (scene_id, performer_id) VALUES (?, 'mia')`, id)
	}
	exec(`INSERT INTO scene_performer (scene_id, performer_id) VALUES ('a', 'ana'), ('b', 'ana'), ('c', 'tom')`)
	exec(`INSERT INTO source_scene (scene_id, source_hash, title, details) VALUES ('z', 'h', 'Elsewhere', 'short')`)
	exec(`INSERT INTO scene_performer (scene_id, performer_id) VALUES ('z', 'zoe')`)
	return db
}

func performerTakeTestSource(t *testing.T, db dbx) performerTakeSource {
	t.Helper()
	lib, err := loadPerformerTakeLibrary(db)
	if err != nil {
		t.Fatal(err)
	}
	src, err := performerTakeFacts(db, lib, "mia")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func addMatchup(t *testing.T, db dbx, left, right, outcome string, at int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO performer_matchup (left_performer_id, right_performer_id, outcome, occurred_at_ms) VALUES (?, ?, ?, ?)`,
		left, right, outcome, at); err != nil {
		t.Fatal(err)
	}
}

// The bio is written from her look, co-stars and studios, never from what the
// user did, so plays and matchups don't cause a rewrite.
func TestPerformerTakeFactsDescribeHerNotTheUser(t *testing.T) {
	db := performerTakeTestDB(t)
	before := performerTakeTestSource(t, db)
	if _, err := db.Exec(`UPDATE source_scene SET play_count = 4 WHERE scene_id = 'a'`); err != nil {
		t.Fatal(err)
	}
	addMatchup(t, db, "zoe", "mia", "left", 1)
	src := performerTakeTestSource(t, db)
	for _, want := range []string{
		"Look: Red hair, green eyes, 170 cm, natural breasts",
		"Tattoos: Wrist, Star; Back, Script", // the first two only
		"Women she appears with most: Ana Vale",
		"Studios she appears with most: Front Desk", // not her own-name studio
	} {
		if !strings.Contains(src.bioFacts, want) {
			t.Errorf("bio facts lack %q:\n%s", want, src.bioFacts)
		}
	}
	for _, leak := range []string{"Ankle", "you", "favourite", "matchup", "Mia Rae"} {
		if strings.Contains(strings.ToLower(src.bioFacts), strings.ToLower(leak)) {
			t.Errorf("bio facts mention %q:\n%s", leak, src.bioFacts)
		}
	}
	if src.hash != before.hash {
		t.Error("a play and a matchup changed the hash")
	}
	if src.suggestID == "" || src.suggestID == "a" {
		t.Errorf("suggestion %q must be never played", src.suggestID)
	}
	if _, err := db.Exec(`UPDATE source_performer SET hair_color = 'Black' WHERE performer_id = 'mia'`); err != nil {
		t.Fatal(err)
	}
	if performerTakeTestSource(t, db).hash == src.hash {
		t.Error("a new look must change the hash")
	}
}

// A scene worded as if anyone in it were young is never suggested.
func TestPerformerTakeNeverSuggestsYouthWording(t *testing.T) {
	db := performerTakeTestDB(t)
	for _, wording := range []string{"a teenage boy", "two teenagers", "a teen"} {
		if _, err := db.Exec(`UPDATE source_scene SET details = ? || ' waits at the desk. ' || ?`, wording, performerTakeLong); err != nil {
			t.Fatal(err)
		}
		if src := performerTakeTestSource(t, db); src.suggestID != "" {
			t.Errorf("%q: suggested %q", wording, src.suggestID)
		}
	}
}

func TestPerformerBioStaysAboutHer(t *testing.T) {
	good := "Mia Rae has been active since 2014. She is a red-haired performer, 170 cm tall. Her scenes are mostly hotel stories for Front Desk."
	if performerBioClean(good) != good {
		t.Fatal("clean bio rejected")
	}
	for _, bad := range []string{
		good + " You have played most of them.",
		good + " She wins most of your matchups.",
		"Mia Rae has been active since 2014.",
		good + " She fucks like she means it.",
	} {
		if performerBioClean(bad) != "" {
			t.Errorf("should reject %q", bad)
		}
	}
}

// Favourites get a take unasked; a written take waits two weeks before a
// change rewrites it; asking for one skips the wait.
func TestPerformerTakeTodoWaitsUnlessAsked(t *testing.T) {
	db := performerTakeTestDB(t)
	todo, err := performerTakeTodo(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(todo) != 1 || todo[0].id != "mia" {
		t.Fatalf("todo = %+v, want the favourite", todo)
	}
	if err := storePerformerTake(db, todo[0], "A bio.", nil, false); err != nil {
		t.Fatal(err)
	}
	if todo, _ = performerTakeTodo(db); len(todo) != 0 {
		t.Fatal("a fresh take was queued again")
	}
	if _, err := db.Exec(`UPDATE source_performer SET hair_color = 'Black' WHERE performer_id = 'mia'`); err != nil {
		t.Fatal(err)
	}
	if todo, _ = performerTakeTodo(db); len(todo) != 0 {
		t.Fatal("a change within two weeks rewrote the take")
	}
	if _, err := db.Exec(`UPDATE performer_take SET requested_at_ms = 1 WHERE performer_id = 'mia'`); err != nil {
		t.Fatal(err)
	}
	if todo, _ = performerTakeTodo(db); len(todo) != 1 || !todo[0].requested {
		t.Fatal("an asked-for take must skip the wait")
	}
	if _, err := db.Exec(`UPDATE performer_take SET requested_at_ms = NULL, written_at_ms = 1 WHERE performer_id = 'mia'`); err != nil {
		t.Fatal(err)
	}
	if todo, _ = performerTakeTodo(db); len(todo) != 1 {
		t.Fatal("a changed take older than two weeks must be rewritten")
	}
	if _, err := db.Exec(`UPDATE curator_config SET config_json = '{"scene_hooks": true}' WHERE singleton = 1`); err != nil {
		t.Fatal(err)
	}
	if todo, _ = performerTakeTodo(db); len(todo) != 0 {
		t.Fatal("performer takes are off by default")
	}
}

// The check runs at most every half hour unless a take was asked for.
func TestPerformerTakeCheckIsThrottled(t *testing.T) {
	db := performerTakeTestDB(t)
	if due, err := performerTakeCheckDue(db); err != nil || !due {
		t.Fatalf("first check due=%v err=%v", due, err)
	}
	markPerformerTakeChecked(db)
	if due, _ := performerTakeCheckDue(db); due {
		t.Fatal("checked a moment ago, yet due again")
	}
	if _, err := db.Exec(`INSERT INTO performer_take (performer_id, input_hash, facts, writer, written_at_ms, requested_at_ms)
VALUES ('ana', '', '', '', 0, ?)`, nowMs()+1000); err != nil {
		t.Fatal(err)
	}
	if due, _ := performerTakeCheckDue(db); !due {
		t.Fatal("an asked-for take must not wait for the half hour")
	}
	// Once checked (say memory was short), the request waits like the rest.
	if _, err := db.Exec(`UPDATE performer_take_check SET checked_at_ms = ?`, nowMs()+2000); err != nil {
		t.Fatal(err)
	}
	if due, _ := performerTakeCheckDue(db); due {
		t.Fatal("a request that was already checked skipped the throttle")
	}
}

func TestPerformerTakeChipsAndAvailability(t *testing.T) {
	db := performerTakeTestDB(t)
	if _, err := db.Exec(`UPDATE source_scene SET play_count = 2 WHERE scene_id IN ('a', 'b')`); err != nil {
		t.Fatal(err)
	}
	addMatchup(t, db, "mia", "ana", "left", 1)
	addMatchup(t, db, "ana", "mia", "left", 2)
	addMatchup(t, db, "zoe", "mia", "right", 3)
	out := jvObj()
	if err := performerTakeChips(db, "mia", jvObj(), &out); err != nil {
		t.Fatal(err)
	}
	if pythonInt(out.get("matchups")) != 3 || pythonInt(out.get("matchups_won")) != 2 {
		t.Errorf("matchups: won %d of %d", pythonInt(out.get("matchups_won")), pythonInt(out.get("matchups")))
	}
	if pythonInt(out.get("scenes")) != 6 || pythonInt(out.get("plays")) != 4 {
		t.Errorf("chips: %d scenes, %d plays", pythonInt(out.get("scenes")), pythonInt(out.get("plays")))
	}
	// No model in this fixture, so no ladder: no place is claimed.
	if out.get("ladder_rank").kind == jNum {
		t.Error("a ladder place without a ladder")
	}
	if _, err := db.Exec(`INSERT INTO performer_take (performer_id, input_hash, bio, facts, writer, written_at_ms)
VALUES ('mia', 'h', 'A bio.', '', 'w', 1), ('ana', 'h', NULL, '', 'w', 1)`); err != nil {
		t.Fatal(err)
	}
	on, ids, err := performerTakeAvailability(db)
	if err != nil || !on || len(ids.arr) != 1 || ids.arr[0].asString() != "mia" {
		t.Fatalf("availability on=%v ids=%d err=%v", on, len(ids.arr), err)
	}
}

// Queue places and the overview follow the batch; a killed job's leftover
// stage counts as no batch.
func TestPerformerTakeProgress(t *testing.T) {
	db := performerTakeTestDB(t)
	progress := func() jVal {
		t.Helper()
		out, err := performerTakeProgress(db)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := progress(); pythonInt(out.get("total")) != 1 || pythonInt(out.get("written")) != 0 || out.get("batch").kind != jNull {
		t.Fatalf("before any run: %v", out)
	}
	ids := []string{"ana", "zoe", "mia"}
	notePerformerTakeRun(db, "takes", ids, 1, 0, 100)
	if run, err := loadPerformerTakeRun(db); err != nil || run.active {
		t.Fatalf("no job runs, yet active=%v err=%v", run.active, err)
	}
	if _, err := db.Exec(`INSERT INTO curator_job (job_id, job_type, state, started_at_ms) VALUES ('j', ?, 'running', 1)`, sceneHooksTask); err != nil {
		t.Fatal(err)
	}
	run, err := loadPerformerTakeRun(db)
	if err != nil || !run.active {
		t.Fatalf("active=%v err=%v", run.active, err)
	}
	if q := performerTakeQueue(run, "zoe", false); q.get("state").asString() != "writing" || pythonInt(q.get("seconds")) > 75 {
		t.Errorf("zoe is being written: %v", q)
	}
	if q := performerTakeQueue(run, "mia", true); q.get("state").asString() != "batch" || pythonInt(q.get("ahead")) != 1 || pythonInt(q.get("seconds")) < 100 {
		t.Errorf("mia is after one other: %v", q)
	}
	if q := performerTakeQueue(run, "ana", false); q.kind != jNull {
		t.Errorf("ana is done: %v", q)
	}
	if q := performerTakeQueue(run, "ana", true); q.get("state").asString() != "waiting" {
		t.Errorf("ana asked again: %v", q)
	}
	if out := progress(); out.get("batch").get("name").asString() != "Zoe Quinn" || pythonInt(out.get("batch").get("total")) != 3 {
		t.Errorf("batch: %v", out)
	}
	// The pace survives a stage that has none yet, and low memory is told.
	notePerformerTakeRun(db, "memory", nil, 0, 2_000_000_000, 0)
	if run, _ := loadPerformerTakeRun(db); run.active || run.seconds != 100 {
		t.Errorf("after a skip: %+v", run)
	}
	if out := progress(); pythonInt(out.get("low_memory").get("free_bytes")) != 2_000_000_000 {
		t.Errorf("low memory not told: %v", out)
	}
	if err := storePerformerTake(db, performerTakeTestSource(t, db), "A bio.", nil, false); err != nil {
		t.Fatal(err)
	}
	if out := progress(); pythonInt(out.get("written")) != 1 {
		t.Errorf("written: %v", out)
	}
	if _, err := db.Exec(`UPDATE performer_take SET writer = 'old'`); err != nil {
		t.Fatal(err)
	}
	if out := progress(); pythonInt(out.get("written")) != 0 || pythonInt(out.get("older")) != 1 {
		t.Errorf("older: %v", out)
	}
}
