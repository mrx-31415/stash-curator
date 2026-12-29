// Studio matchups: Curate -> Studio matchups asks which of two studios you
// would rather watch. Answers are fitted like performer answers (a
// Bradley-Terry fit on top of what viewing and a Stash favourite already
// say) and reach the model as the studio prior, so the model's studio
// component (bounded at 0.12 per scene) can move with them.

package main

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strings"
)

// studioMatchupMinScenes: by default only studios with this many available
// library scenes come up, so a studio with one (possibly mismatched) scene
// never meets one with hundreds. The page can ask for another minimum.
const studioMatchupMinScenes = 10

// studioMatchupPool: pairs come from this many studios with the most an
// answer can still move.
const studioMatchupPool = 40

// studioMatchupLibraryReach: a studio's library share counts this much
// toward its reach next to its share of For You, so studios outside your
// current picks still come up now and then.
const studioMatchupLibraryReach = 0.2

// studioFavoritePrior mirrors model.studio_favorite_prior.
const studioFavoritePrior = 0.04

// readStudioMatchupAnswers reads every studio answer in the order given.
func readStudioMatchupAnswers(db dbx) ([]matchupAnswer, error) {
	rows, err := db.Query(`SELECT left_studio_id, right_studio_id, outcome
FROM studio_matchup ORDER BY matchup_id`)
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
		a.leftScore = map[string]float64{"left": 1, "right": 0, "tie": 0.5}[outcome]
		answers = append(answers, a)
	}
	return answers, rows.Err()
}

// studioLearned is each studio's learned value (affinity x confidence).
func studioLearned(sceneFeatures map[string][]storedFeature, affinities map[string]modelAffinity) map[string]float64 {
	learned := map[string]float64{}
	for _, features := range sceneFeatures {
		for _, feature := range features {
			if feature.family != "studio" {
				continue
			}
			if affinity, ok := affinities[feature.featureID]; ok {
				learned[strings.TrimPrefix(feature.name, "studio:")] = affinity.affinity * affinity.confidence
			}
		}
	}
	return learned
}

// studioPriors mirrors _studio_priors: a Stash favourite, plus the matchup
// offsets fitted on top of it and the learned studio values.
func studioPriors(db dbx, learned map[string]float64) (map[string]modelPrior, error) {
	// Read before the studio query: the sidecar has one connection.
	answers, err := readStudioMatchupAnswers(db)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT studio_id, favorite FROM source_studio`)
	if err != nil {
		return nil, err
	}
	result := map[string]modelPrior{}
	known := map[string]bool{}
	for rows.Next() {
		var studioID string
		var favorite int64
		if err := rows.Scan(&studioID, &favorite); err != nil {
			rows.Close()
			return nil, err
		}
		known[studioID] = true
		if favorite != 0 {
			result[studioID] = modelPrior{studioFavoritePrior, 0.70}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(answers) == 0 {
		return result, nil
	}
	counts := matchupAnswerCounts(answers)
	anchors := make(map[string]float64, len(counts))
	for studioID := range counts {
		anchors[studioID] = learned[studioID] + result[studioID].value
	}
	offsets := matchupOffsets(answers, anchors)
	for _, studioID := range sortedStringKeys(counts) {
		if !known[studioID] {
			continue
		}
		prior := result[studioID]
		result[studioID] = modelPrior{
			value:      prior.value + offsets[studioID],
			confidence: math.Max(prior.confidence, performerMatchupConfidence(counts[studioID])),
		}
	}
	return result, nil
}

// studioAffinities is each studio's current estimate under the published
// model, in the shape matchupLadder reads: learned value plus prior.
func studioAffinities(db dbx, modelID string) (jVal, error) {
	var featureVersion string
	if err := db.QueryRow(`SELECT feature_version FROM model_version WHERE model_id=?`, modelID).Scan(&featureVersion); err != nil {
		return jvNull(), err
	}
	rows, err := db.Query(`SELECT fd.name, fa.affinity, fa.confidence
FROM feature_definition fd CROSS JOIN feature_affinity fa USING(feature_id)
WHERE fa.model_id=? AND fd.feature_version=? AND fd.family='studio'
ORDER BY fd.name`, modelID, featureVersion)
	if err != nil {
		return jvNull(), err
	}
	type learnedValue struct{ affinity, confidence float64 }
	learned := map[string]learnedValue{}
	learnedValues := map[string]float64{}
	for rows.Next() {
		var name string
		var affinity, confidence float64
		if err := rows.Scan(&name, &affinity, &confidence); err != nil {
			rows.Close()
			return jvNull(), err
		}
		id := strings.TrimPrefix(name, "studio:")
		learned[id] = learnedValue{affinity, confidence}
		learnedValues[id] = affinity * confidence
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	priors, err := studioPriors(db, learnedValues)
	if err != nil {
		return jvNull(), err
	}
	ids := map[string]bool{}
	for id := range learned {
		ids[id] = true
	}
	for id := range priors {
		ids[id] = true
	}
	out := jvObj()
	for _, id := range sortedStringKeys(ids) {
		l, prior := learned[id], priors[id]
		out.set(id, jvObj(
			jvKey("affinity", jvFloat(l.affinity*l.confidence+prior.value)),
			jvKey("confidence", jvFloat(math.Max(l.confidence, prior.confidence))),
			jvKey("affinity_details", jvObj(
				jvKey("learned", jvFloat(l.affinity*l.confidence)),
				jvKey("prior", jvFloat(prior.value)),
				jvKey("learned_confidence", jvFloat(l.confidence)))),
		))
	}
	return out, nil
}

// studioLibraryCounts: available library scenes per studio.
func studioLibraryCounts(db dbx) (map[string]int64, error) {
	rows, err := db.Query(`SELECT s.studio_id, count(*) FROM source_scene s
WHERE s.studio_id IS NOT NULL
  AND EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = s.scene_id AND f.available = 1)
