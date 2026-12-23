package main

import "testing"

// Fill the ladder works through the whole library: everyone with enough
// scenes, the least answered first, then the longest since their last one.
func TestMatchupRosterCoversTheLibraryLeastAnsweredFirst(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1_700_000_000_000); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO source_performer (performer_id, name, favorite, source_hash) VALUES
  ('a', 'A', 1, 'h'), ('b', 'B', 0, 'h'), ('c', 'C', 0, 'h'), ('d', 'D', 0, 'h'), ('e', 'E', 0, 'h')`)
	// a: 3 scenes, b: 2, c: 2, d: 2, e: 1 (and one scene without a file).
	scenes := map[string][]string{"1": {"a", "b"}, "2": {"a", "c"}, "3": {"a", "d", "e"}, "4": {"b", "c", "d"}, "5": {"e"}}
	for scene, performers := range scenes {
		exec(`INSERT INTO source_scene (scene_id, source_hash) VALUES (?, 'h')`, scene)
		if scene != "5" {
			exec(`INSERT INTO source_file (file_id, scene_id, available, source_hash) VALUES (?, ?, 1, 'h')`, "f"+scene, scene)
		}
		for _, p := range performers {
			exec(`INSERT INTO scene_performer (scene_id, performer_id) VALUES (?, ?)`, scene, p)
		}
	}
	// a met b twice, a met c once (newest), so b and c have answers, d none.
	exec(`INSERT INTO performer_matchup (left_performer_id, right_performer_id, outcome, occurred_at_ms) VALUES
  ('a', 'b', 'left', 100), ('b', 'a', 'tie', 200), ('a', 'c', 'right', 300)`)

	roster, err := performerRoster(db, 2)
	if err != nil {
		t.Fatal(err)
	}
	sortMatchupRoster(roster)
	var order []string
	for _, e := range roster {
		order = append(order, e.id)
	}
	// e has 1 available scene: left out at 2+. d: never answered. c: 1
	// answer. b: 2 answers, last at 200. a: 3 answers.
	if got, want := order, []string{"d", "c", "b", "a"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if a := roster[3]; a.answers != 3 || a.results != "WTL" || a.lastMs != 300 || !a.favorite || a.library != 3 {
		t.Fatalf("a = %+v", a)
	}
	all, err := performerRoster(db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 5 {
		t.Fatalf("min 1 scene: %d performers, want 5", len(all))
	}
}
