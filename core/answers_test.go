package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Answers given in Stash, there under other numbers: everything is 100 higher.
func answersFrom(t *testing.T) []byte {
	t.Helper()
	db, err := openDatabase(filepath.Join(t.TempDir(), "curator.sqlite3"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO source_tag(tag_id, name, source_hash) VALUES('101', 'Bicycle', ''), ('102', 'Boat', ''), ('199', 'Gone', '')`,
		`INSERT INTO source_scene(scene_id, title, source_hash) VALUES('103', 'Secret title', '')`,
		`INSERT INTO direct_tag_preference_history(preference_id, tag_id, value, blocked, occurred_at_ms) VALUES('p1', '101', -1, 0, 5), ('p2', '102', 0.75, 0, 5), ('p3', '199', 1, 0, 5)`,
		`INSERT INTO direct_tag_preference(preference_id, tag_id, value, blocked, occurred_at_ms) SELECT preference_id, tag_id, value, blocked, occurred_at_ms FROM direct_tag_preference_history`,
		`INSERT INTO feedback(feedback_id, scene_id, feedback_type, value, occurred_at_ms) VALUES('f3', '104', 'reversal', NULL, 9), ('f1', '103', 'thumb_up', NULL, 7), ('f4', '103', 'curation_rating', '8', 9), ('f5', '103', 'metadata_wrong', NULL, 9)`,
		`INSERT INTO feedback(feedback_id, scene_id, feedback_type, value, occurred_at_ms, reversed_by_id) VALUES('f2', '104', 'thumb_down', NULL, 8, 'f3')`,
		`INSERT INTO performer_matchup VALUES(1, '101', '102', 'left', 5), (2, '101', '177', 'tie', 6)`,
		`INSERT INTO tag_matchup VALUES(1, '102', '101', 'right', 5)`, `INSERT INTO studio_matchup VALUES(1, '101', '102', 'left', 5)`,
		`INSERT INTO scene_reason_answer(answer_id, scene_id, polarity, occurred_at_ms) VALUES('r1', '103', 1, 5)`,
		`INSERT INTO scene_reason VALUES('r1', 'performer', '101'), ('r1', 'missing_tag', '102')`,
		`INSERT INTO viewing_rule VALUES(1, NULL, 5, 6, 'exclude', 'paused', 7), (2, '103', 5, NULL, 'exclude', 'chosen', 7), (3, '188', 5, NULL, 'exclude', 'chosen', 7)`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	kept, err := answersSave(db, 42)
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	if counts := answersCount(kept); counts["tags"] != 3 || counts["scenes"] != 3 || counts["matchups"] != 4 {
		t.Fatalf("counted %v", counts)
	}
	return text
}

const answersNumbers = `INSERT INTO stash_ids SELECT 'tag', CAST(100+id AS TEXT), id FROM tags UNION ALL SELECT 'scene', CAST(100+id AS TEXT), id FROM scenes
UNION ALL SELECT 'performer', CAST(100+id AS TEXT), id FROM performers UNION ALL SELECT 'studio', CAST(100+id AS TEXT), id FROM studios`

func TestAnswersMoveToAlcova(t *testing.T) {
	text := answersFrom(t)
	for _, private := range []string{"Bicycle", "Secret", "f2", "f3", "f5"} {
		if strings.Contains(string(text), private) {
			t.Errorf("%s doesn't belong in the file: %s", private, text)
		}
	}
	library := alcovaLibrary(t, 60, `CREATE TABLE stash_ids(kind TEXT, stash_id TEXT, item INTEGER)`, answersNumbers)
	store := t.TempDir()
	build := func() map[string]any {
		out := t.TempDir()
		if err := alcovaBuild(alcovaInput{Library: library, Store: store, Out: out, At: 1700000000}, func(float64) {}); err != nil {
			t.Fatal(err)
		}
		written, err := os.ReadFile(filepath.Join(out, "lists.json"))
		if err != nil {
			t.Fatal(err)
		}
		var result map[string]any
		if err := json.Unmarshal(written, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if result := build(); result["brought"] != nil {
		t.Fatalf("nothing was brought, but it says %v", result["brought"])
	}
	if err := os.WriteFile(filepath.Join(store, answersFile), text, 0o600); err != nil {
		t.Fatal(err)
	}
	// Twice, as every build reads them again. The tag that is a favourite in Alcova keeps what was said there.
	for range 2 {
		brought, _ := build()["brought"].(map[string]any)
		if brought["used"] != 7.0 || brought["missing"] != 2.0 {
			t.Fatalf("brought %v", brought)
		}
	}
	db, err := openDatabase(filepath.Join(store, "curator.sqlite3"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for query, want := range map[string]int{
		`SELECT count(*) FROM direct_tag_preference WHERE tag_id='1' AND value=0.75 AND preference_id='alcova-1'`:                              1,
		`SELECT count(*) FROM direct_tag_preference WHERE tag_id='2' AND value=0.75 AND preference_id='p2'`:                                    1,
		`SELECT count(*) FROM direct_tag_preference p JOIN direct_tag_preference_history h USING(preference_id)`:                               3,
		`SELECT count(*) FROM feedback WHERE scene_id='3'`:                                                                                     2,
		`SELECT count(*) FROM performer_matchup WHERE left_performer_id='1' AND right_performer_id='2' AND outcome='left'`:                     1,
		`SELECT count(*) FROM performer_matchup`:                                                                                               1,
		`SELECT count(*) FROM scene_reason WHERE subject_type='performer' AND subject_id='1' OR subject_type='missing_tag' AND subject_id='2'`: 2,
		`SELECT count(*) FROM viewing_rule`:                                                                                                    2,
	} {
		if got := alcovaCount(t, db, query); got != want {
			t.Errorf("%s: %d, not %d", query, got, want)
		}
	}
	// Taken back: the next build knows none of them.
	if err := os.Remove(filepath.Join(store, answersFile)); err != nil {
		t.Fatal(err)
	}
	build()
	if n := alcovaCount(t, db, `SELECT (SELECT count(*) FROM feedback)+(SELECT count(*) FROM performer_matchup)+(SELECT count(*) FROM viewing_rule)+(SELECT count(*) FROM scene_reason)+(SELECT count(*) FROM direct_tag_preference WHERE preference_id NOT LIKE 'alcova-%')`); n != 0 {
		t.Errorf("%d answers stayed", n)
	}
}

func TestAnswersThatCannotBeRead(t *testing.T) {
	store := t.TempDir()
	try := func(text string, more ...string) string {
		if err := os.WriteFile(filepath.Join(store, answersFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		err := alcovaBuild(alcovaInput{Library: alcovaLibrary(t, 5, more...), Store: store, Out: t.TempDir(), At: 1700000000}, func(float64) {})
		if err == nil {
			t.Fatalf("%s was taken", text)
		}
		return err.Error()
	}
	for text, says := range map[string]string{`{}`: "isn't one that Curator saved", `no`: "isn't one that Curator saved", `{"curator_answers":2}`: "format 2", `{"curator_answers":1}`: "update it"} {
		if got := try(text); !strings.Contains(got, says) {
			t.Errorf("%s: %s", text, got)
		}
	}
	if got := try(`{"curator_answers":1,"answers":{"feedback":[["a"]]}}`, `CREATE TABLE stash_ids(kind TEXT, stash_id TEXT, item INTEGER)`); !strings.Contains(got, "damaged") {
		t.Error(got)
	}
}
