package main

// Performer matchups (Curate -> Performers): two performers side by side, each
// with example scenes, and the user picks the one they would rather watch.
// Co-star pairs come first: two performers in the same picked or played
// scene, whom viewing alone cannot tell apart. Then performers across the
// library who are on For You picks but uncertain. All rank together by how
// much of For You an answer can move; co-stars get a bonus for the shared
// scenes' credit an answer also moves.
// Answers become a performer prior next to favourite and rating, fitted
// jointly (matchupOffsets), so they reach scoring, performer similarity and
// every explanation through the existing path; co-star answers also move the
// shared scenes' credit (coStarCredit).

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	// performerMatchupReachSize: an answer is worth asking when it moves
	// scenes this high in For You. Pairs and examples come from the same picks.
	performerMatchupReachSize = 1000
	// performerMatchupMinLibrary: below this an answer moves too little.
	performerMatchupMinLibrary = 3
	performerMatchupExamples   = 4
	// performerMatchupBound mirrors PERFORMER_MATCHUP_BOUND: a performer who
	// wins every matchup moves as far as a 100 rating does.
	performerMatchupBound = 0.10
	// performerMatchupMaxConfidence mirrors PERFORMER_MATCHUP_MAX_CONFIDENCE:
	// below a rating's 0.75, since a pair answer is relative.
	performerMatchupMaxConfidence = 0.60
)

// performerMatchupLoserCredit mirrors PERFORMER_MATCHUP_LOSER_CREDIT: the floor
// of the share, in scenes two performers share, that the one co-star answers
// say is not the draw keeps of the credit for what went well (and the draw of
// the blame for what went badly), reached only after many answers.
const performerMatchupLoserCredit = 0.25

// performerMatchupCloseness: a pair whose estimates differ by this much
// is worth 3/4 of an even one (the closeness factor runs from 1/2 to 1).
const performerMatchupCloseness = 0.1

// performerMatchupForegoneGap: co-stars this far apart are not asked. Their
// answer is nearly always the one the model expects (usually an uncertain
// performer next to a settled star), and the fit then barely moves.
const performerMatchupForegoneGap = 0.15

// performerMatchupLinkBonus favours a pair joining an answered performer to
// a new one, so answers form chains the fit can carry.
const performerMatchupLinkBonus = 1.25

// A performer counts as placed (ranked), as the page's ranking progress
// shows it, after the ladder's ranked number of answers (the plugin setting
// ladderRankedAnswers, default performerMatchupPlacedAnswers); this mirrors
// matchupRankedAnswers() in the plugin. Viewing alone never ranks anyone
// (it says how much you like them, not where they stand), though learned
// confidence still lowers a pair's worth through matchupCandidate.confidence. A
// placed performer keeps performerMatchupPlacedShare of their worth: still a
// known partner for an open one, rarely asked against another placed one.
const (
	performerMatchupPlacedAnswers = 5
	performerMatchupPlacedShare   = 0.15
)

// matchupRankedChoices: the ranked numbers the ladder setting offers.
var matchupRankedChoices = map[int]bool{1: true, 3: true, 5: true, 10: true, 20: true}

// matchupRankedAnswers: answers that rank a performer or studio, from the
// ladderRankedAnswers plugin setting (a string, as Stash stores it).
func matchupRankedAnswers(settings jVal) int {
	value := settings.get("ladderRankedAnswers")
	var n int
	switch value.kind {
	case jStr:
		n, _ = strconv.Atoi(strings.TrimSpace(value.asString()))
	case jNum:
		n = int(pythonFloatOr(value, 0))
	}
	if matchupRankedChoices[n] {
		return n
	}
	return performerMatchupPlacedAnswers
}

// performerMatchupCrossPool: cross-library pairs come from this many
// performers with the most movable reach.
const performerMatchupCrossPool = 60

// performerMatchupScale mirrors PERFORMER_MATCHUP_SCALE: in the
// Bradley-Terry fit, a performer valued 0.1 higher is expected to win
// 1/(1+e^-1) = 73% of answers.
const performerMatchupScale = 10.0

// performerMatchupRidge mirrors PERFORMER_MATCHUP_RIDGE: the pull of each
// matchup offset back to zero, set so that one answer between two evenly
// valued performers moves each by about 0.034.
const performerMatchupRidge = 50.0

// performerMatchupSweeps: coordinate-Newton sweeps; the fit is convex and
// settles well within this on any realistic answer graph.
const performerMatchupSweeps = 50

// matchupAnswer is one stored answer; leftScore is 1 (left), 0 (right) or 0.5.
type matchupAnswer struct {
	left, right string
	leftScore   float64
}

