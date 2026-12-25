package main

// Tag matchups (Curate -> Tag matchups), a pilot: one ladder of the tags that
// shape your recommendations most, across every category (positions, scene
// types, people), built from "which one draws you?" between two tags, each
// shown through scenes that have it without the other. A pick says only
// which of two you prefer, so a "not for me" line on the ladder says where
// liking ends. Answers do not reach the model yet: the ladder is each tag's
// current value plus a Bradley-Terry offset fitted live from the answers
// (matchupOffsets, as for performers).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

const (
	// tagMatchupPoolSize: For You picks that give a tag its reach.
	tagMatchupPoolSize = 300
	// tagMatchupMinOwn: available scenes each side needs without the other,
	// and tagMatchupMinOwnShare the share of its scenes that is: below either
	// a tag is a near-duplicate of the other (G-string, Thong) and its own
	// clips cannot show the difference.
	tagMatchupMinOwn      = 20
	tagMatchupMinOwnShare = 0.1
	// tagMatchupExamples: clips per side, marker moments first.
	tagMatchupExamples = 4
	// tagMatchupMarkerExamples: at most this many of them markers.
	tagMatchupMarkerExamples = 2
	// tagMatchupRankingTargets: the page's progress covers this many tags,
	// those with the most weight in For You.
	tagMatchupRankingTargets = 50
	// tagMatchupGenericShare: a tag on this share of the library says
	// nothing about a scene (the same cut as tag questions).
	tagMatchupGenericShare = 0.8
	// tagMatchupCandidates: the most prevalent tags (For You weight plus
	// library share) that pairs are drawn from, besides answered tags.
	tagMatchupCandidates = 150
	// tagMatchupOpponentTries: opponents tried per focus tag before giving
	// up on it (a side may lack scenes without the other).
	tagMatchupOpponentTries = 6
	// tagMatchupLineKey: application_meta key of the "not for me" line, the
	// id of the last tag above it.
	tagMatchupLineKey = "tag_matchup_line"
	// tagMatchupSkipKey: application_meta key of the tags marked "doesn't
	// matter to me" (a JSON array of ids). They leave pairs and the ladder;
	// their answers are kept and count again if a tag is brought back.
	tagMatchupSkipKey = "tag_matchup_skip"
)

// tagMatchupTag is one content tag a matchup can ask about.
type tagMatchupTag struct {
	tagID, name   string
	category      string
	value         float64
	confidence    float64
	reach         float64
	poolScenes    int
	watched       int
	libraryScenes int64
	answers       int64
	prevalence    float64
	describes     bool
	members       []string // a Same tags group's tags, main tag first; nil for one tag
}

// ids is the tag and, for a Same tags group, every member.
func (t *tagMatchupTag) ids() []string {
	if len(t.members) > 0 {
		return t.members
	}
	return []string{t.tagID}
}

// readTagMatchupAnswers reads every answer in order, each tag as its Same
// tags group; a pick between two tags of one group says nothing and drops.
func readTagMatchupAnswers(db dbx) ([]matchupAnswer, error) {
	groups, err := readTagGroups(db)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT left_tag_id, right_tag_id, outcome FROM tag_matchup ORDER BY matchup_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var answers []matchupAnswer
	for rows.Next() {
		var a matchupAnswer
		var outcome string
		if err := rows.Scan(&a.left, &a.right, &outcome); err != nil {
			return nil, err
		}
		a.left, a.right = groups.of(a.left), groups.of(a.right)
		if a.left == a.right {
			continue
		}
		a.leftScore = map[string]float64{"left": 1, "right": 0, "tie": 0.5}[outcome]
		answers = append(answers, a)
	}
	return answers, rows.Err()
}

// tagMatchupUniverse is every tag a matchup may use, keyed by id, with its
// current value: content tags and tags describing a performer (Big Tits,
// Black Man), but no workflow tags and no near-universal ones. A performer
// tag has no learned value, so its direct answer stands in.
func tagMatchupUniverse(taste jVal, totalScenes int64) map[string]*tagMatchupTag {
	out := map[string]*tagMatchupTag{}
	for _, item := range taste.get("items").arr {
		role := item.get("role").asString()
		if role != "content" && role != "performer_attribute" {
			continue
		}
		count := pythonInt(item.get("scene_count"))
		if count < 2 || (count >= 5 && float64(count) >= tagMatchupGenericShare*float64(totalScenes)) {
			continue
		}
		id := item.get("tag_id").asString()
		value := pythonFloatValue(item.get("inferred_value"))
		if role != "content" && item.get("direct_value").kind != jNull {
			value = pythonFloatValue(item.get("direct_value"))
		}
		out[id] = &tagMatchupTag{
			tagID: id, name: item.get("name").asString(),
			describes:     role != "content" || item.get("describes_performer").truthy(),
			value:         value,
			confidence:    pythonFloatValue(item.get("confidence")),
			libraryScenes: count,
		}
	}
	return out
}

// tagMatchupGroupTags folds Same tags groups into the matchup tags: a group
// is asked about once, as its main tag, with the scenes of every member.
func tagMatchupGroupTags(db dbx, tags map[string]*tagMatchupTag) (tagGroups, error) {
	groups, err := readTagGroups(db)
	if err != nil {
		return groups, err
	}
	for member := range groups.canon {
		delete(tags, member)
	}
	for id, t := range tags {
		if members := groups.members(id); len(members) > 1 {
			t.members = members
			var count int64
			if err := db.QueryRow(`SELECT count(DISTINCT scene_id) FROM scene_tag
WHERE provenance = 'scene' AND tag_id IN (SELECT value FROM json_each(?))`, jsonIDs(members)).Scan(&count); err != nil {
				return groups, err
			}
			t.libraryScenes = count
		}
	}
	return groups, nil
}

// tagAncestors maps each tag to every ancestor, so a pair of a tag and its
// own parent (always present together by definition) is never asked.
func tagAncestors(db dbx) (map[string]map[string]bool, error) {
	parents := map[string][]string{}
	rows, err := db.Query(`SELECT tag_id, parent_tag_id FROM tag_parent`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			rows.Close()
			return nil, err
		}
		parents[child] = append(parents[child], parent)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := map[string]map[string]bool{}
	for child := range parents {
		seen := map[string]bool{}
		stack := append([]string(nil), parents[child]...)
		for len(stack) > 0 {
			next := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[next] || next == child {
				continue
			}
			seen[next] = true
			stack = append(stack, parents[next]...)
		}
		out[child] = seen
	}
	return out, nil
}

