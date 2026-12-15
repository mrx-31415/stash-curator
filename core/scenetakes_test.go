package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestSceneTakeCleanKeepsOpinionsAboutTheScene(t *testing.T) {
	src := sceneTakeSource{
		title:   "Late Review",
		details: "Mia keeps her assistant Tom after hours. Mr. Graves, the owner, walks in on them.",
		women:   []string{"Mia Rae"},
		others:  []string{"Tom Holt"},
	}
	good := "Mia Rae plays the boss with a straight face for just long enough; the slow slide to a closed door is the charm."
	if got := sceneTakeClean(good, src); got != good {
		t.Fatalf("clean take rejected: %q", got)
	}
	for _, bad := range []string{
		"I love how Mia Rae plays the boss.",                        // opens with I
		"Mia Rae is one of your favourites, and it shows.",          // about the user
		"Mia Rae and Tom have real chemistry after hours.",          // male co-star named
		"Mia Rae keeps her cool until Graves walks in.",             // character only the description capitalises
		"Mia Rae plays a teen intern who stays late.",               // age
		"Mia Rae gives a blowjob review nobody forgets.",            // explicit
		"A must-watch: Mia Rae at her best.",                        // hype
		"I cannot write about this scene.",                          // refusal
		strings.Repeat("Mia Rae is great here and ", 10) + "so on.", // too long
	} {
		if got := sceneTakeClean(bad, src); got != "" {
			t.Errorf("should reject %q, got %q", bad, got)
		}
	}
}

