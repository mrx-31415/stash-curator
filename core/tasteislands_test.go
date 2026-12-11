package main

import (
	"fmt"
	"math/rand"
	"testing"
)

// Two dense groups joined by one weak link are two communities.
func TestLouvainSplitsTwoCliques(t *testing.T) {
	var edges []louvainEdge
	for _, base := range []int{0, 5} {
		for a := 0; a < 5; a++ {
			for b := a + 1; b < 5; b++ {
				edges = append(edges, louvainEdge{base + a, base + b, 1})
			}
		}
	}
	edges = append(edges, louvainEdge{4, 5, 0.1})
	comm := louvain(10, edges, 1, rand.New(rand.NewSource(7)))
	for i := 1; i < 5; i++ {
		if comm[i] != comm[0] || comm[5+i] != comm[5] {
			t.Fatalf("cliques split: %v", comm)
		}
	}
	if comm[0] == comm[5] {
		t.Fatalf("cliques merged: %v", comm)
	}
}

// seedIslandLibrary writes three themes of 90 well-tagged scenes each
// (three of the theme's eight tags, sometimes one from another theme) plus
// 30 thinly tagged scenes, one theme tag each.
func seedIslandLibrary(t *testing.T, db dbx) map[string]int {
	t.Helper()
	exec := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	themes := [][]string{
		{"Office", "Business Woman", "Desk", "Blouse", "Boss", "Secretary", "Meeting", "Suit"},
		{"Gym", "Workout", "Sports Bra", "Leggings", "Yoga", "Trainer", "Locker Room", "Sneakers"},
		{"Hospital", "Doctor", "Nurse", "Uniform", "Patient", "Clinic", "Exam", "Scrubs"},
	}
	for g, names := range themes {
		for k, name := range names {
			id := fmt.Sprintf("t%d%d", g, k)
			exec(`INSERT INTO source_tag(tag_id, name, source_hash) VALUES (?, ?, 'h')`, id, name)
			exec(`INSERT INTO tag_role(tag_id, config_version, role, resolution_reason) VALUES (?, 'cfg-test', 'content', 'test')`, id)
		}
	}
	rng := rand.New(rand.NewSource(1))
	theme := map[string]int{}
	scene := 0
	add := func(g int, tags []int, other int) {
		id := fmt.Sprintf("%d", 1000+scene)
		scene++
		theme[id] = g
		exec(`INSERT INTO source_scene(scene_id, studio_id, source_hash) VALUES (?, NULL, 'h')`, id)
		for _, k := range tags {
			exec(`INSERT INTO scene_tag(scene_id, tag_id) VALUES (?, ?)`, id, fmt.Sprintf("t%d%d", g, k))
		}
		if other >= 0 {
			exec(`INSERT INTO scene_tag(scene_id, tag_id) VALUES (?, ?)`, id, fmt.Sprintf("t%d%d", other, rng.Intn(8)))
		}
	}
	for g := range themes {
		for i := 0; i < 90; i++ {
			perm := rng.Perm(8)[:3]
			other := -1
			if rng.Intn(5) == 0 {
				other = (g + 1 + rng.Intn(2)) % 3
			}
			add(g, perm, other)
		}
	}
	for i := 0; i < 30; i++ {
		add(i%3, []int{rng.Intn(8)}, -1)
	}
	return theme
}