// readMatchupAnswers reads every answer in the order it was given.
func readMatchupAnswers(db dbx) ([]matchupAnswer, error) {
	rows, err := db.Query(`SELECT left_performer_id, right_performer_id, outcome
FROM performer_matchup ORDER BY matchup_id`)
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

// matchupRecentResults is how many of their latest results a rung carries:
// the most dots a ladder row draws (RANK_PIPS_MAX in the plugin).
const matchupRecentResults = 10

// matchupRecord: a performer's (or studio's) results over every answer.
type matchupRecord struct{ wins, losses, ties int64 }

// matchupResults spells each id's latest results, oldest first: W won, L lost,
// T about the same. The answers come in the order they were given.
func matchupResults(answers []matchupAnswer) map[string]string {
	out := map[string]string{}
	add := func(id, result string) {
		results := out[id] + result
		out[id] = results[max(0, len(results)-matchupRecentResults):]
	}
	for _, a := range answers {
		switch {
		case a.leftScore > 0.5:
			add(a.left, "W")
			add(a.right, "L")
		case a.leftScore < 0.5:
			add(a.left, "L")
			add(a.right, "W")
		default:
			add(a.left, "T")
			add(a.right, "T")
		}
	}
	return out
}

// matchupRecords counts wins, losses and ties ("about the same") per id;
// every answer counts, a pair asked again included.
func matchupRecords(answers []matchupAnswer) map[string]matchupRecord {
	out := map[string]matchupRecord{}
	for _, a := range answers {
		left, right := out[a.left], out[a.right]
		switch {
		case a.leftScore > 0.5:
			left.wins++
			right.losses++
		case a.leftScore < 0.5:
			left.losses++
			right.wins++
		default:
			left.ties++
			right.ties++
		}
		out[a.left], out[a.right] = left, right
	}
	return out
}

// matchupAnswerCounts is how many answers each performer took part in.
func matchupAnswerCounts(answers []matchupAnswer) map[string]float64 {
	counts := map[string]float64{}
	for _, a := range answers {
		counts[a.left]++
		counts[a.right]++
	}
	return counts
}

// matchupOffsets mirrors _matchup_offsets: a Bradley-Terry fit of every
// answer at once. Each performer starts from their anchor (what viewing,
// favourite and rating already say) and gets an offset, pulled to zero by a
// ridge, so that P(i beats j) = sigmoid(scale * (anchor_i + offset_i -
// anchor_j - offset_j)) explains the answers. Beating someone valued higher
// moves more than beating someone valued lower, and offsets travel along
// chains of answers. A tie counts as half a win each way: it barely moves
// two performers already close, and pulls together two the ladder puts far
// apart (so wins and a tie against someone far lower can narrow the gap,
// which is what such answers say). Offsets are bounded.
func matchupOffsets(answers []matchupAnswer, anchors map[string]float64) map[string]float64 {
	return clampMatchupOffsets(fitMatchupOffsets(answers, anchors))
}

// performerMatchupWarmSweeps: a refit without one answer, started from the
// fit with all of them, settles in a few sweeps (one answer barely moves it).
const performerMatchupWarmSweeps = 4

// performerMatchupLevel: a held-out gap this small counts as level.
const performerMatchupLevel = 1e-3

// fitMatchupOffsets: the offsets before they are bounded.
func fitMatchupOffsets(answers []matchupAnswer, anchors map[string]float64) map[string]float64 {
	involved := map[string][]int{}
	for i, a := range answers {
		involved[a.left] = append(involved[a.left], i)
		involved[a.right] = append(involved[a.right], i)
	}
	ids := sortedStringKeys(involved)
	offsets := make(map[string]float64, len(ids))
	for sweep := 0; sweep < performerMatchupSweeps; sweep++ {
		for _, p := range ids {
			gradient := 2 * performerMatchupRidge * offsets[p]
			curvature := 2 * performerMatchupRidge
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
		}
	}
	return offsets
}

func clampMatchupOffsets(offsets map[string]float64) map[string]float64 {
	for p, value := range offsets {
		offsets[p] = math.Max(-performerMatchupBound, math.Min(performerMatchupBound, value))
	}
	return offsets
}

// performerMatchupConfidence: an answer is relative, so confidence grows
// with the number of answers but stays below a rating's.
func performerMatchupConfidence(answers float64) float64 {
	return performerMatchupMaxConfidence * answers / (answers + 2)
}

// identityLearned is each performer's learned identity value
// (affinity x confidence), the viewing part of the matchup anchor.
func identityLearned(sceneFeatures map[string][]storedFeature, affinities map[string]modelAffinity) map[string]float64 {
	learned := map[string]float64{}
	for _, features := range sceneFeatures {
		for _, feature := range features {
			if feature.family != "performer_identity" {
				continue
			}
			if affinity, ok := affinities[feature.featureID]; ok {
				learned[strings.TrimPrefix(feature.name, "performer:")] = affinity.affinity * affinity.confidence
			}
		}
	}
	return learned
}

// matchupLearned reads the learned identity values of answered performers
// from a published model, the same anchors the build used.
func matchupLearned(db dbx, modelID string) (map[string]float64, error) {
	answers, err := readMatchupAnswers(db)
	if err != nil || len(answers) == 0 {
		return nil, err
	}
	var names []string
	for _, id := range sortedStringKeys(matchupAnswerCounts(answers)) {
		names = append(names, "performer:"+id)
	}
	rows, err := db.Query(`SELECT fd.name, fa.affinity * fa.confidence
FROM feature_definition fd CROSS JOIN feature_affinity fa USING(feature_id)
WHERE fa.model_id=? AND fd.family='performer_identity'
  AND fd.feature_version=(SELECT feature_version FROM model_version WHERE model_id=?)
  AND fd.name IN (SELECT value FROM json_each(?))`, modelID, modelID, jsonIDs(names))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	learned := map[string]float64{}
	for rows.Next() {
		var name string
		var value float64
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		learned[strings.TrimPrefix(name, "performer:")] = value
	}
	return learned, rows.Err()
}

// coStarRole is a performer's part in decided co-star answers about a scene:
// how many net answers say they are, or are not, the draw.
type coStarRole struct{ draw, notDraw float64 }

// coStarShare mirrors _co_star_share: the share of credit kept after n net
// answers, so one tap is a moderate step and repeated answers firm it up:
// 1 answer keeps 0.625, 2 keep 0.5, many approach performerMatchupLoserCredit.
func coStarShare(n float64) float64 {
	return 1 - (1-performerMatchupLoserCredit)*n/(n+1)
}

// coStarCredit mirrors _co_star_credit: scene -> performer -> role, for the
// scenes two performers in a decided co-star answer share. Answers on a pair
// net out (a win each way cancels); ties change nothing.
func coStarCredit(db dbx) (map[string]map[string]coStarRole, error) {
	rows, err := db.Query(`SELECT left_performer_id, right_performer_id, outcome FROM performer_matchup`)
	if err != nil {
		return nil, err
	}
	net := map[string]float64{} // pairKey -> wins of the lower id minus the higher
	ids := map[string][2]string{}
	for rows.Next() {
		var left, right, outcome string
		if err := rows.Scan(&left, &right, &outcome); err != nil {
			rows.Close()
			return nil, err
		}
		if outcome == "tie" {
			continue
		}
		winner := left
		if outcome == "right" {
			winner = right
		}
		low, high := left, right
		if low > high {
			low, high = high, low
		}
		key := pairKey(left, right)
		ids[key] = [2]string{low, high}
		if winner == low {
			net[key]++
		} else {
			net[key]--
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	result := map[string]map[string]coStarRole{}
	for _, key := range sortedStringKeys(net) {
		if net[key] == 0 {
			continue
		}
		pair := ids[key]
		draw, other := pair[0], pair[1]
		if net[key] < 0 {
			draw, other = other, draw
		}
		n := math.Abs(net[key])
		scenes, err := stringColumnArgs(db, `SELECT a.scene_id FROM scene_performer a
JOIN scene_performer b ON b.scene_id = a.scene_id AND b.performer_id = ?
WHERE a.performer_id = ? ORDER BY a.scene_id`, pair[0], pair[1])
		if err != nil {
			return nil, err
		}
		for _, sceneID := range scenes {
			if result[sceneID] == nil {
				result[sceneID] = map[string]coStarRole{}
			}
			d := result[sceneID][draw]
			d.draw = math.Max(d.draw, n)
			result[sceneID][draw] = d
			o := result[sceneID][other]
			o.notDraw = math.Max(o.notDraw, n)
			result[sceneID][other] = o
		}
	}
	return result, nil
}

// creditOf is a performer feature's share of one piece of evidence from a
// scene shared in a decided co-star answer: the performer who is not the draw
// keeps performerMatchupLoserCredit of what went well, and the draw keeps
// that share of what went badly. Everything else counts in full.
func creditOf(credit map[string]map[string]coStarRole, sceneID string, feature storedFeature, outcome float64) float64 {
	if feature.family != "performer_identity" {
		return 1
	}
	role, ok := credit[sceneID][strings.TrimPrefix(feature.name, "performer:")]
	if !ok {
		return 1
	}
	if outcome > 0 && role.notDraw > 0 {
		return coStarShare(role.notDraw)
	}
	if outcome < 0 && role.draw > 0 {
		return coStarShare(role.draw)
	}
	return 1
}

func opGetPerformerMatchups(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "get_performer_matchups",
		func(settings jVal) (jVal, error) { return performerMatchupsBody(pluginDir, payload, settings) })
}

type matchupCandidate struct {
	performerID, name string
	value, confidence float64
	reach             float64
	members           []string // For You picks with this performer
	library           int64    // available library scenes
	answers           int64
	untestedFavorite  bool // a Stash favourite your viewing barely backs
	placed            bool // placed on the page's ranking progress
}

// matchupMovable is how much of For You an answer about a performer can
// still move: their reach times how far their estimate can still go, and
// only a small share of that once they are placed.
func matchupMovable(c matchupCandidate) float64 {
	worth := c.reach * (1 - c.confidence)
	if c.placed {
		worth *= performerMatchupPlacedShare
	}
	return worth
}

// performerMatchupPlaceOpponents caps the opponents one placement step tries.
const performerMatchupPlaceOpponents = 12

// performerMatchupStashGroup: below this many rated or favourite performers on
// the ladder, a disagreement with Stash means little.
const performerMatchupStashGroup = 6

// performerMatchupStashGap: a performer this far apart (a share of that group)
// between their ladder place and Stash's is flagged for a check.
const performerMatchupStashGap = 0.4

// performerMatchupFocusCostarBonus: for an asked-for performer, a co-star
// opponent counts this much more than an equally close stranger (the shared
// scene makes the question concrete).
const performerMatchupFocusCostarBonus = 1.5

// performerMatchupUntestedFavorite: below this viewing confidence a Stash
// favourite is flagged as one you've rarely watched.
const performerMatchupUntestedFavorite = 0.5

// performerMatchupPlayedWeight is what one played scene with two or more
// performers counts toward a co-star pair, next to a For You pick's
// rank weight (1 at the top, falling with rank).
const performerMatchupPlayedWeight = 0.5

func pairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "\x00" + b
}

func performerMatchupsBody(pluginDir string, payload, settings jVal) (jVal, error) {
	args := payload.get("args")
	rankedAt := float64(matchupRankedAnswers(settings))
	limit := argsInt(args, "limit", 5)
	if limit < 1 || limit > 10 {
		return jvNull(), fmt.Errorf("limit must be between 1 and 10")
	}
	excluded := map[string]bool{}
	if ids := args.get("exclude_performer_ids"); isList(ids) {
		for _, id := range ids.arr {
			excluded[id.asString()] = true
		}
	}
	// only_performer_ids: the page's "Who" filter. When given, pairs come
	// only from these performers (the focus performer aside).
	var only map[string]bool
	if ids := args.get("only_performer_ids"); isList(ids) {
		only = map[string]bool{}
		for _, id := range ids.arr {
			only[id.asString()] = true
		}
	}
	// focus_performer_id: "Match up a performer" asks for a pair with this
	// performer first, even one outside For You or already shown.
	focusID := strings.TrimSpace(pythonStrOrEmpty(args.get("focus_performer_id")))
	delete(excluded, focusID)
	// place_performer_id with opponent_ids: one step of a placement run. The
	// page keeps the run (which part of the ladder is left) and sends the
	// opponents it wants, best first; the first one both sides have scenes
	// of their own against is asked, co-star or not.
	placeID := strings.TrimSpace(pythonStrOrEmpty(args.get("place_performer_id")))
	var placeOpponents []string
	if ids := args.get("opponent_ids"); isList(ids) {
		for _, id := range ids.arr {
			if id := strings.TrimSpace(id.asString()); id != "" && id != placeID {
				placeOpponents = append(placeOpponents, id)
			}
		}
	}
	placeRotation := int(argsInt(args, "example_rotation", 0))
	db, err := openAPISidecar(pluginDir, payload, settings)
	if err != nil {
		return jvNull(), err
	}
	defer db.Close()
	hidden, err := matchupHiddenScenes(db)
	if err != nil {
		return jvNull(), err
	}
	leftOut, err := matchupLeftOutPerformers(db, hidden)
	if err != nil {
		return jvNull(), err
	}
	delete(leftOut, focusID)
	placeOpponents = withoutLeftOut(placeOpponents, leftOut)
	if placeID != "" && len(placeOpponents) > performerMatchupPlaceOpponents {
		placeOpponents = placeOpponents[:performerMatchupPlaceOpponents]
	}
	// skip: left out of this response's pairs, by the page, its filter or the
	// matchup clip settings.
	skip := func(id string) bool {
		return excluded[id] || leftOut[id] || (only != nil && !only[id] && id != focusID)
	}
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
	affinities, err := performerAffinities(db, modelID)
	if err != nil {
		return jvNull(), err
	}
	// A placement step needs no For You ranking (its opponents are given):
	// skipping it keeps each step quick.
	built := builtSlate{}
	if placeID == "" {
		built, err = recommend(db, modelID, "for_you", performerMatchupReachSize,
			config.get("config").get("diversity_enabled").truthy(), 0, nil)
		if err != nil {
			return jvNull(), err
		}
	}
	pool := make([]string, 0, len(built.items))
	sceneWeight := map[string]float64{}
	poolWeight := map[string]float64{}
	totalWeight := 0.0
	for index, item := range built.items {
		pool = append(pool, item.sceneID)
		w := 1 / math.Log2(float64(index+2))
		poolWeight[item.sceneID] = w
		sceneWeight[item.sceneID] += w
		totalWeight += w
	}
	played, err := stringColumn(db, `SELECT scene_id FROM source_play UNION SELECT scene_id FROM play_session`)
	if err != nil {
		return jvNull(), err
	}
	for _, sceneID := range played {
		sceneWeight[sceneID] += performerMatchupPlayedWeight
	}
	scenePerformers := map[string][]string{}
	rows, err := db.Query(`
SELECT scene_id, performer_id FROM scene_performer
WHERE scene_id IN (SELECT value FROM json_each(?)) ORDER BY scene_id, performer_id`, jsonIDs(sortedStringKeys(sceneWeight)))
	if err != nil {
		return jvNull(), err
	}
	for rows.Next() {
		var sceneID, performerID string
		if err := rows.Scan(&sceneID, &performerID); err != nil {
			rows.Close()
			return jvNull(), err
		}
		scenePerformers[sceneID] = append(scenePerformers[sceneID], performerID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	library, err := performerLibraryCounts(db)
	if err != nil {
		return jvNull(), err
	}
	names := map[string]string{}
	favorites := map[string]bool{}
	nameRows, err := db.Query(`SELECT performer_id, coalesce(name, ''), favorite FROM source_performer`)
	if err != nil {
		return jvNull(), err
	}
	for nameRows.Next() {
		var id, name string
		var favorite int64
		if err := nameRows.Scan(&id, &name, &favorite); err != nil {
			nameRows.Close()
			return jvNull(), err
		}
		names[id] = name
		favorites[id] = favorite != 0
	}
	nameRows.Close()
	answers, err := readMatchupAnswers(db)
	if err != nil {
		return jvNull(), err
	}
	answerCounts := matchupAnswerCounts(answers)
	answeredPairs := map[string]bool{}
	pairRows, err := db.Query(`SELECT DISTINCT left_performer_id, right_performer_id FROM performer_matchup`)
	if err != nil {
		return jvNull(), err
	}
	for pairRows.Next() {
		var a, b string
		if err := pairRows.Scan(&a, &b); err != nil {
			pairRows.Close()
			return jvNull(), err
		}
		answeredPairs[pairKey(a, b)] = true
	}
	pairRows.Close()

	// reach is how much of For You an answer about a performer can move:
	// the rank weight of every pick they are in. An answer moves the
	// performer's whole value, so a shared pick counts in full for each.
	members := map[string][]string{}
	reach := map[string]float64{}
	for _, sceneID := range pool {
		for _, performerID := range scenePerformers[sceneID] {
			reach[performerID] += poolWeight[sceneID]
			members[performerID] = append(members[performerID], sceneID)
		}
	}
	// How settled a performer is, for picking questions, counts only what
	// you showed: viewing and earlier answers. A Stash favourite or rating
	// lends the model confidence but says nothing about whether you still
	// watch them, so a favourite you rarely watch stays an open question.
	candidate := func(performerID string) matchupCandidate {
		value, confidence, learnedConfidence := 0.0, 0.0, 0.0
		if preference := affinities.get(performerID); preference.kind == jObj {
			value = pythonFloatOr(preference.get("affinity"), 0)
			learnedConfidence = pythonFloatOr(preference.get("affinity_details").get("learned_confidence"), 0)
		}
		confidence = math.Max(learnedConfidence, performerMatchupConfidence(answerCounts[performerID]))
		share := 0.0
		if totalWeight > 0 {
			share = reach[performerID] / totalWeight
		}
		// share is the performer's part of For You's rank weight.
		return matchupCandidate{
			performerID: performerID, name: names[performerID],
			value: value, confidence: confidence, reach: share,
			members: members[performerID], library: library[performerID],
			answers:          int64(answerCounts[performerID]),
			untestedFavorite: favorites[performerID] && learnedConfidence < performerMatchupUntestedFavorite,
			placed:           answerCounts[performerID] >= rankedAt,
		}
	}

	used := map[string]bool{}
	pairs := jvArr()
	// add describes a pair and keeps it when both sides have scenes of their
	// own to judge from.
	add := func(a, b matchupCandidate, kind, contextScene string, shared int, worth float64) error {
		rotation := 0
		if a.performerID == placeID {
			rotation = placeRotation
		}
		left, leftOwn, err := matchupSide(db, a, b.performerID, rotation, hidden)
		if err != nil || leftOwn == 0 {
			return err
		}
		right, rightOwn, err := matchupSide(db, b, a.performerID, 0, hidden)
		if err != nil || rightOwn == 0 {
			return err
		}
		used[a.performerID], used[b.performerID] = true, true
		pair := jvObj(jvKey("kind", jvStr(kind)), jvKey("left", left), jvKey("right", right),
			jvKey("worth", jvFloat(worth)), jvKey("shared_scenes", jvInt(int64(shared))))
		if contextScene != "" {
			pair.set("context_scene_id", jvStr(contextScene))
		}
		pairs.arr = append(pairs.arr, pair)
		return nil
	}
	available := func(id string) bool { return !skip(id) && !used[id] }

	// Co-stars: two performers in the same picked or played scene. Viewing
	// credits both alike, so only an answer can tell them apart.
	type costar struct {
		a, b          string
		weight        float64
		shared        int
		context       string
		contextWeight float64
		worth         float64
	}
	costars := map[string]*costar{}
	for _, sceneID := range sortedStringKeys(sceneWeight) {
		cast := scenePerformers[sceneID]
		if len(cast) < 2 || len(cast) > 4 {
			continue
		}
		w := sceneWeight[sceneID]
		for i := 0; i < len(cast); i++ {
			for j := i + 1; j < len(cast); j++ {
				key := pairKey(cast[i], cast[j])
				c := costars[key]
				if c == nil {
					c = &costar{a: cast[i], b: cast[j]}
					costars[key] = c
				}
				c.weight += w
				c.shared++
				// Prefer a For You pick as the scene shown for context.
				if score := w + poolWeight[sceneID]; score > c.contextWeight {
					c.context, c.contextWeight = sceneID, score
				}
			}
		}
	}
	// Every pair, co-star or not, ranks on one scale: how much of For You the
	// answer can move (each side's reach times how far its estimate can
	// still move), then, as a tie-breaker, how close the two estimates are,
	// so the answer is not foregone.
	movable := matchupMovable
	pairWorth := func(a, b matchupCandidate) float64 {
		ambiguity := 1 / (1 + mathAbs(a.value-b.value)/performerMatchupCloseness)
		worth := (movable(a) + movable(b)) * (0.5 + 0.5*ambiguity)
		// Linking to someone already answered lets the fit carry the answer
		// along the chain to everyone they were compared with.
		if (a.answers > 0) != (b.answers > 0) {
			worth *= performerMatchupLinkBonus
		}
		return worth
	}
	// addFocusPair puts the asked-for performer against the opponent whose
	// estimate is closest (so the answer is not foregone), co-stars first,
	// then the performers For You leans on most. Pairs already answered are
	// left out.
	addFocusPair := func(id string) error {
		f := candidate(id)
		var opponents []string
		for _, c := range costars {
			if c.a == id {
				opponents = append(opponents, c.b)
			} else if c.b == id {
				opponents = append(opponents, c.a)
			}
		}
		sort.Strings(opponents)
		costarCount := len(opponents)
		for _, other := range sortedStringKeys(members) {
			opponents = append(opponents, other)
		}
		type scored struct {
			id     string
			worth  float64
			costar bool
		}
		var scoredOpponents []scored
		seen := map[string]bool{}
		for i, other := range opponents {
			if other == id || seen[other] || skip(other) || answeredPairs[pairKey(id, other)] {
				continue
			}
			seen[other] = true
			o := candidate(other)
			if o.library < 1 {
				continue
			}
			ambiguity := 1 / (1 + mathAbs(f.value-o.value)/performerMatchupCloseness)
			worth := ambiguity * (1 + movable(o))
			if i < costarCount {
				worth *= performerMatchupFocusCostarBonus
			}
			scoredOpponents = append(scoredOpponents, scored{other, worth, i < costarCount})
		}
		sort.SliceStable(scoredOpponents, func(i, j int) bool { return scoredOpponents[i].worth > scoredOpponents[j].worth })
		// The first opponent where both sides have scenes of their own.
		for _, o := range scoredOpponents {
			kind, context, shared := "cross", "", 0
			if c := costars[pairKey(id, o.id)]; o.costar && c != nil {
				kind, context, shared = "costar", c.context, c.shared
			}
			before := len(pairs.arr)
			if err := add(f, candidate(o.id), kind, context, shared, o.worth); err != nil {
				return err
			}
			if len(pairs.arr) > before {
				return nil
			}
		}
		return nil
	}
	if placeID != "" {
		for _, other := range placeOpponents {
			kind, context, shared := "cross", "", 0
			if c := costars[pairKey(placeID, other)]; c != nil {
				kind, context, shared = "costar", c.context, c.shared
			}
			if err := add(candidate(placeID), candidate(other), kind, context, shared, 0); err != nil {
				return jvNull(), err
			}
			if len(pairs.arr) > 0 {
				pairs.arr[0].set("placement", jvBool(true))
				break
			}
		}
		marks, err := performerStashMarks(db)
		if err != nil {
			return jvNull(), err
		}
		var shown []string
		for _, pair := range pairs.arr {
			shown = append(shown, pair.get("left").get("performer_id").asString(), pair.get("right").get("performer_id").asString())
		}
		// No confidence meter here: it refits every answer, and a run's
		// steps don't change it (the page keeps the last one).
		return jvObj(
			jvKey("schema_version", jvInt(apiSchemaVersion)),
			jvKey("items", pairs),
			jvKey("ladder", matchupLadder(answers, affinities, names, marks, library, shown, matchupRankedAnswers(settings))),
		), nil
	}
	type rankedPair struct {
		a, b    matchupCandidate
		kind    string
		context string
		shared  int
		worth   float64
	}
	var ranked []rankedPair
	for key, c := range costars {
		ownA := library[c.a] - int64(c.shared)
		ownB := library[c.b] - int64(c.shared)
		if ownA < 1 || ownB < 1 || answeredPairs[key] || skip(c.a) || skip(c.b) {
			continue
		}
		a, b := candidate(c.a), candidate(c.b)
		if movable(a)+movable(b) <= 0 {
			continue // neither performer is in For You: the answer moves nothing seen
		}
		if mathAbs(a.value-b.value) >= performerMatchupForegoneGap && !a.untestedFavorite && !b.untestedFavorite {
			continue // viewing already says who the draw is (a favourite's flag does not)
		}
		// A co-star answer also moves the credit of the shared scenes, more
		// so the more evidence they hold.
		worth := pairWorth(a, b) * (1 + math.Log2(1+c.weight))
		ranked = append(ranked, rankedPair{a, b, "costar", c.context, c.shared, worth})
	}
	// Across the library: the performers an answer moves most, each pair of
	// them a candidate.
	var singles []matchupCandidate
	for _, performerID := range sortedStringKeys(members) {
		c := candidate(performerID)
		if c.library < performerMatchupMinLibrary || skip(performerID) || movable(c) <= 0 {
			continue
		}
		singles = append(singles, c)
	}
	sort.SliceStable(singles, func(i, j int) bool {
		if movable(singles[i]) != movable(singles[j]) {
			return movable(singles[i]) > movable(singles[j])
		}
		return singles[i].performerID < singles[j].performerID
	})
	if len(singles) > performerMatchupCrossPool {
		singles = singles[:performerMatchupCrossPool]
	}
	for i := range singles {
		for j := i + 1; j < len(singles); j++ {
			a, b := singles[i], singles[j]
			key := pairKey(a.performerID, b.performerID)
			if answeredPairs[key] || costars[key] != nil {
				continue // a co-star pair ranks above with its scene
			}
			ranked = append(ranked, rankedPair{a, b, "cross", "", 0, pairWorth(a, b)})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].worth != ranked[j].worth {
			return ranked[i].worth > ranked[j].worth
		}
		return pairKey(ranked[i].a.performerID, ranked[i].b.performerID) <
			pairKey(ranked[j].a.performerID, ranked[j].b.performerID)
	})
	// Alternate kinds, co-star first: cross pairs reach more but would use
	// up the performers co-star pairs need, and a co-star answer is the
	// firmer one (it also moves the shared scenes' credit).
	if focusID != "" {
		if err := addFocusPair(focusID); err != nil {
			return jvNull(), err
		}
	}
	queues := map[string][]rankedPair{}
	for _, r := range ranked {
		queues[r.kind] = append(queues[r.kind], r)
	}
	order := []string{"costar", "cross"}
	for turn := 0; int64(len(pairs.arr)) < limit && (len(queues["costar"]) > 0 || len(queues["cross"]) > 0); turn++ {
		kind := order[turn%2]
		for len(queues[kind]) > 0 {
			r := queues[kind][0]
			queues[kind] = queues[kind][1:]
			if !available(r.a.performerID) || !available(r.b.performerID) {
				continue
			}
			if err := add(r.a, r.b, r.kind, r.context, r.shared, r.worth); err != nil {
				return jvNull(), err
			}
			break
		}
	}
	var shown []string
	for _, pair := range pairs.arr {
		shown = append(shown, pair.get("left").get("performer_id").asString(), pair.get("right").get("performer_id").asString())
	}
	marks, err := performerStashMarks(db)
	if err != nil {
		return jvNull(), err
	}
	ladder := matchupLadder(answers, affinities, names, marks, library, shown, matchupRankedAnswers(settings))
	// Nobody left out can be placed, so "ranking done" doesn't wait for them.
	for id := range leftOut {
		delete(reach, id)
	}
	targets := matchupRankingTargets(reach, affinities, names)
	confidence, err := matchupConfidence(db, modelID, answers)
	if err != nil {
		return jvNull(), err
	}
	return jvObj(
		jvKey("schema_version", jvInt(apiSchemaVersion)),
		jvKey("pool_size", jvInt(int64(len(pool)))),
		jvKey("items", pairs),
		jvKey("ladder", ladder),
		jvKey("confidence", confidence),
		jvKey("ranking_targets", targets),
		jvKey("left_out_performer_ids", jvStrList(sortedStringKeys(leftOut))),
	), nil
}

// performerMatchupRankingTargets: the page's "ranking done" covers this many
// performers, those with the most weight in For You.
const performerMatchupRankingTargets = 100

// matchupRankingTargets lists the performers whose placement counts toward
// "ranking done", with how far viewing alone already places each (learned
// confidence); the page adds answers on top, so progress moves per answer.
func matchupRankingTargets(reach map[string]float64, affinities jVal, names map[string]string) jVal {
	ids := make([]string, 0, len(reach))
	for id := range reach {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if reach[ids[i]] != reach[ids[j]] {
			return reach[ids[i]] > reach[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > performerMatchupRankingTargets {
		ids = ids[:performerMatchupRankingTargets]
	}
	out := jvArr()
	for _, id := range ids {
		viewing, value := 0.0, 0.0
		if preference := affinities.get(id); preference.kind == jObj {
			viewing = pythonFloatOr(preference.get("affinity_details").get("learned_confidence"), 0)
			value = pythonFloatOr(preference.get("affinity"), 0)
		}
		out.arr = append(out.arr, jvObj(jvKey("performer_id", jvStr(id)), jvKey("name", jvStr(names[id])),
			jvKey("value", jvFloat(value)), jvKey("viewing_confidence", jvFloat(viewing))))
	}
	return out
}

// matchupPredictability: for each decided answer, fit every other answer
// and check whether the result predicts it. The share predicted is how far
// the ladder already agrees with the user's picks.
func matchupPredictability(answers []matchupAnswer, anchors map[string]float64) (predicted, decided int) {
	return matchupPredictabilityWith(answers, anchors, performerMatchupWarmSweeps)
}

// matchupPredictabilityWith: each held-out refit starts from the fit with
// every answer and runs `sweeps` sweeps (performerMatchupSweeps from zero
// when sweeps < 0, the plain definition). Started warm, 4 sweeps land on the
// same count as 50 from zero; on ~900 answers that is 0.1 s instead of 5 s.
func matchupPredictabilityWith(answers []matchupAnswer, anchors map[string]float64, sweeps int) (predicted, decided int) {
	fit := newMatchupFit(answers, anchors)
	full := fit.solve(nil, performerMatchupSweeps, -1)
	work := make([]float64, len(full))
	for i, held := range answers {
		if held.leftScore == 0.5 {
			continue
		}
		var offsets []float64
		if sweeps < 0 {
			offsets = fit.solve(nil, performerMatchupSweeps, i)
		} else {
			copy(work, full)
			offsets = fit.solve(work, sweeps, i)
		}
		l, r := fit.index[held.left], fit.index[held.right]
		clamp := func(v float64) float64 { return math.Max(-performerMatchupBound, math.Min(performerMatchupBound, v)) }
		gap := fit.anchor[l] + clamp(offsets[l]) - fit.anchor[r] - clamp(offsets[r])
		decided++
		// Level (within what a warm start leaves over) predicts nothing.
		if (gap > 0) == (held.leftScore == 1) && math.Abs(gap) > performerMatchupLevel {
			predicted++
		}
	}
	return predicted, decided
}

// matchupFit is fitMatchupOffsets over integer ids, built once so many
// refits (each leaving one answer out) skip the string maps.
type matchupFit struct {
	index       map[string]int
	anchor      []float64
	left, right []int
	score       []float64
	involved    [][]int
}

func newMatchupFit(answers []matchupAnswer, anchors map[string]float64) *matchupFit {
	f := &matchupFit{index: map[string]int{}}
	id := func(name string) int {
		if at, ok := f.index[name]; ok {
			return at
		}
		f.index[name] = len(f.anchor)
		f.anchor = append(f.anchor, anchors[name])
		f.involved = append(f.involved, nil)
		return len(f.anchor) - 1
	}
	for i, a := range answers {
		l, r := id(a.left), id(a.right)
		f.left, f.right, f.score = append(f.left, l), append(f.right, r), append(f.score, a.leftScore)
		f.involved[l] = append(f.involved[l], i)
		f.involved[r] = append(f.involved[r], i)
	}
	return f
}

// solve runs `sweeps` sweeps from `offsets` (nil: zero), without answer
// `skip` (-1: none). Performers are visited in name order, as in
// fitMatchupOffsets.
func (f *matchupFit) solve(offsets []float64, sweeps, skip int) []float64 {
	if offsets == nil {
		offsets = make([]float64, len(f.anchor))
	}
	order := make([]string, 0, len(f.index))
	for name := range f.index {
		order = append(order, name)
	}
	sort.Strings(order)
	for sweep := 0; sweep < sweeps; sweep++ {
		for _, name := range order {
			p := f.index[name]
			gradient := 2 * performerMatchupRidge * offsets[p]
			curvature := 2 * performerMatchupRidge
			for _, i := range f.involved[p] {
				if i == skip {
					continue
				}
				opponent, score := f.right[i], f.score[i]
				if p == f.right[i] {
					opponent, score = f.left[i], 1-f.score[i]
				}
				x := performerMatchupScale * (f.anchor[p] + offsets[p] - f.anchor[opponent] - offsets[opponent])
				expected := 1 / (1 + math.Exp(-x))
				gradient -= performerMatchupScale * (score - expected)
				curvature += performerMatchupScale * performerMatchupScale * expected * (1 - expected)
			}
			offsets[p] -= gradient / curvature
		}
	}
	return offsets
}

// matchupKnownOrderings counts performer pairs whose order the decided
// answers settle: asked directly, or implied by a chain (A over B over C).
func matchupKnownOrderings(answers []matchupAnswer) int {
	beats := map[string][]string{}
	for _, a := range answers {
		switch a.leftScore {
		case 1:
			beats[a.left] = append(beats[a.left], a.right)
		case 0:
			beats[a.right] = append(beats[a.right], a.left)
		}
	}
	known := map[string]bool{}
	for start := range beats {
		seen := map[string]bool{}
		stack := append([]string(nil), beats[start]...)
		for len(stack) > 0 {
			current := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[current] || current == start {
				continue
			}
			seen[current] = true
			known[pairKey(start, current)] = true
			stack = append(stack, beats[current]...)
		}
	}
	return len(known)
}

// matchupConfidence reports how settled the ladder is, for the page's meter.
func matchupConfidence(db dbx, modelID string, answers []matchupAnswer) (jVal, error) {
	learned, err := matchupLearned(db, modelID)
	if err != nil {
		return jvNull(), err
	}
	rows, err := db.Query(`SELECT p.performer_id, p.favorite, `+ownPerformerRatingSQL+` FROM `+ownPerformerRatingFrom+`
WHERE p.performer_id IN (SELECT value FROM json_each(?))`, jsonIDs(sortedStringKeys(matchupAnswerCounts(answers))))
	if err != nil {
		return jvNull(), err
	}
	anchors := map[string]float64{}
	for rows.Next() {
		var id string
		var favorite int64
		var rating sql.NullInt64
		if err := rows.Scan(&id, &favorite, &rating); err != nil {
			rows.Close()
			return jvNull(), err
		}
		anchors[id] = learned[id] + performerPrior(favorite != 0, float64(rating.Int64), rating.Valid).value
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), err
	}
	for id, value := range learned {
		if _, ok := anchors[id]; !ok {
			anchors[id] = value
		}
	}
	predicted, decided := matchupPredictability(answers, anchors)
	return jvObj(
		jvKey("predicted", jvInt(int64(predicted))),
		jvKey("decided", jvInt(int64(decided))),
		jvKey("known_orderings", jvInt(int64(matchupKnownOrderings(answers)))),
	), nil
}

// matchupLadder is every answered performer plus the ones in extra, best
// liked first: the blended value's order, moved to agree with the answers
// (orderByAnswers). The page shows it next to the question and re-sorts it
// after each answer.
func matchupLadder(answers []matchupAnswer, affinities jVal, names map[string]string, marks map[string]stashMark, library map[string]int64, extra []string, rankedAt int) jVal {
	counts := matchupAnswerCounts(answers)
	ids := map[string]bool{}
	for id := range counts {
		ids[id] = true
	}
	for _, id := range extra {
		ids[id] = true
	}
	type rung struct {
		id    string
		value float64
	}
	var rungs []rung
	for id := range ids {
		value := 0.0
		if preference := affinities.get(id); preference.kind == jObj {
			value = pythonFloatOr(preference.get("affinity"), 0)
		}
		rungs = append(rungs, rung{id, value})
	}
	sort.Slice(rungs, func(i, j int) bool {
		if rungs[i].value != rungs[j].value {
			return rungs[i].value > rungs[j].value
		}
		return rungs[i].id < rungs[j].id
	})
	// The model's order, then moved to agree with your answers: a pick you
	// make shows on the ladder, and a placement run lands where it found.
	value := map[string]float64{}
	order := make([]string, len(rungs))
	for i, r := range rungs {
		order[i] = r.id
		value[r.id] = r.value
	}
	order = orderByAnswers(order, answers)
	for i, id := range order {
		rungs[i] = rung{id, value[id]}
	}
	gaps := ladderStashGaps(order, marks)
	record := matchupRecords(answers)
	results := matchupResults(answers)
	out := jvArr()
	for _, r := range rungs {
		rec := record[r.id]
		rung := jvObj(
			jvKey("performer_id", jvStr(r.id)),
			jvKey("name", jvStr(names[r.id])),
			jvKey("value", jvFloat(r.value)),
			jvKey("answers", jvInt(int64(counts[r.id]))),
			jvKey("wins", jvInt(rec.wins)),
			jvKey("losses", jvInt(rec.losses)),
			jvKey("ties", jvInt(rec.ties)),
			jvKey("results", jvStr(results[r.id])),
			jvKey("library_scenes", jvInt(library[r.id])),
		)
		if mark, ok := marks[r.id]; ok {
			if mark.hasRating {
				rung.set("rating100", jvInt(mark.rating100))
			}
			if mark.curatorRating > 0 {
				rung.set("curator_rating100", jvInt(mark.curatorRating))
			}
			rung.set("favorite", jvBool(mark.favorite))
		}
		if gap, ok := gaps[r.id]; ok {
			rung.set("stash_gap", jvFloat(math.Round(gap*100)/100))
			// Ranked by your answers: they outrank what Stash says, so it is
			// no longer a disagreement to check.
			if counts[r.id] >= float64(rankedAt) {
				gap = 0
			}
			switch {
			case gap >= performerMatchupStashGap:
				rung.set("disagrees", jvStr("above"))
			case gap <= -performerMatchupStashGap:
				rung.set("disagrees", jvStr("below"))
			}
		}
		out.arr = append(out.arr, rung)
	}
	return out
}

// ladderPasses: rounds of moving each answered performer to their best
// place; a few settle a ladder whose answers mostly agree.
const ladderPasses = 3

// orderByAnswers turns an order (best first) into the ladder: each performer
// with answers moves to the place that goes against the fewest of their
// answers (above everyone they beat, below everyone who beat them), and of
// equally good places, the one nearest where they were. Of two answers about
// the same pair only the newest counts. Whoever was answered
// about most recently moves first (answers are oldest first), so after a
// placement run it is the placed performer who moves, not their opponents.
// Everyone without answers, or whose answers already agree, keeps the order
// they came in.
func orderByAnswers(order []string, answers []matchupAnswer) []string {
	type result struct {
		opponent string
		score    float64 // 1: they beat the opponent, 0: lost, 0.5: tie
	}
	// Asked about the same pair again, the newest answer is the one that
	// counts here: you may have changed your mind.
	newest := map[string]int{}
	for i, a := range answers {
		newest[pairKey(a.left, a.right)] = i
	}
	byPerformer := map[string][]result{}
	latest := map[string]int{}
	for i, a := range answers {
		if newest[pairKey(a.left, a.right)] != i {
			continue
		}
		byPerformer[a.left] = append(byPerformer[a.left], result{a.right, a.leftScore})
		byPerformer[a.right] = append(byPerformer[a.right], result{a.left, 1 - a.leftScore})
		latest[a.left], latest[a.right] = i, i
	}
	var turns []string
	for _, id := range order {
		if len(byPerformer[id]) > 0 {
			turns = append(turns, id)
		}
	}
	sort.SliceStable(turns, func(i, j int) bool { return latest[turns[i]] > latest[turns[j]] })
	out := append([]string(nil), order...)
	for pass := 0; pass < ladderPasses; pass++ {
		moved := false
		for _, id := range turns {
			results := byPerformer[id]
			from := -1
			rest := make([]string, 0, len(out)-1)
			for i, other := range out {
				if other == id {
					from = i
					continue
				}
				rest = append(rest, other)
			}
			if from < 0 {
				continue
			}
			at := map[string]int{}
			for i, other := range rest {
				at[other] = i
			}
			// cost[p]: answers broken by putting them at place p (above rest[p]).
			cost := make([]float64, len(rest)+1)
			for _, r := range results {
				q, ok := at[r.opponent]
				if !ok || r.score == 0.5 {
					continue
				}
				if r.score == 1 { // must be above: any place after q breaks it
					for p := q + 1; p <= len(rest); p++ {
						cost[p]++
					}
				} else { // must be below: any place at or before q breaks it
					for p := 0; p <= q; p++ {
						cost[p]++
					}
				}
			}
			best := from
			for p := range cost {
				if cost[p] < cost[best] || (cost[p] == cost[best] && absInt(p-from) < absInt(best-from)) {
					best = p
				}
			}
			if best != from {
				moved = true
			}
			out = append(rest[:best:best], append([]string{id}, rest[best:]...)...)
		}
		if !moved {
			break
		}
	}
	return out
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// performerLibraryCounts counts each performer's available library scenes.
func performerLibraryCounts(db dbx) (map[string]int64, error) {
	rows, err := db.Query(`SELECT sp.performer_id, count(*) FROM scene_performer sp
WHERE EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = sp.scene_id AND f.available = 1)
GROUP BY sp.performer_id`)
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

// stashMark is what Stash itself says about a performer: a rating (by hand
// or from a ranking plugin) and the favourite flag.
type stashMark struct {
	rating100     int64
	hasRating     bool
	favorite      bool
	curatorRating int64 // a rating Curator wrote that Stash still holds (0: none)
}

// performerStashMarks reads every rated or favourite performer.
// performerStashMarks: favourites and your own ratings (not ones Curator
// wrote from the ladder); curatorRating is a rating Curator wrote that Stash
// still holds, shown apart on the ladder page.
func performerStashMarks(db dbx) (map[string]stashMark, error) {
	rows, err := db.Query(`SELECT p.performer_id, p.favorite, ` + ownPerformerRatingSQL + `,
  CASE WHEN w.performer_id IS NOT NULL AND p.rating100 IS w.written_rating100 THEN w.written_rating100 END
FROM ` + ownPerformerRatingFrom + `
WHERE p.favorite != 0 OR p.rating100 IS NOT NULL OR w.performer_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	marks := map[string]stashMark{}
	for rows.Next() {
		var id string
		var favorite int64
		var rating, written sql.NullInt64
		if err := rows.Scan(&id, &favorite, &rating, &written); err != nil {
			return nil, err
		}
		marks[id] = stashMark{rating100: rating.Int64, hasRating: rating.Valid, favorite: favorite != 0, curatorRating: written.Int64}
	}
	return marks, rows.Err()
}

// ladderStashGaps compares the ladder (best first) with what Stash says, over
// the performers on it that Stash rates or favourites: how many places of
// that group separate a performer's ladder place from the places Stash gives
// them, as a share of the group. Positive: the ladder has them higher than
// Stash does. Stash ties span a range of places and any place inside it
// agrees, so a group Stash cannot tell apart disagrees with nothing.
func ladderStashGaps(order []string, marks map[string]stashMark) map[string]float64 {
	type entry struct {
		id         string
		stash      float64
		ladderRank int
	}
	var group []entry
	for _, id := range order {
		if mark, ok := marks[id]; ok && (mark.favorite || mark.hasRating) {
			group = append(group, entry{id, performerPrior(mark.favorite, float64(mark.rating100), mark.hasRating).value, len(group)})
		}
	}
	n := len(group)
	if n < performerMatchupStashGroup {
		return nil
	}
	byStash := append([]entry(nil), group...)
	sort.SliceStable(byStash, func(i, j int) bool { return byStash[i].stash > byStash[j].stash })
	type span struct{ first, last int }
	stashPlaces := map[string]span{}
	for i := 0; i < n; {
		j := i
		for j < n && byStash[j].stash == byStash[i].stash {
			j++
		}
		for k := i; k < j; k++ {
			stashPlaces[byStash[k].id] = span{i, j - 1}
		}
		i = j
	}
	gaps := map[string]float64{}
	for _, e := range group {
		places, gap := stashPlaces[e.id], 0
		if e.ladderRank < places.first {
			gap = places.first - e.ladderRank
		} else if e.ladderRank > places.last {
			gap = places.last - e.ladderRank
		}
		gaps[e.id] = float64(gap) / float64(n-1)
	}
	return gaps
}

// currentMatchupLadder reads what matchupLadder needs under the published
// model; submit and undo return it so the page re-sorts at once, before the
// next model build (answers reach the prior immediately; learned values
// follow with the build). It leaves out the confidence meter, which refits
// every answer and would hold up each pick; the page's next fetch brings it.
func currentMatchupLadder(db dbx, extra []string, rankedAt int) (jVal, error) {
	modelID, err := currentModelID(db)
	if err != nil || modelID == "" {
		return jvArr(), err
	}
	answers, err := readMatchupAnswers(db)
	if err != nil {
		return jvNull(), err
	}
	affinities, err := performerAffinities(db, modelID)
	if err != nil {
		return jvNull(), err
	}
	names := map[string]string{}
	rows, err := db.Query(`SELECT performer_id, coalesce(name, '') FROM source_performer`)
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
	marks, err := performerStashMarks(db)
	if err != nil {
		return jvNull(), err
	}
	library, err := performerLibraryCounts(db)
	if err != nil {
		return jvNull(), err
	}
	return matchupLadder(answers, affinities, names, marks, library, extra, rankedAt), nil
}

func stringColumn(db dbx, query string) ([]string, error) {
	return stringColumnArgs(db, query)
}

func stringColumnArgs(db dbx, query string, args ...any) ([]string, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, rows.Err()
}

// matchupExample is one candidate example scene: its cast size and whether
// it is one of the performer's For You picks.
type matchupExample struct {
	id   string
	cast int64
	pick bool
}

// orderMatchupExamples puts the scenes that show the performer most on their
// own first: fewest performers first, so a solo scene beats a group scene even
// when only the group scene is a For You pick; picks first within a cast size.
func orderMatchupExamples(scenes []matchupExample) {
	sort.SliceStable(scenes, func(i, j int) bool {
		if scenes[i].cast != scenes[j].cast {
			return scenes[i].cast < scenes[j].cast
		}
		return scenes[i].pick && !scenes[j].pick
	})
}

// matchupSide describes one performer with example scenes from their
// available library scenes, never one that also has the opponent (see
// orderMatchupExamples) and hidden ones only when there is nothing else. It
// also returns how many scenes of their own there are, hidden ones included.
func matchupSide(db dbx, c matchupCandidate, opponent string, rotation int, hidden map[string]bool) (jVal, int64, error) {
	picks := map[string]bool{}
	for _, sceneID := range c.members {
		picks[sceneID] = true
	}
	rows, err := db.Query(`
SELECT sp.scene_id,
       (SELECT count(*) FROM scene_performer x WHERE x.scene_id = sp.scene_id),
       EXISTS(SELECT 1 FROM scene_performer o WHERE o.scene_id = sp.scene_id AND o.performer_id = ?)
FROM scene_performer sp
WHERE sp.performer_id = ?
  AND EXISTS(SELECT 1 FROM source_file f WHERE f.scene_id = sp.scene_id AND f.available = 1)
ORDER BY sp.scene_id`, opponent, c.performerID)
	if err != nil {
		return jvNull(), 0, err
	}
	var scenes []matchupExample
	for rows.Next() {
		var s matchupExample
		var withOpponent bool
		if err := rows.Scan(&s.id, &s.cast, &withOpponent); err != nil {
			rows.Close()
			return jvNull(), 0, err
		}
		if !withOpponent {
			s.pick = picks[s.id]
			scenes = append(scenes, s)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return jvNull(), 0, err
	}
	orderMatchupExamples(scenes)
	own := int64(len(scenes))
	scenes = matchupClips(scenes, hidden, func(s matchupExample) string { return s.id })
	// rotation: a placement run shows its performer again and again, so each
	// step starts a set further along their scenes (wrapping around).
	if n := len(scenes); rotation > 0 && n > performerMatchupExamples {
		start := (rotation * performerMatchupExamples) % n
		scenes = append(scenes[start:], scenes[:start]...)
	}
	out := jvArr()
	for _, s := range scenes {
		if len(out.arr) >= performerMatchupExamples {
			break
		}
		out.arr = append(out.arr, jvStr(s.id))
	}
	return jvObj(
		jvKey("performer_id", jvStr(c.performerID)),
		jvKey("name", jvStr(c.name)),
		jvKey("value", jvFloat(c.value)),
		jvKey("confidence", jvFloat(c.confidence)),
		jvKey("reach", jvFloat(c.reach)),
		jvKey("pool_scenes", jvInt(int64(len(c.members)))),
		jvKey("library_scenes", jvInt(c.library)),
		jvKey("own_scenes", jvInt(own)),
		jvKey("answers", jvInt(c.answers)),
		jvKey("untested_favorite", jvBool(c.untestedFavorite)),
		jvKey("examples", out),
	), own, nil
}

func opSubmitPerformerMatchup(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "submit_performer_matchup",
		func(settings jVal) (jVal, error) {
			args := payload.get("args")
			left := strings.TrimSpace(pythonStrOrEmpty(args.get("left_performer_id")))
			right := strings.TrimSpace(pythonStrOrEmpty(args.get("right_performer_id")))
			outcome := pythonStrOrEmpty(args.get("outcome"))
			if left == "" || right == "" || left == right {
				return jvNull(), fmt.Errorf("a matchup needs two different performers")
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
INSERT INTO performer_matchup(left_performer_id, right_performer_id, outcome, occurred_at_ms)
VALUES (?, ?, ?, ?)`, left, right, outcome, at); err != nil {
					return err
				}
				return coordinatorRequest(conn, "performer_matchup", at)
			})
			if err != nil {
				return jvNull(), err
			}
			ladder, err := currentMatchupLadder(db, []string{left, right}, matchupRankedAnswers(settings))
			if err != nil {
				return jvNull(), err
			}
			return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("recorded", jvBool(true)),
				jvKey("ladder", ladder)), nil
		})
}

// opUndoPerformerMatchup removes one answer: matchup_id, or the latest.
func opUndoPerformerMatchup(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "undo_performer_matchup",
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
				err = db.QueryRow(`SELECT matchup_id, left_performer_id, right_performer_id, outcome
FROM performer_matchup WHERE matchup_id=?`, matchupID).Scan(&matchupID, &left, &right, &outcome)
			} else {
				err = db.QueryRow(`SELECT matchup_id, left_performer_id, right_performer_id, outcome
FROM performer_matchup ORDER BY matchup_id DESC LIMIT 1`).Scan(&matchupID, &left, &right, &outcome)
			}
			if err == sql.ErrNoRows {
				return jvObj(jvKey("schema_version", jvInt(apiSchemaVersion)), jvKey("removed", jvNull())), nil
			}
			if err != nil {
				return jvNull(), err
			}
			at := nowMs()
			err = withTxn(db, func(conn *sql.Conn) error {
				if _, err := conn.ExecContext(context.Background(), `DELETE FROM performer_matchup WHERE matchup_id=?`, matchupID); err != nil {
					return err
				}
				return coordinatorRequest(conn, "performer_matchup", at)
			})
			if err != nil {
				return jvNull(), err
			}
			ladder, err := currentMatchupLadder(db, []string{left, right}, matchupRankedAnswers(settings))
			if err != nil {
				return jvNull(), err
			}
			return jvObj(
				jvKey("schema_version", jvInt(apiSchemaVersion)),
				jvKey("removed", jvObj(
					jvKey("matchup_id", jvInt(matchupID)),
					jvKey("left_performer_id", jvStr(left)),
					jvKey("right_performer_id", jvStr(right)),
					jvKey("outcome", jvStr(outcome)),
				)),
				jvKey("ladder", ladder),
			), nil
		})
}

// opListPerformerMatchups lists answers, newest first, for review.
func opListPerformerMatchups(pluginDir string, payload jVal) (jVal, error) {
	return profiledOperation(pluginDir, payload, "list_performer_matchups",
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
			rows, err := db.Query(`SELECT m.matchup_id, m.left_performer_id, coalesce(l.name, ''),
       m.right_performer_id, coalesce(r.name, ''), m.outcome, m.occurred_at_ms
FROM performer_matchup m
LEFT JOIN source_performer l ON l.performer_id = m.left_performer_id
LEFT JOIN source_performer r ON r.performer_id = m.right_performer_id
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
					jvKey("left", jvObj(jvKey("performer_id", jvStr(left)), jvKey("name", jvStr(leftName)))),
					jvKey("right", jvObj(jvKey("performer_id", jvStr(right)), jvKey("name", jvStr(rightName)))),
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
