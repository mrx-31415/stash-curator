const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

const context = { Number, Date, Math, JSON, String, encodeURIComponent };
vm.createContext(context);
vm.runInContext(source.slice(source.indexOf("  function rankingAgo("), source.indexOf("  function rankingWhen(")), context);
vm.runInContext(source.slice(source.indexOf("  function performerTakeChipList("), source.indexOf("  function PerformerTake(")), context);
const { performerTakeChipList, performerTakeStatus, performerTakeProgressText } = context;

// Live chips: ladder place only once she's on it; scenes and plays always.
assert.deepEqual([...performerTakeChipList({ ladder_rank: 3, ladder_size: 40, scenes: 12, plays: 1 })], ["#3 of 40 on your ladder", "12 scenes · 1 play"]);
assert.deepEqual([...performerTakeChipList({ scenes: 1, plays: 0 })], ["1 scene · 0 plays"]);

assert.equal(context.performerTakeRecord({ matchups: 2, matchups_won: 2 }), null);
assert.deepEqual({ ...context.performerTakeRecord({ matchups: 8, matchups_won: 6 }) }, { text: "Won 6 of 8 matchups", share: 0.75 });
assert.equal(context.performerTakeSceneFacts({ plays: 0, seconds: 1830 }), "Not played yet · 31 min");
assert.equal(context.performerTakeSceneFacts({ plays: 1 }), "Played once");
assert.equal(decodeURIComponent(context.performerTakeThemeHref("7", { tag_id: "5", name: 'A & "B"' })),
  '/performers/7/scenes?c=("type":"tags","value":("items":[("id":"5","label":"A & \\"B\\"")],"excluded":[],"depth":0),"modifier":"INCLUDES_ALL")');

// Facts: each can be opened to its source text and hidden; the source is cited.
const element = (type, props, ...children) => ({ type, props: props || {}, children });
const asked = [];
context.React = { createElement: element, Fragment: "Fragment", useState: (value) => [typeof value === "object" && value ? value : 7, () => {}] };
context.NavLink = "NavLink";
context.operation = (args) => { asked.push(args); return Promise.resolve({}); };
const flat = (node) => (Array.isArray(node) ? node.flatMap(flat) : node && typeof node === "object" ? [node, ...flat(node.children)] : []);
const facts = flat(context.PerformerFacts({ facts: [{ fact_id: 7, fact: "She kept a lighthouse.", quote: "Once a lighthouse keeper.", source_url: "https://example.test/p" }] }));
assert.deepEqual(facts.filter((node) => node.type === "p").map((node) => node.children[0]), ["She kept a lighthouse."]);
assert.deepEqual(facts.filter((node) => node.type === "blockquote").map((node) => node.children[0]), ["Once a lighthouse keeper."]);
assert.equal(facts.find((node) => node.type === "cite").children[0].props.href, "https://example.test/p");
facts.find((node) => node.children[0] === "Not interesting").props.onClick();
assert.deepEqual(JSON.parse(JSON.stringify(asked)), [{ operation: "hide_performer_fact", fact_id: 7, undo: false }]);
assert.equal(context.PerformerFacts({ facts: undefined }), null);

// Status: what the user can expect next, for each state.
const day = 86400000;
assert.equal(performerTakeStatus({ state: "written", written_at_ms: Date.now() - 3 * day }), "Written 3 days ago.");
assert.match(performerTakeStatus({ state: "requested", requested: true }), /next batch/);
assert.match(performerTakeStatus({ state: "empty" }), /Nothing usable/);
assert.match(performerTakeStatus({ state: "none" }), /top 50/);
// With a place in the queue, it says where and how long.
assert.equal(performerTakeStatus({ state: "requested", queue: { state: "writing", ahead: 0, seconds: 50 } }), "Curator is writing their notes now, about a minute left.");
assert.equal(performerTakeStatus({ state: "requested", queue: { state: "batch", ahead: 3, seconds: 360 } }), "In this batch, after 3 others, about 6 minutes left.");
assert.equal(performerTakeStatus({ state: "written", written_at_ms: Date.now() - 3 * day, queue: { state: "batch", ahead: 0 } }), "First in this batch. These: written 3 days ago.");
assert.match(performerTakeStatus({ state: "requested", queue: { state: "waiting", low_memory: true } }), /free memory/);
assert.match(performerTakeStatus({ state: "requested", queue: { state: "waiting", batch_running: true } }), /once the current one is done/);

// The overview lives on the Tasks page; the setting links to it.
const tasksPanel = source.slice(source.indexOf("  function TasksPanel("), source.indexOf("  function CuratorControls("));
assert.match(tasksPanel, /React\.createElement\(PerformerTakeProgress\)/);
vm.runInContext(source.slice(source.indexOf("  function writingSummary("), source.indexOf("  function taskModeLabel(")), context);
assert.equal(context.writingSummary({ written: 1, takes: 0, performer_takes: 10 }), "1 scene hook · 10 performer notes");
assert.equal(context.writingSummary({ written: 0, performer_takes_skipped: "low_memory" }), "performer notes wait for free memory");
assert.equal(context.writingSummary({ written: 0 }), "Nothing new to write");

const overview = (data) => ({ ...performerTakeProgressText({ total: 63, written: 30, older: 0, empty: 0, requested: 0, ...data }) });
assert.equal(overview({ older: 20, empty: 2 }).counts, "32 of 63 up to date · 20 older ones to rewrite · 2 with nothing usable");
assert.equal(overview({ batch: { stage: "takes", name: "Mia Rae", done: 3, total: 10, seconds: 720 } }).status, "Looking for facts about Mia Rae: 4 of 10 in this batch · about 12 minutes left");
assert.match(overview({ batch: { stage: "bios", name: "Mia Rae", done: 0, total: 10 } }).status, /plain bio: 1 of 10 in this batch$/);
assert.match(overview({ batch: { stage: "model", done: 0, total: 1 } }).status, /ready for 1 performer…/);
assert.match(overview({ low_memory: { free_bytes: 2.1e9, needed_bytes: 3.5e9 } }).status, /2\.1 GB free, the model needs 3\.5 GB\. Looks again soon/);
assert.match(overview({ next_look_at_ms: Date.now() + 600000 }).status, /^Next batch at about /);
assert.equal(overview({ written: 63 }).status, "All written.");
assert.equal(overview({ total: 0, written: 0 }).share, 0);

// Her page asks for a missing take once per session; other surfaces only show.
const component = source.slice(source.indexOf("  function PerformerTake("), source.indexOf("  function PerformerTakeHost("));
assert.match(component, /page && result\?\.enabled && result\.state === "none" && !performerTakeAsked\.has\(id\)/);
assert.match(source, /type === "performer" && React\.createElement\(PerformerTakeHost/);