GROUP BY s.studio_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	library := map[string]int64{}
	for rows.Next() {
		var id string
		var n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		library[id] = n
	}
	return library, rows.Err()
}

// studioNamesAndMarks: every studio's name, and what Stash says about it.
func studioNamesAndMarks(db dbx) (map[string]string, map[string]stashMark, error) {
	rows, err := db.Query(`SELECT studio_id, coalesce(name, ''), favorite, rating100 FROM source_studio`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	marks := map[string]stashMark{}
	for rows.Next() {
		var id, name string
		var favorite int64
		var rating sql.NullInt64
		if err := rows.Scan(&id, &name, &favorite, &rating); err != nil {
			return nil, nil, err
		}
		names[id] = name
		if favorite != 0 || rating.Valid {
			marks[id] = stashMark{rating100: rating.Int64, hasRating: rating.Valid, favorite: favorite != 0}
		}
	}
	return names, marks, rows.Err()
}

// asStudioShape renames the shared ladder's performer_id keys to studio_id.
func asStudioShape(value jVal) jVal {
	switch value.kind {
	case jArr:
		for i := range value.arr {
			value.arr[i] = asStudioShape(value.arr[i])
		}
	case jObj:
		out := jvObj()
		for _, pair := range value.obj {
			name := pair.key
			if name == "performer_id" {
				name = "studio_id"
			}
			out.obj = append(out.obj, jvKey(name, asStudioShape(pair.val)))
		}
		return out
	}
	return value
}

// currentStudioLadder is the studio ladder under the published model.
func currentStudioLadder(db dbx, extra []string, rankedAt int) (jVal, error) {
	modelID, err := currentModelID(db)
	if err != nil || modelID == "" {
		return jvArr(), err
	}
	answers, err := readStudioMatchupAnswers(db)
	if err != nil {
		return jvNull(), err
	}
	affinities, err := studioAffinities(db, modelID)
	if err != nil {
		return jvNull(), err
	}
	names, marks, err := studioNamesAndMarks(db)
	if err != nil {
		return jvNull(), err
	}
	library, err := studioLibraryCounts(db)
	if err != nil {
		return jvNull(), err
	}
	return asStudioShape(matchupLadder(answers, affinities, names, marks, library, extra, rankedAt)), nil
}

func opGetStudioMatchups(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_studio_matchups",
		func(settings jVal) (jVal, error) { return studioMatchupsBody(pluginDir, payload, settings) })
}

