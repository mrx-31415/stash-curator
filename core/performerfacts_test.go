package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const performerFactBio = `Mia Rae is a stunning redhead.Before this bombshell joined the business, she spent two years as a lighthouse keeper in Maine. ` +
	`Her real name is Jane Doe. She is married to a plumber. She started at age 17. She says the hardest shoot she ever did was a western. ` +
	`The horse ate her hat and she finished the scene bareheaded.
Favorite film?
Anything with a submarine in it.`

func performerFactTestNumbers(t *testing.T) ([]string, func(part string) int) {
	t.Helper()
	sentences := performerFactSentences(performerFactBio)
	return sentences, func(part string) int {
		t.Helper()
		for k, sentence := range sentences {
			if strings.Contains(sentence, part) {
				return k + 1
			}
		}
		t.Fatalf("no sentence with %q in %q", part, sentences)
		return 0
	}
}

// Private sentences never reach the model; questions keep their answers and
// sentences glued together are split.
func TestPerformerFactSentencesLeaveOutPrivateLife(t *testing.T) {
	sentences, _ := performerFactTestNumbers(t)
	all := strings.Join(sentences, "|")
	for _, private := range []string{"Jane Doe", "married", "17"} {
		if strings.Contains(all, private) {
			t.Errorf("%q reaches the model: %q", private, sentences)
		}
	}
	if len(sentences) != 5 || sentences[4] != "Favorite film? Anything with a submarine in it." || sentences[0] != "Mia Rae is a stunning redhead." {
		t.Errorf("sentences %q", sentences)
	}
	for _, text := range []string{"Born Jane Doe in a small town by the sea.", "She grew up with two brothers and a dog.", "As a teenager she sang in a choir."} {
		if got := performerFactSentences(text); len(got) != 0 {
			t.Errorf("%q kept", got)
		}
	}
}

// A fact is kept with the sentences it rests on; anything the text doesn't
// say, and anything dull, is dropped.
func TestPerformerFactPickChecksTheSource(t *testing.T) {
	sentences, number := performerFactTestNumbers(t)
	keeper, horse, film := number("lighthouse"), number("western"), number("submarine")
	offer := func(items ...any) string {
		var facts []map[string]any
		for k := 0; k < len(items); k += 2 {
			facts = append(facts, map[string]any{"n": items[k], "fact": items[k+1]})
		}
		raw, _ := json.Marshal(map[string]any{"facts": facts})
		return string(raw)
	}
	facts := performerFactPick(offer(
		film, `Her favorite film is "anything with a submarine in it."`,
		keeper, "She spent two years as a former lighthouse keeper in Maine.",
		horse, "She says the hardest shoot she ever did was a western: the horse ate her hat and she finished the scene bareheaded.",
	), "Mia Rae", sentences)
	if len(facts) != 3 || !strings.Contains(facts[2].text, "submarine") {
		t.Fatalf("facts %+v, want all three with the favourite last", facts)
	}
	for _, fact := range facts {
		if !strings.Contains(strings.ReplaceAll(performerFactBio, "\n", " "), strings.SplitN(fact.quote, ". ", 2)[0]) {
			t.Errorf("quote isn't from the biography: %q", fact.quote)
		}
	}
	if got := performerFactPick(offer(keeper, "She worked as a lighthouse keeper before entering the industry."), "Mia Rae", sentences); len(got) != 1 {
		t.Error("a plain retelling was dropped")
	}
	if !strings.Contains(facts[1].quote, "western") || !strings.Contains(facts[1].quote, "horse ate her hat") {
		t.Errorf("the story's quote lacks a half: %q", facts[1].quote)
	}
	for _, bad := range []string{
		"She won a lottery and bought a castle in Spain.",
		"She spent 12 years as a lighthouse keeper in Maine.",
		"She is a stunning lighthouse keeper.",
		"She was married to a lighthouse keeper.",
	} {
		if got := performerFactPick(offer(keeper, bad), "Mia Rae", sentences); len(got) != 0 {
			t.Errorf("%q kept", bad)
		}
	}
	if got := performerFactPick(offer(0, "She spent two years as a lighthouse keeper."), "Mia Rae", sentences); len(got) != 0 {
		t.Error("a fact without a sentence was kept")
	}
	if performerFactPick("not json", "Mia Rae", sentences) != nil {
		t.Error("a broken answer gave facts")
	}
}

