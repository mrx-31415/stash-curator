package main

import (
	"fmt"
	"testing"
)

// A performer whose scenes sit on one island ranks focused; one spread
// over the corners ranks spread out; one under the scene minimum is left out.
func TestTasteMapSpreadRanksFocusedAndScattered(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO source_performer (performer_id, name, source_hash) VALUES ('wide', 'Wide', 'h'), ('tight', 'Tight', 'h'), ('few', 'Few', 'h')`)
	var scenes []tasteMapScene
	add := func(id string, island int, x, y float64, performer string) {
		exec(`INSERT INTO source_scene(scene_id, studio_id, source_hash) VALUES (?, NULL, 'h')`, id)
		exec(`INSERT INTO taste_island_scene(scene_id, island_id, x, y) VALUES (?, ?, ?, ?)`, id, island, x, y)
		exec(`INSERT INTO scene_performer(scene_id, performer_id) VALUES (?, ?)`, id, performer)
		scenes = append(scenes, tasteMapScene{id: id, island: island, x: x, y: y})
	}
	for k := 0; k < 12; k++ {
		add(fmt.Sprintf("w%02d", k), k%4, float64(k%4/2)*20-10, float64(k%2)*20-10, "wide")
		add(fmt.Sprintf("t%02d", k), 7, 5+float64(k%3)*0.1, 5, "tight")
	}
	for k := 0; k < 4; k++ {
		add(fmt.Sprintf("f%02d", k), 1, 0, float64(k), "few")
	}
	out, err := tasteMapSpread(db, scenes)
	if err != nil {
		t.Fatal(err)
	}
	spread, focused := out.get("spread").arr, out.get("focused").arr
	if len(spread) != 1 || len(focused) != 1 {
		t.Fatalf("lists = %d spread, %d focused; want 1 and 1 (Few has under %d scenes)", len(spread), len(focused), tasteSpreadMinScenes)
	}
	wide, tight := spread[0], focused[0]
	if wide.get("name").asString() != "Wide" || tight.get("name").asString() != "Tight" {
		t.Fatalf("spread=%s focused=%s", wide.get("name").asString(), tight.get("name").asString())
	}
	if pythonFloatValue(wide.get("spread")) <= 1 || pythonFloatValue(tight.get("spread")) >= 0.1 {
		t.Fatalf("spread wide=%v tight=%v", pythonFloatValue(wide.get("spread")), pythonFloatValue(tight.get("spread")))
	}
	if pythonFloatValue(wide.get("islands")) != 4 || pythonFloatValue(tight.get("islands")) != 1 || tight.get("top_island").asString() != "7" || pythonFloatValue(tight.get("top_share")) != 1 {
		t.Fatalf("islands wide=%v tight=%v top=%s share=%v", pythonFloatValue(wide.get("islands")), pythonFloatValue(tight.get("islands")), tight.get("top_island").asString(), pythonFloatValue(tight.get("top_share")))
	}
	if len(tight.get("scenes").arr) != 12 {
		t.Fatalf("focused performer lists %d scenes", len(tight.get("scenes").arr))
	}
}