func idSet(value jVal) map[string]bool {
	if !isList(value) {
		return nil
	}
	out := map[string]bool{}
	for _, id := range value.arr {
		out[id.asString()] = true
	}
	return out
}

func studioMatchupsBody(pluginDir string, payload, settings jVal) (jVal, error) {
	args := payload.get("args")
	rankedAt := float64(matchupRankedAnswers(settings))
	limit := argsInt(args, "limit", 5)
	if limit < 1 || limit > 10 {
		return jvNull(), fmt.Errorf("limit must be between 1 and 10")
	}
	minScenes := argsInt(args, "min_scenes", studioMatchupMinScenes)
	if minScenes < 1 {
		minScenes = 1
	}
	excluded := idSet(args.get("exclude_studio_ids"))
	if excluded == nil {
		excluded = map[string]bool{}
	}
	only := idSet(args.get("only_studio_ids"))
	focusID := strings.TrimSpace(pythonStrOrEmpty(args.get("focus_studio_id")))
	delete(excluded, focusID)
	skip := func(id string) bool { return excluded[id] || (only != nil && !only[id] && id != focusID) }
	placeID := strings.TrimSpace(pythonStrOrEmpty(args.get("place_studio_id")))
	var placeOpponents []string
	if ids := args.get("opponent_ids"); isList(ids) {
		for _, id := range ids.arr {
			if id := strings.TrimSpace(id.asString()); id != "" && id != placeID {
				placeOpponents = append(placeOpponents, id)
			}
		}
	}
	if len(placeOpponents) > performerMatchupPlaceOpponents {
		placeOpponents = placeOpponents[:performerMatchupPlaceOpponents]
	}
	placeRotation := int(argsInt(args, "example_rotation", 0))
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
	affinities, err := studioAffinities(db, modelID)
	if err != nil {
		return jvNull(), err
	}
	built := builtSlate{}
	if placeID == "" {
		built, err = recommend(db, modelID, "for_you", performerMatchupReachSize,
			config.get("config").get("diversity_enabled").truthy(), 0, nil)
		if err != nil {
			return jvNull(), err
		}
	}
	sceneStudio := map[string]string{}
	rows, err := db.Query(`SELECT scene_id, studio_id FROM source_scene WHERE studio_id IS NOT NULL`)
	if err != nil {
		return jvNull(), err
	}
	for rows.Next() {
		var sceneID, studioID string
		if err := rows.Scan(&sceneID, &studioID); err != nil {
			rows.Close()
			return jvNull(), err
		}
		sceneStudio[sceneID] = studioID
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	// reach: a studio's share of For You's rank weight, plus a little of its
	// share of the library.
	members := map[string][]string{}
	poolReach := map[string]float64{}
	totalWeight := 0.0
	for index, item := range built.items {
		w := 1 / math.Log2(float64(index+2))
		totalWeight += w
		if studioID := sceneStudio[item.sceneID]; studioID != "" {
			poolReach[studioID] += w
			members[studioID] = append(members[studioID], item.sceneID)
		}
	}
	library, err := studioLibraryCounts(db)
	if err != nil {
		return jvNull(), err
	}
	var libraryTotal int64
	for _, n := range library {
		libraryTotal += n
	}
	names, marks, err := studioNamesAndMarks(db)
	if err != nil {
		return jvNull(), err
	}
	answers, err := readStudioMatchupAnswers(db)
	if err != nil {
		return jvNull(), err
	}
	answerCounts := matchupAnswerCounts(answers)
	answeredPairs := map[string]bool{}
	for _, a := range answers {
		answeredPairs[pairKey(a.left, a.right)] = true
	}
	reach := map[string]float64{}
	candidate := func(studioID string) matchupCandidate {
		value, learnedConfidence := 0.0, 0.0
		if preference := affinities.get(studioID); preference.kind == jObj {
			value = pythonFloatOr(preference.get("affinity"), 0)
			learnedConfidence = pythonFloatOr(preference.get("affinity_details").get("learned_confidence"), 0)
		}
		share := 0.0
		if totalWeight > 0 {
			share = poolReach[studioID] / totalWeight
		}
		if libraryTotal > 0 {
			share += studioMatchupLibraryReach * float64(library[studioID]) / float64(libraryTotal)
		}
		reach[studioID] = share
		return matchupCandidate{
			performerID: studioID, name: names[studioID],
			value: value, confidence: math.Max(learnedConfidence, performerMatchupConfidence(answerCounts[studioID])),
			reach: share, members: members[studioID], library: library[studioID],
			answers: int64(answerCounts[studioID]),
			placed:  answerCounts[studioID] >= rankedAt,
		}
	}
	hidden, err := matchupHiddenScenes(db)
	if err != nil {
		return jvNull(), err
	}
	used := map[string]bool{}
	pairs := jvArr()
	add := func(a, b matchupCandidate, kind string, worth float64) error {
		rotation := 0
		if a.performerID == placeID {
			rotation = placeRotation
		}
		left, leftOwn, err := studioSide(db, a, rotation, hidden)
		if err != nil || leftOwn == 0 {
			return err
		}
		right, rightOwn, err := studioSide(db, b, 0, hidden)
		if err != nil || rightOwn == 0 {
			return err
		}
		used[a.performerID], used[b.performerID] = true, true
		pairs.arr = append(pairs.arr, jvObj(jvKey("kind", jvStr(kind)), jvKey("left", left), jvKey("right", right),
			jvKey("worth", jvFloat(worth)), jvKey("shared_scenes", jvInt(0))))
		return nil
	}
	pairWorth := func(a, b matchupCandidate) float64 {
		ambiguity := 1 / (1 + mathAbs(a.value-b.value)/performerMatchupCloseness)
		worth := (matchupMovable(a) + matchupMovable(b)) * (0.5 + 0.5*ambiguity)
		if (a.answers > 0) != (b.answers > 0) {
			worth *= performerMatchupLinkBonus
		}
		return worth
	}
	if placeID != "" {
		// One step of a placement run: the first opponent with scenes.
		p := candidate(placeID)
		for _, opponent := range placeOpponents {
			before := len(pairs.arr)
			if err := add(p, candidate(opponent), "place", 0); err != nil {
				return jvNull(), err
			}
			if len(pairs.arr) > before {
				// The page keeps a run going on steps marked as such.
				pairs.arr[before].set("placement", jvBool(true))
				break
			}
		}
	} else {
		if focusID != "" {
			// The asked-for studio against the closest unanswered one.
			f := candidate(focusID)
			var best *matchupCandidate
			bestGap := math.Inf(1)
			for _, id := range sortedStringKeys(library) {
				if id == focusID || library[id] < minScenes || skip(id) || answeredPairs[pairKey(focusID, id)] {
					continue
				}
				c := candidate(id)
				if gap := mathAbs(c.value - f.value); gap < bestGap {
					bestGap, best = gap, &c
				}
			}
			if best != nil {
				if err := add(f, *best, "focus", pairWorth(f, *best)); err != nil {
					return jvNull(), err
				}
			}
		}
		var singles []matchupCandidate
		for _, id := range sortedStringKeys(library) {
			if library[id] < minScenes || skip(id) || id == focusID {
				continue
			}
			if c := candidate(id); matchupMovable(c) > 0 {
				singles = append(singles, c)
			}
		}
		sort.SliceStable(singles, func(i, j int) bool {
			if matchupMovable(singles[i]) != matchupMovable(singles[j]) {
				return matchupMovable(singles[i]) > matchupMovable(singles[j])
			}
			return singles[i].performerID < singles[j].performerID
		})
		if len(singles) > studioMatchupPool {
			singles = singles[:studioMatchupPool]
		}
		type rankedPair struct {
			a, b  matchupCandidate
			worth float64
		}
		var ranked []rankedPair
		for i := range singles {
			for j := i + 1; j < len(singles); j++ {
				if !answeredPairs[pairKey(singles[i].performerID, singles[j].performerID)] {
					ranked = append(ranked, rankedPair{singles[i], singles[j], pairWorth(singles[i], singles[j])})
				}
			}
		}
		sort.Slice(ranked, func(i, j int) bool {
			if ranked[i].worth != ranked[j].worth {
				return ranked[i].worth > ranked[j].worth
			}
			return pairKey(ranked[i].a.performerID, ranked[i].b.performerID) < pairKey(ranked[j].a.performerID, ranked[j].b.performerID)
		})
		for _, r := range ranked {
			if int64(len(pairs.arr)) >= limit {
				break
			}
			if used[r.a.performerID] || used[r.b.performerID] {
				continue
			}
			if err := add(r.a, r.b, "cross", r.worth); err != nil {
				return jvNull(), err
			}
		}
	}
	var shown []string
	for _, pair := range pairs.arr {
		shown = append(shown, pair.get("left").get("studio_id").asString(), pair.get("right").get("studio_id").asString())
	}
	// Ranking targets: the studios For You leans on most (that clear the
	// minimum), as many as the page's progress strip shows.
	targetReach := map[string]float64{}
	for id := range poolReach {
		if library[id] >= minScenes {
			targetReach[id] = poolReach[id]
		}
	}
	ladder := matchupLadder(answers, affinities, names, marks, library, shown, matchupRankedAnswers(settings))
	if ladder, err = withTournamentTitles(db, "studio", "performer_id", ladder); err != nil {
		return jvNull(), err
	}
	return jvObj(
		jvKey("schema_version", jvInt(apiSchemaVersion)),
		jvKey("pool_size", jvInt(int64(len(built.items)))),
		jvKey("min_scenes", jvInt(minScenes)),
		jvKey("items", pairs),
		jvKey("ladder", asStudioShape(ladder)),
		jvKey("ranking_targets", asStudioShape(matchupRankingTargets(targetReach, affinities, names))),
	), nil
}

// studioMatchupExamples: clips shown per side.
const studioMatchupExamples = performerMatchupExamples

// studioSide describes one studio with example scenes: For You picks
// first, then its other available scenes, rotated along for a placement
// run that shows the same studio again and again. Hidden scenes show only when
// there is nothing else.
func studioSide(db dbx, c matchupCandidate, rotation int, hidden map[string]bool) (jVal, int64, error) {
	picks := map[string]bool{}
	for _, sceneID := range c.members {
		picks[sceneID] = true
	}
	ids, err := stringColumnArgs(db, `SELECT s.scene_id FROM source_scene s
WHERE s.studio_id = ?
  AND EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = s.scene_id AND f.available = 1)
ORDER BY s.scene_id`, c.performerID)
	if err != nil {
		return jvNull(), 0, err
	}
	sort.SliceStable(ids, func(i, j int) bool { return picks[ids[i]] && !picks[ids[j]] })
	own := int64(len(ids))
	ids = matchupClips(ids, hidden, func(id string) string { return id })
	if n := len(ids); rotation > 0 && n > studioMatchupExamples {
		start := (rotation * studioMatchupExamples) % n
		ids = append(ids[start:], ids[:start]...)
	}
	out := jvArr()
	for _, id := range ids {
		if len(out.arr) >= studioMatchupExamples {
			break
		}
		out.arr = append(out.arr, jvStr(id))
	}
	return jvObj(
		jvKey("studio_id", jvStr(c.performerID)),
		jvKey("name", jvStr(c.name)),
		jvKey("value", jvFloat(c.value)),
		jvKey("confidence", jvFloat(c.confidence)),
		jvKey("reach", jvFloat(c.reach)),
		jvKey("pool_scenes", jvInt(int64(len(c.members)))),
		jvKey("library_scenes", jvInt(c.library)),
		jvKey("own_scenes", jvInt(own)),
		jvKey("answers", jvInt(c.answers)),
		jvKey("examples", out),
	), own, nil
}

func opSubmitStudioMatchup(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "submit_studio_matchup",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			left := strings.TrimSpace(pythonStrOrEmpty(args.get("left_studio_id")))
			right := strings.TrimSpace(pythonStrOrEmpty(args.get("right_studio_id")))
			outcome := pythonStrOrEmpty(args.get("outcome"))
			if left == "" || right == "" || left == right {
				return jvNull(), fmt.Errorf("a matchup needs two different studios")
			}
			if outcome != "left" && outcome != "right" && outcome != "tie" {
				return jvNull(), fmt.Errorf("outcome must be left, right or tie")
			}
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			ensureAutoWorker(pluginDir, payload, settings, db)
			at := nowMs()
			err = withTxn(db, func(conn *sql.Conn) error {
				if _, err := conn.ExecContext(context.Background(), `
INSERT INTO studio_matchup(left_studio_id, right_studio_id, outcome, occurred_at_ms)
VALUES (?, ?, ?, ?)`, left, right, outcome, at); err != nil {
					return err
				}
				return coordinatorRequest(conn, "studio_matchup", at)
			})
			if err != nil {
				return jvNull(), err
			}
			ladder, err := currentStudioLadder(db, []string{left, right}, matchupRankedAnswers(settings))
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("recorded", jvBool(true)),
				jvKey("ladder", ladder)), nil
		})
}

