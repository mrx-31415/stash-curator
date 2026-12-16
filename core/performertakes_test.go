package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func performerTakeTestSource(t *testing.T, db dbx) (performerTakeSource, *performerTakeLibrary) {
	t.Helper()
	lib, err := loadPerformerTakeLibrary(db)
	if err != nil {
		t.Fatal(err)
	}
	src, err := performerTakeFacts(db, lib, "mia")
	if err != nil {
		t.Fatal(err)
	}
	return src, lib
}

func addMatchup(t *testing.T, db dbx, left, right, outcome string, at int64) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO performer_matchup (left_performer_id, right_performer_id, outcome, occurred_at_ms) VALUES (?, ?, ?, ?)`,
		left, right, outcome, at); err != nil {
		t.Fatal(err)
	}
}

// The facts carry her look, scenes, co-stars and one never-played scene to
// suggest; the bio facts leave out the user and her own-name studio.
func TestPerformerTakeFactsDescribeHerAndTheUser(t *testing.T) {
	db := performerTakeTestDB(t)
	if _, err := db.Exec(`UPDATE source_scene SET play_count = 4 WHERE scene_id = 'a'`); err != nil {
		t.Fatal(err)
	}
	for k, other := range []string{"ana", "zoe", "ana"} {
		addMatchup(t, db, "mia", other, "left", int64(k+1))
	}
	src, _ := performerTakeTestSource(t, db)
	for _, want := range []string{
		"Look: Red hair, green eyes, 170 cm, natural breasts",
		"Tattoos: Wrist, Star; Back, Script", // the first two only
		"You marked her a favourite in Stash",
		`"Room Nine" (Front Desk): She runs the front desk`,
		"with: Ana Vale | one you replay (3+ plays)",
		"you've played a few of them",
		"Women she shares the most scenes with: Ana Vale (2 scenes)",
		"(the only scene you may suggest)",
		"Your matchups with her: you have picked her every time so far",
	} {
		if !strings.Contains(src.facts, want) {
			t.Errorf("facts lack %q:\n%s", want, src.facts)
		}
	}
	if strings.Contains(src.facts, "Ankle") {
		t.Errorf("more than two tattoos:\n%s", src.facts)
	}
	if src.suggestID == "" || src.suggestID == "a" || strings.Count(src.facts, src.suggestTitle) != 1 {
		t.Errorf("suggestion %q (%q) must be a never-played scene not shown above", src.suggestID, src.suggestTitle)
	}
	for _, leak := range []string{"you", "favourite", "matchup", "Mia Rae,"} {
		if strings.Contains(strings.ToLower(src.bioFacts), strings.ToLower(leak)) {
			t.Errorf("bio facts mention %q:\n%s", leak, src.bioFacts)
		}
	}
	if !strings.Contains(src.bioFacts, "Studios she appears with most: Front Desk") {
		t.Errorf("bio studios:\n%s", src.bioFacts)
	}
}

// Only meaningful changes move the hash: plays and matchups count in
// buckets, and the same library always gives the same facts.
func TestPerformerTakeHashMovesOnlyOnRealChanges(t *testing.T) {
	db := performerTakeTestDB(t)
	set := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	set(`UPDATE source_scene SET play_count = 3 WHERE scene_id = 'a'`)
	for k := 0; k < 4; k++ {
		addMatchup(t, db, "mia", "ana", "left", int64(k+1))
	}
	first, _ := performerTakeTestSource(t, db)
	again, _ := performerTakeTestSource(t, db)
	if first.hash != again.hash || first.facts != again.facts {
		t.Fatal("the same library must give the same facts")
	}
	set(`UPDATE source_scene SET play_count = 5 WHERE scene_id = 'a'`) // still "replay"
	addMatchup(t, db, "mia", "zoe", "left", 9)                         // still unbeaten
	same, _ := performerTakeTestSource(t, db)
	if same.hash != first.hash {
		t.Fatalf("a play or win within the same bucket changed the hash:\n%s\n---\n%s", first.facts, same.facts)
	}
	addMatchup(t, db, "zoe", "mia", "left", 10) // her first loss
	lost, _ := performerTakeTestSource(t, db)
	if lost.hash == first.hash || lost.record == first.record {
		t.Fatal("a first loss must change the take")
	}
}

func TestPerformerTakeCleanChecksFactsNotStyle(t *testing.T) {
	db := performerTakeTestDB(t)
	if _, err := db.Exec(`UPDATE source_scene SET play_count = 4 WHERE scene_id = 'a'`); err != nil {
		t.Fatal(err)
	}
	addMatchup(t, db, "mia", "ana", "left", 1)
	addMatchup(t, db, "mia", "ana", "left", 2)
	addMatchup(t, db, "zoe", "mia", "left", 3)
	src, lib := performerTakeTestSource(t, db)
	if src.suggestTitle == "" {
		t.Fatal("fixture: no never-played scene")
	}
	suggest := `If you haven't seen "` + src.suggestTitle + `" yet, start there: it's her at her calmest.`
	good := `Mia Rae is at her best behind a front desk. In "Room Nine" she makes checking on a guest look like a hobby. ` +
		`She and Ana Vale clearly enjoy each other. You usually pick her in your matchups. ` + suggest
	take, sentence := performerTakeClean(good, src, lib)
	if take != good || sentence != suggest {
		t.Fatalf("clean take changed:\n%q\nsuggest %q", take, sentence)
	}
	for name, bad := range map[string]string{
		"youth wording": strings.Replace(good, "a front desk", "a front desk like a teen", 1),
		"refusal":       "I can't write about this performer.",
		"too little":    "Mia Rae is great.",
	} {
		if got, _ := performerTakeClean(bad, src, lib); got != "" {
			t.Errorf("%s: should reject, got %q", name, got)
		}
	}
	// Style is the prompt's job: none of this costs the take.
	for _, extra := range []string{
		"She fucks like she means it.",
		`She has that "I know what I'm doing" look.`,
		"You pick her in nearly every matchup.",
		`Give "Room Nine" another go.`,
		`In "Room Nine" the hurt is real, not played.`,
	} {
		text := strings.Replace(good, "She and Ana", extra+" She and Ana", 1)
		if got, _ := performerTakeClean(text, src, lib); got != text {
			t.Errorf("%q changed the take:\n%q", extra, got)
		}
	}
	// A wrong fact loses its sentence; the rest stays.
	for _, wrong := range []string{"She'd be great with Kai Moss.", `You never played "Room Nine".`} {
		text := strings.Replace(good, "She and Ana", wrong+" She and Ana", 1)
		if got, _ := performerTakeClean(text, src, lib); got != good {
			t.Errorf("%q not dropped:\n%q", wrong, got)
		}
	}
	// Everything from the turn to the suggested scene is hidden with it.
	long := strings.Replace(good, suggest, `The one you never played? "`+src.suggestTitle+`". Start there.`, 1)
	if got, closing := performerTakeClean(long, src, lib); got != long || performerTakeWithout(got, closing) != performerTakeWithout(good, sentence) {
		t.Errorf("suggestion = %q in %q", closing, got)
	}
	titled := `"Room Nine" is her best. You usually pick her. End on "` + src.suggestTitle + `"`
	if got, _ := performerTakeClean(titled, src, lib); got != titled {
		t.Errorf("a title's quotes were stripped: %q", got)
	}
	if got := performerTakeWithout(good, sentence); strings.Contains(got, "start there") || !strings.HasSuffix(got, "your matchups.") {
		t.Errorf("played suggestion not hidden: %q", got)
	}
}

func TestPerformerTakeMentionsShortenedTitles(t *testing.T) {
	if !performerTakeMentions(`That's why "Snack On This" is worth trying.`, "Snack On This - S14:E2") {
		t.Error("an episode suffix must not hide the title")
	}
	if performerTakeMentions(`"Room Nine" is worth trying.`, "Snack On This - S14:E2") {
		t.Error("another title matched")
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
	todo, _, err := performerTakeTodo(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(todo) != 1 || todo[0].id != "mia" {
		t.Fatalf("todo = %+v, want the favourite", todo)
	}
	if err := storePerformerTake(db, todo[0], "A take.", "", "A bio."); err != nil {
		t.Fatal(err)
	}
	if todo, _, _ = performerTakeTodo(db); len(todo) != 0 {
		t.Fatal("a fresh take was queued again")
	}
	if _, err := db.Exec(`UPDATE source_scene SET play_count = 1 WHERE scene_id = 'b'`); err != nil {
		t.Fatal(err)
	}
	if todo, _, _ = performerTakeTodo(db); len(todo) != 0 {
		t.Fatal("a change within two weeks rewrote the take")
	}
	if _, err := db.Exec(`UPDATE performer_take SET requested_at_ms = 1 WHERE performer_id = 'mia'`); err != nil {
		t.Fatal(err)
	}
	if todo, _, _ = performerTakeTodo(db); len(todo) != 1 || !todo[0].requested {
		t.Fatal("an asked-for take must skip the wait")
	}
	if _, err := db.Exec(`UPDATE performer_take SET requested_at_ms = NULL, written_at_ms = 1 WHERE performer_id = 'mia'`); err != nil {
		t.Fatal(err)
	}
	if todo, _, _ = performerTakeTodo(db); len(todo) != 1 {
		t.Fatal("a changed take older than two weeks must be rewritten")
	}
	if _, err := db.Exec(`UPDATE curator_config SET config_json = '{"scene_hooks": true}' WHERE singleton = 1`); err != nil {
		t.Fatal(err)
	}
	if todo, _, _ = performerTakeTodo(db); len(todo) != 0 {
		t.Fatal("performer takes are off by default")
	}
}

// The model gets Curator's voice, the career line and her facts; a take
// that fails the checks is retried, then stored as none.
func TestPerformerTakeRetriesThenGivesUp(t *testing.T) {
	db := performerTakeTestDB(t)
	src, lib := performerTakeTestSource(t, db)
	src.career = "2014 -"
	var asked []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{
			"content": "Mia Rae is a teen favourite."}}}})
	}))
	defer server.Close()
	writer := &llamaServer{base: server.URL}
	take, _, err := writer.performerTake(src, lib)
	if err != nil || take != "" || len(asked) != performerTakeTries {
		t.Fatalf("take %q err %v after %d asks", take, err, len(asked))
	}
	messages := asked[0]["messages"].([]any)
	user := messages[len(messages)-1].(map[string]any)["content"].(string)
	if !strings.HasPrefix(messages[0].(map[string]any)["content"].(string), "You are Curator") ||
		!strings.Contains(user, "- Career: 2014 -") || !strings.Contains(user, "Room Nine") {
		t.Fatalf("prompt = %v", messages)
	}
	if len(messages) != 2+2*len(performerTakeExamples) || len(asked[0]["logit_bias"].([]any)) == 0 {
		t.Fatalf("%d messages, bias %v", len(messages), asked[0]["logit_bias"])
	}
	if asked[0]["max_tokens"].(float64) != performerTakeTokens {
		t.Fatalf("max_tokens = %v", asked[0]["max_tokens"])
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
	if _, err := db.Exec(`INSERT INTO performer_take (performer_id, input_hash, take, facts, writer, written_at_ms)
VALUES ('mia', 'h', 'A take.', '', 'w', 1), ('ana', 'h', NULL, '', 'w', 1)`); err != nil {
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
	if q := performerTakeQueue(run, "mia", true); q.get("state").asString() != "batch" || pythonInt(q.get("ahead")) != 1 || pythonInt(q.get("seconds")) < 140 {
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
	src, _ := performerTakeTestSource(t, db)
	if err := storePerformerTake(db, src, "A take.", "", "A bio."); err != nil {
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
