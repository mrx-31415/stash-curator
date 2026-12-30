// Performer spread on the taste map: how far apart a performer's scenes sit,
// against scenes picked at random from the whole library. A versatile
// performer's scenes scatter over many islands; a focused one's gather on
// one (her niche, or one studio's way of tagging).
package main

import (
	"math"
	"sort"
)

const (
	tasteSpreadMinScenes = 10 // fewer placed scenes say too little
	tasteSpreadListed    = 25 // performers per list
)

type tasteSpreadRow struct {
	id, name  string
	members   []int
	spread    float64 // RMS distance from her centre / the library's (1 = as scattered as the library)
	islands   float64 // effective number of islands (exp of the entropy), open sea left out
	topIsland int
	topShare  float64
}

// tasteMapSpread lists the most spread-out and most focused performers with
// at least tasteSpreadMinScenes scenes on the map.
func tasteMapSpread(db dbx, scenes []tasteMapScene) (jVal, error) {
	index := make(map[string]int, len(scenes))
	var mx, my float64
	for k, s := range scenes {
		index[s.id] = k
		mx += s.x
		my += s.y
	}
	empty := jvObj(jvKey("spread", jvArr()), jvKey("focused", jvArr()))
	if len(scenes) < 2 {
		return empty, nil
	}
	mx, my = mx/float64(len(scenes)), my/float64(len(scenes))
	library := 0.0
	for _, s := range scenes {
		library += (s.x-mx)*(s.x-mx) + (s.y-my)*(s.y-my)
	}
	library = math.Sqrt(library / float64(len(scenes)))
	if library == 0 {
		return empty, nil
	}
	rows, err := db.Query(`SELECT sp.performer_id, coalesce(p.name, ''), sp.scene_id FROM scene_performer sp
JOIN source_performer p ON p.performer_id = sp.performer_id
JOIN taste_island_scene t ON t.scene_id = sp.scene_id
ORDER BY sp.performer_id, sp.scene_id`)
	if err != nil {
		return jvNull(), err
	}
	byID := map[string]*tasteSpreadRow{}
	var order []*tasteSpreadRow
	for rows.Next() {
		var id, name, sceneID string
		if err := rows.Scan(&id, &name, &sceneID); err != nil {
			rows.Close()
			return jvNull(), err
		}
		k, ok := index[sceneID]
		if !ok {
			continue
		}
		r := byID[id]
		if r == nil {
			r = &tasteSpreadRow{id: id, name: name}
			byID[id] = r
			order = append(order, r)
		}
		r.members = append(r.members, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	var ranked []*tasteSpreadRow
	for _, r := range order {
		if len(r.members) < tasteSpreadMinScenes {
			continue
		}
		var cx, cy float64
		count := map[int]int{}
		on := 0
		for _, k := range r.members {
			cx += scenes[k].x
			cy += scenes[k].y
			if scenes[k].island >= 0 {
				count[scenes[k].island]++
				on++
			}
		}
		n := float64(len(r.members))
		cx, cy = cx/n, cy/n
		sq := 0.0
		for _, k := range r.members {
			sq += (scenes[k].x-cx)*(scenes[k].x-cx) + (scenes[k].y-cy)*(scenes[k].y-cy)
		}
		r.spread = math.Sqrt(sq/n) / library
		r.topIsland = -1
		entropy := 0.0
		islands := make([]int, 0, len(count))
		for island := range count {
			islands = append(islands, island)
		}
		sort.Ints(islands)
		for _, island := range islands {
			c := count[island]
			share := float64(c) / float64(on)
			entropy -= share * math.Log(share)
			if c > count[r.topIsland] || (c == count[r.topIsland] && island < r.topIsland) {
				r.topIsland = island
			}
		}
		if on > 0 {
			r.islands = math.Exp(entropy)
			r.topShare = float64(count[r.topIsland]) / float64(on)
		}
		ranked = append(ranked, r)
	}
	sort.Slice(ranked, func(a, b int) bool {
		if ranked[a].spread != ranked[b].spread {
			return ranked[a].spread > ranked[b].spread
		}
		return ranked[a].id < ranked[b].id
	})
	list := func(rs []*tasteSpreadRow) jVal {
		out := jvArr()
		for _, r := range rs {
			members := jvArr()
			for _, k := range r.members {
				members.arr = append(members.arr, jvInt(int64(k)))
			}
			out.arr = append(out.arr, jvObj(
				jvKey("performer_id", jvStr(r.id)),
				jvKey("name", jvStr(r.name)),
				jvKey("scenes", members),
				jvKey("spread", jvFloat(math.Round(r.spread*100)/100)),
				jvKey("islands", jvFloat(math.Round(r.islands*10)/10)),
				jvKey("top_island", jvInt(int64(r.topIsland))),
				jvKey("top_share", jvFloat(math.Round(r.topShare*100)/100)),
			))
		}
		return out
	}
	listed := min(tasteSpreadListed, len(ranked)/2)
	focused := make([]*tasteSpreadRow, 0, listed)
	for k := len(ranked) - 1; k >= len(ranked)-listed; k-- {
		focused = append(focused, ranked[k])
	}
	return jvObj(
		jvKey("spread", list(ranked[:listed])),
		jvKey("focused", list(focused)),
		jvKey("min_scenes", jvInt(tasteSpreadMinScenes)),
	), nil
}