// tagMatchupCategories reads each tag's StashDB category (ACTION/Acts,
// PEOPLE/Clothing, SCENE/Locations, ...) from the current taxonomy snapshot.
// The category is shown on each side; pairs may cross categories. The
// catch-all SCENE/Misc (All Sex, Gonzo) says nothing to rank.
func tagMatchupCategories(db dbx) (map[string]string, error) {
	out := map[string]string{}
	rows, err := db.Query(`
SELECT m.local_tag_id, c.group_name || '/' || c.name
FROM tag_taxonomy_match m
JOIN taxonomy_category c ON c.snapshot_id = m.snapshot_id AND c.category_id = m.external_category_id
WHERE m.snapshot_id = (SELECT value FROM application_meta WHERE key = 'taxonomy_snapshot_id')
  AND NOT (c.group_name = 'SCENE' AND c.name = 'Misc')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var tagID, category string
		if err := rows.Scan(&tagID, &category); err != nil {
			return nil, err
		}
		out[tagID] = category
	}
	return out, rows.Err()
}

// sceneTagsOf reads the scene-level tags of the given scenes.
func sceneTagsOf(db dbx, scenes []string) (map[string][]string, error) {
	out := map[string][]string{}
	rows, err := db.Query(`SELECT scene_id, tag_id FROM scene_tag
WHERE provenance='scene' AND scene_id IN (SELECT value FROM json_each(?)) ORDER BY scene_id, tag_id`, jsonIDs(scenes))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sceneID, tagID string
		if err := rows.Scan(&sceneID, &tagID); err != nil {
			return nil, err
		}
		out[sceneID] = append(out[sceneID], tagID)
	}
	return out, rows.Err()
}

// tagPortrait is a tag's picture: a still for the ladder and the flight,
// and, when it comes from a marker, that marker's looping preview for the
// card (Stash serves a placeholder image when none was generated; the page
// then keeps the still).
type tagPortrait struct {
	still, motion string
}

// tagStills picks one picture per tag: a marker about the tag (its primary
// tag first, since a marker that only carries the tag on the side is about
// something else) in the most played scene that has one, else the tag's most
// played available scene. The same still shows on the ladder and in the
// card, so a portrait can fly between them.
func tagStills(db dbx, tagIDs []string) (map[string]tagPortrait, error) {
	out := map[string]tagPortrait{}
	if len(tagIDs) == 0 {
		return out, nil
	}
	ids := jsonIDs(tagIDs)
	rows, err := db.Query(`
WITH carried AS (
  SELECT primary_tag_id AS tag_id, marker_id, scene_id, 0 AS side FROM scene_marker WHERE primary_tag_id IN (SELECT value FROM json_each(?1))
  UNION ALL
  SELECT mt.tag_id, sm.marker_id, sm.scene_id, 1 AS side FROM marker_tag mt JOIN scene_marker sm ON sm.marker_id = mt.marker_id
  WHERE mt.tag_id IN (SELECT value FROM json_each(?1)) AND coalesce(sm.primary_tag_id, '') <> mt.tag_id
), ranked AS (
  SELECT c.tag_id, c.marker_id, c.scene_id,
         row_number() OVER (PARTITION BY c.tag_id ORDER BY c.side, s.play_count DESC, CAST(c.marker_id AS INTEGER), c.marker_id) AS n
  FROM carried c JOIN source_scene s ON s.scene_id = c.scene_id
  WHERE EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = c.scene_id AND f.available = 1)
)
SELECT tag_id, marker_id, scene_id FROM ranked WHERE n = 1`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var tagID, markerID, sceneID string
		if err := rows.Scan(&tagID, &markerID, &sceneID); err != nil {
			rows.Close()
			return nil, err
		}
		out[tagID] = tagPortrait{
			still:  fmt.Sprintf("/scene/%s/scene_marker/%s/screenshot", sceneID, markerID),
			motion: fmt.Sprintf("/scene/%s/scene_marker/%s/preview", sceneID, markerID),
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = db.Query(`
WITH ranked AS (
  SELECT st.tag_id, st.scene_id,
         row_number() OVER (PARTITION BY st.tag_id ORDER BY s.play_count DESC, CAST(st.scene_id AS INTEGER), st.scene_id) AS n
  FROM scene_tag st JOIN source_scene s ON s.scene_id = st.scene_id
  WHERE st.provenance = 'scene' AND st.tag_id IN (SELECT value FROM json_each(?))
    AND EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = st.scene_id AND f.available = 1)
)
SELECT tag_id, scene_id FROM ranked WHERE n = 1`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var tagID, sceneID string
		if err := rows.Scan(&tagID, &sceneID); err != nil {
			return nil, err
		}
		if out[tagID].still == "" {
			out[tagID] = tagPortrait{still: fmt.Sprintf("/scene/%s/screenshot", sceneID)}
		}
	}
	return out, rows.Err()
}

// tagMatchupSide describes one tag through scenes that have it but not the
// opponent: marker moments first, then For You picks, then scenes you
// watched, then the rest of the library. It also returns how many available
// scenes have the tag without the opponent.
func tagMatchupSide(db dbx, t *tagMatchupTag, opponent *tagMatchupTag, picks, watched, hidden map[string]bool, still string) (jVal, int64, error) {
	without := `NOT EXISTS(SELECT 1 FROM scene_tag o WHERE o.scene_id = %s AND o.tag_id IN (SELECT value FROM json_each(?2)) AND o.provenance = 'scene')
  AND EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = %s AND f.available = 1)`
	var own int64
	if err := db.QueryRow(`SELECT count(DISTINCT st.scene_id) FROM scene_tag st
WHERE st.tag_id IN (SELECT value FROM json_each(?1)) AND st.provenance = 'scene' AND `+fmt.Sprintf(without, "st.scene_id", "st.scene_id"), jsonIDs(t.ids()), jsonIDs(opponent.ids())).Scan(&own); err != nil {
		return jvNull(), 0, err
	}
	examples := jvArr()
	seen := map[string]bool{}
	rows, err := db.Query(`
SELECT sm.marker_id, sm.scene_id, sm.seconds, coalesce(sm.primary_tag_id, '') IN (SELECT value FROM json_each(?1)) FROM scene_marker sm
WHERE (sm.primary_tag_id IN (SELECT value FROM json_each(?1)) OR EXISTS(SELECT 1 FROM marker_tag mt WHERE mt.marker_id = sm.marker_id AND mt.tag_id IN (SELECT value FROM json_each(?1))))
  AND `+fmt.Sprintf(without, "sm.scene_id", "sm.scene_id")+`
ORDER BY CAST(sm.marker_id AS INTEGER), sm.marker_id`, jsonIDs(t.ids()), jsonIDs(opponent.ids()))
	if err != nil {
		return jvNull(), 0, err
	}
	type marker struct {
		id, scene string
		seconds   float64
		primary   bool
	}
	var markers []marker
	for rows.Next() {
		var m marker
		if err := rows.Scan(&m.id, &m.scene, &m.seconds, &m.primary); err != nil {
			rows.Close()
			return jvNull(), 0, err
		}
		markers = append(markers, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), 0, err
	}
	scenes, err := stringColumnArgs(db, `SELECT DISTINCT st.scene_id FROM scene_tag st
