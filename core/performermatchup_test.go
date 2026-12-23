package main

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"testing"
)

// Mirrors test_matchup_fit_weighs_opponents_ties_and_chains.
func TestMatchupFitWeighsOpponentsTiesAndChains(t *testing.T) {
	win := func(a, b string) matchupAnswer { return matchupAnswer{a, b, 1} }
	// One answer between even performers is a moderate, symmetric step.
	even := matchupOffsets([]matchupAnswer{win("a", "b")}, nil)
	if even["a"] < 0.03 || even["a"] > 0.04 || math.Abs(even["a"]+even["b"]) > 1e-12 {
		t.Fatalf("even answer = %v", even)
	}
	// An upset (beating someone valued much higher) moves more than a
	// foregone answer (beating someone valued much lower).
	upset := matchupOffsets([]matchupAnswer{win("a", "b")}, map[string]float64{"b": 0.3})
	foregone := matchupOffsets([]matchupAnswer{win("a", "b")}, map[string]float64{"a": 0.3})
	if !(upset["a"] > 2*even["a"] && foregone["a"] < even["a"]/2) {
		t.Fatalf("upset %v, foregone %v", upset, foregone)
	}
	// A tie barely moves two performers already close, and pulls together
	// two the ladder puts far apart.
	close := matchupOffsets([]matchupAnswer{{"a", "b", 0.5}}, map[string]float64{"a": 0.01})
	far := matchupOffsets([]matchupAnswer{{"a", "b", 0.5}}, map[string]float64{"a": 0.3})
	if !(math.Abs(close["a"]) < 0.005 && far["a"] < -0.03 && far["b"] > 0.03) {
		t.Fatalf("close tie = %v, far tie = %v", close, far)
	}
	// Two wins and a tie against someone far lower narrow the gap (what such
	// answers say) but keep the order.
	mixed := matchupOffsets([]matchupAnswer{win("a", "b"), win("a", "b"), {"a", "b", 0.5}}, map[string]float64{"a": 0.5})
	if gap := 0.5 + mixed["a"] - mixed["b"]; !(gap < 0.5 && gap > 0.2) {
		t.Fatalf("wins and a tie = %v", mixed)
	}
	// Chains: A > B and B > C put A above C without asking.
	chain := matchupOffsets([]matchupAnswer{win("a", "b"), win("b", "c")}, nil)
	if !(chain["a"] > chain["b"] && chain["b"] > chain["c"]) {
		t.Fatalf("chain = %v", chain)
	}
	// Bounded however many answers agree.
	var many []matchupAnswer
	for i := 0; i < 100; i++ {
		many = append(many, win("a", "b"))
	}
	if bounded := matchupOffsets(many, map[string]float64{"b": 1}); bounded["a"] > performerMatchupBound {
		t.Fatalf("unbounded = %v", bounded)
	}
}

