// Performer map storage and get_performer_map (Insights → Performer map).
// Groups and positions come from the last build (refreshPerformerMap, run
// with model updates); who you've watched and whom to explore next are read
// live, so the map follows your plays without a rebuild. The response has
// the taste map's shape (islands, scenes as parallel arrays) so the same
// canvas draws both.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"sort"
)

const (
	perfMapExplore = 12 // unwatched performers offered per group, best fit first
	perfMapKnown   = 6  // watched performers shown per group, most played first
	// A performer's mean scene fit is pulled toward her group's mean as if she
	// had this many more scenes, so three lucky scenes don't outrank a regular.
	perfMapFitPrior = 5
)

func storedPerformerMapFingerprint(db dbx) (string, error) {
	var fp string
	err := db.QueryRow(`SELECT input_fingerprint FROM performer_map_build WHERE build_id = 1`).Scan(&fp)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return fp, err
}

// refreshPerformerMap rebuilds the map when performers or their scenes
// changed since the last build. It returns whether a build ran.
func refreshPerformerMap(db dbx, in *islandInput, nowMs int64) (bool, error) {
	pin, err := loadPerformerMapInput(db, in)
	if err != nil {
		return false, err
	}
	stored, err := storedPerformerMapFingerprint(db)
	if err != nil || stored == pin.fingerprint {
		return false, err
	}
	threads := nthreads(0)
	res := buildPerformerMap(in, pin, sceneThemeVectors(in, threads, perfMapThemeWeights()), threads)
	return true, storePerformerMap(db, pin.fingerprint, nowMs, res)
}

func storePerformerMap(db dbx, fingerprint string, nowMs int64, res *perfMapResult) error {
	return withTxn(db, func(conn *sql.Conn) error {
		ctx := context.Background()
		for _, q := range []string{`DELETE FROM performer_map_performer`, `DELETE FROM performer_map_group`} {
			if _, err := conn.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		var groupRows [][]any
		for g, info := range res.groups {
			words, err := json.Marshal(info.words)
			if err != nil {
				return err
			}
			mix := map[string][][2]any{}
			for kind, v := range info.mix {
				for _, s := range v {
					mix[kind] = append(mix[kind], [2]any{s.word, math.Round(s.share*100) / 100})
				}
			}
			mixRaw, err := json.Marshal(mix)
			if err != nil {
				return err
			}
			groupRows = append(groupRows, []any{g, info.name, string(words), string(mixRaw), info.size})
		}
		if err := execMultiRow(conn, `INSERT INTO performer_map_group(group_id, name, words_json, mix_json, performer_count) VALUES (?, ?, ?, ?, ?)`, groupRows); err != nil {
			return err
		}
		rows := make([][]any, len(res.ids))
		for k, id := range res.ids {
			var group any
			if res.group[k] >= 0 {
				group = res.group[k]
			}
			rows[k] = []any{id, group, math.Round(res.x[k]*100) / 100, math.Round(res.y[k]*100) / 100}
		}
		if err := execMultiRow(conn, `INSERT INTO performer_map_performer(performer_id, group_id, x, y) VALUES (?, ?, ?, ?)`, rows); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, `
INSERT INTO performer_map_build(build_id, input_fingerprint, built_at_ms, performer_count, group_count)
VALUES (1, ?, ?, ?, ?)
ON CONFLICT(build_id) DO UPDATE SET input_fingerprint = excluded.input_fingerprint,
  built_at_ms = excluded.built_at_ms, performer_count = excluded.performer_count, group_count = excluded.group_count`,
			fingerprint, nowMs, len(res.ids), len(res.groups))
		return err
	})
}

func opGetPerformerMap(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_performer_map", func(settings jVal) (jVal, error) {
		db, err := openAPISidecar(pluginDir, payload, settings)
		if err != nil {
			return jvNull(), err
		}
		defer db.Close()
		out, err := performerMap(db)
		if err != nil {
			return jvNull(), err
		}
		out.set("schema_version", jvInt(apiSchemaVersion))
		return out, nil
	})
}

type perfMapPoint struct {
	id, name string
	group    int
	x, y     float64
	plays    int     // her scenes you've watched
	fit      float64 // mean model fit of her scenes
	hasFit   bool
	next     string // her best-fitting scene you haven't watched
}