WHERE st.tag_id IN (SELECT value FROM json_each(?1)) AND st.provenance = 'scene' AND `+fmt.Sprintf(without, "st.scene_id", "st.scene_id")+`
ORDER BY CAST(st.scene_id AS INTEGER), st.scene_id`, jsonIDs(t.ids()), jsonIDs(opponent.ids()))
	if err != nil {
		return jvNull(), 0, err
	}
	// Hidden scenes show only when the tag has nothing else, as when it is the
	// tag you leave out.
	shownMarkers := withoutHidden(markers, hidden, func(m marker) string { return m.scene })
	shownScenes := withoutHidden(scenes, hidden, func(id string) string { return id })
	if len(shownMarkers)+len(shownScenes) > 0 {
		markers, scenes = shownMarkers, shownScenes
	}
	// Markers about the tag (their primary tag) first, then those in scenes
	// you picked or watched.
	sort.SliceStable(markers, func(i, j int) bool {
		if markers[i].primary != markers[j].primary {
			return markers[i].primary
		}
		a, b := picks[markers[i].scene] || watched[markers[i].scene], picks[markers[j].scene] || watched[markers[j].scene]
		return a && !b
	})
	for _, m := range markers {
		if len(examples.arr) >= tagMatchupMarkerExamples {
			break
		}
		if seen[m.scene] {
			continue
		}
		seen[m.scene] = true
		examples.arr = append(examples.arr, jvObj(jvKey("scene_id", jvStr(m.scene)),
			jvKey("marker_id", jvStr(m.id)), jvKey("seconds", jvFloat(m.seconds))))
	}
	rank := func(id string) int {
		switch {
		case picks[id]:
			return 0
		case watched[id]:
			return 1
		}
		return 2
	}
	sort.SliceStable(scenes, func(i, j int) bool { return rank(scenes[i]) < rank(scenes[j]) })
	for _, sceneID := range scenes {
		if len(examples.arr) >= tagMatchupExamples {
			break
		}
		if seen[sceneID] {
			continue
		}
		seen[sceneID] = true
		examples.arr = append(examples.arr, jvObj(jvKey("scene_id", jvStr(sceneID))))
	}
	return jvObj(
		jvKey("tag_id", jvStr(t.tagID)),
		jvKey("name", jvStr(t.name)),
		jvKey("value", jvFloat(t.value)),
		jvKey("confidence", jvFloat(t.confidence)),
		jvKey("reach", jvFloat(t.reach)),
		jvKey("pool_scenes", jvInt(int64(t.poolScenes))),
		jvKey("watched_scenes", jvInt(int64(t.watched))),
		jvKey("library_scenes", jvInt(t.libraryScenes)),
		jvKey("own_scenes", jvInt(own)),
		jvKey("category", jvStr(t.category)),
		jvKey("answers", jvInt(t.answers)),
		jvKey("portrait", jvStr(still)),
		jvKey("portrait_motion", jvStr("")),
		jvKey("examples", examples),
	), own, nil
}

func opGetTagMatchups(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_tag_matchups",
		func(settings jVal) (jVal, error) { return tagMatchupsBody(pluginDir, payload, settings) })
}

func tagMatchupsBody(pluginDir string, payload, settings jVal) (jVal, error) {
	args := payload.get("args")
	limit := argsInt(args, "limit", 5)
	if limit < 1 || limit > 10 {
		return jvNull(), fmt.Errorf("limit must be between 1 and 10")
	}
	excluded, err := excludeTagIDs(args.get("exclude_tag_ids"))
	if err != nil {
		return jvNull(), err
	}
	taste, err := getTasteProfileBody(pluginDir, payload, settings)
	if err != nil {
		return jvNull(), err
	}
	db, err := openAPISidecar(pluginDir, payload, settings)
	if err != nil {
		return jvNull(), err
	}
	defer db.Close()
	config, err := sidecarConfig(db)
	if err != nil {
		return jvNull(), err
	}
	modelID, err := currentModelID(db)
	if err != nil {
		return jvNull(), err
	}
	if modelID == "" {
		return jvNull(), fmt.Errorf("no published model")
	}
	var totalScenes int64
	if err := db.QueryRow(`SELECT count(*) FROM source_scene`).Scan(&totalScenes); err != nil {
		return jvNull(), err
	}
	tags := tagMatchupUniverse(taste, totalScenes)
	groups, err := tagMatchupGroupTags(db, tags)
	if err != nil {
		return jvNull(), err
	}
	categories, err := tagMatchupCategories(db)
	if err != nil {
		return jvNull(), err
	}
	for id, t := range tags {
		t.category = categories[id]
	}
	misc, err := stringColumn(db, `SELECT m.local_tag_id FROM tag_taxonomy_match m
