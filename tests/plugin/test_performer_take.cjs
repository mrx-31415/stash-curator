const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

const context = { Number, Date, Math };
vm.createContext(context);
vm.runInContext(source.slice(source.indexOf("  function rankingAgo("), source.indexOf("  function rankingWhen(")), context);
vm.runInContext(source.slice(source.indexOf("  function performerTakeChipList("), source.indexOf("  function PerformerTake(")), context);
const { performerTakeChipList, performerTakeStatus } = context;

// Live chips: ladder place only once she's on it; scenes and plays always.
assert.deepEqual([...performerTakeChipList({ ladder_rank: 3, ladder_size: 40, scenes: 12, plays: 1 })], ["#3 of 40 on your ladder", "12 scenes · 1 play"]);
assert.deepEqual([...performerTakeChipList({ scenes: 1, plays: 0 })], ["1 scene · 0 plays"]);

// Status: what the user can expect next, for each state.
const day = 86400000;
assert.equal(performerTakeStatus({ state: "written", written_at_ms: Date.now() - 3 * day }), "Written 3 days ago.");
assert.match(performerTakeStatus({ state: "written", written_at_ms: Date.now(), requested: true }), /^Rewriting/);
assert.match(performerTakeStatus({ state: "requested" }), /writing her take/);
assert.match(performerTakeStatus({ state: "none", requested: true }), /writing her take/);
assert.match(performerTakeStatus({ state: "empty" }), /checks/);
assert.match(performerTakeStatus({ state: "empty", requested: true }), /writing her take/);
assert.match(performerTakeStatus({ state: "none" }), /top 50/);

// Her page asks for a missing take once per session; other surfaces only show.
const component = source.slice(source.indexOf("  function PerformerTake("), source.indexOf("  function PerformerTakeHost("));
assert.match(component, /page && result\?\.enabled && result\.state === "none" && !performerTakeAsked\.has\(id\)/);
assert.match(source, /type === "performer" && React\.createElement\(PerformerTakeHost/);
