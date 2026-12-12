package main

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"
)

// TestTasteIslandsOnDatabase builds the taste map from a real sidecar copy
// when CURATOR_ISLAND_DB is set (read-only) and writes scenes, islands and
// positions to CURATOR_ISLAND_OUT. Development aid.
func TestTasteIslandsOnDatabase(t *testing.T) {
	path, out := os.Getenv("CURATOR_ISLAND_DB"), os.Getenv("CURATOR_ISLAND_OUT")
	if path == "" || out == "" {
		t.Skip("CURATOR_ISLAND_DB or CURATOR_ISLAND_OUT not set")
	}
	db, err := openReadonly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if v, err := strconv.ParseFloat(os.Getenv("CURATOR_ISLAND_CLOTHING"), 32); err == nil {
		islandKindWeight[tagKindClothing] = float32(v)
	}
	if v, err := strconv.ParseFloat(os.Getenv("CURATOR_ISLAND_LOOK"), 32); err == nil {
		islandKindWeight[tagKindLook] = float32(v)
	}
	in, err := loadIslandInput(db)
	if err != nil || in == nil {
		t.Fatalf("input: %v", err)
	}
	res := buildTasteIslands(in, nthreads(0))
	type island struct {
		Name string   `json:"name"`
		Size int      `json:"size"`
		Tags   []string  `json:"tags"`
		Shares []float64 `json:"shares"`
		Lib    []float64 `json:"lib"`
	}
	islands := make([]island, len(res.islands))
	for k, info := range res.islands {
		islands[k] = island{info.name, info.size, info.tags, info.shares, info.libShares}
	}
	raw, _ := json.Marshal(map[string]any{"id": res.sceneIDs, "island": res.island, "x": res.x, "y": res.y, "islands": islands, "kind": in.kind})
	if err := os.WriteFile(out, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d scenes, %d islands", len(res.sceneIDs), len(res.islands))
}
