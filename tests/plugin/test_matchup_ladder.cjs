const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

const context = { window: {}, MATCHUP_PLACED_ANSWERS: 5, matchupRankedAnswers: () => 5, Math, Number, Object, JSON, React: { createContext: (value) => ({ value }) } };
vm.createContext(context);
vm.runInContext(
  source.slice(source.indexOf("  // Performer matchups: two performers"), source.indexOf("  function matchupSideLine(")),
  context
);
const { ladderLayout, ladderWithPair } = context;

// Arrays built inside the vm context compare by value via JSON.
const same = (actual, expected) => assert.equal(JSON.stringify(actual), JSON.stringify(expected));

const ladder = Array.from({ length: 20 }, (_, i) => ({ performer_id: `p${i}`, name: `P${i}`, value: 1 - i / 20, answers: 1 }));

// Whole rail: one row per rung, in ladder order.
{
  const whole = ladderLayout(ladder, ["p10", "p11"], "rail", "whole");
  assert.equal(whole.pos.p0, 0);
  assert.equal(whole.pos.p19, 19 * 46);
  assert.equal(whole.size, 20 * 46);
  assert.equal(whole.gaps.length, 0);
}

// Around the pair: the pair's rungs and their neighbours (3 on the rail by
// default), with the rest folded into "n more" gaps that count what they hide.
{
  const around = ladderLayout(ladder, ["p10", "p11"], "rail", "window");
  const visible = ladder.filter((rung) => around.shown[rung.performer_id]).map((rung) => rung.performer_id);
  same(visible, ["p7", "p8", "p9", "p10", "p11", "p12", "p13", "p14"]);
  same(around.gaps.map((gap) => gap.hidden), [7, 5]);
  // A hidden rung sits where the next visible one starts, so it folds in place.
  assert.equal(around.pos.p2, around.pos.p7 - 22);
  assert.equal(around.pos.p7, 22);
  assert.equal(around.size, 8 * 46 + 2 * 22);
  // A tighter reach keeps fewer neighbours.
  const tight = ladderLayout(ladder, ["p3", "p15"], "rail", "window", 1);
  same(ladder.filter((rung) => tight.shown[rung.performer_id]).map((rung) => rung.performer_id), ["p2", "p3", "p4", "p14", "p15", "p16"]);
  // The strip keeps two neighbours.
  const strip = ladderLayout(ladder, ["p10", "p11"], "strip", "whole");
  assert.equal(ladder.filter((rung) => strip.shown[rung.performer_id]).length, 6);
}

// The rail's reach shrinks until both neighbourhoods fit its height.
{
  const fitted = vm.runInContext(source.slice(source.indexOf("  function fittedReach("), source.indexOf("  // The server ladder holds")) + "; fittedReach", context);
  assert.equal(fitted(0), 3);
  assert.equal(fitted(400), 1);
  assert.equal(fitted(700), 2);
  assert.equal(fitted(1000), 3);
  assert.equal(fitted(150), 0);
}

// A pair's newcomer is slotted in by value; one already there stays put.
{
  const pair = {
    left: { performer_id: "new", name: "New", value: 0.52, answers: 0 },
    right: { performer_id: "p3", name: "P3", value: 0.85, answers: 1 },
  };
  const shown = ladderWithPair(ladder, pair);
  assert.equal(shown.length, 21);
  assert.equal(shown.findIndex((rung) => rung.performer_id === "new"), 10);
  assert.equal(shown.filter((rung) => rung.performer_id === "p3").length, 1);
  assert.equal(ladderWithPair(ladder, null), ladder);
}

// "Why this?" names the performers an answer was against.
{
  const note = vm.runInContext(
    source.slice(source.indexOf("  function namesList("), source.indexOf("  function MatchupEvidenceNote(")) + "; matchupNote",
    vm.createContext({})
  );
  assert.equal(note({ won: ["A", "B", "C", "A"], lost: ["D"], even: [] }), "In your matchups: picked over A, B and 1 more · lost to D");
  assert.equal(note({ won: [], lost: [], even: ["E"] }), "In your matchups: about the same as E");
  assert.equal(note(undefined), "");
}