JOIN taxonomy_category c ON c.snapshot_id = m.snapshot_id AND c.category_id = m.external_category_id
WHERE m.snapshot_id = (SELECT value FROM application_meta WHERE key = 'taxonomy_snapshot_id')
  AND c.group_name = 'SCENE' AND c.name = 'Misc'`)
	if err != nil {
		return jvNull(), err
	}
	for _, id := range misc {
		delete(tags, id)
	}
	skipped, err := tagMatchupSkipped(db)
	if err != nil {
		return jvNull(), err
	}
	focusID := groups.of(strings.TrimSpace(pythonStrOrEmpty(args.get("focus_tag_id"))))
	for id := range skipped {
		if id != focusID {
			delete(tags, id)
		}
	}
	built, err := recommend(db, modelID, "for_you", tagMatchupPoolSize,
		config.get("config").get("diversity_enabled").truthy(), 0, nil)
	if err != nil {
		return jvNull(), err
	}
	picks := map[string]bool{}
	poolWeight := map[string]float64{}
	totalWeight := 0.0
	pool := make([]string, 0, len(built.items))
	for index, item := range built.items {
		pool = append(pool, item.sceneID)
		picks[item.sceneID] = true
		w := 1 / math.Log2(float64(index+2))
		poolWeight[item.sceneID] = w
		totalWeight += w
	}
	watchedList, err := stringColumn(db, `SELECT scene_id FROM source_play UNION SELECT scene_id FROM play_session`)
	if err != nil {
		return jvNull(), err
	}
	watched := map[string]bool{}
	for _, id := range watchedList {
		watched[id] = true
	}
	sceneTags, err := sceneTagsOf(db, append(append([]string(nil), pool...), watchedList...))
	if err != nil {
		return jvNull(), err
	}
	for sceneID, tagIDs := range sceneTags {
		var mapped []string
		for _, tagID := range tagIDs {
			if tagID = groups.of(tagID); !slices.Contains(mapped, tagID) {
				mapped = append(mapped, tagID)
			}
		}
		sceneTags[sceneID] = mapped
	}
	for _, sceneID := range pool {
		for _, tagID := range sceneTags[sceneID] {
			if t := tags[tagID]; t != nil {
				t.reach += poolWeight[sceneID]
				t.poolScenes++
			}
		}
	}
	if totalWeight > 0 {
		for _, t := range tags {
			t.reach /= totalWeight
		}
	}
	ancestors, err := tagAncestors(db)
	if err != nil {
		return jvNull(), err
	}
	answers, err := readTagMatchupAnswers(db)
	if err != nil {
		return jvNull(), err
	}
	answers = tagMatchupKept(answers, skipped)
	counts := matchupAnswerCounts(answers)
	for id, n := range counts {
		if t := tags[id]; t != nil {
			t.answers = int64(n)
		}
	}
	answeredPairs := map[string]bool{}
	for _, a := range answers {
		answeredPairs[pairKey(a.left, a.right)] = true
	}

	for _, sceneID := range sortedStringKeys(watched) {
		for _, tagID := range sceneTags[sceneID] {
			if t := tags[tagID]; t != nil {
				t.watched++
			}
		}
	}
	// Prevalence: weight in For You plus share of the library. Pairs are
	// drawn from the most prevalent tags and the ones already answered.
	for _, t := range tags {
		t.prevalence = t.reach + float64(t.libraryScenes)/math.Max(1, float64(totalScenes))
	}
	var candidates []*tagMatchupTag
	for _, t := range tags {
		candidates = append(candidates, t)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].prevalence != candidates[j].prevalence {
			return candidates[i].prevalence > candidates[j].prevalence
		}
		return candidates[i].tagID < candidates[j].tagID
	})
	// pairing "related": only tags of the same kind (same StashDB category,
	// or children of a common parent). group_category / group_tag_id: a
	// round within one category, or among the children of one parent tag.
	relatedOnly := pythonStrOrEmpty(args.get("pairing")) == "related"
	groupCategory := strings.TrimSpace(pythonStrOrEmpty(args.get("group_category")))
	groupTag := strings.TrimSpace(pythonStrOrEmpty(args.get("group_tag_id")))
	inGroup := func(t *tagMatchupTag) bool {
		if groupCategory != "" && t.category != groupCategory {
			return false
		}
		if groupTag != "" {
			for _, id := range t.ids() {
				if ancestors[id][groupTag] {
					return true
				}
			}
			return false
		}
		return true
	}
	akin := func(a, b *tagMatchupTag) bool {
		if a.category != "" && a.category == b.category {
			return true
		}
		for _, x := range a.ids() {
			for parent := range ancestors[x] {
				for _, y := range b.ids() {
					if ancestors[y][parent] {
						return true
					}
				}
			}
		}
		return false
	}
	var pool2 []*tagMatchupTag
	var everyone []*tagMatchupTag // the usual candidates, for the group list
	kept := 0
	for i, t := range candidates {
		if i < tagMatchupCandidates || t.answers > 0 {
			everyone = append(everyone, t)
		}
		if !inGroup(t) {
			continue
		}
		if kept < tagMatchupCandidates || t.answers > 0 {
			pool2 = append(pool2, t)
		}
		kept++
	}
	groupList, err := tagMatchupGroupList(db, everyone, ancestors)
	if err != nil {
		return jvNull(), err
	}
	offsets, spread := tagMatchupFit(answers, tagMatchupAnchors(tags))
	place := func(t *tagMatchupTag) float64 { return t.value + offsets[t.tagID] }
	// Answered tags near the "not for me" line whose side of it is still
	// unsure: a few picks against their neighbours settle it.
	line, err := tagMatchupLine(db)
	if err != nil {
		return jvNull(), err
	}
	answeredPlace := map[string]float64{}
	for id, t := range tags {
		if t.answers > 0 || id == line {
			answeredPlace[id] = place(t)
			if _, ok := spread[id]; !ok {
				spread[id] = tagMatchupSpread(t.value)
			}
		}
	}
	lineZero := tagMatchupLineZero(answeredPlace, line)
	unsure := func(t *tagMatchupTag) float64 {
		v, ok := answeredPlace[t.tagID]
		if !ok || line == "" || t.tagID == line {
			return 0
		}
		chance := 0.5 * math.Erfc((v-lineZero)/(spread[t.tagID]*math.Sqrt2))
		return 4 * chance * (1 - chance) // 1 right at the line, 0 when clear
	}
	// Clearly below the line, a tag's order no longer changes anything (only
	// the line counts), so it is rarely asked about again.
	settledBelow := func(t *tagMatchupTag) bool {
		v, ok := answeredPlace[t.tagID]
		return ok && line != "" && t.tagID != line && v < lineZero && unsure(t) < 0.3
	}
	placed := func(t *tagMatchupTag) float64 {
		return math.Min(1, float64(t.answers)/float64(performerMatchupPlacedAnswers))
	}
	// Focus tags: prevalent and not yet placed; a tag you asked about first.
	focus := append([]*tagMatchupTag(nil), pool2...)
	// Tags describing a performer count half: who is in a scene already
	// speaks for most of them (hair colour, tattoos).
	worth := func(t *tagMatchupTag) float64 {
		w := t.prevalence * (1 - 0.8*placed(t)*(1-unsure(t)))
		w *= 1 + tagMatchupSettleBonus*unsure(t)
		if t.describes {
			w *= 0.5
		}
		if settledBelow(t) {
			w *= tagMatchupSettledBelowShare
		}
		return w
	}
	group := func(t *tagMatchupTag) string { return strings.SplitN(t.category, "/", 2)[0] }
	sort.SliceStable(focus, func(i, j int) bool { return worth(focus[i]) > worth(focus[j]) })
	if want := focusID; want != "" && tags[want] != nil {
		focus = append([]*tagMatchupTag{tags[want]}, focus...)
		delete(excluded, want)
	}
	related := func(a, b *tagMatchupTag) bool {
		return a == b || ancestors[a.tagID][b.tagID] || ancestors[b.tagID][a.tagID]
	}
	// Related pairs leave the ladder in islands, one per group, so every
	// tagMatchupBridgeEvery-th pair is a bridge across groups where that
	// decides something: a tag near the "not for me" line (which side it is
	// on depends on the other groups), or two groups' leaders (your top act
	// against your top hair colour), which sets how the groups sit.
	leaders := map[string]string{}
	best := map[string]float64{}
	for _, t := range tags {
		if t.answers == 0 || t.category == "" {
			continue
		}
		if id, ok := leaders[t.category]; !ok || place(t) > best[t.category] || (place(t) == best[t.category] && t.tagID < id) {
			leaders[t.category], best[t.category] = t.tagID, place(t)
		}
	}
	lead := func(t *tagMatchupTag) bool { return t.category != "" && leaders[t.category] == t.tagID }
	bridgeWorthy := func(a, b *tagMatchupTag) bool {
		return unsure(a) >= tagMatchupBridgeUnsure || unsure(b) >= tagMatchupBridgeUnsure || (lead(a) && lead(b))
	}
	hidden, err := matchupHiddenScenes(db)
	if err != nil {
		return jvNull(), err
	}
	used := map[string]bool{}
	pairs := jvArr()
	var shown []string
	var sides []jVal
	for _, f := range focus {
		if int64(len(pairs.arr)) >= limit {
			break
		}
		if used[f.tagID] || excluded[f.tagID] {
			continue
		}
		// Opponents: close on the ladder (the answer is least foregone),
		// already on it (the answer links to the rest), and prevalent.
		type scored struct {
			t     *tagMatchupTag
			score float64
		}
		var opponents []scored
		collect := func(bridge bool) {
			opponents = opponents[:0]
			for _, c := range pool2 {
				if used[c.tagID] || excluded[c.tagID] || related(f, c) || answeredPairs[pairKey(f.tagID, c.tagID)] {
					continue
				}
				if relatedOnly {
					if bridge && (akin(f, c) || !bridgeWorthy(f, c)) {
						continue
					}
					if !bridge && !akin(f, c) {
						continue
					}
				}
				closeness := 1 / (1 + mathAbs(place(f)-place(c))/performerMatchupCloseness)
				score := closeness * math.Sqrt(c.prevalence)
				if c.answers > 0 {
					score *= performerMatchupLinkBonus
				}
				if group(c) != "" && group(c) == group(f) {
					score *= 1.5 // two people traits, two acts: easier to weigh
				}
				if placed(c) >= 1 {
					score *= performerMatchupPlacedShare
				}
				if settledBelow(c) {
					score *= tagMatchupSettledBelowShare
				}
				opponents = append(opponents, scored{c, score})
			}
		}
		bridge := relatedOnly && groupCategory == "" && groupTag == "" &&
			(len(answers)+len(pairs.arr))%tagMatchupBridgeEvery == tagMatchupBridgeEvery-1
		collect(bridge)
		if bridge && len(opponents) == 0 {
			bridge = false // nothing worth bridging to: a related pair instead
			collect(false)
		}
		sort.SliceStable(opponents, func(i, j int) bool { return opponents[i].score > opponents[j].score })
		for try, o := range opponents {
			if try >= tagMatchupOpponentTries {
				break
			}
			left, leftOwn, err := tagMatchupSide(db, f, o.t, picks, watched, hidden, "")
			if err != nil {
				return jvNull(), err
			}
			if !tagMatchupOwnEnough(f, leftOwn) {
				continue
			}
			right, rightOwn, err := tagMatchupSide(db, o.t, f, picks, watched, hidden, "")
			if err != nil {
				return jvNull(), err
			}
			if !tagMatchupOwnEnough(o.t, rightOwn) {
				continue
			}
			used[f.tagID], used[o.t.tagID] = true, true
			shown = append(shown, f.tagID, o.t.tagID)
			sides = append(sides, left, right)
			pairs.arr = append(pairs.arr, jvObj(
				jvKey("kind", jvStr("ladder")),
				jvKey("left", left), jvKey("right", right),
				jvKey("worth", jvFloat(worth(f)*o.score)),
				jvKey("bridge", jvBool(bridge)),
			))
			break
		}
	}
	ladder, err := tagMatchupLadder(db, answers, tags, shown)
	if err != nil {
		return jvNull(), err
	}
	// The card shows the same still as the tag's rung, so it can fly there.
	rungs := map[string]jVal{}
	for _, rung := range ladder.arr {
		rungs[rung.get("tag_id").asString()] = rung
	}
	for _, side := range sides {
		rung := rungs[side.get("tag_id").asString()]
		side.set("portrait", rung.get("portrait"))
		side.set("portrait_motion", rung.get("portrait_motion"))
	}
	targets, err := tagMatchupTargets(db, tags)
	if err != nil {
		return jvNull(), err
	}
	skippedList, err := tagMatchupSkippedList(db, skipped)
	if err != nil {
		return jvNull(), err
	}
	return jvObj(
		jvKey("schema_version", jvInt(apiSchemaVersion)),
		jvKey("pool_size", jvInt(int64(len(pool)))),
		jvKey("items", pairs),
		jvKey("ladder", ladder),
		jvKey("confidence", tagMatchupConfidence(answers, tags)),
		jvKey("ranking_targets", targets),
		jvKey("skipped", skippedList),
		jvKey("groups", groupList),
	), nil
}

// tagMatchupBridgeEvery: with related pairs, one pair in this many crosses
// groups (when a bridge decides something); tagMatchupBridgeUnsure is how
// unsure a tag's side of the line must be for a bridge to settle it.
const tagMatchupBridgeEvery = 5
const tagMatchupBridgeUnsure = 0.3

// tagMatchupGroupMin: a category or parent needs this many candidate tags to
// make a round of its own.
const tagMatchupGroupMin = 3

// tagMatchupGroupList: the rounds a page can offer, biggest first: StashDB
// categories and parent tags with enough candidate tags among them.
func tagMatchupGroupList(db dbx, tags []*tagMatchupTag, ancestors map[string]map[string]bool) (jVal, error) {
	type group struct {
		kind, id, name string
		count          int
	}
	byKey := map[string]*group{}
	add := func(kind, id, name string) {
		key := kind + "\x00" + id
		if byKey[key] == nil {
			byKey[key] = &group{kind: kind, id: id, name: name}
		}
		byKey[key].count++
	}
	for _, t := range tags {
		if t.category != "" {
			parts := strings.SplitN(t.category, "/", 2)
			add("category", t.category, parts[len(parts)-1])
		}
		seen := map[string]bool{}
		for _, id := range t.ids() {
			for parent := range ancestors[id] {
				if !seen[parent] {
					seen[parent] = true
					add("parent", parent, "")
				}
			}
		}
	}
	var parentIDs []string
	for _, g := range byKey {
		if g.kind == "parent" && g.count >= tagMatchupGroupMin {
			parentIDs = append(parentIDs, g.id)
		}
	}
	names := map[string]string{}
	if len(parentIDs) > 0 {
		rows, err := db.Query(`SELECT tag_id, coalesce(name, '') FROM source_tag WHERE tag_id IN (SELECT value FROM json_each(?))`, jsonIDs(parentIDs))
		if err != nil {
			return jvNull(), err
		}
		for rows.Next() {
			var id, name string
			if err := rows.Scan(&id, &name); err != nil {
				rows.Close()
				return jvNull(), err
			}
			names[id] = name
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return jvNull(), err
		}
	}
	var list []*group
	for _, g := range byKey {
		if g.count < tagMatchupGroupMin {
			continue
		}
		if g.kind == "parent" {
			g.name = names[g.id]
			if g.name == "" {
				continue
			}
		}
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return list[i].kind+list[i].name < list[j].kind+list[j].name
	})
	out := jvArr()
	for _, g := range list {
		out.arr = append(out.arr, jvObj(jvKey("kind", jvStr(g.kind)), jvKey("id", jvStr(g.id)), jvKey("name", jvStr(g.name)), jvKey("count", jvInt(int64(g.count)))))
	}
	return out, nil
}

// tagMatchupOwnEnough: the tag has enough scenes without its opponent to
// show what it is on its own.
func tagMatchupOwnEnough(t *tagMatchupTag, own int64) bool {
	return own >= tagMatchupMinOwn && float64(own) >= tagMatchupMinOwnShare*float64(t.libraryScenes)
}

// tagMatchupAnchors are the tags' current model values, the fit's anchors.
func tagMatchupAnchors(tags map[string]*tagMatchupTag) map[string]float64 {
	out := make(map[string]float64, len(tags))
	for id, t := range tags {
		out[id] = t.value
	}
	return out
}

// tagMatchupConfidence: how many decided answers the others predict, and
// how many orderings the answers settle, for the page's meter.
func tagMatchupConfidence(answers []matchupAnswer, tags map[string]*tagMatchupTag) jVal {
	predicted, decided := matchupPredictability(answers, tagMatchupAnchors(tags))
	return jvObj(
		jvKey("predicted", jvInt(int64(predicted))),
		jvKey("decided", jvInt(int64(decided))),
		jvKey("known_orderings", jvInt(int64(matchupKnownOrderings(answers)))),
	)
}

// tagMatchupLadder is every answered tag plus the ones in extra, best liked
// first by model value plus the answers' fitted offset.
func tagMatchupLadder(db dbx, answers []matchupAnswer, tags map[string]*tagMatchupTag, extra []string) (jVal, error) {
	counts := matchupAnswerCounts(answers)
	offsets, spread := tagMatchupFit(answers, tagMatchupAnchors(tags))
	ids := map[string]bool{}
	for id := range counts {
		ids[id] = true
	}
	for _, id := range extra {
		ids[id] = true
	}
	line, err := tagMatchupLine(db)
	if err != nil {
		return jvNull(), err
	}
	// The line's tag stays on the ladder even before any pick includes it:
	// "not for me" set from a card may hang the line on an unanswered tag.
	if tags[line] != nil {
		ids[line] = true
	}
	type rung struct {
		id, name string
		value    float64
	}
	var rungs []rung
	for id := range ids {
		r := rung{id: id, value: offsets[id]}
		if t := tags[id]; t != nil {
			r.name, r.value = t.name, t.value+offsets[id]
		}
		rungs = append(rungs, r)
	}
	missing := []string{}
	for _, r := range rungs {
		if r.name == "" {
			missing = append(missing, r.id)
		}
	}
	if len(missing) > 0 {
		names, err := tagNamesByID(db, missing)
		if err != nil {
			return jvNull(), err
		}
		for i := range rungs {
			if rungs[i].name == "" {
				rungs[i].name = names[rungs[i].id]
			}
		}
	}
	sort.Slice(rungs, func(i, j int) bool {
		if rungs[i].value != rungs[j].value {
			return rungs[i].value > rungs[j].value
		}
		return rungs[i].id < rungs[j].id
	})
	all := make([]string, 0, len(rungs))
	for _, r := range rungs {
		all = append(all, r.id)
	}
	stills, err := tagStills(db, all)
	if err != nil {
		return jvNull(), err
	}
	place := make(map[string]float64, len(rungs))
	for _, r := range rungs {
		place[r.id] = r.value
		if _, ok := spread[r.id]; !ok {
			spread[r.id] = tagMatchupSpread(r.value)
		}
	}
	sure := tagMatchupBelow(place, spread, line)
	// Below the line: every rung after the line's tag, when it is on the
	// ladder (an undo may take it off; the line then waits for it).
	below := false
	lineFound := false
	for _, r := range rungs {
		if r.id == line {
			lineFound = true
		}
	}
	out := jvArr()
	for _, r := range rungs {
		out.arr = append(out.arr, jvObj(
			jvKey("tag_id", jvStr(r.id)),
			jvKey("name", jvStr(r.name)),
			jvKey("value", jvFloat(r.value)),
			jvKey("answers", jvInt(int64(counts[r.id]))),
			jvKey("portrait", jvStr(stills[r.id].still)),
			jvKey("portrait_motion", jvStr(stills[r.id].motion)),
			jvKey("below_line", jvBool(lineFound && below)),
			jvKey("line_after", jvBool(lineFound && r.id == line)),
			// How sure the picks are that it belongs below the line (0–1).
			jvKey("below_sure", jvFloat(sure[r.id])),
		))
		if t := tags[r.id]; t != nil && t.category != "" {
			out.arr[len(out.arr)-1].set("category", jvStr(t.category))
		}
		if r.id == line {
			below = true
		}
	}
	return out, nil
}

// tagMatchupLine is the id of the last tag above the "not for me" line, or
// "" when none is set. The line moves with that tag as the ladder re-sorts.
func tagMatchupLine(db dbx) (string, error) {
	var line string
	err := db.QueryRow(`SELECT value FROM application_meta WHERE key = ?`, tagMatchupLineKey).Scan(&line)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	groups, err := readTagGroups(db)
	if err != nil {
		return "", err
	}
	return groups.of(line), nil
}

// tagMatchupWrite stores one change to the matchups and, when it can move
// scores, asks for a model update.
func tagMatchupWrite(pluginDir string, payload, settings jVal, db dbx, affectsModel bool, write func(conn *sql.Conn) error) error {
	if affectsModel {
		ensureAutoWorker(pluginDir, payload, settings, db)
	}
	return withTxn(db, func(conn *sql.Conn) error {
		if err := write(conn); err != nil {
			return err
		}
		if !affectsModel {
			return nil
		}
		return coordinatorRequest(conn, "tag_matchup", nowMs())
	})
}

// opSetTagMatchupLine puts the "not for me" line right below after_tag_id,
// or clears it when that is empty.
func opSetTagMatchupLine(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "set_tag_matchup_line",
		func(settings jVal) (jVal, error) {
			after := strings.TrimSpace(pythonStrOrEmpty(payload.get("args").get("after_tag_id")))
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			groups, err := readTagGroups(db)
			if err != nil {
				return jvNull(), err
			}
			after = groups.of(after)
			err = tagMatchupWrite(pluginDir, payload, settings, db, true, func(conn *sql.Conn) error {
				if after == "" {
					_, err := conn.ExecContext(context.Background(), `DELETE FROM application_meta WHERE key = ?`, tagMatchupLineKey)
					return err
				}
				_, err := conn.ExecContext(context.Background(), `INSERT INTO application_meta(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, tagMatchupLineKey, after)
				return err
			})
			if err != nil {
				return jvNull(), err
			}
			ladder, confidence, err := currentTagMatchupLadder(pluginDir, payload, settings, db, nil)
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("ladder", ladder), jvKey("confidence", confidence)), nil
		})
}