func TestSceneTakeFocusPicksHerAndATheme(t *testing.T) {
	components, err := parseJSON([]byte(`{
"performer_identity":{"performers":[
  {"performer_id":"m1","value":0.5},
  {"performer_id":"w1","value":0.2},
  {"performer_id":"w2","value":0.4}]},
"content":{"top":[
  {"value":0.2,"metadata":{"tag_id":"3","tag_name":"Blowjob"}},
  {"value":0.1,"metadata":{"tag_id":"7","tag_name":"Office"}},
  {"value":0.05,"metadata":{"tag_id":"8","tag_name":"Stockings"}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	women := map[string]string{"w1": "Ana Vale", "w2": "Mia Rae"}
	kinds := map[string]tagKindResult{"3": {kind: tagKindAct}, "7": {kind: tagKindTheme}, "8": {kind: tagKindClothing}}
	got := sceneTakeFocus(components, women, kinds)
	if strings.Join(got, ";") != "Mia Rae;office" {
		t.Fatalf("focus = %v, want the strongest woman (not the man) and the strongest theme (not an act)", got)
	}
}

// Takes are written for each lane's top picks only, and again when the
// description or the focus changes.
func TestSceneTakeTodoCoversTopPicksAndGoesStale(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	long := "She keeps her assistant after hours to go over his report, again, until the office is empty."
	for _, query := range []string{
		`INSERT INTO model_version(model_id, status, feature_version, config_json, created_at_ms) VALUES ('m', 'published', 'f', '{}', 0)`,
		`INSERT INTO source_scene(scene_id, source_hash, title, details) VALUES
  ('top', 'h', 'Late Review', '` + long + `'), ('deep', 'h', 'Deep', '` + long + `'), ('thin', 'h', 'Thin', 'short')`,
		`INSERT INTO source_performer(performer_id, source_hash, name, gender) VALUES ('w', 'h', 'Mia Rae', 'FEMALE')`,
		`INSERT INTO scene_performer(scene_id, performer_id) VALUES ('top', 'w')`,
		`INSERT INTO model_scene_score(model_id, scene_id, general_appeal, direct_appeal, direct_confidence, appeal,
  current_fit, confidence, metadata_confidence, recovery, components_json) VALUES
  ('m', 'top', 0, 0, 0, 0.5, 0.5, 1, 1, 1, '{"performer_identity":{"performers":[{"performer_id":"w","value":0.3}]}}')`,
		`INSERT INTO model_lane_order(model_id, lane, ordering, position, scene_id, source_lane, utility) VALUES
  ('m', 'for_you', 'varied', 0, 'top', 'best_bets', 1),
  ('m', 'for_you', 'varied', 1, 'thin', 'best_bets', 1),
  ('m', 'for_you', 'varied', 30, 'deep', 'best_bets', 1)`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	todo, err := sceneTakeTodo(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(todo) != 1 || todo[0].id != "top" || strings.Join(todo[0].women, ",") != "Mia Rae" || strings.Join(todo[0].focus, ",") != "Mia Rae" {
		t.Fatalf("todo = %+v, want only the top pick with her as the focus", todo)
	}
	if err := storeSceneTakes(db, todo, []string{"Mia Rae plays the boss with a straight face."}); err != nil {
		t.Fatal(err)
	}
	if todo, err := sceneTakeTodo(db); err != nil || len(todo) != 0 {
		t.Fatalf("written take should be current: %+v, %v", todo, err)
	}
	if takes, err := currentSceneTakes(db, []string{"top", "deep"}); err != nil || takes["top"] == "" || len(takes) != 1 {
		t.Fatalf("takes = %v, %v", takes, err)
	}
	if _, err := db.Exec(`UPDATE source_scene SET details = details || ' A new line.' WHERE scene_id = 'top'`); err != nil {
		t.Fatal(err)
	}
	if todo, err := sceneTakeTodo(db); err != nil || len(todo) != 1 {
		t.Fatalf("a changed description should be rewritten: %+v, %v", todo, err)
	}
}

// Asking for hooks of cards deep in a lane moves that lane's horizon, and
// the hook writer then covers the next screen past it.
func TestSceneHooksStayAheadOfScrolling(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO model_version(model_id, status, feature_version, config_json, created_at_ms) VALUES ('m', 'published', 'f', '{}', 0)`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	for position := 0; position < 100; position++ {
		id := "s" + strconv.Itoa(position)
		if _, err := db.Exec(`INSERT INTO source_scene(scene_id, source_hash, title, details) VALUES (?, 'h', ?, 'd')`, id, id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO model_lane_order(model_id, lane, ordering, position, scene_id, source_lane, utility)
VALUES ('m', 'best_bets', 'varied', ?, ?, 'best_bets', 1)`, position, id); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int {
		todo, err := sceneHookTodo(db)
		if err != nil {
			t.Fatal(err)
		}
		return len(todo)
	}
	if got := count(); got != sceneHookLanePositions {
		t.Fatalf("before scrolling: %d to write, want %d", got, sceneHookLanePositions)
	}
	if err := noteSceneHookHorizon(db, []string{"s10", "s15"}); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != sceneHookLanePositions {
		t.Fatalf("cards within the first screens don't move the horizon: %d", got)
	}
	if err := noteSceneHookHorizon(db, []string{"s50", "s55"}); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 55+sceneHookAhead {
		t.Fatalf("after scrolling to 55: %d to write, want %d", got, 55+sceneHookAhead)
	}
	if err := noteSceneHookHorizon(db, []string{"s12"}); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 55+sceneHookAhead {
		t.Fatalf("scrolling back up must not pull the horizon back: %d", got)
	}
}

// The writer's server sees the take prompt and the token budget for takes.
func TestSceneTakeAsksForALongerAnswer(t *testing.T) {
	var asked []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{
			"content": "Mia Rae plays the boss with a straight face for just long enough."}}}})
	}))
	defer server.Close()
	writer := &llamaServer{base: server.URL}
	take, err := writer.take(sceneTakeSource{id: "1", title: "Late Review", details: "Mia keeps her assistant after hours.", women: []string{"Mia Rae"}})
	if err != nil || take == "" {
		t.Fatalf("take = %q, %v", take, err)
	}
	if len(asked) != 1 || asked[0]["max_tokens"].(float64) != sceneTakeMaxTokens {
		t.Fatalf("asked %v", asked)
	}
	messages := asked[0]["messages"].([]any)
	last := messages[len(messages)-1].(map[string]any)["content"].(string)
	if !strings.Contains(last, "WOMEN: Mia Rae") || !strings.HasPrefix(messages[0].(map[string]any)["content"].(string), "You are Curator") {
		t.Fatalf("prompt = %v", messages)
	}
}