// "Ranking done": each top performer is placed after five answers, or
// already when viewing has settled them; the share is the mean.
{
  const ranking = vm.runInContext(
    source.slice(source.indexOf("  const MATCHUP_PLACED_ANSWERS"), source.indexOf("  function MatchupProgress(")) + "; ({ matchupRankingDone, noteMatchupRanked, matchupRankedFrom })",
    vm.createContext({ Math, Number, window: {} })
  );
  const done = ranking.matchupRankingDone;
  const targets = [
    { performer_id: "a", viewing_confidence: 0.9 },
    { performer_id: "b", viewing_confidence: 0 },
    { performer_id: "c", viewing_confidence: 0.2 },
    { performer_id: "d", viewing_confidence: 0 },
  ];
  const ladder = [{ performer_id: "b", answers: 5 }, { performer_id: "c", answers: 1 }, { performer_id: "x", answers: 5 }];
  // Matchups only: a (well known from viewing, no answers) is empty, b has
  // five answers, c one, d nothing yet.
  assert.ok(Math.abs(done(targets, ladder) - (100 * (0 + 1 + 1 / 5 + 0)) / 4) < 1e-9);
  assert.equal(done([], ladder), null);
  // One more answer about d moves it forward.
  assert.ok(done(targets, [...ladder, { performer_id: "d", answers: 1 }]) > done(targets, ladder));
  // The ladder's ranked number: 5 unless the setting says 1, 3, 5, 10 or 20.
  assert.equal(ranking.matchupRankedFrom({}), 5);
  assert.equal(ranking.matchupRankedFrom({ ladderRankedAnswers: "10" }), 10);
  assert.equal(ranking.matchupRankedFrom({ ladderRankedAnswers: "7" }), 5);
  // Ranked after 1: c's one answer fills its box.
  ranking.noteMatchupRanked(1);
  assert.ok(Math.abs(done(targets, ladder) - 50) < 1e-9);
  ranking.noteMatchupRanked(5);
}

// Fill the ladder: the least answered first, then the longest since their
// last answer, then the most scenes; the Who filter applies to the roster.
{
  const { rankQueue, rankProgress, rosterAfterRun, rosterInPool } = context;
  const roster = [
    { id: "a", answers: 4, last_answered_ms: 50, library_scenes: 9, favorite: true },
    { id: "b", answers: 0, last_answered_ms: 0, library_scenes: 2, favorite: false },
    { id: "c", answers: 2, last_answered_ms: 300, library_scenes: 5, favorite: false, rating100: 80 },
    { id: "d", answers: 2, last_answered_ms: 100, library_scenes: 1, favorite: false },
    { id: "e", answers: 0, last_answered_ms: 0, library_scenes: 7, favorite: true },
  ];
  same(rankQueue(roster).map((entry) => entry.id), ["e", "b", "d", "c", "a"]);
  same(rankQueue(roster, new Set(["e"]), 2).map((entry) => entry.id), ["b", "d"]);
  same(rankProgress(roster, 3), { ranked: 1, total: 5 });
  same(rankProgress(roster, 1), { ranked: 3, total: 5 });
  // A run of 3 picks ranks b and moves it behind the others.
  const after = rosterAfterRun(roster, "b", 3, 400);
  same(rankProgress(after, 3), { ranked: 2, total: 5 });
  same(rankQueue(after).map((entry) => entry.id), ["e", "d", "c", "b", "a"]);
  same(roster.filter((entry) => rosterInPool(entry, "favourites", null)).map((entry) => entry.id), ["a", "e"]);
  same(roster.filter((entry) => rosterInPool(entry, "rated", null)).map((entry) => entry.id), ["c"]);
  same(roster.filter((entry) => rosterInPool(entry, "all", new Set(["b", "c"]))).map((entry) => entry.id), ["b", "c"]);
  same(roster.filter((entry) => rosterInPool(entry, "all", "loading")).length, 5);
}