func performerFactTestDB(t *testing.T) dbx {
	t.Helper()
	db := performerTakeTestDB(t)
	if _, err := db.Exec(`UPDATE curator_config SET config_json = '{"scene_hooks": true, "performer_takes": true, "performer_facts": true}' WHERE singleton = 1`); err != nil {
		t.Fatal(err)
	}
	return db
}

// Biography to card: picked, stored with its source, hidden for good.
func TestPerformerFactsAreStoredWithTheirSource(t *testing.T) {
	db := performerFactTestDB(t)
	_, number := performerFactTestNumbers(t)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		content := "Mia Rae has been active since 2014. She is a red-haired performer."
		if body["response_format"] != nil {
			content = fmt.Sprintf(`{"facts": [{"n": %d, "fact": "She spent two years as a lighthouse keeper in Maine."}]}`, number("lighthouse"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}}}})
	}))
	defer model.Close()
	tpdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/performers/p-1" || r.Header.Get("Authorization") != "Bearer key" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": "p-1", "bio": performerFactBio}})
	}))
	defer tpdb.Close()
	todo, err := performerTakeTodo(db)
	if err != nil || len(todo) != 1 {
		t.Fatalf("todo %v err %v", todo, err)
	}
	todo[0].tpdbID = "p-1"
	readPerformerBiographies(newTPDBClient(tpdb.URL, "key"), todo)
	if todo[0].tpdbBio != performerFactBio || todo[0].tpdbFailed {
		t.Fatalf("biography %q failed=%v", todo[0].tpdbBio, todo[0].tpdbFailed)
	}
	write := func() {
		t.Helper()
		if _, _, err := writePerformerTakes(db, &llamaServer{base: model.URL}, todo, func(int, int) {}); err != nil {
			t.Fatal(err)
		}
	}
	write()
	get := func() jVal {
		t.Helper()
		out, err := getPerformerTake(db, "mia", jvObj())
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := get()
	facts := out.get("facts").arr
	if len(facts) != 1 || facts[0].get("source_url").asString() != "https://theporndb.net/performers/p-1" ||
		!strings.Contains(facts[0].get("quote").asString(), "lighthouse keeper") || out.get("state").asString() != "written" || out.get("bio").kind != jStr {
		t.Fatalf("card: %v", out)
	}
	if out.get("layout").get("suggestion").get("premise").asString() == "" {
		t.Errorf("nothing to try next: %v", out.get("layout"))
	}
	if again, _ := performerTakeTodo(db); len(again) != 0 {
		t.Error("fresh notes were queued again")
	}

	args := jvObj(jvKey("fact_id", facts[0].get("fact_id")))
	if _, err := hidePerformerFact(db, args); err != nil {
		t.Fatal(err)
	}
	write() // the same text gives the same fact: it stays hidden
	if out := get(); out.get("facts").kind != jNull {
		t.Errorf("a hidden fact came back: %v", out.get("facts"))
	}
	args.set("undo", jvBool(true))
	if _, err := hidePerformerFact(db, args); err != nil {
		t.Fatal(err)
	}
	if out := get(); len(out.get("facts").arr) != 1 {
		t.Error("undo didn't bring the fact back")
	}
	if _, err := hidePerformerFact(db, jvObj(jvKey("fact_id", jvInt(999)))); err == nil {
		t.Error("hid an unknown fact")
	}
}