func performerMap(db dbx) (jVal, error) {
	var builtAt int64
	err := db.QueryRow(`SELECT built_at_ms FROM performer_map_build WHERE build_id = 1`).Scan(&builtAt)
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
	rows, err := db.Query(`
SELECT m.performer_id, coalesce(p.name, ''), coalesce(m.group_id, -1), m.x, m.y
FROM performer_map_performer m
JOIN source_performer p ON p.performer_id = m.performer_id
ORDER BY m.performer_id`)
	if err != nil {
		return jvNull(), err
	}
	var points []*perfMapPoint
	index := map[string]*perfMapPoint{}
	for rows.Next() {
		p := &perfMapPoint{}
		if err := rows.Scan(&p.id, &p.name, &p.group, &p.x, &p.y); err != nil {
			rows.Close()
			return jvNull(), err
		}
		points = append(points, p)
		index[p.id] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	excluded := map[string]bool{}
	if exRows, err := db.Query(`SELECT entity_id FROM exclusion WHERE entity_type = 'scene' AND (expires_at_ms IS NULL OR expires_at_ms > ?)`, nowMs()); err == nil {
		for exRows.Next() {
			var id string
			if exRows.Scan(&id) == nil {
				excluded[id] = true
			}
		}
		exRows.Close()
	}
	// Per performer: plays and fit over her scenes, and her best unwatched one.
	sRows, err := db.Query(`
SELECT sp.performer_id, sp.scene_id,
       (src.play_count > 0 OR EXISTS (SELECT 1 FROM source_play pl WHERE pl.scene_id = sp.scene_id)) AS watched,
       score.current_fit
FROM scene_performer sp
JOIN performer_map_performer m ON m.performer_id = sp.performer_id
JOIN source_scene src ON src.scene_id = sp.scene_id
LEFT JOIN model_scene_score score ON score.model_id = ? AND score.scene_id = sp.scene_id
ORDER BY sp.performer_id, sp.scene_id`, modelID)
	if err != nil {
		return jvNull(), err
	}
	fitSum := map[string]float64{}
	fitN := map[string]int{}
	bestFit := map[string]float64{}
	for sRows.Next() {
		var pid, sid string
		var watched bool
		var fit sql.NullFloat64
		if err := sRows.Scan(&pid, &sid, &watched, &fit); err != nil {
			sRows.Close()
			return jvNull(), err
		}
		p := index[pid]
		if p == nil {
			continue
		}
		if watched {
			p.plays++
		}
		if fit.Valid {
			fitSum[pid] += fit.Float64
			fitN[pid]++
			if !watched && !excluded[sid] {
				if b, ok := bestFit[pid]; !ok || fit.Float64 > b {
					bestFit[pid], p.next = fit.Float64, sid
				}
			}
		}
	}
	sRows.Close()
	if err := sRows.Err(); err != nil {
		return jvNull(), err
	}
	for _, p := range points {
		if n := fitN[p.id]; n > 0 {
			p.fit, p.hasFit = fitSum[p.id]/float64(n), true
		}
	}
	type groupRow struct {
		id                      int
		name, wordsJSON, mixRaw string
		watched                 int
		cx, cy, fitSum          float64
		fitN                    int
		members                 []*perfMapPoint
	}
	var groups []*groupRow
	byID := map[int]*groupRow{}
	gRows, err := db.Query(`SELECT group_id, name, words_json, mix_json FROM performer_map_group ORDER BY group_id`)
	if err != nil {
		return jvNull(), err
	}
	for gRows.Next() {
		g := &groupRow{}
		if err := gRows.Scan(&g.id, &g.name, &g.wordsJSON, &g.mixRaw); err != nil {
			gRows.Close()
			return jvNull(), err
		}
		groups = append(groups, g)
		byID[g.id] = g
	}
	gRows.Close()
	watchedTotal := 0
	for _, p := range points {
		if p.plays > 0 {
			watchedTotal++
		}
		g := byID[p.group]
		if g == nil {
			continue
		}
		g.members = append(g.members, p)
		g.cx += p.x
		g.cy += p.y
		if p.plays > 0 {
			g.watched++
		}
		if p.hasFit {
			g.fitSum += p.fit
			g.fitN++
		}
	}
	groupList := jvArr()
	for _, g := range groups {
		if len(g.members) == 0 {
			continue
		}
		g.cx /= float64(len(g.members))
		g.cy /= float64(len(g.members))
		var known, fresh []*perfMapPoint
		for _, p := range g.members {
			if p.plays > 0 {
				known = append(known, p)
			} else if p.hasFit && p.next != "" {
				fresh = append(fresh, p)
			}
		}
		sort.SliceStable(known, func(a, b int) bool { return known[a].plays > known[b].plays })
		mean := 0.0
		if g.fitN > 0 {
			mean = g.fitSum / float64(g.fitN)
		}
		rank := map[string]float64{}
		for _, p := range fresh {
			rank[p.id] = perfShrunkFit(fitSum[p.id], fitN[p.id], mean)
		}
		sort.SliceStable(fresh, func(a, b int) bool {
			if rank[fresh[a].id] != rank[fresh[b].id] {
				return rank[fresh[a].id] > rank[fresh[b].id]
			}
			return fresh[a].id < fresh[b].id
		})
		known = known[:min(perfMapKnown, len(known))]
		fresh = fresh[:min(perfMapExplore, len(fresh))]
		knownIDs, freshIDs, freshScenes := jvArr(), jvArr(), jvArr()
		for _, p := range known {
			knownIDs.arr = append(knownIDs.arr, jvStr(p.id))
		}
		for _, p := range fresh {
			freshIDs.arr = append(freshIDs.arr, jvStr(p.id))
			freshScenes.arr = append(freshScenes.arr, jvStr(p.next))
		}
		var words []string
		_ = json.Unmarshal([]byte(g.wordsJSON), &words)
		wordList := jvArr()
		for _, w := range words {
			wordList.arr = append(wordList.arr, jvStr(w))
		}
		var mix map[string][][2]any
		_ = json.Unmarshal([]byte(g.mixRaw), &mix)
		kinds := make([]string, 0, len(mix))
		for k := range mix {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		mixList := jvArr()
		for _, k := range kinds {
			values := jvArr()
			for _, v := range mix[k] {
				word, _ := v[0].(string)
				share, _ := v[1].(float64)
				values.arr = append(values.arr, jvObj(jvKey("word", jvStr(word)), jvKey("share", jvFloat(share))))
			}
			mixList.arr = append(mixList.arr, jvObj(jvKey("kind", jvStr(k)), jvKey("values", values)))
		}
		fit := jvNull()
		if g.fitN > 0 {
			fit = jvFloat(math.Round(g.fitSum/float64(g.fitN)*1000) / 1000)
		}
		groupList.arr = append(groupList.arr, jvObj(
			jvKey("id", jvInt(int64(g.id))),
			jvKey("name", jvStr(g.name)),
			jvKey("words", wordList),
			jvKey("mix", mixList),
			jvKey("scene_count", jvInt(int64(len(g.members)))),
			jvKey("watched", jvInt(int64(g.watched))),
			jvKey("fit", fit),
			jvKey("cx", jvFloat(math.Round(g.cx*100)/100)),
			jvKey("cy", jvFloat(math.Round(g.cy*100)/100)),
			jvKey("known", knownIDs),
			jvKey("explore", freshIDs),
			jvKey("explore_scenes", freshScenes),
		))
	}
	// Performers as parallel arrays, under the taste map's key names so the
	// same canvas draws them ("scenes" are performers here, "island" a group).
	idArr, nameArr, xArr, yArr, groupArr, watchedArr := jvArr(), jvArr(), jvArr(), jvArr(), jvArr(), jvArr()
	for _, p := range points {
		idArr.arr = append(idArr.arr, jvStr(p.id))
		nameArr.arr = append(nameArr.arr, jvStr(p.name))
		xArr.arr = append(xArr.arr, jvFloat(p.x))
		yArr.arr = append(yArr.arr, jvFloat(p.y))
		groupArr.arr = append(groupArr.arr, jvInt(int64(p.group)))
		w := int64(0)
		if p.plays > 0 {
			w = 1
		}
		watchedArr.arr = append(watchedArr.arr, jvInt(w))
	}
	return jvObj(
		jvKey("ready", jvBool(true)),
		jvKey("built_at_ms", jvInt(builtAt)),
		jvKey("scene_count", jvInt(int64(len(points)))),
		jvKey("watched_count", jvInt(int64(watchedTotal))),
		jvKey("islands", groupList),
		jvKey("scenes", jvObj(
			jvKey("id", idArr), jvKey("name", nameArr), jvKey("x", xArr), jvKey("y", yArr),
			jvKey("island", groupArr), jvKey("watched", watchedArr),
		)),
	), nil
}

// perfShrunkFit is a performer's mean scene fit pulled toward her group's
// mean by perfMapFitPrior pretend scenes.
func perfShrunkFit(sum float64, n int, mean float64) float64 {
	return (sum + perfMapFitPrior*mean) / (float64(n) + perfMapFitPrior)
}