func tagNamesByID(db dbx, ids []string) (map[string]string, error) {
	out := map[string]string{}
	rows, err := db.Query(`SELECT tag_id, coalesce(nullif(name, ''), tag_id) FROM source_tag
WHERE tag_id IN (SELECT value FROM json_each(?))`, jsonIDs(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// tagMatchupTargets lists the tags whose placement counts toward the page's
// progress: those with the most weight in For You. Viewing never settles a
// tag's credit against the tags it comes with, so every box starts empty.
func tagMatchupTargets(db dbx, tags map[string]*tagMatchupTag) (jVal, error) {
	var list []*tagMatchupTag
	for _, t := range tags {
		if t.reach > 0 {
			list = append(list, t)
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].reach != list[j].reach {
			return list[i].reach > list[j].reach
		}
		return list[i].tagID < list[j].tagID
	})
	if len(list) > tagMatchupRankingTargets {
		list = list[:tagMatchupRankingTargets]
	}
	ids := make([]string, 0, len(list))
	for _, t := range list {
		ids = append(ids, t.tagID)
	}
	stills, err := tagStills(db, ids)
	if err != nil {
		return jvNull(), err
	}
	out := jvArr()
	for _, t := range list {
		out.arr = append(out.arr, jvObj(jvKey("tag_id", jvStr(t.tagID)), jvKey("name", jvStr(t.name)),
			jvKey("value", jvFloat(t.value)), jvKey("viewing_confidence", jvFloat(0)),
			jvKey("portrait", jvStr(stills[t.tagID].still))))
	}
	return out, nil
}

// currentTagMatchupLadder is what submit and undo return so the page
// re-sorts at once.
func currentTagMatchupLadder(pluginDir string, payload, settings jVal, db dbx, extra []string) (jVal, jVal, error) {
	taste, err := getTasteProfileBody(pluginDir, payload, settings)
	if err != nil {
		return jvArr(), jvNull(), nil // no published model yet: nothing to rank against
	}
	var totalScenes int64
	if err := db.QueryRow(`SELECT count(*) FROM source_scene`).Scan(&totalScenes); err != nil {
		return jvNull(), jvNull(), err
	}
	tags := tagMatchupUniverse(taste, totalScenes)
	groups, err := tagMatchupGroupTags(db, tags)
	if err != nil {
		return jvNull(), jvNull(), err
	}
	var shown []string
	for _, id := range extra {
		if id = groups.of(id); !slices.Contains(shown, id) {
			shown = append(shown, id)
		}
	}
	answers, err := readTagMatchupAnswers(db)
	if err != nil {
		return jvNull(), jvNull(), err
	}
	skipped, err := tagMatchupSkipped(db)
	if err != nil {
		return jvNull(), jvNull(), err
	}
	answers = tagMatchupKept(answers, skipped)
	ladder, err := tagMatchupLadder(db, answers, tags, shown)
	if err != nil {
		return jvNull(), jvNull(), err
	}
	return ladder, tagMatchupConfidence(answers, tags), nil
}

func opSubmitTagMatchup(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "submit_tag_matchup",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			left := strings.TrimSpace(pythonStrOrEmpty(args.get("left_tag_id")))
			right := strings.TrimSpace(pythonStrOrEmpty(args.get("right_tag_id")))
			outcome := pythonStrOrEmpty(args.get("outcome"))
			if left == "" || right == "" || left == right {
				return jvNull(), fmt.Errorf("a matchup needs two different tags")
			}
			if outcome != "left" && outcome != "right" && outcome != "tie" {
				return jvNull(), fmt.Errorf("outcome must be left, right or tie")
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			line, err := tagMatchupLine(db)
			if err != nil {
				return jvNull(), err
			}
			// Picks only count through the "not for me" line.
			if err := tagMatchupWrite(pluginDir, payload, settings, db, line != "", func(conn *sql.Conn) error {
				_, err := conn.ExecContext(context.Background(), `INSERT INTO tag_matchup(left_tag_id, right_tag_id, outcome, occurred_at_ms)
VALUES (?, ?, ?, ?)`, left, right, outcome, nowMs())
				return err
			}); err != nil {
				return jvNull(), err
			}
			ladder, confidence, err := currentTagMatchupLadder(pluginDir, payload, settings, db, []string{left, right})
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("recorded", jvBool(true)),
				jvKey("ladder", ladder), jvKey("confidence", confidence)), nil
		})
}