// A matchup answer must change the model_id, or the build reuses the
// previous model and the answer never reaches scoring.
func TestMatchupAnswersChangeTheEvidenceFingerprint(t *testing.T) {
	db, _ := openTempDB(t)
	if err := migrate(db, 1); err != nil {
		t.Fatal(err)
	}
	before, err := modelEvidenceFingerprint(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO performer_matchup(left_performer_id, right_performer_id, outcome, occurred_at_ms)
VALUES ('a', 'b', 'left', 1)`); err != nil {
		t.Fatal(err)
	}
	after, err := modelEvidenceFingerprint(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if before == after {
		t.Fatal("evidence fingerprint ignores matchup answers")
	}
}

// One answer is a moderate step and repeats firm it up toward the floor.
// Mirrors test_co_star_share_grows_with_repeated_answers.
func TestCoStarShareGrowsWithRepeatedAnswers(t *testing.T) {
	for n, want := range map[float64]float64{1: 0.625, 2: 0.5, 3: 0.4375} {
		if got := coStarShare(n); math.Abs(got-want) > 1e-12 {
			t.Errorf("coStarShare(%v) = %v, want %v", n, got, want)
		}
	}
	if coStarShare(1000) < performerMatchupLoserCredit {
		t.Error("share fell below the floor")
	}
}

// The ladder meter: how many decided answers the rest predict, and how many
// orderings the answers settle (asked or implied by a chain).
func TestMatchupConfidenceMeasures(t *testing.T) {
	win := func(a, b string) matchupAnswer { return matchupAnswer{a, b, 1} }
	answers := []matchupAnswer{win("a", "b"), win("b", "c"), win("a", "c"), {"c", "d", 0.5}}
	// Held out, a>c follows from the chain a>b>c; a>b and b>c each leave
	// the two level, so only one of the three is predicted. Ties don't count.
	predicted, decided := matchupPredictability(answers, nil)
	if decided != 3 || predicted != 1 {
		t.Fatalf("predicted %d of %d", predicted, decided)
	}
	// Viewing that already orders them predicts the rest too.
	predicted, _ = matchupPredictability(answers, map[string]float64{"a": 0.2, "b": 0.1, "c": 0})
	if predicted != 3 {
		t.Fatalf("with anchors: predicted %d of 3", predicted)
	}
	// A contradiction (c over a) is not predicted.
	predicted, decided = matchupPredictability(append(answers, win("c", "a")), map[string]float64{"a": 0.2, "b": 0.1, "c": 0})
	if decided != 4 || predicted != 3 {
		t.Fatalf("with a contradiction: predicted %d of %d", predicted, decided)
	}
	if known := matchupKnownOrderings(answers); known != 3 {
		t.Fatalf("known orderings = %d, want 3 (a>b, b>c, a>c)", known)
	}
	if known := matchupKnownOrderings([]matchupAnswer{win("a", "b"), win("b", "c")}); known != 3 {
		t.Fatalf("chain known orderings = %d, want 3", known)
	}
}

// A placed star, in many of your picks, gives way to an open performer in
// a few: the boxes still to fill come first.
func TestMatchupPlacedPerformersGiveWay(t *testing.T) {
	star := matchupCandidate{reach: 0.05, confidence: performerMatchupConfidence(3), answers: 3, placed: true}
	open := matchupCandidate{reach: 0.012, confidence: 0.2}
	if matchupMovable(star) >= matchupMovable(open) {
		t.Fatalf("placed star %.4f should weigh less than open performer %.4f", matchupMovable(star), matchupMovable(open))
	}
	unplacedStar := star
	unplacedStar.placed = false
	if matchupMovable(unplacedStar) <= matchupMovable(open) {
		t.Fatalf("an unplaced star still comes first")
	}
}

func TestMatchupExamplesShowThePerformerAlone(t *testing.T) {
	scenes := []matchupExample{
		{id: "group-pick", cast: 4, pick: true},
		{id: "duo", cast: 2},
		{id: "solo", cast: 1},
		{id: "duo-pick", cast: 2, pick: true},
		{id: "solo-pick", cast: 1, pick: true},
	}
	orderMatchupExamples(scenes)
	var got []string
	for _, s := range scenes {
		got = append(got, s.id)
	}
	want := []string{"solo-pick", "solo", "duo-pick", "duo", "group-pick"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestLadderStashGapsFlagClimbersAndSinkers(t *testing.T) {
	rated := func(r int64) stashMark { return stashMark{rating100: r, hasRating: true} }
	marks := map[string]stashMark{
		"a": rated(100), "b": rated(90), "c": rated(80), "d": rated(70),
		"e": rated(60), "low": rated(20), "fav": {favorite: true},
	}
	// The ladder puts a 20-rated performer on top and a favourite last.
	order := []string{"low", "a", "b", "unrated", "c", "d", "e", "fav"}
	gaps := ladderStashGaps(order, marks)
	if _, ok := gaps["unrated"]; ok {
		t.Fatal("an unrated non-favourite has nothing to disagree with")
	}
	if gaps["low"] < performerMatchupStashGap {
		t.Fatalf("low climbed far above its rating: gap %.2f", gaps["low"])
	}
	if gaps["fav"] > -performerMatchupStashGap {
		t.Fatalf("a favourite at the bottom sank: gap %.2f", gaps["fav"])
	}
	if math.Abs(gaps["c"]) >= performerMatchupStashGap {
		t.Fatalf("c sits where its rating puts it: gap %.2f", gaps["c"])
	}
}

func TestLadderStashGapsIgnoreGroupsStashCannotOrder(t *testing.T) {
	marks := map[string]stashMark{}
	order := []string{}
	for _, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		marks[id] = stashMark{favorite: true}
		order = append(order, id)
	}
	for id, gap := range ladderStashGaps(order, marks) {
		if gap != 0 {
			t.Fatalf("all favourites tie, so %s cannot disagree: gap %.2f", id, gap)
		}
	}
	if gaps := ladderStashGaps(order[:3], marks); gaps != nil {
		t.Fatalf("too few to compare: %v", gaps)
	}
}

func TestLadderFollowsAnswers(t *testing.T) {
	order := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	// A placement run for h (last): lost to c, beat e, lost to d.
	answers := []matchupAnswer{{"h", "e", 1}, {"c", "h", 1}, {"d", "h", 1}}
	got := fmt.Sprint(orderByAnswers(order, answers))
	if want := "[a b c d h e f g]"; got != want {
		t.Fatalf("placed: %s, want %s", got, want)
	}
	// Answers that already agree, and performers without any, stay put.
	if got := fmt.Sprint(orderByAnswers(order, []matchupAnswer{{"a", "g", 1}, {"b", "c", 0.5}})); got != fmt.Sprint(order) {
		t.Fatalf("agreeing answers moved the ladder: %s", got)
	}
	// A contradiction settles on the fewest broken answers, nearest home.
	cycle := []matchupAnswer{{"a", "b", 1}, {"b", "c", 1}, {"c", "a", 1}}
	if got := fmt.Sprint(orderByAnswers([]string{"a", "b", "c"}, cycle)); got != "[a b c]" {
		t.Fatalf("cycle: %s", got)
	}
}

func TestLadderUsesTheNewestAnswerForAPair(t *testing.T) {
	// Lost to a first, then beat a: the newest answer puts b above a.
	answers := []matchupAnswer{{"a", "b", 1}, {"b", "a", 1}}
	if got := fmt.Sprint(orderByAnswers([]string{"a", "b", "c"}, answers)); got != "[b a c]" {
		t.Fatalf("changed mind: %s", got)
	}
}

func TestLadderCarriesTheLatestResultsInOrder(t *testing.T) {
	answers := []matchupAnswer{{"a", "b", 0}, {"b", "a", 0.5}, {"a", "c", 1}}
	for i := 0; i < matchupRecentResults; i++ {
		answers = append(answers, matchupAnswer{"d", "c", 1})
	}
	got := map[string]string{}
	for _, rung := range matchupLadder(answers, jvObj(), map[string]string{}, nil, map[string]int64{}, []string{"new"}, 5).arr {
		got[rung.get("performer_id").asString()] = rung.get("results").asString()
	}
	// c's first loss has dropped off the front.
	want := map[string]string{"a": "LTW", "b": "WT", "c": "LLLLLLLLLL", "d": "WWWWWWWWWW", "new": ""}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("results: %v, want %v", got, want)
	}
}

func TestPlacedPerformersAreNoLongerFlagged(t *testing.T) {
	rated := func(r int64) stashMark { return stashMark{rating100: r, hasRating: true} }
	marks := map[string]stashMark{"low": rated(10), "a": rated(100), "b": rated(90), "c": rated(80), "d": rated(70), "e": rated(60)}
	var answers []matchupAnswer
	for _, other := range []string{"a", "b", "c", "d", "e"} {
		answers = append(answers, matchupAnswer{"low", other, 1})
	}
	ladder := matchupLadder(answers, jvObj(), map[string]string{}, marks, map[string]int64{}, nil, performerMatchupPlacedAnswers)
	for _, rung := range ladder.arr {
		if rung.get("performer_id").asString() == "low" && rung.get("disagrees").kind != jNull {
			t.Fatalf("placed by five answers, yet flagged: %v", rung.get("disagrees").asString())
		}
	}
}

// The held-out refits start from the full fit and stop after a few sweeps;
// they must count the same as refitting each one from zero.
func TestMatchupPredictabilityWarmStartMatchesTheFullRefit(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	strength := map[string]float64{}
	anchors := map[string]float64{}
	var ids []string
	for i := 0; i < 60; i++ {
		id := strconv.Itoa(i)
		ids = append(ids, id)
		strength[id] = rng.NormFloat64()
		if i%3 == 0 {
			anchors[id] = rng.Float64()*0.4 - 0.2
		}
	}
	var answers []matchupAnswer
	for len(answers) < 400 {
		a, b := ids[rng.Intn(len(ids))], ids[rng.Intn(len(ids))]
		if a == b {
			continue
		}
		score := 0.0
		if rng.Float64() < 1/(1+math.Exp(strength[b]-strength[a])) {
			score = 1
		}
		if rng.Float64() < 0.05 {
			score = 0.5
		}
		answers = append(answers, matchupAnswer{a, b, score})
	}
	wantP, wantD := matchupPredictabilityWith(answers, anchors, -1)
	gotP, gotD := matchupPredictability(answers, anchors)
	if gotP != wantP || gotD != wantD {
		t.Fatalf("warm start: %d of %d, full refit: %d of %d", gotP, gotD, wantP, wantD)
	}
}

func TestMatchupRankedAnswersReadsTheLadderSetting(t *testing.T) {
	cases := []struct {
		settings jVal
		want     int
	}{
		{jvObj(), performerMatchupPlacedAnswers},
		{jvObj(jvKey("ladderRankedAnswers", jvStr("10"))), 10},
		{jvObj(jvKey("ladderRankedAnswers", jvStr(" 3 "))), 3},
		{jvObj(jvKey("ladderRankedAnswers", jvStr("7"))), performerMatchupPlacedAnswers},
		{jvObj(jvKey("ladderRankedAnswers", jvStr(""))), performerMatchupPlacedAnswers},
	}
	for _, c := range cases {
		if got := matchupRankedAnswers(c.settings); got != c.want {
			t.Errorf("matchupRankedAnswers(%v) = %d, want %d", c.settings, got, c.want)
		}
	}
}