func TestTasteIslandsBuildStoreAndMap(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	theme := seedIslandLibrary(t, db)
	built, err := refreshTasteIslands(db, 1000)
	if err != nil || !built {
		t.Fatalf("build = %v, %v", built, err)
	}
	// Unchanged library: no rebuild.
	if again, err := refreshTasteIslands(db, 2000); err != nil || again {
		t.Fatalf("second refresh = %v, %v", again, err)
	}
	var islands int
	if err := db.QueryRow(`SELECT count(*) FROM taste_island`).Scan(&islands); err != nil || islands < 3 || islands > 6 {
		t.Fatalf("islands = %d, %v", islands, err)
	}
	// Every island is one theme, and most scenes are on an island.
	rows, err := db.Query(`SELECT scene_id, coalesce(island_id, -1) FROM taste_island_scene`)
	if err != nil {
		t.Fatal(err)
	}
	perIsland := map[int]map[int]int{}
	placed, onIsland := 0, 0
	for rows.Next() {
		var id string
		var island int
		if err := rows.Scan(&id, &island); err != nil {
			t.Fatal(err)
		}
		placed++
		if island >= 0 {
			onIsland++
			if perIsland[island] == nil {
				perIsland[island] = map[int]int{}
			}
			perIsland[island][theme[id]]++
		}
	}
	rows.Close()
	if placed != 300 || onIsland < 240 {
		t.Fatalf("placed %d scenes (want 300), %d on islands", placed, onIsland)
	}
	for island, themes := range perIsland {
		total, top := 0, 0
		for _, n := range themes {
			total += n
			top = max(top, n)
		}
		if float64(top) < 0.9*float64(total) {
			t.Fatalf("island %d mixes themes: %v", island, themes)
		}
	}
	out, err := tasteMap(db)
	if err != nil {
		t.Fatal(err)
	}
	if !out.get("ready").b || len(out.get("islands").arr) != islands || len(out.get("scenes").get("id").arr) != 300 {
		t.Fatalf("map = %s", out.marshalSortedKeys())
	}
	for _, island := range out.get("islands").arr {
		if name := island.get("name").s; name == "" {
			t.Fatalf("unnamed island: %s", island.marshalSortedKeys())
		}
	}
	// A changed library rebuilds.
	if _, err := db.Exec(`UPDATE source_scene SET details = 'A new description for this scene that is long enough.' WHERE scene_id = '1000'`); err != nil {
		t.Fatal(err)
	}
	if rebuilt, err := refreshTasteIslands(db, 3000); err != nil || !rebuilt {
		t.Fatalf("rebuild = %v, %v", rebuilt, err)
	}
}

// The same library gives the same islands and map whatever the thread count.
func TestTasteIslandsDeterministicAcrossThreads(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	seedIslandLibrary(t, db)
	in, err := loadIslandInput(db)
	if err != nil {
		t.Fatal(err)
	}
	a, b := buildTasteIslands(in, 1), buildTasteIslands(in, 4)
	if len(a.sceneIDs) == 0 || len(a.islands) != len(b.islands) {
		t.Fatalf("islands %d vs %d", len(a.islands), len(b.islands))
	}
	for k := range a.sceneIDs {
		if a.island[k] != b.island[k] || a.x[k] != b.x[k] || a.y[k] != b.y[k] {
			t.Fatalf("scene %s differs: %d (%g,%g) vs %d (%g,%g)", a.sceneIDs[k], a.island[k], a.x[k], a.y[k], b.island[k], b.x[k], b.y[k])
		}
	}
	for c := range a.islands {
		if a.islands[c].name != b.islands[c].name {
			t.Fatalf("names differ: %q vs %q", a.islands[c].name, b.islands[c].name)
		}
	}
}

// The Ignored tags setting (tag names) keeps those tags out of the islands.
func TestTasteIslandsHonourIgnoredTags(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	seedIslandLibrary(t, db)
	if _, err := db.Exec(`UPDATE curator_config SET config_json=?, updated_at_ms=1 WHERE singleton=1`,
		`{"ignored_tags": "Office, Gym"}`); err != nil {
		t.Fatal(err)
	}
	in, err := loadIslandInput(db)
	if err != nil {
		t.Fatal(err)
	}
	for k, tags := range in.tags {
		for _, tag := range tags {
			if tag == "t00" || tag == "t10" {
				t.Fatalf("scene %s kept ignored tag %s", in.sceneIDs[k], tag)
			}
		}
	}
}
