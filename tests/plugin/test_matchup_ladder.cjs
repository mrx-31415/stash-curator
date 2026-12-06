const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

const context = { window: {}, Math, Number, Object, JSON, React: { createContext: (value) => ({ value }) } };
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
  const done = vm.runInContext(
    source.slice(source.indexOf("  const MATCHUP_PLACED_ANSWERS"), source.indexOf("  function MatchupProgress(")) + "; matchupRankingDone",
    vm.createContext({ Math, Number })
  );
  const targets = [
    { performer_id: "a", viewing_confidence: 0.9 },
    { performer_id: "b", viewing_confidence: 0 },
    { performer_id: "c", viewing_confidence: 0.2 },
    { performer_id: "d", viewing_confidence: 0 },
  ];
  const ladder = [{ performer_id: "b", answers: 5 }, { performer_id: "c", answers: 1 }, { performer_id: "x", answers: 5 }];
  // a: settled by viewing (0.9), b: five answers, c: one answer (partial
  // viewing confidence doesn't count), d: nothing yet.
  assert.ok(Math.abs(done(targets, ladder) - (100 * (1 + 1 + 1 / 5 + 0)) / 4) < 1e-9);
  assert.equal(done([], ladder), null);
  // One more answer about d moves it forward.
  assert.ok(done(targets, [...ladder, { performer_id: "d", answers: 1 }]) > done(targets, ladder));
}