// Pairs: everyone gets an estimated spot (the ladder's order, the rest by
// learned value), and the least answered meets an unsettled neighbour.
{
  const { estimatedOrder, fillPairPlan, rosterAfterAnswer, crownPairKey } = context;
  const ladder = [{ performer_id: "a", value: 0.5 }, { performer_id: "c", value: 0.1 }, { performer_id: "x", value: 0.05 }];
  const entries = [
    { id: "a", answers: 6, value: 0.5 }, { id: "c", answers: 5, value: 0.1 },
    { id: "n1", answers: 0, value: 0.3, library_scenes: 4 }, { id: "n2", answers: 1, value: -0.2 }, { id: "n3", answers: 0, value: 0.3, library_scenes: 9 },
  ];
  // x isn't in the pool; n3 has more scenes than n1 at the same value.
  same(estimatedOrder(ladder, entries), ["a", "n3", "n1", "c", "n2"]);
  const order = estimatedOrder(ladder, entries);
  const near = () => 0.99; // never the far jump; the last of the 3 least answered
  // Least answered: n1, n3 (0 answers), then n2. Picks n2 (last of three),
  // whose unsettled neighbours come first: n1, n3 (0 answers) before c.
  same(fillPairPlan(entries, order, 3, new Set(), new Set(), near), { id: "n2", opponents: ["n1", "n3", "c", "a"] });
  // A pair met before goes behind new ones; a queued pair is left out.
  same(fillPairPlan(entries, order, 3, new Set([crownPairKey("n2", "n1")]), new Set([crownPairKey("n2", "c")]), near).opponents, ["n3", "a", "n1"]);
  // Answers lift a low-value rung high (z, value 0.01, is #2). A newcomer
  // worth 0.2 goes in as far down as three rungs worth more (a, b, c), not
  // above the first lower one (z): that was the "#2 on your ladder, then
  // much lower" card.
  const { ladderWithPair } = context;
  const lifted = [{ performer_id: "a", value: 0.5 }, { performer_id: "z", value: 0.01 }, { performer_id: "b", value: 0.4 }, { performer_id: "c", value: 0.3 }, { performer_id: "d", value: 0.1 }];
  const newcomer = { performer_id: "n", name: "N", value: 0.2 };
  same(ladderWithPair(lifted, { left: newcomer, right: { performer_id: "a" } }).map((rung) => rung.performer_id), ["a", "z", "b", "n", "c", "d"]);
  // With the server's places it goes where the server puts it (below c).
  const places = new Map([["a", 0], ["z", 1], ["b", 2], ["c", 3], ["n", 4], ["d", 5]]);
  same(ladderWithPair(lifted, { left: newcomer, right: { performer_id: "a" } }, places).map((rung) => rung.performer_id), ["a", "z", "b", "c", "n", "d"]);
  same(estimatedOrder(lifted, [...lifted.map((rung) => ({ id: rung.performer_id, place: places.get(rung.performer_id) })), { id: "n", place: 4, value: 0.2 }]), ["a", "z", "b", "c", "n", "d"]);
  // Chosen in Up next: they go first even with more answers than others.
  same(fillPairPlan(entries, order, 3, new Set(), new Set(), near, "c").id, "c");
  // A tournament from the whole library: everyone in their estimated
  // order, ladder rungs kept as they are, newcomers as rungs from the roster.
  const { libraryLadder } = context;
  const lib = libraryLadder(ladder, entries);
  same(lib.map((rung) => rung.performer_id), ["a", "n3", "n1", "c", "n2"]);
  assert.equal(lib[0], ladder[0]);
  same([lib[1].answers, lib[1].library_scenes], [0, 9]);
  // Mix it up: someone already in a queued pair isn't the next to start,
  // unless nobody else is left.
  same(fillPairPlan(entries, order, 3, new Set(), new Set(), near, null, new Set(["n2"])).id, "c");
  same(fillPairPlan(entries, order, 3, new Set(), new Set(), near, null, new Set(entries.map((e) => e.id))).id, "n2");
  same(rosterAfterAnswer(entries, ["n1", "a"], 5).filter((e) => e.last_answered_ms === 5).map((e) => [e.id, e.answers]), [["a", 7], ["n1", 1]]);
  // The server's ladder sets answers and results; who left it has none.
  const { rosterWithLadder } = context;
  same(rosterWithLadder([{ id: "a", answers: 7, results: "W" }, { id: "b", answers: 1, results: "L", name: "B" }], [{ performer_id: "a", answers: 6, results: "WLT" }]),
    [{ id: "a", answers: 6, results: "WLT" }, { id: "b", answers: 0, results: "", name: "B" }]);
  assert.equal(rosterWithLadder(entries, null), entries);
}

// Placement runs climb from where the performer is.
{
  const { placementRun, placementOpponents, placementAfter, stashDisagreements, stashMarkText } = context;
  const first = (run) => placementOpponents(run)[0];
  let run = placementRun({ id: "p7", name: "P7" }, ladder);
  assert.equal(run.order.length, 19, "the placed performer is not their own opponent");
  assert.equal(run.start, 7);
  // Up: the one just above, then 2 and 4 places up while winning.
  assert.equal(first(run), "p6");
  run = placementAfter(run, "p6", "won");
  assert.equal(first(run), "p5");
  run = placementAfter(run, "p5", "won");
  assert.equal(first(run), "p3");
  // A loss brackets them between p3 and p5: the gap is halved.
  run = placementAfter(run, "p3", "lost");
  assert.equal(first(run), "p4");
  run = placementAfter(run, "p4", "won");
  same(placementOpponents(run), []);
  assert.equal(run.lo, 4, "placed right above p4");
  // Already in the right place: lose to the one above, beat the one below.
  let stay = placementRun({ id: "p7", name: "P7" }, ladder);
  stay = placementAfter(stay, "p6", "lost");
  assert.equal(first(stay), "p8", "a first loss checks downward");
  stay = placementAfter(stay, "p8", "won");
  same(placementOpponents(stay), []);
  assert.equal(stay.lo, 7);
  // Someone new starts in the middle; the top performer checks downward.
  assert.equal(first(placementRun({ id: "new", name: "New" }, ladder)), "p10");
  assert.equal(first(placementRun({ id: "p0", name: "P0" }, ladder)), "p1");
  // A skipped opponent isn't asked again; its neighbour is.
  assert.notEqual(first({ ...placementRun({ id: "p7", name: "P7" }, ladder), skipped: ["p6"] }), "p6");
  // A tie places them right there.
  same(placementOpponents(placementAfter(placementRun({ id: "p7", name: "P7" }, ladder), "p6", "tie")), []);
  // Every pattern of answers ends, within about twice log2 of the ladder.
  for (const start of ["p0", "p7", "p19", "new"]) {
    for (const answers of [["won"], ["lost"], ["won", "lost"], ["lost", "won"], ["won", "won", "lost"]]) {
      let r = placementRun({ id: start, name: start }, ladder);
      let i = 0;
      while (placementOpponents(r).length) r = placementAfter(r, first(r), answers[i++ % answers.length]);
      assert.ok(r.picks <= 12, `${start} ${answers}: ${r.picks} picks`);
      assert.ok(r.lo === r.hi && r.lo >= 0 && r.lo <= r.order.length);
    }
  }
  same(stashDisagreements([
    { performer_id: "a", disagrees: "above", stash_gap: 0.5 },
    { performer_id: "b" },
    { performer_id: "c", disagrees: "below", stash_gap: -0.9 },
  ]).map((rung) => rung.performer_id), ["c", "a"]);
  assert.equal(stashMarkText({ favorite: true, rating100: 85 }), "♥ ★85");
  assert.equal(stashMarkText({ favorite: false }), "");
}

// A finished run says where the ladder has them now and who is right below.
{
  const { placementRun, placementSummary } = context;
  const run = placementRun({ id: "p19", name: "P19" }, ladder);
  const moved = [...ladder.slice(0, 3), ladder[19], ...ladder.slice(3, 19)];
  same(placementSummary(run, moved), { now: 3, text: "P19 climbed from #20 to #4, just above P3." });
  same(placementSummary(placementRun({ id: "p0", name: "P0" }, ladder), [...ladder.slice(1, 5), ladder[0], ...ladder.slice(5)]),
    { now: 4, text: "P0 moved down from #1 to #5, just above P5." });
  same(placementSummary(run, ladder), { now: 19, text: "P19 stays at #20, at the bottom: your picks agree with their place." });
  const fresh = placementRun({ id: "new", name: "New" }, ladder);
  same(placementSummary(fresh, [ladder[0], { performer_id: "new", name: "New" }, ...ladder.slice(1)]), { now: 1, text: "New is now #2 on your ladder, just above P1." });
}

// After a climb: favourites, high ratings and big catalogues low on the ladder.
{
  const { climbSuggestions, placementRun, placementAfter } = context;
  const rungs = Array.from({ length: 20 }, (_, i) => ({ performer_id: `s${i}`, name: `S${i}`, library_scenes: 5 }));
  rungs[2].favorite = true; // high already: not suggested
  rungs[15].favorite = true;
  rungs[18].rating100 = 95;
  rungs[12].library_scenes = 80;
  rungs[19].rating100 = 40; // a low rating is no reason
  const picks = climbSuggestions(rungs);
  same(picks.map((item) => item.performer_id), ["s15", "s18", "s12"]);
  assert.equal(picks[0].reason, "Favourite, at #16");
  assert.equal(picks[1].reason, "Rated 95, at #19");
  same(climbSuggestions(rungs, new Set(["s15"])).map((item) => item.performer_id), ["s18", "s12"]);
  // Wins in a row build a streak; a loss resets it.
  let run = placementRun({ id: "p7", name: "P7" }, ladder);
  run = placementAfter(run, "p6", "won");
  run = placementAfter(run, "p5", "won");
  assert.equal(run.streak, 2);
  assert.equal(placementAfter(run, "p3", "lost").streak, 0);
}

// Someone already placed by your answers isn't suggested again.
{
  const { climbSuggestions } = context;
  const rungs = Array.from({ length: 10 }, (_, i) => ({ performer_id: `t${i}`, name: `T${i}`, library_scenes: 5, answers: 0 }));
  rungs[8].favorite = true;
  rungs[9].favorite = true;
  rungs[9].answers = 6;
  same(climbSuggestions(rungs).map((item) => item.performer_id), ["t8"]);
}

// Hold the crown: the filter's top performer defends against dark horses
// they haven't met, the least likely first; a challenger who wins takes over.
{
  const { crownRun, crownAfter, crownSummary, matchupPool, runOpponents, newFaces } = context;
  const rungs = Array.from({ length: 14 }, (_, i) => ({ performer_id: `c${i}`, name: `C${i}`, favorite: i % 2 === 1, answers: i < 10 ? 6 : 0, library_scenes: i }));
  // c1 and c2 already lost to c0; c12 is a favourite rated 95 near the bottom.
  rungs[12].favorite = true;
  rungs[12].rating100 = 95;
  const met = new Set(["c0|c1", "c0|c2", "c3|c8"]);
  let run = crownRun(rungs, null, met);
  assert.equal(run.id, "c0");
  assert.equal(run.challengers.length, 10);
  assert.ok(!run.challengers.includes("c1") && !run.challengers.includes("c2"));
  assert.equal(run.challengers[run.challengers.length - 1], "c12"); // the most dangerous last
  const [first, second] = run.challengers;
  run = crownAfter(run, first, "won");
  run = crownAfter(run, second, "won");
  assert.equal(run.streak, 2);
  // c8 wins the crown and doesn't face c3, whom they've met.
  run = crownAfter({ ...run, challengers: ["c8", "c3", "c5"] }, "c8", "lost");
  assert.equal(run.id, "c8");
  assert.equal(run.start, 8);
  assert.equal(run.streak, 1);
  same(runOpponents(run), ["c5"]);
  run = crownAfter(run, "c5", "won");
  assert.equal(crownSummary(run).text, "C8 took the crown from C0 and held it against 1 more challenger.");
  // Only favourites: c1 defends against the other odd ones (and c12).
  const favourites = crownRun(rungs, matchupPool(rungs, "favourites"));
  assert.equal(favourites.id, "c1");
  same([...favourites.challengers].sort(), ["c11", "c12", "c13", "c3", "c5", "c7", "c9"]);
  let held = favourites;
  for (const id of favourites.challengers) held = crownAfter(held, id, "won");
  assert.equal(crownSummary(held).text, "C1 held the crown against all 7 challengers.");
  assert.equal(crownRun(rungs.slice(0, 1)), null);
  // Everyone met: the most dangerous rematches.
  same(crownRun(rungs.slice(0, 3), null, new Set(["c0|c1", "c0|c2"])).challengers, ["c2", "c1"]);
  assert.equal(matchupPool(rungs, "all"), null);
  // New faces: never answered about, most scenes first.
  same(newFaces(rungs).map((rung) => rung.performer_id), ["c13", "c12", "c11", "c10"]);
  same(newFaces(rungs, matchupPool(rungs, "others")).map((rung) => rung.performer_id), ["c10"]);
  // Performers the server leaves out aren't drawn, with or without a filter.
  const { matchupDrawPool } = context;
  assert.equal(matchupDrawPool(rungs, null, null), null);
  assert.equal(matchupDrawPool(rungs, null, new Set()), null);
  same(newFaces(rungs, matchupDrawPool(rungs, null, new Set(["c13"]))).map((rung) => rung.performer_id), ["c12", "c11", "c10"]);
  same([...matchupDrawPool(rungs, new Set(["c1", "c2"]), new Set(["c1"]))], ["c2"]);
}

// A climb asks only about who the filter lets in; places stay the ladder's own.
{
  const { placementRun, placementOpponents, placementAfter, runOpenIds } = context;
  const rungs = ["w0", "m1", "w2", "m3", "w4"].map((id) => ({ performer_id: id, name: id }));
  const women = new Set(["w0", "w2", "w4"]);
  let run = placementRun({ id: "w4", name: "w4" }, rungs, [], women);
  assert.equal(run.start, 4);
  same(placementOpponents(run), ["w2", "w0"]);
  same([...runOpenIds(run)], ["w0", "w2"]);
  run = placementAfter(run, "w2", "won");
  same(placementOpponents(run), ["w0"]);
  same(placementOpponents(placementRun({ id: "w4", name: "w4" }, rungs, [], new Set(["w4"]))), []);
  same(placementRun({ id: "w4", name: "w4" }, rungs).skipped, []);
}

