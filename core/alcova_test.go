package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The program starts itself for a build and its kernels, and in a test that is
// the test program: without this each start would run every test again.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && (os.Args[1] == alcovaBuildMode || kernelCommands[os.Args[1]]) {
		main()
		return
	}
	os.Exit(m.Run())
}

const alcovaNow = int64(1_700_000_000)

// alcovaLibrary writes a made-up copy as Alcova's docs/v1/plugin-recommendations.md describes it.
func alcovaLibrary(t *testing.T, scenes int, more ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "library.sqlite")
	db, err := openDatabase(path, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	statements := []string{
		`CREATE TABLE about(format INTEGER NOT NULL, at INTEGER NOT NULL)`, `INSERT INTO about VALUES(1, 1700000000)`,
		`CREATE TABLE studios(id INTEGER PRIMARY KEY, name TEXT, parent_id INTEGER, rating INTEGER, favorite INTEGER)`,
		`CREATE TABLE tags(id INTEGER PRIMARY KEY, name TEXT, category TEXT, category_group TEXT, category_service TEXT, category_id TEXT, rating INTEGER, favorite INTEGER)`,
		`CREATE TABLE tag_parents(tag_id INTEGER, parent_id INTEGER)`, `CREATE TABLE tag_ids(tag_id INTEGER, service TEXT, id TEXT)`,
		`CREATE TABLE performers(id INTEGER PRIMARY KEY, name TEXT, gender TEXT, birthdate TEXT, country TEXT, ethnicity TEXT, eye_color TEXT, hair_color TEXT, height_cm INTEGER, weight_kg INTEGER, measurements TEXT, breast_type TEXT, tattoos TEXT, piercings TEXT, rating INTEGER, favorite INTEGER)`,
		`CREATE TABLE scenes(id INTEGER PRIMARY KEY, title TEXT, details TEXT, date TEXT, studio_id INTEGER, organized INTEGER, created_at INTEGER, playable INTEGER, duration REAL, width INTEGER, height INTEGER, bit_rate INTEGER, rating INTEGER, favorite INTEGER, watched REAL)`,
		`CREATE TABLE scene_performers(scene_id INTEGER, performer_id INTEGER)`, `CREATE TABLE scene_tags(scene_id INTEGER, tag_id INTEGER)`,
		`CREATE TABLE moments(id INTEGER PRIMARY KEY, scene_id INTEGER, seconds REAL, end_seconds REAL, tag_id INTEGER)`, `CREATE TABLE moment_tags(moment_id INTEGER, tag_id INTEGER)`,
		`CREATE TABLE history(scene_id INTEGER, what TEXT, at INTEGER)`,
		// Studio 1 is below studio 9, which comes after it.
		`INSERT INTO studios VALUES(1, 'North', 9, NULL, 1), (2, 'South', NULL, 20, 0), (9, 'All', NULL, NULL, 0)`,
		`INSERT INTO tags VALUES(1, 'Bicycle', 'Themes', 'SCENE', 'https://stashdb.org/graphql', 'cat-1', NULL, 1), (2, 'Boat', 'Hair Color', 'PEOPLE', 'https://stashdb.org/graphql', 'fdc60263-77f6-4a7f-bb79-1f5e85abe9ca', NULL, 0),
(3, 'Picnic', NULL, NULL, NULL, NULL, 15, 0), (4, 'Outdoors', NULL, NULL, NULL, NULL, NULL, 0)`,
		`INSERT INTO tag_parents VALUES(1, 4), (3, 4)`, `INSERT INTO tag_ids VALUES(1, 'https://stashdb.org/graphql', 'tag-1'), (2, 'https://stashdb.org/graphql', 'tag-2')`,
		fmt.Sprintf(`WITH n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10) INSERT INTO performers SELECT i, 'Person '||i, 'FEMALE', '1990-01-0'||(i%%9+1), 'SE', NULL, 'BLUE', 'BROWN', 160+i, 55, NULL, NULL, NULL, NULL, CASE i WHEN 2 THEN 90 END, i=1 FROM n`),
		fmt.Sprintf(`WITH n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<%d) INSERT INTO scenes SELECT i, 'Scene '||i, NULL, '2020-01-0'||(i%%9+1), 1+i%%2, 1, 1600000000+i*86400, i%%10<>0, 1800, 1920, 1080, 5000000, CASE WHEN i%%7=0 THEN 95 END, i=5, CASE WHEN i%%4=0 THEN 900 END FROM n`, scenes),
		`INSERT INTO scene_performers SELECT id, 1+id%10 FROM scenes UNION SELECT id, 1+id%3 FROM scenes`, `INSERT INTO scene_tags SELECT id, 1+id%3 FROM scenes`,
		`INSERT INTO moments VALUES(1, 1, 30, NULL, 1), (2, 1, 60, 70, NULL)`, `INSERT INTO moment_tags VALUES(1, 3), (2, 3)`,
		`INSERT INTO history SELECT id, 'play', 1690000000-id*86400 FROM scenes WHERE id%4=0 UNION ALL SELECT id, 'o', 1690000900-id*86400 FROM scenes WHERE id%8=0`,
	}
	for _, statement := range append(statements, more...) {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return path
}

func alcovaLists(t *testing.T, folder string) map[string][]alcovaPick {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(folder, "lists.json"))
	if err != nil {
		t.Fatal(err)
	}
	var edition struct{ Lanes []alcovaLane }
	if err := json.Unmarshal(text, &edition); err != nil {
		t.Fatal(err)
	}
	out := map[string][]alcovaPick{}
	for _, lane := range edition.Lanes {
		had := map[int64]bool{}
		for _, pick := range lane.Scenes {
			if had[pick.ID] || len(pick.Reasons) > 5 || pick.Reasons == nil {
				t.Fatalf("%s: %+v", lane.ID, pick)
			}
			had[pick.ID] = true
		}
		out[lane.ID] = lane.Scenes
	}
	return out
}

