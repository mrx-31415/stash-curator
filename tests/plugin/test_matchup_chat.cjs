const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

const slice = (from, to) => source.slice(source.indexOf(from), source.indexOf(to));
const store = {};
const context = {
  Math, Number, Object, JSON, Date, Map, Set, String, Array,
  localStorage: { getItem: (key) => store[key] ?? null, setItem: (key, value) => { store[key] = value; } },
};
vm.createContext(context);
vm.runInContext(slice("  const RANKING_RESULT_PICKS", "  // A liked trait the winner has"), context);
vm.runInContext(slice("  const RANKING_UPSET = 15;", "  function rankingWrap("), context);
vm.runInContext(slice("  // Curator's chat on the matchups page", "  // The matchup page, for performers or (a pilot) tags"), context);
const { matchupVerdict, matchupKicker, matchupChatSession, matchupChatTier, matchupChatNote, matchupChatUnnote, matchupChatRecord } = context;

const side = (id, extra = {}) => ({ performer_id: id, name: `Name ${id}`, confidence: 0.6, answers: 1, value: 0, ...extra });
const ladder = Array.from({ length: 40 }, (_, i) => ({ performer_id: `p${i}`, name: `Name p${i}`, value: 0.6 - i * 0.01, answers: 1 }));
const move = (rungs, id, to) => {
  const out = rungs.filter((rung) => rung.performer_id !== id);
  out.splice(to, 0, rungs.find((rung) => rung.performer_id === id));
  return out;
};

// Expected or not comes from the ladder before the pick.
assert.equal(matchupChatTier(ladder, side("p0"), side("p20")), "dependable");
assert.equal(matchupChatTier(ladder, side("p5"), side("p6")), "close");
assert.equal(matchupChatTier(ladder, side("p30"), side("p2")), "twist");
assert.equal(matchupChatTier(ladder, side("p30", { confidence: 0.1, answers: 0 }), side("p2", { confidence: 0.05, answers: 0 })), "unknown");

// Every line is filled in, whatever the situation, and the situational kinds
// show up where they apply and nowhere else.
{
  const kinds = new Map();
  const plays = new Map([
    ["p2", { plays: 12, scenes: 4, os: 3, last: Date.now() - 86400000, studios: new Map([["Studio", 7]]), played: new Set([1, 2]) }],
    ["p0", { plays: 9, scenes: 3, os: 2, last: Date.now() - 86400000, studios: new Map([["Studio", 7]]), played: new Set([3, 4]) }],
  ]);
  for (let run = 0; run < 3000; run += 1) {
    const session = matchupChatSession();
    session.plays = run % 2 ? plays : null;
    session.record = { p30: { won: ["Name p1", "Name p2"], lost: [], even: [] }, p2: { won: [], lost: ["Name p8", "Name p9"], even: [] } };
    const scenario = run % 5;
    const item = scenario === 0 ? { left: side("p30"), right: side("p2") }
      : scenario === 1 ? { left: side("p0"), right: side("p20"), context_scene_id: "9" }
        : scenario === 2 ? { left: side("p3"), right: side("p25") }
          : scenario === 3 ? { left: side("p10", { untested_favorite: true }), right: side("p11", { confidence: 0.1, answers: 0 }) }
            : { left: side("p4"), right: side("p5") };
    const choice = scenario === 2 || scenario === 4 ? "tie" : "left";
    const after = scenario === 0 ? move(ladder, "p30", 3) : scenario === 2 ? move(ladder, "p25", 8) : ladder;
    const verdict = matchupVerdict(session, { choice, item, before: ladder, after });
    assert.ok(verdict.text.trim(), `a line for scenario ${scenario}`);
    assert.doesNotMatch(verdict.text, /\{[a-z]+\}/i, `filled: ${verdict.text}`);
    assert.doesNotMatch(verdict.text, /undefined|NaN|null/, `real values: ${verdict.text}`);
    const seen = kinds.get(scenario) || new Set();
    seen.add(verdict.kind);
    kinds.set(scenario, seen);
  }
  // A surprise that climbs from #31 to #4 against someone with a losing record
  assert.ok(kinds.get(0).has("climb"));
  assert.ok(kinds.get(0).has("recordClean"));
  assert.ok(kinds.get(0).has("recordSlide"));
  // and the ranking chat's play facts join in
  assert.ok(kinds.get(0).has("factContrast"));
  assert.ok(kinds.get(1).has("factPlays") || kinds.get(1).has("factOs") || kinds.get(1).has("factRecent"));
  // An expected win by the top performer, in a shared scene
  assert.ok(kinds.get(1).has("holds"));
  assert.ok(kinds.get(1).has("costar"));
  assert.ok(!kinds.get(1).has("climb"));
  // A tie between far-apart performers moves them together; near ones agree
  assert.ok(kinds.get(2).has("tieFar"));
  assert.ok(kinds.get(4).has("tieNear"));
  assert.ok(!kinds.get(4).has("tieFar"));
  // A rarely watched favourite against a newcomer
  assert.ok(kinds.get(3).has("favWin"));
  assert.ok(kinds.get(3).has("newcomer") === false, "the newcomer here lost");
}

