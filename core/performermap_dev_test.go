package main

import (
	"database/sql"
	"encoding/json"
	"math"
	"os"
	"sort"
	"strconv"
	"testing"
	"time"
)

// TestPerformerMapOnDatabase builds the performer map from a real sidecar
// copy when CURATOR_ISLAND_DB is set (read-only) and writes it to
// CURATOR_PERFMAP_OUT in the prototype page's format. Development aid.
func TestPerformerMapOnDatabase(t *testing.T) {
	path := os.Getenv("CURATOR_ISLAND_DB")
	if path == "" {
		t.Skip("CURATOR_ISLAND_DB not set")
	}
	db, err := openReadonly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if r, err := strconv.ParseFloat(os.Getenv("CURATOR_PERFMAP_RES"), 64); err == nil {
		perfMapResolution = r
	}
	if v, err := strconv.ParseFloat(os.Getenv("CURATOR_PERFMAP_NUMSCALE"), 64); err == nil {
		for k := range perfNumWeight {
			perfNumWeight[k] *= float32(v)
		}
	}
	if v, err := strconv.Atoi(os.Getenv("CURATOR_PERFMAP_MIN")); err == nil {
		perfMapMinGroup = v
	}
	if v, err := strconv.ParseFloat(os.Getenv("CURATOR_PERFMAP_BREASTS"), 64); err == nil {
		perfLookWeight["breasts"] = float32(v)
	}
	started := time.Now()
	in, err := loadIslandInput(db)
	if err != nil || in == nil {
		t.Fatalf("input: %v", err)
	}
	pin, err := loadPerformerMapInput(db, in)
	if err != nil {
		t.Fatal(err)
	}
	vs := sceneThemeVectors(in, nthreads(0), perfMapThemeWeights())
	res := buildPerformerMap(in, pin, vs, nthreads(0))
	t.Logf("%v: %d performers, %d groups", time.Since(started), len(res.ids), len(res.groups))
	sea := 0
	for _, g := range res.group {
		if g < 0 {
			sea++
		}
	}
	t.Logf("open sea %d", sea)
	for g, info := range res.groups {
		t.Logf("%3d  %4d  %s", g, info.size, info.name)
	}
	out := os.Getenv("CURATOR_PERFMAP_OUT")
	if out == "" {
		return
	}
	// Watched scenes and model fit, as the taste map reads them.
	watched := map[string]bool{}
	rows, err := db.Query(`SELECT scene_id FROM source_scene WHERE play_count > 0 UNION SELECT scene_id FROM source_play`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		rows.Scan(&id)
		watched[id] = true
	}
	rows.Close()
	fit := map[string]float64{}
	scores := db
	if path := os.Getenv("CURATOR_PERFMAP_MODEL"); path != "" { // the published model artifact
		if scores, err = openReadonly(path); err != nil {
			t.Fatal(err)
		}
		defer scores.Close()
	}
	if modelID, err := currentModelID(db); err == nil {
		rows, err := scores.Query(`SELECT scene_id, current_fit FROM model_scene_score WHERE model_id = ?`, modelID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id string
			var f sql.NullFloat64
			rows.Scan(&id, &f)
			if f.Valid {
				fit[id] = f.Float64
			}
		}
		rows.Close()
	}
	type point struct {
		I string  `json:"i"`
		X float64 `json:"x"`
		Y float64 `json:"y"`
		C int     `json:"c"`
		P int     `json:"p"`
		F float64 `json:"f"`
		N string  `json:"n"`
		V string  `json:"v"`
		G []int   `json:"g"`
		M []any   `json:"m"`
	}
	type cluster struct {
		ID           int                 `json:"id"`
		Label        string              `json:"label"`
		SceneCount   int                 `json:"scene_count"`
		SceneWatched int                 `json:"scene_watched"`
		Like         float64             `json:"like"`
		Mix          map[string][][2]any `json:"mix"`
		Known        []string            `json:"known"`
		Explore      []string            `json:"explore"`
		CX           float64             `json:"cx"`
		CY           float64             `json:"cy"`
	}
	m := len(res.ids)
	pts := make([]point, m)
	plays := make([]int, m)
	pfit := make([]float64, m)
	playedTotal := 0
	for p := 0; p < m; p++ {
		best, bestFit, any := "", math.Inf(-1), ""
		sum, n := 0.0, 0
		for _, k := range pin.scenes[p] {
			id := in.sceneIDs[k]
			any = id
			if watched[id] {
				plays[p]++
			}
			if f, ok := fit[id]; ok {
				sum += f
				n++
				if !watched[id] && f > bestFit {
					best, bestFit = id, f
				}
			}
		}
		if best == "" {
			best = any
		}
		if n > 0 {
			pfit[p] = sum / float64(n)
		}
		w := 0
		if plays[p] > 0 {
			w = 1
			playedTotal++
		}
		pts[p] = point{res.ids[p], round3(res.x[p]), round3(res.y[p]), res.group[p], w, math.Round(pfit[p]*1e4) / 1e4, pin.names[p], best, res.words[p], nums(pin.numbers[p])}
	}
	G := len(res.groups)
	prominent := make([]float64, len(res.vocab))
	clusters := make([]cluster, G)
	for g := 0; g < G; g++ {
		var idx []int
		share := make([]float64, len(res.vocab))
		cx, cy, like, seen := 0.0, 0.0, 0.0, 0
		for p := 0; p < m; p++ {
			if res.group[p] == g {
				idx = append(idx, p)
				cx += res.x[p]
				cy += res.y[p]
				like += pfit[p]
				if plays[p] > 0 {
					seen++
				}
				for _, j := range res.words[p] {
					share[j]++
				}
			}
		}
		for j := range share {
			if share[j]/float64(len(idx)) >= perfMapThemeShare {
				prominent[j]++
			}
		}
		known := append([]int(nil), idx...)
		sort.SliceStable(known, func(a, b int) bool { return plays[known[a]] > plays[known[b]] })
		explore := append([]int(nil), idx...)
		sort.SliceStable(explore, func(a, b int) bool { return pfit[explore[a]] > pfit[explore[b]] })
		var k, e []string
		for _, p := range known {
			if plays[p] > 0 && len(k) < 4 {
				k = append(k, res.ids[p])
			}
		}
		for _, p := range explore {
			if plays[p] == 0 && len(e) < 12 {
				e = append(e, res.ids[p])
			}
		}
		mix := map[string][][2]any{}
		for kind, v := range res.groups[g].mix {
			for _, s := range v {
				mix[kind] = append(mix[kind], [2]any{s.word, math.Round(s.share*100) / 100})
			}
		}
		n := float64(len(idx))
		clusters[g] = cluster{g, res.groups[g].name, len(idx), seen, like / n, mix, k, e, cx / n, cy / n}
	}
	idf := make([]float64, len(res.vocab))
	for j := range idf {
		idf[j] = math.Round(math.Log(float64(G+1)/(1+prominent[j]))*1e4) / 1e4
	}
	anc := make([][]int, len(res.vocab))
	for j := range anc {
		anc[j] = []int{}
	}
	raw, _ := json.Marshal(map[string]any{"scenes": pts, "clusters": clusters, "tags": []any{}, "tag_names": res.vocab,
		"tag_share": res.vocabShare, "tag_idf": idf, "tag_anc": anc, "played_total": playedTotal, "scene_total": m})
	if err := os.WriteFile(out, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func nums(x perfNumbers) []any {
	out := make([]any, perfNumCount)
	for k := range out {
		if x.has[k] {
			out[k] = math.Round(x.v[k]*1000) / 1000
		}
	}
	return out
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }
