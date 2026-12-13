package main

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"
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
	// Open sea says why: a scene with one tag has too few to place, a
	// well-tagged one doesn't; scenes on islands are never marked.
	var thinID, richID string
	if err := db.QueryRow(`SELECT scene_id FROM scene_tag GROUP BY scene_id HAVING count(*) = 1 LIMIT 1`).Scan(&thinID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT scene_id FROM scene_tag GROUP BY scene_id HAVING count(*) >= 3 LIMIT 1`).Scan(&richID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE taste_island_scene SET island_id = NULL WHERE scene_id IN (?, ?)`, thinID, richID); err != nil {
		t.Fatal(err)
	}
	seaMap, err := tasteMap(db)
	if err != nil {
		t.Fatal(err)
	}
	sc := seaMap.get("scenes")
	for k, id := range sc.get("id").arr {
		few, island := sc.get("few").arr[k].num, sc.get("island").arr[k].num
		switch {
		case id.s == thinID && few != "1":
			t.Fatalf("one-tag sea scene %s not marked", id.s)
		case id.s == richID && few != "0":
			t.Fatalf("well-tagged sea scene %s marked", id.s)
		case island != "-1" && few != "0":
			t.Fatalf("scene %s on island %s marked", id.s, island)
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

func TestIslandNamesDifferBeyondWordOrder(t *testing.T) {
	in := &islandInput{tagName: map[string]string{}, parents: map[string][]string{}, category: map[string]string{}}
	keep := []string{"m", "o", "w", "x", "y"}
	for _, t := range keep {
		in.category[t] = "Themes"
	}
	in.tagName["m"], in.tagName["o"], in.tagName["w"], in.tagName["x"], in.tagName["y"] = "Massage", "Oil", "Wet", "Office", "Nurse"
	var tagsets [][]int32
	var labels []int
	add := func(n, label int, tags ...int32) {
		for k := 0; k < n; k++ {
			tagsets = append(tagsets, tags)
			labels = append(labels, label)
		}
	}
	// Massage leads one island and oil the other, so plain names would be
	// the same two words in a different order.
	add(10, 0, 0, 1)
	add(10, 0, 0)
	add(10, 1, 1, 0)
	add(10, 1, 1, 2)
	add(30, 2, 3, 4, 2)
	add(10, 2, 3, 4)
	out := nameIslands(in, keep, tagsets, labels)
	words := func(name string) string {
		parts := strings.Split(name, " & ")
		sort.Strings(parts)
		return strings.Join(parts, " & ")
	}
	if words(out[0].name) == words(out[1].name) {
		t.Fatalf("islands named %q and %q", out[0].name, out[1].name)
	}
}

func TestIslandsWithTheSameTopTagsGetTheirOwnNames(t *testing.T) {
	in := &islandInput{tagName: map[string]string{}, parents: map[string][]string{}, category: map[string]string{}}
	keep := []string{"m", "o", "a", "b", "x", "y"}
	for k, t := range keep {
		in.category[t] = "Themes"
		in.tagName[t] = []string{"Massage", "Oil", "Couple", "Threesome", "Office", "Nurse"}[k]
	}
	var tagsets [][]int32
	var labels []int
	add := func(n, label int, tags ...int32) {
		for k := 0; k < n; k++ {
			tagsets = append(tagsets, tags)
			labels = append(labels, label)
		}
	}
	// Two islands alike in their main tags, told apart only by a minor one.
	add(17, 0, 0, 1)
	add(3, 0, 0, 1, 2)
	add(17, 1, 0, 1)
	add(3, 1, 0, 1, 3)
	add(40, 2, 4, 5)
	out := nameIslands(in, keep, tagsets, labels)
	if out[0].name == out[1].name {
		t.Fatalf("both islands named %q", out[0].name)
	}
}

func TestIslandOfOnlyLooksStillGetsAName(t *testing.T) {
	in := &islandInput{tagName: map[string]string{}, parents: map[string][]string{}, category: map[string]string{}, kind: map[string]string{}}
	keep := []string{"l1", "l2", "x", "y"}
	for k, t := range keep {
		in.category[t] = "Themes"
		in.tagName[t] = []string{"Redhead", "Freckles", "Office", "Nurse"}[k]
	}
	in.kind["l1"], in.kind["l2"] = tagKindLook, tagKindLook
	var tagsets [][]int32
	var labels []int
	for k := 0; k < 20; k++ {
		tagsets, labels = append(tagsets, []int32{0, 1}), append(labels, 0)
		tagsets, labels = append(tagsets, []int32{2, 3}), append(labels, 1)
	}
	out := nameIslands(in, keep, tagsets, labels)
	if strings.HasPrefix(out[0].name, "Island ") {
		t.Fatalf("looks-only island left unnamed: %q", out[0].name)
	}
}

// An island split between two unrelated tags takes one name, and its standouts
// are what most of its scenes share, looks included, with both shares.
func TestIslandOfTwoHalvesAndItsStandouts(t *testing.T) {
	in := &islandInput{tagName: map[string]string{}, parents: map[string][]string{}, category: map[string]string{}, kind: map[string]string{}}
	keep := []string{"am", "ps", "ass", "x", "y"}
	for k, t := range keep {
		in.category[t] = "Themes"
		in.tagName[t] = []string{"Amateur", "Pornstar", "Big Ass", "Office", "Nurse"}[k]
	}
	in.kind["ass"] = tagKindLook
	var tagsets [][]int32
	var labels []int
	add := func(n, label int, tags ...int32) {
		for k := 0; k < n; k++ {
			tagsets = append(tagsets, tags)
			labels = append(labels, label)
		}
	}
	add(20, 0, 0, 2)
	add(20, 0, 1, 2)
	add(40, 1, 3, 4)
	out := nameIslands(in, keep, tagsets, labels)
	// Amateur and Pornstar share no theme: the island is its stronger half.
	if out[0].name != "Amateur" && out[0].name != "Pornstar" {
		t.Fatalf("split island of unrelated halves named %q", out[0].name)
	}
	if strings.Contains(out[1].name, " or ") {
		t.Fatalf("island where the tags go together named %q", out[1].name)
	}
	found := false
	for k, name := range out[0].tags {
		if name == "Big Ass" {
			found = true
			if out[0].shares[k] != 1 || out[0].libShares[k] != 0.5 {
				t.Fatalf("Big Ass shares %v / %v", out[0].shares[k], out[0].libShares[k])
			}
		}
	}
	if !found {
		t.Fatalf("standouts %v leave out the look every scene shares", out[0].tags)
	}
}

// Halves that share a theme (a common parent below the category groups)
// read "A or B".
func TestIslandOfTwoRelatedHalvesReadsOr(t *testing.T) {
	in := &islandInput{tagName: map[string]string{}, parents: map[string][]string{}, category: map[string]string{}, kind: map[string]string{}}
	keep := []string{"fd", "md", "x", "y", "doc", "roles"}
	for k, t := range keep {
		in.tagName[t] = []string{"Female Doctor", "Male Doctor", "Office", "Nurse", "Doctor", "Roles"}[k]
	}
	in.tagName["roles"] = "Roles"
	in.category["fd"], in.category["md"], in.category["x"], in.category["y"] = "Roles", "Roles", "Themes", "Themes"
	in.parents["fd"], in.parents["md"] = []string{"doc"}, []string{"doc"}
	in.parents["doc"] = []string{"roles"}
	var tagsets [][]int32
	var labels []int
	add := func(n, label int, tags ...int32) {
		for k := 0; k < n; k++ {
			tagsets = append(tagsets, tags)
			labels = append(labels, label)
		}
	}
	add(20, 0, 0)
	add(20, 0, 1)
	add(40, 1, 2, 3)
	out := nameIslands(in, keep[:4], tagsets, labels)
	if out[0].name != "Female Doctor or Male Doctor" && out[0].name != "Male Doctor or Female Doctor" {
		t.Fatalf("split island of related halves named %q", out[0].name)
	}
}

// A clump of an island drawn away from it, which the map check sent to sea,
// rejoins it when its most alike scenes by tags agree, and is redrawn beside
// the island; a sea scene whose alike scenes are on another island stays.
func TestIslandsByTagsBringsBackAClumpDrawnAway(t *testing.T) {
	const m, K, G = 20, 5, 5
	grouped := make([]int, m)
	labels := make([]int, m)
	Y := make([]float64, 2*m)
	for i := 0; i < m; i++ {
		switch {
		case i < 10: // island 0 at the origin
			grouped[i], labels[i] = 0, 0
		case i < 15: // grouped on island 0, drawn far away, sent to sea
			grouped[i], labels[i] = 0, -1
			Y[2*i], Y[2*i+1] = 50, 50
		default: // island 1
			grouped[i], labels[i] = 1, 1
			Y[2*i], Y[2*i+1] = -50, 0
		}
	}
	labels[19] = -1 // grouped on island 1, but alike island 0 scenes
	nbr := make([]int32, m*K)
	sim := make([]float32, m*K)
	for i := 0; i < m; i++ {
		var ns []int32
		switch {
		case i >= 10 && i < 15:
			ns = []int32{int32(10 + (i-9)%5), int32(10 + (i-8)%5), 0, 1, 2}
		case i == 19:
			ns = []int32{0, 1, 2, 3, 4}
		default:
			ns = []int32{int32((i + 1) % m), int32((i + 2) % m), int32((i + 3) % m), int32((i + 4) % m), int32((i + 5) % m)}
		}
		for k, j := range ns {
			nbr[i*K+k], sim[i*K+k] = j, 0.9
		}
	}
	out := islandsByTags(Y, grouped, labels, nbr, sim, m, K, G)
	for i := 10; i < 15; i++ {
		if out[i] != 0 || math.Hypot(Y[2*i], Y[2*i+1]) > 3 {
			t.Fatalf("clump scene %d: island %d at (%.1f, %.1f)", i, out[i], Y[2*i], Y[2*i+1])
		}
	}
	if out[19] != -1 {
		t.Fatalf("scene grouped elsewhere joined island %d", out[19])
	}
}
