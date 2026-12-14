// get_taste_map — Insights -> Taste map. Islands and positions come from the
// last island build (refreshTasteIslands, run with model updates); what you
// have watched and what to explore next are read live, so the map follows
// your plays without a rebuild.
package main

import (
	"database/sql"
	"encoding/json"
	"math"
	"sort"
)

const (
	tasteMapExplore = 12 // unwatched scenes offered per island, best fit first
	tasteMapKnown   = 4  // watched scenes shown per island, nearest its middle
)

func opGetTasteMap(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_taste_map", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		out, err := tasteMap(db)
		if err != nil {
			return jvNull(), err
		}
		out.set("schema_version", jvInt(apiSchemaVersion))
		return out, nil
	})
}

type tasteMapScene struct {
	id      string
	island  int
	x, y    float64
	watched bool
	fit     float64
	hasFit  bool
}

func tasteMap(db dbx) (jVal, error) {
	var builtAt int64
	err := db.QueryRow(`SELECT built_at_ms FROM taste_island_build WHERE build_id = 1`).Scan(&builtAt)
	if err == sql.ErrNoRows {
		return jvObj(jvKey("ready", jvBool(false))), nil
	}
	if err != nil {
		return jvNull(), err
	}
	modelID, err := currentModelID(db)
	if err != nil {
		return jvNull(), err
	}
	// Fit from the published model; absent before the first model or for
	// scenes the model left out (both simply aren't offered to explore).
	rows, err := db.Query(`
SELECT s.scene_id, coalesce(s.island_id, -1), s.x, s.y,
       (src.play_count > 0 OR EXISTS (SELECT 1 FROM source_play p WHERE p.scene_id = s.scene_id)) AS watched,
       score.current_fit
FROM taste_island_scene s
JOIN source_scene src ON src.scene_id = s.scene_id
LEFT JOIN model_scene_score score ON score.model_id = ? AND score.scene_id = s.scene_id
ORDER BY s.scene_id`, modelID)
	if err != nil {
		return jvNull(), err
	}
	var scenes []tasteMapScene
	for rows.Next() {
		var s tasteMapScene
		var fit sql.NullFloat64
		if err := rows.Scan(&s.id, &s.island, &s.x, &s.y, &s.watched, &fit); err != nil {
			rows.Close()
			return jvNull(), err
		}
		s.fit, s.hasFit = fit.Float64, fit.Valid
		scenes = append(scenes, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	// Open-sea scenes with few descriptive tags: the map can't place them,
	// and tagging them is what would.
	few, err := tasteMapFewTags(db, scenes)
	if err != nil {
		return jvNull(), err
	}
	excluded := map[string]bool{}
	exRows, err := db.Query(`SELECT entity_id FROM exclusion WHERE entity_type = 'scene' AND (expires_at_ms IS NULL OR expires_at_ms > ?)`, nowMs())
	if err == nil {
		for exRows.Next() {
			var id string
			if exRows.Scan(&id) == nil {
				excluded[id] = true
			}
		}
		exRows.Close()
	}
	type islandRow struct {
		id             int
		name, tagsJSON string
		size, watched  int
		cx, cy, fitSum float64
		fitN           int
		members        []int
	}
	var islands []*islandRow
	byID := map[int]*islandRow{}
	iRows, err := db.Query(`SELECT island_id, name, tags_json, scene_count FROM taste_island ORDER BY island_id`)
	if err != nil {
		return jvNull(), err
	}
	for iRows.Next() {
		r := &islandRow{}
		if err := iRows.Scan(&r.id, &r.name, &r.tagsJSON, &r.size); err != nil {
			iRows.Close()
			return jvNull(), err
		}
		islands = append(islands, r)
		byID[r.id] = r
	}
	iRows.Close()
	watchedTotal := 0
	for k, s := range scenes {
		if s.watched {
			watchedTotal++
		}
		r := byID[s.island]
		if r == nil {
			continue
		}
		r.members = append(r.members, k)
		r.cx += s.x
		r.cy += s.y
		if s.watched {
			r.watched++
		}
		if s.hasFit {
			r.fitSum += s.fit
			r.fitN++
		}
	}
	islandList := jvArr()
	for _, r := range islands {
		if len(r.members) == 0 {
			continue
		}
		r.cx /= float64(len(r.members))
		r.cy /= float64(len(r.members))
		var known, fresh []int
		for _, k := range r.members {
			s := scenes[k]
			if s.watched {
				known = append(known, k)
			} else if s.hasFit && !excluded[s.id] {
				fresh = append(fresh, k)
			}
		}
		dist := func(k int) float64 { return math.Hypot(scenes[k].x-r.cx, scenes[k].y-r.cy) }
		sort.SliceStable(known, func(a, b int) bool { return dist(known[a]) < dist(known[b]) })
		sort.SliceStable(fresh, func(a, b int) bool {
			if scenes[fresh[a]].fit != scenes[fresh[b]].fit {
				return scenes[fresh[a]].fit > scenes[fresh[b]].fit
			}
			return scenes[fresh[a]].id < scenes[fresh[b]].id
		})
		ids := func(ks []int, n int) jVal {
			out := jvArr()
			for _, k := range ks[:min(n, len(ks))] {
				out.arr = append(out.arr, jvStr(scenes[k].id))
			}
			return out
		}
		var tags []struct {
			ID       string   `json:"id"`
			Name     string   `json:"name"`
			Share    *float64 `json:"share"`
			LibShare *float64 `json:"lib_share"`
		}
		_ = json.Unmarshal([]byte(r.tagsJSON), &tags)
		tagList := jvArr()
		for _, t := range tags {
			tag := jvObj(jvKey("id", jvStr(t.ID)), jvKey("name", jvStr(t.Name)))
			if t.Share != nil && t.LibShare != nil {
				tag = jvObj(jvKey("id", jvStr(t.ID)), jvKey("name", jvStr(t.Name)),
					jvKey("share", jvFloat(*t.Share)), jvKey("lib_share", jvFloat(*t.LibShare)))
			}
			tagList.arr = append(tagList.arr, tag)
		}
		fit := jvNull()
		if r.fitN > 0 {
			fit = jvFloat(math.Round(r.fitSum/float64(r.fitN)*1000) / 1000)
		}
		islandList.arr = append(islandList.arr, jvObj(
			jvKey("id", jvInt(int64(r.id))),
			jvKey("name", jvStr(r.name)),
			jvKey("tags", tagList),
			jvKey("scene_count", jvInt(int64(len(r.members)))),
			jvKey("watched", jvInt(int64(r.watched))),
			jvKey("fit", fit),
			jvKey("cx", jvFloat(math.Round(r.cx*100)/100)),
			jvKey("cy", jvFloat(math.Round(r.cy*100)/100)),
			jvKey("known", ids(known, tasteMapKnown)),
			jvKey("explore", ids(fresh, tasteMapExplore)),
		))
	}
	// Scenes as parallel arrays: the map draws every one of them.
	idArr, xArr, yArr, islandArr, watchedArr, fewArr := jvArr(), jvArr(), jvArr(), jvArr(), jvArr(), jvArr()
	for _, s := range scenes {
		f := int64(0)
		if few[s.id] {
			f = 1
		}
		fewArr.arr = append(fewArr.arr, jvInt(f))
		idArr.arr = append(idArr.arr, jvStr(s.id))
		xArr.arr = append(xArr.arr, jvFloat(s.x))
		yArr.arr = append(yArr.arr, jvFloat(s.y))
		islandArr.arr = append(islandArr.arr, jvInt(int64(s.island)))
		w := int64(0)
		if s.watched {
			w = 1
		}
		watchedArr.arr = append(watchedArr.arr, jvInt(w))
	}
	spread, err := tasteMapSpread(db, scenes)
	if err != nil {
		return jvNull(), err
	}
	return jvObj(
		jvKey("ready", jvBool(true)),
		jvKey("built_at_ms", jvInt(builtAt)),
		jvKey("performer_spread", spread),
		jvKey("scene_count", jvInt(int64(len(scenes)))),
		jvKey("watched_count", jvInt(int64(watchedTotal))),
		jvKey("islands", islandList),
		jvKey("scenes", jvObj(
			jvKey("id", idArr), jvKey("x", xArr), jvKey("y", yArr),
			jvKey("island", islandArr), jvKey("watched", watchedArr), jvKey("few", fewArr),
		)),
	), nil
}

// tasteMapFewTags marks the open-sea scenes with fewer descriptive tags
// than it takes to seed an island (a look counts half), by tag kind.
func tasteMapFewTags(db dbx, scenes []tasteMapScene) (map[string]bool, error) {
	sea := map[string]bool{}
	for _, s := range scenes {
		if s.island < 0 {
			sea[s.id] = true
		}
	}
	out := map[string]bool{}
	if len(sea) == 0 {
		return out, nil
	}
	kinds, err := resolveTagKinds(db)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT st.scene_id, st.tag_id FROM scene_tag st
JOIN taste_island_scene t ON t.scene_id = st.scene_id AND t.island_id IS NULL
WHERE st.provenance = 'scene'`)
	if err != nil {
		return nil, err
	}
	about := map[string]float64{}
	for rows.Next() {
		var sceneID, tagID string
		if err := rows.Scan(&sceneID, &tagID); err != nil {
			rows.Close()
			return nil, err
		}
		if k := kinds[tagID].kind; k == tagKindLook {
			about[sceneID] += 0.5
		} else if islandKindWeight[k] > 0 {
			about[sceneID]++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id := range sea {
		if about[id] < islandRichTags {
			out[id] = true
		}
	}
	return out, nil
}