// The second beat: a finished ladder, then someone placed, then a progress
// step, then an answer streak.
{
  const base = { tier: "agree", winner: side("p1"), placed: [], targets: 100, streak: 2, doneBefore: 61, doneAfter: 62 };
  assert.equal(matchupKicker(matchupChatSession(), { ...base, doneBefore: 99.7, doneAfter: 100, placed: [{ name: "Name p1", rank: 7 }], placedCount: 71 }).kind, "milestone");
  const placed = matchupKicker(matchupChatSession(), { ...base, placed: [{ name: "Name p1", rank: 7 }], placedCount: 71, doneBefore: 69.7, doneAfter: 70 });
  assert.equal(placed.kind, "placed");
  assert.match(placed.text, /Name p1/);
  const step = matchupKicker(matchupChatSession(), { ...base, doneBefore: 69.7, doneAfter: 70 });
  assert.equal(step.kind, "progress");
  assert.match(step.text, /70%/);
  const streak = matchupKicker(matchupChatSession(), { ...base, streak: 5 });
  assert.equal(streak.kind, "roll");
  assert.match(streak.text, /5/);
  // Three expected picks in a row are a mind-reading streak.
  const session = matchupChatSession();
  matchupKicker(session, base);
  matchupKicker(session, base);
  const third = matchupKicker(session, base);
  assert.equal(third.kind, "streak");
  assert.doesNotMatch(third.text, /\{[a-z]+\}/i);
}

// Undo takes the answer back out of the records.
{
  const session = matchupChatSession();
  session.record = matchupChatRecord({ p1: { won: ["Name p9"], lost: [], even: [] } });
  const item = { left: side("p1"), right: side("p2") };
  matchupChatNote(session, item, "left");
  assert.equal(session.record.p1.won.length, 2);
  assert.equal(session.record.p2.lost.length, 1);
  matchupChatUnnote(session, item, "left");
  assert.equal(JSON.stringify(session.record.p1.won), JSON.stringify(["Name p9"]));
  assert.equal(session.record.p2.lost.length, 0);
}

// The chat by the heading gets the line and the second beat, names linked.
{
  const specs = context.matchupChatSpecs(
    { mood: "🙂", line: "Name p1 moves above Name p2 on your ladder.", kicker: { kind: "placed", text: "Name p1 is placed ✓" } },
    [side("p1"), side("p2")],
  );
  assert.equal(specs.length, 2);
  assert.equal(JSON.stringify(specs[0].links), JSON.stringify([{ start: 0, end: 7, to: "/performers/p1" }, { start: 20, end: 27, to: "/performers/p2" }]));
  assert.equal(specs[1].mood, "✅");
}

// Favourite lines are rationed: one per performer per visit, then a gap.
{
  const session = matchupChatSession();
  const item = { left: side("p10", { untested_favorite: true }), right: side("p11", { untested_favorite: true }) };
  const said = [];
  for (let pick = 0; pick < 30; pick += 1) {
    const verdict = matchupVerdict(session, { choice: "left", item, before: ladder, after: ladder });
    if (verdict.kind === "favWin" || verdict.kind === "favLose") said.push(pick);
    session.total += 1;
  }
  assert.ok(said.length <= 2, `at most once per performer: ${said}`);
  if (said.length === 2) assert.ok(said[1] - said[0] >= 5, `with a gap: ${said}`);
}

// With something concrete to say, the plain "of course, X" verdict is rare.
{
  let plain = 0;
  const runs = 2000;
  for (let run = 0; run < runs; run += 1) {
    const session = matchupChatSession();
    const item = { left: side("p2", { pool_scenes: 8 }), right: side("p20", { pool_scenes: 4 }) };
    const verdict = matchupVerdict(session, { choice: "left", item, before: ladder, after: ladder });
    if (["dependable", "agree", "close", "surprise", "twist", "unknown"].includes(verdict.kind)) plain += 1;
    assert.doesNotMatch(verdict.text, /\{[a-z]+\}/i, `filled: ${verdict.text}`);
  }
  assert.ok(plain / runs < 0.08, `plain share ${plain / runs}`);
}

// Placements read as achievements: the first of the visit, runs, ranks, and
// a completed top run beats them all.
{
  const base = { tier: "agree", winner: side("p1"), targets: 100, streak: 2, doneBefore: 61, doneAfter: 62, placedCount: 71 };
  const session = matchupChatSession();
  const first = matchupKicker(session, { ...base, placed: [{ name: "Name p1", rank: 7 }] });
  assert.equal(first.kind, "placed");
  assert.match(first.text, /Name p1/);
  assert.match(first.text, /first|off/i);
  const second = matchupKicker(session, { ...base, placed: [{ name: "Name p2", rank: 12 }] });
  assert.doesNotMatch(second.text, /\{[a-z]+\}/i);
  const third = matchupKicker(session, { ...base, placed: [{ name: "Name p3", rank: 3 }] });
  assert.match(third.text, /3/);
  const top = matchupKicker(matchupChatSession(), { ...base, placed: [{ name: "Name p4", rank: 9 }], topDone: 10 });
  assert.equal(top.kind, "milestone");
  assert.match(top.text, /10/);
  for (let run = 0; run < 200; run += 1) {
    const many = matchupChatSession();
    for (let i = 0; i < 6; i += 1) {
      const said = matchupKicker(many, { ...base, placed: i === 4 ? [{ name: "A", rank: 2 }, { name: "B", rank: 5 }] : [{ name: `P${i}`, rank: i + 1 }] });
      assert.doesNotMatch(said.text, /\{[a-z]+\}|undefined|NaN/i, said.text);
    }
  }
}
