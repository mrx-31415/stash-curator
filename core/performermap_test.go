package main

import (
	"fmt"
	"testing"
)

// Two looks (small, petite, natural vs large, tall, enhanced) form separate
// groups; the map is rebuilt only when a performer changes.
func TestPerformerMapGroupsByLooks(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	seedIslandLibrary(t, db)
	exec := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	looks := []struct {
		measurements, ethnicity, augmentation string
		height                                int
	}{
		{"32A-23-33", "Asian", "Natural", 155},
		{"36DD-25-36", "Caucasian", "Fake", 174},
	}
	kind := map[string]int{}
	for p := 0; p < 60; p++ {
		id := fmt.Sprintf("p%d", p)
		l := looks[p%2]
		kind[id] = p % 2
		exec(`INSERT INTO source_performer(performer_id, name, gender, birthdate, ethnicity, height_cm, measurements, augmentation, source_hash)
VALUES (?, ?, 'FEMALE', '1995-01-01', ?, ?, ?, ?, 'h')`, id, "Performer "+id, l.ethnicity, l.height+p%3, l.measurements, l.augmentation)
		for k := 0; k < 3+p%3; k++ {
			exec(`INSERT INTO scene_performer(scene_id, performer_id) VALUES (?, ?)`, fmt.Sprintf("%d", 1000+(p*5+k*7)%300), id)
		}
	}
	in, err := loadIslandInput(db)
	if err != nil || in == nil {
		t.Fatalf("input: %v", err)
	}
	built, err := refreshPerformerMap(db, in, 1000)
	if err != nil || !built {
		t.Fatalf("build = %v, %v", built, err)
	}
	if again, err := refreshPerformerMap(db, in, 2000); err != nil || again {
		t.Fatalf("second refresh = %v, %v", again, err)
	}
	rows, err := db.Query(`SELECT performer_id, coalesce(group_id, -1) FROM performer_map_performer`)
	if err != nil {
		t.Fatal(err)
	}
	perGroup := map[int]map[int]int{}
	placed := 0
	for rows.Next() {
		var id string
		var g int
		if err := rows.Scan(&id, &g); err != nil {
			t.Fatal(err)
		}
		placed++
		if g >= 0 {
			if perGroup[g] == nil {
				perGroup[g] = map[int]int{}
			}
			perGroup[g][kind[id]]++
		}
	}
	rows.Close()
	if placed != 60 || len(perGroup) < 2 {
		t.Fatalf("placed %d performers in %d groups", placed, len(perGroup))
	}
	// A few points t-SNE scatters on so small a map may join a neighbour.
	for g, kinds := range perGroup {
		if top := max(kinds[0], kinds[1]); float64(top) < 0.9*float64(kinds[0]+kinds[1]) {
			t.Fatalf("group %d mixes looks: %v", g, kinds)
		}
	}
	out, err := performerMap(db)
	if err != nil {
		t.Fatal(err)
	}
	if !out.get("ready").b || len(out.get("scenes").get("id").arr) != 60 || len(out.get("scenes").get("name").arr) != 60 {
		t.Fatalf("map = %s", out.marshalSortedKeys())
	}
	for _, g := range out.get("islands").arr {
		if g.get("name").s == "" || len(g.get("mix").arr) == 0 {
			t.Fatalf("group without name or mix: %s", g.marshalSortedKeys())
		}
	}
	exec(`UPDATE source_performer SET measurements = '34C-24-35' WHERE performer_id = 'p0'`)
	if rebuilt, err := refreshPerformerMap(db, in, 3000); err != nil || !rebuilt {
		t.Fatalf("rebuild = %v, %v", rebuilt, err)
	}
}

func TestPerformerFigure(t *testing.T) {
	for _, c := range []struct{ in, shape, waist string }{
		{"34D-24-35", "Hourglass", "Small waist (≤24)"},
		{"32A-24-34", "Bottom hourglass", "Small waist (≤24)"}, // small cup: never hourglass
		{"38DD-26-34", "Top-heavy", "Average waist"},
		{"32B-28-40", "Pear", "Fuller waist (28+)"},
		{"34B-30-34", "Straight", "Fuller waist (28+)"},
	} {
		shape, waist := perfParseMeasurements(c.in).figure()
		if shape != c.shape || waist != c.waist {
			t.Fatalf("%s: %s / %s, want %s / %s", c.in, shape, waist, c.shape, c.waist)
		}
	}
}

// Natural and enhanced never share a group, even for performers alike in
// every other look.
func TestPerformerMapNeverMixesNaturalAndEnhanced(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	seedIslandLibrary(t, db)
	augmentation := map[string]string{}
	for p := 0; p < 80; p++ {
		id := fmt.Sprintf("p%d", p)
		augmentation[id] = []string{"Natural", "Fake"}[p%2]
		if _, err := db.Exec(`INSERT INTO source_performer(performer_id, name, gender, birthdate, ethnicity, height_cm, measurements, augmentation, source_hash)
VALUES (?, ?, 'FEMALE', '1995-01-01', 'Caucasian', ?, '34C-25-35', ?, 'h')`, id, "Performer "+id, 165+p%5, augmentation[id]); err != nil {
			t.Fatal(err)
		}
		for k := 0; k < 3+p%3; k++ {
			if _, err := db.Exec(`INSERT INTO scene_performer(scene_id, performer_id) VALUES (?, ?)`, fmt.Sprintf("%d", 1000+(p*5+k*7)%300), id); err != nil {
				t.Fatal(err)
			}
		}
	}
	in, err := loadIslandInput(db)
	if err != nil || in == nil {
		t.Fatalf("input: %v", err)
	}
	if built, err := refreshPerformerMap(db, in, 1000); err != nil || !built {
		t.Fatalf("build = %v, %v", built, err)
	}
	rows, err := db.Query(`SELECT performer_id, group_id FROM performer_map_performer WHERE group_id IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	side := map[int]string{}
	grouped := 0
	for rows.Next() {
		var id string
		var g int
		if err := rows.Scan(&id, &g); err != nil {
			t.Fatal(err)
		}
		grouped++
		if s, ok := side[g]; ok && s != augmentation[id] {
			t.Fatalf("group %d holds both natural and enhanced performers", g)
		}
		side[g] = augmentation[id]
	}
	if grouped == 0 || len(side) < 2 {
		t.Fatalf("%d performers grouped into %d groups", grouped, len(side))
	}
}

func TestPerformerMapExploreFavoursRegularsOverLuckyFew(t *testing.T) {
	// Three scenes that all fit well against thirty that mostly do, in a
	// group averaging 0.5: the regular comes first.
	few := perfShrunkFit(3*0.8, 3, 0.5)
	regular := perfShrunkFit(30*0.7, 30, 0.5)
	if few >= regular {
		t.Fatalf("few %.3f ranks at or above regular %.3f", few, regular)
	}
	// With no scenes the group mean stands in.
	if got := perfShrunkFit(0, 0, 0.5); got != 0.5 {
		t.Fatalf("empty = %.3f, want 0.5", got)
	}
}