// opUndoStudioMatchup removes one answer: matchup_id, or the latest.
func opUndoStudioMatchup(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "undo_studio_matchup",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			db, err := openAPISidecar(pluginDir, payload, settings)
			if err != nil {
				return jvNull(), err
			}
			defer db.Close()
			ensureAutoWorker(pluginDir, payload, settings, db)
			var matchupID int64
			var left, right, outcome string
			if args.has("matchup_id") && args.get("matchup_id").kind != jNull {
				matchupID = int64(argsInt(args, "matchup_id", 0))
				err = db.QueryRow(`SELECT matchup_id, left_studio_id, right_studio_id, outcome
FROM studio_matchup WHERE matchup_id=?`, matchupID).Scan(&matchupID, &left, &right, &outcome)
			} else {
				err = db.QueryRow(`SELECT matchup_id, left_studio_id, right_studio_id, outcome
FROM studio_matchup ORDER BY matchup_id DESC LIMIT 1`).Scan(&matchupID, &left, &right, &outcome)
			}
			if err == sql.ErrNoRows {
				return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("removed", jvNull())), nil
			}
			if err != nil {
				return jvNull(), err
			}
			at := nowMs()
			err = withTxn(db, func(conn *sql.Conn) error {
				if _, err := conn.ExecContext(context.Background(), `DELETE FROM studio_matchup WHERE matchup_id=?`, matchupID); err != nil {
					return err
				}
				return coordinatorRequest(conn, "studio_matchup", at)
			})
			if err != nil {
				return jvNull(), err
			}
			ladder, err := currentStudioLadder(db, []string{left, right}, matchupRankedAnswers(settings))
			if err != nil {
				return jvNull(), err
			}
			return jvObj(
				jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("removed", jvObj(
					jvKey("matchup_id", jvInt(matchupID)),
					jvKey("left_studio_id", jvStr(left)),
					jvKey("right_studio_id", jvStr(right)),
					jvKey("outcome", jvStr(outcome)),
				)),
				jvKey("ladder", ladder),
			), nil
		})
}

// opListStudioMatchups lists answers, newest first, for review.
func opListStudioMatchups(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "list_studio_matchups",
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
			rows, err := db.Query(`SELECT m.matchup_id, m.left_studio_id, coalesce(l.name, ''),
       m.right_studio_id, coalesce(r.name, ''), m.outcome, m.occurred_at_ms
FROM studio_matchup m
LEFT JOIN source_studio l ON l.studio_id = m.left_studio_id
LEFT JOIN source_studio r ON r.studio_id = m.right_studio_id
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
					jvKey("left", jvObj(jvKey("studio_id", jvStr(left)), jvKey("name", jvStr(leftName)))),
					jvKey("right", jvObj(jvKey("studio_id", jvStr(right)), jvKey("name", jvStr(rightName)))),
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