// opUndoTagMatchup removes one answer: matchup_id, or the latest.
func opUndoTagMatchup(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "undo_tag_matchup",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			var matchupID int64
			var left, right, outcome string
			if args.has("matchup_id") && args.get("matchup_id").kind != jNull {
				err = db.QueryRow(`SELECT matchup_id, left_tag_id, right_tag_id, outcome FROM tag_matchup WHERE matchup_id=?`,
					int64(argsInt(args, "matchup_id", 0))).Scan(&matchupID, &left, &right, &outcome)
			} else {
				err = db.QueryRow(`SELECT matchup_id, left_tag_id, right_tag_id, outcome FROM tag_matchup
ORDER BY matchup_id DESC LIMIT 1`).Scan(&matchupID, &left, &right, &outcome)
			}
			if err == sql.ErrNoRows {
				return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("removed", jvNull())), nil
			}
			if err != nil {
				return jvNull(), err
			}
			line, err := tagMatchupLine(db)
			if err != nil {
				return jvNull(), err
			}
			err = tagMatchupWrite(pluginDir, payload, settings, db, line != "", func(conn *sql.Conn) error {
				_, err := conn.ExecContext(context.Background(), `DELETE FROM tag_matchup WHERE matchup_id=?`, matchupID)
				return err
			})
			if err != nil {
				return jvNull(), err
			}
			ladder, confidence, err := currentTagMatchupLadder(pluginDir, payload, settings, db, []string{left, right})
			if err != nil {
				return jvNull(), err
			}
			return jvObj(
				jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("confidence", confidence),
				jvKey("removed", jvObj(
					jvKey("matchup_id", jvInt(matchupID)),
					jvKey("left_tag_id", jvStr(left)),
					jvKey("right_tag_id", jvStr(right)),
					jvKey("outcome", jvStr(outcome)),
				)),
				jvKey("ladder", ladder),
			), nil
		})
}