func alcovaCount(t *testing.T, db dbx, query string) (n int) {
	t.Helper()
	if err := db.QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func TestAlcovaBuildMakesListsAndFollowsTheLibrary(t *testing.T) {
	buildMaps = false
	defer func() { buildMaps = true }()
	store := t.TempDir()
	build := func(library string) map[string][]alcovaPick {
		t.Helper()
		out, last := t.TempDir(), 0.0
		if err := alcovaBuild(alcovaInput{Library: library, Store: store, Out: out, At: alcovaNow}, func(f float64) {
			if f < last || f > 1 {
				t.Errorf("progress went from %v to %v", last, f)
			}
			last = f
		}); err != nil {
			t.Fatal(err)
		}
		return alcovaLists(t, out)
	}
	lists := build(alcovaLibrary(t, 120))
	if len(lists) != len(alcovaLanes) || len(lists["for-you"]) == 0 || len(lists["revisit"]) == 0 || len(lists["new-arrivals"]) == 0 {
		t.Fatalf("%d lists, %d for you", len(lists), len(lists["for-you"]))
	}
	kinds := map[string]bool{}
	for lane, picks := range lists {
		for _, pick := range picks {
			if pick.ID < 1 || pick.ID > 120 || pick.ID%10 == 0 {
				t.Errorf("%s has scene %d, which can't be played or isn't there", lane, pick.ID)
			}
			if lane == "new-arrivals" && pick.ID%4 == 0 {
				t.Errorf("new arrivals has scene %d, which was watched", pick.ID)
			}
			for _, reason := range pick.Reasons {
				kinds[reason.Why] = true
			}
		}
	}
	if !kinds["performer"] {
		t.Errorf("no scene is there for a performer: %v", kinds)
	}
	db, err := openDatabase(filepath.Join(store, "curator.sqlite3"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{
		`SELECT count(*) FROM source_scene`: 120, `SELECT count(*) FROM source_file`: 108, `SELECT count(*) FROM source_play`: 30, `SELECT count(*) FROM source_o`: 15,
		`SELECT rating100 FROM source_scene WHERE scene_id='5'`: 100, `SELECT count(*) FROM scene_marker`: 1, `SELECT count(*) FROM marker_tag`: 1,
		`SELECT count(*) FROM source_studio WHERE studio_id='1' AND parent_studio_id='9'`: 1,
		`SELECT count(*) FROM direct_tag_preference WHERE tag_id='1' AND value=0.75`:      1,
		`SELECT count(*) FROM direct_tag_preference WHERE tag_id='3' AND value=-0.75`:     1,
		`SELECT count(*) FROM taxonomy_tag`:                                               2,
		`SELECT count(*) FROM taste_island`:                                               0,
		`SELECT count(*) FROM application_meta WHERE key='taxonomy_snapshot_id'`:          1,
	} {
		if got := alcovaCount(t, db, query); got != want {
			t.Errorf("%s: %d, not %d", query, got, want)
		}
	}
	db.Close()
	// Scenes, people and tags that are gone leave nothing behind, and a new taste shows.
	lists = build(alcovaLibrary(t, 90, `DELETE FROM scene_performers WHERE performer_id=10`, `DELETE FROM performers WHERE id=10`,
		`UPDATE tags SET category_id='cat-2', category='Other' WHERE id=1`, `UPDATE performers SET favorite=0, rating=5 WHERE id=1`, `DELETE FROM studios WHERE id=9`, `UPDATE studios SET parent_id=NULL`))
	for lane, picks := range lists {
		for _, pick := range picks {
			if pick.ID > 90 {
				t.Errorf("%s still has scene %d", lane, pick.ID)
			}
		}
	}
	if db, err = openDatabase(filepath.Join(store, "curator.sqlite3"), false, nil); err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for query, want := range map[string]int{
		`SELECT count(*) FROM source_scene`: 90, `SELECT count(*) FROM source_performer`: 9, `SELECT count(*) FROM source_studio`: 2, `SELECT count(*) FROM taxonomy_snapshot`: 1,
		`SELECT count(*) FROM play_session WHERE CAST(scene_id AS INTEGER)>90`: 0,
	} {
		if got := alcovaCount(t, db, query); got != want {
			t.Errorf("%s: %d, not %d", query, got, want)
		}
	}
}

func TestAlcovaRefusesACopyItDoesNotKnow(t *testing.T) {
	err := alcovaBuild(alcovaInput{Library: alcovaLibrary(t, 3, `UPDATE about SET format=2`), Store: t.TempDir(), Out: t.TempDir(), At: alcovaNow}, func(float64) {})
	if err == nil || !strings.Contains(err.Error(), "format 2") {
		t.Fatal(err)
	}
}

func TestAlcovaWithoutAnyHistoryStillAnswers(t *testing.T) {
	out := t.TempDir()
	library := alcovaLibrary(t, 5, `DELETE FROM history`, `DELETE FROM scene_performers`, `DELETE FROM scene_tags`, `DELETE FROM moments`, `DELETE FROM moment_tags`,
		`DELETE FROM scenes`, `DELETE FROM performers`, `DELETE FROM tags`, `DELETE FROM tag_ids`, `DELETE FROM tag_parents`, `DELETE FROM studios`)
	if err := alcovaBuild(alcovaInput{Library: library, Store: t.TempDir(), Out: out, At: alcovaNow}, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	if lists := alcovaLists(t, out); len(lists["for-you"]) != 0 {
		t.Fatal(lists)
	}
}

// The whole conversation with Alcova: a good job, one that fails, and one that is cancelled.
func TestAlcovaConversation(t *testing.T) {
	reader, writer := io.Pipe()
	said := make(chan map[string]any, 1000)
	go func() {
		runAlcova(reader, func(message map[string]any) { said <- message })
		close(said)
	}()
	next := func(kind string) map[string]any {
		t.Helper()
		for {
			select {
			case message := <-said:
				if message["type"] == kind {
					return message
				}
				if message["type"] != "progress" {
					t.Fatalf("%v instead of %s", message, kind)
				}
			case <-time.After(time.Minute):
				t.Fatalf("no %s", kind)
			}
		}
	}
	ask := func(message map[string]any) {
		text, _ := json.Marshal(message)
		if _, err := writer.Write(append(bytes.TrimSpace(text), '\n')); err != nil {
			t.Fatal(err)
		}
	}
	job := func(id, library, out string) map[string]any {
		return map[string]any{"type": "start", "job": id, "settings": map[string]any{"memory_mb": 1024, "threads": 1},
			"input": map[string]any{"kind": "recommendations", "at": alcovaNow, "library": library, "store": t.TempDir(), "out": out}}
	}
	next("ready")
	out := t.TempDir()
	ask(job("job-1", alcovaLibrary(t, 40), out))
	if got := next("result"); got["file"] != "lists.json" || got["job"] != "job-1" {
		t.Fatal(got)
	}
	alcovaLists(t, out)
	ask(job("job-2", filepath.Join(t.TempDir(), "none.sqlite"), t.TempDir()))
	if got := next("error"); !strings.Contains(got["message"].(string), "reading the library") {
		t.Fatal(got)
	}
	ask(job("job-3", alcovaLibrary(t, 3000), t.TempDir()))
	next("progress")
	time.Sleep(700 * time.Millisecond) // well into the build, with a kernel or soon one
	ask(map[string]any{"type": "cancel", "job": "job-3"})
	next("cancelled")
	ask(map[string]any{"type": "start", "job": "job-4", "input": map[string]any{"kind": "moments"}})
	next("error")
	writer.Close()
	if _, more := <-said; more {
		t.Fatal("it said something after the end")
	}
}

func TestAlcovaIsKnownByItsName(t *testing.T) {
	for name, want := range map[string]bool{"/plugins/curator/curator-alcova": true, "Curator-Alcova.exe": true, "curator-core": false, "curator-core-linux-amd64": false} {
		if isAlcovaProgram(name) != want {
			t.Error(name)
		}
	}
}

func TestAlcovaInsightsAreBlocks(t *testing.T) {
	store, out := t.TempDir(), t.TempDir()
	// Bicycles are watched a lot, and one scene again after a year.
	library := alcovaLibrary(t, 240, `INSERT INTO history SELECT id, 'play', 1690000000-id*3600 FROM scenes WHERE id%3=0 AND id%4<>0`,
		`INSERT INTO history VALUES(4, 'play', 1650000000)`)
	if err := alcovaBuild(alcovaInput{Library: library, Store: store, Out: out, At: alcovaNow}, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(out, "lists.json"))
	if err != nil {
		t.Fatal(err)
	}
	var made struct {
		Pages []struct {
			ID, Name, About string
			Sections        []struct {
				Title, About string
				Blocks       []map[string]any
			}
		}
	}
	if err := json.Unmarshal(text, &made); err != nil {
		t.Fatal(err)
	}
	if len(made.Pages) != 1 || made.Pages[0].ID != "insights" {
		t.Fatalf("pages: %s", text)
	}
	kinds := map[string]map[string]any{}
	for _, section := range made.Pages[0].Sections {
		if len(section.Title) > 60 || len(section.About) > 300 || len(section.Blocks) == 0 || len(section.Blocks) > 10 {
			t.Fatalf("section: %+v", section)
		}
		for _, block := range section.Blocks {
			kinds[block["block"].(string)] = block
		}
	}
	first := func(block, rows string) map[string]any {
		t.Helper()
		if kinds[block] == nil {
			t.Fatalf("no %s in %s", block, text)
		}
		return kinds[block][rows].([]any)[0].(map[string]any)
	}
	if n := first("numbers", "numbers"); n["label"] != "Plays" || n["value"].(float64) != 121 {
		t.Fatalf("numbers: %v", n)
	}
	bar := first("bars", "rows")
	if thing := bar["thing"].(map[string]any); thing["kind"] != "tag" || thing["id"].(float64) < 1 || thing["name"] != nil {
		t.Fatalf("bars: %v", bar)
	}
	for _, value := range bar["values"].([]any) {
		if v := value.(float64); v < 0 || v > 1 {
			t.Fatalf("bars: %v", bar)
		}
	}
	if again := first("scenes", "scenes"); again["id"].(float64) != 4 || !strings.HasPrefix(again["note"].(string), "Came back after 15") {
		t.Fatalf("scenes: %v", again)
	}
	// Names are Alcova's to show or hide.
	pages := text[bytes.Index(text, []byte(`"pages"`)):]
	for _, name := range []string{"Bicycle", "Picnic", "Outdoors", "Person ", "North"} {
		if bytes.Contains(pages, []byte(name)) {
			t.Fatalf("%s is named", name)
		}
	}
}