// The Who filter: a base plus Stash-side ids (tags, studio), all must match.
{
  const { matchupPool, matchupPoolLabel, crownRun } = context;
  const rungs = [
    { performer_id: "a", name: "A", favorite: true }, { performer_id: "b", name: "B", favorite: false, rating100: 80 },
    { performer_id: "c", name: "C", favorite: true }, { performer_id: "d", name: "D", favorite: false },
  ];
  same([...matchupPool(rungs, "all", new Set(["b", "c", "x"]))], ["b", "c"]);
  same([...matchupPool(rungs, "favourites", new Set(["b", "c"]))], ["c"]);
  same([...matchupPool(rungs, "rated")], ["b"]);
  assert.equal(matchupPoolLabel({ base: "all", performerTag: null, sceneTag: null, studio: null }), "Everyone");
  assert.equal(matchupPoolLabel({ base: "favourites", performerTag: { id: "1", name: "Blonde" }, sceneTag: null, studio: { id: "2", name: "Acme" } }), "Favourites · tagged Blonde · in Acme");
  assert.equal(matchupPoolLabel({ base: "all", performerTag: null, sceneTag: { id: "3", name: "Rain" }, studio: null }), "in Rain scenes");
  assert.equal(matchupPoolLabel({ base: "all", gender: "FEMALE", performerTag: null, sceneTag: null, studio: null }), "Women");
  assert.equal(matchupPoolLabel({ base: "favourites", gender: "MALE", performerTag: { id: "1", name: "Blonde" }, sceneTag: null, studio: null }), "Favourites · Men · tagged Blonde");
  // Crowning someone else: they defend, the rest (top included) challenge.
  const run = crownRun(rungs, null, new Set(), 10, "c");
  assert.equal(run.id, "c");
  same([...run.challengers].sort(), ["a", "b", "d"]);
}

// Bracket: neighbours meet, earlier answers decide without asking, winners
// meet their neighbours, ties and unshowable pairs send the higher one on.
{
  const { bracketEntrants, bracketRun, bracketAfter, runOpponents, runWithout, bracketSummary, crownPairKey } = context;
  const rungs = Array.from({ length: 10 }, (_, i) => ({ performer_id: `b${i}`, name: `B${i}`, answers: 0, library_scenes: 10 - i }));
  same(bracketEntrants(rungs, null, 8, "top"), ["b0", "b1", "b2", "b3", "b4", "b5", "b6", "b7"]);
  same(bracketEntrants(rungs, null, 4, "random", 42), bracketEntrants(rungs, null, 4, "random", 42));
  // b0 beat b1 before: decided without asking.
  let run = bracketRun(["b0", "b1", "b2", "b3", "b4", "b5", "b6", "b7"], rungs, { [crownPairKey("b0", "b1")]: "b0" });
  assert.equal(run.earlier, 1);
  same(runOpponents(run), ["b3"]); // b2 v b3 is the first open match
  run = bracketAfter(run, "b3", "lost"); // b3 wins
  run = bracketAfter(run, "b5", "won"); // b4
  run = runWithout(run); // b6 v b7 can't be shown: b6 goes through
  // Semi-finals: winners of matches 1 and 2, of 3 and 4.
  same(run.rounds[1].map((m) => [m.a, m.b]), [["b0", "b3"], ["b4", "b6"]]);
  run = bracketAfter(run, "b3", "tie"); // a tie: b0 (higher) goes on
  run = bracketAfter(run, "b6", "lost"); // b6
  run = bracketAfter(run, "b6", "lost"); // final: b6 beats b0
  assert.equal(run.champion, "b6");
  same(runOpponents(run), []);
  assert.equal(run.picks, 5);
  assert.equal(bracketSummary(run).text, "B6 won your 8-performer tournament, beating B0 in the final.");
  // Everything decided earlier: done before any pick.
  const decided = bracketRun(["b0", "b1"], rungs, { [crownPairKey("b0", "b1")]: "b1" });
  assert.equal(decided.champion, "b1");
}