// opListTagMatchups lists answers, newest first, for review.
func opListTagMatchups(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "list_tag_matchups",
		func(settings jVal) (jVal, error) {
			limit := argsInt(payload.get("args"), "limit", 200)
			if limit < 1 || limit > 1000 {
				return jvNull(), fmt.Errorf("limit must be between 1 and 1000")
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			rows, err := db.Query(`SELECT m.matchup_id, m.left_tag_id, coalesce(nullif(l.name, ''), m.left_tag_id),
       m.right_tag_id, coalesce(nullif(r.name, ''), m.right_tag_id), m.outcome, m.occurred_at_ms
FROM tag_matchup m
LEFT JOIN source_tag l ON l.tag_id = m.left_tag_id
LEFT JOIN source_tag r ON r.tag_id = m.right_tag_id
ORDER BY m.matchup_id DESC LIMIT ?`, limit)
			if err != nil {
				return jvNull(), err
			}
			defer rows.Close()
			items := jvArr()
			for rows.Next() {
				var id, at int64
				var left, leftName, right, rightName, outcome string
				if err := rows.Scan(&id, &left, &leftName, &right, &rightName, &outcome, &at); err != nil {
					return jvNull(), err
				}
				items.arr = append(items.arr, jvObj(
					jvKey("matchup_id", jvInt(id)),
					jvKey("left", jvObj(jvKey("tag_id", jvStr(left)), jvKey("name", jvStr(leftName)))),
					jvKey("right", jvObj(jvKey("tag_id", jvStr(right)), jvKey("name", jvStr(rightName)))),
					jvKey("outcome", jvStr(outcome)),
					jvKey("occurred_at_ms", jvInt(at)),
				))
			}
			if err := rows.Err(); err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("items", items)), nil
		})
}

// tagMatchupOpinion: a tag valued this far from zero has a clear view from
// viewing or answers, and picks only nudge it. Nearer zero (most positions
// and acts: viewing credits every tag of a scene alike) picks may move it
// up to tagMatchupOpenBound, with a weaker pull back to its value.
const (
	tagMatchupOpinion   = 0.3
	tagMatchupOpenBound = 0.4
)

// tagMatchupSettleBonus: a tag whose side of the line is a coin flip is
// worth this much more as a focus (see tagMatchupsBody).
const tagMatchupSettleBonus = 2.0

// tagMatchupSettledBelowShare: the worth left to a tag clearly below the
// "not for me" line, as a focus or an opponent.
const tagMatchupSettledBelowShare = 0.2

// tagMatchupSkipKeep: the share of its viewing value a "doesn't matter"
// tag keeps.
const tagMatchupSkipKeep = 0.5

