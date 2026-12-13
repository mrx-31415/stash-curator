// Taste map islands: groups of alike scenes and a 2-D map of the library.
//
// A scene is described by its descriptive tags (what the scene is about:
// themes, roles, locations, clothing; not acts, finishers, shot types or how
// performers look), weighted by rarity, with partial credit for related tags
// (tags whose scenes overlap most) and hints from its studio's typical tags
// and from the tags of scenes whose descriptions read alike. Islands are
// Louvain communities of the nearest-neighbour graph of well-tagged scenes;
// thinly tagged scenes are placed afterwards beside the well-tagged scenes
// they resemble. The layout is a Barnes-Hut t-SNE of the well-tagged scenes.
//
// Islands depend on the library only (never on plays), so the build is keyed
// by an input fingerprint and skipped while tags, studios and descriptions
// are unchanged.
package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// tasteIslandVersion is part of the input fingerprint: bump it when the
// algorithm or its settings change so the next model update rebuilds islands.
const tasteIslandVersion = 15

const (
	islandGroundShare       = 0.20 // tags on more than this share of scenes describe nothing
	islandMinTagShare       = 0.00125
	islandMinTagFloor       = 5
	islandRichTags          = 3  // scenes with this many tags seed islands
	islandGraphK            = 15 // neighbours in the island graph
	islandLayoutK           = 90 // neighbours for the layout
	islandPerplexity        = 30
	islandResolution        = 3.0
	islandMinSize           = 30
	islandTunedScenes       = 14000
	islandResolutionFloor   = 0.5
	islandMinSizeFloor      = 10
	islandMapNeighbourCount = 15   // a scene's nearest scenes on the map
	islandMapKeep           = 0.3  // share of them on its island to keep it
	islandMapJoin           = 0.35 // share on another island to join that one
	islandOnePerformer      = 0.4  // an island this much one performer is dissolved
	islandTagAgree          = 0.8  // share of a sea scene's most alike scenes on one island to join it
)

const (
	islandStudioWeight  = 0
	islandTextWeight    = 0.2
	islandRelatedTags   = 10
	islandRelatedFloor  = 0.05
	islandStudioScenes  = 5
	islandTextNeighbors = 15
	islandTextMinDF     = 5
	islandTextMaxDF     = 0.1
	islandTextMaxTerms  = 30000
	islandTextMinChars  = 40
	islandThinMinVote   = 0.5
	islandThinMinSim    = 0.3
	islandNameShare     = 0.2
	islandNameLoose     = 0.1
	islandNameTags      = 5
	// Standout tags shown with an island: on at least this share of its
	// scenes, this much more common than in the library, at most this many.
	islandStandoutShare = 0.25
	islandStandoutLift  = 1.5
	islandStandoutGain  = 0.1
	islandStandoutTags  = 6
	// Two tags read as "A & B" only when this share of the rarer one's
	// scenes on the island carry both; otherwise "A or B".
	islandNameTogether = 0.33
	// Two tags tagged together on this share of the rarer one's scenes in
	// the library are related, so "A or B" still reads as one theme.
	islandRelatedTogether = 0.35
	islandTogether        = 0.7 // tags that come as a pair this often say the same thing
	islandTrim            = 0.01
)

// How much each tag kind (tagkinds.go) counts on the map. Acts, technical
// and ignored tags do not count: they say what happens or how it is filmed,
// not what a scene is about. Clothing and performer looks count lightly: a
// massage in leggings is a massage, but a MILF teacher scene is not quite a
// young student one.
var islandKindWeight = map[string]float32{
	tagKindTheme:    1,
	tagKindClothing: 0.6,
	tagKindLook:     0.4,
}

type islandInput struct {
	sceneIDs    []string
	details     []string
	studios     []string
	tags        [][]string // content tags set on the scene itself, sorted
	performers  [][]string
	tagName     map[string]string
	parents     map[string][]string
	category    map[string]string // StashDB category name of the tag itself
	kind        map[string]string // tag kind (tagkinds.go); missing = theme
	fingerprint string
}

