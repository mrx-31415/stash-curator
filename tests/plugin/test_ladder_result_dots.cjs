const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const source = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.js"), "utf8");

const React = {
  createElement: (type, props, ...children) => ({ type, props: props || {}, children: children.flat() }),
  useRef: (value) => ({ current: value }),
  useEffect() {},
};
const context = { React, Array, Math };
vm.createContext(context);
vm.runInContext(source.slice(source.indexOf("  const RANK_PIPS_MAX"), source.indexOf("  // Tells a sideways swipe over")), context);
const draw = (props) => context.RankPips(props);
const dots = (view) => view.children.filter((child) => child.type === "i").map((dot) => dot.props.className || "").join(" ").replace(/is-/g, "");
const text = (view) => view.children.at(-1).children[0];

// Results in order, then one empty dot per matchup still to go.
let view = draw({ have: 3, need: 5, results: "WLT" });
assert.equal(dots(view), "won lost tied  ");
assert.equal(text(view), "3/5");
assert.equal(view.props.title, "3 of 5 matchups to be ranked. Results, oldest first: won, lost, about the same");
// Ranked: every result it carries, past the number needed.
view = draw({ have: 24, need: 5, results: "WWWLLWTWWL" });
assert.equal(view.children.filter((child) => child.type === "i").length, 10);
assert.equal(text(view), "ranked");
assert.match(view.props.title, /^Ranked: 24 matchups\. Latest 10, oldest first: won/);
// Twenty to be ranked still shows results, never more than ten dots.
view = draw({ have: 4, need: 20, results: "WWLL" });
assert.equal(view.children.filter((child) => child.type === "i").length, 10);
assert.equal(text(view), "4/20");
// No answers yet, and an older backend that sends no results: progress only.
assert.equal(dots(draw({ have: 0, need: 3, results: "" })), "  ");
assert.equal(dots(draw({ have: 2, need: 3 })), "on on ");
assert.equal(draw({ have: 2, need: 20 }).children[0].type, "b");
// Both Ladder tabs and the cards while filling the ladder pass their results.
assert.match(source, /need: ranked, results: entry\.results/);
assert.equal(source.split("need: ranked, results: rung.results").length - 1, 2);
console.log("PASS: ladder result dots");

// Phones: the narrow ladder rows are container rules, which only apply when
// the list is a size container itself, and must keep the rating marks.
const css = fs.readFileSync(path.join(__dirname, "../../plugin/stash-curator.css"), "utf8");
assert.match(css, /\.curator-ladder-list \{[^}]*container-type: inline-size/);
assert.match(css, /\.curator-ladder-list-name \.curator-rank-pips \{[^}]*flex-wrap: wrap/);
assert.doesNotMatch(css, /\.curator-ladder-list-marks \{[^}]*display: none/);