// tagMatchupSureChance: at this chance of being below the line, a tag
// counts as fully "not for me".
const tagMatchupSureChance = 0.8

// tagMatchupOffsets is matchupOffsets with a per-tag ridge and bound set by
// how clear the tag's value already is (see tagMatchupOpinion).
func tagMatchupOffsets(answers []matchupAnswer, anchors map[string]float64) map[string]float64 {
	offsets, _ := tagMatchupFit(answers, anchors)
	return offsets
}

// tagMatchupSpread is how unsure a tag's place is with no picks: the
// weakest pull back to its value (see tagMatchupFit).
func tagMatchupSpread(anchor float64) float64 {
	return 1 / math.Sqrt(2*tagMatchupRidge(anchor))
}

func tagMatchupRidge(anchor float64) float64 {
	return performerMatchupRidge * (0.2 + 0.8*math.Min(1, mathAbs(anchor)/tagMatchupOpinion))
}

// tagMatchupFit returns each answered tag's offset and the spread of its
// place (one standard deviation, from the fit's curvature at the optimum):
// one close pick leaves a tag nearly as unsure as none, several agreeing
// picks pin it down.
func tagMatchupFit(answers []matchupAnswer, anchors map[string]float64) (map[string]float64, map[string]float64) {
	involved := map[string][]int{}
	for i, a := range answers {
		involved[a.left] = append(involved[a.left], i)
		involved[a.right] = append(involved[a.right], i)
	}
	ids := sortedStringKeys(involved)
	clear := func(id string) float64 { return math.Min(1, mathAbs(anchors[id])/tagMatchupOpinion) }
	offsets := make(map[string]float64, len(ids))
	spread := make(map[string]float64, len(ids))
	for sweep := 0; sweep < performerMatchupSweeps; sweep++ {
		for _, p := range ids {
			ridge := tagMatchupRidge(anchors[p])
			gradient := 2 * ridge * offsets[p]
			curvature := 2 * ridge
			for _, i := range involved[p] {
				a := answers[i]
				opponent, score := a.right, a.leftScore
				if p == a.right {
					opponent, score = a.left, 1-a.leftScore
				}
				x := performerMatchupScale * (anchors[p] + offsets[p] - anchors[opponent] - offsets[opponent])
				expected := 1 / (1 + math.Exp(-x))
				gradient -= performerMatchupScale * (score - expected)
				curvature += performerMatchupScale * performerMatchupScale * expected * (1 - expected)
			}
			offsets[p] -= gradient / curvature
			bound := performerMatchupBound + (tagMatchupOpenBound-performerMatchupBound)*(1-clear(p))
			offsets[p] = math.Max(-bound, math.Min(bound, offsets[p]))
			spread[p] = 1 / math.Sqrt(curvature)
		}
	}
	return offsets, spread
}

// tagMatchupBelow is, per tag, how sure the picks are that it sits below the
// "not for me" line: 0 at or above the line, rising to 1 once the chance it
// is below reaches tagMatchupSureChance. The line lies midway between its
// tag and the next one down; the line's own tag is above it by your
// choice. nil without a line.
func tagMatchupBelow(place, spread map[string]float64, line string) map[string]float64 {
	if _, ok := place[line]; !ok {
		return nil
	}
	zero := tagMatchupLineZero(place, line)
	out := make(map[string]float64, len(place))
	for id, v := range place {
		if id == line || v >= zero {
			continue
		}
		chance := 0.5 * math.Erfc((v-zero)/(spread[id]*math.Sqrt2)) // P(below)
		out[id] = math.Min(1, (chance-0.5)/(tagMatchupSureChance-0.5))
	}
	return out
}

// tagMatchupLineZero is where the line sits on the ladder (see
// tagMatchupBelow), or 0 without a line.
func tagMatchupLineZero(place map[string]float64, line string) float64 {
	if _, ok := place[line]; !ok {
		return 0
	}
	next := math.Inf(-1)
	for _, v := range place {
		if v < place[line] && v > next {
			next = v
		}
	}
	if math.IsInf(next, -1) {
		next = place[line] - 0.1
	}
	return (place[line] + next) / 2
}

// tagMatchupSkipped is the set of tags marked "doesn't matter to me".
func tagMatchupSkipped(db dbx) (map[string]bool, error) {
	var raw string
	err := db.QueryRow(`SELECT value FROM application_meta WHERE key = ?`, tagMatchupSkipKey).Scan(&raw)
	if err == sql.ErrNoRows {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return map[string]bool{}, nil // unreadable: treat as none rather than fail the page
	}
	groups, err := readTagGroups(db)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[groups.of(id)] = true
	}
	return out, nil
}

// tagMatchupKept drops answers that involve a skipped tag. They stay
// stored, so bringing the tag back restores them.
func tagMatchupKept(answers []matchupAnswer, skipped map[string]bool) []matchupAnswer {
	if len(skipped) == 0 {
		return answers
	}
	kept := make([]matchupAnswer, 0, len(answers))
	for _, a := range answers {
		if !skipped[a.left] && !skipped[a.right] {
			kept = append(kept, a)
		}
	}
	return kept
}

func tagMatchupSkippedList(db dbx, skipped map[string]bool) (jVal, error) {
	ids := sortedStringKeys(skipped)
	names, err := tagNamesByID(db, ids)
	if err != nil {
		return jvNull(), err
	}
	sort.SliceStable(ids, func(i, j int) bool { return strings.ToLower(names[ids[i]]) < strings.ToLower(names[ids[j]]) })
	out := jvArr()
	for _, id := range ids {
		name := names[id]
		if name == "" {
			name = id
		}
		out.arr = append(out.arr, jvObj(jvKey("tag_id", jvStr(id)), jvKey("name", jvStr(name))))
	}
	return out, nil
}

// opSetTagMatchupSkip marks tag_id "doesn't matter to me" (skip true) or
// brings it back (skip false).
func opSetTagMatchupSkip(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "set_tag_matchup_skip",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			id := strings.TrimSpace(pythonStrOrEmpty(args.get("tag_id")))
			if id == "" {
				return jvNull(), fmt.Errorf("tag_id is required")
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			skipped, err := tagMatchupSkipped(db)
			if err != nil {
				return jvNull(), err
			}
			groups, err := readTagGroups(db)
			if err != nil {
				return jvNull(), err
			}
			id = groups.of(id)
			if args.get("skip").truthy() {
				skipped[id] = true
			} else {
				delete(skipped, id)
			}
			raw, err := json.Marshal(sortedStringKeys(skipped))
			if err != nil {
				return jvNull(), err
			}
			if err := tagMatchupWrite(pluginDir, payload, settings, db, true, func(conn *sql.Conn) error {
				_, err := conn.ExecContext(context.Background(), `INSERT INTO application_meta(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, tagMatchupSkipKey, string(raw))
				return err
			}); err != nil {
				return jvNull(), err
			}
			ladder, confidence, err := currentTagMatchupLadder(pluginDir, payload, settings, db, nil)
			if err != nil {
				return jvNull(), err
			}
			list, err := tagMatchupSkippedList(db, skipped)
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("ladder", ladder), jvKey("confidence", confidence), jvKey("skipped", list)), nil
		})
}