func loadIslandInput(db dbx) (*islandInput, error) {
	configVersion, err := effectiveTagRoleConfigVersion(db)
	if err != nil || configVersion == "" {
		return nil, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "v%d\x00", tasteIslandVersion)
	in := &islandInput{tagName: map[string]string{}, parents: map[string][]string{}, category: map[string]string{}, kind: map[string]string{}}
	index := map[string]int{}
	rows, err := db.Query(`SELECT scene_id, coalesce(details, ''), coalesce(studio_id, '') FROM source_scene ORDER BY scene_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, details, studio string
		if err := rows.Scan(&id, &details, &studio); err != nil {
			rows.Close()
			return nil, err
		}
		index[id] = len(in.sceneIDs)
		in.sceneIDs = append(in.sceneIDs, id)
		in.details = append(in.details, details)
		in.studios = append(in.studios, studio)
		fmt.Fprintf(h, "s%s\x00%s\x00%s\x00", id, studio, details)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	in.tags = make([][]string, len(in.sceneIDs))
	kinds, err := resolveTagKinds(db)
	if err != nil {
		return nil, err
	}
	for tagID, k := range kinds {
		in.kind[tagID] = k.kind
	}
	rows, err = db.Query(`
SELECT st.scene_id, st.tag_id
FROM scene_tag st
WHERE st.provenance = 'scene'
ORDER BY st.scene_id, st.tag_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var sceneID, tagID string
		if err := rows.Scan(&sceneID, &tagID); err != nil {
			rows.Close()
			return nil, err
		}
		k, ok := index[sceneID]
		if !ok || islandKindWeight[in.kindOf(tagID)] <= 0 {
			continue
		}
		in.tags[k] = append(in.tags[k], tagID)
		fmt.Fprintf(h, "t%s\x00%s\x00%s\x00", sceneID, tagID, in.kindOf(tagID))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	in.performers = make([][]string, len(in.sceneIDs))
	for _, q := range []struct {
		sql  string
		into func(a, b string)
	}{
		{`SELECT scene_id, performer_id FROM scene_performer ORDER BY scene_id, performer_id`, func(a, b string) {
			if k, ok := index[a]; ok {
				in.performers[k] = append(in.performers[k], b)
			}
		}},
		{`SELECT tag_id, name FROM source_tag ORDER BY tag_id`, func(a, b string) { in.tagName[a] = b }},
		{`SELECT tag_id, parent_tag_id FROM tag_parent ORDER BY tag_id, parent_tag_id`, func(a, b string) { in.parents[a] = append(in.parents[a], b) }},
		{`SELECT m.local_tag_id, c.name
FROM tag_taxonomy_match m
JOIN taxonomy_category c ON c.snapshot_id = m.snapshot_id AND c.category_id = m.external_category_id
WHERE m.snapshot_id = (SELECT value FROM application_meta WHERE key = 'taxonomy_snapshot_id')
ORDER BY m.local_tag_id`, func(a, b string) { in.category[a] = b }},
	} {
		rows, err := db.Query(q.sql)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a, b string
			if err := rows.Scan(&a, &b); err != nil {
				rows.Close()
				return nil, err
			}
			q.into(a, b)
			fmt.Fprintf(h, "r%s\x00%s\x00", a, b)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	in.fingerprint = hex.EncodeToString(h.Sum(nil))[:32]
	return in, nil
}

// islandResult is one build: per placed scene its island (-1 = open sea) and
// map position, and per island its name and naming tags.
type islandResult struct {
	sceneIDs []string
	island   []int
	seeded   []bool // well-tagged: helped form the islands
	x, y     []float64
	islands  []islandInfo
}

type islandInfo struct {
	name    string
	nameIDs []string // the tags the name was chosen from
	// What sets the island apart: tags clearly more common on it than in
	// the library, of any kind, with both shares.
	tagIDs    []string
	tags      []string
	shares    []float64
	libShares []float64
	size      int
}

// ancestors returns every parent tag above tagID, nearest first.
func (in *islandInput) ancestors(tagID string) []string {
	var out []string
	seen := map[string]bool{tagID: true}
	queue := []string{tagID}
	for len(queue) > 0 {
		t := queue[0]
		queue = queue[1:]
		for _, p := range in.parents[t] {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
				queue = append(queue, p)
			}
		}
	}
	return out
}

// categoryOf is the tag's StashDB category, or its nearest parent's.
func (in *islandInput) categoryOf(tagID string) string {
	if c, ok := in.category[tagID]; ok {
		return c
	}
	for _, a := range in.ancestors(tagID) {
		if c, ok := in.category[a]; ok {
			return c
		}
	}
	return ""
}

// kindOf is the tag's kind; tags without one (tests) are themes.
func (in *islandInput) kindOf(tagID string) string {
	if k := in.kind[tagID]; k != "" {
		return k
	}
	return tagKindTheme
}

var islandWord = regexp.MustCompile(`[a-zA-Z]{3,}`)

type islandRow struct {
	idx []int32
	val []float32
}

func normalizeDense(v []float32) {
	s := 0.0
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	if s <= 0 {
		return
	}
	n := float32(1 / math.Sqrt(s))
	for k := range v {
		v[k] *= n
	}
}

// islandVectors are the scene theme vectors the islands are built from: per
// placed scene (index into the input) its unit vector over the kept tags.
type islandVectors struct {
	placed  []int
	tagsets [][]int32
	keep    []string
	d       int
	X       []float32
}

// sceneThemeVectors describes each scene by its descriptive tags, with
// related-tag credit and studio and description hints. Nil when nothing is
// tagged.
func sceneThemeVectors(in *islandInput, threads int, weights map[string]float32) *islandVectors {
	n0 := len(in.sceneIDs)
	count := map[string]int{}
	for _, ts := range in.tags {
		for _, t := range ts {
			count[t]++
		}
	}
	minCount := max(islandMinTagFloor, int(math.Round(float64(n0)*islandMinTagShare)))
	var keep []string
	for t, c := range count {
		if c >= minCount && float64(c)/float64(n0) <= islandGroundShare && weights[in.kindOf(t)] > 0 {
			keep = append(keep, t)
		}
	}
	sort.Strings(keep)
	d := len(keep)
	col := make(map[string]int32, d)
	idf := make([]float32, d)
	for j, t := range keep {
		col[t] = int32(j)
		idf[j] = float32(math.Log(float64(n0)/float64(count[t]))) * weights[in.kindOf(t)]
	}
	studioScenes := map[string]int{}
	for _, s := range in.studios {
		if s != "" {
			studioScenes[s]++
		}
	}
	// Placed: scenes with a kept tag, a known studio or a real description.
	var placed []int
	var tagsets [][]int32
	for i := range in.sceneIDs {
		var ts []int32
		for _, t := range in.tags[i] {
			if j, ok := col[t]; ok {
				ts = append(ts, j)
			}
		}
		if len(ts) > 0 || studioScenes[in.studios[i]] >= islandStudioScenes || len(strings.TrimSpace(in.details[i])) > islandTextMinChars {
			placed = append(placed, i)
			tagsets = append(tagsets, ts)
		}
	}
	n := len(placed)
	if n == 0 || d == 0 {
		return nil
	}
	// Tag vectors: rarity-weighted, unit length.
	xt := make([]islandRow, n)
	for k, ts := range tagsets {
		r := islandRow{idx: ts, val: make([]float32, len(ts))}
		s := 0.0
		for a, j := range ts {
			r.val[a] = idf[j]
			s += float64(idf[j]) * float64(idf[j])
		}
		if s > 0 {
			for a := range r.val {
				r.val[a] /= float32(math.Sqrt(s))
			}
		}
		xt[k] = r
	}
	// Studio profiles: the mean tag vector of the studio's tagged scenes.
	studioSum := map[string][]float32{}
	studioN := map[string]int{}
	for k, i := range placed {
		s := in.studios[i]
		if s == "" || studioScenes[s] < islandStudioScenes || len(tagsets[k]) == 0 {
			continue
		}
		if studioSum[s] == nil {
			studioSum[s] = make([]float32, d)
		}
		for a, j := range xt[k].idx {
			studioSum[s][j] += xt[k].val[a]
		}
		studioN[s]++
	}
	for s, v := range studioSum {
		if studioN[s] < islandStudioScenes {
			delete(studioSum, s)
			continue
		}
		normalizeDense(v)
	}
	text := islandTextHints(in, placed, tagsets, xt, d, threads)
	// Related tags share credit: each tag passes its weight to the tags whose
	// scenes overlap most with its own (cosine over scenes), top 10 each.
	tagCount := make([]float64, d)
	co := make([]float64, d*d)
	for _, ts := range tagsets {
		for a, j := range ts {
			tagCount[j]++
			for _, l := range ts[a+1:] {
				co[int(j)*d+int(l)]++
				co[int(l)*d+int(j)]++
			}
		}
	}
	type rel struct {
		to int32
		w  float32
	}
	related := make([][]rel, d)
	row := make([]float64, d)
	for j := 0; j < d; j++ {
		for l := 0; l < d; l++ {
			row[l] = 0
			if l != j && tagCount[j] > 0 && tagCount[l] > 0 {
				row[l] = co[j*d+l] / math.Sqrt(tagCount[j]*tagCount[l])
			}
		}
		sorted := append([]float64(nil), row...)
		sort.Float64s(sorted)
		cut := islandRelatedFloor
		if d >= islandRelatedTags && sorted[d-islandRelatedTags] > cut {
			cut = sorted[d-islandRelatedTags]
		}
		for l := 0; l < d; l++ {
			if row[l] >= cut && row[l] > 0 {
				related[j] = append(related[j], rel{int32(l), float32(row[l])})
			}
		}
	}
	// Scene vectors: tags + related credit, then studio and text hints.
	X := make([]float32, n*d)
	tmp := make([]float32, d)
	for k := 0; k < n; k++ {
		for j := range tmp {
			tmp[j] = 0
		}
		for a, j := range xt[k].idx {
			w := xt[k].val[a]
			tmp[j] += w
			for _, r := range related[j] {
				tmp[r.to] += w * r.w
			}
		}
		normalizeDense(tmp)
		v := X[k*d : (k+1)*d]
		copy(v, tmp)
		if p := studioSum[in.studios[placed[k]]]; p != nil {
			for j := range v {
				v[j] += islandStudioWeight * p[j]
			}
		}
		if p := text[k]; p != nil {
			for j := range v {
				v[j] += islandTextWeight * p[j]
			}
		}
		normalizeDense(v)
	}
	return &islandVectors{placed: placed, tagsets: tagsets, keep: keep, d: d, X: X}
}

func buildTasteIslands(in *islandInput, threads int) *islandResult {
	vs := sceneThemeVectors(in, threads, islandKindWeight)
	if vs == nil {
		return &islandResult{}
	}
	placed, tagsets, keep, d, X := vs.placed, vs.tagsets, vs.keep, vs.d, vs.X
	n := len(placed)
	var rich, thin []int
	for k, ts := range tagsets {
		// A look counts as half a tag towards being well tagged.
		about := 0.0
		for _, j := range ts {
			if in.kindOf(keep[j]) == tagKindLook {
				about += 0.5
			} else {
				about++
			}
		}
		if about >= islandRichTags {
			rich = append(rich, k)
		} else {
			thin = append(thin, k)
		}
	}
	res := &islandResult{}
	m := len(rich)
	if m < 2*islandMinSizeFloor {
		return res
	}
	dense := make([]float32, m*d)
	for a, k := range rich {
		copy(dense[a*d:(a+1)*d], X[k*d:(k+1)*d])
	}
	sp := denseToSparse(dense, m, d, islandTrim)
	K := min(islandLayoutK, m-1)
	nbr, sim := islandKNN(dense, sp, m, d, K, threads)
	labRich := islandLouvain(nbr, sim, m, K, min(islandGraphK, K))
	Y := islandTSNE(dense, m, d, nbr, sim, K, threads)
	grouped := labRich
	labRich = islandsOnTheMap(Y, labRich, m)
	labRich = islandsByTags(Y, grouped, labRich, nbr, sim, m, K, min(islandGraphK, K))
	// An island that is mostly one performer is about that person, not a
	// theme: one performer's site often tags every scene the same way.
	perf := make([][]string, m)
	for a, k := range rich {
		perf[a] = in.performers[placed[k]]
	}
	labRich = rankIslands(islandWithoutOnePerformer(labRich, perf), 1)
	// Thin scenes: beside the well-tagged scenes they resemble most, and on
	// their island only when most of those agree and are close enough.
	labels := make([]int, n)
	px := make([]float64, n)
	py := make([]float64, n)
	for a, k := range rich {
		labels[k] = labRich[a]
		px[k], py[k] = Y[2*a], Y[2*a+1]
	}
	// Column index of the well-tagged rows: a thin row only touches the
	// columns it has.
	type entry struct {
		row int32
		v   float32
	}
	cols := make([][]entry, d)
	for a, r := range sp {
		for b, j := range r.idx {
			cols[j] = append(cols[j], entry{int32(a), r.val[b]})
		}
	}
	thinIdx := parallelChunks(len(thin), threads, func(start, end int) [][3]float64 {
		out := make([][3]float64, 0, end-start)
		sims := make([]float32, m)
		for t := start; t < end; t++ {
			k := thin[t]
			for a := range sims {
				sims[a] = 0
			}
			for j, v := range X[k*d : (k+1)*d] {
				if v <= islandTrim && v >= -islandTrim {
					continue
				}
				for _, e := range cols[j] {
					sims[e.row] += v * e.v
				}
			}
			top := topK(sims, islandGraphK, -1)
			wsum, x, y, msum := 0.0, 0.0, 0.0, 0.0
			votes := map[int]float64{}
			for _, a := range top {
				w := math.Max(float64(sims[a]), 1e-6)
				wsum += w
				msum += float64(sims[a])
				x += w * Y[2*a]
				y += w * Y[2*a+1]
				votes[labRich[a]] += w
			}
			best, bestW := -1, -1.0
			for c, w := range votes {
				if w > bestW || (w == bestW && c < best) {
					best, bestW = c, w
				}
			}
			label := -1
			if best >= 0 && bestW/wsum >= islandThinMinVote && msum/float64(len(top)) >= islandThinMinSim {
				label = best
				// On its island: placed among that island's neighbours only,
				// not between two areas.
				x, y, wsum = 0, 0, 0
				for _, a := range top {
					if labRich[a] == label {
						w := math.Max(float64(sims[a]), 1e-6)
						wsum += w
						x += w * Y[2*a]
						y += w * Y[2*a+1]
					}
				}
			}
			jr := rand.New(rand.NewSource(int64(k)))
			out = append(out, [3]float64{x/wsum + jr.NormFloat64()*0.25, y/wsum + jr.NormFloat64()*0.25, float64(label)})
		}
		return out
	})
	for t, k := range thin {
		px[k], py[k], labels[k] = thinIdx[t][0], thinIdx[t][1], int(thinIdx[t][2])
	}
	res.sceneIDs = make([]string, n)
	for k, i := range placed {
		res.sceneIDs[k] = in.sceneIDs[i]
	}
	res.island, res.x, res.y = labels, px, py
	res.seeded = make([]bool, n)
	for _, k := range rich {
		res.seeded[k] = true
	}
	res.islands = nameIslands(in, keep, tagsets, labels)
	return res
}

// denseToSparse keeps entries above trim: values under 0.01 hold about
// 0.1% of a row's weight but half its entries.
func denseToSparse(dense []float32, m, d int, trim float32) []islandRow {
	out := make([]islandRow, m)
	for i := 0; i < m; i++ {
		var r islandRow
		for j, v := range dense[i*d : (i+1)*d] {
			if v > trim || v < -trim {
				r.idx = append(r.idx, int32(j))
				r.val = append(r.val, v)
			}
		}
		out[i] = r
	}
	return out
}

// topK returns the indices of the k largest values (ties: lower index
// first), skipping index skip.
func topK(vals []float32, k, skip int) []int {
	idx := make([]int, 0, k+1)
	for i, v := range vals {
		if i == skip {
			continue
		}
		if len(idx) == k && !(v > vals[idx[k-1]]) {
			continue
		}
		p := len(idx)
		if p < k {
			idx = append(idx, i)
		} else {
			p = k - 1
		}
		for p > 0 && v > vals[idx[p-1]] {
			idx[p] = idx[p-1]
			p--
		}
		idx[p] = i
	}
	return idx
}

// islandTextHints gives each placed scene the tags of the tagged scenes
// whose descriptions read most alike (tf-idf over description words).
func islandTextHints(in *islandInput, placed []int, tagsets [][]int32, xt []islandRow, d, threads int) [][]float32 {
	n := len(placed)
	docs := make([]map[string]int, n)
	df := map[string]int{}
	total := map[string]int{}
	for k, i := range placed {
		words := map[string]int{}
		for _, w := range islandWord.FindAllString(in.details[i], -1) {
			words[strings.ToLower(w)]++
		}
		for w, c := range words {
			df[w]++
			total[w] += c
		}
		docs[k] = words
	}
	var vocab []string
	for w, c := range df {
		if c >= islandTextMinDF && float64(c)/float64(n) <= islandTextMaxDF {
			vocab = append(vocab, w)
		}
	}
	sort.Slice(vocab, func(a, b int) bool {
		if total[vocab[a]] != total[vocab[b]] {
			return total[vocab[a]] > total[vocab[b]]
		}
		return vocab[a] < vocab[b]
	})
	if len(vocab) > islandTextMaxTerms {
		vocab = vocab[:islandTextMaxTerms]
	}
	term := make(map[string]int32, len(vocab))
	sort.Strings(vocab)
	for j, w := range vocab {
		term[w] = int32(j)
	}
	rows := make([]islandRow, n)
	for k, words := range docs {
		var r islandRow
		for w, c := range words {
			j, ok := term[w]
			if !ok {
				continue
			}
			r.idx = append(r.idx, j)
			r.val = append(r.val, float32((1+math.Log(float64(c)))*(math.Log(float64(1+n)/float64(1+df[w]))+1)))
		}
		sortSparse(&r)
		s := 0.0
		for _, v := range r.val {
			s += float64(v) * float64(v)
		}
		for a := range r.val {
			r.val[a] /= float32(math.Sqrt(s))
		}
		rows[k] = r
	}
	// Inverted index over tagged scenes.
	var tagged []int
	for k := range placed {
		if len(tagsets[k]) > 0 {
			tagged = append(tagged, k)
		}
	}
	type posting struct {
		doc int32
		w   float32
	}
	postings := make([][]posting, len(vocab))
	for a, k := range tagged {
		for b, j := range rows[k].idx {
			postings[j] = append(postings[j], posting{int32(a), rows[k].val[b]})
		}
	}
	taggedPos := make([]int, n)
	for k := range taggedPos {
		taggedPos[k] = -1
	}
	for a, k := range tagged {
		taggedPos[k] = a
	}
	return parallelChunks(n, threads, func(start, end int) [][]float32 {
		out := make([][]float32, 0, end-start)
		acc := make([]float32, len(tagged))
		for k := start; k < end; k++ {
			for a := range acc {
				acc[a] = 0
			}
			for b, j := range rows[k].idx {
				w := rows[k].val[b]
				for _, p := range postings[j] {
					acc[p.doc] += w * p.w
				}
			}
			if self := taggedPos[k]; self >= 0 {
				acc[self] = 0
			}
			vals := acc
			top := topK(vals, islandTextNeighbors, -1)
			wsum := 0.0
			for _, a := range top {
				wsum += float64(vals[a])
			}
			if wsum <= 0.05 {
				out = append(out, nil)
				continue
			}
			v := make([]float32, d)
			for _, a := range top {
				w := vals[a]
				r := xt[tagged[a]]
				for b, j := range r.idx {
					v[j] += w * r.val[b]
				}
			}
			normalizeDense(v)
			out = append(out, v)
		}
		return out
	})
}

func sortSparse(r *islandRow) {
	order := make([]int, len(r.idx))
	for k := range order {
		order[k] = k
	}
	sort.Slice(order, func(a, b int) bool { return r.idx[order[a]] < r.idx[order[b]] })
	idx := make([]int32, len(order))
	val := make([]float32, len(order))
	for k, o := range order {
		idx[k], val[k] = r.idx[o], r.val[o]
	}
	r.idx, r.val = idx, val
}

// nameIslands names each island by its most distinctive tags: tags common
// on the island (a fifth of its scenes) and rare in the library, discounted
// when they stand out on many islands at once. The name leads with what the
// island is about (themes, roles, places) before how it looks (clothing,
// age), skips a tag that nearly always comes with one already chosen, and
// takes a third tag when two islands would share a name.
func nameIslands(in *islandInput, keep []string, tagsets [][]int32, labels []int) []islandInfo {
	d := len(keep)
	nI := 0
	for _, c := range labels {
		nI = max(nI, c+1)
	}
	if nI == 0 {
		return nil
	}
	libCount := make([]float64, d)
	tagged := 0.0
	share := make([][]float64, nI)
	size := make([]int, nI)
	for c := range share {
		share[c] = make([]float64, d)
	}
	pair := map[[2]int32]int{}
	for k, ts := range tagsets {
		if len(ts) > 0 {
			tagged++
		}
		for a, j := range ts {
			libCount[j]++
			for _, l := range ts[a+1:] {
				pair[[2]int32{j, l}]++
			}
		}
		if c := labels[k]; c >= 0 {
			size[c]++
			for _, j := range ts {
				share[c][j]++
			}
		}
	}
	prominent := make([]float64, d)
	for c := 0; c < nI; c++ {
		for j := range share[c] {
			share[c][j] /= math.Max(1, float64(size[c]))
			if share[c][j] >= islandNameShare {
				prominent[j]++
			}
		}
	}
	islandIDF := make([]float64, d)
	lookIDF := make([]float64, d)
	ancestorsIn := make([]map[int]bool, d)
	col := map[string]int{}
	for j, t := range keep {
		col[t] = j
	}
	for j, t := range keep {
		libShare := libCount[j] / math.Max(1, tagged)
		islandIDF[j] = math.Log(float64(nI+1) / (1 + prominent[j]))
		ungrouped := len(in.parents[t]) == 0 && in.category[t] == ""
		if ungrouped && (libShare > islandGroundShare || islandIDF[j] < 1) {
			islandIDF[j] = 0
		}
		// Names say what an island is about; looks only nudge where scenes
		// sit, and name an island only when nothing else stands out.
		lookIDF[j] = islandIDF[j]
		if in.kindOf(t) == tagKindLook {
			islandIDF[j] = 0
		}
		ancestorsIn[j] = map[int]bool{}
		for _, a := range in.ancestors(t) {
			if l, ok := col[a]; ok {
				ancestorsIn[j][l] = true
			}
		}
	}
	pick := func(c int, minShare float64, islandIDF []float64) []int {
		lift := make([]float64, d)
		var cand []int
		for j := 0; j < d; j++ {
			if share[c][j] >= minShare && libCount[j] > 0 {
				lift[j] = share[c][j] / (libCount[j] / tagged) * islandIDF[j]
			}
			if lift[j] > 0 {
				cand = append(cand, j)
			}
		}
		sort.SliceStable(cand, func(a, b int) bool {
			if lift[cand[a]] != lift[cand[b]] {
				return lift[cand[a]] > lift[cand[b]]
			}
			return keep[cand[a]] < keep[cand[b]]
		})
		if len(cand) > 8 {
			cand = cand[:8]
		}
		// The specific tag wins over its own parent.
		var out []int
		for _, j := range cand {
			general := false
			for _, k := range cand {
				if k != j && ancestorsIn[k][j] {
					general = true
					break
				}
			}
			if !general {
				out = append(out, j)
			}
		}
		if len(out) > islandNameTags {
			out = out[:islandNameTags]
		}
		return out
	}
	together := func(a, b int) bool {
		x, y := int32(min(a, b)), int32(max(a, b))
		return float64(pair[[2]int32{x, y}])/math.Min(libCount[a], libCount[b]) > islandTogether
	}
	late := func(j int) bool {
		k := in.kindOf(keep[j])
		return k == tagKindClothing || in.categoryOf(keep[j]) == "Orientation"
	}
	clean := func(name string) string {
		if i := strings.Index(name, " ("); i > 0 && strings.HasSuffix(name, ")") {
			name = name[:i]
		}
		return strings.TrimSpace(name)
	}
	// together on island c: do a and b mostly sit on the same scenes there?
	togetherOn := func(c, a, b int) bool {
		var na, nb, both float64
		for k, ts := range tagsets {
			if labels[k] != c {
				continue
			}
			var ha, hb bool
			for _, j := range ts {
				ha = ha || int(j) == a
				hb = hb || int(j) == b
			}
			if ha {
				na++
			}
			if hb {
				nb++
			}
			if ha && hb {
				both++
			}
		}
		return both >= islandNameTogether*math.Min(na, nb)
	}
	// related: two tags share a theme. A common parent below the category
	// groups (Doctor, Roleplay; not Themes or Relations), a common word
	// (Step Daughter, Step Son), or often tagged together in the library.
	categoryNames := map[string]bool{}
	for _, cat := range in.category {
		categoryNames[strings.ToLower(cat)] = true
	}
	for cat := range tagKindDefaults.categories {
		categoryNames[strings.ToLower(cat)] = true
	}
	nameWords := func(t string) map[string]bool {
		out := map[string]bool{}
		for _, w := range strings.FieldsFunc(strings.ToLower(clean(in.tagName[t])), func(r rune) bool {
			return !unicode.IsLetter(r)
		}) {
			if len(w) >= 4 {
				out[w] = true
			}
		}
		return out
	}
	related := func(a, b int) bool {
		x, y := int32(min(a, b)), int32(max(a, b))
		if float64(pair[[2]int32{x, y}])/math.Max(1, math.Min(libCount[a], libCount[b])) >= islandRelatedTogether {
			return true
		}
		wa := nameWords(keep[a])
		for w := range nameWords(keep[b]) {
			if wa[w] {
				return true
			}
		}
		above := map[string]bool{}
		for _, p := range in.ancestors(keep[a]) {
			if !categoryNames[strings.ToLower(strings.TrimSpace(in.tagName[p]))] {
				above[p] = true
			}
		}
		for _, p := range in.ancestors(keep[b]) {
			if above[p] {
				return true
			}
		}
		return false
	}
	name := func(c int, tags []int, words int) string {
		order := make([]int, len(tags))
		for k := range order {
			order[k] = k
		}
		sort.SliceStable(order, func(a, b int) bool { return !late(tags[order[a]]) && late(tags[order[b]]) })
		var chosen []int
		for _, o := range order {
			j := tags[o]
			dup := false
			for _, u := range chosen {
				if together(tags[u], j) {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			chosen = append(chosen, o)
			if len(chosen) == words {
				break
			}
		}
		sort.Ints(chosen)
		var parts []string
		var partTags []int
		seen := map[string]bool{}
		for _, o := range chosen {
			w := clean(in.tagName[keep[tags[o]]])
			if w != "" && !seen[w] {
				seen[w] = true
				parts = append(parts, w)
				partTags = append(partTags, tags[o])
			}
		}
		// Two tags that split the island between them are one or the other,
		// when they share a theme; otherwise the island is its stronger half.
		if len(parts) == 2 && !togetherOn(c, partTags[0], partTags[1]) {
			if related(partTags[0], partTags[1]) {
				return parts[0] + " or " + parts[1]
			}
			if share[c][partTags[1]] > share[c][partTags[0]] {
				return parts[1]
			}
			return parts[0]
		}
		return strings.Join(parts, " & ")
	}
	out := make([]islandInfo, nI)
	for c := 0; c < nI; c++ {
		tags := pick(c, islandNameShare, islandIDF)
		if len(tags) < 2 {
			tags = pick(c, islandNameLoose, islandIDF)
		}
		if len(tags) == 0 {
			tags = pick(c, islandNameLoose, lookIDF)
		}
		info := islandInfo{size: size[c]}
		for _, j := range tags {
			info.nameIDs = append(info.nameIDs, keep[j])
		}
		info.name = name(c, tags, 2)
		var stand []int
		for j := 0; j < d; j++ {
			lib := libCount[j] / math.Max(1, tagged)
			if share[c][j] >= islandStandoutShare && share[c][j] >= islandStandoutLift*lib && share[c][j]-lib >= islandStandoutGain {
				stand = append(stand, j)
			}
		}
		sort.SliceStable(stand, func(a, b int) bool {
			ga := share[c][stand[a]] - libCount[stand[a]]/math.Max(1, tagged)
			gb := share[c][stand[b]] - libCount[stand[b]]/math.Max(1, tagged)
			if ga != gb {
				return ga > gb
			}
			return keep[stand[a]] < keep[stand[b]]
		})
		if len(stand) > islandStandoutTags {
			stand = stand[:islandStandoutTags]
		}
		for _, j := range stand {
			info.tagIDs = append(info.tagIDs, keep[j])
			info.tags = append(info.tags, in.tagName[keep[j]])
			info.shares = append(info.shares, share[c][j])
			info.libShares = append(info.libShares, libCount[j]/math.Max(1, tagged))
		}
		out[c] = info
	}
	// Names alike in any word order ("Oil & Massage", "Massage & Oil") count
	// as the same name.
	key := func(name string) string {
		parts := strings.Split(name, " & ")
		sort.Strings(parts)
		return strings.Join(parts, " & ")
	}
	// Clashing names take more words until they differ.
	for words := 3; words <= islandNameTags; words++ {
		used := map[string]int{}
		for _, info := range out {
			used[key(info.name)]++
		}
		clash := false
		for c := range out {
			if used[key(out[c].name)] > 1 {
				clash = true
				var tags []int
				for _, t := range out[c].nameIDs {
					tags = append(tags, col[t])
				}
				out[c].name = name(c, tags, words)
			}
		}
		if !clash {
			break
		}
	}
	// Islands with the same top tags: each adds the tag that sets it apart
	// most from its namesakes.
	same := map[string][]int{}
	for c, info := range out {
		same[key(info.name)] = append(same[key(info.name)], c)
	}
	for _, group := range same {
		if len(group) < 2 {
			continue
		}
		base := map[int]string{}
		for _, c := range group {
			var tags []int
			for _, t := range out[c].nameIDs {
				tags = append(tags, col[t])
			}
			base[c] = name(c, tags, 2)
		}
		for _, c := range group {
			// A tag that reads like a word already in the name adds nothing.
			words := map[string]bool{}
			for _, w := range strings.Split(base[c], " & ") {
				words[w] = true
			}
			best, bestGap := -1, 0.0
			for j := 0; j < d; j++ {
				if islandIDF[j] == 0 || share[c][j] < islandNameLoose || words[clean(in.tagName[keep[j]])] {
					continue
				}
				gap := share[c][j]
				for _, o := range group {
					if o != c {
						gap = math.Min(gap, share[c][j]-share[o][j])
					}
				}
				if gap > bestGap || (gap == bestGap && best >= 0 && keep[j] < keep[best]) {
					best, bestGap = j, gap
				}
			}
			if best >= 0 {
				out[c].name = base[c] + " & " + clean(in.tagName[keep[best]])
			}
		}
	}
	for c := range out {
		if out[c].name == "" {
			out[c].name = fmt.Sprintf("Island %d", c+1)
		}
	}
	return out
}

func storedIslandFingerprint(db dbx) (string, error) {
	var fp string
	err := db.QueryRow(`SELECT input_fingerprint FROM taste_island_build WHERE build_id = 1`).Scan(&fp)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return fp, err
}

// refreshTasteIslands rebuilds islands when the library changed since the
// last build. It returns whether a build ran.
func refreshTasteIslands(db dbx, nowMs int64) (bool, error) {
	in, err := loadIslandInput(db)
	if err != nil || in == nil {
		return false, err
	}
	return refreshTasteIslandsFrom(db, in, nowMs)
}

func refreshTasteIslandsFrom(db dbx, in *islandInput, nowMs int64) (bool, error) {
	stored, err := storedIslandFingerprint(db)
	if err != nil || stored == in.fingerprint {
		return false, err
	}
	res := buildTasteIslands(in, nthreads(0))
	return true, storeTasteIslands(db, in.fingerprint, nowMs, res)
}

func storeTasteIslands(db dbx, fingerprint string, nowMs int64, res *islandResult) error {
	return withTxn(db, func(conn *sql.Conn) error {
		ctx := context.Background()
		for _, q := range []string{`DELETE FROM taste_island_scene`, `DELETE FROM taste_island`} {
			if _, err := conn.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		var islandRows [][]any
		for c, info := range res.islands {
			tags := make([]map[string]any, len(info.tagIDs))
			for k := range info.tagIDs {
				tags[k] = map[string]any{"id": info.tagIDs[k], "name": info.tags[k],
					"share": math.Round(info.shares[k]*1000) / 1000, "lib_share": math.Round(info.libShares[k]*1000) / 1000}
			}
			raw, err := json.Marshal(tags)
			if err != nil {
				return err
			}
			islandRows = append(islandRows, []any{c, info.name, string(raw), info.size})
		}
		if err := execMultiRow(conn, `INSERT INTO taste_island(island_id, name, tags_json, scene_count) VALUES (?, ?, ?, ?)`, islandRows); err != nil {
			return err
		}
		sceneRows := make([][]any, len(res.sceneIDs))
		for k, id := range res.sceneIDs {
			var island any
			if res.island[k] >= 0 {
				island = res.island[k]
			}
			sceneRows[k] = []any{id, island, math.Round(res.x[k]*100) / 100, math.Round(res.y[k]*100) / 100}
		}
		if err := execMultiRow(conn, `INSERT INTO taste_island_scene(scene_id, island_id, x, y) VALUES (?, ?, ?, ?)`, sceneRows); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, `
INSERT INTO taste_island_build(build_id, input_fingerprint, built_at_ms, scene_count, island_count)
VALUES (1, ?, ?, ?, ?)
ON CONFLICT(build_id) DO UPDATE SET input_fingerprint = excluded.input_fingerprint,
  built_at_ms = excluded.built_at_ms, scene_count = excluded.scene_count, island_count = excluded.island_count`,
			fingerprint, nowMs, len(res.sceneIDs), len(res.islands))
		return err
	})
}

// islandWithoutOnePerformer moves the members of islands where a single
// performer is in at least islandOnePerformer of the scenes to the open sea.
func islandWithoutOnePerformer(labels []int, perf [][]string) []int {
	size := map[int]int{}
	count := map[int]map[string]int{}
	for i, c := range labels {
		if c < 0 {
			continue
		}
		size[c]++
		if count[c] == nil {
			count[c] = map[string]int{}
		}
		for _, p := range perf[i] {
			count[c][p]++
		}
	}
	out := append([]int(nil), labels...)
	for i, c := range labels {
		if c < 0 {
			continue
		}
		top := 0
		for _, n := range count[c] {
			top = max(top, n)
		}
		if float64(top) >= islandOnePerformer*float64(size[c]) {
			out[i] = -1
		}
	}
	return out
}