// Writing the ladder to Stash ratings, and putting the old ones back.
{
  const { ladderRatingPlan, ratingRestorePlan } = context;
  const rungs = [
    { performer_id: "r0", name: "R0" }, { performer_id: "r1", name: "R1" },
    { performer_id: "r2", name: "R2", curator_rating100: 60 }, { performer_id: "r3", name: "R3" },
    { performer_id: "r4", name: "R4" },
  ];
  // r1 rated elsewhere, r2 holds Curator's 60, r4 already at its new 20.
  const live = { r0: null, r1: 75, r2: 60, r3: null, r4: 20 };
  // Keeping your own: r1 is left alone; r2's 60 and r4's 20 are already right.
  same(ladderRatingPlan(rungs, live, true).map((item) => [item.performer_id, item.current, item.next]),
    [["r0", null, 100], ["r3", null, 40]]);
  same(ladderRatingPlan(rungs, live, false).map((item) => [item.performer_id, item.next]), [["r0", 100], ["r1", 80], ["r3", 40]]);
  same(ladderRatingPlan([rungs[0]], {}, true).map((item) => item.next), [100]);
  const writes = [
    { performer_id: "r0", original_rating100: null, written_rating100: 100 },
    { performer_id: "r1", original_rating100: 75, written_rating100: 80 },
  ];
  const plan = ratingRestorePlan(writes, { r0: 100, r1: 90 });
  same(plan.restore.map((write) => write.performer_id), ["r0"]);
  same(plan.changed.map((write) => write.performer_id), ["r1"]);
}

// Quick round: points (100 a pick, 50 a tie, up to 50 for speed) times the
// combo tier; quick picks build the combo, a tie, slow pick or skip breaks it.
{
  const [quickRoundAfter, quickTier] = vm.runInContext(source.slice(source.indexOf("  const QUICK_ROUND_MS"), source.indexOf("  const QUICK_BEST_KEY")) + "; [quickRoundAfter, quickTier]", context);
  let round = { answers: 0, combo: 0, best: 0, score: 0 };
  round = quickRoundAfter(round, { elapsed: 0, decisive: true }); // 150 x1
  assert.equal(round.score, 150);
  round = quickRoundAfter(round, { elapsed: 2000, decisive: true }); // 125 x1
  round = quickRoundAfter(round, { elapsed: 4000, decisive: true }); // 100 x2: Hot
  assert.equal(round.combo, 3);
  assert.equal(round.tierUp.mult, 2);
  assert.equal(round.score, 150 + 125 + 200);
  round = quickRoundAfter(round, { elapsed: 1000, decisive: false }); // a tie: (50 + 38) x1
  same([round.combo, round.gained], [0, 88]);
  round = quickRoundAfter(round, { elapsed: 5000, decisive: true }); // slow: 100, no combo
  same([round.combo, round.gained], [0, 100]);
  round = quickRoundAfter(round, { elapsed: 100, decisive: false, counted: false }); // skip
  same([round.answers, round.best, round.gained], [5, 3, 0]);
  same([quickTier(6).mult, quickTier(10).mult, quickTier(2).mult], [3, 4, 1]);
}

// Quick rounds stick to performers you know: answered, favourite, rated, or a
// top performer by viewing; within the filter when there is one.
{
  const { familiarPerformers } = context;
  const rungs = [
    { performer_id: "k1", answers: 2 }, { performer_id: "k2", answers: 0, favorite: true },
    { performer_id: "k3", answers: 0, rating100: 60 }, { performer_id: "k4", answers: 0 }, { performer_id: "k5", answers: 0 },
  ];
  same([...familiarPerformers(rungs, [{ performer_id: "k5" }])].sort(), ["k1", "k2", "k3", "k5"]);
  same([...familiarPerformers(rungs, [], new Set(["k1", "k4"]))], ["k1"]);
}

// Gender asks Stash for performers of that gender, intersected with the other parts.
(async () => {
  const { matchupPoolExtra, matchupPoolNarrowed } = context;
  assert.equal(matchupPoolNarrowed({ base: "all", gender: "FEMALE" }), true);
  assert.equal(matchupPoolNarrowed({ base: "all", gender: null }), false);
  const asked = [];
  context.stashQuery = async (_query, variables) => {
    asked.push(variables.f);
    const ids = variables.f.gender ? ["w1", "w2", "w3"] : ["w2", "m1"];
    return { findPerformers: { performers: ids.map((id) => ({ id })) } };
  };
  same([...await matchupPoolExtra({ base: "all", gender: "FEMALE", performerTag: null, sceneTag: null, studio: null })], ["w1", "w2", "w3"]);
  same(asked[0], { gender: { value: "FEMALE", modifier: "EQUALS" } });
  same([...await matchupPoolExtra({ base: "all", gender: "FEMALE", performerTag: { id: "7", name: "Blonde" }, sceneTag: null, studio: null })], ["w2"]);
  // Favourites and rated are looked up too, so people not on the ladder count.
  const { matchupPoolFiltered } = context;
  assert.equal(matchupPoolFiltered({ base: "favourites" }), true);
  assert.equal(matchupPoolFiltered({ base: "all", gender: "FEMALE" }), true);
  assert.equal(matchupPoolFiltered({ base: "all", gender: null }), false);
  asked.length = 0;
  for (const base of ["favourites", "others", "rated"]) await matchupPoolExtra({ base });
  same(asked, [{ filter_favorites: true }, { filter_favorites: false }, { rating100: { value: 0, modifier: "NOT_NULL" } }]);
})().catch((failure) => { console.error(failure); process.exit(1); });