// When ThePornDB can't be read, her facts stay and she is looked at again.
func TestPerformerFactsSurviveAFailedLookup(t *testing.T) {
	db := performerFactTestDB(t)
	src := performerTakeTestSource(t, db)
	src.tpdbID = "p-1"
	if err := storePerformerTake(db, src, "A bio.", []performerFact{{"She kept a lighthouse.", "She kept a lighthouse."}}, true); err != nil {
		t.Fatal(err)
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusBadGateway) }))
	defer down.Close()
	todo := []performerTakeSource{src}
	readPerformerBiographies(newTPDBClient(down.URL, "key"), todo)
	if !todo[0].tpdbFailed {
		t.Fatal("the failure wasn't noticed")
	}
	if err := storePerformerTake(db, todo[0], "A bio.", nil, true); err != nil {
		t.Fatal(err)
	}
	if facts, err := performerFactList(db, "mia"); err != nil || len(facts.arr) != 1 {
		t.Errorf("facts %v err %v, want the earlier one", facts, err)
	}
	if again, _ := performerTakeTodo(db); len(again) != 1 {
		t.Error("she isn't looked at again")
	}
}

// Facts are off unless asked for; turning them on brings the notes up again.
func TestPerformerFactsAreOptIn(t *testing.T) {
	db := performerTakeTestDB(t)
	if on, err := performerFactSettings(db); err != nil || on {
		t.Fatalf("facts on=%v err=%v without the setting", on, err)
	}
	if err := storePerformerTake(db, performerTakeTestSource(t, db), "A bio.", nil, false); err != nil {
		t.Fatal(err)
	}
	if todo, _ := performerTakeTodo(db); len(todo) != 0 {
		t.Fatal("fresh notes were queued again")
	}
	if _, err := db.Exec(`UPDATE curator_config SET config_json = '{"scene_hooks": true, "performer_takes": true, "performer_facts": true}' WHERE singleton = 1`); err != nil {
		t.Fatal(err)
	}
	if todo, _ := performerTakeTodo(db); len(todo) != 1 {
		t.Fatal("turning facts on must bring her notes up again")
	}
}

// The card shows what the user plays most, themes as links, and nothing to
// try once the suggested scene is played.
func TestPerformerTakeLayoutFollowsPlays(t *testing.T) {
	db := performerTakeTestDB(t)
	for _, query := range []string{
		`UPDATE source_scene SET play_count = 2 WHERE scene_id = 'a'`,
		`UPDATE source_scene SET play_count = 5 WHERE scene_id = 'b'`,
		`INSERT INTO source_scene (scene_id, source_hash, title, play_count) VALUES ('y', 'h', 'An 18 Year Old', 9)`,
		`INSERT INTO scene_performer (scene_id, performer_id) VALUES ('y', 'mia')`,
		`INSERT INTO source_file (file_id, scene_id, duration_seconds, source_hash) VALUES ('f', 'a', 1830.4, 'h')`,
		`INSERT INTO source_tag (tag_id, name, source_hash) VALUES ('t1', 'Hotel', 'h')`,
	} {
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	layout, err := performerTakeLayout(db, "mia", "f", "Hotel, Gone")
	if err != nil {
		t.Fatal(err)
	}
	scenes := layout.get("scenes").arr
	if len(scenes) != 2 || scenes[0].get("scene_id").asString() != "b" || pythonInt(scenes[1].get("seconds")) != 1830 {
		t.Errorf("scenes %v", scenes)
	}
	if layout.get("suggestion").get("scene_id").asString() != "f" || layout.get("suggestion").get("premise").asString() == "" {
		t.Errorf("suggestion %v", layout.get("suggestion"))
	}
	if themes := layout.get("themes").arr; len(themes) != 1 || themes[0].get("tag_id").asString() != "t1" {
		t.Errorf("themes %v", themes)
	}
	if layout, err = performerTakeLayout(db, "mia", "a", ""); err != nil || layout.get("suggestion").kind != jNull {
		t.Errorf("suggests a played scene: %v err %v", layout, err)
	}
}
