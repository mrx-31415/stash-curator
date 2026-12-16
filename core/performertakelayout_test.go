package main

import (
	"strings"
	"testing"
)

func performerTakeTestParts(list jVal) string {
	var b strings.Builder
	for _, p := range list.arr {
		text := p.get("text").asString()
		if p.get("kind").kind == jNull {
			b.WriteString(text)
			continue
		}
		id := ""
		if p.get("id").kind != jNull {
			id = "=" + p.get("id").asString()
		}
		b.WriteString("[" + p.get("kind").asString() + id + ":" + text + "]")
	}
	return b.String()
}

// A stored take becomes a lead, paragraphs with links, the scenes it names
// and its suggestion apart, without losing a word.
func TestPerformerTakeLayout(t *testing.T) {
	db := performerTakeTestDB(t)
	if _, err := db.Exec(`UPDATE source_scene SET play_count = 2 WHERE scene_id = 'a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO source_file (file_id, scene_id, duration_seconds, source_hash) VALUES ('f', 'a', 1830.4, 'h')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO source_tag (tag_id, name, source_hash) VALUES ('t1', 'Hotel', 'h')`); err != nil {
		t.Fatal(err)
	}
	suggest := `You never played "Lost Key," and it's her best.`
	take := `Mia Rae runs a hotel like a dare. In "Room Nine" with Ana Vale, she knocks twice. "Who does that?" is the *right* question. ` + suggest
	out := jvObj()
	if err := performerTakeLayout(db, "mia", take, "f", suggest, "- Look: Red hair\n- Her scenes lean on: Hotel, Gone", &out); err != nil {
		t.Fatal(err)
	}
	layout := out.get("layout")
	if got := performerTakeTestParts(layout.get("lead")); got != "[self:Mia Rae] runs a hotel like a dare." {
		t.Errorf("lead %q", got)
	}
	if n := len(layout.get("paragraphs").arr); n != 1 {
		t.Fatalf("%d paragraphs", n)
	}
	if got, want := performerTakeTestParts(layout.get("paragraphs").arr[0]), `In [scene=a:Room Nine] with [performer=ana:Ana Vale], she knocks twice. "Who does that?" is the [em:right] question.`; got != want {
		t.Errorf("paragraph %q", got)
	}
	suggestion := layout.get("suggestion")
	if got, want := performerTakeTestParts(suggestion.get("parts")), `You never played [scene=f:Lost Key], and it's her best.`; got != want {
		t.Errorf("suggestion %q", got)
	}
	scenes := layout.get("scenes").arr
	if len(scenes) != 1 || scenes[0].get("scene_id").asString() != "a" || pythonInt(scenes[0].get("plays")) != 2 || pythonInt(scenes[0].get("seconds")) != 1830 {
		t.Errorf("scenes %v", scenes)
	}
	if themes := layout.get("themes").arr; len(themes) != 1 || themes[0].get("tag_id").asString() != "t1" {
		t.Errorf("themes %v", themes)
	}

	// Once the suggested scene is played, nothing is suggested.
	out = jvObj()
	if err := performerTakeLayout(db, "mia", "One. Two.", "", suggest, "", &out); err != nil {
		t.Fatal(err)
	}
	if out.get("layout").get("suggestion").kind != jNull {
		t.Error("suggests a played scene")
	}
}

func TestPerformerTakeLinksFindShortenedTitles(t *testing.T) {
	links := &performerTakeLinks{scenes: []performerTakeLink{
		{id: "1", name: "Snack On This - S14:E2"}, {id: "2", name: "Visiting My Friend's Hot Neighbour"},
		{id: "3", name: "Overtime"}, {id: "4", name: "Overtime"}, {id: "5", name: "What's The Problem?"},
	}}
	for quoted, want := range map[string]string{
		"Snack On This": "1", "My Friend’s Hot Neighbour": "2", "overtime,": "4", "What’s the problem?": "5", "Over": "", "Snack On Thi": "", "": "",
	} {
		got := ""
		if s := links.scene(quoted, "4"); s != nil {
			got = s.id
		}
		if got != want {
			t.Errorf("%q: scene %q, want %q", quoted, got, want)
		}
	}
}

func TestPerformerTakeParagraphs(t *testing.T) {
	long := strings.Repeat("She keeps the desk running and the guests guessing ", 3) + "all night."
	lead, rest := performerTakeParagraphs("Short start. " + long + " And why? " + long + " " + long)
	if lead != "Short start." || len(rest) != 2 || !strings.HasSuffix(rest[0], "And why? "+long) {
		t.Errorf("lead %q rest %q", lead, rest)
	}
	// A title with its own question mark or full stop isn't cut in two.
	lead, rest = performerTakeParagraphs(`In "Who Is It? Part Two" she hides. She's found.`)
	if lead != `In "Who Is It? Part Two" she hides.` || len(rest) != 1 {
		t.Errorf("lead %q rest %q", lead, rest)
	}
}