// Settings → Sync ladder to Stash ratings: off writes nothing;
// on writes the answered performers whose Stash rating is out of date,
// recording each before setting it, and keeps ratings set elsewhere.
(async () => {
  const block = source.slice(source.indexOf("  // Writes planned ladder ratings"), source.indexOf("  // Curate -> Your ladder: every performer"));
  const calls = [];
  const sandbox = {
    settings: { ladderRatingSync: false },
    ladderRatingPlan: context.ladderRatingPlan,
    ratingRestorePlan: context.ratingRestorePlan,
    matchupRankedFrom: (settings) => ([1, 3, 5, 10, 20].includes(Number(settings?.ladderRankedAnswers)) ? Number(settings.ladderRankedAnswers) : 5),
    writes: [],
    setTimeout, clearTimeout,
    operation: async (args) => {
      calls.push(args.operation);
      if (args.operation === "get_performer_ladder") {
        return { ladder: [
          { performer_id: "a", name: "A", answers: 3 }, { performer_id: "b", name: "B", answers: 1 },
          { performer_id: "c", name: "C", answers: 2 }, { performer_id: "u", name: "U", answers: 0 },
        ], rating_writes: sandbox.writes };
      }
      if (args.operation === "clear_rating_writes") calls.push(args.items.map((item) => `${item.performer_id}:${item.rating100}`).join(","));
      if (args.operation === "record_rating_writes") calls.push(args.items.map((item) => `${item.performer_id}:${item.current_rating100}>${item.written_rating100}`).join(","));
      return {};
    },
    stashPerformerRatings: async () => ({ a: null, b: 55, c: 20 }),
    setStashPerformerRatings: async (items) => { calls.push(items.map((item) => `${item.id}=${item.rating100}`).join(",")); },
  };
  sandbox.getPluginSettings = async () => sandbox.settings;
  const sync = vm.runInNewContext(`${block}; syncLadderRatings`, sandbox);
  assert.equal(await sync(), 0);
  same(calls, []);
  sandbox.settings = { ladderRatingSync: true, ladderRatingSyncMinAnswers: "1" };
  // a (unrated) gets 100; b keeps the 55 set elsewhere; c already holds its 20;
  // u was never answered about.
  assert.equal(await sync(), 1);
  same(calls, ["get_performer_ladder", "record_rating_writes", "a:null>100", "a=100"]);
  // Matchups before a rating syncs: at 3, only a (3 answers) is rated; b
  // and c (1 and 2) wait.
  calls.length = 0;
  sandbox.settings = { ladderRatingSync: true, ladderRatingSyncMinAnswers: "3" };
  sandbox.stashPerformerRatings = async () => ({ a: null, b: null, c: null });
  assert.equal(await sync(), 1);
  same(calls, ["get_performer_ladder", "record_rating_writes", "a:null>100", "a=100"]);
  // Unset (or unknown): the ladder's ranked number, 5 by default, so nobody
  // here; ranked after 1, everyone answered about.
  calls.length = 0;
  sandbox.settings = { ladderRatingSync: true, ladderRatingSyncMinAnswers: "7" };
  assert.equal(await sync(), 0);
  sandbox.settings = { ladderRatingSync: true, ladderRankedAnswers: "1" };
  assert.equal(await sync(), 3);
  // Below the minimum after Curator rated them: b's 60 (still Curator's)
  // goes back to unrated; c's was changed in Stash since and stays. Both
  // writes are forgotten.
  calls.length = 0;
  sandbox.settings = { ladderRatingSync: true, ladderRatingSyncMinAnswers: "3" };
  sandbox.writes = [
    { performer_id: "a", original_rating100: null, written_rating100: 100 },
    { performer_id: "b", original_rating100: null, written_rating100: 60 },
    { performer_id: "c", original_rating100: 40, written_rating100: 20 },
  ];
  sandbox.stashPerformerRatings = async (ids) => Object.fromEntries(ids.map((id) => [id, { a: 100, b: 60, c: 70 }[id]]));
  assert.equal(await sync(), 1);
  same(calls, ["get_performer_ladder", "b=null", "clear_rating_writes", "b:null,c:70"]);
})().catch((failure) => { console.error(failure); process.exit(1); });
